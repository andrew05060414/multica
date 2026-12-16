package execenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readCapSIDs(t *testing.T, codexHome string) codexCapSIDs {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(codexHome, "cap_sid"))
	if err != nil {
		t.Fatal(err)
	}
	var caps codexCapSIDs
	if err := json.Unmarshal(data, &caps); err != nil {
		t.Fatal(err)
	}
	return caps
}

func TestNativeWindowsSandboxTaskHomesShareOnlyTheTempSID(t *testing.T) {
	shared, temp := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", shared)
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	if err := os.WriteFile(filepath.Join(shared, "config.toml"), []byte("[windows]\nsandbox = \"unelevated\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepare := func(home string) codexCapSIDs {
		if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{GOOS: "windows"}, testLogger()); err != nil {
			t.Fatal(err)
		}
		return readCapSIDs(t, home)
	}
	homeA := filepath.Join(t.TempDir(), "codex-home")
	a, b := prepare(homeA), prepare(filepath.Join(t.TempDir(), "codex-home"))

	key, ok := codexPathKey(temp)
	if !ok {
		t.Fatal("no key for temp dir")
	}
	if a.WritableRootByPath[key] == "" || a.WritableRootByPath[key] != b.WritableRootByPath[key] {
		t.Fatalf("temp SID not shared: %v vs %v", a.WritableRootByPath, b.WritableRootByPath)
	}
	if a.Workspace == b.Workspace || a.Readonly == b.Readonly {
		t.Fatal("workspace and read-only SIDs must stay per task home")
	}
	// A reused home keeps the grants it already has.
	if again := prepare(homeA); again.Workspace != a.Workspace {
		t.Fatal("existing cap_sid was rewritten")
	}
}
