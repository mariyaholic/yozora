//go:build windows

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"uika-resonance/internal/config"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/spotifyapi"
	"uika-resonance/internal/update"
	"uika-resonance/internal/version"
)

const spotifyTestClient = "0123456789abcdef0123456789abcdef"

func fixtureHandler(t *testing.T) (http.Handler, *config.Holder) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.toml")
	c := config.Defaults()
	c.Sources.Blocked = []string{" BrOwSeR ", "custom.app", "SPOTIFY"}
	c.Discord.Apps = map[string]string{"spotify": "synthetic-id"}
	c.Discord.Names = map[string]string{"spotify": "Fixture"}
	c.Template.State, c.Spotify.Market = "custom template", "fixture-market"
	_ = config.Save(c, path)
	h, err := config.NewHolder(path)
	if err != nil {
		t.Fatal(err)
	}
	return Handler(Deps{Engine: presence.New(h, nil, nil, nil, ""), Cfg: h, CfgPath: path, Token: "fixture-token"}), h
}

func request(h http.Handler, method, path, body string, header bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if header {
		r.Header.Set("X-Uika-Token", "fixture-token")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return out
}

func cardBody(edit func(map[string]any)) string {
	m := map[string]any{"paused_mode": "hide", "type": "watching", "status_display": "details", "buttons_enabled": false,
		"button_label": "Hear it", "spotify_search_fallback": false, "details": "{{.Title}} by {{.Artist}}", "state": "{{upper .Album}}",
		"large_text": "{{.Player}}", "small_text": "", "paused_details": "Paused: {{.Title}}"}
	if edit != nil {
		edit(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestDashboardHTMLAssetsCSPFontsAndAuth(t *testing.T) {
	if w := request(Handler(Deps{}), "GET", "/?t=", "", false); w.Code != 401 {
		t.Fatalf("empty token: %d", w.Code)
	}
	h, _ := fixtureHandler(t)
	w := request(h, "GET", "/?t=fixture-token", "", false)
	csp, page := w.Header().Get("Content-Security-Policy"), w.Body.String()
	start := strings.Index(page, `<script nonce="`)
	if w.Code != 200 || start < 0 || strings.Contains(csp, "script-src 'unsafe-inline'") || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("GET / invalid: %d %q", w.Code, csp)
	}
	if nEnd := strings.Index(page[start+15:], `"`); nEnd < 0 || !strings.Contains(csp, "'nonce-"+page[start+15:start+15+nEnd]+"'") {
		t.Fatalf("nonce mismatch: %q", csp)
	}
	for _, s := range config.ToggleKeys {
		if !strings.Contains(page, `id="source-`+s+`"`) || !strings.Contains(page, `for="source-`+s+`"`) {
			t.Errorf("missing checkbox %s", s)
		}
	}
	for _, marker := range []string{`id="source-order"`, `draggable`, `data.order || []`, `order:savedOrder`, "Priority ",
		"The highest source that is playing wins", `id="appearance-open"`, `<dialog class="appearance"`,
		`JSON.stringify({enabled:currentSources(), order:savedOrder})`, `method:"POST"`, `safeButtonURL(b.url)`,
		`u.protocol !== "http:"`, `Made with love by`, `href="https://github.com/mariyaholic"`,
		`data-version="` + version.Version + `"`, `data-dev="`} {
		if !strings.Contains(page, marker) {
			t.Errorf("missing marker %q", marker)
		}
	}
	for _, id := range config.Themes {
		if !strings.Contains(uiHTML, `[data-theme="`+id+`"]`) || !strings.Contains(uiHTML, `name="theme" value="`+id+`"`) {
			t.Errorf("missing theme %q", id)
		}
	}
	for _, m := range regexp.MustCompile(`url\("(/fonts/[^"]+)"\)`).FindAllStringSubmatch(page, -1) {
		if fw := request(h, "GET", m[1], "", false); fw.Code != 200 || fw.Header().Get("Content-Type") != "font/woff2" {
			t.Errorf("font %s = %d", m[1], fw.Code)
		}
	}
	if mw := request(h, "GET", "/assets/yozora.png", "", false); mw.Code != 200 || mw.Header().Get("Content-Type") != "image/png" || len(mw.Body.Bytes()) == 0 {
		t.Fatalf("mascot = %d", mw.Code)
	}
	if request(h, "GET", "/fonts/../ui.html", "", false).Code == 200 {
		t.Fatal("font traversal")
	}
}

func TestSourcesAppearancePauseDiagnosticsUpdateAndCard(t *testing.T) {
	h, cfg := fixtureHandler(t)
	before := cfg.Get()
	for _, bad := range []string{`{}`, `null`, `{"enabled":{"unknown":false}}`, `{"enabled":{},"order":["spotify"]}`, `{"enabled":{},"order":["spotify","spotify","applemusic","spotifyapi","youtubemusic","browser"]}`, `{"enabled":{},"extra":1}`} {
		if w := request(h, "POST", "/api/sources", bad, true); w.Code != 400 {
			t.Errorf("accepted %s -> %d", bad, w.Code)
		}
	}
	if cfg.Get() != before {
		t.Fatal("invalid sources mutated config")
	}
	var wg sync.WaitGroup
	for _, s := range []string{"applemusic", "spotifyapi", "generic"} {
		wg.Go(func() {
			if request(h, "POST", "/api/sources", `{"enabled":{"`+s+`":false}}`, true).Code != 200 {
				t.Errorf("concurrent %s failed", s)
			}
		})
	}
	wg.Wait()
	loaded, _ := config.Load(cfg.Path())
	for _, s := range []string{"applemusic", "spotifyapi", "generic"} {
		if !containsFold(loaded.Sources.Blocked, s) {
			t.Errorf("lost block %s", s)
		}
	}
	etag := request(h, "GET", "/api/sources", "", true).Header().Get("ETag")
	r := httptest.NewRequest("POST", "/api/sources", strings.NewReader(`{"enabled":{"youtube":true}}`))
	r.Header.Set("X-Uika-Token", "fixture-token")
	r.Header.Set("If-Match", `"stale"`)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 412 {
		t.Fatalf("stale ETag = %d", w.Code)
	}
	r.Header.Set("If-Match", etag)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("fresh ETag = %d", w.Code)
	}
	if request(h, "POST", "/api/appearance", `{"theme":"ava","motion":"full","language":"ja"}`, true).Code != 200 || request(h, "POST", "/api/appearance", `{"theme":"bogus"}`, true).Code != 400 {
		t.Fatal("appearance failed")
	}
	if page := request(h, "GET", "/?t=fixture-token", "", false).Body.String(); !strings.Contains(page, `<html lang="ja" data-theme="ava" data-motion="full" data-language="ja"`) {
		t.Fatal("appearance missing in html")
	}
	if w := request(h, "POST", "/api/pause", `{"action":"pause","minutes":60}`, true); w.Code != 200 || decodeBody(t, w)["paused"] != true {
		t.Fatal("pause failed")
	}
	if w := request(h, "POST", "/api/pause", `{"action":"resume"}`, true); w.Code != 200 || decodeBody(t, w)["paused"] != false {
		t.Fatal("resume failed")
	}
	if err := SetSourceEnabled(cfg.Path(), cfg, "youtube", true); err != nil {
		t.Fatal(err)
	}
	rep := buildDiagnostics(diagInput{Version: "0.1.9", OSBuild: "10.0.22631", Status: presence.Status{Connected: true, Source: "spotify", Title: "Secret Song", Artist: "Hidden Artist", LastErr: `open C:\Users\Alice\state.json token=BQDx9aZ0123456789abcdefghijklmnopqrstuvwxyz`}, Cfg: cfg.Get()})
	for _, leak := range []string{"Secret Song", "Hidden Artist", "Alice", "BQDx"} {
		if strings.Contains(rep, leak) {
			t.Errorf("leaked %q", leak)
		}
	}
	if !strings.HasPrefix(request(h, "GET", "/api/diagnostics", "", true).Body.String(), "Yozora diagnostics\n") || strings.TrimSpace(request(h, "GET", "/api/recent", "", true).Body.String()) != `{"recent":[]}` {
		t.Fatal("diag/recent failed")
	}
	fu := &fakeUpdater{st: update.Status{Version: "0.1.2", Latest: "0.1.9", Available: true, Install: update.InstallStatus{State: update.PhaseIdle}}}
	uh := Handler(Deps{Cfg: cfg, CfgPath: cfg.Path(), Token: "fixture-token", Update: fu})
	if request(uh, "POST", "/api/update/check", "", true).Code != 200 || fu.checks != 1 || request(uh, "POST", "/api/update/install", "", true).Code != 202 || fu.installs != 1 {
		t.Fatal("update endpoints failed")
	}
	fu.err = errors.New("busy")
	if request(uh, "POST", "/api/update/install", "", true).Code != 409 {
		t.Fatal("expected 409 on busy install")
	}

	// Card, hidden rules, portable settings export/preview/import
	var gotCard struct{ Presets []cardPreset }
	if wc := request(h, "GET", "/api/card", "", true); wc.Code != 200 || json.Unmarshal(wc.Body.Bytes(), &gotCard) != nil || len(gotCard.Presets) != 4 {
		t.Fatalf("GET /api/card = %d", wc.Code)
	}
	if request(h, "POST", "/api/card", cardBody(nil), true).Code != 200 || cfg.Get().Presence.PausedMode != "hide" || cfg.Get().Discord.Apps["spotify"] != "synthetic-id" {
		t.Fatal("POST /api/card failed")
	}
	for _, bad := range []string{`{}`, cardBody(func(m map[string]any) { m["paused_mode"] = "Show" }), cardBody(func(m map[string]any) { m["details"] = "{{.Nope}}" }), cardBody(func(m map[string]any) { m["details"] = strings.Repeat("x", config.MaxTemplate+1) })} {
		if request(h, "POST", "/api/card", bad, true).Code != 400 {
			t.Errorf("accepted bad card")
		}
	}
	var pv cardPreview
	pw := request(h, "POST", "/api/card/preview", cardBody(func(m map[string]any) {
		m["details"], m["state"] = `{{lower .Title}} / {{.ElapsedFmt}} of {{.DurationFmt}}`, `{{bar 4 "#" "-"}}`
	}), true)
	if pw.Code != 200 || json.Unmarshal(pw.Body.Bytes(), &pv) != nil || pv.Details != "night walk / 1:22 of 4:03" || pv.State != "#---" {
		t.Fatalf("preview = %d %+v", pw.Code, pv)
	}
	if request(h, "POST", "/api/hidden", `{"add":{"artist":"Mira","title":"Night *"}}`, true).Code != 200 || request(h, "POST", "/api/hidden", `{"add":{"artist":"*"}}`, true).Code != 400 || len(cfg.Get().Sources.Hidden) != 1 || request(h, "POST", "/api/hidden", `{"remove":{"artist":"mira","title":"night *"}}`, true).Code != 200 || len(cfg.Get().Sources.Hidden) != 0 {
		t.Fatal("hidden endpoints failed")
	}
	exp := request(h, "GET", "/api/settings", "", true)
	var doc map[string]any
	_ = json.Unmarshal(exp.Body.Bytes(), &doc)
	doc["card"].(map[string]any)["details"], doc["appearance"].(map[string]any)["theme"] = "{{.Artist}}", "uika"
	body, _ := json.Marshal(doc)
	prev := request(h, "POST", "/api/settings/preview", string(body), true)
	var psum struct{ Summary map[string]bool }
	_ = json.Unmarshal(prev.Body.Bytes(), &psum)
	if prev.Code != 200 || !psum.Summary["card_changed"] || !psum.Summary["appearance_changed"] {
		t.Fatalf("settings preview = %d %+v", prev.Code, psum)
	}
	for _, tc := range []struct {
		etag string
		want int
	}{{`"stale"`, 412}, {prev.Header().Get("ETag"), 200}} {
		ri := httptest.NewRequest("POST", "/api/settings/import", strings.NewReader(string(body)))
		ri.Header.Set("X-Uika-Token", "fixture-token")
		ri.Header.Set("If-Match", tc.etag)
		wi := httptest.NewRecorder()
		h.ServeHTTP(wi, ri)
		if wi.Code != tc.want {
			t.Fatalf("import %s = %d, want %d", tc.etag, wi.Code, tc.want)
		}
	}
	if l2, _ := config.Load(cfg.Path()); !reflect.DeepEqual(l2.Discord.Apps, map[string]string{"spotify": "synthetic-id"}) || cfg.Get().UI.Theme != "uika" {
		t.Fatal("import state mismatch")
	}
}

func TestSetupSpotifyAndRestoredConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup.toml")
	_ = config.Save(config.Defaults(), path)
	hCfg, _ := config.NewHolder(path)
	mgr := spotifyapi.NewManager()
	t.Cleanup(mgr.Stop)
	tokSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"a","refresh_token":"r","expires_in":3600}`))
	}))
	t.Cleanup(tokSrv.Close)
	var opened, stored []string
	cleared := 0
	link := &spotifyapi.Link{TokenURL: tokSrv.URL, HTTP: tokSrv.Client(), Store: func(tok string) error { stored = append(stored, tok); return nil }}
	h := Handler(Deps{
		Engine: presence.New(hCfg, nil, nil, nil, ""), Cfg: hCfg, CfgPath: path, Token: "fixture-token",
		Spotify: mgr, SpotifyLink: link, RedirectBase: "http://127.0.0.1:50123",
		OpenURL: func(u string) error { opened = append(opened, u); return nil }, ClearSpotifyToken: func() error { cleared++; return nil },
	})
	if decodeBody(t, request(h, "GET", "/api/setup", "", true))["onboarded"] != false {
		t.Fatal("expected onboarded=false")
	}
	for _, bad := range []string{`{}`, `{"client_id":"123"}`, `{"onboarded":"yes"}`} {
		if request(h, "POST", "/api/setup", bad, true).Code != 400 {
			t.Errorf("accepted %s", bad)
		}
	}
	if request(h, "POST", "/api/setup", `{"onboarded":true,"client_id":" 112233445566778899 "}`, true).Code != 200 || !hCfg.Get().UI.Onboarded || hCfg.Get().Discord.ClientID != "112233445566778899" {
		t.Fatal("setup save failed")
	}
	if request(h, "POST", "/api/test-card", "", true).Code != 202 || request(h, "POST", "/api/test-card", "", true).Code != 409 {
		t.Fatal("test-card status mismatch")
	}
	if request(h, "POST", "/api/spotify", `{"action":"connect","client_id":"bad"}`, true).Code != 400 || request(h, "POST", "/api/spotify", `{"action":"connect","client_id":"`+spotifyTestClient+`"}`, true).Code != 200 || len(opened) != 1 {
		t.Fatal("spotify connect failed")
	}
	u, _ := url.Parse(opened[0])
	if request(h, "GET", "/spotify/callback?state="+url.QueryEscape(u.Query().Get("state"))+"&code=c", "", false).Code != 200 || len(stored) != 1 || hCfg.Get().Spotify.Mode != "api" || !mgr.Running() {
		t.Fatal("spotify callback failed")
	}
	if request(h, "POST", "/api/spotify", `{"action":"disconnect"}`, true).Code != 200 || cleared != 1 || hCfg.Get().Spotify.Mode != "system" || mgr.Running() {
		t.Fatal("spotify disconnect failed")
	}
	d := Deps{Cfg: hCfg, SpotifyLink: &spotifyapi.Link{}, RedirectBase: "http://127.0.0.1:50123"}
	if d.spotifyStateFor(rateLimitedPoller{time.Now().Add(-time.Minute)}).RetryAfter != nil || d.spotifyStateFor(rateLimitedPoller{time.Now().Add(time.Minute)}).RetryAfter == nil {
		t.Fatal("RetryAfter state wrong")
	}
	bp := filepath.Join(t.TempDir(), "broken.toml")
	_ = config.Save(config.Defaults(), bp)
	_ = os.WriteFile(bp, []byte("[broken\n"), 0o644)
	bh, _ := config.NewHolder(bp)
	if decodeBody(t, request(Handler(Deps{Engine: presence.New(bh, nil, nil, nil, ""), Cfg: bh, CfgPath: bp, Token: "fixture-token"}), "GET", "/api/state?t=fixture-token", "", false))["config_restored"] == nil {
		t.Fatal("missing config_restored")
	}
}

type fakeUpdater struct {
	st               update.Status
	err              error
	installs, checks int
}

func (f *fakeUpdater) Status() update.Status          { return f.st }
func (f *fakeUpdater) CheckNow(context.Context) error { f.checks++; return f.err }
func (f *fakeUpdater) StartInstall() error {
	if f.err != nil {
		return f.err
	}
	f.installs++
	f.st.Install.State = update.PhaseDownloading
	return nil
}

type rateLimitedPoller struct{ until time.Time }

func (rateLimitedPoller) Running() bool           { return true }
func (rateLimitedPoller) Err() string             { return "spotify: rate limited" }
func (p rateLimitedPoller) RetryAfter() time.Time { return p.until }

func containsFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}
