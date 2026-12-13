//go:build windows

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"uika-resonance/internal/player"
)

func TestDefaultsMigrationHiddenAndReload(t *testing.T) {
	d := Defaults()
	if d.Discord.AppName != "Yozora" || d.Discord.ClientID != defaultDiscordClientID || d.Sources.PollMS != 1000 || d.Presence.TrackDebounceMS != 500 || d.Presence.MinUpdateSecs != 5 || !d.Update.Check {
		t.Fatalf("unexpected defaults: %+v", d)
	}
	d.Presence.MinUpdateSecs, d.Sources.PollMS = 1, 10
	d.normalize()
	if d.Presence.MinUpdateSecs != 5 || d.Sources.PollMS != 500 {
		t.Fatalf("cadence not bounded: %+v", d)
	}
	path := filepath.Join(t.TempDir(), "c.toml")
	_ = os.WriteFile(path, []byte("[discord]\nclient_id = \"\"\napp_name = \"Uika Resonance\"\n[update]\ncheck = false\n"), 0o600)
	if c, err := Load(path); err != nil || c.Discord.ClientID != defaultDiscordClientID || c.Discord.AppName != "Yozora" || c.Update.Check {
		t.Fatalf("migration failed: %+v %v", c, err)
	}
	_ = os.WriteFile(path, []byte("[discord]\nclient_id = \"987\"\napp_name = \"Custom\"\n"), 0o600)
	if c, err := Load(path); err != nil || c.Discord.ClientID != "987" || c.Discord.AppName != "Custom" || !c.Update.Check {
		t.Fatalf("custom values lost: %+v %v", c, err)
	}
	for _, grp := range []struct {
		key  string
		m    map[string]string
		pick func(*Config) string
	}{
		{"theme", map[string]string{"": DefaultTheme, "neon": DefaultTheme, " Ava ": "ava", "residual": "astra", "residual-light": "astra-light", "mariyaholic-98": "mariyaholic-98", " Harbor-98 ": "harbor-98"}, func(c *Config) string { return c.UI.Theme }},
		{"motion", map[string]string{"": DefaultMotion, " Reduced ": "reduced", "full": "full", "slow": DefaultMotion}, func(c *Config) string { return c.UI.Motion }},
		{"language", map[string]string{"": DefaultLanguage, " JA ": "ja", "en": "en", "fr": DefaultLanguage}, func(c *Config) string { return c.UI.Language }},
	} {
		for raw, want := range grp.m {
			_ = os.WriteFile(path, []byte("[ui]\n"+grp.key+" = \""+raw+"\"\n"), 0o600)
			if cfg, err := Load(path); err != nil || grp.pick(cfg) != want {
				t.Errorf("%s %q -> %v", grp.key, raw, err)
			}
		}
	}
	for _, tc := range []struct {
		fixture        string
		order, blocked []string
	}{
		{"order = [\"generic\",\"spotifyapi\",\"browser\",\"spotify\",\"applemusic\"]\nblocked = [\"SPOTIFY\",\"custom.app\"]", []string{"generic", "spotifyapi", "youtubemusic", "browser", "spotify", "applemusic"}, []string{"SPOTIFY", "custom.app", "youtube", "youtube_tabs", "twitch"}},
		{"order = [\"generic\",\"spotifyapi\",\"custom\",\"browser\",\"spotify\",\"applemusic\"]\nblocked = []", []string{"generic", "spotifyapi", "youtubemusic", "browser", "spotify", "applemusic"}, []string{"youtube", "youtube_tabs", "twitch"}},
		{"order = [\"custom\"]\nblocked = []", OrderSources, []string{"youtube", "youtube_tabs", "twitch"}},
	} {
		p := filepath.Join(t.TempDir(), "s.toml")
		_ = os.WriteFile(p, []byte("[sources]\n"+tc.fixture+"\n"), 0o600)
		c, err := Load(p)
		if err != nil || !reflect.DeepEqual(c.Sources.Order, tc.order) || !reflect.DeepEqual(c.Sources.Blocked, tc.blocked) || !reflect.DeepEqual(c.Sources.Known, ToggleKeys) {
			t.Fatalf("sources = %+v err=%v", c.Sources, err)
		}
		c.normalize()
		if !reflect.DeepEqual(c.Sources.Order, tc.order) {
			t.Fatalf("normalize not idempotent: %v", c.Sources.Order)
		}
	}
	hp := filepath.Join(t.TempDir(), "h.toml")
	_ = os.WriteFile(hp, []byte("[[sources.hidden]]\nartist = \"  Mira \"\n[[sources.hidden]]\ntitle = \"Night *\"\n[[sources.hidden]]\nartist = \"*\"\n"), 0o600)
	if c, err := Load(hp); err != nil || !reflect.DeepEqual(c.Sources.Hidden, []player.HiddenRule{{Artist: "Mira"}, {Title: "Night *"}}) {
		t.Fatalf("hidden load = %+v %v", c.Sources.Hidden, err)
	}
	many := make([]player.HiddenRule, MaxHiddenRules+1)
	for i := range many {
		many[i] = player.HiddenRule{Title: "t"}
	}
	for _, bad := range [][]player.HiddenRule{{{}}, {{Artist: "*"}}, {{Artist: strings.Repeat("a", MaxHiddenField+1)}}, {{Title: "a\nb"}}, many} {
		if ValidateHidden(bad) == nil {
			t.Errorf("accepted bad rules: %+v", bad)
		}
	}
	if ValidateHidden(many[:MaxHiddenRules]) != nil || !ValidPausedMode("show") || ValidPausedMode("Show") || !ValidActivityType("watching") || ValidActivityType("competing") || !ValidStatusDisplay("details") || ValidStatusDisplay("title") {
		t.Fatal("validation failed")
	}

	lg := filepath.Join(t.TempDir(), "cadence.toml")
	c := Defaults()
	c.UI.Theme = "kurisu"
	if Save(c, lg) != nil {
		t.Fatal("save failed")
	}
	good, _ := os.ReadFile(lg)
	_ = os.WriteFile(lg, []byte("[ui\ntheme = "), 0o644)
	h, err := NewHolder(lg)
	if err != nil || h.Get().UI.Theme != "kurisu" || h.Restored() == nil {
		t.Fatalf("restore failed: %v %v", h, err)
	}
	if b, _ := os.ReadFile(lg); string(b) != string(good) {
		t.Fatal("restored file mismatch")
	}
	_ = os.WriteFile(lg, []byte("not = = toml"), 0o644)
	if _, err := h.Reload(); err == nil {
		t.Fatal("broken reload succeeded")
	}
	if _, r, err := restoreLastGood(lg, os.ErrInvalid, time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)); err != nil || r.BrokenPath != lg+".broken-20260304-050607" {
		t.Fatalf("broken name = %+v %v", r, err)
	}
	synctest.Test(t, func(t *testing.T) {
		h2 := &Holder{}
		h2.val.Store(Defaults())
		next, final, calls := Defaults(), Defaults(), 0
		next.Log.Level, final.Log.Level = "debug", "warn"
		h2.OnChange(func(cfg *Config) {
			calls++
			if cfg == next {
				_, _ = h2.reload(func(string) (*Config, []byte, error) { return final, nil, nil })
			}
		})
		if ch, err := h2.reload(func(string) (*Config, []byte, error) { return next, nil, nil }); err != nil || !ch || calls != 2 || h2.Get() != final {
			t.Fatalf("nested reload failed: %v %v %d", ch, err, calls)
		}
	})
}
