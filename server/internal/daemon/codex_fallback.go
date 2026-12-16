package daemon

import (
	"encoding/json"
	"regexp"
	"strings"
)

var codexModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// Bind the opt-in to the agent's explicit primary so a model change cannot
// silently inherit a previous route. Never read it from task text or env.
func codexFallbackModel(task Task, provider, model string) string {
	if provider != "codex" || task.Agent == nil || task.Agent.Model != model || model == "" ||
		task.ModelOverride != "" || task.PriorSessionID != "" || task.PriorSessionResumeUnavailable {
		return ""
	}
	var config map[string]json.RawMessage
	if json.Unmarshal(task.Agent.RuntimeConfig, &config) != nil {
		return ""
	}
	var route map[string]string
	if json.Unmarshal(config["codex_fallback"], &route) != nil || len(route) != 2 || route["from"] != model {
		return ""
	}
	// Like the primary, this is an explicit model ID on the same runtime.
	// A slash may name a gateway route and never selects a different backend.
	to := route["to"]
	if !codexModelID.MatchString(to) || strings.EqualFold(to, model) || strings.Contains(to, "//") || strings.Contains(to, "..") {
		return ""
	}
	return to
}
