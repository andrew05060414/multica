package agent

// codexFallbackGuard is armed only for a fresh turn. Observe the wire before
// filtering, coalescing or dropping messages. A missing tool message in the
// public stream is not proof that the tool never ran. Protected by hookMu.
type codexFallbackGuard struct {
	threadID string
	turnID   string
	blocked  bool
	reason   string
}

func (g *codexFallbackGuard) observe(method string, params map[string]any) {
	if g.blocked {
		return
	}
	switch method {
	case "account/rateLimits/updated", "thread/status/changed":
		return
	}
	if params["threadId"] != g.threadID || g.threadID == "" || g.reason != "" {
		g.blocked = true
		return
	}
	switch method {
	case "turn/started":
		if g.turnID == "" {
			g.turnID = extractNestedString(params, "turn", "id")
			if g.turnID != "" {
				return
			}
		}
	case "item/started", "item/completed":
		if extractNestedString(params, "item", "type") == "userMessage" {
			return
		}
	case "error":
		if params["willRetry"] == false && codexCapacityError(params) != "" {
			return
		}
	case "turn/completed":
		turn, _ := params["turn"].(map[string]any)
		if g.turnID != "" && turn["id"] == g.turnID && turn["status"] == "failed" {
			items, ok := turn["items"].([]any)
			if !ok && turn["items"] != nil {
				break
			}
			for _, item := range items {
				entry, _ := item.(map[string]any)
				if entry["type"] != "userMessage" {
					g.blocked = true
					return
				}
			}
			g.reason = codexCapacityError(turn)
			if g.reason != "" {
				return
			}
		}
	}
	g.blocked = true
}

// Never infer permission to replay from free-form error text or stderr.
func codexCapacityError(event map[string]any) string {
	code := extractNestedString(event, "error", "codexErrorInfo")
	switch code {
	case "usageLimitExceeded", "serverOverloaded":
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
