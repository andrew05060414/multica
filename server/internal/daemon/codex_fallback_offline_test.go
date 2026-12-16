package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Run a real app-server against loopback Responses fixtures. Codex 0.178
// maps a generic HTTP 429 to responseTooManyFailedAttempts, unlike an SSE
// rate_limit_exceeded or a typed usage_limit_reached response.
func TestCodexFallbackOffline(t *testing.T) {
	exe := os.Getenv("MULTICA_TEST_REAL_CODEX")
	if exe == "" {
		t.Skip("set MULTICA_TEST_REAL_CODEX to an absolute Codex executable path")
	}
	for _, tc := range []struct {
		code   string
		status int
		retry  bool
	}{
		{"usage_limit_reached", 429, true},
		{"server_is_overloaded", 200, true},
		{"rate_limit_exceeded", 429, false},
		{"insufficient_quota", 200, true},
		{"rate_limit_exceeded", 200, true},
		{"usage_not_included", 403, false},
		{"server_error", 200, false},
		{"partial", 200, false},
	} {
		t.Run(fmt.Sprintf("%s_%d", tc.code, tc.status), func(t *testing.T) {
			dir := t.TempDir()
			var mu sync.Mutex
			var models []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Model string }
				if r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&req) != nil {
					http.NotFound(w, r)
					return
				}
				mu.Lock()
				models = append(models, req.Model)
				mu.Unlock()
				if req.Model == "primary" && tc.status != 200 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, `{"error":{"type":%q,"code":%q,"message":"capacity"}}`, tc.code, tc.code)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(kind, fields string) { fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q,%s}\n\n", kind, kind, fields) }
				emit("response.created", `"response":{"id":"r"}`)
				if req.Model == "primary" {
					code := tc.code
					if code == "partial" {
						emit("response.output_item.done", `"item":{"type":"message","role":"assistant","id":"msg","content":[{"type":"output_text","text":"started"}]}`)
						code = "server_is_overloaded"
					}
					emit("response.failed", fmt.Sprintf(`"response":{"id":"r","status":"failed","error":{"code":%q,"message":"capacity"}}`, code))
					return
				}
				emit("response.output_item.done", `"item":{"type":"message","role":"assistant","id":"msg","content":[{"type":"output_text","text":"ok"}]}`)
				emit("response.completed", `"response":{"id":"r","status":"completed"}`)
			}))
			defer server.Close()
			config := fmt.Sprintf(`model_provider="offline"
check_for_update_on_startup=false
[analytics]
enabled=false
[model_providers.offline]
name="offline"
base_url="%s/v1"
wire_api="responses"
request_max_retries=0
stream_max_retries=0
`, server.URL)
			if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			pool := agent.NewWarmSessionPool(agent.WarmSessionPoolConfig{})
			defer pool.Close()
			cfg := agent.Config{ExecutablePath: exe, WarmPool: pool, Logger: slog.Default(), Env: map[string]string{"CODEX_HOME": dir, "MULTICA_AGENT_ID": "", "MULTICA_TASK_ID": ""}}
			var task Task
			if err := json.Unmarshal([]byte(`{"agent":{"model":"primary","runtime_config":{"codex_fallback":{"from":"primary","to":"backup"}}}}`), &task); err != nil {
				t.Fatal(err)
			}
			backend, err := agent.ResolveBackend("codex", cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			model := task.Agent.Model
			session, err := backend.Execute(ctx, "prompt", agent.ExecOptions{ThreadName: "Offline review", Cwd: dir, Model: model, CodexFallbackModel: codexFallbackModel(task, "codex", model), Timeout: 30 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			var pins []string
			for msg := range session.Messages {
				if msg.SessionID != "" {
					pins = append(pins, msg.SessionID)
				}
			}
			res := <-session.Result
			mu.Lock()
			defer mu.Unlock()
			t.Logf("calls=%v status=%s err=%s pins=%v", models, res.Status, res.Error, pins)
			if tc.retry {
				if !slices.Equal(models, []string{"primary", "backup"}) || res.Status != "completed" || res.Output != "ok" {
					t.Fatalf("expected one successful fallback, got %+v", res)
				}
				if len(pins) == 0 || slices.ContainsFunc(pins, func(id string) bool { return id != res.SessionID }) {
					t.Fatalf("expected only the final session %q, got %v", res.SessionID, pins)
				}
			} else if !slices.Equal(models, []string{"primary"}) || res.Status != "failed" {
				t.Fatalf("expected only a failed primary, got %+v", res)
			}
		})
	}
}
