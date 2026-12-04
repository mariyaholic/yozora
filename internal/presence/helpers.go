//go:build windows

package presence

import (
	"errors"
	"log"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/player"
)

const (
	tickActive  = 250 * time.Millisecond
	tickIdle    = 2 * time.Second
	idleAfter   = time.Minute
	nearExpiry  = 2 * tickIdle
	TestCardFor = 15 * time.Second
	recentMax   = 20
)

var (
	ErrPaused          = errors.New("sharing is paused")
	ErrTestCardBusy    = errors.New("a test card is already showing")
	videoIDPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	twitchLoginPattern = regexp.MustCompile(`^[a-z0-9_]{3,25}$`)
)

type idleBackoff struct {
	active, idle, after time.Duration
	quietSince          time.Time
	slow                bool
}

func (b *idleBackoff) observe(now time.Time, busy bool) (time.Duration, bool) {
	if busy || b.idle <= b.active {
		was := b.slow
		b.quietSince, b.slow = time.Time{}, false
		return b.active, was
	}
	if b.quietSince.IsZero() {
		b.quietSince = now
	}
	if !b.slow && now.Sub(b.quietSince) >= b.after {
		b.slow = true
		return b.idle, true
	}
	if b.slow {
		return b.idle, false
	}
	return b.active, false
}

type pauseState struct {
	active bool
	until  time.Time
}

func (e *Engine) Pause(until time.Time) {
	e.mu.Lock()
	e.pause, e.test.requested = pauseState{active: true, until: until}, false
	if e.test.card.State == "sending" || e.test.card.State == "shown" {
		e.test.card = TestCard{State: "done"}
	}
	e.mu.Unlock()
	if until.IsZero() {
		log.Println("presence: sharing paused")
	} else {
		log.Printf("presence: sharing paused until %s", until.Format(time.TimeOnly))
	}
	e.writeState()
}

func (e *Engine) Resume() {
	e.mu.Lock()
	was := e.pause.active
	e.pause = pauseState{}
	e.mu.Unlock()
	if was {
		log.Println("presence: sharing resumed")
		e.writeState()
	}
}

func (e *Engine) Paused(now time.Time) (bool, time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pausedLocked(now)
}

func (e *Engine) pausedLocked(now time.Time) (bool, time.Time) {
	if !e.pause.active || (!e.pause.until.IsZero() && !now.Before(e.pause.until)) {
		return false, time.Time{}
	}
	return true, e.pause.until
}

func (e *Engine) stepPause(now time.Time, minGap time.Duration) bool {
	e.mu.Lock()
	if !e.pause.active {
		e.mu.Unlock()
		return false
	}
	if paused, _ := e.pausedLocked(now); !paused {
		e.pause = pauseState{}
		e.mu.Unlock()
		log.Println("presence: pause ended, sharing resumed")
		e.writeState()
		return false
	}
	shown, lastSend := e.published != nil, e.lastSend
	e.mu.Unlock()
	if shown && (lastSend.IsZero() || now.Sub(lastSend) >= minGap) {
		e.clear(now, "")
	}
	return true
}

func (e *Engine) pauseNearExpiry(now time.Time) bool {
	return e.pause.active && !e.pause.until.IsZero() && e.pause.until.Sub(now) < nearExpiry
}

type TestCard struct {
	State     string    `json:"state"`
	Until     time.Time `json:"until,omitempty"`
	Confirmed bool      `json:"confirmed"`
	Error     string    `json:"error,omitempty"`
}

type testCardState struct {
	requested bool
	card      TestCard
}

func (e *Engine) SendTestCard() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if paused, _ := e.pausedLocked(time.Now()); paused {
		return ErrPaused
	}
	if e.test.requested || e.test.card.State == "sending" || e.test.card.State == "shown" {
		return ErrTestCardBusy
	}
	e.test.requested, e.test.card = true, TestCard{State: "sending"}
	return nil
}

func confirmedPayload(raw []byte) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != "{}"
}

func (e *Engine) stepTestCard(now time.Time) bool {
	e.mu.Lock()
	requested, state, until := e.test.requested, e.test.card.State, e.test.card.Until
	e.test.requested = false
	e.mu.Unlock()
	if requested {
		return e.publishTestCard(now)
	}
	if state != "shown" {
		return false
	}
	if now.Before(until) {
		return true
	}
	e.mu.Lock()
	e.test.card.State, e.test.card.Until, e.sentID, e.sentConfig = "done", time.Time{}, "", ""
	e.mu.Unlock()
	e.clear(now, "")
	e.writeState()
	return false
}

func (e *Engine) publishTestCard(now time.Time) bool {
	cfg := e.Cfg.Get()
	fail := func(msg string) bool {
		e.mu.Lock()
		e.test.card = TestCard{State: "failed", Error: msg}
		e.mu.Unlock()
		e.writeState()
		return false
	}
	clientID := strings.TrimSpace(cfg.Discord.ClientID)
	if clientID == "" {
		return fail("no Discord application ID is configured")
	}
	e.nextDial.Store(0)
	if !e.ensureIPC(clientID, now) {
		e.mu.Lock()
		msg := firstNonEmpty(e.lastErr, "Discord did not answer")
		e.mu.Unlock()
		return fail(msg)
	}
	e.mu.Lock()
	ipc := e.ipc
	e.mu.Unlock()
	a := &discordipc.Activity{
		Name: "Yozora", Type: discordipc.TypeListening, Details: "Yozora test card",
		State:  "Checking that your profile shows Yozora",
		Assets: &discordipc.Assets{LargeImage: cfg.Discord.SmallImage, LargeText: "Test card", SmallImage: cfg.Discord.SmallImage, SmallText: "Yozora"},
	}
	if err := ipc.SetActivity(a); err != nil {
		e.setErr("test card: " + err.Error())
		e.disconnect()
		return fail(err.Error())
	}
	payload := ipc.AcceptedPayload()
	e.mu.Lock()
	e.test.card = TestCard{State: "shown", Until: now.Add(TestCardFor), Confirmed: confirmedPayload(payload)}
	e.published, e.publishedTrack, e.acknowledged, e.cleared, e.sentID, e.dev.sentKey, e.lastSend = a, nil, payload, false, "", "", now
	e.sends++
	e.mu.Unlock()
	e.setErr("")
	e.writeState()
	return true
}

type RecentTrack struct {
	Title   string    `json:"title"`
	Artist  string    `json:"artist"`
	Service string    `json:"service"`
	ArtURL  string    `json:"art_url,omitempty"`
	At      time.Time `json:"at"`
}

type recentRing struct {
	mu    sync.Mutex
	items []RecentTrack
}

func sameRecent(a, b RecentTrack) bool {
	return a.Title == b.Title && a.Artist == b.Artist && a.Service == b.Service
}

func (r *recentRing) add(t RecentTrack) {
	if t.Title == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.items) > 0 && sameRecent(r.items[0], t) {
		r.items[0].ArtURL = firstNonEmpty(t.ArtURL, r.items[0].ArtURL)
		return
	}
	for i, old := range r.items {
		if sameRecent(old, t) {
			t.ArtURL = firstNonEmpty(t.ArtURL, old.ArtURL)
			r.items = append(r.items[:i], r.items[i+1:]...)
			break
		}
	}
	r.items = append([]RecentTrack{t}, r.items...)
	if len(r.items) > recentMax {
		r.items = r.items[:recentMax]
	}
}

func (r *recentRing) list() []RecentTrack {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]RecentTrack(nil), r.items...)
}
func (e *Engine) Recent() []RecentTrack { return e.recent.list() }

func serviceName(t *player.Track) string {
	switch t.Service {
	case "youtube":
		return "YouTube"
	case "youtubemusic":
		return "YouTube Music"
	case "twitch":
		return "Twitch"
	}
	switch t.Source {
	case "youtubemusic":
		return "YouTube Music"
	case "spotify", "spotifyapi":
		return "Spotify"
	case "applemusic":
		return "Apple Music"
	default:
		return firstNonEmpty(strings.TrimSpace(t.Player), "Media Player")
	}
}

func validWebURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

func platformURL(raw, host string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), host) && u.User == nil
}

func discordAssetURL(raw string) string {
	if !validWebURL(raw) {
		return ""
	}
	u, _ := url.Parse(raw)
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return ""
	}
	return raw
}

func musicURL(t *player.Track, resolved string, spotifySearch bool) string {
	switch t.Service {
	case "youtube":
		if videoIDPattern.MatchString(t.VideoID) {
			return "https://www.youtube.com/watch?v=" + t.VideoID
		}
		return ""
	case "youtubemusic":
		if videoIDPattern.MatchString(t.VideoID) {
			return "https://music.youtube.com/watch?v=" + t.VideoID
		}
		return ""
	case "twitch":
		if twitchLoginPattern.MatchString(t.Channel) {
			return "https://www.twitch.tv/" + t.Channel
		}
		return ""
	}
	query := strings.TrimSpace(t.Title + " " + t.Artist)
	switch t.Source {
	case "youtubemusic":
		return ""
	case "spotify", "spotifyapi":
		if platformURL(t.ListenURL, "open.spotify.com") {
			return t.ListenURL
		}
		if spotifySearch && query != "" {
			return "https://open.spotify.com/search/" + url.PathEscape(query)
		}
	case "applemusic":
		if platformURL(t.ListenURL, "music.apple.com") {
			return t.ListenURL
		}
		if platformURL(resolved, "music.apple.com") {
			return resolved
		}
		if query != "" {
			return "https://music.apple.com/us/search?term=" + url.QueryEscape(query)
		}
	default:
		if validWebURL(t.ListenURL) {
			return t.ListenURL
		}
	}
	return ""
}
