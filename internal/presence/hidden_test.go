//go:build windows

package presence

import (
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"uika-resonance/internal/art"
	"uika-resonance/internal/browserwin"
	"uika-resonance/internal/config"
	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/player"
)

func hiddenFixture(t *testing.T, rules []player.HiddenRule) (*Engine, *recordingActivityClient, func([]player.HiddenRule)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.toml")
	cfg := config.Defaults()
	cfg.Sources.Hidden = rules
	if err := config.Save(cfg, path); err != nil {
		t.Fatal(err)
	}
	holder, err := config.NewHolder(path)
	if err != nil {
		t.Fatal(err)
	}
	client := &recordingActivityClient{}
	set := func(next []player.HiddenRule) {
		cfg.Sources.Hidden = next
		if err := config.Save(cfg, path); err != nil {
			t.Fatal(err)
		}
		if _, err := holder.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	return &Engine{Cfg: holder, ipc: client}, client, set
}

func TestHiddenTrackIsNeverSent(t *testing.T) {
	now := time.Now()
	track := player.Track{Source: "spotify", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: now}
	engine, client, _ := hiddenFixture(t, []player.HiddenRule{{Artist: " mira "}})
	engine.lastSMTCSessions = []player.Track{track}
	for i := 0; i < 40; i++ {
		engine.step(now.Add(time.Duration(i) * time.Second))
	}
	if len(client.activities) != 0 {
		t.Fatalf("hidden track produced %d frames", len(client.activities))
	}
	s := engine.Status()
	if !s.Hidden || s.Title != "Night Walk" {
		t.Fatalf("panel should still see the hidden track: %+v", s)
	}
	if got, ok := engine.CurrentTrack(); !ok || got.Title != "Night Walk" {
		t.Fatalf("CurrentTrack = %+v, %v", got, ok)
	}
	// send itself refuses too, whatever path reaches it.
	engine.send(&track, now.Add(time.Minute))
	if len(client.activities) != 0 {
		t.Fatal("send published a hidden track")
	}
}

func TestHiddenTrackSkipsArtworkAndBrowserClassification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		track := player.Track{Source: "browser", Title: "Night Walk", Playing: true, LastUpdated: now}
		engine, client, _ := hiddenFixture(t, []player.HiddenRule{{Title: "Night *"}})
		resolver := &queuedArtwork{requests: make(chan artworkRequest, 8), release: make(chan struct{})}
		defer close(resolver.release)
		engine.Art = resolver
		engine.lastSMTCSessions = []player.Track{track}
		enumerations := 0
		engine.EnumerateWindows = func() []browserwin.Window {
			enumerations++
			return nil
		}
		for i := 0; i < 5; i++ {
			engine.step(now.Add(time.Duration(i) * time.Second))
			synctest.Wait()
		}
		if len(client.activities) != 0 || len(resolver.requests) != 0 || enumerations != 0 {
			t.Fatalf("hidden track produced %d Discord frames, %d artwork requests, and %d browser scans",
				len(client.activities), len(resolver.requests), enumerations)
		}
	})
}

func TestUnhiddenTrackPublishesWithResolvedArtwork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		track := player.Track{Source: "applemusic", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: now}
		engine, client, set := hiddenFixture(t, []player.HiddenRule{{Title: track.Title}})
		resolver := &queuedArtwork{requests: make(chan artworkRequest, 4), release: make(chan struct{})}
		defer close(resolver.release)
		engine.Art = resolver
		engine.lastSMTCSessions = []player.Track{track}
		engine.step(now)

		set(nil)
		engine.step(now.Add(time.Second))
		req := nextArtworkRequest(t, resolver, track.Title)
		engine.step(now.Add(2 * time.Second))
		if len(client.activities) != 0 {
			t.Fatalf("published %d frames before artwork resolved", len(client.activities))
		}
		if s := engine.Status(); s.PublishReason != "debouncing" {
			t.Fatalf("PublishReason while resolving artwork after unhide = %q, want debouncing", s.PublishReason)
		}
		const cover = "https://is1-ssl.mzstatic.com/image/cover"
		const listen = "https://music.apple.com/us/song/night-walk/123"
		req.result <- art.Lookup{ImageURL: cover, ListenURL: listen, Via: "itunes"}
		synctest.Wait()
		engine.step(now.Add(3 * time.Second))
		if len(client.activities) != 1 || client.activities[0] == nil {
			t.Fatalf("Discord frames = %+v, want one activity", client.activities)
		}
		card := client.activities[0]
		if card.Assets == nil || card.Assets.LargeImage != cover || len(card.Buttons) == 0 || card.Buttons[0].URL != listen {
			t.Fatalf("Discord card artwork = %+v, buttons = %+v", card.Assets, card.Buttons)
		}
	})
}

func TestStatusReportsMatchingHiddenRules(t *testing.T) {
	artist := player.HiddenRule{Artist: "Mira"}
	wildcard := player.HiddenRule{Title: "* (Live)"}
	exact := player.HiddenRule{Artist: "Mira", Title: "Night Walk (Live)"}
	engine, _, _ := hiddenFixture(t, []player.HiddenRule{artist, {Artist: "Other"}, wildcard, exact})
	engine.cur = &player.Track{Artist: "Mira", Title: "Night Walk (Live)"}
	s := engine.Status()
	if want := []player.HiddenRule{artist, wildcard, exact}; !s.Hidden || !reflect.DeepEqual(s.HiddenMatches, want) {
		t.Fatalf("Hidden = %v, HiddenMatches = %+v, want true and %+v", s.Hidden, s.HiddenMatches, want)
	}
	engine.cur = &player.Track{Title: "Day Walk"}
	if s := engine.Status(); s.Hidden || s.HiddenMatches != nil {
		t.Fatalf("Hidden = %v, HiddenMatches = %+v for visible track", s.Hidden, s.HiddenMatches)
	}
}

func TestStatusPublishReason(t *testing.T) {
	for _, tc := range []struct {
		name    string
		want    string
		prepare func(*Engine)
	}{
		{"idle while sharing paused", "idle", func(e *Engine) {
			e.cur = nil
			e.pause.active = true
		}},
		{"sharing paused with hidden track", "paused_sharing", func(e *Engine) {
			e.cur.Title = "Hidden"
			e.pause.active = true
		}},
		{"hidden with paused playback", "hidden", func(e *Engine) {
			e.cur.Title = "Hidden"
			e.cur.Playing = false
		}},
		{"paused playback in hide mode", "paused_playback", func(e *Engine) { e.cur.Playing = false }},
		{"paused playback in clear mode", "paused_playback", func(e *Engine) {
			e.cur.Playing = false
			e.Cfg.Get().Presence.PausedMode = "clear"
		}},
		{"browser classification pending", "pending_classification", func(e *Engine) {
			e.cur.Source = "browser"
			e.classifyPending = true
		}},
		{"browser classification cache differs", "pending_classification", func(e *Engine) {
			e.cur.Source = "browser"
			e.cur.Service = "youtube"
			e.cur.VideoID = "current"
			e.cur.Channel = "Mira"
			e.browserCache = map[string]browserClassification{
				browserIdentity(*e.cur): {Service: "youtube", VideoID: "previous", Channel: "Mira"},
			}
		}},
		{"error during browser classification", "error", func(e *Engine) {
			e.cur.Source = "browser"
			e.classifyPending = true
			e.lastErr = "IPC error"
		}},
		{"unhide artwork pending while disconnected", "debouncing", func(e *Engine) {
			e.unhideArtPending = true
			e.ipc = nil
		}},
		{"error while disconnected", "error", func(e *Engine) {
			e.ipc = nil
			e.lastErr = "IPC error"
		}},
		{"disconnected with published activity", "discord_disconnected", func(e *Engine) {
			e.ipc = nil
			e.published = &discordipc.Activity{}
		}},
		{"publishing", "publishing", func(e *Engine) {
			e.published = &discordipc.Activity{}
			e.sentID = identityOf(e.cur)
		}},
		{"test card shown", "debouncing", func(e *Engine) {
			e.published = &discordipc.Activity{}
			e.sentID = identityOf(e.cur)
			e.test.card.State = "shown"
		}},
		{"debouncing", "debouncing", func(*Engine) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, _, _ := hiddenFixture(t, []player.HiddenRule{{Title: "Hidden"}})
			engine.cur = &player.Track{Source: "spotify", Title: "Visible", Playing: true}
			engine.Cfg.Get().Presence.PausedMode = "hide"
			tc.prepare(engine)
			if got := engine.Status().PublishReason; got != tc.want {
				t.Fatalf("PublishReason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStatusDebouncesNewTrackWhilePreviousCardIsShown(t *testing.T) {
	now := time.Now()
	engine, client, _ := hiddenFixture(t, nil)
	track := player.Track{Source: "spotify", Title: "Night Walk", Playing: true, LastUpdated: now}
	engine.lastSMTCSessions = []player.Track{track}
	engine.step(now)
	engine.step(now.Add(time.Second))
	if s := engine.Status(); s.PublishReason != "publishing" || len(client.activities) != 1 {
		t.Fatalf("first track status = %+v, frames = %d", s, len(client.activities))
	}

	track.Title = "Day Walk"
	engine.lastSMTCSessions = []player.Track{track}
	engine.step(now.Add(2 * time.Second))
	if s := engine.Status(); s.Title != track.Title || s.Published == nil || s.PublishReason != "debouncing" || len(client.activities) != 1 {
		t.Fatalf("replacement status = %+v, frames = %d", s, len(client.activities))
	}
}

func TestStatusReportsFailedClearForHiddenTrack(t *testing.T) {
	now := time.Now()
	engine, client, set := hiddenFixture(t, nil)
	track := player.Track{Source: "spotify", Title: "Night Walk", Playing: true, LastUpdated: now}
	engine.lastSMTCSessions = []player.Track{track}
	engine.step(now)
	sentAt := now.Add(time.Second)
	engine.step(sentAt)
	if len(client.activities) != 1 || client.activities[0] == nil {
		t.Fatal("fixture did not publish the track")
	}

	set([]player.HiddenRule{{Title: track.Title}})
	client.err = errors.New("Discord rejected the clear")
	engine.step(sentAt.Add(time.Duration(engine.Cfg.Get().Presence.MinUpdateSecs) * time.Second))
	if s := engine.Status(); !s.Hidden || s.PublishReason != "error" || s.LastErr != "clear: Discord rejected the clear" {
		t.Fatalf("status after failed clear = %+v", s)
	}
}

func TestShownCardIsClearedWhenItsTrackBecomesHidden(t *testing.T) {
	now := time.Now()
	track := player.Track{Source: "spotify", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: now}
	engine, client, set := hiddenFixture(t, nil)
	engine.lastSMTCSessions = []player.Track{track}
	engine.step(now)
	engine.step(now.Add(time.Second))
	if len(client.activities) != 1 || client.activities[0] == nil {
		t.Fatal("fixture not published")
	}

	set([]player.HiddenRule{{Title: "night walk"}})
	engine.step(now.Add(2 * time.Second))
	if len(client.activities) != 1 {
		t.Fatal("cleared before the rate gate")
	}
	clearedAt := now.Add(6 * time.Second)
	engine.step(clearedAt)
	if len(client.activities) != 2 || client.activities[1] != nil || engine.Status().Published != nil {
		t.Fatalf("hidden track's card was not cleared: %d frames", len(client.activities))
	}
	for i := 1; i <= 20; i++ {
		engine.step(clearedAt.Add(time.Duration(i) * time.Second))
	}
	if len(client.activities) != 2 {
		t.Fatalf("hidden track sent %d extra frames", len(client.activities)-2)
	}

	set(nil)
	engine.step(now.Add(40 * time.Second))
	engine.step(now.Add(41 * time.Second))
	if len(client.activities) != 3 || client.activities[2] == nil {
		t.Fatal("removing the rule did not bring the card back")
	}
}

func TestHiddenPublishedTrackClearsAtRateGateAfterPlaybackEnds(t *testing.T) {
	now := time.Now()
	track := player.Track{Source: "spotify", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: now}
	engine, client, set := hiddenFixture(t, nil)
	engine.lastSMTCSessions = []player.Track{track}
	engine.step(now)
	sentAt := now.Add(time.Second)
	engine.step(sentAt)
	if len(client.activities) != 1 || client.activities[0] == nil {
		t.Fatal("fixture did not publish the track")
	}

	set([]player.HiddenRule{{Title: track.Title}})
	engine.step(sentAt.Add(time.Second))
	engine.lastSMTCSessions = nil
	gate := sentAt.Add(time.Duration(engine.Cfg.Get().Presence.MinUpdateSecs) * time.Second)
	engine.step(gate.Add(-time.Millisecond))
	if _, ok := engine.CurrentTrack(); ok || len(client.activities) != 1 {
		t.Fatalf("before the rate gate, current track present = %v, frames = %d", ok, len(client.activities))
	}

	engine.step(gate)
	if len(client.activities) != 2 || client.activities[1] != nil || engine.Status().Published != nil {
		t.Fatalf("at the rate gate, Discord frames = %+v", client.activities)
	}
}

func TestHiddenReplacementClearsThePreviousCard(t *testing.T) {
	now := time.Now()
	first := player.Track{Source: "spotify", Title: "Fine", Artist: "Okay", Playing: true, LastUpdated: now}
	engine, client, _ := hiddenFixture(t, []player.HiddenRule{{Artist: "Secret *"}})
	engine.lastSMTCSessions = []player.Track{first}
	engine.step(now)
	engine.step(now.Add(time.Second))
	if len(client.activities) != 1 {
		t.Fatal("fixture not published")
	}
	engine.lastSMTCSessions = []player.Track{{Source: "spotify", Title: "Hush", Artist: "Secret Band", Playing: true, LastUpdated: now}}
	for i := 2; i < 20; i++ {
		engine.step(now.Add(time.Duration(i) * time.Second))
	}
	if len(client.activities) != 2 || client.activities[1] != nil {
		t.Fatalf("expected one card then one clear, got %d frames", len(client.activities))
	}
}

func TestPausedBrowserPendingClassificationReason(t *testing.T) {
	now := time.Now()
	engine, _, _ := hiddenFixture(t, nil)
	engine.Cfg.Get().Sources.Blocked = nil
	engine.Cfg.Get().Presence.PausedMode = "hide"
	engine.cur = &player.Track{Source: "browser", AppID: "chrome", Title: "Paused Clip", Playing: false, LastUpdated: now}
	engine.classifyPending = true
	if got := engine.Status().PublishReason; got != "pending_classification" {
		t.Fatalf("PublishReason = %q, want pending_classification", got)
	}
}

func TestHideDuringClassificationAbortsArtResolve(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		track := player.Track{Source: "browser", AppID: "chrome", Title: "Clip", Artist: "Creator", Playing: true, LastUpdated: now}
		engine, _, set := hiddenFixture(t, nil)
		engine.Cfg.Get().Sources.Blocked = nil
		engine.lastSMTCSessions = []player.Track{track}
		entered, release := make(chan struct{}), make(chan struct{})
		engine.EnumerateWindows = func() []browserwin.Window {
			close(entered)
			<-release
			return []browserwin.Window{{HWND: 1, Title: "Clip - YouTube - Google Chrome"}}
		}
		var resolved atomic.Int32
		engine.Art = &countingHiddenArt{onResolve: func() { resolved.Add(1) }}

		engine.step(now)
		<-entered
		set([]player.HiddenRule{{Title: "Clip"}})
		engine.step(now.Add(time.Second))
		close(release)
		synctest.Wait()

		if resolved.Load() != 0 {
			t.Fatalf("Art.Resolve called %d times after track became hidden", resolved.Load())
		}
	})
}

type countingHiddenArt struct {
	onResolve func()
}

func (c *countingHiddenArt) Resolve(art.Track, string) art.Lookup {
	if c.onResolve != nil {
		c.onResolve()
	}
	return art.Lookup{ImageURL: "https://example.test/cover.jpg", Via: "itunes"}
}
func (c *countingHiddenArt) DefaultURL() string { return "" }
