package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// A run whose own CLI is unusable reports through its owner's MCP connection.
// The report must not start the same agent again once the run is over (PX-3330).
func TestMCPCommentDoesNotStartTheAgentAlreadyRunning(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mcp      bool
		mention  bool
		topLevel bool
		wantRuns int
	}{
		{name: "report in the thread", mcp: true, wantRuns: 1},
		{name: "report at the top level of an assigned issue", mcp: true, topLevel: true, wantRuns: 1},
		{name: "naming the agent still starts it", mcp: true, mention: true, wantRuns: 2},
		{name: "a person's own reply still starts it", wantRuns: 2},
		{name: "a person's own top-level comment still starts it", topLevel: true, wantRuns: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSupplementFixture(t, "codex", "running", true)
			mention := agentMention("Supplement", f.agentID)
			dbfx.Exec(t, `UPDATE comment SET content = $2 WHERE id = $1`, f.triggerID, mention+" review this")
			dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = ARRAY[trigger_comment_id] WHERE id = $1`, f.taskID)
			dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2, status = 'in_progress' WHERE id = $1`, f.issueID, f.agentID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

			body := map[string]any{"content": "Review finished: PASS"}
			if tc.mention {
				body["content"] = mention + " look again"
			}
			if !tc.topLevel {
				body["parent_id"] = f.triggerID
			}
			req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", body)
			if tc.mcp {
				req.Header.Set("X-Actor-Source", "mcp")
			}
			testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated)
			completeTaskViaDaemon(t, f.taskID)
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID); n != tc.wantRuns {
				t.Fatalf("runs = %d, want %d", n, tc.wantRuns)
			}
		})
	}
}

// A worker's report answers its leader's delegation. A leader that happens to be
// running must still get it afterwards.
func TestMCPReportStillReachesARunningLeader(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	leaderID := dbfx.Agent(t, "Leader", f.runtimeID)
	leaderTaskID := dbfx.Task(t, leaderID, testutil.Cols{
		"issue_id":   f.issueID,
		"runtime_id": f.runtimeID,
		"status":     "running",
		"started_at": testutil.Raw("now()"),
	})
	dbfx.Exec(t, `UPDATE comment SET author_type = 'agent', author_id = $2 WHERE id = $1`, f.triggerID, leaderID)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2, status = 'in_progress' WHERE id = $1`, f.issueID, leaderID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
		"content":   "Work finished",
		"parent_id": f.triggerID,
	})
	req.Header.Set("X-Actor-Source", "mcp")
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID)).Want(http.StatusCreated)
	completeTaskViaDaemon(t, f.taskID)
	completeTaskViaDaemon(t, leaderTaskID)
	for agentID, want := range map[string]int{leaderID: 2, f.agentID: 1} {
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`, f.issueID, agentID); n != want {
			t.Errorf("runs of %s = %d, want %d", agentID, n, want)
		}
	}
}
