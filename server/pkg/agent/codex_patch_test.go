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
