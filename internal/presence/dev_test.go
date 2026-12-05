//go:build windows && yozoradev

package presence

import (
	"errors"
	"testing"
	"time"

	"uika-resonance/internal/art"
	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/player"
)

type stubDevSource struct{ snap DevSnapshot }

func (s *stubDevSource) Poll(time.Time) DevSnapshot { return s.snap }

func TestDevStepPublishesAndClears(t *testing.T) {
	e, res, client, _ := newTestEngine(t, nil)
	src := &stubDevSource{snap: DevSnapshot{
		Active: true, Tool: "Codex", Surface: "AI CLI", State: "Working", Model: "gpt-6.2-sol", Effort: "xhigh",
		Details: "gpt-6.2-sol · xhigh", StateLine: "Working · yozora",
		LogoURL:  "https://www.google.com/s2/favicons?domain=openai.com&sz=128",
		Activity: &discordipc.Activity{Name: "Codex", Details: "gpt-6.2-sol · xhigh", State: "Working · yozora"},
	}}
	e.Dev = src
	now := time.Now()
	e.step(now)
	if len(client.activities) != 1 || client.activities[0] == nil || client.activities[0].Name != "Codex" {
		t.Fatalf("expected Codex activity, got %+v", client.activities)
	}
	if st := e.Status(); st.Dev == nil || !st.Dev.Active || !st.Playing || st.Service != "Codex" {
		t.Fatalf("unexpected status: %+v", st)
	}
	// Media interrupts Dev, then stopping media re-publishes the same Dev session.
	e.lastSMTCSessions = []player.Track{{Source: "spotify", Title: "Song", Artist: "A", Playing: true, LastUpdated: now.Add(10 * time.Second)}}
	e.step(now.Add(10 * time.Second))
	(<-res.requests).result <- art.Lookup{}
	e.step(now.Add(16 * time.Second))
	if last, _ := client.last(); last == nil || last.Name != "Spotify" {
		t.Fatalf("expected Spotify activity, got %+v", last)
	}
	e.lastSMTCSessions = nil
	e.step(now.Add(25 * time.Second))
	if last, _ := client.last(); last == nil || last.Name != "Codex" {
		t.Fatalf("expected Codex re-published after media stop, got %+v", last)
	}
	src.snap = DevSnapshot{Active: false}
	e.step(now.Add(35 * time.Second))
	if last, _ := client.last(); last != nil {
		t.Fatalf("expected clear on inactive dev snapshot, got %+v", last)
	}
}

func TestDevRetriesFailedClearOnIdle(t *testing.T) {
	e, _, client, _ := newTestEngine(t, nil)
	e.dial = func(string) (activityClient, error) {
		client.mu.Lock()
		client.alive = true
		client.mu.Unlock()
		return client, nil
	}
	src := &stubDevSource{snap: DevSnapshot{Active: true, Tool: "Codex", Activity: &discordipc.Activity{Name: "Codex"}}}
	e.Dev = src
	now := time.Now()
	e.step(now)
	client.mu.Lock()
	client.err = errors.New("write timed out")
	client.mu.Unlock()
	src.snap = DevSnapshot{Active: false}
	e.step(now.Add(15 * time.Second))
	e.mu.Lock()
	needsClear, cleared := e.dev.needsClear, e.cleared
	e.mu.Unlock()
	if !needsClear || cleared {
		t.Fatalf("expected needsClear=true and cleared=false after failed clear, got needsClear=%v cleared=%v", needsClear, cleared)
	}
	client.mu.Lock()
	client.err = nil
	nBefore := len(client.activities)
	client.mu.Unlock()
	e.step(now.Add(30 * time.Second))
	e.mu.Lock()
	needsClear, cleared = e.dev.needsClear, e.cleared
	e.mu.Unlock()
	if needsClear || !cleared {
		t.Fatalf("expected needsClear=false and cleared=true after retry, got needsClear=%v cleared=%v", needsClear, cleared)
	}
	if last, n := client.last(); last != nil || n != nBefore+1 {
		t.Fatalf("expected clear retry to send nil activity (count %d -> %d), got %+v", nBefore, n, last)
	}
}

func TestDevPauseClearsAndKeepsTheSnapshotCurrent(t *testing.T) {
	e, _, client, _ := newTestEngine(t, nil)
	src := &stubDevSource{snap: DevSnapshot{Active: true, Tool: "Codex", State: "Thinking", Activity: &discordipc.Activity{Name: "Codex", State: "Thinking"}}}
	e.Dev = src
	now := time.Now()
	e.step(now)
	if last, _ := client.last(); last == nil || last.Name != "Codex" {
		t.Fatalf("expected Codex activity, got %+v", last)
	}
	e.Pause(time.Time{})
	e.step(now.Add(10 * time.Second))
	if last, _ := client.last(); last != nil {
		t.Fatalf("pause did not clear the Dev card: %+v", last)
	}
	src.snap = DevSnapshot{Active: true, Tool: "Codex", State: "Running a command", Activity: &discordipc.Activity{Name: "Codex", State: "Running a command"}}
	e.step(now.Add(20 * time.Second))
	if last, _ := client.last(); last != nil {
		t.Fatalf("a paused engine published the Dev card: %+v", last)
	}
	if st := e.Status(); st.Dev == nil || st.Dev.State != "Running a command" {
		t.Fatalf("Dev snapshot froze while paused: %+v", st.Dev)
	}
	e.Resume()
	e.step(now.Add(30 * time.Second))
	if last, _ := client.last(); last == nil || last.State != "Running a command" {
		t.Fatalf("Dev card not republished after resume: %+v", last)
	}
}
