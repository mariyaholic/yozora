//go:build windows

package presence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"uika-resonance/internal/art"
	"uika-resonance/internal/browserwin"
	"uika-resonance/internal/config"
	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/player"
	"uika-resonance/internal/smtc"
)

type recordingActivityClient struct {
	mu         sync.Mutex
	activities []*discordipc.Activity
	err        error
	echo       json.RawMessage
	alive      bool
}

func (c *recordingActivityClient) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.alive || c.echo == nil
}
func (c *recordingActivityClient) Close()      { c.mu.Lock(); c.alive = false; c.mu.Unlock() }
func (c *recordingActivityClient) Ping() error { return nil }
func (c *recordingActivityClient) AcceptedPayload() json.RawMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.echo
}
func (c *recordingActivityClient) SetActivity(a *discordipc.Activity) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.activities = append(c.activities, a)
	return c.err
}
func (c *recordingActivityClient) last() (*discordipc.Activity, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.activities) == 0 {
		return nil, 0
	}
	return c.activities[len(c.activities)-1], len(c.activities)
}

type artworkRequest struct {
	prefer string
	track  art.Track
	result chan art.Lookup
}
type queuedArtwork struct {
	requests chan artworkRequest
	release  chan struct{}
	localFn  func(art.Track) art.Lookup
}

func (a *queuedArtwork) Resolve(track art.Track, prefer string) art.Lookup {
	req := artworkRequest{prefer, track, make(chan art.Lookup, 1)}
	a.requests <- req
	select {
	case l := <-req.result:
		return l
	case <-a.release:
		return art.Lookup{}
	}
}
func (a *queuedArtwork) DefaultURL() string { return "" }
func (a *queuedArtwork) YouTubeThumbnail(id string) (string, string) {
	return "https://i.ytimg.com/vi/" + id + "/mqdefault.jpg", "youtube"
}
func (a *queuedArtwork) TwitchThumbnail(l string) (string, string) {
	return art.TwitchPreviewURL(l), "twitch"
}
func (a *queuedArtwork) ResolveLocal(t art.Track) art.Lookup {
	if a.localFn != nil {
		return a.localFn(t)
	}
	return art.Lookup{}
}

func newTestEngine(t *testing.T, rules []player.HiddenRule, tracks ...player.Track) (*Engine, *queuedArtwork, *recordingActivityClient, func([]player.HiddenRule)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.toml")
	cfg := config.Defaults()
	cfg.Sources.Hidden = rules
	_ = config.Save(cfg, path)
	h, err := config.NewHolder(path)
	if err != nil {
		t.Fatal(err)
	}
	res := &queuedArtwork{requests: make(chan artworkRequest, 8), release: make(chan struct{})}
	t.Cleanup(func() { close(res.release) })
	c := &recordingActivityClient{alive: true}
	set := func(next []player.HiddenRule) {
		cfg.Sources.Hidden = next
		_ = config.Save(cfg, path)
		_, _ = h.Reload()
	}
	return &Engine{
		ReadTabNames: func(uintptr, int) ([]string, error) { return nil, nil }, ReadAddressBar: func(uintptr) (string, error) { return "", nil },
		EnumerateWindows: func() []browserwin.Window { return nil }, Cfg: h, Art: res, ipc: c, lastSMTCSessions: tracks,
	}, res, c, set
}

func nextReq(t *testing.T, res *queuedArtwork, title string) artworkRequest {
	t.Helper()
	synctest.Wait()
	select {
	case r := <-res.requests:
		if r.track.Title != title {
			t.Fatalf("art req %q, want %q", r.track.Title, title)
		}
		return r
	default:
		t.Fatalf("no art req for %q", title)
		return artworkRequest{}
	}
}

func TestBuildActivityAndPresentation(t *testing.T) {
	now := time.Unix(1_760_000_000, 0)
	tr := &player.Track{Title: "Let Down", Artist: "Radiohead", Playing: true, PositionSec: 81.49, DurationSec: 275.756, LastUpdated: now}
	if act := buildActivity("Yozora", discordipc.TypeListening, 0, "Let Down", "Radiohead", tr, now); act.Name != "Yozora" || act.Type != discordipc.TypeListening || act.Timestamps == nil {
		t.Fatalf("activity: %+v", act)
	}
	for k, want := range map[string]int{"app": 0, "name": 0, "state": 1, "details": 2} {
		if statusDisplayType(k) != want {
			t.Fatalf("statusDisplayType(%q)", k)
		}
	}
	for _, tc := range []struct{ source, direct, lookup, wantURL, wantName string }{
		{"spotify", "", "https://music.apple.com/us/album/x/1?i=2", "https://open.spotify.com/search/fixture%20song%20fixture%20artist", "Spotify"},
		{"spotifyapi", "https://open.spotify.com/track/fixture", "", "https://open.spotify.com/track/fixture", "Spotify"},
		{"applemusic", "", "https://music.apple.com/us/album/x/1?i=2", "https://music.apple.com/us/album/x/1?i=2", "Apple Music"},
		{"applemusic", "", "", "https://music.apple.com/us/search?term=fixture+song+fixture+artist", "Apple Music"},
	} {
		e, _, c, _ := newTestEngine(t, nil)
		track := &player.Track{Source: tc.source, Title: "fixture song", Artist: "fixture artist", Album: "fixture album", Playing: true, LastUpdated: now, DurationSec: 200, ListenURL: tc.direct}
		e.cur, e.lastArtURL, e.lastDiscordArtURL, e.lastListenURL = track, "https://example.test/album.jpg", "https://example.test/album.jpg", tc.lookup
		e.send(track, now)
		if a := c.activities[0]; a.Name != tc.wantName || len(a.Buttons) != 2 || a.Buttons[0].URL != tc.wantURL {
			t.Fatalf("%s: %+v", tc.source, a)
		}
	}
	for _, tc := range []struct{ appID, want string }{
		{"TIDAL.exe", "Tidal"}, {"foobar2000.exe", "foobar2000"}, {"AppleInc.AppleMusicWin_nzyj5cx40ttqa!App", "Apple Music"},
		{"VideoLAN.VLC_paz6r1rewnh0a!App", "VLC"}, {"MSEdge", "Microsoft Edge"}, {"strawberry.exe", "Strawberry"},
	} {
		if got := serviceName(&player.Track{Source: smtc.Classify(tc.appID), AppID: tc.appID, Player: smtc.FriendlyName(tc.appID)}); got != tc.want {
			t.Errorf("%s -> %s", tc.appID, got)
		}
	}
}

func TestArtworkEnrichmentCancellationAndLocalRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		tr := player.Track{Source: "spotify", Player: "Spotify", Title: "current track", Artist: "artist", Album: "album", Playing: true, LastUpdated: now, DurationSec: 200}
		e, q, c, _ := newTestEngine(t, nil, tr)
		e.step(now)
		req := nextReq(t, q, tr.Title)
		e.step(now.Add(2 * time.Second))
		if len(c.activities) != 1 || c.activities[0].Details != tr.Title {
			t.Fatalf("metadata delayed: %+v", c.activities)
		}
		req.result <- art.Lookup{ImageURL: "https://example.test/cover.jpg", ListenURL: "https://example.test/track", Via: "itunes"}
		synctest.Wait()
		e.step(now.Add(20 * time.Second))
		if len(c.activities) != 2 || c.activities[1].Assets.LargeImage != "https://example.test/cover.jpg" {
			t.Fatalf("enrichment failed: %+v", c.activities)
		}
	})
	for _, mode := range []string{"nil-gap", "different-track"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				n := time.Now()
				t1 := player.Track{Source: "spotify", Title: "returning track", Artist: "a", Playing: true, LastUpdated: n}
				eng, res, _, _ := newTestEngine(t, nil, t1)
				eng.step(n)
				first := nextReq(t, res, t1.Title)
				eng.lastSMTCSessions = nil
				if mode == "different-track" {
					eng.lastSMTCSessions = []player.Track{{Source: "spotify", Title: "other", Artist: "b", Playing: true, LastUpdated: n}}
				}
				eng.step(n.Add(250 * time.Millisecond))
				if mode == "different-track" {
					nextReq(t, res, "other").result <- art.Lookup{ImageURL: "https://example.test/other.jpg"}
				}
				first.result <- art.Lookup{ImageURL: "https://example.test/stale.jpg"}
				synctest.Wait()
				if eng.Status().ArtURL == "https://example.test/stale.jpg" {
					t.Fatal("stale artwork leaked")
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		now, attempts := time.Now(), 0
		tr := player.Track{Source: "spotify", Title: "Song", Playing: true, LastUpdated: now, Thumb: func() ([]byte, error) { return []byte("png"), nil }}
		e, q, _, _ := newTestEngine(t, nil, tr)
		q.localFn = func(art.Track) art.Lookup {
			if attempts++; attempts == 1 {
				return art.Lookup{}
			}
			return art.Lookup{ImageURL: "http://127.0.0.1:9/thumb.png", Via: "smtc"}
		}
		e.step(now)
		nextReq(t, q, "Song").result <- art.Lookup{}
		synctest.Wait()
		e.step(now.Add(2 * time.Second))
		synctest.Wait()
		e.step(now.Add(5 * time.Second))
		synctest.Wait()
		if e.Status().ArtURL != "http://127.0.0.1:9/thumb.png" || attempts != 2 {
			t.Fatalf("local retry: %q %d", e.Status().ArtURL, attempts)
		}
	})
}

func TestPausePoliciesRevocationAndLocalPlayers(t *testing.T) {
	for _, modes := range []struct{ from, to string }{{"show", "hide"}, {"hide", "show"}} {
		t.Run(modes.from+"->"+modes.to, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				tr := player.Track{Source: "spotify", Title: "song", Artist: "artist", Playing: true, LastUpdated: now}
				e, res, c, _ := newTestEngine(t, nil, tr)
				e.Cfg.Get().Presence.PausedMode = modes.from
				e.step(now)
				nextReq(t, res, tr.Title).result <- art.Lookup{ImageURL: "https://example.test/cover.jpg"}
				synctest.Wait()
				tr.Playing = false
				e.lastSMTCSessions = []player.Track{tr}
				e.step(now.Add(2 * time.Second))
				nextReq(t, res, tr.Title).result <- art.Lookup{ImageURL: "https://example.test/cover.jpg"}
				synctest.Wait()
				e.step(now.Add(3 * time.Second))
				e.Cfg.Get().Presence.PausedMode = modes.to
				e.step(now.Add(9 * time.Second))
				if len(c.activities) != 2 || (c.activities[1] == nil) != (modes.to == "hide") {
					t.Fatalf("policy switch: %+v", c.activities)
				}
				c.err = errors.New("rejected")
				e.Cfg.Get().Presence.PausedMode = modes.from
				e.step(now.Add(15 * time.Second))
				if e.Status().LastErr == "" {
					t.Fatal("missing error")
				}
				c.err, e.ipc = nil, c
				e.step(now.Add(16 * time.Second))
				if e.Status().LastErr != "" || len(c.activities) != 4 {
					t.Fatalf("retry failed: %+v err=%q", c.activities, e.Status().LastErr)
				}
			})
		})
	}
	now := time.Now()
	e, _, c, _ := newTestEngine(t, nil, player.Track{Source: "browser", AppID: "org.mozilla.firefox", Title: "video", Playing: true, LastUpdated: now})
	e.Art, e.Cfg.Get().Sources.Blocked, e.Cfg.Get().Sources.Order = nil, nil, []string{"browser", "spotify", "generic"}
	e.LocalPlayers = func([]player.Track) []player.Track {
		return []player.Track{{Source: "generic", AppID: "vlc.exe", Player: "VLC", Title: "Local Song", Playing: true, LastUpdated: now}}
	}
	e.step(now)
	e.step(now.Add(time.Second))
	if len(c.activities) != 1 || c.activities[0].Details != "video" {
		t.Fatalf("browser not selected: %+v", c.activities)
	}
	e.Cfg.Get().Sources.Blocked = []string{"browser"}
	e.step(now.Add(6 * time.Second))
	e.step(now.Add(7 * time.Second))
	if len(c.activities) != 2 || c.activities[1].Details != "Local Song" {
		t.Fatalf("LocalPlayers fallback: %+v", c.activities)
	}
	e.Cfg.Get().Sources.Blocked = []string{"browser", "generic"}
	e.step(now.Add(13 * time.Second))
	if len(c.activities) != 3 || c.activities[2] != nil {
		t.Fatalf("revoked not cleared: %+v", c.activities)
	}
}

func TestYouTubeTwitchAndRetention(t *testing.T) {
	for _, tc := range []struct {
		name, winTitle, addr, tab, wantName, wantImg string
		wantType                                     int
		blocked                                      []string
	}{
		{"yt-watch", "Video - YouTube - Google Chrome", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "", "YouTube", "https://i.ytimg.com/vi/dQw4w9WgXcQ/mqdefault.jpg", 3, nil},
		{"yt-shorts", "Video - YouTube - Brave", "https://www.youtube.com/shorts/dQw4w9WgXcQ", "", "YouTube", "https://i.ytimg.com/vi/dQw4w9WgXcQ/mqdefault.jpg", 3, nil},
		{"yt-tab-ff", "Unrelated - Mozilla Firefox", "", "Video - YouTube - Playing audio", "YouTube", art.YouTubeSymbolURL, 3, nil},
		{"ytm-browser", "Video - YouTube Music - Brave", "https://music.youtube.com/watch?v=dQw4w9WgXcQ", "", "YouTube Music", "https://i.ytimg.com/vi/dQw4w9WgXcQ/mqdefault.jpg", 2, nil},
		{"ytm-tab-cat", "Unrelated - Microsoft Edge", "", "Video - YouTube Music - Audio playing", "YouTube Music", "https://is1-ssl.mzstatic.com/ytm.jpg", 2, nil},
		{"twitch-live", "artist - Twitch - Microsoft\u200b Edge", "https://www.twitch.tv/streamer", "", "Twitch", art.TwitchPreviewURL("streamer"), 3, nil},
		{"yt-blocked", "Video - YouTube - Google Chrome", "", "", "", "", 0, []string{"youtube"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				e, q, c, _ := newTestEngine(t, nil, player.Track{Source: "browser", AppID: "msedge", Title: "Video", Artist: "Artist", Playing: true, LastUpdated: now})
				e.Cfg.Get().Sources.Blocked = tc.blocked
				e.EnumerateWindows = func() []browserwin.Window { return []browserwin.Window{{HWND: 42, Title: tc.winTitle}} }
				e.ReadAddressBar = func(uintptr) (string, error) { return tc.addr, nil }
				e.ReadTabNames = func(uintptr, int) ([]string, error) {
					if tc.tab == "" {
						return nil, nil
					}
					return []string{tc.tab}, nil
				}
				e.step(now)
				lk := art.Lookup{}
				if tc.name == "ytm-tab-cat" {
					lk = art.Lookup{ImageURL: tc.wantImg, DiscordURL: tc.wantImg, Via: "itunes"}
				}
				nextReq(t, q, "Video").result <- lk
				synctest.Wait()
				e.step(now.Add(7 * time.Second))
				if tc.wantName == "" {
					if len(c.activities) != 0 {
						t.Fatalf("blocked published: %+v", c.activities)
					}
					return
				}
				if len(c.activities) != 1 || c.activities[0].Name != tc.wantName || c.activities[0].Type != tc.wantType || c.activities[0].Assets.LargeImage != tc.wantImg {
					t.Fatalf("got %+v", c.activities)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		now, fg := time.Now(), "First Video - YouTube - Microsoft Edge"
		e, q, c, _ := newTestEngine(t, nil, player.Track{Source: "browser", AppID: "msedge", Title: "First Video", Playing: true, LastUpdated: now})
		e.Cfg.Get().Sources.Blocked = nil
		e.EnumerateWindows = func() []browserwin.Window { return []browserwin.Window{{HWND: 1, Title: fg}} }
		e.ReadAddressBar = func(uintptr) (string, error) { return "https://www.youtube.com/watch?v=dQw4w9WgXcQ", nil }
		e.ReadTabNames = func(uintptr, int) ([]string, error) {
			return []string{e.lastSMTCSessions[0].Title + " - YouTube - Audio playing"}, nil
		}
		e.step(now)
		nextReq(t, q, "First Video").result <- art.Lookup{}
		synctest.Wait()
		e.step(now.Add(time.Second))
		fg, e.lastSMTCSessions[0].Playing = "Unrelated - Microsoft Edge", false
		e.step(now.Add(7 * time.Second))
		nextReq(t, q, "First Video").result <- art.Lookup{}
		synctest.Wait()
		e.step(now.Add(8 * time.Second))
		if c.activities[len(c.activities)-1].Assets.LargeImage != "https://i.ytimg.com/vi/dQw4w9WgXcQ/mqdefault.jpg" {
			t.Fatal("lost retained video ID")
		}
		e.lastSMTCSessions[0] = player.Track{Source: "browser", AppID: "msedge", Title: "Second Video", Playing: true, LastUpdated: now.Add(9 * time.Second)}
		e.step(now.Add(9 * time.Second))
		nextReq(t, q, "Second Video").result <- art.Lookup{}
		synctest.Wait()
		e.step(now.Add(16 * time.Second))
		if last := c.activities[len(c.activities)-1]; last.Assets.LargeImage != art.YouTubeSymbolURL || e.browserCache[browserIdentity(e.lastSMTCSessions[0])].VideoID != "" {
			t.Fatalf("leaked previous video ID: %+v", last.Assets)
		}
	})
}

func TestHiddenRulesPublishReasonsIdleRecentAndTestCard(t *testing.T) {
	now := time.Now()
	tr := player.Track{Source: "spotify", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: now}
	e, _, c, _ := newTestEngine(t, []player.HiddenRule{{Artist: " mira "}}, tr)
	e.Art = nil
	for i := 0; i < 10; i++ {
		e.step(now.Add(time.Duration(i) * time.Second))
	}
	e.send(&tr, now.Add(time.Minute))
	if len(c.activities) != 0 || !e.Status().Hidden || e.Status().Title != "Night Walk" {
		t.Fatalf("hidden track failed: %d %+v", len(c.activities), e.Status())
	}
	synctest.Test(t, func(t *testing.T) {
		n := time.Now()
		am := player.Track{Source: "applemusic", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: n}
		eng, res, cl, set := newTestEngine(t, []player.HiddenRule{{Title: am.Title}}, am)
		eng.step(n)
		set(nil)
		eng.step(n.Add(time.Second))
		req := nextReq(t, res, am.Title)
		eng.step(n.Add(2 * time.Second))
		if len(cl.activities) != 0 || eng.Status().PublishReason != "debouncing" {
			t.Fatalf("published before unhide art: %+v", cl.activities)
		}
		req.result <- art.Lookup{ImageURL: "https://is1-ssl.mzstatic.com/cover", Via: "itunes"}
		synctest.Wait()
		eng.step(n.Add(3 * time.Second))
		if len(cl.activities) != 1 || cl.activities[0].Assets.LargeImage != "https://is1-ssl.mzstatic.com/cover" {
			t.Fatalf("unhide publish failed: %+v", cl.activities)
		}
	})
	r1, r2 := player.HiddenRule{Artist: "Mira"}, player.HiddenRule{Title: "* (Live)"}
	eh, _, _, _ := newTestEngine(t, []player.HiddenRule{r1, {Artist: "Other"}, r2})
	eh.cur = &player.Track{Artist: "Mira", Title: "Song (Live)"}
	if s := eh.Status(); !s.Hidden || !reflect.DeepEqual(s.HiddenMatches, []player.HiddenRule{r1, r2}) {
		t.Fatalf("HiddenMatches = %+v", s.HiddenMatches)
	}
	for _, tc := range []struct {
		prep func(*Engine)
		want string
	}{
		{func(e *Engine) { e.cur = nil }, "idle"}, {func(e *Engine) { e.lastErr = "boom" }, "error"},
		{func(e *Engine) { e.pause = pauseState{active: true} }, "paused_sharing"},
		{func(e *Engine) { e.Cfg.Get().Sources.Hidden = []player.HiddenRule{{Title: "Song"}} }, "hidden"},
		{func(e *Engine) { e.cur.Source = "browser"; e.classifyPending = true }, "pending_classification"},
		{func(e *Engine) { e.cur.Playing = false; e.Cfg.Get().Presence.PausedMode = "hide" }, "paused_playback"},
		{func(e *Engine) { e.ipc = nil }, "discord_disconnected"},
		{func(e *Engine) { e.published = &discordipc.Activity{}; e.sentID = identityOf(e.cur) }, "publishing"},
		{func(e *Engine) {}, "debouncing"},
	} {
		eng, _, _, _ := newTestEngine(t, nil)
		eng.cur = &player.Track{Source: "spotify", Title: "Song", Playing: true}
		tc.prep(eng)
		if got := eng.Status().PublishReason; got != tc.want {
			t.Fatalf("PublishReason = %q, want %q", got, tc.want)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		h, _ := config.NewHolder(filepath.Join(t.TempDir(), "cadence.toml"))
		smtcCh, spotifyCh, cl := make(chan []smtc.Track), make(chan player.Track), &recordingActivityClient{alive: true}
		eng := &Engine{Cfg: h, smtcCh: smtcCh, spotifyCh: spotifyCh, dial: func(string) (activityClient, error) { return cl, nil }}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { eng.Run(ctx); close(done) }()
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if time.Duration(eng.tickEvery.Load()) != tickIdle {
			t.Fatal("did not back off")
		}
		smtcCh <- []smtc.Track{{AppID: "Spotify.exe", Title: "Song", Playing: true, LastUpdated: time.Now()}}
		synctest.Wait()
		if time.Duration(eng.tickEvery.Load()) != tickActive {
			t.Fatal("did not wake")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if got, n := cl.last(); n == 0 || got == nil {
			t.Fatal("not published")
		}
		eng.Pause(time.Now().Add(time.Minute))
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if got, _ := cl.last(); got != nil {
			t.Fatal("pause did not clear")
		}
		time.Sleep(55 * time.Second)
		synctest.Wait()
		if got, _ := cl.last(); got == nil {
			t.Fatal("pause expiry did not republish")
		}
		cancel()
		<-done
	})
	var r recentRing
	for i := 0; i < recentMax+5; i++ {
		r.add(RecentTrack{Title: fmt.Sprint("t", i), Artist: "A", Service: "Spotify", At: time.Unix(int64(i)*60, 0)})
	}
	if got := r.list(); len(got) != recentMax || got[0].Title != "t24" {
		t.Fatalf("recent ring: %+v", got)
	}
	t0 := time.Unix(1_760_000_000, 0)
	e2 := &Engine{dial: func(id string) (activityClient, error) {
		if id == "a" {
			return nil, errors.New("offline")
		}
		return &recordingActivityClient{alive: true}, nil
	}}
	if e2.ensureIPC("a", t0) || e2.ensureIPC("a", t0.Add(time.Second)) || !e2.ensureIPC("b", t0.Add(2*time.Second)) {
		t.Fatal("dial backoff isolation failed")
	}
	stDir := t.TempDir()
	(&Engine{StateDir: stDir}).setErr("send: err")
	if b, err := os.ReadFile(filepath.Join(stDir, "state.json")); err != nil || len(b) == 0 {
		t.Fatalf("state.json missing: %v", err)
	}
	tcClient := &recordingActivityClient{echo: json.RawMessage(`{"details":"Yozora test card"}`)}
	h, _ := config.NewHolder(filepath.Join(t.TempDir(), "missing.toml"))
	et := &Engine{Cfg: h, dial: func(string) (activityClient, error) { tcClient.alive = true; return tcClient, nil }}
	if et.SendTestCard() != nil || !errors.Is(et.SendTestCard(), ErrTestCardBusy) {
		t.Fatal("test card send/busy failed")
	}
	et.step(t0)
	if len(tcClient.activities) != 1 || !et.Status().TestCard.Confirmed {
		t.Fatalf("test card: %+v", et.Status().TestCard)
	}
	et.step(t0.Add(TestCardFor))
	if len(tcClient.activities) != 2 || tcClient.activities[1] != nil || et.Status().TestCard.State != "done" {
		t.Fatalf("test card expiry: %+v", tcClient.activities)
	}
}
