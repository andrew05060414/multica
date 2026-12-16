package execenv

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeWindowsSandboxDoesNotPersistSharedTempCapability(t *testing.T) {
	shared, temp := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", shared)
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	if err := os.WriteFile(filepath.Join(shared, "config.toml"), []byte("[windows]\nsandbox = \"unelevated\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	home := filepath.Join(t.TempDir(), "codex-home")
	if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{GOOS: "windows"}, testLogger()); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		filepath.Join(shared, "multica-temp-sids"),
		filepath.Join(home, "cap_sid"),
	} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("shared temp capability state must not be created at %s (error: %v)", path, err)
		}
	}
}
