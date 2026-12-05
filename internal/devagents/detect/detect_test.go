//go:build yozoradev

package detect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

const (
	cHead      = `{"type":"permission-mode","sessionId":"s"}`
	cUser      = `{"type":"user","timestamp":"2026-11-25T10:00:00Z","cwd":"C:\\Users\\me\\Desktop\\Uika","entrypoint":"claude-desktop","message":{"role":"user","content":"secret prompt text"}}`
	cToolEdit  = `{"type":"assistant","timestamp":"2026-11-25T10:00:05Z","entrypoint":"claude-desktop","effort":"medium","perTurnEffort":"max","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"thinking","thinking":"x"},{"type":"tool_use","name":"Edit","input":{"file_path":"C:\\secret.go"}}]}}`
	cToolBash  = `{"type":"assistant","timestamp":"2026-11-25T10:00:06Z","effort":"max","message":{"model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Bash","input":{"command":"rm -rf"}}]}}`
	cResult    = `{"type":"user","timestamp":"2026-11-25T10:00:07Z","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`
	cDone      = `{"type":"assistant","timestamp":"2026-11-25T10:00:09Z","effort":"max","message":{"model":"claude-opus-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`
	cSide      = `{"type":"assistant","isSidechain":true,"message":{"model":"claude-haiku-5-5","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Read"}]}}`
	cMeta      = `{"type":"user","isMeta":true,"message":{"role":"user","content":"<command-name>/reload</command-name>"}}`
	cInterrupt = `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`
)

func TestClaudeSessionStates(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  Doing
	}{
		{"editing", []string{cHead, cUser, cToolEdit}, Editing},
		{"running", []string{cHead, cUser, cToolEdit, cResult, cToolBash}, Running},
		{"tool result means thinking", []string{cHead, cUser, cToolBash, cResult}, Thinking},
		{"end of turn waits", []string{cHead, cUser, cToolBash, cResult, cDone}, Waiting},
		{"sidechain and meta records are skipped", []string{cHead, cUser, cDone, cSide, cMeta}, Waiting},
		{"interrupt waits", []string{cHead, cUser, cToolBash, cInterrupt}, Waiting},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, "C--proj", "s.jsonl"), c.lines...)
			got := ClaudeSessions(root, time.Now(), 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Model != "claude-opus-5-5" || s.Effort != "max" || s.Tool != "Claude Code" || !s.FromLog {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
			if s.Project != "Uika" || s.Surface != "desktop app" || !s.Started.Equal(time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)) {
				t.Fatalf("session = %+v", s)
			}
		})
	}
}

func TestClaudeSkipsOldAndNestedLogs(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "C--proj", "old.jsonl")
	write(t, old, cHead, cUser, cToolEdit)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "C--proj", "s", "subagents", "agent-1.jsonl"), cHead, cUser, cToolEdit)
	if got := ClaudeSessions(root, time.Now(), 15*time.Minute); len(got) != 0 {
		t.Fatalf("sessions = %+v", got)
	}
}

func TestCodexSessionStates(t *testing.T) {
	meta := `{"timestamp":"2026-11-25T09:00:00Z","type":"session_meta","payload":{"timestamp":"2026-11-25T09:00:00Z","cwd":"D:\\work\\tickatlas","originator":"codex_cli_rs"}}`
	ctx := `{"timestamp":"2026-11-25T09:00:01Z","type":"turn_context","payload":{"model":"gpt-5.1-codex","effort":"xhigh","cwd":"D:\\work\\tickatlas"}}`
	started := `{"type":"event_msg","payload":{"type":"task_started"}}`
	call := `{"type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"command\":[\"secret\"]}"}}`
	patch := `{"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** secret"}}`
	output := `{"type":"response_item","payload":{"type":"function_call_output","output":"x"}}`
	done := `{"type":"event_msg","payload":{"type":"task_complete"}}`
	cases := []struct {
		name  string
		lines []string
		want  Doing
	}{
		{"started", []string{meta, ctx, started}, Thinking},
		{"shell", []string{meta, ctx, started, call}, Running},
		{"patch", []string{meta, ctx, started, call, output, patch}, Editing},
		{"complete", []string{meta, ctx, started, call, output, done}, Waiting},
	}
	now := time.Now()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, now.Format("2006"), now.Format("01"), now.Format("02"))
			write(t, filepath.Join(dir, "rollout-2026-11-25T09-00-00-abc.jsonl"), c.lines...)
			got := CodexSessions(root, now, 15*time.Minute)
			if len(got) != 1 {
				t.Fatalf("sessions = %+v", got)
			}
			s := got[0]
			if s.Doing != c.want || s.Model != "gpt-5.1-codex" || s.Effort != "xhigh" || s.Project != "tickatlas" || s.Surface != "CLI" || s.Started.IsZero() {
				t.Fatalf("session = %+v, want %v", s, c.want)
			}
		})
	}
}

func TestProcessSessions(t *testing.T) {
	now := time.Now()
	procs := []Process{
		{Exe: "claude.exe", Path: `C:\Program Files\WindowsApps\Claude_1\app\claude.exe`},
		{Exe: "claude.exe", Path: `C:\Users\me\.local\bin\claude.exe`},
		{Exe: "Cursor.exe", Path: `C:\Users\me\AppData\Local\Programs\cursor\Cursor.exe`},
		{Exe: "notepad.exe"},
	}
	got := ProcessSessions(procs, DefaultApps, now)
	var names []string
	for _, s := range got {
		names = append(names, s.Tool+"/"+s.Surface)
		if s.Doing != Open || s.Doing.Busy() {
			t.Fatalf("process session = %+v", s)
		}
	}
	if strings.Join(names, ",") != "Cursor/AI IDE,Claude Code/CLI,Claude/desktop app" {
		t.Fatalf("got %v", names)
	}
	// A desktop app whose path cannot be read is still the desktop app, not the CLI.
	got = ProcessSessions([]Process{{Exe: "claude.exe"}}, DefaultApps, now)
	if len(got) != 1 || got[0].Tool != "Claude" {
		t.Fatalf("got %+v", got)
	}
}

func TestModelName(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-5-5":            "Opus 5.5",
		"claude-sonnet-4-5-20250929": "Sonnet 4.5",
		"claude-3-5-haiku-20241022":  "Haiku 3.5",
		"claude-opus-4-1[1m]":        "Opus 4.1",
		"claude-fable-5-2":           "Fable 5.2",
		"claude-opus-4":              "Opus 4",
		"gpt-5.1-codex":              "GPT-5.1 Codex",
		"gpt-6.2-astra":              "GPT-6.2 Astra",
		"gemini-3-pro":               "gemini-3-pro",
	} {
		if got := ModelName(in); got != want {
			t.Errorf("ModelName(%q) = %q, want %q", in, got, want)
		}
	}
}
