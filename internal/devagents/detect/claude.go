//go:build yozoradev

package detect

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"
)

const (
	tailBytes = 256 << 10
	headBytes = 32 << 10
)

// claudeRecord is the part of a Claude Code log line this package reads.
// Message text is never decoded beyond block types and tool names.
type claudeRecord struct {
	Type          string    `json:"type"`
	Timestamp     time.Time `json:"timestamp"`
	Cwd           string    `json:"cwd"`
	Entrypoint    string    `json:"entrypoint"`
	IsSidechain   bool      `json:"isSidechain"`
	IsMeta        bool      `json:"isMeta"`
	Effort        string    `json:"effort"`
	PerTurnEffort string    `json:"perTurnEffort"`
	Message       *struct {
		Model      string          `json:"model"`
		StopReason string          `json:"stop_reason"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

type block struct {
	Type string `json:"type"`
	Name string `json:"name"`
	Text string `json:"text"`
}

// ClaudeSessions reads the Claude Code logs under root (~/.claude/projects)
// written within window of now, newest first.
func ClaudeSessions(root string, now time.Time, window time.Duration) []Session {
	var out []Session
	for _, c := range recentFiles([]string{filepath.Join(root, "*", "*.jsonl")}, now, window, 4, nil) {
		if s, ok := cachedRead(claudeSession, c.path, c.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func claudeSession(path string, mod time.Time) (Session, bool) {
	lines, err := readTail(path, tailBytes)
	if err != nil || len(lines) == 0 {
		return Session{}, false
	}
	s := Session{Tool: "Claude Code", Updated: mod, FromLog: true}
	for i := len(lines) - 1; i >= 0; i-- {
		var r claudeRecord
		if json.Unmarshal(lines[i], &r) != nil || r.IsSidechain || r.IsMeta {
			continue
		}
		if s.Model == "" && r.Type == "assistant" && r.Message != nil && !strings.HasPrefix(r.Message.Model, "<") {
			s.Model = r.Message.Model
			s.Effort = firstNonEmpty(r.PerTurnEffort, r.Effort)
		}
		if s.Project == "" && r.Cwd != "" {
			s.Project = folderName(r.Cwd)
		}
		if s.Surface == "" && r.Entrypoint != "" {
			s.Surface = claudeSurface(r.Entrypoint)
		}
		if s.Doing == Unknown {
			s.Doing = claudeDoing(r)
		}
		if s.Model != "" && s.Project != "" && s.Surface != "" && s.Doing != Unknown {
			break
		}
	}
	if s.Doing == Unknown {
		return Session{}, false
	}
	if head, err := readHead(path, headBytes); err == nil {
		for _, l := range head {
			var r claudeRecord
			if json.Unmarshal(l, &r) == nil && !r.Timestamp.IsZero() {
				s.Started = r.Timestamp
				break
			}
		}
	}
	return s, true
}

func claudeSurface(entry string) string {
	switch {
	case entry == "claude-desktop":
		return "desktop app"
	case entry == "cli":
		return "CLI"
	case strings.Contains(entry, "vscode"):
		return "VS Code"
	case strings.Contains(entry, "jetbrains"):
		return "JetBrains"
	case strings.HasPrefix(entry, "sdk"):
		return "Agent SDK"
	}
	return ""
}

// claudeDoing reads one record. Unknown means the record says nothing about the turn.
func claudeDoing(r claudeRecord) Doing {
	if r.Message == nil {
		return Unknown
	}
	switch r.Type {
	case "assistant":
		var blocks []block
		if json.Unmarshal(r.Message.Content, &blocks) != nil || len(blocks) == 0 {
			return Unknown
		}
		last := blocks[len(blocks)-1]
		switch {
		case last.Type == "tool_use":
			return toolDoing(last.Name)
		case r.Message.StopReason == "end_turn" || r.Message.StopReason == "stop_sequence":
			return Waiting
		case last.Type == "text":
			return Writing
		default:
			return Thinking
		}
	case "user":
		var text string
		if json.Unmarshal(r.Message.Content, &text) == nil {
			if strings.HasPrefix(text, "[Request interrupted by user") {
				return Waiting
			}
			return Thinking
		}
		var blocks []block
		if json.Unmarshal(r.Message.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "text" && strings.HasPrefix(b.Text, "[Request interrupted by user") {
					return Waiting
				}
			}
			return Thinking
		}
	}
	return Unknown
}

// toolDoing maps a tool name to what it does. The names come from Claude Code,
// Codex, Command Code, WorkBuddy, Cline (CLI and VS Code), Gemini CLI,
// Antigravity, opencode and MiMo Code, Hermes and Freebuff.
func toolDoing(name string) Doing {
	switch name {
	case "Edit", "MultiEdit", "Write", "NotebookEdit", "apply_patch",
		"write_file", "edit_file", "editor", "write_to_file", "replace_in_file", "apply_diff", "replace",
		"replace_file_content", "multi_replace_file_content", "edit", "write", "multiedit", "patch", "str_replace":
		return Editing
	case "Bash", "PowerShell", "BashOutput", "KillShell", "KillBash", "Monitor", "shell", "exec", "local_shell", "exec_command", "write_stdin",
		"shell_command", "powershell", "run_commands", "execute_command", "run_shell_command",
		"run_command", "send_command_input", "command_status", "bash", "terminal", "run_terminal_command":
		return Running
	case "Read", "Grep", "Glob", "LS", "read_file", "list_dir", "grep_files", "view_image",
		"read_directory", "glob", "grep", "read_files", "search_codebase", "list_files", "search_files",
		"list_code_definition_names", "list_directory", "read_many_files", "search_file_content",
		"view_file", "view_code_item", "grep_search", "find_by_name", "codebase_search", "read", "list",
		"code_search", "find_files":
		return Reading
	case "WebSearch", "WebFetch", "web_search", "web_fetch", "fetch_web_content", "google_web_search",
		"search_web", "read_url_content", "webfetch", "websearch", "web_extract", "read_docs":
		return Searching
	case "Agent", "Task", "Workflow", "spawn_agent",
		"invoke_subagent", "task", "delegate_task", "spawn_agents":
		return Delegating
	case "AskUserQuestion", "ExitPlanMode", "request_user_input", "ask_followup_question", "attempt_completion":
		return Waiting
	}
	return Tools
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
