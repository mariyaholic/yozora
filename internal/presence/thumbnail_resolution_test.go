//go:build windows

package presence

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"uika-resonance/internal/art"
	"uika-resonance/internal/browserwin"
	"uika-resonance/internal/player"
)

type localCapableArtwork struct {
	*queuedArtwork
	mu           sync.Mutex
	localCalls   int
	localLookup  func(art.Track) art.Lookup
	ytResult     func(string) (string, string)
	twitchResult func(string) (string, string)
}

func (a *localCapableArtwork) ResolveLocal(t art.Track) art.Lookup {
	a.mu.Lock()
	a.localCalls++
	fn := a.localLookup
	a.mu.Unlock()
	if fn != nil {
		return fn(t)
	}
	return art.Lookup{}
}

func (a *localCapableArtwork) YouTubeThumbnail(id string) (string, string) {
	if a.ytResult != nil {
		return a.ytResult(id)
	}
	return art.YouTubeSymbolURL, "symbol"
}

func (a *localCapableArtwork) TwitchThumbnail(ch string) (string, string) {
	if a.twitchResult != nil {
		return a.twitchResult(ch)
	}
	return art.TwitchSymbolURL, "symbol"
}

func TestSpotifyCrossEnrichmentAndDelayedArt(t *testing.T) {
	t.Run("delayed-spotifyapi-art-and-listen-url", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			smtcTrack := player.Track{
				Source:      "spotify",
				Player:      "Spotify",
				Title:       "Delayed Song",
				Artist:      "Artist",
				Album:       "Album",
				Playing:     true,
				LastUpdated: now,
			}
			e, resolver := newArtworkTestEngine(t, smtcTrack)
			client := e.ipc.(*recordingActivityClient)

			e.step(now)
			req1 := nextArtworkRequest(t, resolver, smtcTrack.Title)
			if req1.track.ArtURL != "" {
				t.Fatalf("expected empty initial ArtURL, got %q", req1.track.ArtURL)
			}
			req1.result <- art.Lookup{}
			synctest.Wait()

			e.step(now.Add(2 * time.Second))
			if len(client.activities) != 1 {
				t.Fatalf("initial publish count = %d, want 1", len(client.activities))
			}

			e.mu.Lock()
			e.spotify = &player.Track{
				Source:      "spotifyapi",
				Player:      "Spotify",
				Title:       "delayed song",
				Artist:      "Artist",
				ArtURL:      "https://i.scdn.co/image/cover",
				ListenURL:   "https://open.spotify.com/track/123",
				Playing:     true,
				LastUpdated: now.Add(3 * time.Second),
			}
			e.mu.Unlock()

			e.step(now.Add(3 * time.Second))
			req2 := nextArtworkRequest(t, resolver, smtcTrack.Title)
			if req2.track.ArtURL != "https://i.scdn.co/image/cover" {
				t.Fatalf("cross-enriched ArtURL = %q, want Spotify cover", req2.track.ArtURL)
			}
			req2.result <- art.Lookup{ImageURL: req2.track.ArtURL, Via: "spotify"}
			synctest.Wait()

			e.step(now.Add(8 * time.Second))
			if len(client.activities) != 2 {
				t.Fatalf("republish count = %d, want 2", len(client.activities))
			}
			act := client.activities[1]
			if act.Assets.LargeImage != "https://i.scdn.co/image/cover" {
				t.Fatalf("LargeImage = %q, want Spotify cover", act.Assets.LargeImage)
			}
			if len(act.Buttons) == 0 || act.Buttons[0].URL != "https://open.spotify.com/track/123" {
				t.Fatalf("expected Spotify listen button, got %+v", act.Buttons)
			}
		})
	})

	t.Run("mismatching-title-does-not-leak", func(t *testing.T) {
		now := time.Now()
		smtcTrack := player.Track{Source: "spotify", Title: "Track A", Playing: true, LastUpdated: now}
		e, _ := newArtworkTestEngine(t, smtcTrack)
		e.spotify = &player.Track{
			Source:      "spotifyapi",
			Title:       "Track B",
			ArtURL:      "https://i.scdn.co/image/wrong",
			ListenURL:   "https://open.spotify.com/track/wrong",
			Playing:     true,
			LastUpdated: now,
		}
		picked := e.pick(now)
		if picked == nil || picked.Source != "spotify" || picked.ArtURL != "" || picked.ListenURL != "" {
			t.Fatalf("mismatched spotifyapi leaked onto spotify: %+v", picked)
		}
	})

	t.Run("blocked-spotifyapi-does-not-leak", func(t *testing.T) {
		now := time.Now()
		smtcTrack := player.Track{Source: "spotify", Title: "Track A", Playing: true, LastUpdated: now}
		e, _ := newArtworkTestEngine(t, smtcTrack)
		e.Cfg.Get().Sources.Blocked = []string{"spotifyapi"}
		e.spotify = &player.Track{
			Source:      "spotifyapi",
			Title:       "Track A",
			ArtURL:      "https://i.scdn.co/image/blocked",
			ListenURL:   "https://open.spotify.com/track/blocked",
			Playing:     true,
			LastUpdated: now,
		}
		picked := e.pick(now)
		if picked == nil || picked.ArtURL != "" || picked.ListenURL != "" {
			t.Fatalf("blocked spotifyapi leaked onto spotify: %+v", picked)
		}
	})

	t.Run("spotifyapi-without-art-reuses-smtc-thumb", func(t *testing.T) {
		now := time.Now()
		thumbFn := func() ([]byte, error) { return []byte("img"), nil }
		smtcTrack := player.Track{Source: "spotify", Title: "Local Track", Playing: false, Thumb: thumbFn, LastUpdated: now}
		e, _ := newArtworkTestEngine(t, smtcTrack)
		e.Cfg.Get().Sources.Order = []string{"spotifyapi", "spotify"}
		e.spotify = &player.Track{
			Source:      "spotifyapi",
			Title:       "Local Track",
			Playing:     true,
			LastUpdated: now,
		}
		picked := e.pick(now)
		if picked == nil || picked.Source != "spotifyapi" || picked.Thumb == nil {
			t.Fatalf("expected spotifyapi to borrow spotify SMTC thumb, got %+v", picked)
		}
	})
}

func TestLateSMTCThumbnailAndRetry(t *testing.T) {
	t.Run("late-browser-thumb-updates-dashboard-and-keeps-youtube-symbol", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			track := player.Track{Source: "browser", Title: "Video", Playing: true, LastUpdated: now}
			e, queued := newArtworkTestEngine(t, track)
			artwork := &localCapableArtwork{
				queuedArtwork: queued,
				localLookup: func(tr art.Track) art.Lookup {
					if tr.Thumb == nil {
						return art.Lookup{}
					}
					return art.Lookup{ImageURL: "http://127.0.0.1:49152/art/late.png", Via: "smtc"}
				},
			}
			e.Art = artwork
			e.Cfg.Get().Sources.Blocked = nil
			enums := 0
			e.EnumerateWindows = func() []browserwin.Window {
				enums++
				return []browserwin.Window{{HWND: 10, Title: "Video - YouTube - Google Chrome"}}
			}
			e.ReadAddressBar = func(uintptr) (string, error) {
				return "https://www.youtube.com/watch?v=dQw4w9WgXcQ", nil
			}

			e.step(now)
			req := nextArtworkRequest(t, queued, track.Title)
			req.result <- art.Lookup{}
			synctest.Wait()

			e.step(now.Add(7 * time.Second))
			if e.Status().ArtURL != art.YouTubeSymbolURL || e.Status().Via != "symbol" {
				t.Fatalf("initial status = (%q, %q), want symbol", e.Status().ArtURL, e.Status().Via)
			}
			enumsAfterInitial := enums

			e.lastSMTCSessions[0].Thumb = func() ([]byte, error) { return []byte("png"), nil }
			e.step(now.Add(8 * time.Second))
			synctest.Wait()

			if enums != enumsAfterInitial {
				t.Fatalf("EnumerateWindows ran during local refresh: before=%d after=%d", enumsAfterInitial, enums)
			}
			if e.Status().ArtURL != "http://127.0.0.1:49152/art/late.png" || e.Status().Via != "smtc" {
				t.Fatalf("late SMTC status = (%q, %q), want SMTC art", e.Status().ArtURL, e.Status().Via)
			}
			e.mu.Lock()
			discordArt := e.lastDiscordArtURL
			e.mu.Unlock()
			if discordArt != art.YouTubeSymbolURL {
				t.Fatalf("lastDiscordArtURL = %q, want %q", discordArt, art.YouTubeSymbolURL)
			}
		})
	})

	t.Run("transient-thumb-error-retries-after-backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			track := player.Track{
				Source:      "generic",
				Player:      "Player",
				Title:       "Local Tune",
				Playing:     true,
				Thumb:       func() ([]byte, error) { return []byte("png"), nil },
				LastUpdated: now,
			}
			e, queued := newArtworkTestEngine(t, track)
			artwork := &localCapableArtwork{queuedArtwork: queued}
			attempts := 0
			artwork.localLookup = func(art.Track) art.Lookup {
				attempts++
				if attempts == 1 {
					return art.Lookup{}
				}
				return art.Lookup{ImageURL: "http://127.0.0.1:49152/art/retry.png", Via: "smtc"}
			}
			e.Art = artwork
			e.Cfg.Get().Sources.Blocked = nil

			e.step(now)
			nextArtworkRequest(t, queued, track.Title).result <- art.Lookup{}
			synctest.Wait()

			e.step(now.Add(1 * time.Second))
			synctest.Wait()
			if attempts != 0 {
				t.Fatalf("retried too early: %d attempts", attempts)
			}

			e.step(now.Add(2 * time.Second))
			synctest.Wait()
			e.step(now.Add(4 * time.Second))
			synctest.Wait()
			e.step(now.Add(6 * time.Second))
			synctest.Wait()

			if attempts != 2 {
				t.Fatalf("local attempts = %d, want 2 (fail then settle)", attempts)
			}
			if e.Status().ArtURL != "http://127.0.0.1:49152/art/retry.png" || e.Status().Via != "smtc" {
				t.Fatalf("settled status = (%q, %q), want smtc retry art", e.Status().ArtURL, e.Status().Via)
			}
		})
	})

	t.Run("youtube-symbol-fallback-preserves-initial-smtc-dashboard-art", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			now := time.Now()
			track := player.Track{
				Source:      "browser",
				Title:       "Video",
				Playing:     true,
				Thumb:       func() ([]byte, error) { return []byte("png"), nil },
				LastUpdated: now,
			}
			e, queued := newArtworkTestEngine(t, track)
			artwork := &localCapableArtwork{queuedArtwork: queued}
			e.Art = artwork
			e.Cfg.Get().Sources.Blocked = nil
			e.EnumerateWindows = func() []browserwin.Window {
				return []browserwin.Window{{HWND: 11, Title: "Video - YouTube - Google Chrome"}}
			}
			e.ReadAddressBar = func(uintptr) (string, error) {
				return "https://www.youtube.com/watch?v=dQw4w9WgXcQ", nil
			}

			e.step(now)
			nextArtworkRequest(t, queued, track.Title).result <- art.Lookup{
				ImageURL: "http://127.0.0.1:49152/art/initial.png",
				Via:      "smtc",
			}
			synctest.Wait()
			e.step(now.Add(7 * time.Second))

			if e.Status().ArtURL != "http://127.0.0.1:49152/art/initial.png" || e.Status().Via != "smtc" {
				t.Fatalf("dashboard status = (%q, %q), want SMTC preserved", e.Status().ArtURL, e.Status().Via)
			}
			act := e.ipc.(*recordingActivityClient).activities[0]
			if act.Assets.LargeImage != art.YouTubeSymbolURL {
				t.Fatalf("Discord LargeImage = %q, want %q", act.Assets.LargeImage, art.YouTubeSymbolURL)
			}
		})
	})
}

func TestBrowserTransientAddressRetry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		wantReads int
	}{
		{name: "omnibox-focused-recovers", err: browserwin.ErrOmniboxFocused, wantReads: 2},
		{name: "uia-busy-recovers", err: browserwin.ErrUIABusy, wantReads: 2},
		{name: "permanent-error-no-retry", err: errors.New("fatal"), wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				track := player.Track{Source: "browser", Title: "Video", Playing: true, LastUpdated: now}
				e, queued := newArtworkTestEngine(t, track)
				artwork := &localCapableArtwork{
					queuedArtwork: queued,
					ytResult: func(id string) (string, string) {
						return "https://i.ytimg.com/vi/" + id + "/mqdefault.jpg", "youtube"
					},
				}
				e.Art = artwork
				e.Cfg.Get().Sources.Blocked = nil
				e.EnumerateWindows = func() []browserwin.Window {
					return []browserwin.Window{{HWND: 42, Title: "Video - YouTube - Google Chrome"}}
				}
				reads := 0
				e.ReadAddressBar = func(uintptr) (string, error) {
					reads++
					if reads == 1 {
						return "", tc.err
					}
					return "https://www.youtube.com/watch?v=dQw4w9WgXcQ", nil
				}

				e.step(now)
				nextArtworkRequest(t, queued, track.Title).result <- art.Lookup{}
				synctest.Wait()

				e.step(now.Add(1 * time.Second))
				synctest.Wait()
				if reads != 1 {
					t.Fatalf("retried before 2s window: reads=%d", reads)
				}

				e.step(now.Add(2 * time.Second))
				if tc.wantReads == 2 {
					nextArtworkRequest(t, queued, track.Title).result <- art.Lookup{}
					synctest.Wait()
				}

				e.step(now.Add(7 * time.Second))
				if reads != tc.wantReads {
					t.Fatalf("ReadAddressBar reads = %d, want %d", reads, tc.wantReads)
				}
				c := e.browserCache[browserIdentity(track)]
				if tc.wantReads == 2 && c.VideoID != "dQw4w9WgXcQ" {
					t.Fatalf("retry did not recover VideoID: %+v", c)
				}
				if tc.wantReads == 1 && c.VideoID != "" {
					t.Fatalf("unexpected VideoID after permanent error: %+v", c)
				}
			})
		})
	}
}
