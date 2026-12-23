package agent

import (
	"slices"
	"testing"
)

func TestCodexPatchResultsMatchOnlyCurrentCall(t *testing.T) {
	t.Parallel()
	c, _, _ := newTestCodexClient(t)
	c.notificationProtocol = "raw"
	gate := &codexTurnNotificationGate{}
	gate.arm()
	c.acceptNotification = gate.accept
	var got []string
	c.onMessage = func(m Message) {
		if m.Type == MessageToolResult {
			got = append(got, m.CallID+" "+m.Output)
		}
	}
	c.handleLine(`{"method":"turn/started","params":{"turn":{"id":"t"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"function_call","name":"apply_patch","call_id":"a"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"function_call","name":"exec_command","call_id":"b"}}}`)
	c.handleLine(`{"method":"item/completed","params":{"item":{"type":"fileChange","id":"a","status":"failed"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"other","item":{"type":"function_call_output","call_id":"a","output":"stale"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"function_call_output","call_id":"b","output":"apply_patch verification failed: unrelated"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"function_call_output","call_id":"a","output":[{"type":"input_text","text":"permission denied"}]}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"function_call_output","call_id":"a","output":"apply_patch verification failed: duplicate"}}}`)
	c.handleLine(`{"method":"item/fileChange/outputDelta","params":{"itemId":"c","delta":"discard"}}`)
	c.handleLine(`{"method":"item/completed","params":{"item":{"type":"fileChange","id":"c","status":"completed"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call","name":"apply_patch","call_id":"d"}}}`)
	c.handleLine(`{"method":"item/completed","params":{"item":{"type":"fileChange","id":"d","status":"failed"}}}`)
	c.handleLine(`{"method":"turn/completed","params":{"turn":{"id":"t","status":"completed"}}}`)
	if want := []string{"a failed\npermission denied", "c completed", "d failed"}; !slices.Equal(got, want) {
		t.Fatalf("patch results = %q, want %q", got, want)
	}
}

// Codex code mode runs apply_patch inside a JavaScript "exec" call. These
// items mirror a real rollout from Codex 0.168.
func TestCodexPatchFailureInsideCodeModeExec(t *testing.T) {
	t.Parallel()
	c, _, _ := newTestCodexClient(t)
	c.notificationProtocol = "raw"
	gate := &codexTurnNotificationGate{}
	gate.arm()
	c.acceptNotification = gate.accept
	var got []string
	c.onMessage = func(m Message) {
		if m.Type == MessageToolUse || m.Type == MessageToolResult {
			got = append(got, string(m.Type)+" "+m.CallID+" "+m.Output)
		}
	}
	c.handleLine(`{"method":"turn/started","params":{"turn":{"id":"t"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call","status":"completed","call_id":"x","name":"exec","input":"const r = await tools.apply_patch(\"*** Begin Patch\\n*** Update File: /tmp/p/probe.txt\\n@@\\n-this line does not exist\\n+x\\n*** End Patch\");\ntext(r);\n"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call_output","call_id":"x","output":[{"type":"input_text","text":"Script failed\nWall time 0.1 seconds\nOutput:\n"},{"type":"input_text","text":"Script error:\napply_patch verification failed: Failed to find expected lines in /tmp/p/probe.txt:\nthis line does not exist"}]}}}`)
	// Other exec scripts and unrelated script errors stay out of the transcript.
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call","call_id":"y","name":"exec","input":"text(await tools.exec_command({cmd:\"ls\"}));"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call_output","call_id":"y","output":"Script failed\nScript error:\napply_patch verification failed: not a patch"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call","call_id":"z","name":"exec","input":"await tools.apply_patch(p); throw new Error(\"later\");"}}}`)
	c.handleLine(`{"method":"rawResponseItem/completed","params":{"turnId":"t","item":{"type":"custom_tool_call_output","call_id":"z","output":"Script failed\nScript error:\nError: later"}}}`)
	c.handleLine(`{"method":"turn/completed","params":{"turn":{"id":"t","status":"completed"}}}`)
	want := []string{
		"tool-use x ",
		"tool-result x failed\napply_patch verification failed: Failed to find expected lines in /tmp/p/probe.txt:\nthis line does not exist",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("messages = %q, want %q", got, want)
	}
}
