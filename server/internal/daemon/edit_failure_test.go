package daemon

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// Run this test binary as the CLI so even Windows exercises the real adapter,
// result selection, and daemon upload without an installed agent or account.
func TestEditFailureCLI(t *testing.T) {
	if flag.Arg(0) != "edit-fixture" {
		return
	}
	if flag.Arg(1) == "claude" {
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Edit","id":"a","input":{}}]}}`)
		fmt.Println(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"No matching lines","is_error":true}]}}`)
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"done"}`)
		return
	}
	if flag.Arg(1) == "pi" {
		io.Copy(io.Discard, os.Stdin)
		fmt.Println(`{"type":"tool_execution_start","toolCallId":"p","toolName":"edit","args":{}}`)
		fmt.Println(`{"type":"tool_execution_end","toolCallId":"p","toolName":"edit","isError":true,"result":{"content":[{"type":"text","text":"Could not find exact text"}]}}`)
		fmt.Println(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"done"}}`)
		fmt.Println(`{"type":"turn_end","message":{"role":"assistant","stopReason":"stop"}}`)
		return
	}
	var rawEvents bool
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     *int
			Method string
			Params struct{ ExperimentalRawEvents bool }
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		if req.ID == nil {
			continue
		}
		reply := func(result string) { fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":%s}`+"\n", *req.ID, result) }
		switch req.Method {
		case "initialize":
			reply(`{"protocolVersion":1,"authMethods":[{"id":"cached_token"}]}`)
		case "session/new":
			reply(`{"sessionId":"s"}`)
		case "session/prompt":
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"g","name":"Edit","parameters":{}}}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"g","status":"failed","error":{"message":"No matching lines"}}}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}`)
			reply(`{"stopReason":"end_turn"}`)
			return
		case "thread/start":
			rawEvents = req.Params.ExperimentalRawEvents
			reply(`{"thread":{"id":"s"}}`)
		case "turn/start":
			reply(`{"turn":{"id":"t"}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"s","turn":{"id":"t"}}}`)
			if rawEvents {
				fmt.Println(`{"jsonrpc":"2.0","method":"rawResponseItem/completed","params":{"threadId":"s","turnId":"t","item":{"type":"custom_tool_call","name":"apply_patch","call_id":"v"}}}`)
				fmt.Println(`{"jsonrpc":"2.0","method":"rawResponseItem/completed","params":{"threadId":"s","turnId":"t","item":{"type":"custom_tool_call_output","call_id":"v","output":"apply_patch verification failed: missing context"}}}`)
			}
			fmt.Println(`{"jsonrpc":"2.0","method":"item/started","params":{"item":{"type":"fileChange","id":"c","changes":[]}}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"item/fileChange/outputDelta","params":{"itemId":"c","delta":"hunk failed"}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"item/completed","params":{"item":{"type":"fileChange","id":"c","status":"failed","changes":[]}}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"item/started","params":{"item":{"type":"fileChange","id":"long","changes":[]}}}`)
			fmt.Printf(`{"jsonrpc":"2.0","method":"item/fileChange/outputDelta","params":{"itemId":"long","delta":"%s"}}`+"\n", strings.Repeat("界", 4000))
			fmt.Println(`{"jsonrpc":"2.0","method":"item/completed","params":{"item":{"type":"fileChange","id":"long","status":"failed","changes":[]}}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"item/completed","params":{"item":{"type":"agentMessage","id":"m","text":"done","phase":"final_answer"}}}`)
			fmt.Println(`{"jsonrpc":"2.0","method":"turn/completed","params":{"turn":{"id":"t","status":"completed"}}}`)
			return
		default:
			reply(`{}`)
		}
	}
}

func TestExecuteAndDrain_EditFailureTranscript(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider, tool string
		want           []string
	}{
		{"codex", "patch_apply", []string{"failed\napply_patch verification failed: missing context", "failed\nhunk failed", "truncated"}},
		{"pi", "edit", []string{"failed\nCould not find exact text"}},
		{"grok", "edit_file", []string{"failed\nNo matching lines"}},
		// Claude stores the JSON-encoded content, including the quotes.
		{"claude", "Edit", []string{`"No matching lines"`}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			d, rec := newTranscriptRecorder(t)
			backend, err := agent.New(tc.provider, agent.Config{
				ExecutablePath: exe,
				LaunchPrefix:   []string{"-test.run=^TestEditFailureCLI$", "edit-fixture", tc.provider},
			})
			if err != nil {
				t.Fatal(err)
			}
			opts := agent.ExecOptions{Cwd: t.TempDir(), Timeout: 10 * time.Second}
			result, _, err := d.executeAndDrain(t.Context(), backend, "test", opts,
				slog.Default(), "task-edit", "", new(atomic.Int32))
			if err != nil || result.Status != "completed" || result.Output != "done" {
				t.Fatalf("run = %+v, err = %v", result, err)
			}
			var got []string
			rows := rec.snapshot()
			slices.SortFunc(rows, func(a, b TaskMessageData) int { return a.Seq - b.Seq })
			// Use a fixed timestamp so JSON sizes are comparable across runs.
			for i, row := range rows {
				rows[i].CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
				if row.Type == "tool_result" {
					if row.Tool != tc.tool {
						t.Errorf("tool = %q, want %q", row.Tool, tc.tool)
					}
					if row.OutputTruncated != nil && *row.OutputTruncated {
						t.Logf("truncated bytes=%d", len(row.Output))
						if row.Output != "failed\n"+strings.Repeat("界", 2728) {
							t.Errorf("unexpected preview of %d bytes", len(row.Output))
						}
						got = append(got, "truncated")
						continue
					}
					got = append(got, row.Output)
					t.Logf("output=%q bytes=%d", row.Output, len(row.Output))
				}
			}
			data, err := json.Marshal(rows)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%d transcript rows, %d JSON bytes", len(rows), len(data))
			if !slices.Equal(got, tc.want) {
				t.Errorf("tool outputs = %q, want %q", got, tc.want)
			}
		})
	}
}
