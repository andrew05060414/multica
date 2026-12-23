package agent

import (
	"cmp"
	"strings"

	"github.com/multica-ai/multica/server/pkg/redact"
)

// The stdout reader owns these entries for one turn. A raw apply_patch call
// can fail before fileChange starts, or supply stderr after fileChange ends.
type codexPatch struct {
	raw     bool
	delta   strings.Builder
	pending *Message
}

func (c *codexClient) patch(id string) *codexPatch {
	if c.patches == nil {
		c.patches = make(map[string]*codexPatch)
	}
	if c.patches[id] == nil {
		c.patches[id] = &codexPatch{}
	}
	return c.patches[id]
}

func (c *codexClient) appendPatchDelta(id, delta string) {
	if id == "" || delta == "" {
		return
	}
	buf := &c.patch(id).delta
	// Keep enough for redaction and the daemon's 8 KiB preview, even when
	// the provider streams an entire file one fragment at a time.
	if left := codexPatchInputMaxBytes - buf.Len(); left > 0 {
		buf.WriteString(truncateUTF8(delta, left))
	}
}

func (c *codexClient) completePatch(id string, item map[string]any) {
	p := c.patches[id]
	delete(c.patches, id)
	if c.onMessage == nil {
		return
	}
	status := codexNormalizePatchStatus(extractNestedString(item, "status"))
	changes := codexNormalizeRawChanges(item["changes"])
	msg := Message{
		Type: MessageToolResult, Tool: "patch_apply", CallID: id,
		Output: codexPatchResultOutput(status, changes, "", ""),
	}
	if status == "failed" || status == "declined" {
		detail := cmp.Or(
			extractNestedString(item, "stderr"), extractNestedString(item, "error", "message"),
			extractNestedString(item, "error"), extractNestedString(item, "aggregatedOutput"),
			extractNestedString(item, "output"), extractNestedString(item, "stdout"),
		)
		if detail == "" && p != nil {
			detail = p.delta.String()
			if detail == "" && p.raw {
				// The v2 fileChange schema has no stderr. Wait only when
				// we actually saw a matching raw call.
				p.pending = &msg
				c.patches[id] = p
				return
			}
		}
		if detail = strings.TrimSpace(detail); detail != "" {
			msg.Output += "\n" + redact.Text(detail)
		}
	}
	c.onMessage(msg)
}

func (c *codexClient) handleRawPatch(item map[string]any) {
	id := extractNestedString(item, "call_id")
	if id == "" || c.onMessage == nil {
		return
	}
	switch item["type"] {
	case "custom_tool_call", "function_call":
		if item["name"] == "apply_patch" || codexExecCallsApplyPatch(item) {
			c.patch(id).raw = true
		}
	case "custom_tool_call_output", "function_call_output":
		p := c.patches[id]
		if p == nil || !p.raw {
			return
		}
		delete(c.patches, id)
		detail := codexScriptError(strings.TrimSpace(codexPatchText(item["output"])))
		if p.pending != nil {
			if detail != "" {
				p.pending.Output += "\n" + redact.Text(detail)
			}
			c.onMessage(*p.pending)
			return
		}
		// The wire format drops the success flag. Accept only known
		// pre-execution errors, never arbitrary model or shell output.
		if !strings.HasPrefix(detail, "apply_patch verification failed:") &&
			!strings.HasPrefix(detail, "failed to parse apply_patch:") &&
			!strings.HasPrefix(detail, "apply_patch handler received ") &&
			detail != "apply_patch is unavailable in this session" {
			return
		}
		c.onMessage(Message{Type: MessageToolUse, Tool: "patch_apply", CallID: id})
		c.onMessage(Message{Type: MessageToolResult, Tool: "patch_apply", CallID: id, Output: editFailureOutput(detail)})
	}
}

// Code mode wraps nested tools in a JavaScript "exec" call, so apply_patch
// never appears as its own raw call.
func codexExecCallsApplyPatch(item map[string]any) bool {
	if item["name"] != "exec" {
		return false
	}
	input := cmp.Or(extractNestedString(item, "input"), extractNestedString(item, "arguments"))
	return strings.Contains(input, "tools.apply_patch(")
}

// A failed exec script reports "Script failed ... Script error:\n<error>".
// Return the nested error so the known-prefix check below still applies.
func codexScriptError(detail string) string {
	if !strings.HasPrefix(detail, "Script failed") {
		return detail
	}
	const marker = "Script error:"
	if i := strings.LastIndex(detail, marker); i >= 0 {
		return strings.TrimSpace(detail[i+len(marker):])
	}
	return detail
}

func codexPatchText(output any) string {
	if text, ok := output.(string); ok {
		return text
	}
	blocks, _ := output.([]any)
	var parts []string
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		if block["type"] == "input_text" || block["type"] == "text" {
			parts = append(parts, extractNestedString(block, "text"))
		}
	}
	return strings.Join(parts, "\n")
}

// A cancelled turn or an older server may never send the raw output.
func (c *codexClient) flushPatchResults() {
	for _, p := range c.patches {
		if p.pending != nil && c.onMessage != nil {
			c.onMessage(*p.pending)
		}
	}
	c.patches = nil
}
