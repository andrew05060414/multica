package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Automation never replays an autopilot run: a schedule missed by more than the
// lateness window is not fired later, and run tasks are not auto-retried. A run
// that did not happen, or was cut off, therefore has to reach a person who can
// reconcile it.

const inboxTypeAutopilotRunMissed = "autopilot_run_missed"

// notifyRunSkipped reports a skipped automatic run. A manual run already answers
// the person who asked, the quota has its own notice, and a duplicate-issue
// guard skips work that exists.
func (s *AutopilotService) notifyRunSkipped(ctx context.Context, ap db.Autopilot, run db.AutopilotRun, code dispatch.ReasonCode) {
	if code == dispatch.ReasonQuotaExceeded || code == dispatch.ReasonAlreadyActive {
		return
	}
	s.notifyRunMissed(ctx, ap, run, "did not run")
}

// notifyRunCutOff reports a run that failed because its machine went away. Other
// failures are left to the run history and the failure monitor.
func (s *AutopilotService) notifyRunCutOff(ctx context.Context, ap db.Autopilot, run db.AutopilotRun, task db.AgentTaskQueue) {
	switch taskfailure.Reason(task.FailureReason.String) {
	case taskfailure.ReasonRuntimeOffline, taskfailure.ReasonRuntimeRecovery,
		taskfailure.ReasonRuntimeReconnectTimeout, taskfailure.ReasonQueuedExpired:
		s.notifyRunMissed(ctx, ap, run, "was cut off and may be partly done")
	}
}

// notifyRunMissed writes one inbox notice per autopilot until the recipient
// reads or archives it; every missed run stays in the run history. Delivery is
// best effort and never changes the run's outcome.
func (s *AutopilotService) notifyRunMissed(ctx context.Context, ap db.Autopilot, run db.AutopilotRun, what string) {
	if run.Source == "manual" {
		return
	}
	autopilotID := util.UUIDToString(ap.ID)
	fail := func(step string, err error) {
		slog.Warn("autopilot missed run notice: "+step+" failed",
			"autopilot_id", autopilotID, "run_id", util.UUIDToString(run.ID), "error", err)
	}

	var recipients []AutopilotNotificationRecipient
	recipient, ok, err := ResolveAutopilotNotificationRecipient(ctx, s.Queries, ap)
	switch {
	case err != nil:
		fail("resolve recipient", err)
		return
	case ok:
		recipients = []AutopilotNotificationRecipient{recipient}
	default:
		if recipients, err = ListWorkspaceManagerNotificationRecipients(ctx, s.Queries, ap.WorkspaceID); err != nil {
			fail("list managers", err)
			return
		}
	}

	reason := redact.Text(run.FailureReason.String)
	title := "Autopilot run missed: " + ap.Title
	body := fmt.Sprintf(
		"A %s run %s: %s. It will not be replayed automatically. Check the run history, then run it by hand if it is still needed. No further notice is sent for this autopilot until you read or archive this one.",
		run.Source, what, reason,
	)
	details, _ := json.Marshal(map[string]string{
		"autopilot_id":    autopilotID,
		"autopilot_title": ap.Title,
		"run_id":          util.UUIDToString(run.ID),
		"run_status":      run.Status,
		"reason":          reason,
	})
	for _, r := range recipients {
		unread, err := s.Queries.HasUnreadAutopilotRunNotice(ctx, db.HasUnreadAutopilotRunNoticeParams{
			WorkspaceID: ap.WorkspaceID,
			RecipientID: r.ID,
			AutopilotID: autopilotID,
		})
		if err != nil {
			fail("check unread", err)
		} else if unread {
			continue
		}
		if _, _, err := inbox.Deliver(ctx, s.Queries, s.Bus, inbox.Notification{Params: db.CreateInboxItemParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   ap.WorkspaceID,
			RecipientType: r.Type,
			RecipientID:   r.ID,
			Type:          inboxTypeAutopilotRunMissed,
			Severity:      "attention",
			IssueID:       pgtype.UUID{},
			Title:         title,
			Body:          util.StrToText(body),
			ActorType:     util.StrToText("system"),
			Details:       details,
		}}); err != nil {
			fail("inbox write", err)
		}
	}
}
