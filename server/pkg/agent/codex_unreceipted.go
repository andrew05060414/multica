package agent

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"time"
)

// Codex code mode runs tools from a script. A script that has not returned yet
// is reported as "Script running with cell ID N" and collected later through the
// wait tool. None of this reaches the app-server item notifications while a
// command is still starting, so a turn can end "completed" although no tool ever
// answered. The session rollout is the only record of it.

const (
	codexScriptRunningPrefix    = "Script running with cell ID "
	codexScriptCompletedPrefix  = "Script completed"
	codexScriptTerminatedPrefix = "Script terminated"
)

type codexRolloutToolRecord struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type      string          `json:"type"`
		Name      string          `json:"name"`
		CallID    string          `json:"call_id"`
		Input     string          `json:"input"`
		Arguments string          `json:"arguments"`
		Output    json.RawMessage `json:"output"`
	} `json:"payload"`
}

// codexUnansweredToolScripts looks at the latest turn since startTime and
// counts the tool scripts that never returned a result: still running, or
// terminated by the model. unanswered are those with no tool result from any
// script started after them, so nothing backs whatever the turn said last.
// superseded are the rest: the agent got a later result and moved on. A turn
// that ran no tool has neither, as does a missing or unreadable rollout.
func codexUnansweredToolScripts(startTime time.Time, codexHome, threadID string) (unanswered, superseded int) {
	root := codexSessionRoot(codexHome)
	if root == "" {
		return 0, 0
	}
	var latest string
	var latestMod time.Time
	for _, path := range findCodexSessionRollouts(root, threadID) {
		info, err := os.Stat(path)
		if err != nil || info.ModTime().Before(startTime) {
			continue
		}
		if latest == "" || info.ModTime().After(latestMod) {
			latest, latestMod = path, info.ModTime()
		}
	}
	if latest == "" {
		return 0, 0
	}
	f, err := os.Open(latest)
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	var scripts codexScriptTracker
	// Rollout lines carry whole tool outputs, so no line length is assumed.
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		var record codexRolloutToolRecord
		if len(line) > 0 && json.Unmarshal(line, &record) == nil && !record.Timestamp.Before(startTime) {
			scripts.observe(record)
		}
		if readErr != nil {
			break
		}
	}
	return scripts.count()
}

type codexScript struct {
	order     int
	usesTools bool
}

type codexScriptTracker struct {
	// exec and waitCell are keyed by call ID, unreturned by cell ID.
	exec       map[string]codexScript
	waitCell   map[string]string
	unreturned map[string]codexScript
	started    int
	// lastReturned is the start order of the newest tool script that returned.
	lastReturned int
}

func (s *codexScriptTracker) observe(record codexRolloutToolRecord) {
	p := record.Payload
	if record.Type == "event_msg" && p.Type == "task_started" {
		*s = codexScriptTracker{}
		return
	}
	if record.Type != "response_item" {
		return
	}
	if s.exec == nil {
		s.exec, s.waitCell, s.unreturned = map[string]codexScript{}, map[string]string{}, map[string]codexScript{}
	}
	switch p.Type {
	case "custom_tool_call":
		if p.Name == "exec" {
			s.started++
			s.exec[p.CallID] = codexScript{order: s.started, usesTools: codexScriptUsesTools(p.Input)}
		}
	case "function_call":
		if p.Name == "wait" {
			var args struct {
				CellID string `json:"cell_id"`
			}
			if json.Unmarshal([]byte(p.Arguments), &args) == nil {
				s.waitCell[p.CallID] = args.CellID
			}
		}
	case "custom_tool_call_output", "function_call_output":
		status := codexScriptStatus(p.Output)
		cell, stillRunning := strings.CutPrefix(status, codexScriptRunningPrefix)
		if script, ok := s.exec[p.CallID]; ok {
			if stillRunning {
				s.unreturned[strings.TrimSpace(cell)] = script
			} else {
				s.returned(script, status)
			}
			return
		}
		waited := s.waitCell[p.CallID]
		script, ok := s.unreturned[waited]
		// A terminated script stays unreturned: nothing came back from it.
		if !ok || stillRunning || strings.HasPrefix(status, codexScriptTerminatedPrefix) {
			return
		}
		delete(s.unreturned, waited)
		s.returned(script, status)
	}
}

func (s *codexScriptTracker) returned(script codexScript, status string) {
	if script.usesTools && strings.HasPrefix(status, codexScriptCompletedPrefix) {
		s.lastReturned = max(s.lastReturned, script.order)
	}
}

func (s *codexScriptTracker) count() (unanswered, superseded int) {
	for _, script := range s.unreturned {
		switch {
		case !script.usesTools:
		case script.order > s.lastReturned:
			unanswered++
		default:
			superseded++
		}
	}
	return unanswered, superseded
}

// codexScriptUsesTools reports whether a code-mode script calls a tool, either
// directly or through a helper it stored in an earlier script.
func codexScriptUsesTools(input string) bool {
	return strings.Contains(input, "tools.") || strings.Contains(input, "load(")
}

// codexScriptStatus returns the first line of a tool output, which is either a
// plain string or a list of content items.
func codexScriptStatus(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var items []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &items) != nil || len(items) == 0 {
			return ""
		}
		text = items[0].Text
	}
	line, _, _ := strings.Cut(text, "\n")
	return line
}
