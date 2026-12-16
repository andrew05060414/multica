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
	codexScriptRunningPrefix   = "Script running with cell ID "
	codexScriptCompletedPrefix = "Script completed"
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

// codexUnreceiptedToolScripts returns how many tool scripts were still running
// when the latest turn since startTime ended, provided that turn got no
// completed tool script at all. A turn that received at least one result and
// left another script behind returns 0: the agent had evidence to work from.
// A missing or unreadable rollout also returns 0.
func codexUnreceiptedToolScripts(startTime time.Time, codexHome, threadID string) int {
	root := codexSessionRoot(codexHome)
	if root == "" {
		return 0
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
		return 0
	}
	f, err := os.Open(latest)
	if err != nil {
		return 0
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
	return scripts.unreceipted()
}

type codexScriptTracker struct {
	// execInput and waitCell are keyed by call ID, running by cell ID. The
	// running value reports whether that script calls a tool.
	execInput map[string]string
	waitCell  map[string]string
	running   map[string]bool
	completed int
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
	if s.running == nil {
		s.execInput, s.waitCell, s.running = map[string]string{}, map[string]string{}, map[string]bool{}
	}
	switch p.Type {
	case "custom_tool_call":
		if p.Name == "exec" {
			s.execInput[p.CallID] = p.Input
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
		cell = strings.TrimSpace(cell)
		if input, ok := s.execInput[p.CallID]; ok {
			usesTools := codexScriptUsesTools(input)
			if stillRunning {
				s.running[cell] = usesTools
			} else if usesTools && strings.HasPrefix(status, codexScriptCompletedPrefix) {
				s.completed++
			}
		} else if waited, ok := s.waitCell[p.CallID]; ok && !stillRunning {
			usesTools, known := s.running[waited]
			if !known {
				return
			}
			delete(s.running, waited)
			if usesTools && strings.HasPrefix(status, codexScriptCompletedPrefix) {
				s.completed++
			}
		}
	}
}

func (s *codexScriptTracker) unreceipted() int {
	if s.completed > 0 {
		return 0
	}
	n := 0
	for _, usesTools := range s.running {
		if usesTools {
			n++
		}
	}
	return n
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
