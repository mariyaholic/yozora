//go:build yozoradev

package detect

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCommandCodeSessionStates(t *testing.T) {
	head := `{"type":"session","version":3,"id":"a","timestamp":"2026-11-25T08:00:00Z","cwd":"C:\\Users\\me\\Desktop\\Sample"}`
	user := `{"type":"message","timestamp":"2026-11-25T08:00:01Z","message":{"role":"user","content":[{"type":"text","text":"secret prompt"}]}}`
	shell := `{"type":"message","timestamp":"2026-11-25T08:00:02Z","model":"deepseek/deepseek-v4.1-flash","effort":"high","message":{"role":"assistant","content":[{"type":"thinking","thinking":"x"},{"type":"tool_use","name":"shell_command","input":{"command":"secret"}}]}}`
	result := `{"type":"message","timestamp":"2026-11-25T08:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"1","content":"ok"}]}}`
	edit := `{"type":"message","timestamp":"2026-11-25T08:00:04Z","model":"deepseek/deepseek-v4.1-flash","effort":"high","message":{"role":"assistant","content":[{"type":"tool_use","name":"edit_file"}]}}`
	done := `{"type":"message","timestamp":"2026-11-25T08:00:05Z","model":"deepseek/deepseek-v4.1-flash","effort":"high","message":{"role":"assistant","content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"done"}]}}`
	cases := []struct {
		name  string
		lines []string
		want  Doing
	}{
		{"running", []string{head, user, shell}, Running},
		{"tool result means thinking", []string{head, user, shell, result}, Thinking},
		{"editing", []string{head, user, shell, result, edit}, Editing},
		{"text ends the turn", []string{head, user, shell, result, done}, Waiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "c-users-me-desktop-sample")
			write(t, filepath.Join(dir, "a.jsonl"), c.lines...)
			write(t, filepath.Join(dir, "a.meta.json"), `{"entrypoint":"interactive"}`)
			write(t, filepath.Join(dir, "a.checkpoints.jsonl"), `{"id":"x","prompt":"secret"}`)
			got := CommandCodeSessions(root, time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Tool != "Command Code" || s.Model != "deepseek/deepseek-v4.1-flash" || s.Effort != "high" || !s.FromLog {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
			if s.Project != "Sample" || s.Surface != "CLI" || !s.Started.Equal(time.Date(2026, 11, 25, 8, 0, 0, 0, time.UTC)) {
				t.Fatalf("session = %+v", s)
			}
		})
	}
}

func TestWorkBuddySessionStates(t *testing.T) {
	meta := `{"type":"session-meta","sessionId":"s","timestamp":1793012452179,"meta":{}}`
	user := `{"type":"message","role":"user","timestamp":1793012452200,"content":[{"type":"input_text","text":"secret"}],"cwd":"c:\\Users\\me\\Desktop\\Sample","providerData":{"model":"deepseek-v4.1-flash"}}`
	call := `{"type":"function_call","name":"Bash","arguments":"{\"command\":\"secret\"}","timestamp":1793012452300,"cwd":"c:\\Users\\me\\Desktop\\Sample","providerData":{"model":"deepseek-v4.1-flash"}}`
	result := `{"type":"function_call_result","name":"Bash","status":"completed","output":"x","timestamp":1793012452400,"cwd":"c:\\Users\\me\\Desktop\\Sample","providerData":{"model":"deepseek-v4.1-flash"}}`
	writing := `{"type":"message","role":"assistant","status":"in_progress","content":[],"timestamp":1793012452500,"cwd":"c:\\Users\\me\\Desktop\\Sample","providerData":{"model":"deepseek-v4.1-flash"}}`
	done := `{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"done"}],"timestamp":1793012452600,"cwd":"c:\\Users\\me\\Desktop\\Sample","providerData":{"model":"deepseek-v4.1-flash"}}`
	title := `{"type":"ai-title","title":"secret title","timestamp":1793012452700}`
	cases := []struct {
		name  string
		lines []string
		want  Doing
	}{
		{"user means thinking", []string{meta, user}, Thinking},
		{"bash", []string{meta, user, call}, Running},
		{"result", []string{meta, user, call, result}, Thinking},
		{"streaming reply", []string{meta, user, call, result, writing}, Writing},
		{"title after the reply is skipped", []string{meta, user, call, result, done, title}, Waiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, "c-Users-me-Desktop-Sample", "s.jsonl"), c.lines...)
			got := WorkBuddySessions(root, time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Tool != "WorkBuddy" || s.Model != "deepseek-v4.1-flash" || s.Project != "Sample" || s.Surface != "desktop app" || !s.Started.Equal(time.UnixMilli(1793012452179)) {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
		})
	}
}

func TestClineSessionStates(t *testing.T) {
	meta := `{"version":1,"session_id":"s","source":"desktop","started_at":"2026-10-26T23:15:04.009Z","model":"reflection/beam-free","cwd":"C:\\Users\\me\\Desktop\\Sample","prompt":"secret"}`
	msgs := func(last string) string {
		return `{"version":1,"agent":"lead","messages":[` +
			`{"role":"user","content":[{"type":"text","text":"secret"}],"ts":1},` +
			`{"role":"assistant","content":[{"type":"tool_use","name":"read_files","input":{}}],"ts":2,"modelInfo":{"id":"reflection/beam-free","provider":"cline"}},` +
			last + `]}`
	}
	cases := []struct {
		name string
		last string
		want Doing
	}{
		{"result", `{"role":"user","content":[{"type":"tool_result","name":"read_files","content":"x"}],"ts":3}`, Thinking},
		{"commands", `{"role":"assistant","content":[{"type":"thinking","thinking":"x"},{"type":"tool_use","name":"run_commands"}],"ts":3,"modelInfo":{"id":"reflection/beam-free"}}`, Running},
		{"editor", `{"role":"assistant","content":[{"type":"tool_use","name":"editor"}],"ts":3,"modelInfo":{"id":"reflection/beam-free"}}`, Editing},
		{"final answer", `{"role":"assistant","content":[{"type":"thinking","thinking":"x"},{"type":"text","text":"done"}],"ts":3,"modelInfo":{"id":"reflection/beam-free"}}`, Waiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "session_1")
			write(t, filepath.Join(dir, "session_1.json"), meta)
			write(t, filepath.Join(dir, "session_1.messages.json"), msgs(c.last))
			got := ClineSessions(root, time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Tool != "Cline" || s.Model != "reflection/beam-free" || s.Project != "Sample" || s.Surface != "desktop app" || s.Started.IsZero() {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
		})
	}
}

func TestGeminiSessionStates(t *testing.T) {
	chat := func(last string) string {
		return `{"sessionId":"s","projectHash":"h","startTime":"2026-11-25T07:00:00Z","lastUpdated":"2026-11-25T07:01:00Z","messages":[` +
			`{"id":"1","type":"user","content":"secret"},` + last + `]}`
	}
	cases := []struct {
		name string
		last string
		want Doing
	}{
		{"user", `{"id":"2","type":"info","content":"x"}`, Thinking},
		{"shell", `{"id":"2","type":"gemini","content":"","model":"gemini-3-pro","toolCalls":[{"name":"read_file","status":"success"},{"name":"run_shell_command","status":"executing"}]}`, Running},
		{"reply", `{"id":"2","type":"gemini","content":"done","model":"gemini-3-pro"}`, Waiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, "abc123", "chats", "session-2026-11-25T07-00-s.json"), chat(c.last))
			got := GeminiSessions(root, time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Tool != "Gemini CLI" || s.Surface != "CLI" || !s.Started.Equal(time.Date(2026, 11, 25, 7, 0, 0, 0, time.UTC)) {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
			if c.want != Thinking && s.Model != "gemini-3-pro" {
				t.Fatalf("model = %q", s.Model)
			}
		})
	}
}

func TestRecentFilesSkipsOldOnes(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "p", "old.jsonl")
	write(t, old, `{}`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "p", "new.jsonl"), `{}`)
	got := recentFiles([]string{filepath.Join(root, "*", "*.jsonl")}, time.Now(), 15*time.Minute, 4, nil)
	if len(got) != 1 || filepath.Base(got[0].path) != "new.jsonl" {
		t.Fatalf("got %+v", got)
	}
}
