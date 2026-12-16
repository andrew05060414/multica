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
			countTurnStart(os.Getenv("CODEX_HOME"))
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

// countTurnStart records each prompt the fixture was asked to run, across
// processes, so a replay is visible.
func countTurnStart(home string) {
	f, err := os.OpenFile(filepath.Join(home, "turns"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	fmt.Fprintln(f, "turn")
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

	const (
		running    = "Script running with cell ID %s\nWall time 31.0 seconds\nOutput:\n"
		completed  = "Script completed\nWall time 1.0 seconds\nOutput:\nhost\n"
		terminated = "Script terminated\nWall time 0.0 seconds\nOutput:\n"
		direct     = `await tools.exec_command({cmd:"hostname"})`
		helper     = `await eval(load("run"))("hostname")`
	)
	stuck := func(call, cell string) {
		exec(call, direct, fmt.Sprintf(running, cell))
		wait(call+"-wait", cell, fmt.Sprintf(running, cell))
	}
	// Listing the available tools runs no tool, so it never counts as a result.
	listing := func() { exec("list", `text(ALL_TOOLS.map(t=>t.name))`, items(completed)) }

	add("session_meta", map[string]any{"id": thread})
	add("event_msg", map[string]any{"type": "task_started"})
	switch mode {
	case "no-tool":
	case "never-returned":
		stuck("c1", "1")
		listing()
		exec("c2", helper, fmt.Sprintf(running, "2"))
	case "later-result":
		stuck("c1", "1")
		exec("c2", helper, fmt.Sprintf(running, "2"))
		wait("w2", "2", completed)
	case "stuck-after-result":
		exec("c1", direct, items(completed))
		stuck("c2", "2")
		listing()
	case "terminated":
		stuck("c1", "1")
		wait("w1", "1", terminated)
	default:
		panic(mode)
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
	for _, tc := range []struct {
		mode       string
		unanswered int
	}{
		{"no-tool", 0},
		{"never-returned", 2},
		{"later-result", 0},
		{"stuck-after-result", 1},
		{"terminated", 1},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			cfg := Config{Logger: slog.Default(), Env: map[string]string{"MULTICA_TEST_CODEX_SCRIPTS": tc.mode, "CODEX_HOME": dir}}
			res, _ := executeFakeCodexCollectingMessagesWithConfig(t, self, cfg, ExecOptions{Cwd: dir, Timeout: 15 * time.Second}, 20*time.Second)
			t.Logf("status=%s error=%q", res.Status, res.Error)
			turns, err := os.ReadFile(filepath.Join(dir, "turns"))
			if err != nil || string(turns) != "turn\n" {
				t.Errorf("prompt must run exactly once, got %q (%v)", turns, err)
			}
			if tc.unanswered == 0 {
				if res.Status != "completed" || res.Error != "" {
					t.Fatalf("status = %q, want completed (error %q)", res.Status, res.Error)
				}
				return
			}
			if res.Status != "failed" || !strings.Contains(res.Error, fmt.Sprintf("%d tool script(s)", tc.unanswered)) {
				t.Fatalf("status = %q error = %q, want failed with %d", res.Status, res.Error, tc.unanswered)
			}
			// The server auto-retries by reason; commands that may still have
			// side effects must land in a reason it does not retry.
			if reason := taskfailure.Classify(res.Error); reason != taskfailure.ReasonAgentUnknown {
				t.Errorf("failure reason = %q", reason)
			}
		})
	}
}
