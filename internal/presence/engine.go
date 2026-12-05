//go:build windows

package presence

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"uika-resonance/internal/art"
	"uika-resonance/internal/browserwin"
	"uika-resonance/internal/config"
	"uika-resonance/internal/discordipc"
	"uika-resonance/internal/player"
	"uika-resonance/internal/smtc"
	"uika-resonance/internal/template"
)

type Status struct {
	ActivityType  string               `json:"activity_type"`
	UpdatedAt     time.Time            `json:"updated_at"`
	Connected     bool                 `json:"discord_connected"`
	Playing       bool                 `json:"playing"`
	Source        string               `json:"source,omitempty"`
	Service       string               `json:"service,omitempty"`
	SmallImage    string               `json:"small_image,omitempty"`
	Published     *discordipc.Activity `json:"published_activity,omitempty"`
	Acknowledged  json.RawMessage      `json:"discord_activity_readback,omitempty"`
	Title         string               `json:"title,omitempty"`
	Artist        string               `json:"artist,omitempty"`
	Album         string               `json:"album,omitempty"`
	Elapsed       float64              `json:"elapsed_sec"`
	Duration      float64              `json:"duration_sec"`
	LastSend      time.Time            `json:"last_send,omitempty"`
	ArtURL        string               `json:"art_url,omitempty"`
	Via           string               `json:"art_via,omitempty"`
	LastErr       string               `json:"last_error,omitempty"`
	Sends         int64                `json:"sends"`
	TestCard      *TestCard            `json:"test_card,omitempty"`
	Paused        bool                 `json:"paused"`
	PausedUntil   *time.Time           `json:"paused_until,omitempty"`
	Hidden        bool                 `json:"hidden,omitempty"`
	HiddenMatches []player.HiddenRule  `json:"hidden_matches,omitempty"`
	PublishReason string               `json:"publish_reason,omitempty"`
	Dev           *DevSnapshot         `json:"dev,omitempty"`
}

type artworkResolver interface {
	Resolve(art.Track, string) art.Lookup
	DefaultURL() string
}

type activityClient interface {
	Alive() bool
	SetActivity(*discordipc.Activity) error
	AcceptedPayload() json.RawMessage
	Ping() error
	Close()
}

type browserClassification struct{ Service, VideoID, Channel string }

type Engine struct {
	EnumerateWindows                  func() []browserwin.Window
	ReadAddressBar                    func(uintptr) (string, error)
	ReadTabNames                      func(uintptr, int) ([]string, error)
	LocalPlayers                      func([]player.Track) []player.Track
	Dev                               DevSource
	dev                               devState
	browserCache                      map[string]browserClassification
	browserPrior                      browserClassification
	browserPriorID                    string
	browserPriorArt                   art.Lookup
	classifyPending, browserRetried   bool
	browserRetryAt                    time.Time
	Cfg                               *config.Holder
	Art                               artworkResolver
	StateDir                          string
	smtcCh                            <-chan []smtc.Track
	spotifyCh                         <-chan player.Track
	mu, stateMu                       sync.Mutex
	ipc                               activityClient
	ipcClientID                       string
	dial                              func(string) (activityClient, error)
	cur, spotify, publishedTrack      *player.Track
	lastSMTCSessions                  []player.Track
	identityAt, lastSend              time.Time
	sentElapsedAt, lastActivity       time.Time
	lastIdentity, sentID, lastErr     string
	sentElapsedSec                    float64
	cleared                           bool
	nextDial, tickEvery               atomic.Int64
	sends                             int64
	lastArtURL, lastDiscordArtURL     string
	lastListenURL, lastVia            string
	artGeneration                     uint64
	artConfig, sentArtURL, sentConfig string
	thumbHad, thumbSettled            bool
	thumbRetries                      int
	thumbRetryAt                      time.Time
	localArtPending, artPending       bool
	wasHidden, unhideArtPending       bool
	published                         *discordipc.Activity
	acknowledged                      json.RawMessage
	test                              testCardState
	pause                             pauseState
	recent                            recentRing
}

func New(cfg *config.Holder, a *art.Resolver, smtcCh <-chan []smtc.Track, spotifyCh <-chan player.Track, stateDir string) *Engine {
	return &Engine{Cfg: cfg, Art: a, smtcCh: smtcCh, spotifyCh: spotifyCh, StateDir: stateDir}
}

func (e *Engine) Run(ctx context.Context) {
	tick := time.NewTicker(tickActive)
	defer tick.Stop()
	idle := idleBackoff{active: tickActive, idle: tickIdle, after: idleAfter}
	e.tickEvery.Store(int64(tickActive))
	retick := func(busy bool) {
		if d, changed := idle.observe(time.Now(), busy); changed {
			tick.Reset(d)
			e.tickEvery.Store(int64(d))
			if d == tickIdle {
				log.Printf("presence: idle, checking every %s", d)
			} else {
				log.Printf("presence: media found, checking every %s", d)
			}
		}
	}
	e.writeState()
	for {
		select {
		case <-ctx.Done():
			e.disconnect()
			return
		case tracks, ok := <-e.smtcCh:
			if !ok {
				e.smtcCh = nil
				e.ingest(nil)
				continue
			}
			e.ingest(tracks)
			if len(tracks) > 0 {
				retick(true)
			}
		case tr, ok := <-e.spotifyCh:
			if !ok {
				e.spotifyCh = nil
				e.mu.Lock()
				e.spotify = nil
				e.mu.Unlock()
				continue
			}
			sp := tr
			e.mu.Lock()
			e.spotify = &sp
			e.mu.Unlock()
			retick(strings.TrimSpace(sp.Title) != "")
		case <-tick.C:
			e.step(time.Now())
			retick(!e.quiet())
		}
	}
}

func (e *Engine) quiet() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.lastSMTCSessions) == 0 && (e.spotify == nil || strings.TrimSpace(e.spotify.Title) == "") &&
		(e.published == nil || e.ipc == nil || !e.ipc.Alive()) && !e.test.requested &&
		e.test.card.State != "sending" && e.test.card.State != "shown" && !e.pauseNearExpiry(time.Now()) && !e.devActiveLocked()
}

func (e *Engine) ingest(tracks []smtc.Track) {
	out := make([]player.Track, 0, len(tracks)+1)
	for _, t := range tracks {
		out = append(out, player.Track{
			Source: smtc.Classify(t.AppID), AppID: t.AppID, Player: smtc.FriendlyName(t.AppID),
			Title: t.Title, Artist: firstNonEmpty(t.Artist, t.AlbumArtist, t.Subtitle),
			Album: t.AlbumTitle, TrackNumber: t.TrackNumber, Playing: t.Playing,
			PositionSec: t.PositionSec, DurationSec: t.DurationSec, LastUpdated: t.LastUpdated, Thumb: t.Thumb,
		})
	}
	e.mu.Lock()
	e.lastSMTCSessions = out
	e.mu.Unlock()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (e *Engine) pick(now time.Time) *player.Track {
	cfg := e.Cfg.Get()
	e.mu.Lock()
	sessions, sp := slices.Clone(e.lastSMTCSessions), e.spotify
	var shown *player.Track
	if e.cur != nil {
		c := *e.cur
		shown = &c
	}
	for i := range sessions {
		if sessions[i].Source == "browser" {
			c := e.browserCache[browserIdentity(sessions[i])]
			sessions[i].Service, sessions[i].VideoID, sessions[i].Channel = c.Service, c.VideoID, c.Channel
		}
	}
	e.mu.Unlock()
	if sp != nil && now.Sub(sp.LastUpdated) < 30*time.Second {
		sessions = append(sessions, *sp)
	} else if sp != nil {
		e.mu.Lock()
		e.spotify = nil
		e.mu.Unlock()
		sp = nil
	}
	if e.LocalPlayers != nil {
		sessions = append(sessions, e.LocalPlayers(sessions)...)
	}
	best := player.ArbitrateKeeping(sessions, cfg.Sources.Order, cfg.Sources.Blocked, shown)
	if best == nil || sp == nil || player.IsBlocked(*sp, cfg.Sources.Blocked) || strings.TrimSpace(sp.Title) == "" {
		return best
	}
	if best.Source == "spotify" && strings.EqualFold(strings.TrimSpace(best.Title), strings.TrimSpace(sp.Title)) {
		enriched := *best
		enriched.ArtURL, enriched.ListenURL = firstNonEmpty(enriched.ArtURL, sp.ArtURL), firstNonEmpty(enriched.ListenURL, sp.ListenURL)
		return &enriched
	}
	if best.Source == "spotifyapi" && best.ArtURL == "" && best.Thumb == nil {
		for _, s := range sessions {
			if s.Source == "spotify" && s.Thumb != nil && strings.EqualFold(strings.TrimSpace(s.Title), strings.TrimSpace(best.Title)) {
				enriched := *best
				enriched.Thumb = s.Thumb
				return &enriched
			}
		}
	}
	return best
}

func (e *Engine) resetArtRetryLocked() {
	e.browserRetried, e.browserRetryAt = false, time.Time{}
	e.thumbHad, e.thumbSettled, e.thumbRetries, e.thumbRetryAt = false, false, 0, time.Time{}
	e.localArtPending, e.artPending, e.unhideArtPending = false, false, false
}

func (e *Engine) step(now time.Time) {
	cfg := e.Cfg.Get()
	minGap := time.Duration(cfg.Presence.MinUpdateSecs) * time.Second
	paused := e.stepPause(now, minGap)
	if !paused && e.stepTestCard(now) {
		return
	}
	resolverKey := artworkConfigKey(cfg)
	e.mu.Lock()
	resolverConfigChanged := e.Art != nil && e.artConfig != resolverKey
	if resolverConfigChanged {
		e.artConfig, e.artGeneration, e.classifyPending = resolverKey, e.artGeneration+1, false
		e.resetArtRetryLocked()
		if slices.ContainsFunc(cfg.Sources.Blocked, func(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "youtube_tabs") }) {
			for key, c := range e.browserCache {
				if c.Service == "youtube" && c.VideoID == "" {
					if e.publishedTrack != nil && browserIdentity(*e.publishedTrack) == key {
						e.publishedTrack.Service = c.Service
					}
					delete(e.browserCache, key)
				}
			}
		}
		if e.browserPrior.VideoID == "" {
			e.browserPrior, e.browserPriorID, e.browserPriorArt = browserClassification{}, "", art.Lookup{}
		}
	}
	e.mu.Unlock()

	cur := e.pick(now)
	id := identityOf(cur)
	e.mu.Lock()
	changed := identityOf(e.cur) != id
	artSourceChanged := !changed && cur != nil && e.cur != nil && cur.ArtURL != "" && cur.ArtURL != e.cur.ArtURL
	if !sameBrowserItem(e.cur, cur) {
		e.browserPrior, e.browserPriorID, e.browserPriorArt = browserClassification{}, "", art.Lookup{}
	}
	e.cur = cur
	if changed || artSourceChanged {
		e.artGeneration++
	}
	identityChanged := id != e.lastIdentity
	if identityChanged {
		e.lastIdentity, e.identityAt, e.wasHidden = id, now, false
		e.lastArtURL, e.lastDiscordArtURL, e.lastListenURL, e.lastVia = "", "", "", ""
		e.resetArtRetryLocked()
	}
	if e.publishedTrack != nil && e.publishedTrack.Source == "browser" {
		if c, ok := e.browserCache[browserIdentity(*e.publishedTrack)]; ok {
			e.publishedTrack.Service = c.Service
		}
	}
	revoked := e.publishedTrack != nil && (player.IsBlocked(*e.publishedTrack, cfg.Sources.Blocked) || player.IsHidden(*e.publishedTrack, cfg.Sources.Hidden))
	canSend := e.lastSend.IsZero() || now.Sub(e.lastSend) >= minGap
	e.mu.Unlock()
	if changed {
		e.writeState()
	}

	if cur != nil && e.stepDev(now, true) {
		// An agent session holds the card over the playing track (Dev priority
		// "agent" or "working"). Forget the track's identity so that when it
		// gets the card back, its artwork resolves and debounce runs again.
		e.mu.Lock()
		e.lastIdentity = ""
		e.mu.Unlock()
		return
	}
	if cur == nil {
		if revoked {
			if canSend {
				e.clear(now, "")
			}
			return
		}
		if e.stepDev(now, false) { // while paused it only refreshes the Dev snapshot and returns false
			return
		}
		if !e.lastActivity.IsZero() && now.Sub(e.lastActivity) > time.Duration(cfg.Presence.IdleClearSecs)*time.Second {
			if !e.cleared {
				e.clear(now, "")
			}
		} else if e.ipcAlive() {
			_ = e.ipc.Ping()
		}
		return
	}
	e.lastActivity = now

	if player.IsHidden(*cur, cfg.Sources.Hidden) {
		e.mu.Lock()
		if !e.wasHidden {
			e.artGeneration++
			e.classifyPending, e.artPending, e.localArtPending, e.unhideArtPending = false, false, false, false
		}
		e.wasHidden = true
		shown := e.published != nil
		e.mu.Unlock()
		if shown && canSend {
			e.clear(now, "")
		}
		return
	}

	e.mu.Lock()
	unhidden := e.wasHidden
	if unhidden {
		e.wasHidden, e.artGeneration, e.localArtPending, e.unhideArtPending, e.sentID = false, e.artGeneration+1, false, e.Art != nil, ""
	}
	_, classified := e.browserCache[browserIdentity(*cur)]
	needsClassification := e.Art != nil && cur.Source == "browser" && !classified && !e.classifyPending
	browserRetry := e.Art != nil && cur.Source == "browser" && !e.classifyPending && !e.browserRetried && !e.browserRetryAt.IsZero() && !now.Before(e.browserRetryAt)
	if browserRetry {
		e.browserRetried, e.browserRetryAt, e.artGeneration = true, time.Time{}, e.artGeneration+1
	}
	e.mu.Unlock()
	if identityChanged || artSourceChanged || needsClassification || resolverConfigChanged || browserRetry || unhidden {
		if revoked && cur.Source == "browser" && canSend {
			e.clear(now, "")
		}
		e.resolveArtAsync(*cur, cfg.Art.Prefer, id, now)
		return
	}

	e.mu.Lock()
	pending, unhideArtPending := e.browserClassificationPendingLocked(cur), e.unhideArtPending
	shouldRefreshLocal := !pending && !e.classifyPending && !e.artPending && e.Art != nil && cur.Thumb != nil && !e.thumbSettled && !e.localArtPending &&
		(!e.thumbHad || (e.thumbRetries < 3 && !e.thumbRetryAt.IsZero() && !now.Before(e.thumbRetryAt)))
	e.mu.Unlock()
	if pending {
		if revoked && canSend {
			e.clear(now, "")
		}
		return
	}
	if unhideArtPending {
		return
	}
	if shouldRefreshLocal {
		e.resolveLocalArtAsync(*cur, id, now)
	}
	if paused || now.Sub(e.identityAt) < time.Duration(cfg.Presence.TrackDebounceMS)*time.Millisecond || !canSend {
		return
	}
	sameTrack := id == e.sentID
	drift := sameTrack && cur.Playing && !e.sentElapsedAt.IsZero() &&
		absDiff(now.Sub(e.sentElapsedAt).Seconds()+e.sentElapsedSec, cur.ElapsedSec(now)) > float64(cfg.Presence.DriftResyncSecs)
	wantsClear := !cur.Playing && (cfg.Presence.PausedMode == "hide" || cfg.Presence.PausedMode == "clear")
	e.mu.Lock()
	artChanged, visChanged, cfgChanged := discordAssetURL(e.lastDiscordArtURL) != e.sentArtURL, e.cleared != wantsClear, !wantsClear && e.sentConfig != presentationConfigKey(cfg)
	connected := e.ipc != nil && e.ipc.Alive() && (e.ipcClientID == "" || e.ipcClientID == discordClientID(cfg, cur))
	e.mu.Unlock()
	if sameTrack && !drift && !artChanged && !visChanged && !cfgChanged && connected {
		return
	}
	e.send(cur, now)
}

func identityOf(t *player.Track) string {
	if t == nil {
		return ""
	}
	if t.Source == "browser" && t.AppID != "" {
		return t.IdentityPlaying() + "\x00" + t.AppID
	}
	return t.IdentityPlaying()
}

func (e *Engine) browserClassificationPendingLocked(t *player.Track) bool {
	return t.Source == "browser" && (e.classifyPending || e.browserCache[browserIdentity(*t)] != (browserClassification{t.Service, t.VideoID, t.Channel}))
}

func browserIdentity(t player.Track) string {
	if t.AppID != "" {
		return t.Identity() + "\x00" + t.AppID
	}
	return t.Identity()
}

func sameBrowserItem(a, b *player.Track) bool {
	return a != nil && b != nil && a.Source == "browser" && b.Source == "browser" && browserIdentity(*a) == browserIdentity(*b)
}

func absDiff(a, b float64) float64 {
	if a > b {
		return a - b
	}
	return b - a
}

func activityType(cfgType string) int {
	switch cfgType {
	case "playing":
		return discordipc.TypePlaying
	case "watching":
		return discordipc.TypeWatching
	default:
		return discordipc.TypeListening
	}
}

func trackActivityType(t *player.Track, cfgType string) string {
	if t.Service == "youtube" || t.Service == "twitch" {
		return "watching"
	}
	if t.Source == "youtubemusic" || t.Service == "youtubemusic" {
		return "listening"
	}
	if cfgType == "watching" || cfgType == "playing" {
		return cfgType
	}
	return "listening"
}

func statusDisplayType(s string) int {
	switch s {
	case "state":
		return 1
	case "details":
		return 2
	default:
		return 0
	}
}

func (e *Engine) ipcAlive() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ipc != nil && e.ipc.Alive()
}

func (e *Engine) ensureIPC(clientID string, now time.Time) bool {
	e.mu.Lock()
	old := e.ipc
	if old != nil && old.Alive() && (e.ipcClientID == "" || e.ipcClientID == clientID) {
		e.mu.Unlock()
		return true
	}
	changedClient := e.ipcClientID != "" && e.ipcClientID != clientID
	e.ipc, e.ipcClientID = nil, clientID
	e.mu.Unlock()
	if old != nil {
		old.Close()
	}
	if changedClient {
		e.nextDial.Store(0)
	}
	if now.UnixNano() < e.nextDial.Load() {
		return false
	}
	dial := e.dial
	if dial == nil {
		dial = func(id string) (activityClient, error) { return discordipc.Connect(id) }
	}
	c, err := dial(clientID)
	e.nextDial.Store(now.Add(10 * time.Second).UnixNano())
	if err != nil {
		e.setErr(err.Error())
		return false
	}
	e.mu.Lock()
	e.ipc, e.ipcClientID, e.cleared = c, clientID, false
	e.mu.Unlock()
	log.Printf("discord: connected (client %s)", clientID)
	return true
}

func (e *Engine) disconnect() {
	e.mu.Lock()
	ipc := e.ipc
	e.ipc = nil
	e.mu.Unlock()
	if ipc != nil {
		ipc.Close()
	}
}

func (e *Engine) setErr(s string) {
	e.mu.Lock()
	changed := e.lastErr != s
	e.lastErr = s
	e.mu.Unlock()
	if changed {
		if s != "" {
			log.Printf("presence: %s", s)
		}
		e.writeState()
	}
}

func (e *Engine) handleSendErr(prefix string, err error, now time.Time) {
	e.setErr(prefix + ": " + err.Error())
	if strings.Contains(err.Error(), "write timed out") {
		e.nextDial.Store(now.Add(time.Second).UnixNano())
	}
	e.disconnect()
}

func (e *Engine) clear(now time.Time, identity string) {
	e.mu.Lock()
	if e.cleared {
		e.sentID, e.dev.needsClear, e.sentArtURL = identity, false, discordAssetURL(e.lastDiscordArtURL)
		e.mu.Unlock()
		return
	}
	clientID := e.ipcClientID
	e.mu.Unlock()
	if clientID == "" {
		clientID = e.Cfg.Get().Discord.ClientID
	}
	if !e.ensureIPC(clientID, now) {
		return
	}
	e.mu.Lock()
	ipc := e.ipc
	e.mu.Unlock()
	if err := ipc.SetActivity(nil); err != nil {
		e.handleSendErr("clear", err, now)
		return
	}
	e.mu.Lock()
	e.cleared, e.sentID, e.dev.sentKey, e.dev.needsClear, e.sentArtURL = true, identity, "", false, discordAssetURL(e.lastDiscordArtURL)
	e.lastSend, e.published, e.publishedTrack, e.acknowledged = now, nil, nil, ipc.AcceptedPayload()
	e.mu.Unlock()
	e.setErr("")
	e.writeState()
}

func artworkConfigKey(cfg *config.Config) string {
	blocked := make([]string, len(cfg.Sources.Blocked))
	for i, v := range cfg.Sources.Blocked {
		blocked[i] = strings.ToLower(strings.TrimSpace(v))
	}
	slices.Sort(blocked)
	key, _ := json.Marshal(struct {
		Prefer  string
		Blocked []string
	}{cfg.Art.Prefer, blocked})
	return string(key)
}

func presentationConfigKey(cfg *config.Config) string {
	key, _ := json.Marshal(struct {
		Discord                         config.Discord
		Type, StatusDisplay, PausedMode string
		Template                        config.Template
		Buttons                         config.Buttons
		Artwork                         string
	}{cfg.Discord, cfg.Presence.Type, cfg.Presence.StatusDisplay, cfg.Presence.PausedMode, cfg.Template, cfg.Buttons, artworkConfigKey(cfg)})
	return string(key)
}

func discordClientID(cfg *config.Config, t *player.Track) string {
	return firstNonEmpty(cfg.Discord.Apps[t.Source], cfg.Discord.ClientID)
}

func (e *Engine) send(t *player.Track, now time.Time) {
	cfg := e.Cfg.Get()
	if player.IsBlocked(*t, cfg.Sources.Blocked) || player.IsHidden(*t, cfg.Sources.Hidden) {
		return
	}
	clientID := discordClientID(cfg, t)
	if strings.TrimSpace(clientID) == "" {
		e.setErr("no discord.client_id configured (run `Yozora.exe setup`)")
		return
	}
	if !e.ensureIPC(clientID, now) {
		return
	}
	details, state, largeText, _ := template.New(cfg.Template.Details, cfg.Template.State, cfg.Template.LargeText, cfg.Template.SmallText, cfg.Template.Paused).Render(*t, now)
	if !t.Playing && (cfg.Presence.PausedMode == "hide" || cfg.Presence.PausedMode == "clear") {
		e.clear(now, identityOf(t))
		return
	}
	a := buildActivity(e.activityName(cfg, t), activityType(trackActivityType(t, cfg.Presence.Type)), statusDisplayType(cfg.Presence.StatusDisplay), details, state, t, now)
	e.mu.Lock()
	ipc, imageURL, listenURL := e.ipc, e.lastDiscordArtURL, e.lastListenURL
	e.mu.Unlock()
	assetImage := discordAssetURL(imageURL)
	a.Assets = &discordipc.Assets{LargeImage: assetImage, LargeText: largeText, SmallImage: cfg.Discord.SmallImage, SmallText: cfg.Discord.AppName}
	if cfg.Buttons.Enabled {
		if target := musicURL(t, listenURL, cfg.Buttons.SpotifySearch); target != "" {
			label := cfg.Buttons.Label
			if label == "" || label == "Listen along" {
				label = "Listen on " + serviceName(t)
				if t.Service == "youtube" {
					label = "Watch on YouTube"
				} else if t.Service == "twitch" {
					label = "Watch on Twitch"
				}
			}
			a.Buttons = append(a.Buttons, discordipc.Button{Label: template.Truncate(label, template.MaxButtonLabel), URL: target})
		}
		if validWebURL(cfg.Buttons.YozoraURL) {
			a.Buttons = append(a.Buttons, discordipc.Button{Label: "Yozora", URL: cfg.Buttons.YozoraURL})
		}
	}
	if err := ipc.SetActivity(a); err != nil {
		e.handleSendErr("send", err, now)
		return
	}
	pt := *t
	pt.Thumb = nil
	e.mu.Lock()
	e.sentID, e.dev.sentKey, e.dev.needsClear, e.sentArtURL, e.sentConfig, e.published = identityOf(t), "", false, assetImage, presentationConfigKey(cfg), a
	e.publishedTrack, e.acknowledged, e.cleared = &pt, ipc.AcceptedPayload(), false
	e.sentElapsedAt, e.sentElapsedSec, e.lastSend = now, t.ElapsedSec(now), now
	e.sends++
	shownArt := e.lastArtURL
	e.mu.Unlock()
	e.recent.add(RecentTrack{Title: t.Title, Artist: t.Artist, Service: serviceName(t), ArtURL: shownArt, At: now})
	e.setErr("")
	e.writeState()
}

func buildActivity(name string, actType, displayType int, details, state string, t *player.Track, now time.Time) *discordipc.Activity {
	a := &discordipc.Activity{Name: name, Type: actType, StatusDisplayType: displayType, Details: details, State: state}
	if t.Playing && t.DurationSec > 0 {
		start := now.Unix() - int64(t.ElapsedSec(now))
		a.Timestamps = &discordipc.Timestamps{Start: start, End: start + int64(t.DurationSec)}
	}
	return a
}

func titlesOf(ws []browserwin.Window) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Title
	}
	return out
}

func (e *Engine) classifyBrowser(t player.Track, enumerate func() []browserwin.Window, readAddress func(uintptr) (string, error), readTabs func(uintptr, int) ([]string, error), tabsEnabled bool) (browserClassification, bool, bool) {
	var c browserClassification
	windows := enumerate()
	titles := titlesOf(windows)
	readAddrChecked := func(svc string, hwnd uintptr, parse func(string) (string, bool), confirm func([]browserwin.Window) bool) (string, bool) {
		cand := t
		cand.Service = svc
		if player.IsBlocked(cand, e.Cfg.Get().Sources.Blocked) {
			return "", false
		}
		raw, err := readAddress(hwnd)
		if err != nil {
			return "", errors.Is(err, browserwin.ErrOmniboxFocused) || errors.Is(err, browserwin.ErrUIABusy)
		}
		if val, ok := parse(raw); ok && confirm(enumerate()) {
			return val, false
		}
		return "", false
	}
	if svc, idx, count := browserwin.MatchBrowserService(titles, t.Title); count >= 1 {
		c.Service = svc
		var transient bool
		if count == 1 {
			hwnd := windows[idx].HWND
			c.VideoID, transient = readAddrChecked(svc, hwnd, browserwin.ParseYouTubeWatchID, func(again []browserwin.Window) bool {
				s2, i, n := browserwin.MatchBrowserService(titlesOf(again), t.Title)
				return n == 1 && s2 == svc && again[i].HWND == hwnd
			})
		}
		return c, true, transient
	}
	if idx, count := browserwin.MatchTwitchTitle(titles, t.Title, t.Artist); count >= 1 {
		c.Service = "twitch"
		var transient bool
		if count == 1 {
			hwnd := windows[idx].HWND
			c.Channel, transient = readAddrChecked("twitch", hwnd, browserwin.ParseTwitchChannel, func(again []browserwin.Window) bool {
				i, n := browserwin.MatchTwitchTitle(titlesOf(again), t.Title, t.Artist)
				return n == 1 && again[i].HWND == hwnd
			})
		}
		return c, true, transient
	}
	if tabsEnabled {
		remaining, pausedSvc := 200, ""
		for i, w := range windows {
			if i >= 8 || remaining <= 0 {
				break
			}
			names, err := readTabs(w.HWND, remaining)
			names = names[:min(len(names), remaining)]
			remaining -= len(names)
			if err == nil {
				if svc, activeAudio, matched := browserwin.MatchTabService(names, t.Title); matched {
					if activeAudio {
						c.Service = svc
						return c, false, false
					}
					pausedSvc = firstNonEmpty(pausedSvc, svc)
				}
			}
		}
		c.Service = pausedSvc
	}
	return c, false, false
}

func (e *Engine) resolveArtAsync(t player.Track, prefer, identity string, now time.Time) {
	if e.Art == nil {
		return
	}
	e.mu.Lock()
	generation, resolverKey := e.artGeneration, artworkConfigKey(e.Cfg.Get())
	previous, previousID, previousArt := e.browserPrior, e.browserPriorID, e.browserPriorArt
	e.artPending, e.classifyPending = true, t.Source == "browser"
	enumerate, readAddress, readTabs := e.EnumerateWindows, e.ReadAddressBar, e.ReadTabNames
	if enumerate == nil {
		enumerate = browserwin.Enumerate
	}
	if readAddress == nil {
		readAddress = browserwin.ReadAddressBar
	}
	if readTabs == nil {
		readTabs = browserwin.ReadTabNames
	}
	tabsEnabled := !slices.ContainsFunc(e.Cfg.Get().Sources.Blocked, func(b string) bool { return strings.EqualFold(strings.TrimSpace(b), "youtube_tabs") })
	e.mu.Unlock()
	go func() {
		var classification browserClassification
		var activeMatch, retained, transientAddressErr bool
		if t.Source == "browser" {
			classification, activeMatch, transientAddressErr = e.classifyBrowser(t, enumerate, readAddress, readTabs, tabsEnabled)
			if !activeMatch && (previous.Service == "youtube" || previous.Service == "youtubemusic") && previousID == browserIdentity(t) {
				classification, retained = previous, true
			}
		}
		e.mu.Lock()
		stale := e.artGeneration != generation || player.IsHidden(t, e.Cfg.Get().Sources.Hidden)
		if stale && e.artGeneration == generation {
			e.artPending, e.classifyPending, e.unhideArtPending = false, false, false
		}
		e.mu.Unlock()
		if stale {
			return
		}
		artSrc := t.Source
		if classification.Service == "youtubemusic" {
			artSrc = "youtubemusic"
		}
		lookup := e.Art.Resolve(art.Track{Source: artSrc, Title: t.Title, Artist: t.Artist, Album: t.Album, ArtURL: t.ArtURL, Thumb: t.Thumb}, prefer)
		applyThumb := func(image, via string) {
			lookup.DiscordURL = image
			if via != "symbol" || lookup.ImageURL == "" || lookup.Via == "symbol" || lookup.Via == "default" {
				lookup.ImageURL, lookup.Via = image, via
			}
		}
		applyServiceFallback := func(sym string, clearListen bool) {
			lookup.DiscordURL = firstNonEmpty(lookup.DiscordURL, sym)
			if clearListen {
				lookup.ListenURL = ""
			}
			if lookup.ImageURL == "" {
				lookup.ImageURL, lookup.Via = sym, "symbol"
			}
		}
		switch classification.Service {
		case "youtube":
			applyServiceFallback(art.YouTubeSymbolURL, true)
		case "youtubemusic":
			lookup.DiscordURL = firstNonEmpty(lookup.DiscordURL, discordAssetURL(lookup.ImageURL))
			applyServiceFallback(art.YouTubeMusicSymbolURL, false)
		case "twitch":
			lookup.DiscordURL = art.TwitchSymbolURL
			applyServiceFallback(art.TwitchSymbolURL, true)
		}
		if classification.Channel != "" {
			image, via := art.TwitchSymbolURL, "symbol"
			if p, ok := e.Art.(interface{ TwitchThumbnail(string) (string, string) }); ok {
				image, via = p.TwitchThumbnail(classification.Channel)
			}
			applyThumb(image, via)
		}
		if classification.VideoID != "" {
			sym := art.YouTubeSymbolURL
			if classification.Service == "youtubemusic" {
				sym = art.YouTubeMusicSymbolURL
			}
			image, via := sym, "symbol"
			if retained && (previousArt.Via == "youtube" || previousArt.Via == "youtube-oembed") && previousArt.DiscordURL != "" {
				image, via = previousArt.DiscordURL, previousArt.Via
			} else if th, ok := e.Art.(interface{ YouTubeThumbnail(string) (string, string) }); ok {
				image, via = th.YouTubeThumbnail(classification.VideoID)
				if via == "symbol" && classification.Service == "youtubemusic" && lookup.DiscordURL != "" {
					image, via = lookup.DiscordURL, lookup.Via
				}
			}
			applyThumb(image, via)
		}
		dashboardArt := firstNonEmpty(lookup.ImageURL, e.Art.DefaultURL())
		discordArt := firstNonEmpty(lookup.DiscordURL, discordAssetURL(dashboardArt))
		e.mu.Lock()
		if e.artGeneration == generation {
			e.artPending, e.unhideArtPending, e.classifyPending = false, false, false
		}
		current := e.artGeneration == generation && artworkConfigKey(e.Cfg.Get()) == resolverKey && e.cur != nil && identityOf(e.cur) == identity && !player.IsHidden(*e.cur, e.Cfg.Get().Sources.Hidden)
		if current {
			if t.Source == "browser" {
				if e.browserCache == nil || len(e.browserCache) >= 16 {
					e.browserCache = make(map[string]browserClassification)
				}
				e.browserCache[browserIdentity(t)] = classification
				e.browserPrior, e.browserPriorID, e.browserPriorArt = classification, browserIdentity(t), lookup
			}
			e.lastArtURL, e.lastDiscordArtURL, e.lastListenURL, e.lastVia = dashboardArt, discordArt, lookup.ListenURL, lookup.Via
			e.thumbHad, e.thumbSettled, e.thumbRetries, e.thumbRetryAt, e.browserRetryAt = t.Thumb != nil, lookup.Via != "" && lookup.Via != "default" && lookup.Via != "symbol", 0, time.Time{}, time.Time{}
			if t.Thumb != nil && !e.thumbSettled {
				e.thumbRetryAt = now.Add(2 * time.Second)
			}
			if transientAddressErr && !e.browserRetried && classification.VideoID == "" && classification.Channel == "" {
				e.browserRetryAt = now.Add(2 * time.Second)
			}
		}
		e.mu.Unlock()
		if current {
			e.writeState()
		}
	}()
}

func (e *Engine) resolveLocalArtAsync(t player.Track, identity string, now time.Time) {
	resolver, ok := e.Art.(interface{ ResolveLocal(art.Track) art.Lookup })
	if !ok {
		e.mu.Lock()
		e.thumbSettled, e.thumbRetryAt = true, time.Time{}
		e.mu.Unlock()
		return
	}
	e.mu.Lock()
	generation, resolverKey := e.artGeneration, artworkConfigKey(e.Cfg.Get())
	e.localArtPending, e.thumbHad, e.thumbRetries, e.thumbRetryAt = true, true, e.thumbRetries+1, now.Add(2*time.Second)
	e.mu.Unlock()
	go func() {
		local := resolver.ResolveLocal(art.Track{Source: t.Source, Title: t.Title, Artist: t.Artist, Album: t.Album, ArtURL: t.ArtURL, Thumb: t.Thumb})
		e.mu.Lock()
		if e.artGeneration == generation {
			e.localArtPending = false
		}
		updated := e.artGeneration == generation && artworkConfigKey(e.Cfg.Get()) == resolverKey && e.cur != nil && identityOf(e.cur) == identity && local.ImageURL != "" && local.Via != ""
		if updated {
			e.lastArtURL, e.lastVia, e.thumbSettled, e.thumbRetryAt = local.ImageURL, local.Via, true, time.Time{}
			e.lastDiscordArtURL = firstNonEmpty(local.DiscordURL, e.lastDiscordArtURL)
		}
		e.mu.Unlock()
		if updated {
			e.writeState()
		}
	}()
}

func (e *Engine) activityName(cfg *config.Config, t *player.Track) string {
	key := t.Source
	if t.Service == "youtube" || t.Service == "twitch" || t.Service == "youtubemusic" {
		key = t.Service
	}
	return firstNonEmpty(cfg.Discord.Names[key], serviceName(t))
}

func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	s := Status{
		UpdatedAt: now, Connected: e.ipc != nil && e.ipc.Alive(),
		LastSend: e.lastSend, LastErr: e.lastErr, Sends: e.sends,
		ArtURL: e.lastArtURL, Via: e.lastVia, Published: e.published, Acknowledged: e.acknowledged,
	}
	if e.test.card.State != "" {
		card := e.test.card
		s.TestCard = &card
	}
	var cfg *config.Config
	if e.Cfg != nil {
		cfg = e.Cfg.Get()
		s.SmallImage = cfg.Discord.SmallImage
	}
	if paused, until := e.pausedLocked(now); paused {
		s.Paused = true
		if !until.IsZero() {
			s.PausedUntil = &until
		}
	}
	overMedia := e.devOverMediaLocked()
	if e.cur != nil && !overMedia {
		s.Playing, s.Source, s.Service = e.cur.Playing, e.cur.Source, serviceName(e.cur)
		cfgType := ""
		if cfg != nil {
			cfgType = cfg.Presence.Type
			s.HiddenMatches = player.MatchingHiddenRules(*e.cur, cfg.Sources.Hidden)
			s.Hidden = len(s.HiddenMatches) > 0
		}
		s.ActivityType = trackActivityType(e.cur, cfgType)
		s.Title, s.Artist, s.Album, s.Elapsed, s.Duration = e.cur.Title, e.cur.Artist, e.cur.Album, e.cur.ElapsedSec(now), e.cur.DurationSec
	}
	e.fillDevStatusLocked(&s, e.cur == nil || overMedia)
	switch {
	case e.lastErr != "":
		s.PublishReason = "error"
	case s.Paused:
		s.PublishReason = "paused_sharing"
	case (e.cur == nil || overMedia) && s.Dev != nil && s.Dev.Active:
		s.PublishReason = "discord_disconnected"
		if s.Connected {
			s.PublishReason = "publishing"
		}
	case e.cur == nil:
		s.PublishReason = "idle"
	case s.Hidden:
		s.PublishReason = "hidden"
	case e.browserClassificationPendingLocked(e.cur):
		s.PublishReason = "pending_classification"
	case !e.cur.Playing && cfg != nil && (cfg.Presence.PausedMode == "hide" || cfg.Presence.PausedMode == "clear"):
		s.PublishReason = "paused_playback"
	case e.unhideArtPending:
		s.PublishReason = "debouncing"
	case !s.Connected:
		s.PublishReason = "discord_disconnected"
	case e.published != nil && !e.cleared && e.test.card.State != "shown" && e.sentID == identityOf(e.cur):
		s.PublishReason = "publishing"
	default:
		s.PublishReason = "debouncing"
	}
	return s
}

func (e *Engine) CurrentTrack() (player.Track, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cur == nil {
		return player.Track{}, false
	}
	t := *e.cur
	t.Thumb = nil
	return t, true
}

func (e *Engine) writeState() {
	if e.StateDir == "" {
		return
	}
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	if b, err := json.MarshalIndent(e.Status(), "", "  "); err == nil && os.MkdirAll(e.StateDir, 0o755) == nil {
		final := filepath.Join(e.StateDir, "state.json")
		if os.WriteFile(final+".tmp", b, 0o644) == nil {
			_ = os.Rename(final+".tmp", final)
		}
	}
}
