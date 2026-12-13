//go:build windows

package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"uika-resonance/assets"
	"uika-resonance/internal/config"
	"uika-resonance/internal/player"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/spotifyapi"
	"uika-resonance/internal/sysutil"
	"uika-resonance/internal/update"
	"uika-resonance/internal/version"
)

//go:embed ui.html
var uiHTML string

//go:embed fonts/*.woff2
var fontFiles embed.FS

const (
	spotifyCallbackPath = "/spotify/callback"
	maxPauseMinutes     = 24 * 60
)

var (
	errUnknownSource    = errors.New("unknown source")
	canonicalSources    = config.OrderSources
	configMu            sync.Mutex
	discordAppIDPattern = regexp.MustCompile(`^[0-9]{17,20}$`)
)

type Deps struct {
	Engine            *presence.Engine
	Cfg               *config.Holder
	CfgPath, Token    string
	DiscordApp        string
	Spotify           *spotifyapi.Manager
	SpotifyLink       *spotifyapi.Link
	ClearSpotifyToken func() error
	OpenURL           func(string) error
	RedirectBase      string
	Update            Updater
	Dev               any
}

type Updater interface {
	Status() update.Status
	CheckNow(context.Context) error
	StartInstall() error
}

type spotifyState struct {
	Available   bool       `json:"available"`
	Connected   bool       `json:"connected"`
	Waiting     bool       `json:"waiting"`
	ClientID    string     `json:"client_id,omitempty"`
	RedirectURI string     `json:"redirect_uri,omitempty"`
	Error       string     `json:"error,omitempty"`
	RetryAfter  *time.Time `json:"retry_after,omitempty"`
}

type stateResponse struct {
	presence.Status
	Spotify  spotifyState    `json:"spotify"`
	Restored *config.Restore `json:"config_restored,omitempty"`
}

type spotifyPollerState interface {
	Running() bool
	Err() string
	RetryAfter() time.Time
}

func (d Deps) spotifyAvailable() bool {
	return d.Spotify != nil && d.SpotifyLink != nil && d.RedirectBase != ""
}

func (d Deps) spotifyState() spotifyState {
	if !d.spotifyAvailable() {
		return spotifyState{}
	}
	return d.spotifyStateFor(d.Spotify)
}

func (d Deps) spotifyStateFor(poller spotifyPollerState) spotifyState {
	link := d.SpotifyLink.Status()
	s := spotifyState{
		Available: true, ClientID: d.Cfg.Get().Spotify.ClientID, RedirectURI: d.RedirectBase + spotifyCallbackPath,
		Connected: poller.Running(), Waiting: link.Waiting, Error: link.Error,
	}
	if s.Connected {
		if s.Error == "" {
			s.Error = poller.Err()
		}
		if until := poller.RetryAfter(); until.After(time.Now()) {
			s.RetryAfter = &until
		}
	}
	return s
}

func validateSourceOrder(order, canonical []string) error {
	seen := make(map[string]bool, len(order))
	for _, s := range order {
		if !slices.Contains(canonical, s) || seen[s] {
			return errors.New("order must contain every canonical source exactly once")
		}
		seen[s] = true
	}
	if len(order) != len(canonical) {
		return errors.New("order must contain every source exactly once")
	}
	return nil
}

func constantTimeEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func decodeStrict(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(new(any)) == io.EOF
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func editConfig(path string, holder *config.Holder, edit func(*config.Config) error) error {
	configMu.Lock()
	defer configMu.Unlock()
	return editConfigLocked(path, holder, edit)
}

func editConfigLocked(path string, holder *config.Holder, edit func(*config.Config) error) error {
	cur, err := config.Load(path)
	if err != nil {
		return err
	}
	if err := edit(cur); err != nil {
		return err
	}
	if err := config.Save(cur, path); err != nil {
		return err
	}
	_, err = holder.Reload()
	return err
}

func applySourcesLocked(path string, holder *config.Holder, enabled map[string]*bool, order []string) error {
	return editConfigLocked(path, holder, func(cur *config.Config) error {
		if enabled != nil {
			blocked := make([]string, 0, len(cur.Sources.Blocked)+len(enabled))
			for _, b := range cur.Sources.Blocked {
				if _, changed := enabled[strings.ToLower(strings.TrimSpace(b))]; !changed {
					blocked = append(blocked, b)
				}
			}
			for _, src := range config.ToggleKeys {
				if on, changed := enabled[src]; changed && !*on {
					blocked = append(blocked, src)
				}
			}
			cur.Sources.Blocked = blocked
		}
		if order != nil {
			cur.Sources.Order = order
		}
		return nil
	})
}

func SetSourceEnabled(path string, holder *config.Holder, key string, on bool) error {
	if !slices.Contains(config.ToggleKeys, key) {
		return errUnknownSource
	}
	configMu.Lock()
	defer configMu.Unlock()
	return applySourcesLocked(path, holder, map[string]*bool{key: &on}, nil)
}

func serveStaticAsset(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method", 405)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func Handler(d Deps) http.Handler {
	mux, sources := http.NewServeMux(), config.ToggleKeys
	sourceBody := func(cfg *config.Config) map[string]any {
		enabled := make(map[string]bool, len(sources))
		for _, s := range sources {
			enabled[s] = !player.IsBlocked(player.Track{Source: s}, cfg.Sources.Blocked)
		}
		return map[string]any{"name": "Yozora", "enabled": enabled, "order": cfg.Sources.Order}
	}
	sourceTag := func(cfg *config.Config) string {
		b, _ := json.Marshal(sourceBody(cfg))
		return fmt.Sprintf("\"%x\"", sha256.Sum256(b))
	}
	writeSources := func(w http.ResponseWriter) {
		cfg := d.Cfg.Get()
		w.Header().Set("ETag", sourceTag(cfg))
		writeJSON(w, 200, sourceBody(cfg))
	}
	writeUpdate := func(w http.ResponseWriter, code int) {
		st := update.Status{Verification: update.ModeChecksum, Install: update.InstallStatus{State: update.PhaseIdle}}
		if d.Update != nil {
			st = d.Update.Status()
		}
		writeJSON(w, code, st)
	}
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if d.Token == "" || (!constantTimeEqual(r.URL.Query().Get("t"), d.Token) && !constantTimeEqual(r.Header.Get("X-Uika-Token"), d.Token)) {
				http.Error(w, "unauthorized", 401)
				return
			}
			h(w, r)
		}
	}
	route := func(path, method string, h http.HandlerFunc) {
		mux.HandleFunc(path, auth(func(w http.ResponseWriter, r *http.Request) {
			if method != "" && r.Method != method {
				http.Error(w, "method", 405)
				return
			}
			h(w, r)
		}))
	}
	mux.HandleFunc("/fonts/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/fonts/")
		b, err := fontFiles.ReadFile("fonts/" + name)
		if strings.ContainsAny(name, "/\\") || !strings.HasSuffix(name, ".woff2") || err != nil {
			http.NotFound(w, r)
			return
		}
		serveStaticAsset(w, r, "font/woff2", b)
	})
	mux.HandleFunc("/assets/bay.svg", func(w http.ResponseWriter, r *http.Request) { serveStaticAsset(w, r, "image/svg+xml", assets.BaySVG) })
	mux.HandleFunc("/assets/harbor-98.svg", func(w http.ResponseWriter, r *http.Request) { serveStaticAsset(w, r, "image/svg+xml", assets.Harbor98SVG) })
	mux.HandleFunc("/assets/ferry.svg", func(w http.ResponseWriter, r *http.Request) { serveStaticAsset(w, r, "image/svg+xml", assets.FerrySVG) })
	mux.HandleFunc("/assets/bridge.svg", func(w http.ResponseWriter, r *http.Request) { serveStaticAsset(w, r, "image/svg+xml", assets.BridgeSVG) })
	mux.HandleFunc("/assets/worldlines.svg", func(w http.ResponseWriter, r *http.Request) { serveStaticAsset(w, r, "image/svg+xml", assets.WorldlinesSVG) })
	mux.HandleFunc("/assets/yozora.png", func(w http.ResponseWriter, r *http.Request) { serveStaticAsset(w, r, "image/png", assets.MascotPNG) })
	RegisterDev(mux, d, auth)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		if d.Token == "" || !constantTimeEqual(r.URL.Query().Get("t"), d.Token) {
			http.Error(w, "unauthorized", 401)
			return
		}
		b := make([]byte, 18)
		if _, err := rand.Read(b); err != nil {
			http.Error(w, "dashboard nonce unavailable", 500)
			return
		}
		nonce := base64.RawURLEncoding.EncodeToString(b)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"'; style-src 'unsafe-inline'; img-src 'self' http: https:; font-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'")
		t, err := template.New("ui").Parse(uiHTML)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		ui := d.Cfg.Get().UI
		_ = t.Execute(w, map[string]any{
			"Token": d.Token, "App": d.DiscordApp, "Nonce": nonce, "Theme": ui.Theme, "Motion": ui.Motion,
			"Language": ui.Language, "Lang": pageLang(ui.Language, r.Header.Get("Accept-Language")),
			"Version": version.Version, "IsDev": IsDevBuild,
		})
	})
	route("/api/state", http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, stateResponse{Status: d.Engine.Status(), Spotify: d.spotifyState(), Restored: d.Cfg.Restored()})
	})
	route("/api/recent", http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		list := []presence.RecentTrack{}
		if d.Engine != nil {
			list = append(list, d.Engine.Recent()...)
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"recent": list})
	})
	route("/api/diagnostics", http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		var st presence.Status
		if d.Engine != nil {
			st = d.Engine.Status()
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, buildDiagnostics(diagInput{Version: version.Version, OSBuild: osBuild(), Status: st, Cfg: d.Cfg.Get()}))
	})
	route("/api/sources", "", func(w http.ResponseWriter, r *http.Request) {
		configMu.Lock()
		defer configMu.Unlock()
		if r.Method == http.MethodGet {
			writeSources(w)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method", 405)
			return
		}
		if cond := r.Header.Get("If-Match"); cond != "" {
			cur, err := config.Load(d.CfgPath)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			tag := sourceTag(cur)
			if !slices.ContainsFunc(strings.Split(cond, ","), func(p string) bool { p = strings.TrimSpace(p); return p == "*" || p == tag }) {
				http.Error(w, "sources changed; reload before saving", 412)
				return
			}
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			http.Error(w, "source payload too large or unreadable", 413)
			return
		}
		var p struct {
			Enabled map[string]*bool `json:"enabled"`
			Order   []string         `json:"order"`
		}
		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil || (p.Enabled == nil && p.Order == nil) || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid sources", 400)
			return
		}
		for key, enabled := range p.Enabled {
			if !slices.Contains(sources, key) || enabled == nil {
				http.Error(w, "unknown source or non-boolean switch", 400)
				return
			}
		}
		if p.Order != nil {
			if err := validateSourceOrder(p.Order, canonicalSources); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		if err := applySourcesLocked(d.CfgPath, d.Cfg, p.Enabled, p.Order); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeSources(w)
	})
	route("/api/appearance", "", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var p struct{ Theme, Motion, Language *string }
			if !decodeStrict(w, r, 256, &p) || (p.Theme == nil && p.Motion == nil && p.Language == nil) ||
				(p.Theme != nil && !config.ValidTheme(*p.Theme)) || (p.Motion != nil && !config.ValidMotion(*p.Motion)) ||
				(p.Language != nil && !config.ValidLanguage(*p.Language)) {
				http.Error(w, "invalid appearance", 400)
				return
			}
			if err := editConfig(d.CfgPath, d.Cfg, func(c *config.Config) error {
				if p.Theme != nil {
					c.UI.Theme = *p.Theme
				}
				if p.Motion != nil {
					c.UI.Motion = *p.Motion
				}
				if p.Language != nil {
					c.UI.Language = *p.Language
				}
				return nil
			}); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		ui := d.Cfg.Get().UI
		writeJSON(w, 200, map[string]any{"theme": ui.Theme, "themes": config.Themes, "motion": ui.Motion, "motions": config.Motions, "language": ui.Language, "languages": config.Languages})
	})
	route("/api/autostart", "", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var p struct{ Enabled *bool }
			if !decodeStrict(w, r, 256, &p) || p.Enabled == nil {
				http.Error(w, "invalid autostart payload", 400)
				return
			}
			apply := sysutil.RemoveAutostart
			if *p.Enabled {
				apply = sysutil.InstallAutostart
			}
			if err := apply(); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		writeJSON(w, 200, map[string]bool{"enabled": sysutil.AutostartEnabled()})
	})
	route("/api/pause", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Action  string `json:"action"`
			Minutes *int   `json:"minutes"`
		}
		if !decodeStrict(w, r, 256, &p) {
			http.Error(w, "invalid pause payload", 400)
			return
		}
		switch p.Action {
		case "pause":
			if p.Minutes != nil && (*p.Minutes < 1 || *p.Minutes > maxPauseMinutes) {
				http.Error(w, "minutes must be between 1 and 1440", 400)
				return
			}
			var until time.Time
			if p.Minutes != nil {
				until = time.Now().Add(time.Duration(*p.Minutes) * time.Minute)
			}
			d.Engine.Pause(until)
		case "resume":
			if p.Minutes != nil {
				http.Error(w, "resume takes no minutes", 400)
				return
			}
			d.Engine.Resume()
		default:
			http.Error(w, "action must be pause or resume", 400)
			return
		}
		paused, until := d.Engine.Paused(time.Now())
		body := map[string]any{"paused": paused}
		if paused && !until.IsZero() {
			body["paused_until"] = until
		}
		writeJSON(w, 200, body)
	})
	route("/api/update", http.MethodGet, func(w http.ResponseWriter, r *http.Request) { writeUpdate(w, 200) })
	route("/api/update/check", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		if d.Update == nil {
			http.Error(w, "updates are not available in this build", 409)
			return
		}
		if err := d.Update.CheckNow(r.Context()); err != nil {
			code := http.StatusBadGateway
			if errors.Is(err, update.ErrBusy) || errors.Is(err, update.ErrCheckDisabled) {
				code = 409
			}
			http.Error(w, err.Error(), code)
			return
		}
		writeUpdate(w, 200)
	})
	route("/api/update/dismiss", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Attempt uint64 `json:"attempt"`
		}
		if r.Body != nil {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, "invalid dismiss request", 400)
				return
			} else if err == nil && !errors.Is(dec.Decode(new(any)), io.EOF) {
				http.Error(w, "trailing dismiss payload", 400)
				return
			}
		}
		if u, ok := d.Update.(interface{ DismissErrorAttempt(uint64) bool }); ok {
			u.DismissErrorAttempt(req.Attempt)
		} else if u, ok := d.Update.(interface{ DismissError() }); ok {
			u.DismissError()
		}
		writeUpdate(w, 200)
	})
	route("/api/update/install", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		if d.Update == nil {
			http.Error(w, "updates are not available in this build", 409)
			return
		}
		if err := d.Update.StartInstall(); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		writeUpdate(w, 202)
	})
	defaultAppID := config.Defaults().Discord.ClientID
	route("/api/setup", "", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var p struct {
				Onboarded *bool   `json:"onboarded"`
				ClientID  *string `json:"client_id"`
			}
			if !decodeStrict(w, r, 256, &p) || (p.Onboarded == nil && p.ClientID == nil) {
				http.Error(w, "invalid setup payload", 400)
				return
			}
			appID := ""
			if p.ClientID != nil {
				if appID = strings.TrimSpace(*p.ClientID); appID == "" {
					appID = defaultAppID
				}
				if !discordAppIDPattern.MatchString(appID) {
					http.Error(w, "a Discord application ID is 17 to 20 digits", 400)
					return
				}
			}
			if err := editConfig(d.CfgPath, d.Cfg, func(c *config.Config) error {
				if p.Onboarded != nil {
					c.UI.Onboarded = *p.Onboarded
				}
				if p.ClientID != nil {
					c.Discord.ClientID = appID
				}
				return nil
			}); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		cfg := d.Cfg.Get()
		writeJSON(w, 200, map[string]any{"onboarded": cfg.UI.Onboarded, "client_id": cfg.Discord.ClientID, "default_client_id": cfg.Discord.ClientID == defaultAppID})
	})
	route("/api/test-card", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		if err := d.Engine.SendTestCard(); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		writeJSON(w, 202, map[string]any{"state": "sending", "seconds": int(presence.TestCardFor / time.Second)})
	})
	route("/api/spotify", "", func(w http.ResponseWriter, r *http.Request) {
		if !d.spotifyAvailable() {
			http.Error(w, "spotify connect unavailable", 404)
			return
		}
		if r.Method == http.MethodPost {
			var p struct {
				Action   string `json:"action"`
				ClientID string `json:"client_id"`
			}
			if !decodeStrict(w, r, 256, &p) {
				http.Error(w, "invalid spotify payload", 400)
				return
			}
			switch p.Action {
			case "connect":
				id := strings.ToLower(strings.TrimSpace(p.ClientID))
				if !spotifyapi.ValidClientID(id) {
					http.Error(w, "a Spotify client ID is 32 letters and digits (0-9, a-f)", 400)
					return
				}
				authURL, err := d.SpotifyLink.Begin(id, d.RedirectBase+spotifyCallbackPath)
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				if d.OpenURL == nil || d.OpenURL(authURL) != nil {
					if u, err := url.Parse(authURL); err == nil {
						d.SpotifyLink.CancelState(u.Query().Get("state"))
					}
					http.Error(w, "could not open the browser", http.StatusBadGateway)
					return
				}
			case "cancel":
				d.SpotifyLink.Cancel()
			case "disconnect":
				if err := d.SpotifyLink.CancelWith(func() error {
					d.Spotify.Stop()
					clearToken := d.ClearSpotifyToken
					if clearToken == nil {
						clearToken = spotifyapi.ClearRefreshToken
					}
					clearErr := clearToken()
					if clearErr != nil {
						clearErr = fmt.Errorf("could not remove Spotify credentials: %w", clearErr)
					}
					return errors.Join(clearErr, editConfig(d.CfgPath, d.Cfg, func(c *config.Config) error { c.Spotify.Mode = "system"; return nil }))
				}); err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
			default:
				http.Error(w, "unknown spotify action", 400)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		writeJSON(w, 200, d.spotifyState())
	})
	mux.HandleFunc(spotifyCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		page := func(code int, msg string) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>Yozora</title><body style="font:15px system-ui,sans-serif;margin:3em auto;max-width:28em;padding:0 1em"><h1 style="font-size:20px">Yozora</h1><p>`+html.EscapeString(msg)+`</p></body>`)
		}
		if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		if !d.spotifyAvailable() {
			http.NotFound(w, r)
			return
		}
		q, saveFailed := r.URL.Query(), false
		_, err := d.SpotifyLink.CompleteWithPhases(q.Get("state"), q.Get("code"), q.Get("error"), func() error { d.Spotify.Stop(); return nil }, func(clientID string) error {
			if err := editConfig(d.CfgPath, d.Cfg, func(c *config.Config) error { c.Spotify.Mode, c.Spotify.ClientID = "api", clientID; return nil }); err != nil {
				saveFailed = true
				return err
			}
			cfg := d.Cfg.Get()
			d.Spotify.Start(clientID, cfg.Spotify.Market, time.Duration(cfg.Spotify.PollSecs)*time.Second)
			return nil
		})
		switch {
		case errors.Is(err, spotifyapi.ErrStateMismatch), errors.Is(err, spotifyapi.ErrNoPendingFlow), errors.Is(err, spotifyapi.ErrFlowSuperseded):
			page(400, "This sign-in link is not valid any more. Start again from Yozora.")
		case saveFailed:
			page(500, "Spotify signed in, but Yozora could not save the setting. Return to Yozora to try again.")
		case err != nil:
			page(502, "Spotify was not connected. Return to Yozora to try again.")
		default:
			page(200, "Spotify is connected. You can close this tab.")
		}
	})
	registerCard(route, d)
	registerSettings(route, d, &configMu)
	return mux
}

func pageLang(setting, acceptLanguage string) string {
	if setting == "en" || setting == "ja" {
		return setting
	}
	first, _, _ := strings.Cut(acceptLanguage, ",")
	first, _, _ = strings.Cut(strings.TrimSpace(first), ";")
	if tag := strings.ToLower(first); tag == "ja" || strings.HasPrefix(tag, "ja-") {
		return "ja"
	}
	return "en"
}

func Start(d Deps, port int) (string, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return "", err
	}
	base := "http://" + ln.Addr().String()
	d.RedirectBase = base
	srv := &http.Server{Handler: Handler(d), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return base, nil
}
