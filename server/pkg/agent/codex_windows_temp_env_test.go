//go:build windows

package agent

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const codexTempEnvChildMarker = "MULTICA_TEST_CODEX_TEMP_ENV_CHILD"

type codexTempEnvSnapshot struct {
	Temp string `json:"TEMP"`
	Tmp  string `json:"TMP"`
}

// This test is the child side of TestCodexProcessReceivesPrivateTempDirs.
// Running it as a separate process verifies the environment at the OS launch
// boundary without invoking Codex or another installed CLI.
func TestCodexProcessTempEnvChild(t *testing.T) {
	if os.Getenv(codexTempEnvChildMarker) != "1" {
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(codexTempEnvSnapshot{
		Temp: os.Getenv("TEMP"),
		Tmp:  os.Getenv("TMP"),
	})
}

func TestCodexProcessReceivesPrivateTempDirs(t *testing.T) {
	inheritedTemp := t.TempDir()
	sentinel := filepath.Join(inheritedTemp, "keep-user-file")
	if err := os.WriteFile(sentinel, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEMP", inheritedTemp)
	t.Setenv("TMP", inheritedTemp)

	taskTemp := filepath.Join(t.TempDir(), "multica-task-run")
	if err := os.Mkdir(taskTemp, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(taskTemp)

	warmRoot := t.TempDir()
	warmTemp := filepath.Join(warmRoot, "tmp")
	if err := os.Mkdir(warmTemp, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "one-shot task",
			env:  map[string]string{"TEMP": taskTemp, "TMP": taskTemp},
			want: taskTemp,
		},
		{
			name: "warm pool session",
			env: PreparePooledChildEnv(
				map[string]string{"TEMP": taskTemp, "TMP": taskTemp, "MULTICA_TASK_ID": "task-1"},
				filepath.Join(warmRoot, "task-env.json"), warmTemp, "codex",
			),
			want: warmTemp,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			childEnv := make(map[string]string, len(tc.env)+1)
			for key, value := range tc.env {
				childEnv[key] = value
			}
			childEnv[codexTempEnvChildMarker] = "1"

			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "-test.run=^TestCodexProcessTempEnvChild$")
			cmd.Env = buildCodexProcessEnv(childEnv)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("fake launcher failed: %v\n%s", err, output)
			}
			var snapshot codexTempEnvSnapshot
			found := false
			for _, line := range strings.Split(string(output), "\n") {
				if strings.HasPrefix(line, "{") {
					if err := json.Unmarshal([]byte(line), &snapshot); err != nil {
						t.Fatalf("decode child environment %q: %v", line, err)
					}
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("fake launcher did not report its environment:\n%s", output)
			}
			if snapshot.Temp != tc.want || snapshot.Tmp != tc.want {
				t.Fatalf("child TEMP/TMP = %q/%q, want private directory %q", snapshot.Temp, snapshot.Tmp, tc.want)
			}
		})
	}

	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "preserve" {
		t.Fatalf("inherited temp data changed or disappeared: data=%q err=%v", data, err)
	}
}
