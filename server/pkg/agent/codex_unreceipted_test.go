package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Re-execute the test binary as an app-server that records code-mode tool
// scripts in its rollout, the way Codex 0.178 does, and then reports the turn
// completed. No tool item notification is emitted, as observed while a command
// is still starting.
func runUnreceiptedCodexFixture(mode string) {
	const thread = "thr-scripts"
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     int
			Method string
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == 0 {
			continue
		}
		switch req.Method {
		case "thread/start":
			fmt.Printf(`{"id":%d,"result":{"thread":{"id":%q}}}`+"\n", req.ID, thread)
		case "turn/start":
			fmt.Printf(`{"id":%d,"result":{}}`+"\n", req.ID)
			writeScriptRollout(os.Getenv("CODEX_HOME"), thread, mode)
			emit := func(method, body string) {
				fmt.Printf(`{"method":%q,"params":{"threadId":%q,%s}}`+"\n", method, thread, body)
			}
			emit("turn/started", `"turn":{"id":"t"}`)
			emit("item/completed", `"item":{"type":"agentMessage","id":"msg","text":"hostname: not obtained"}`)
			emit("turn/completed", `"turn":{"id":"t","status":"completed"}`)
		default:
			fmt.Printf(`{"id":%d,"result":{}}`+"\n", req.ID)
		}
	}
}

func writeScriptRollout(home, thread, mode string) {
	var lines []string
	add := func(kind string, payload map[string]any) {
		line, err := json.Marshal(map[string]any{"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "type": kind, "payload": payload})
		if err != nil {
			panic(err)
		}
		lines = append(lines, string(line))
	}
	item := func(payload map[string]any) { add("response_item", payload) }
	exec := func(call, input string, output any) {
		item(map[string]any{"type": "custom_tool_call", "name": "exec", "call_id": call, "input": input})
		item(map[string]any{"type": "custom_tool_call_output", "call_id": call, "output": output})
	}
	wait := func(call, cell, output string) {
		item(map[string]any{"type": "function_call", "name": "wait", "call_id": call, "arguments": fmt.Sprintf(`{"cell_id":%q}`, cell)})
		item(map[string]any{"type": "function_call_output", "call_id": call, "output": output})
	}
	items := func(text string) any { return []map[string]string{{"type": "input_text", "text": text}} }

	add("session_meta", map[string]any{"id": thread})
	add("event_msg", map[string]any{"type": "task_started"})
	exec("c1", `await tools.exec_command({cmd:"hostname"})`, "Script running with cell ID 1\nWall time 31.0 seconds\nOutput:\n")
	wait("w1", "1", "Script running with cell ID 1\nWall time 61.0 seconds\nOutput:\n")
	// Listing the available tools runs no tool and must not count as a receipt.
	exec("c2", `text(ALL_TOOLS.map(t=>t.name))`, items("Script completed\nWall time 0.0 seconds\nOutput:\n"))
	exec("c3", `await eval(load("run"))("hostname")`, "Script running with cell ID 2\nWall time 5.0 seconds\nOutput:\n")
	if mode == "one-receipt" {
		wait("w2", "2", "Script completed\nWall time 1.0 seconds\nOutput:\nhost\n")
	}

	dir := filepath.Join(home, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		panic(err)
	}
	path := filepath.Join(dir, "rollout-2026-01-02T03-04-05-"+thread+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		panic(err)
	}
}

func TestCodexTurnWithoutToolReceiptIsNotCompleted(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for mode, want := range map[string]string{"no-receipt": "failed", "one-receipt": "completed"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			cfg := Config{Logger: slog.Default(), Env: map[string]string{"MULTICA_TEST_CODEX_SCRIPTS": mode, "CODEX_HOME": dir}}
			res, _ := executeFakeCodexCollectingMessagesWithConfig(t, self, cfg, ExecOptions{Cwd: dir, Timeout: 15 * time.Second}, 20*time.Second)
			t.Logf("status=%s error=%q", res.Status, res.Error)
			if res.Status != want {
				t.Fatalf("status = %q, want %q (error %q)", res.Status, want, res.Error)
			}
			if want != "failed" {
				return
			}
			if !strings.Contains(res.Error, "2 tool script(s) still running") {
				t.Errorf("error = %q", res.Error)
			}
			// The server auto-retries by reason; commands that may still have
			// side effects must land in a reason it does not retry.
			if reason := taskfailure.Classify(res.Error); reason != taskfailure.ReasonAgentUnknown {
				t.Errorf("failure reason = %q", reason)
			}
		})
	}
}
