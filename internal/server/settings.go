//go:build windows

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"uika-resonance/internal/config"
	"uika-resonance/internal/player"
	cardtemplate "uika-resonance/internal/template"
)

const (
	settingsMaxBytes = 64 << 10
	settingsFormat   = "yozora-panel-settings"
)

var cardFields = []string{"paused_mode", "type", "status_display", "buttons_enabled", "button_label", "spotify_search_fallback", "details", "state", "large_text", "small_text", "paused_details"}

type cardSettings struct {
	PausedMode    string `json:"paused_mode"`
	Type          string `json:"type"`
	StatusDisplay string `json:"status_display"`
	ButtonsOn     bool   `json:"buttons_enabled"`
	ButtonLabel   string `json:"button_label"`
	SpotifySearch bool   `json:"spotify_search_fallback"`
	Details       string `json:"details"`
	State         string `json:"state"`
	LargeText     string `json:"large_text"`
	SmallText     string `json:"small_text"`
	PausedDetails string `json:"paused_details"`
}

type cardPreset struct {
	ID       string       `json:"id"`
	Settings cardSettings `json:"settings"`
}

type cardPreview struct {
	Details string `json:"details"`
	State   string `json:"state"`
	Large   string `json:"large_text"`
	Small   string `json:"small_text"`
	Playing bool   `json:"playing"`
	Sample  bool   `json:"sample"`
	Hidden  bool   `json:"hidden"`
}

type portableSources struct {
	Enabled map[string]bool `json:"enabled"`
	Order   []string        `json:"order"`
}

type portableAppearance struct {
	Theme    string `json:"theme"`
	Motion   string `json:"motion"`
	Language string `json:"language"`
}

type portableSettings struct {
	Format     string             `json:"format"`
	Version    int                `json:"version"`
	Card       cardSettings       `json:"card"`
	Sources    portableSources    `json:"sources"`
	Appearance portableAppearance `json:"appearance"`
}

type hiddenRequestError struct{ error }

func cardFromConfig(c *config.Config) cardSettings {
	mode, typ, display := c.Presence.PausedMode, c.Presence.Type, c.Presence.StatusDisplay
	if !config.ValidPausedMode(mode) {
		mode = "show"
	} else if mode == "clear" {
		mode = "hide"
	}
	if !config.ValidActivityType(typ) {
		typ = "listening"
	}
	if !config.ValidStatusDisplay(display) || display == "name" {
		display = "app"
	}
	return cardSettings{mode, typ, display, c.Buttons.Enabled, c.Buttons.Label, c.Buttons.SpotifySearch,
		c.Template.Details, c.Template.State, c.Template.LargeText, c.Template.SmallText, c.Template.Paused}
}

func cardPresets() []cardPreset {
	d := cardFromConfig(config.Defaults())
	compact, album, detailed := d, d, d
	compact.LargeText, compact.SmallText = "", ""
	album.Details, album.LargeText = "{{if .Album}}{{.Album}}{{else}}{{.Title}}{{end}}", "{{.Title}}"
	detailed.State = "{{.Artist}}{{if .Album}} · {{.Album}}{{end}}"
	detailed.LargeText = "{{if .TrackNumber}}#{{.TrackNumber}}{{if .Album}} · {{end}}{{end}}{{.Album}}"
	return []cardPreset{{"default", d}, {"compact", compact}, {"album", album}, {"detailed", detailed}}
}

func decodeCard(body io.Reader) (cardSettings, error) {
	data, err := io.ReadAll(body)
	if err != nil || !utf8.Valid(data) || strictJSON(data) != nil {
		return cardSettings{}, errors.New("invalid card")
	}
	if _, err := settingsObject(data, cardFields...); err != nil {
		return cardSettings{}, errors.New("every card field is required")
	}
	var c cardSettings
	if json.Unmarshal(data, &c) != nil {
		return cardSettings{}, errors.New("invalid card")
	}
	return c, c.validate()
}

func (c cardSettings) validate() error {
	if !config.ValidPausedMode(c.PausedMode) {
		return errors.New("paused_mode must be show, hide or clear")
	}
	if !config.ValidActivityType(c.Type) {
		return errors.New("type must be listening, watching or playing")
	}
	if !config.ValidStatusDisplay(c.StatusDisplay) {
		return errors.New("status_display must be app, state or details")
	}
	if err := plainText("button_label", c.ButtonLabel, cardtemplate.MaxButtonLabel); err != nil {
		return err
	}
	for _, f := range [][2]string{{"details", c.Details}, {"state", c.State}, {"large_text", c.LargeText}, {"small_text", c.SmallText}, {"paused_details", c.PausedDetails}} {
		if err := plainText(f[0], f[1], config.MaxTemplate); err != nil {
			return err
		}
		if err := cardtemplate.Validate(f[1]); err != nil {
			return fmt.Errorf("%s is not a valid template: %v", f[0], err)
		}
	}
	return nil
}

func plainText(name, value string, max int) error {
	if len([]rune(value)) > max {
		return fmt.Errorf("%s is at most %d characters", name, max)
	}
	if strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%s has a control character", name)
	}
	return nil
}

func (c cardSettings) apply(to *config.Config) {
	to.Presence.PausedMode, to.Presence.Type, to.Presence.StatusDisplay = c.PausedMode, c.Type, c.StatusDisplay
	to.Buttons.Enabled, to.Buttons.Label, to.Buttons.SpotifySearch = c.ButtonsOn, c.ButtonLabel, c.SpotifySearch
	to.Template.Details, to.Template.State, to.Template.LargeText, to.Template.SmallText, to.Template.Paused = c.Details, c.State, c.LargeText, c.SmallText, c.PausedDetails
}

func AddHiddenRule(path string, holder *config.Holder, rule player.HiddenRule) error {
	rule.Artist, rule.Title = strings.TrimSpace(rule.Artist), strings.TrimSpace(rule.Title)
	if err := config.ValidateHiddenRule(rule); err != nil {
		return hiddenRequestError{err}
	}
	return editConfig(path, holder, func(cur *config.Config) error {
		if slices.ContainsFunc(cur.Sources.Hidden, rule.Same) {
			return nil
		}
		rules := append(cur.Sources.Hidden, rule)
		if err := config.ValidateHidden(rules); err != nil {
			return hiddenRequestError{err}
		}
		cur.Sources.Hidden = rules
		return nil
	})
}

func RemoveHiddenRules(path string, holder *config.Holder, rules []player.HiddenRule) error {
	if len(rules) == 0 || len(rules) > config.MaxHiddenRules {
		return hiddenRequestError{fmt.Errorf("remove_rules must contain 1 to %d rules", config.MaxHiddenRules)}
	}
	return editConfig(path, holder, func(cur *config.Config) error {
		cur.Sources.Hidden = slices.DeleteFunc(cur.Sources.Hidden, func(s player.HiddenRule) bool { return slices.ContainsFunc(rules, s.Same) })
		return nil
	})
}

func UnhideTrack(path string, holder *config.Holder, track player.Track) error {
	return editConfig(path, holder, func(cur *config.Config) error {
		matching := player.MatchingHiddenRules(track, cur.Sources.Hidden)
		cur.Sources.Hidden = slices.DeleteFunc(cur.Sources.Hidden, func(s player.HiddenRule) bool { return slices.Contains(matching, s) })
		return nil
	})
}

func registerCard(route func(string, string, http.HandlerFunc), d Deps) {
	hiddenList := func(c *config.Config) []player.HiddenRule {
		if c.Sources.Hidden == nil {
			return []player.HiddenRule{}
		}
		return c.Sources.Hidden
	}
	route("/api/card", "", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			card, err := decodeCard(http.MaxBytesReader(w, r.Body, 8192))
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			if err := editConfig(d.CfgPath, d.Cfg, func(c *config.Config) error { card.apply(c); return nil }); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		cfg := d.Cfg.Get()
		writeJSON(w, 200, map[string]any{
			"card": cardFromConfig(cfg), "defaults": cardFromConfig(config.Defaults()), "presets": cardPresets(), "hidden": hiddenList(cfg),
			"limits": map[string]int{"template": config.MaxTemplate, "label": cardtemplate.MaxButtonLabel, "rules": config.MaxHiddenRules, "field": config.MaxHiddenField},
		})
	})
	route("/api/card/preview", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		card, err := decodeCard(http.MaxBytesReader(w, r.Body, 8192))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		now := time.Now()
		track, liveOK := player.Track{Source: "spotify", Player: "Spotify", Title: "Night Walk", Artist: "Mira", Album: "After Hours", TrackNumber: 3, Playing: true, PositionSec: 82, DurationSec: 243, LastUpdated: now}, false
		if d.Engine != nil {
			if live, ok := d.Engine.CurrentTrack(); ok {
				track, liveOK = live, true
			}
		}
		out := cardPreview{Playing: track.Playing, Sample: !liveOK, Hidden: liveOK && player.IsHidden(track, d.Cfg.Get().Sources.Hidden)}
		out.Details, out.State, out.Large, out.Small = cardtemplate.New(card.Details, card.State, card.LargeText, card.SmallText, card.PausedDetails).Render(track, now)
		writeJSON(w, 200, out)
	})
	route("/api/hidden", "", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var p struct {
				Add         *player.HiddenRule  `json:"add"`
				Remove      *player.HiddenRule  `json:"remove"`
				RemoveRules []player.HiddenRule `json:"remove_rules"`
				UnhideTrack *player.HiddenRule  `json:"unhide_track"`
			}
			if !decodeStrict(w, r, 131072, &p) {
				http.Error(w, "invalid hidden request", 400)
				return
			}
			n := 0
			for _, set := range []bool{p.Add != nil, p.Remove != nil, p.RemoveRules != nil, p.UnhideTrack != nil} {
				if set {
					n++
				}
			}
			if n != 1 {
				http.Error(w, "invalid hidden request", 400)
				return
			}
			var err error
			switch {
			case p.Add != nil:
				err = AddHiddenRule(d.CfgPath, d.Cfg, *p.Add)
			case p.Remove != nil:
				err = RemoveHiddenRules(d.CfgPath, d.Cfg, []player.HiddenRule{*p.Remove})
			case p.RemoveRules != nil:
				err = RemoveHiddenRules(d.CfgPath, d.Cfg, p.RemoveRules)
			default:
				err = UnhideTrack(d.CfgPath, d.Cfg, player.Track{Artist: p.UnhideTrack.Artist, Title: p.UnhideTrack.Title})
			}
			if err != nil {
				code := 500
				if errors.As(err, new(hiddenRequestError)) {
					code = 400
				}
				http.Error(w, err.Error(), code)
				return
			}
		} else if r.Method != http.MethodGet {
			http.Error(w, "method", 405)
			return
		}
		writeJSON(w, 200, map[string]any{"hidden": hiddenList(d.Cfg.Get())})
	})
}

func settingsFromConfig(c *config.Config) portableSettings {
	enabled := make(map[string]bool, len(config.ToggleKeys))
	for _, key := range config.ToggleKeys {
		enabled[key] = !player.IsBlocked(player.Track{Source: key}, c.Sources.Blocked)
	}
	return portableSettings{settingsFormat, 1, cardFromConfig(c), portableSources{enabled, slices.Clone(c.Sources.Order)}, portableAppearance{c.UI.Theme, c.UI.Motion, c.UI.Language}}
}

func settingsTag(s portableSettings) string {
	b, _ := json.Marshal(s)
	return fmt.Sprintf("\"%x\"", sha256.Sum256(b))
}

func encodeSettingsExport(s portableSettings) ([]byte, error) {
	fail := errors.New("saved panel settings cannot be exported; fix invalid card settings first")
	data, err := json.Marshal(s)
	if err != nil || len(data) > settingsMaxBytes {
		return nil, fail
	}
	if decoded, err := decodeSettings(data); err != nil || !reflect.DeepEqual(decoded, s) {
		return nil, fail
	}
	return data, nil
}

func strictJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var val func() error
	val = func() error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		endDelim := json.Delim(']')
		if d == '{' {
			endDelim = '}'
		}
		seen := map[string]bool{}
		for dec.More() {
			if d == '{' {
				k, err := dec.Token()
				name, ok := k.(string)
				if err != nil || !ok || seen[name] {
					return errors.New("duplicate key")
				}
				seen[name] = true
			}
			if err := val(); err != nil {
				return err
			}
		}
		if end, err := dec.Token(); err != nil || end != endDelim {
			return errors.New("invalid container")
		}
		return nil
	}
	if err := val(); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}

func settingsObject(data []byte, names ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || len(fields) != len(names) {
		return nil, errors.New("invalid object")
	}
	for _, n := range names {
		if v, ok := fields[n]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return nil, errors.New("missing field")
		}
	}
	return fields, nil
}

func decodeSettings(data []byte) (portableSettings, error) {
	invalid := errors.New("invalid settings document")
	if !utf8.Valid(data) || strictJSON(data) != nil {
		return portableSettings{}, invalid
	}
	root, err := settingsObject(data, "format", "version", "card", "sources", "appearance")
	if err != nil {
		return portableSettings{}, invalid
	}
	var out portableSettings
	if json.Unmarshal(root["format"], &out.Format) != nil || out.Format != settingsFormat || json.Unmarshal(root["version"], &out.Version) != nil || out.Version != 1 {
		return portableSettings{}, errors.New("unsupported settings format or version")
	}
	if out.Card, err = decodeCard(bytes.NewReader(root["card"])); err != nil {
		return portableSettings{}, errors.New("invalid card settings")
	}
	if out.Card.PausedMode == "clear" {
		out.Card.PausedMode = "hide"
	}
	if out.Card.StatusDisplay == "name" {
		out.Card.StatusDisplay = "app"
	}
	src, err := settingsObject(root["sources"], "enabled", "order")
	if err != nil {
		return portableSettings{}, invalid
	}
	if _, err = settingsObject(src["enabled"], config.ToggleKeys...); err != nil {
		return portableSettings{}, errors.New("invalid source switches")
	}
	if json.Unmarshal(src["enabled"], &out.Sources.Enabled) != nil || json.Unmarshal(src["order"], &out.Sources.Order) != nil || validateSourceOrder(out.Sources.Order, canonicalSources) != nil {
		return portableSettings{}, errors.New("invalid sources")
	}
	app, err := settingsObject(root["appearance"], "theme", "motion", "language")
	if err != nil || json.Unmarshal(app["theme"], &out.Appearance.Theme) != nil || json.Unmarshal(app["motion"], &out.Appearance.Motion) != nil ||
		json.Unmarshal(app["language"], &out.Appearance.Language) != nil || !config.ValidTheme(out.Appearance.Theme) || !config.ValidMotion(out.Appearance.Motion) || !config.ValidLanguage(out.Appearance.Language) {
		return portableSettings{}, errors.New("invalid appearance")
	}
	return out, nil
}

func (s portableSettings) apply(c *config.Config) {
	s.Card.apply(c)
	blocked := make([]string, 0, len(c.Sources.Blocked)+len(config.ToggleKeys))
	for _, entry := range c.Sources.Blocked {
		if !slices.Contains(config.ToggleKeys, strings.ToLower(strings.TrimSpace(entry))) {
			blocked = append(blocked, entry)
		}
	}
	for _, key := range config.ToggleKeys {
		if !s.Sources.Enabled[key] {
			blocked = append(blocked, key)
		}
	}
	c.Sources.Blocked, c.Sources.Order = blocked, slices.Clone(s.Sources.Order)
	c.UI.Theme, c.UI.Motion, c.UI.Language = s.Appearance.Theme, s.Appearance.Motion, s.Appearance.Language
}

func registerSettings(route func(string, string, http.HandlerFunc), d Deps, mu *sync.Mutex) {
	writeTagged := func(w http.ResponseWriter, v any, tag string) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("ETag", tag)
		writeJSON(w, 200, v)
	}
	readCur := func(w http.ResponseWriter) (*config.Config, bool) {
		cfg, err := config.Load(d.CfgPath)
		if err != nil {
			http.Error(w, "could not load settings", 500)
			return nil, false
		}
		return cfg, true
	}
	readCand := func(w http.ResponseWriter, r *http.Request) (portableSettings, bool) {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, settingsMaxBytes))
		if err != nil {
			http.Error(w, "settings document too large or unreadable", 413)
			return portableSettings{}, false
		}
		s, err := decodeSettings(data)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return portableSettings{}, false
		}
		return s, true
	}
	route("/api/settings", http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		cfg, ok := readCur(w)
		if !ok {
			return
		}
		s := settingsFromConfig(cfg)
		data, err := encodeSettingsExport(s)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="yozora-panel-settings.json"`)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("ETag", settingsTag(s))
		_, _ = w.Write(data)
	})
	route("/api/settings/preview", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		cand, ok := readCand(w, r)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		cfg, ok := readCur(w)
		if !ok {
			return
		}
		cur := settingsFromConfig(cfg)
		writeTagged(w, map[string]any{
			"candidate": cand,
			"summary": map[string]bool{
				"card_changed": !reflect.DeepEqual(cand.Card, cur.Card), "sources_changed": !reflect.DeepEqual(cand.Sources, cur.Sources),
				"appearance_changed": !reflect.DeepEqual(cand.Appearance, cur.Appearance),
			},
		}, settingsTag(cur))
	})
	route("/api/settings/import", http.MethodPost, func(w http.ResponseWriter, r *http.Request) {
		cond := r.Header.Get("If-Match")
		if cond == "" {
			http.Error(w, "preview required", 428)
			return
		}
		cand, ok := readCand(w, r)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		cfg, ok := readCur(w)
		if !ok {
			return
		}
		if cond != settingsTag(settingsFromConfig(cfg)) {
			http.Error(w, "settings changed; preview again", 412)
			return
		}
		cand.apply(cfg)
		if config.Save(cfg, d.CfgPath) != nil {
			http.Error(w, "could not save settings", 500)
			return
		}
		if _, err := d.Cfg.Reload(); err != nil {
			http.Error(w, "settings saved but could not reload; preview again", 500)
			return
		}
		s := settingsFromConfig(d.Cfg.Get())
		writeTagged(w, s, settingsTag(s))
	})
}
