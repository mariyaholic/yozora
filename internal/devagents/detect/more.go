//go:build yozoradev

package detect

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// maxWholeFile caps the size of a session file read in full (Cline, Gemini CLI).
const maxWholeFile = 16 << 20

type recentFile struct {
	path string
	mod  time.Time
}

// recentFiles lists the files matching the patterns that changed within window
// of now, newest first, at most n of them. keep, when set, filters the paths.
func recentFiles(patterns []string, now time.Time, window time.Duration, n int, keep func(string) bool) []recentFile {
	var out []recentFile
	for _, pat := range patterns {
		for _, f := range listFiles(pat) {
			if (keep == nil || keep(f.path)) && now.Sub(f.mod) <= window {
				out = append(out, f)
			}
		}
	}
	sortNewest(out)
	return out[:min(len(out), n)]
}

// listFiles lists the regular files matching pattern with their modification
// times. Only the folder part is globbed; each folder is read once, which on
// Windows returns every file's time without a stat call per file.
func listFiles(pattern string) []recentFile {
	dirs, _ := filepath.Glob(filepath.Dir(pattern))
	base := filepath.Base(pattern)
	var out []recentFile
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if ok, _ := filepath.Match(base, e.Name()); !ok {
				continue
			}
			if info, err := e.Info(); err == nil {
				out = append(out, recentFile{filepath.Join(dir, e.Name()), info.ModTime()})
			}
		}
	}
	return out
}

func sortNewest(fs []recentFile) {
	sort.Slice(fs, func(i, j int) bool { return fs[i].mod.After(fs[j].mod) })
}

// readWhole reads a file of at most maxWholeFile bytes.
func readWhole(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxWholeFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxWholeFile {
		return nil, io.ErrShortBuffer
	}
	return b, nil
}

func fromMillis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// lastBlocksDoing reads the content blocks of one assistant message, in the
// Anthropic shape that Command Code and Cline share. A message that ends in
// text with no tool call ends the turn in both tools.
func lastBlocksDoing(blocks []block) Doing {
	if len(blocks) == 0 {
		return Unknown
	}
	switch last := blocks[len(blocks)-1]; last.Type {
	case "tool_use":
		return toolDoing(last.Name)
	case "text":
		return Waiting
	}
	return Thinking
}

// ---- Command Code: ~/.commandcode/projects/<project>/<id>.jsonl ----

type commandCodeRecord struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Cwd       string    `json:"cwd"`
	Model     string    `json:"model"`
	Effort    string    `json:"effort"`
	Message   *struct {
		Role    string  `json:"role"`
		Content []block `json:"content"`
	} `json:"message"`
}

// CommandCodeSessions reads the Command Code logs under root (~/.commandcode/projects).
func CommandCodeSessions(root string, now time.Time, window time.Duration) []Session {
	isLog := func(p string) bool {
		base := filepath.Base(p)
		return strings.Count(base, ".") == 1 // <id>.jsonl, not <id>.checkpoints.jsonl
	}
	var out []Session
	for _, f := range recentFiles([]string{filepath.Join(root, "*", "*.jsonl")}, now, window, 4, isLog) {
		if s, ok := cachedRead(commandCodeSession, f.path, f.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func commandCodeSession(path string, mod time.Time) (Session, bool) {
	lines, err := readTail(path, tailBytes)
	if err != nil || len(lines) == 0 {
		return Session{}, false
	}
	s := Session{Tool: "Command Code", Updated: mod, FromLog: true}
	for i := len(lines) - 1; i >= 0; i-- {
		var r commandCodeRecord
		if json.Unmarshal(lines[i], &r) != nil {
			continue
		}
		if s.Model == "" && r.Model != "" {
			s.Model, s.Effort = r.Model, r.Effort
		}
		if s.Doing == Unknown && r.Type == "message" && r.Message != nil {
			switch r.Message.Role {
			case "assistant":
				s.Doing = lastBlocksDoing(r.Message.Content)
			case "user":
				s.Doing = Thinking
			}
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
			var r commandCodeRecord
			if json.Unmarshal(l, &r) == nil && r.Type == "session" {
				s.Started = r.Timestamp
				s.Project = folderName(r.Cwd)
				break
			}
		}
	}
	var meta struct {
		Entrypoint string `json:"entrypoint"`
	}
	if b, err := readWhole(strings.TrimSuffix(path, ".jsonl") + ".meta.json"); err == nil && json.Unmarshal(b, &meta) == nil {
		s.Surface = surfaceName(meta.Entrypoint)
	}
	return s, true
}

// surfaceName maps the entry point or source a log records to a card surface.
func surfaceName(v string) string {
	v = strings.ToLower(v)
	switch {
	case v == "interactive" || v == "cli" || v == "terminal":
		return "CLI"
	case strings.Contains(v, "desktop"):
		return "desktop app"
	case strings.Contains(v, "vscode"):
		return "VS Code"
	case strings.Contains(v, "jetbrains"):
		return "JetBrains"
	}
	return ""
}

// ---- WorkBuddy: ~/.workbuddy-ai/projects/<project>/<id>.jsonl ----

type workBuddyRecord struct {
	Type         string `json:"type"`
	Role         string `json:"role"`
	Status       string `json:"status"`
	Name         string `json:"name"`
	Timestamp    int64  `json:"timestamp"`
	Cwd          string `json:"cwd"`
	ProviderData *struct {
		Model string `json:"model"`
	} `json:"providerData"`
}

// WorkBuddySessions reads the WorkBuddy logs under root (~/.workbuddy-ai/projects).
func WorkBuddySessions(root string, now time.Time, window time.Duration) []Session {
	var out []Session
	for _, f := range recentFiles([]string{filepath.Join(root, "*", "*.jsonl")}, now, window, 4, nil) {
		if s, ok := cachedRead(workBuddySession, f.path, f.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func workBuddySession(path string, mod time.Time) (Session, bool) {
	lines, err := readTail(path, tailBytes)
	if err != nil || len(lines) == 0 {
		return Session{}, false
	}
	s := Session{Tool: "WorkBuddy", Surface: "desktop app", Updated: mod, FromLog: true}
	for i := len(lines) - 1; i >= 0; i-- {
		var r workBuddyRecord
		if json.Unmarshal(lines[i], &r) != nil {
			continue
		}
		if s.Model == "" && r.ProviderData != nil {
			s.Model = r.ProviderData.Model
		}
		if s.Project == "" && r.Cwd != "" {
			s.Project = folderName(r.Cwd)
		}
		if s.Doing == Unknown {
			s.Doing = workBuddyDoing(r)
		}
		if s.Model != "" && s.Project != "" && s.Doing != Unknown {
			break
		}
	}
	if s.Doing == Unknown {
		return Session{}, false
	}
	if head, err := readHead(path, headBytes); err == nil {
		for _, l := range head {
			var r workBuddyRecord
			if json.Unmarshal(l, &r) == nil && r.Timestamp > 0 {
				s.Started = fromMillis(r.Timestamp)
				break
			}
		}
	}
	return s, true
}

func workBuddyDoing(r workBuddyRecord) Doing {
	switch r.Type {
	case "function_call":
		return toolDoing(r.Name)
	case "function_call_result", "reasoning":
		return Thinking
	case "message":
		if r.Role != "assistant" {
			return Thinking
		}
		if r.Status == "in_progress" {
			return Writing
		}
		return Waiting
	}
	return Unknown
}

// ---- Cline: ~/.cline/data/sessions/<id>/<id>.json and <id>.messages.json ----

type clineMeta struct {
	Source    string    `json:"source"`
	StartedAt time.Time `json:"started_at"`
	Model     string    `json:"model"`
	Cwd       string    `json:"cwd"`
}

type clineMessages struct {
	Messages []struct {
		Role      string  `json:"role"`
		Content   []block `json:"content"`
		ModelInfo *struct {
			ID string `json:"id"`
		} `json:"modelInfo"`
	} `json:"messages"`
}

// ClineSessions reads the Cline sessions under root (~/.cline/data/sessions).
func ClineSessions(root string, now time.Time, window time.Duration) []Session {
	var out []Session
	for _, f := range recentFiles([]string{filepath.Join(root, "*", "*.messages.json")}, now, window, 4, nil) {
		if s, ok := cachedRead(clineSession, f.path, f.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func clineSession(path string, mod time.Time) (Session, bool) {
	b, err := readWhole(path)
	if err != nil {
		return Session{}, false
	}
	var m clineMessages
	if json.Unmarshal(b, &m) != nil || len(m.Messages) == 0 {
		return Session{}, false
	}
	s := Session{Tool: "Cline", Updated: mod, FromLog: true}
	last := m.Messages[len(m.Messages)-1]
	if last.Role == "assistant" {
		s.Doing = lastBlocksDoing(last.Content)
	} else {
		s.Doing = Thinking
	}
	if s.Doing == Unknown {
		return Session{}, false
	}
	for i := len(m.Messages) - 1; i >= 0 && s.Model == ""; i-- {
		if mi := m.Messages[i].ModelInfo; mi != nil {
			s.Model = mi.ID
		}
	}
	var meta clineMeta
	if b, err := readWhole(strings.TrimSuffix(path, ".messages.json") + ".json"); err == nil && json.Unmarshal(b, &meta) == nil {
		s.Started = meta.StartedAt
		s.Project = folderName(meta.Cwd)
		s.Surface = surfaceName(meta.Source)
		if s.Model == "" {
			s.Model = meta.Model
		}
	}
	return s, true
}

// ---- Gemini CLI: ~/.gemini/tmp/<project hash>/chats/session-*.json ----
// Read from the documented format; not checked against a live install.

type geminiChat struct {
	StartTime time.Time `json:"startTime"`
	Messages  []struct {
		Type      string `json:"type"`
		Model     string `json:"model"`
		ToolCalls []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"toolCalls"`
	} `json:"messages"`
}

// GeminiSessions reads the Gemini CLI chats under root (~/.gemini/tmp).
func GeminiSessions(root string, now time.Time, window time.Duration) []Session {
	var out []Session
	for _, f := range recentFiles([]string{filepath.Join(root, "*", "chats", "session-*.json")}, now, window, 4, nil) {
		if s, ok := cachedRead(geminiSession, f.path, f.mod); ok {
			out = append(out, s)
		}
	}
	return out
}

func geminiSession(path string, mod time.Time) (Session, bool) {
	b, err := readWhole(path)
	if err != nil {
		return Session{}, false
	}
	var c geminiChat
	if json.Unmarshal(b, &c) != nil {
		return Session{}, false
	}
	s := Session{Tool: "Gemini CLI", Surface: "CLI", Started: c.StartTime, Updated: mod, FromLog: true}
	for i := len(c.Messages) - 1; i >= 0; i-- {
		msg := c.Messages[i]
		if s.Model == "" && msg.Model != "" {
			s.Model = msg.Model
		}
		if s.Doing == Unknown {
			switch msg.Type {
			case "user":
				s.Doing = Thinking
			case "gemini":
				if n := len(msg.ToolCalls); n > 0 {
					s.Doing = toolDoing(msg.ToolCalls[n-1].Name)
				} else {
					s.Doing = Waiting
				}
			}
		}
		if s.Model != "" && s.Doing != Unknown {
			break
		}
	}
	if s.Doing == Unknown {
		return Session{}, false
	}
	return s, true
}
