package service

import (
	"context"
	"log/slog"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A dispatcher of a read-only check can opt out of the final comment when there
// is nothing to report. Both halves are needed: the request carries a line that
// is only quietFinalMarker, and the run answers with a single line that is
// quietFinalAnswer, optionally followed by ": why". Anything else is posted as
// usual. Comments the agent posts itself, failure comments and the stored run
// result are not affected.
const (
	quietFinalMarker = "/quiet"
	quietFinalAnswer = "NO_ACTION"
)

// quietFinalResponse reports whether a completed issue task's final output must
// not be posted on the issue. The request is the triggering comment, or the
// issue description for a run no comment started. A run that also carries other
// comments answers them, so it is never quiet. A lookup failure posts.
func (s *TaskService) quietFinalResponse(ctx context.Context, task db.AgentTaskQueue, output string) bool {
	if !isQuietFinalAnswer(output) || len(task.CoalescedCommentIds) > 0 {
		return false
	}
	var request string
	if task.TriggerCommentID.Valid {
		comment, err := s.Queries.GetComment(ctx, task.TriggerCommentID)
		if err != nil {
			return false
		}
		request = comment.Content
	} else {
		issue, err := s.Queries.GetIssue(ctx, task.IssueID)
		if err != nil {
			return false
		}
		request = issue.Description.String
	}
	if !hasQuietFinalMarker(request) {
		return false
	}
	slog.Info("quiet final response: nothing posted",
		"task_id", util.UUIDToString(task.ID), "issue_id", util.UUIDToString(task.IssueID))
	return true
}

func isQuietFinalAnswer(output string) bool {
	answer := strings.TrimSpace(output)
	if strings.ContainsAny(answer, "\r\n") {
		return false
	}
	return answer == quietFinalAnswer || strings.HasPrefix(answer, quietFinalAnswer+":")
}

func hasQuietFinalMarker(request string) bool {
	for _, line := range strings.Split(request, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), quietFinalMarker) {
			return true
		}
	}
	return false
}
