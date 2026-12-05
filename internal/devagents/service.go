//go:build yozoradev

// Package devagents is Yozora Dev's harness presence: it finds the AI coding
// tool in use, through internal/devagents/detect, and turns the session worth
// showing into a snapshot for the presence engine and the panel.
package devagents

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"uika-resonance/internal/devagents/detect"
)

// CustomApp is a process-table row the user adds; it is checked before the
// built-in rows.
type CustomApp struct {
	Exe     string `json:"exe" toml:"exe"`
	Tool    string `json:"tool" toml:"tool"`
	Surface string `json:"surface" toml:"surface"`
	PathHas string `json:"path_has,omitempty" toml:"path_has,omitempty"`
}

type Config struct {
	ShowProject      bool              `json:"show_project" toml:"show_project"`
	Projects         []string          `json:"projects" toml:"projects"`
	ModelStyle       string            `json:"model_style" toml:"model_style"`
	ShowEffort       bool              `json:"show_effort" toml:"show_effort"`
	IdleMinutes      int               `json:"idle_minutes" toml:"idle_minutes"`
	StaleBusyMinutes int               `json:"stale_busy_minutes" toml:"stale_busy_minutes"`
	ShowProcesses    bool              `json:"show_processes" toml:"show_processes"`
	Hide             []string          `json:"hide" toml:"hide"`
	ClientID         string            `json:"client_id" toml:"client_id"`
	Logos            bool              `json:"logos" toml:"logos"`
	LargeImage       string            `json:"large_image" toml:"large_image"`
	Logo             map[string]string `json:"logo" toml:"logo"`
	Apps             []CustomApp       `json:"apps" toml:"apps"`
	// Priority says which card wins when music or video plays during an agent
	// session: "media" keeps the media card, "agent" shows the agent card, and
	// "working" shows the agent card only while the agent is working.
	Priority string `json:"priority" toml:"priority"`
}

// The Priority values.
const (
	PriorityMedia   = "media"
	PriorityAgent   = "agent"
	PriorityWorking = "working"
)

func DefaultConfig() Config {
	return Config{
		ModelStyle: "slug", ShowEffort: true, IdleMinutes: 15, StaleBusyMinutes: 10,
		ShowProcesses: true, Logos: true, Projects: []string{}, Hide: []string{},
		Logo: map[string]string{}, Apps: []CustomApp{}, Priority: PriorityMedia,
	}
}

// Snapshot is the session Yozora Dev shows, or Active false when none.
type Snapshot struct {
	Active    bool   `json:"active"`
	Busy      bool   `json:"busy"`
	Tool      string `json:"tool,omitempty"`
	Surface   string `json:"surface,omitempty"`
	State     string `json:"state,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Project   string `json:"project,omitempty"`
	LogoURL   string `json:"logo_url,omitempty"`
	Details   string `json:"details,omitempty"`
	StateLine string `json:"state_line,omitempty"`
	LargeText string `json:"large_text,omitempty"`
	Start     int64  `json:"start,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
	// Priority is the config's Priority, sent with every snapshot so the
	// engine knows which card wins while media plays.
	Priority string `json:"priority,omitempty"`
}

// Sources are the places sessions are read from. NewService fills them from
// the user's folders; tests replace them.
type Sources struct {
	Sessions  func(now time.Time, window time.Duration) []detect.Session
	Processes func(apps []detect.App) ([]detect.Process, error)
}

type Service struct {
	mu     sync.RWMutex
	saveMu sync.Mutex
	path   string
	cfg    Config
	cfgGen uint64
	src    Sources

	// pollMu serializes Poll, which owns the fields below it.
	pollMu    sync.Mutex
	cacheAt   time.Time
	cacheGen  uint64
	cacheSnap Snapshot
	shown     string               // identity of the session last returned, for hysteresis
	firstSeen map[string]time.Time // when each process-only tool was first seen running
}

func NewService(dataDir string) *Service {
	home, _ := os.UserHomeDir()
	s := &Service{path: filepath.Join(dataDir, "dev.toml"), cfg: DefaultConfig(), src: DefaultSources(home, os.Getenv("LOCALAPPDATA"))}
	s.Load()
	return s
}

// SetSources replaces where sessions are read from (tests).
func (s *Service) SetSources(src Sources) {
	s.pollMu.Lock()
	s.src, s.cacheAt = src, time.Time{}
	s.pollMu.Unlock()
}

// DefaultSources reads every harness the detect package knows, under home and
// localAppData.
func DefaultSources(home, localAppData string) Sources {
	return Sources{
		Sessions: func(now time.Time, window time.Duration) []detect.Session {
			var out []detect.Session
			add := func(ss []detect.Session) { out = append(out, ss...) }
			add(detect.ClaudeSessions(filepath.Join(home, ".claude", "projects"), now, window))
			add(detect.CodexSessions(filepath.Join(home, ".codex", "sessions"), now, window))
			add(detect.CommandCodeSessions(filepath.Join(home, ".commandcode", "projects"), now, window))
			add(detect.WorkBuddySessions(filepath.Join(home, ".workbuddy-ai", "projects"), now, window))
			add(detect.ClineSessions(filepath.Join(home, ".cline", "data", "sessions"), now, window))
			add(detect.GeminiSessions(filepath.Join(home, ".gemini", "tmp"), now, window))
			add(detect.AntigravitySessions(filepath.Join(home, ".gemini"), now, window))
			add(detect.OpencodeSessions(filepath.Join(home, ".local", "share", "opencode", "opencode.db"), "opencode", now, window))
			add(detect.OpencodeSessions(filepath.Join(home, ".local", "share", "mimocode", "mimocode.db"), "MiMo Code", now, window))
			add(detect.FreebuffSessions(filepath.Join(home, ".config", "freebuff-desktop", "projects"), now, window))
			if localAppData != "" {
				add(detect.HermesSessions(filepath.Join(localAppData, "hermes", "state.db"), now, window))
			}
			return out
		},
		Processes: detect.RunningProcesses,
	}
}

func normalizeConfig(cfg Config) Config {
	if cfg.ModelStyle != "short" {
		cfg.ModelStyle = "slug"
	}
	if cfg.IdleMinutes <= 0 {
		cfg.IdleMinutes = 15
	}
	if cfg.StaleBusyMinutes <= 0 {
		cfg.StaleBusyMinutes = 10
	}
	if cfg.Logo == nil {
		cfg.Logo = map[string]string{}
	}
	switch p := strings.ToLower(strings.TrimSpace(cfg.Priority)); p {
	case PriorityAgent, PriorityWorking:
		cfg.Priority = p
	default:
		cfg.Priority = PriorityMedia
	}
	return cfg
}

func (s *Service) Load() {
	cfg := DefaultConfig()
	if _, err := toml.DecodeFile(s.path, &cfg); err == nil {
		s.mu.Lock()
		s.cfg = normalizeConfig(cfg)
		s.cfgGen++
		s.mu.Unlock()
	}
}

func (s *Service) saveLocked(cfg Config) (Config, error) {
	cfg = normalizeConfig(cfg)
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return Config{}, err
	}
	tmp := s.path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return Config{}, err
	}
	if err := toml.NewEncoder(f).Encode(cfg); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return Config{}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return Config{}, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return Config{}, err
	}
	s.mu.Lock()
	s.cfg = cfg
	s.cfgGen++
	s.mu.Unlock()
	return cfg, nil
}

func (s *Service) Save(cfg Config) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	_, err := s.saveLocked(cfg)
	return err
}

func (s *Service) Edit(fn func(*Config) error) (Config, error) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	cfg := s.GetConfig()
	if err := fn(&cfg); err != nil {
		return Config{}, err
	}
	return s.saveLocked(cfg)
}

func (s *Service) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cfg
	c.Projects, c.Hide, c.Apps, c.Logo = slices.Clone(c.Projects), slices.Clone(c.Hide), slices.Clone(c.Apps), maps.Clone(c.Logo)
	return c
}

func (s *Service) Reload() error { s.Load(); return nil }

func (s *Service) config() (Config, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg, s.cfgGen
}

// Poll returns the session to show at now. Results are reused for two
// seconds unless the config changed; the panel and the engine both call it.
func (s *Service) Poll(now time.Time) Snapshot {
	cfg, gen := s.config()
	s.pollMu.Lock()
	defer s.pollMu.Unlock()
	if !s.cacheAt.IsZero() && s.cacheGen == gen && !now.Before(s.cacheAt) && now.Sub(s.cacheAt) < 2*time.Second {
		return s.cacheSnap
	}
	var logs, procs []detect.Session
	if s.src.Sessions != nil {
		logs = s.src.Sessions(now, time.Duration(cfg.IdleMinutes)*time.Minute)
	}
	if cfg.ShowProcesses && s.src.Processes != nil {
		apps := appTable(cfg)
		running, _ := s.src.Processes(apps)
		procs = s.stampProcesses(detect.ProcessSessions(running, apps, now), now)
	} else {
		// Unwatched processes may close and reopen; forget their start times.
		clear(s.firstSeen)
	}
	snap := Snapshot{}
	if chosen, ok := s.choose(logs, procs, cfg, now); ok {
		snap = snapshot(chosen, cfg)
	} else {
		s.shown = ""
	}
	snap.Priority = cfg.Priority
	s.cacheAt, s.cacheGen, s.cacheSnap = now, gen, snap
	return snap
}

func appTable(cfg Config) []detect.App {
	apps := make([]detect.App, 0, len(cfg.Apps)+len(detect.DefaultApps))
	for _, a := range cfg.Apps {
		if strings.TrimSpace(a.Exe) != "" && strings.TrimSpace(a.Tool) != "" {
			apps = append(apps, detect.App{Exe: a.Exe, Tool: a.Tool, Surface: a.Surface, PathHas: a.PathHas})
		}
	}
	return append(apps, detect.DefaultApps...)
}

// stampProcesses gives each process-only tool the time it was first seen
// running, and forgets tools that are no longer running.
func (s *Service) stampProcesses(procs []detect.Session, now time.Time) []detect.Session {
	if s.firstSeen == nil {
		s.firstSeen = map[string]time.Time{}
	}
	seen := map[string]bool{}
	for i := range procs {
		key := procs[i].Tool + "\x00" + procs[i].Surface
		seen[key] = true
		if _, ok := s.firstSeen[key]; !ok {
			s.firstSeen[key] = now
		}
		procs[i].Started = s.firstSeen[key]
	}
	for key := range s.firstSeen {
		if !seen[key] {
			delete(s.firstSeen, key)
		}
	}
	return procs
}

func sessionKey(x detect.Session) string {
	return strings.Join([]string{x.Tool, x.Surface, x.Project, x.Started.UTC().Format(time.RFC3339)}, "\x00")
}

// choose picks the session to show. A session log beats a bare process; a
// working session beats one waiting on the user; among equals the session
// already shown stays, and otherwise the newest wins. Keeping the shown
// session stops the card flipping between two agents that are both working.
func (s *Service) choose(logs, procs []detect.Session, cfg Config, now time.Time) (detect.Session, bool) {
	idle := time.Duration(cfg.IdleMinutes) * time.Minute
	stale := time.Duration(cfg.StaleBusyMinutes) * time.Minute
	var live []detect.Session
	for _, x := range logs {
		if isHidden(x.Tool, cfg.Hide) || now.Sub(x.Updated) > idle {
			continue
		}
		if x.Doing.Busy() && now.Sub(x.Updated) > stale {
			x.Doing = detect.Waiting // quiet mid-turn: the tool was probably closed
		}
		live = append(live, x)
	}
	if len(live) == 0 {
		for _, x := range procs {
			if !isHidden(x.Tool, cfg.Hide) {
				live = append(live, x)
				break
			}
		}
	}
	if len(live) == 0 {
		return detect.Session{}, false
	}
	sort.SliceStable(live, func(i, j int) bool {
		if live[i].Doing.Busy() != live[j].Doing.Busy() {
			return live[i].Doing.Busy()
		}
		return live[i].Updated.After(live[j].Updated)
	})
	pick := live[0]
	for _, x := range live {
		if sessionKey(x) == s.shown && x.Doing.Busy() == pick.Doing.Busy() {
			pick = x
			break
		}
	}
	s.shown = sessionKey(pick)
	return pick, true
}

func isHidden(tool string, hide []string) bool {
	return slices.ContainsFunc(hide, func(h string) bool { return strings.EqualFold(strings.TrimSpace(h), tool) })
}

// snapshot writes the card for one session: details are the model and effort
// (or the surface when the model is unknown), then the project when allowed;
// the state line is what the agent is doing.
func snapshot(x detect.Session, cfg Config) Snapshot {
	out := Snapshot{
		Active: true, Busy: x.Doing.Busy(), Tool: x.Tool, Surface: x.Surface, State: x.Doing.String(),
		Model: x.Model, Effort: cleanEffort(x.Effort), LogoURL: logoFor(x.Tool, cfg), ClientID: cfg.ClientID,
	}
	if out.Model != "" {
		out.Details = out.Model
		if cfg.ModelStyle == "short" {
			out.Details = detect.ModelName(out.Model)
		}
		if cfg.ShowEffort && out.Effort != "" {
			out.Details += " · " + out.Effort
		}
	} else {
		out.Details = firstNonEmpty(x.Surface, "AI coding tool")
	}
	if cfg.ShowProject && x.Project != "" && (len(cfg.Projects) == 0 || slices.ContainsFunc(cfg.Projects, func(p string) bool { return strings.EqualFold(p, x.Project) })) {
		out.Project = x.Project
		out.Details += " · " + x.Project
	}
	out.StateLine = out.State
	out.LargeText = x.Tool
	if x.Surface != "" {
		out.LargeText += " · " + x.Surface
	}
	if !x.Started.IsZero() {
		out.Start = x.Started.Unix()
	}
	return out
}

// cleanEffort keeps an effort level that looks like one ("high", "xhigh",
// "max") and drops anything else a log might hold there.
func cleanEffort(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	if e == "" || len(e) > 12 || strings.Trim(e, "abcdefghijklmnopqrstuvwxyz-") != "" {
		return ""
	}
	return e
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
