//go:build yozoradev

package devagents

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"uika-resonance/internal/devagents/detect"
)

// fakeSources serves fixed sessions and processes; set them between polls.
type fakeSources struct {
	mu    sync.Mutex
	logs  []detect.Session
	procs []detect.Process
}

func (f *fakeSources) set(logs []detect.Session, procs ...detect.Process) {
	f.mu.Lock()
	f.logs, f.procs = logs, procs
	f.mu.Unlock()
}

func (f *fakeSources) sources() Sources {
	return Sources{
		Sessions: func(time.Time, time.Duration) []detect.Session {
			f.mu.Lock()
			defer f.mu.Unlock()
			return append([]detect.Session(nil), f.logs...)
		},
		Processes: func([]detect.App) ([]detect.Process, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return append([]detect.Process(nil), f.procs...), nil
		},
	}
}

func newTestService(t *testing.T) (*Service, *fakeSources) {
	t.Helper()
	s := NewService(t.TempDir())
	f := &fakeSources{}
	s.SetSources(f.sources())
	return s, f
}

func TestLogos(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Logo = map[string]string{"Aider": "https://example.com/aider.png", "Zed": "zed.dev", "Bad": "http://insecure.example/x.png"}
	if got := logoFor("Aider", cfg); got != "https://example.com/aider.png" {
		t.Fatalf("custom https = %q", got)
	}
	if got := logoFor("Zed", cfg); !strings.Contains(got, "url=https://zed.dev&size=128") {
		t.Fatalf("custom site = %q", got)
	}
	if got := logoFor("Bad", cfg); got != "" {
		t.Fatalf("an http logo must be rejected, got %q", got)
	}
	if got := logoFor("Claude Code", cfg); !strings.Contains(got, "claude.ai") {
		t.Fatalf("built-in = %q", got)
	}
	cfg.Logos, cfg.LargeImage = false, "https://example.com/fallback.png"
	if got := logoFor("Claude Code", cfg); got != cfg.LargeImage {
		t.Fatalf("logos off = %q", got)
	}
	for tool, site := range toolLogos {
		if logoURL(site) == "" {
			t.Errorf("%s: bad logo site %q", tool, site)
		}
	}
}

func TestSnapshotFormattingHideAndCustomApps(t *testing.T) {
	s, f := newTestService(t)
	now := time.Now()
	codex := detect.Session{Tool: "Codex", Surface: "CLI", Model: "gpt-6.2-sol", Effort: "xhigh", Doing: detect.Running,
		Project: "yozora", Started: now.Add(-time.Hour), Updated: now, FromLog: true}
	f.set([]detect.Session{codex}, detect.Process{Exe: "Cursor.exe"}, detect.Process{Exe: "MyIDE.exe"})
	cfg := DefaultConfig()
	cfg.ShowProject = true
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	snap := s.Poll(now)
	if !snap.Active || !snap.Busy || snap.Tool != "Codex" || snap.Details != "gpt-6.2-sol · xhigh · yozora" || snap.StateLine != "Running a command" ||
		snap.LargeText != "Codex · CLI" || snap.Start != codex.Started.Unix() || snap.Project != "yozora" {
		t.Fatalf("codex snap = %+v", snap)
	}

	// Hiding Codex falls back to the user's process row, which is checked before the built-in Cursor row.
	cfg.Hide = []string{"codex"}
	cfg.Apps = []CustomApp{{Exe: "MyIDE.exe", Tool: "MyIDE", Surface: "Custom IDE"}}
	_ = s.Save(cfg)
	snap = s.Poll(now.Add(time.Second))
	if !snap.Active || snap.Busy || snap.Tool != "MyIDE" || snap.Details != "Custom IDE" || snap.StateLine != "Open" || snap.Start != now.Add(time.Second).Unix() {
		t.Fatalf("custom app snap = %+v", snap)
	}

	// Short model names; a project outside the allowlist stays off the card.
	f.set([]detect.Session{{Tool: "Claude Code", Surface: "CLI", Model: "claude-opus-5-5", Effort: "high", Doing: detect.Waiting,
		Project: "secret-repo", Updated: now, FromLog: true}})
	cfg.Hide, cfg.ModelStyle, cfg.Projects = nil, "short", []string{"public-repo"}
	_ = s.Save(cfg)
	snap = s.Poll(now.Add(2 * time.Second))
	if snap.Tool != "Claude Code" || snap.Details != "Opus 5.5 · high" || snap.Project != "" || snap.Busy {
		t.Fatalf("claude snap = %+v", snap)
	}

	// Nothing live and processes off: inactive.
	f.set(nil, detect.Process{Exe: "Cursor.exe"})
	cfg.ShowProcesses = false
	_ = s.Save(cfg)
	if snap = s.Poll(now.Add(3 * time.Second)); snap.Active {
		t.Fatalf("expected inactive, got %+v", snap)
	}
}

func TestChooseKeepsTheShownSessionAmongEquals(t *testing.T) {
	s, f := newTestService(t)
	now := time.Now()
	a := detect.Session{Tool: "Claude Code", Surface: "CLI", Doing: detect.Running, Started: now.Add(-time.Hour), Updated: now, FromLog: true}
	b := detect.Session{Tool: "Antigravity", Surface: "AI IDE", Doing: detect.Editing, Started: now.Add(-time.Hour), Updated: now.Add(-time.Second), FromLog: true}
	f.set([]detect.Session{a, b})
	if got := s.Poll(now).Tool; got != "Claude Code" {
		t.Fatalf("first pick = %s", got)
	}
	// Both still working and Antigravity wrote last: the card stays on Claude Code.
	b.Updated = now.Add(5 * time.Second)
	f.set([]detect.Session{a, b})
	if got := s.Poll(now.Add(5 * time.Second)).Tool; got != "Claude Code" {
		t.Fatalf("flipped between working agents to %s", got)
	}
	// Claude Code now waits on the user while Antigravity works: switch.
	a.Doing = detect.Waiting
	f.set([]detect.Session{a, b})
	if got := s.Poll(now.Add(10 * time.Second)).Tool; got != "Antigravity" {
		t.Fatalf("did not switch to the working agent, got %s", got)
	}
}

func TestStaleBusySessionCountsAsWaiting(t *testing.T) {
	s, f := newTestService(t)
	now := time.Now()
	old := detect.Session{Tool: "Codex", Doing: detect.Running, Updated: now.Add(-11 * time.Minute), FromLog: true}
	fresh := detect.Session{Tool: "Claude Code", Doing: detect.Waiting, Updated: now.Add(-12 * time.Minute), FromLog: true}
	f.set([]detect.Session{old, fresh})
	snap := s.Poll(now)
	if snap.Tool != "Codex" || snap.Busy || snap.State != "Waiting on you" {
		t.Fatalf("stale snap = %+v", snap)
	}
	// Past the idle limit the session drops off.
	if snap = s.Poll(now.Add(5 * time.Minute)); snap.Active {
		t.Fatalf("idle session still shown: %+v", snap)
	}
}

func TestProcessStartResetsWhenTheToolCloses(t *testing.T) {
	s, f := newTestService(t)
	now := time.Now()
	f.set(nil, detect.Process{Exe: "Cursor.exe"})
	first := s.Poll(now).Start
	if got := s.Poll(now.Add(10 * time.Second)).Start; got != first {
		t.Fatalf("start moved while running: %d → %d", first, got)
	}
	f.set(nil)
	if snap := s.Poll(now.Add(20 * time.Second)); snap.Active {
		t.Fatalf("closed tool still shown: %+v", snap)
	}
	f.set(nil, detect.Process{Exe: "Cursor.exe"})
	if got := s.Poll(now.Add(30 * time.Second)).Start; got != now.Add(30*time.Second).Unix() {
		t.Fatalf("restart kept the old start time: %d", got)
	}
}

func TestSaveDuringPollIsNotHiddenByTheCache(t *testing.T) {
	s, f := newTestService(t)
	now := time.Now()
	f.set([]detect.Session{{Tool: "Codex", Doing: detect.Running, Updated: now, FromLog: true}})
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	src := f.sources()
	inner := src.Sessions
	src.Sessions = func(at time.Time, w time.Duration) []detect.Session {
		once.Do(func() { close(started); <-release })
		return inner(at, w)
	}
	s.SetSources(src)
	done := make(chan Snapshot)
	go func() { done <- s.Poll(now) }()
	<-started
	cfg := DefaultConfig()
	cfg.Hide = []string{"Codex"}
	if err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	// The poll that raced the save ran with the old config; the next one, inside the
	// two-second cache window, must use the new config.
	if snap := s.Poll(now.Add(time.Second)); snap.Active {
		t.Fatalf("cached snapshot outlived a config change: %+v", snap)
	}
}

func TestDefaultSourcesReadsRealFolders(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	dir := filepath.Join(home, ".codex", "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := `{"timestamp":"2026-12-05T09:00:00Z","type":"session_meta","payload":{"timestamp":"2026-12-05T09:00:00Z","cwd":"D:\\work\\yozora","originator":"codex_cli_rs"}}` + "\n" +
		`{"type":"turn_context","payload":{"model":"gpt-6.2-sol","effort":"xhigh","cwd":"D:\\work\\yozora"}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-12-05T09-00-00-x.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewService(t.TempDir())
	src := DefaultSources(home, "")
	src.Processes = nil
	s.SetSources(src)
	snap := s.Poll(now)
	if !snap.Active || snap.Tool != "Codex" || snap.Details != "gpt-6.2-sol · xhigh" || snap.State != "Thinking" || snap.Surface != "CLI" {
		t.Fatalf("snap = %+v", snap)
	}
}

func TestPriorityIsNormalizedAndSentWithTheSnapshot(t *testing.T) {
	s, f := newTestService(t)
	now := time.Now()
	f.set([]detect.Session{{Tool: "Codex", Doing: detect.Running, Updated: now, FromLog: true}})
	if got := s.GetConfig().Priority; got != PriorityMedia {
		t.Fatalf("default priority = %q", got)
	}
	for _, c := range []struct{ in, want string }{{" Working ", PriorityWorking}, {"agent", PriorityAgent}, {"music", PriorityMedia}, {"", PriorityMedia}} {
		cfg := s.GetConfig()
		cfg.Priority = c.in
		if err := s.Save(cfg); err != nil {
			t.Fatal(err)
		}
		if got := s.GetConfig().Priority; got != c.want {
			t.Fatalf("priority %q saved as %q, want %q", c.in, got, c.want)
		}
		if snap := s.Poll(now); snap.Priority != c.want {
			t.Fatalf("snapshot priority = %q, want %q", snap.Priority, c.want)
		}
	}
}
