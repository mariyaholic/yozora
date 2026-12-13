//go:build windows

package config

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/BurntSushi/toml"

	"uika-resonance/internal/player"
)

const (
	defaultDiscordClientID = "1556599139436077056"
	MaxHiddenRules         = 200
	MaxHiddenField         = 128
	MaxTemplate            = 256
	DefaultMotion          = "system"
	DefaultLanguage        = "system"
	DefaultTheme           = "yozora"
)

type Discord struct {
	ClientID   string            `toml:"client_id"`
	Apps       map[string]string `toml:"apps"`
	Names      map[string]string `toml:"names"`
	AppName    string            `toml:"app_name"`
	SmallImage string            `toml:"small_image"`
}
type Presence struct {
	Type            string `toml:"type"`
	StatusDisplay   string `toml:"status_display"`
	MinUpdateSecs   int    `toml:"min_update_secs"`
	TrackDebounceMS int    `toml:"track_debounce_ms"`
	DriftResyncSecs int    `toml:"drift_resync_secs"`
	IdleClearSecs   int    `toml:"idle_clear_secs"`
	PausedMode      string `toml:"paused_mode"`
}
type Template struct {
	Details   string `toml:"details"`
	State     string `toml:"state"`
	LargeText string `toml:"large_text"`
	SmallText string `toml:"small_text"`
	Paused    string `toml:"paused_details"`
}
type Buttons struct {
	Enabled       bool   `toml:"enabled"`
	Label         string `toml:"label"`
	SpotifySearch bool   `toml:"spotify_search_fallback"`
	YozoraURL     string `toml:"yozora_url"`
}
type Sources struct {
	Known   []string            `toml:"known"`
	PollMS  int                 `toml:"poll_ms"`
	Order   []string            `toml:"order"`
	Blocked []string            `toml:"blocked"`
	Hidden  []player.HiddenRule `toml:"hidden"`
}
type Spotify struct {
	Mode     string `toml:"mode"`
	ClientID string `toml:"client_id"`
	PollSecs int    `toml:"poll_secs"`
	Market   string `toml:"market"`
}
type Art struct {
	Prefer  string `toml:"prefer"`
	CacheMB int    `toml:"cache_mb"`
	Port    int    `toml:"port"`
	Country string `toml:"country"`
}
type Server struct {
	Enabled bool `toml:"enabled"`
	Port    int  `toml:"port"`
}
type Log struct {
	Level string `toml:"level"`
}
type Update struct {
	Check bool `toml:"check"`
}
type UI struct {
	Theme     string `toml:"theme"`
	Motion    string `toml:"motion"`
	Language  string `toml:"language"`
	Onboarded bool   `toml:"onboarded"`
}
type Config struct {
	Discord  Discord  `toml:"discord"`
	Presence Presence `toml:"presence"`
	Template Template `toml:"template"`
	Buttons  Buttons  `toml:"buttons"`
	Sources  Sources  `toml:"sources"`
	Spotify  Spotify  `toml:"spotify"`
	Art      Art      `toml:"art"`
	Server   Server   `toml:"server"`
	Log      Log      `toml:"log"`
	UI       UI       `toml:"ui"`
	Update   Update   `toml:"update"`
}

var (
	OrderSources   = []string{"applemusic", "spotify", "spotifyapi", "youtubemusic", "browser", "generic"}
	ToggleKeys     = append(slices.Clone(OrderSources), "youtube", "youtube_tabs", "twitch")
	defaultBlocked = []string{"browser", "generic", "youtube", "youtube_tabs", "twitch"}
	pausedModes    = []string{"show", "hide", "clear"}
	activityTypes  = []string{"listening", "watching", "playing"}
	statusDisplays = []string{"app", "name", "state", "details"}
	Motions        = []string{DefaultMotion, "reduced", "full"}
	Languages      = []string{DefaultLanguage, "en", "ja"}
	Themes         = []string{DefaultTheme, "uika", "pine", "kurisu", "ava", "astra", "mariyaholic-98", "harbor-98", "sumimi", "ledger", "confluence", "astra-light"}
	mergedThemes   = map[string]string{"panel": DefaultTheme, "residual": "astra", "residual-light": "astra-light"}
)

func ValidPausedMode(id string) bool    { return slices.Contains(pausedModes, id) }
func ValidActivityType(id string) bool  { return slices.Contains(activityTypes, id) }
func ValidStatusDisplay(id string) bool { return slices.Contains(statusDisplays, id) }
func ValidMotion(id string) bool        { return slices.Contains(Motions, id) }
func ValidLanguage(id string) bool      { return slices.Contains(Languages, id) }
func ValidTheme(id string) bool         { return slices.Contains(Themes, id) }

func ValidateHidden(rules []player.HiddenRule) error {
	if len(rules) > MaxHiddenRules {
		return fmt.Errorf("at most %d hidden rules", MaxHiddenRules)
	}
	for _, r := range rules {
		if err := ValidateHiddenRule(r); err != nil {
			return err
		}
	}
	return nil
}

func ValidateHiddenRule(r player.HiddenRule) error {
	for _, f := range []string{r.Artist, r.Title} {
		if len([]rune(f)) > MaxHiddenField {
			return fmt.Errorf("a hidden rule field is at most %d characters", MaxHiddenField)
		}
		if strings.ContainsFunc(f, func(c rune) bool { return c < ' ' || c == 0x7f }) {
			return errors.New("a hidden rule field has a control character")
		}
	}
	if !r.Usable() {
		return errors.New("a hidden rule needs an artist or a title")
	}
	return nil
}

func Defaults() *Config {
	return &Config{
		Discord:  Discord{ClientID: defaultDiscordClientID, AppName: "Yozora", SmallImage: "https://cdn.discordapp.com/app-icons/1556599139436077056/9216f465d16f648721c7a3ab607dffa3.png"},
		Presence: Presence{Type: "listening", StatusDisplay: "app", MinUpdateSecs: 5, TrackDebounceMS: 500, DriftResyncSecs: 5, IdleClearSecs: 90, PausedMode: "show"},
		Template: Template{Details: "{{.Title}}", State: "{{.Artist}}", LargeText: "{{.Album}}", SmallText: "{{.Player}}", Paused: "⏸ {{.Title}}"},
		Buttons:  Buttons{Enabled: true, Label: "Listen along", SpotifySearch: true, YozoraURL: "https://github.com/mariyaholic/yozora"},
		Sources:  Sources{PollMS: 1000, Order: slices.Clone(OrderSources), Blocked: slices.Clone(defaultBlocked), Known: slices.Clone(ToggleKeys)},
		Spotify:  Spotify{Mode: "system", PollSecs: 12, Market: "from_token"},
		Art:      Art{Prefer: "cdn", CacheMB: 10}, Log: Log{Level: "info"}, Update: Update{Check: true},
		UI: UI{Theme: DefaultTheme, Motion: DefaultMotion, Language: DefaultLanguage},
	}
}

func Paths() (cfgPath, dataDir, cacheDir string) {
	appdata, local := os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA")
	if appdata == "" {
		appdata = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Roaming")
	}
	if local == "" {
		local = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
	}
	return filepath.Join(appdata, "uika-resonance", "cadence.toml"), filepath.Join(local, "uika-resonance"), filepath.Join(local, "uika-resonance", "art")
}

func Load(path string) (*Config, error) { c, _, err := load(path); return c, err }

type decodeError struct{ error }

func (e decodeError) Unwrap() error { return e.error }

func decodeBytes(b []byte) (*Config, error) {
	c := Defaults()
	c.Sources.Blocked, c.Sources.Known = nil, nil
	if err := toml.Unmarshal(b, c); err != nil {
		return nil, decodeError{err}
	}
	c.normalize()
	return c, nil
}

func load(path string) (*Config, []byte, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		c := Defaults()
		c.normalize()
		return c, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	c, err := decodeBytes(b)
	return c, b, err
}

func Save(c *Config, path string) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	if err := writeAtomic(path, buf.Bytes()); err != nil {
		return err
	}
	keepLastGood(path, buf.Bytes())
	return nil
}

func LastGoodPath(path string) string { return path + ".last-good" }

func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".cfg-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func keepLastGood(path string, b []byte) {
	if b == nil {
		return
	}
	lg := LastGoodPath(path)
	if old, err := os.ReadFile(lg); err == nil && bytes.Equal(old, b) {
		return
	}
	if err := writeAtomic(lg, b); err != nil {
		log.Printf("config: could not update %s: %v", lg, err)
	}
}

type Restore struct {
	At         time.Time `json:"at"`
	BrokenPath string    `json:"broken_path"`
	Err        string    `json:"error"`
}

func restoreLastGood(path string, loadErr error, now time.Time) (*Config, *Restore, error) {
	b, err := os.ReadFile(LastGoodPath(path))
	if err != nil {
		return nil, nil, fmt.Errorf("%w (no usable last-good copy: %v)", loadErr, err)
	}
	c, err := decodeBytes(b)
	if err != nil {
		return nil, nil, fmt.Errorf("%w (last-good copy is invalid too: %v)", loadErr, err)
	}
	broken := path + ".broken-" + now.Format("20060102-150405")
	if err := os.Rename(path, broken); err != nil {
		return nil, nil, fmt.Errorf("%w (could not move it aside: %v)", loadErr, err)
	}
	if err := writeAtomic(path, b); err != nil {
		_ = os.Rename(broken, path)
		return nil, nil, fmt.Errorf("%w (could not restore last-good copy: %v)", loadErr, err)
	}
	return c, &Restore{At: now, BrokenPath: broken, Err: loadErr.Error()}, nil
}

func normEnum(v string, valid func(string) bool, def string) string {
	if v = strings.ToLower(strings.TrimSpace(v)); valid(v) {
		return v
	}
	return def
}

func (c *Config) normalize() {
	if c.Discord.ClientID == "" {
		c.Discord.ClientID = defaultDiscordClientID
	}
	if c.Discord.AppName == "Uika Resonance" {
		c.Discord.AppName = "Yozora"
	}
	posOr := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	c.Presence.MinUpdateSecs = max(c.Presence.MinUpdateSecs, 5)
	posOr(&c.Sources.PollMS, 1000)
	c.Sources.PollMS = max(c.Sources.PollMS, 500)
	posOr(&c.Presence.TrackDebounceMS, 500)
	posOr(&c.Presence.DriftResyncSecs, 5)
	posOr(&c.Presence.IdleClearSecs, 90)
	posOr(&c.Art.CacheMB, 4)
	if c.Spotify.PollSecs < 5 {
		c.Spotify.PollSecs = 12
	}
	theme := strings.ToLower(strings.TrimSpace(c.UI.Theme))
	if merged, ok := mergedThemes[theme]; ok {
		theme = merged
	}
	c.UI.Theme, c.UI.Motion, c.UI.Language = normEnum(theme, ValidTheme, DefaultTheme), normEnum(c.UI.Motion, ValidMotion, DefaultMotion), normEnum(c.UI.Language, ValidLanguage, DefaultLanguage)

	order := make([]string, 0, len(OrderSources))
	for _, s := range c.Sources.Order {
		if s = strings.ToLower(strings.TrimSpace(s)); slices.Contains(OrderSources, s) && !slices.Contains(order, s) {
			order = append(order, s)
		}
	}
	if len(order) == 0 {
		order = slices.Clone(OrderSources)
	}
	c.Sources.Order = order
	if c.Sources.Known == nil {
		c.Sources.Known = []string{"applemusic", "spotify", "spotifyapi", "browser", "generic"}
	}
	for _, key := range ToggleKeys {
		if slices.Contains(OrderSources, key) && !slices.Contains(c.Sources.Order, key) {
			idx := len(c.Sources.Order)
			if key == "youtubemusic" {
				if i := slices.Index(c.Sources.Order, "browser"); i >= 0 {
					idx = i
				}
			}
			c.Sources.Order = slices.Insert(c.Sources.Order, idx, key)
		}
		if !slices.Contains(c.Sources.Known, key) && slices.Contains(defaultBlocked, key) &&
			!slices.ContainsFunc(c.Sources.Blocked, func(b string) bool { return strings.ToLower(strings.TrimSpace(b)) == key }) {
			c.Sources.Blocked = append(c.Sources.Blocked, key)
		}
	}
	c.Sources.Known = slices.Clone(ToggleKeys)
	var hidden []player.HiddenRule
	for _, r := range c.Sources.Hidden {
		r.Artist, r.Title = strings.TrimSpace(r.Artist), strings.TrimSpace(r.Title)
		if r.Usable() {
			hidden = append(hidden, r)
		}
	}
	c.Sources.Hidden = hidden
}

type Holder struct {
	path             string
	val              atomic.Pointer[Config]
	restored         *Restore
	reloadMu, hookMu sync.Mutex
	applying         bool
	pending          *Config
	onApply          []func(*Config)
}

func (h *Holder) OnChange(fn func(*Config)) {
	h.hookMu.Lock()
	h.onApply = append(h.onApply, fn)
	h.hookMu.Unlock()
}

func NewHolder(path string) (*Holder, error) {
	h := &Holder{path: path}
	c, b, err := load(path)
	if err != nil {
		if !errors.As(err, new(decodeError)) {
			return nil, err
		}
		var r *Restore
		if c, r, err = restoreLastGood(path, err, time.Now()); err != nil {
			return nil, err
		}
		h.restored = r
		log.Printf("config: WARNING %s is invalid (%s). Started with the last good copy; your edited file was kept as %s", path, r.Err, r.BrokenPath)
	} else {
		keepLastGood(path, b)
	}
	h.val.Store(c)
	return h, nil
}

func (h *Holder) Get() *Config          { return h.val.Load() }
func (h *Holder) Path() string          { return h.path }
func (h *Holder) Restored() *Restore    { return h.restored }
func (h *Holder) Reload() (bool, error) { return h.reload(load) }

func (h *Holder) reload(loadConfig func(string) (*Config, []byte, error)) (bool, error) {
	h.reloadMu.Lock()
	c, b, err := loadConfig(h.path)
	if err != nil {
		h.reloadMu.Unlock()
		return false, err
	}
	keepLastGood(h.path, b)
	changed, dispatch := !reflect.DeepEqual(h.val.Load(), c), false
	if changed {
		h.val.Store(c)
		h.pending = c
		if !h.applying {
			h.applying, dispatch = true, true
		}
	}
	h.reloadMu.Unlock()
	if dispatch {
		h.applyChanges()
	}
	return changed, nil
}

func (h *Holder) applyChanges() {
	for {
		h.reloadMu.Lock()
		c := h.pending
		h.pending = nil
		if c == nil {
			h.applying = false
			h.reloadMu.Unlock()
			return
		}
		h.reloadMu.Unlock()
		h.hookMu.Lock()
		hooks := slices.Clone(h.onApply)
		h.hookMu.Unlock()
		for _, fn := range hooks {
			fn(c)
		}
	}
}

func (h *Holder) Watch(stop <-chan struct{}) {
	var last time.Time
	if st, err := os.Stat(h.path); err == nil {
		last = st.ModTime()
	}
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if st, err := os.Stat(h.path); err == nil && !st.ModTime().Equal(last) {
				last = st.ModTime()
				if ch, err := h.Reload(); err != nil {
					log.Printf("config: reload failed: %v", err)
				} else if ch {
					log.Printf("config: reloaded %s", h.path)
				}
			}
		}
	}
}
