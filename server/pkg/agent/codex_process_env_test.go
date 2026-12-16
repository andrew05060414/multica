package agent

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestBuildCodexProcessEnvPreservesExplicitTempOverride(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows child environment semantics")
	}
	inherited := t.TempDir()
	taskTemp := t.TempDir()
	t.Setenv("TEMP", inherited)
	t.Setenv("TMP", inherited)

	for _, tc := range []struct {
		name  string
		extra map[string]string
		want  string
	}{
		{name: "task path", extra: map[string]string{"TEMP": taskTemp, "TMP": taskTemp}, want: taskTemp},
		{name: "case-insensitive task path", extra: map[string]string{"temp": taskTemp, "tmp": taskTemp}, want: taskTemp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildCodexProcessEnv(tc.extra)
			for _, key := range []string{"TEMP", "TMP"} {
				values := codexProcessEnvValues(got, key)
				if len(values) != 1 || values[0] != tc.want {
					t.Fatalf("%s entries = %#v, want exactly one entry %q", key, values, tc.want)
				}
			}
		})
	}
}

func TestBuildCodexProcessEnvLeavesInheritedTempWhenNotOverridden(t *testing.T) {
	inherited := t.TempDir()
	t.Setenv("TEMP", inherited)
	t.Setenv("TMP", inherited)

	got := buildCodexProcessEnv(map[string]string{"CODEX_HOME": t.TempDir()})
	for _, key := range []string{"TEMP", "TMP"} {
		values := codexProcessEnvValues(got, key)
		if len(values) != 1 || values[0] != inherited {
			t.Fatalf("%s entries = %#v, want inherited value %q", key, values, inherited)
		}
	}
}

func codexProcessEnvValues(env []string, key string) []string {
	var values []string
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(name, key) {
			values = append(values, value)
		}
	}
	return values
}

func TestBuildCodexProcessEnvDoesNotModifyParentEnvironment(t *testing.T) {
	inherited := t.TempDir()
	t.Setenv("TEMP", inherited)
	t.Setenv("TMP", inherited)
	_ = buildCodexProcessEnv(map[string]string{"TEMP": t.TempDir(), "TMP": t.TempDir()})
	if os.Getenv("TEMP") != inherited || os.Getenv("TMP") != inherited {
		t.Fatal("Codex process env construction modified the daemon environment")
	}
}
