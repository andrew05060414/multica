package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A run that automation could not carry out must reach a person, once per
// unread notice, and must never be replayed on its own.
func TestAutopilotMissedRunAlertsWithoutReplay(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	bus := events.New()
	taskSvc := service.NewTaskService(queries, testPool, nil, bus)
	autopilotSvc := service.NewAutopilotService(queries, testPool, bus, taskSvc)
	registerAutopilotListeners(bus, autopilotSvc)
	fixture := dbfx.New(testPool, testWorkspaceID, testUserID)

	newAutopilot := func(t *testing.T, title, runtimeStatus string) (db.Autopilot, pgtype.UUID, string) {
		t.Helper()
		runtimeID := fixture.Runtime(t, title+" runtime", dbfx.Cols{"status": runtimeStatus})
		agentID := fixture.Agent(t, title+" agent", runtimeID)
		ap, err := queries.CreateAutopilot(ctx, db.CreateAutopilotParams{
			WorkspaceID:   parseUUID(testWorkspaceID),
			Title:         title,
			AssigneeType:  "agent",
			AssigneeID:    parseUUID(agentID),
			Status:        "active",
			ExecutionMode: "run_only",
			CreatedByType: "member",
			CreatedByID:   parseUUID(testUserID),
		})
		if err != nil {
			t.Fatalf("CreateAutopilot: %v", err)
		}
		fixture.Cleanup(t, "DELETE FROM autopilot WHERE id = $1", ap.ID)
		fixture.Cleanup(t, "DELETE FROM inbox_item WHERE details->>'autopilot_id' = $1", util.UUIDToString(ap.ID))
		fixture.Cleanup(t, "DELETE FROM agent_task_queue WHERE agent_id = $1", agentID)
		return ap, seedAutopilotScheduleTrigger(t, queries, ap), agentID
	}
	notices := func(t *testing.T, ap db.Autopilot) int {
		t.Helper()
		return fixture.Count(t,
			"SELECT count(*) FROM inbox_item WHERE type = 'autopilot_run_missed' AND recipient_id = $1 AND details->>'autopilot_id' = $2",
			testUserID, util.UUIDToString(ap.ID))
	}
	dispatch := func(t *testing.T, ap db.Autopilot, trigger pgtype.UUID, source string) *db.AutopilotRun {
		t.Helper()
		run, err := autopilotSvc.DispatchAutopilot(ctx, ap, trigger, source, nil)
		if err != nil {
			t.Fatalf("DispatchAutopilot: %v", err)
		}
		return run
	}

	t.Run("offline skip", func(t *testing.T) {
		ap, trigger, agentID := newAutopilot(t, "Missed run offline skip", "offline")

		dispatch(t, ap, trigger, "schedule")
		dispatch(t, ap, trigger, "schedule")
		if got := notices(t, ap); got != 1 {
			t.Fatalf("notices after two skips with the first unread = %d, want 1", got)
		}
		fixture.Exec(t, "UPDATE inbox_item SET read = true WHERE details->>'autopilot_id' = $1", util.UUIDToString(ap.ID))
		dispatch(t, ap, trigger, "schedule")
		if got := notices(t, ap); got != 2 {
			t.Fatalf("notices after a skip once the first was read = %d, want 2", got)
		}
		if got := fixture.Count(t, "SELECT count(*) FROM agent_task_queue WHERE agent_id = $1", agentID); got != 0 {
			t.Fatalf("queued tasks = %d, want 0: a missed run must not be replayed", got)
		}
	})

	t.Run("manual run reports to the caller only", func(t *testing.T) {
		ap, trigger, _ := newAutopilot(t, "Missed run manual", "offline")
		dispatch(t, ap, trigger, "manual")
		if got := notices(t, ap); got != 0 {
			t.Fatalf("notices for a manual run = %d, want 0", got)
		}
	})

	for _, tc := range []struct {
		name, failureReason string
		want                int
	}{
		{"cut off by an offline runtime", "runtime_offline", 1},
		{"ordinary agent failure", "agent_error", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ap, trigger, agentID := newAutopilot(t, "Missed run "+tc.failureReason, "online")
			run := dispatch(t, ap, trigger, "schedule")
			runTaskWithBudget(t, queries, run.TaskID, 2)
			if _, err := taskSvc.FailTask(ctx, run.TaskID, "task stopped", "", "", "", tc.failureReason, false, "", ""); err != nil {
				t.Fatalf("FailTask: %v", err)
			}
			if got := notices(t, ap); got != tc.want {
				t.Fatalf("notices = %d, want %d", got, tc.want)
			}
			if got := fixture.Count(t, "SELECT count(*) FROM agent_task_queue WHERE agent_id = $1", agentID); got != 1 {
				t.Fatalf("tasks = %d, want only the original", got)
			}
		})
	}
}

// Only a dispatcher's /quiet together with a bare NO_ACTION answer keeps the
// final output off the issue; the run still keeps it.
func TestQuietFinalResponse(t *testing.T) {
	ctx := context.Background()
	queries := db.New(testPool)
	bus := events.New()
	taskSvc := service.NewTaskService(queries, testPool, nil, bus)
	fixture := dbfx.New(testPool, testWorkspaceID, testUserID)
	agentID := fixture.Agent(t, "Quiet final agent", fixture.Runtime(t, "Quiet final runtime"))

	for _, tc := range []struct {
		name, request, output string
		wantComments          int
	}{
		{"quiet request, nothing to report", "check the logs\n/quiet", "NO_ACTION: nothing new", 0},
		{"quiet request, finding", "check the logs\n/quiet", "NO_ACTION is wrong here:\nthe backup failed", 1},
		{"ordinary request", "check the logs", "NO_ACTION: nothing new", 1},
		{"marker only quoted in a sentence", "what does /quiet do?", "NO_ACTION", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := fixture.Issue(t, "Quiet final "+tc.name)
			commentID := fixture.Comment(t, issueID, tc.request)
			issue, err := queries.GetIssue(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			task, err := taskSvc.EnqueueTaskForMention(ctx, issue, parseUUID(agentID), parseUUID(commentID), service.OriginNamed)
			if err != nil {
				t.Fatal(err)
			}
			fixture.Cleanup(t, "DELETE FROM agent_task_queue WHERE id = $1", task.ID)
			runTaskWithBudget(t, queries, task.ID, 1)
			result, _ := json.Marshal(map[string]string{"output": tc.output})
			done, err := taskSvc.CompleteTask(ctx, task.ID, result, "", "", "", false, "", "")
			if err != nil {
				t.Fatal(err)
			}
			got := fixture.Count(t, "SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'agent'", issueID)
			if got != tc.wantComments {
				t.Fatalf("agent comments = %d, want %d", got, tc.wantComments)
			}
			if !strings.Contains(string(done.Result), "NO_ACTION") {
				t.Fatalf("run result lost: %s", done.Result)
			}
		})
	}
}
