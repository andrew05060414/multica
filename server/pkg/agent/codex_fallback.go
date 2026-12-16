package agent

import "strings"

// codexFallbackGuard is armed only for a fresh turn. Observe the wire before
// filtering, coalescing or dropping messages. A missing tool message in the
// public stream is not proof that the tool never ran. Protected by hookMu.
type codexFallbackGuard struct {
	threadID      string
	turnID        string
	terminalError string
	blocked       bool
	reason        string
}

func (g *codexFallbackGuard) observe(method string, params map[string]any) {
	if g.blocked || method == "account/rateLimits/updated" {
		return
	}
	if params["threadId"] != g.threadID || g.threadID == "" {
		g.blocked = true
		return
	}
	// Codex 0.178 publishes unread state even for a refused turn. These
	// thread notifications can also arrive during graceful shutdown.
	// The daemon's thread/name/set acknowledgement may race turn/start.
	if method == "thread/status/changed" || method == "thread/readState/changed" || method == "thread/name/updated" {
		return
	}
	if g.reason != "" {
		g.blocked = true
		return
	}
	switch method {
	case "warning":
		// Gateway model names may be absent from the local model catalog.
		msg, _ := params["message"].(string)
		if g.turnID == "" && strings.HasPrefix(msg, "Model metadata for `") && strings.HasSuffix(msg, "` not found. Defaulting to fallback metadata; this can degrade performance and cause issues.") {
			return
		}
	case "turn/started":
		turn, _ := params["turn"].(map[string]any)
		if g.turnID == "" && codexInactiveItems(turn) {
			g.turnID = extractNestedString(params, "turn", "id")
			if g.turnID != "" {
				return
			}
		}
	case "item/started", "item/completed":
		if g.turnID != "" && params["turnId"] == g.turnID && g.terminalError == "" && extractNestedString(params, "item", "type") == "userMessage" {
			return
		}
	case "error":
		if g.turnID != "" && params["turnId"] == g.turnID && g.terminalError == "" && params["willRetry"] == false {
			g.terminalError = codexCapacityError(params)
			if g.terminalError != "" {
				return
			}
		}
	case "turn/completed":
		turn, _ := params["turn"].(map[string]any)
		if g.turnID != "" && turn["id"] == g.turnID && turn["status"] == "failed" && codexInactiveItems(turn) {
			g.reason = codexCapacityError(turn)
			if g.reason != "" && (g.terminalError == "" || g.terminalError == g.reason) {
				return
			}
		}
	}
	g.blocked = true
}

func codexInactiveItems(turn map[string]any) bool {
	items, present := turn["items"]
	if !present {
		return true
	}
	entries, ok := items.([]any)
	for _, item := range entries {
		entry, _ := item.(map[string]any)
		if entry["type"] != "userMessage" {
			return false
		}
	}
	return ok
}

// Never infer permission to replay from free-form error text or stderr.
func codexCapacityError(event map[string]any) string {
	code := extractNestedString(event, "error", "codexErrorInfo")
	switch code {
	case "usageLimitExceeded", "serverOverloaded", "rateLimitExceeded":
		return code
	}
	return ""
}

func (c *codexClient) fallbackReason() string {
	c.hookMu.Lock()
	defer c.hookMu.Unlock()
	if g := c.fallbackGuard; g != nil && !g.blocked {
		return g.reason
	}
	return ""
}
