//go:build windows && yozoradev

package presence

import (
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
	if st := e.Status(); st.Dev == nil || !st.Dev.Active || st.Service != "Codex" {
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
