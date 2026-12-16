//go:build windows

package agent

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPreparePooledCodexWindowsTempIsSessionScoped(t *testing.T) {
	taskTemp := filepath.Join(t.TempDir(), "multica-task-run")
	sessionTemp := filepath.Join(t.TempDir(), "multica-codex-warm", "tmp")
	base := map[string]string{
		"TEMP":            taskTemp,
		"TMP":             taskTemp,
		"TMPDIR":          taskTemp,
		"MULTICA_TASK_ID": "task-1",
	}

	got := PreparePooledChildEnv(base, filepath.Join(t.TempDir(), "task-env.json"), sessionTemp, "codex")
	for _, key := range []string{"TEMP", "TMP", "TMPDIR"} {
		if got[key] != sessionTemp {
			t.Errorf("%s = %q, want warm session temp %q", key, got[key], sessionTemp)
		}
	}
	if _, ok := got["MULTICA_TASK_ID"]; ok {
		t.Error("pooled process must not retain volatile task identity")
	}
}

func TestPreparePooledNonCodexWindowsKeepsSharedMountTemp(t *testing.T) {
	hostTemp := filepath.Join(t.TempDir(), "host-temp")
	sessionTemp := filepath.Join(t.TempDir(), "session", "tmp")
	got := PreparePooledChildEnv(map[string]string{
		"TEMP":            hostTemp,
		"TMP":             hostTemp,
		"TMPDIR":          hostTemp,
		"MULTICA_TASK_ID": "task-1",
	}, filepath.Join(t.TempDir(), "task-env.json"), sessionTemp, "claude")

	if got["TMPDIR"] != sessionTemp {
		t.Fatalf("TMPDIR = %q, want session temp %q", got["TMPDIR"], sessionTemp)
	}
	for _, key := range []string{"TEMP", "TMP"} {
		if !strings.EqualFold(got[key], hostTemp) {
			t.Errorf("%s = %q, want stable host temp %q", key, got[key], hostTemp)
		}
	}
}
