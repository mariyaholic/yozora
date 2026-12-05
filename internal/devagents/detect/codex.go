//go:build yozoradev

package detect

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

// codexRecord is the part of a Codex rollout line this package reads.
type codexRecord struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Payload   *struct {
		Type       string    `json:"type"`
		Name       string    `json:"name"`
		Role       string    `json:"role"`
		Model      string    `json:"model"`
		Effort     string    `json:"effort"`
		Cwd        string    `json:"cwd"`
		Originator string    `json:"originator"`
		Timestamp  time.Time `json:"timestamp"`
	} `json:"payload"`
}

// CodexSessions reads the Codex rollouts under root (~/.codex/sessions)
// written within window of now, newest first. Rollouts live in YYYY/MM/DD
// folders by start date, so only the last week of folders is listed.
func CodexSessions(root string, now time.Time, window time.Duration) []Session {
	var days []string
	for d := 0; d < 7; d++ {
		day := now.AddDate(0, 0, -d)
		days = append(days, filepath.Join(root, day.Format("2006"), day.Format("01"), day.Format("02"), "rollout-*.jsonl"))
	}
	var out []Session
	for _, c := range recentFiles(days, now, window, 4, nil) {
		if s, ok := cachedRead(codexSession, c.path, c.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func codexSession(path string, mod time.Time) (Session, bool) {
	lines, err := readTail(path, tailBytes)
	if err != nil || len(lines) == 0 {
		return Session{}, false
	}
	s := Session{Tool: "Codex", Updated: mod, FromLog: true}
	for i := len(lines) - 1; i >= 0; i-- {
		var r codexRecord
		if json.Unmarshal(lines[i], &r) != nil || r.Payload == nil {
			continue
		}
		if r.Type == "turn_context" {
			if s.Model == "" {
				s.Model = r.Payload.Model
				s.Effort = r.Payload.Effort
			}
			if s.Project == "" {
				s.Project = folderName(r.Payload.Cwd)
			}
		}
		if s.Doing == Unknown {
			s.Doing = codexDoing(r)
		}
		if s.Model != "" && s.Doing != Unknown {
			break
		}
	}
	if s.Doing == Unknown {
		return Session{}, false
	}
	if head, err := readHead(path, headBytes); err == nil {
		for _, l := range head {
			var r codexRecord
			if json.Unmarshal(l, &r) != nil || r.Payload == nil {
				continue
			}
			switch r.Type {
			case "session_meta":
				s.Started = r.Payload.Timestamp
				if s.Started.IsZero() {
					s.Started = r.Timestamp
				}
				s.Surface = codexSurface(r.Payload.Originator)
				if s.Project == "" {
					s.Project = folderName(r.Payload.Cwd)
				}
			case "turn_context":
				if s.Model == "" {
					s.Model = r.Payload.Model
					s.Effort = r.Payload.Effort
				}
			}
		}
	}
	return s, true
}

func codexSurface(originator string) string {
	o := strings.ToLower(originator)
	switch {
	case strings.Contains(o, "exec"):
		return "exec"
	case strings.Contains(o, "vscode"):
		return "VS Code"
	case strings.Contains(o, "desktop") || strings.Contains(o, "app"):
		return "desktop app"
	case strings.Contains(o, "cli"):
		return "CLI"
	}
	return ""
}

func codexDoing(r codexRecord) Doing {
	p := r.Payload
	switch r.Type {
	case "event_msg":
		switch p.Type {
		case "task_complete", "turn_aborted":
			return Waiting
		case "task_started", "user_message":
			return Thinking
		}
	case "response_item":
		switch p.Type {
		case "function_call", "custom_tool_call", "local_shell_call":
			return toolDoing(p.Name)
		case "web_search_call":
			return Searching
		case "function_call_output", "custom_tool_call_output", "reasoning":
			return Thinking
		case "message":
			if p.Role == "assistant" {
				return Writing
			}
			return Thinking
		}
	}
	return Unknown
}
