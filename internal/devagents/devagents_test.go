//go:build yozoradev

package devagents

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFormatModelAndResolveLogo(t *testing.T) {
	if got := FormatModel("gpt-6.2-sol", "slug"); got != "gpt-6.2-sol" {
		t.Fatalf("slug = %q", got)
	}
	if got := FormatModel("gpt-6.2-sol", "short"); got != "GPT-6.2 Sol" {
		t.Fatalf("short gpt = %q", got)
	}
	if got := FormatModel("claude-opus-5-5", "short"); got != "Opus 5.5" {
		t.Fatalf("short claude = %q", got)
	}
	if got := FormatModel("gemini-3.1-pro", "short"); got != "Gemini 3.1 Pro" {
		t.Fatalf("short gemini = %q", got)
	}
	custom := map[string]string{
		"Aider": "https://example.com/aider.png",
		"Zed":   "zed.dev",
		"Bad":   "http://insecure.example/x.png",
	}
	if got := ResolveLogo("Aider", custom, true); got != "https://example.com/aider.png" {
		t.Fatalf("custom https = %q", got)
	}
	if got := ResolveLogo("Zed", custom, true); !strings.Contains(got, "domain=zed.dev") {
		t.Fatalf("domain favicon = %q", got)
	}
	if got := ResolveLogo("Bad", custom, true); got != "" {
		t.Fatalf("insecure http logo must be rejected, got %q", got)
	}
	if got := ResolveLogo("DSH", nil, true); !strings.Contains(got, "deepseek.com") {
		t.Fatalf("builtin DSH = %q", got)
	}
	if got := ResolveLogo("Claude Code", nil, false); got != "" {
		t.Fatalf("logos disabled = %q", got)
	}
}

func TestCodexClaudeOpenCodeAndProcesses(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	s := NewService(t.TempDir())
	s.homeDir = home
	s.listProcsFn = func() []string { return []string{"Cursor.exe", "MyIDE.exe"} }

	// Codex rollout with turn_context + model_reasoning_effort + cwd
	codexDir := filepath.Join(home, ".codex", "sessions", "2026", "12", "03")
	_ = os.MkdirAll(codexDir, 0o755)
	codexLog := filepath.Join(codexDir, "rollout-1.jsonl")
	_ = os.WriteFile(codexLog, []byte(
		`{"type":"session_meta","payload":{"cwd":"/work/yozora"}}`+"\n"+
			`{"type":"turn_context","payload":{"model":"gpt-6.2-sol","model_reasoning_effort":"xhigh"}}`+"\n",
	), 0o644)

	cfg := DefaultConfig()
	cfg.ShowProject = true
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	snap := s.Poll(now)
	if !snap.Active || snap.Tool != "Codex" || snap.Model != "gpt-6.2-sol" || snap.Effort != "xhigh" || snap.Project != "yozora" {
		t.Fatalf("codex snap = %+v", snap)
	}
	if snap.Details != "gpt-6.2-sol · xhigh" || !strings.Contains(snap.StateLine, "yozora") {
		t.Fatalf("codex formatting = %q / %q", snap.Details, snap.StateLine)
	}

	// Hide Codex -> falls back to custom [[apps]] process before builtin Cursor
	cfg.Hide = []string{"Codex"}
	cfg.Apps = []CustomApp{{Exe: "MyIDE.exe", Tool: "MyIDE", Surface: "Custom IDE"}}
	_ = s.Save(cfg)
	snap = s.Poll(now.Add(3 * time.Second))
	if !snap.Active || snap.Tool != "MyIDE" || snap.Surface != "Custom IDE" {
		t.Fatalf("custom app snap = %+v", snap)
	}

	// Claude Code with settings.json effortLevel + short style + project allowlist miss
	claudeDir := filepath.Join(home, ".claude", "projects", "p1")
	_ = os.MkdirAll(claudeDir, 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"effortLevel":"high"}`), 0o644)
	_ = os.WriteFile(filepath.Join(claudeDir, "s.jsonl"), []byte(`{"message":{"model":"claude-opus-5-5"},"cwd":"/work/secret-repo"}`+"\n"), 0o644)
	cfg.ModelStyle = "short"
	cfg.Projects = []string{"public-repo"}
	_ = s.Save(cfg)
	snap = s.Poll(now.Add(6 * time.Second))
	if !snap.Active || snap.Tool != "Claude Code" || snap.Details != "Opus 5.5 · high" || snap.Project != "" {
		t.Fatalf("claude snap = %+v", snap)
	}
}

func TestServiceEditAndCfgGenCacheGuard(t *testing.T) {
	s := NewService(t.TempDir())
	if _, err := s.Edit(func(cfg *Config) error { cfg.IdleMinutes = 42; return nil }); err != nil || s.GetConfig().IdleMinutes != 42 {
		t.Fatalf("Edit failed: %v, cfg = %+v", err, s.GetConfig())
	}
	now := time.Now()
	_ = s.Poll(now)
	started, block := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s.listProcsFn = func() []string { once.Do(func() { close(started) }); <-block; return nil }
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = s.Poll(now.Add(10 * time.Second)) }()
	<-started
	if err := s.Save(DefaultConfig()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	close(block)
	wg.Wait()
	s.mu.RLock()
	empty := s.cacheAt.IsZero()
	s.mu.RUnlock()
	if !empty {
		t.Fatalf("expected cache to remain invalidated by concurrent save during in-flight poll")
	}
}
