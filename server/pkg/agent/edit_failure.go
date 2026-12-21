package agent

import (
	"encoding/json"
	"strings"

	"github.com/multica-ai/multica/server/pkg/redact"
)

func isEditTool(name string) bool {
	switch strings.ToLower(name) {
	case "edit", "edit_file", "editfile", "multi_edit", "multiedit", "patch", "apply_patch", "patch_apply", "write_file":
		return true
	}
	return false
}

// Only Output survives in the uploaded tool_result. Keep the failure marker
// ahead of the detail so it also survives the daemon's preview limit.
func editFailureOutput(detail string) string {
	if detail = strings.TrimSpace(detail); detail != "" {
		return "failed\n" + redact.Text(detail)
	}
	return "failed"
}

// Pi and Grok can send a string, a structured error, or text blocks. Do not
// upload the surrounding metadata or non-text content as part of the error.
func editErrorText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var result struct {
		Error   json.RawMessage
		Message string
		Content []json.RawMessage
	}
	if json.Unmarshal(raw, &result) != nil {
		return ""
	}
	if text := editBlockText(result.Content); text != "" {
		return text
	}
	if result.Message != "" {
		return result.Message
	}
	if json.Unmarshal(result.Error, &s) == nil {
		return s
	}
	var nested struct{ Message string }
	_ = json.Unmarshal(result.Error, &nested)
	return nested.Message
}

func editBlockText(blocks []json.RawMessage) string {
	var parts []string
	for _, raw := range blocks {
		var block struct{ Type, Text string }
		if json.Unmarshal(raw, &block) == nil && block.Type == "text" && block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}
