package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Re-execute the test binary as an app-server, including on Windows.
func runFallbackCodexFixture(mode string) {
	scanner := bufio.NewScanner(os.Stdin)
	var model string
	for scanner.Scan() {
		var req struct {
			ID     int
			Method string
			Params struct{ Model string }
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == 0 {
			continue
		}
		switch req.Method {
		case "thread/start", "thread/resume":
			model = req.Params.Model
			f, err := os.OpenFile(os.Getenv("MULTICA_TEST_RPC_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
			if err != nil {
				panic(err)
			}
			fmt.Fprintln(f, model)
			f.Close()
			fmt.Printf(`{"id":%d,"result":{"thread":{"id":%q}}}`+"\n", req.ID, model)
		case "turn/start":
			fmt.Printf(`{"id":%d,"result":{}}`+"\n", req.ID)
			emit := func(method, body string) {
				fmt.Printf(`{"method":%q,"params":{"threadId":%q,%s}}`+"\n", method, model, body)
			}
			if mode == "quota" {
				emit("thread/name/updated", `"threadName":"review"`)
				emit("warning", "\"message\":\"Model metadata for `primary` not found. Defaulting to fallback metadata; this can degrade performance and cause issues.\"")
			}
			emit("turn/started", `"turn":{"id":"t"}`)
			if model == "backup" && mode != "exhausted" {
				emit("item/completed", `"item":{"type":"agentMessage","id":"msg","text":"ok"}`)
				emit("turn/completed", `"turn":{"id":"t","status":"completed"}`)
				continue
			}
			code := "usageLimitExceeded"
			switch mode {
			case "wrong-turn":
				emit("error", `"turnId":"other","willRetry":false,"error":{"codexErrorInfo":"usageLimitExceeded"}`)
			case "wrong-item":
				emit("item/completed", `"turnId":"other","item":{"type":"userMessage"}`)
			case "malformed-id":
				fmt.Println(`{"id":42}`)
			case "mixed":
				emit("error", `"turnId":"t","willRetry":false,"error":{"codexErrorInfo":"serverOverloaded"}`)
			case "quota":
				emit("item/completed", `"turnId":"t","item":{"type":"userMessage","id":"user"}`)
				emit("error", `"turnId":"t","willRetry":false,"error":{"message":"usage limit","codexErrorInfo":"usageLimitExceeded"}`)
				emit("thread/readState/changed", `"readState":{"firstUnread":{"turnId":"t","type":"turn"}}`)
			case "malformed":
				fmt.Println(`{"method":"item/started"`)
			case "summary":
				emit("turn/completed", `"turn":{"id":"t","status":"failed","items":[{"type":"fileChange"}],"error":{"message":"usage limit","codexErrorInfo":"usageLimitExceeded"}}`)
				continue
			case "budget":
				code = "sessionBudgetExceeded"
			case "tool":
				emit("item/started", `"item":{"type":"commandExecution","id":"tool","command":"fake"}`)
			case "unknown":
				emit("item/newActivity", `"turnId":"t"`)
			case "text":
				emit("item/agentMessage/delta", `"itemId":"a","delta":"started"`)
			case "denied":
				code = "unauthorized"
			case "overload":
				code = "serverOverloaded"
			case "interrupted":
				emit("turn/completed", `"turn":{"id":"t","status":"interrupted"}`)
				continue
			}
			emit("turn/completed", fmt.Sprintf(`"turn":{"id":"t","status":"failed","error":{"message":"429 usage limit","codexErrorInfo":%q}}`, code))
		default:
			fmt.Printf(`{"id":%d,"result":{}}`+"\n", req.ID)
		}
	}
}

func TestCodexFallback(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"quota", "overload", "exhausted", "disabled", "resume", "tool", "unknown", "text", "denied", "interrupted", "malformed", "summary", "budget", "unreaped", "wrong-turn", "wrong-item", "mixed", "malformed-id"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "unreaped" {
				codexCleanupConfirmationOverride.Store(-1)
				t.Cleanup(func() { codexCleanupConfirmationOverride.Store(0) })
			}
			dir := t.TempDir()
			logPath := filepath.Join(dir, "calls")
			cfg := Config{Logger: slog.Default(), Env: map[string]string{"MULTICA_TEST_CODEX_FALLBACK": mode, "MULTICA_TEST_RPC_LOG": logPath, "CODEX_HOME": dir}}
			opts := ExecOptions{Cwd: dir, Model: "primary", CodexFallbackModel: "backup", Timeout: 15 * time.Second}
			if mode == "disabled" {
				opts.CodexFallbackModel = ""
			}
			if mode == "resume" {
				opts.ResumeSessionID = "primary"
			}
			res, messages := executeFakeCodexCollectingMessagesWithConfig(t, self, cfg, opts, 20*time.Second)
			calls, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("%v: %+v", err, res)
			}
			want := "primary\n"
			if mode == "quota" || mode == "overload" || mode == "exhausted" {
				want += "backup\n"
				for _, m := range messages {
					if m.SessionID == "primary" {
						t.Fatal("failed session escaped")
					}
				}
				if res.SessionID != "backup" {
					t.Errorf("wrong session: %+v", res)
				}
			}
			if string(calls) != want {
				t.Errorf("calls = %q, want %q", calls, want)
			}
			if mode == "quota" || mode == "overload" {
				if res.Status != "completed" || res.Output != "ok" {
					t.Errorf("unexpected result: %+v", res)
				}
			} else if res.Status == "completed" {
				t.Errorf("unexpected success: %+v", res)
			}
		})
	}
}
