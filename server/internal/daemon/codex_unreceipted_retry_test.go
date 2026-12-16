package daemon

import (
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// A Codex turn failed for tool scripts without a result must not be re-run by
// the daemon either: the commands may already have had side effects.
func TestUnansweredCodexScriptsAreNotReplayed(t *testing.T) {
	result := agent.Result{
		Status: "failed",
		Error:  "codex ended the turn with 1 tool script(s) that never returned a result and no later tool result; the work is unverified and those commands may still have side effects",
	}
	if shouldRetryWithFreshSession(result, "prior-session", 0, "codex") {
		t.Fatal("daemon would replay the prompt")
	}
}
