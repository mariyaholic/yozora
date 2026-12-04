//go:build yozoradev

package devagents

import (
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
)

type CustomApp struct {
	Exe     string `json:"exe" toml:"exe"`
	Tool    string `json:"tool" toml:"tool"`
	Surface string `json:"surface" toml:"surface"`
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
}

func DefaultConfig() Config {
	return Config{
		ModelStyle: "slug", ShowEffort: true, IdleMinutes: 15, StaleBusyMinutes: 10,
		ShowProcesses: true, Logos: true, Projects: []string{}, Hide: []string{},
		Logo: map[string]string{}, Apps: []CustomApp{},
	}
}

type Snapshot struct {
	Active    bool   `json:"active"`
	Tool      string `json:"tool,omitempty"`
	Surface   string `json:"surface,omitempty"`
	State     string `json:"state,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Project   string `json:"project,omitempty"`
	LogoURL   string `json:"logo_url,omitempty"`
	Details   string `json:"details,omitempty"`
	StateLine string `json:"state_line,omitempty"`
	ClientID  string `json:"client_id,omitempty"`
}

type Service struct {
	mu                     sync.RWMutex
	saveMu                 sync.Mutex
	path, homeDir, appData string
	cfg                    Config
	cfgGen                 uint64
	listProcsFn            func() []string
	cacheAt                time.Time
	cacheSnap              Snapshot
}

func NewService(dataDir string) *Service {
	home, _ := os.UserHomeDir()
	s := &Service{path: filepath.Join(dataDir, "dev.toml"), cfg: DefaultConfig(), homeDir: home, appData: os.Getenv("APPDATA"), listProcsFn: listRunningProcesses}
	s.Load()
	return s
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
	return cfg
}

func (s *Service) Load() {
	cfg := DefaultConfig()
	if _, err := toml.DecodeFile(s.path, &cfg); err == nil {
		s.mu.Lock()
		s.cfg, s.cacheAt = normalizeConfig(cfg), time.Time{}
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
	s.cfg, s.cacheAt = cfg, time.Time{}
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func readJSONFile(path string, dst any) bool {
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, dst) == nil
}

func httpsURL(raw string) string {
	if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Scheme == "https" && u.Host != "" {
		return u.String()
	}
	return ""
}

func FormatModel(model, style string) string {
	model = strings.TrimSpace(model)
	if model == "" || style != "short" {
		return model
	}
	lower := strings.ToLower(model)
	for _, p := range [][2]string{{"claude-opus-", "Opus "}, {"claude-sonnet-", "Sonnet "}, {"claude-haiku-", "Haiku "}} {
		if strings.HasPrefix(lower, p[0]) {
			return p[1] + strings.ReplaceAll(strings.TrimPrefix(lower, p[0]), "-", ".")
		}
	}
	if strings.HasPrefix(lower, "gpt-") || strings.HasPrefix(lower, "gemini-") {
		parts := strings.Split(model, "-")
		for i, p := range parts {
			if len(p) > 0 {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
		if strings.HasPrefix(lower, "gpt-") && len(parts) >= 2 {
			return "GPT-" + strings.Join(parts[1:], " ")
		}
		return strings.Join(parts, " ")
	}
	return model
}

var builtinDomains = map[string]string{
	"claude code": "anthropic.com", "claude": "anthropic.com", "codex": "openai.com", "chatgpt": "openai.com",
	"opencode": "opencode.ai", "gemini cli": "gemini.google.com", "antigravity": "antigravity.google",
	"cline": "cline.bot", "dsh": "deepseek.com", "hermes": "nousresearch.com",
	"cursor": "cursor.com", "windsurf": "codeium.com", "zed": "zed.dev",
	"vs code": "code.visualstudio.com", "aider": "aider.chat", "kiro": "kiro.dev", "trae": "trae.ai", "void": "voideditor.com",
}

var builtinApps = []CustomApp{
	{"Cursor.exe", "Cursor", "AI IDE"}, {"Windsurf.exe", "Windsurf", "AI IDE"}, {"Zed.exe", "Zed", "AI Editor"},
	{"Antigravity.exe", "Antigravity", "AI IDE"}, {"Claude.exe", "Claude", "AI Desktop"}, {"ChatGPT.exe", "ChatGPT", "AI Desktop"},
	{"Code.exe", "VS Code", "Code Editor"}, {"aider.exe", "Aider", "AI CLI"}, {"Kiro.exe", "Kiro", "AI IDE"}, {"Trae.exe", "Trae", "AI IDE"}, {"Void.exe", "Void", "AI IDE"},
}

func faviconURL(domain string) string {
	domain, _, _ = strings.Cut(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(domain, "https://"), "http://")), "/")
	if domain == "" {
		return ""
	}
	return "https://www.google.com/s2/favicons?domain=" + url.QueryEscape(domain) + "&sz=128"
}

func ResolveLogo(tool string, logoMap map[string]string, enableLogos bool) string {
	if !enableLogos {
		return ""
	}
	for k, v := range logoMap {
		if strings.EqualFold(k, tool) {
			if v = strings.TrimSpace(v); v == "" {
				continue
			}
			if u := httpsURL(v); u != "" {
				return u
			}
			if strings.Contains(v, "://") {
				return ""
			}
			return faviconURL(v)
		}
	}
	if domain, ok := builtinDomains[strings.ToLower(strings.TrimSpace(tool))]; ok {
		return faviconURL(domain)
	}
	return ""
}

func IsHidden(tool string, hideList []string) bool {
	return slices.ContainsFunc(hideList, func(h string) bool { return strings.EqualFold(strings.TrimSpace(h), tool) })
}

func (s *Service) Poll(now time.Time) Snapshot {
	s.mu.RLock()
	if !s.cacheAt.IsZero() && now.Sub(s.cacheAt) >= 0 && now.Sub(s.cacheAt) < 2*time.Second {
		snap := s.cacheSnap
		s.mu.RUnlock()
		return snap
	}
	cfg, home, appData, listProcs, gen := s.cfg, s.homeDir, s.appData, s.listProcsFn, s.cfgGen
	s.mu.RUnlock()
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	type cand struct {
		tool, surface string
		at            time.Time
		snap          Snapshot
	}
	var best *cand
	consider := func(tool, surface string, snap Snapshot, at time.Time, ok bool) {
		if ok && !IsHidden(tool, cfg.Hide) && (best == nil || at.After(best.at)) {
			best = &cand{tool, surface, at, snap}
		}
	}
	isJSON := func(n string) bool { return strings.HasSuffix(n, ".json") }
	isJSONOrL := func(n string) bool { return isJSON(n) || strings.HasSuffix(n, ".jsonl") }
	pollJSONL := func(dir, tool, surface string, match func(string) bool, fallback func() (string, string)) {
		if f, mt := latestUnder(dir, match); f != "" {
			model, effort, proj, at := parseJSONLLog(f, mt)
			if (model == "" || effort == "") && fallback != nil {
				fm, fe := fallback()
				model, effort = firstNonEmpty(model, fm), firstNonEmpty(effort, fe)
			}
			st, ok := sessionState(now, at, cfg)
			consider(tool, surface, Snapshot{Active: true, Model: model, Effort: effort, Project: proj, State: st}, at, ok)
		}
	}
	pollJSONL(filepath.Join(home, ".claude", "projects"), "Claude Code", "AI CLI", func(n string) bool { return strings.HasSuffix(n, ".jsonl") }, func() (string, string) {
		var c struct {
			Model       string `json:"model"`
			EffortLevel string `json:"effortLevel"`
		}
		readJSONFile(filepath.Join(home, ".claude", "settings.json"), &c)
		return c.Model, c.EffortLevel
	})
	pollJSONL(filepath.Join(home, ".codex", "sessions"), "Codex", "AI CLI", func(n string) bool { return strings.HasPrefix(n, "rollout-") && strings.HasSuffix(n, ".jsonl") }, func() (string, string) {
		var c struct {
			Model           string `toml:"model"`
			ModelReasoning  string `toml:"model_reasoning_effort"`
			ReasoningEffort string `toml:"reasoning_effort"`
			Effort          string `toml:"effort"`
		}
		_, _ = toml.DecodeFile(filepath.Join(home, ".codex", "config.toml"), &c)
		return c.Model, firstNonEmpty(c.ModelReasoning, c.ReasoningEffort, c.Effort)
	})
	pollJSONL(filepath.Join(home, ".dsh"), "DSH", "AI Harness", isJSONOrL, nil)
	pollJSONL(filepath.Join(home, ".hermes"), "Hermes", "AI Agent", isJSONOrL, nil)

	pollJSON := func(roots []string, tool, surface, cfgPath string) {
		var f string
		var mt time.Time
		for _, r := range roots {
			if r == "" {
				continue
			}
			if cf, ct := latestUnder(r, isJSON); cf != "" && ct.After(mt) {
				f, mt = cf, ct
			}
		}
		st, ok := sessionState(now, mt, cfg)
		if f == "" || !ok {
			return
		}
		var doc struct {
			Model           string `json:"model"`
			ModelID         string `json:"modelID"`
			ReasoningEffort string `json:"reasoningEffort"`
			Variant         string `json:"variant"`
			ThinkingLevel   string `json:"thinkingLevel"`
			Directory       string `json:"directory"`
		}
		readJSONFile(f, &doc)
		model := firstNonEmpty(doc.Model, doc.ModelID)
		if model == "" && cfgPath != "" {
			var fb struct {
				Model string `json:"model"`
			}
			readJSONFile(cfgPath, &fb)
			model = fb.Model
		}
		proj := ""
		if doc.Directory != "" {
			proj = filepath.Base(doc.Directory)
		}
		consider(tool, surface, Snapshot{Active: true, Model: model, Effort: firstNonEmpty(doc.ReasoningEffort, doc.Variant, doc.ThinkingLevel), Project: proj, State: st}, mt, true)
	}
	pollJSON([]string{filepath.Join(home, ".local", "share", "opencode", "storage")}, "OpenCode", "AI CLI", filepath.Join(home, ".config", "opencode", "opencode.json"))
	pollJSON([]string{filepath.Join(home, ".gemini", "tmp")}, "Gemini CLI", "AI CLI", filepath.Join(home, ".gemini", "settings.json"))
	clineRoots := []string{filepath.Join(home, ".config", "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "tasks")}
	if appData != "" {
		clineRoots = append(clineRoots, filepath.Join(appData, "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "tasks"))
	}
	pollJSON(clineRoots, "Cline", "AI Extension", "")

	var out Snapshot
	if best != nil {
		out = finalize(best.snap, best.tool, best.surface, cfg)
	} else if cfg.ShowProcesses && listProcs != nil {
		procs := listProcs()
		for _, app := range append(append([]CustomApp(nil), cfg.Apps...), builtinApps...) {
			if !IsHidden(app.Tool, cfg.Hide) && matchProc(procs, app.Exe) {
				out = finalize(Snapshot{Active: true, State: "Running"}, app.Tool, app.Surface, cfg)
				break
			}
		}
	}
	s.mu.Lock()
	if s.cfgGen == gen {
		s.cacheAt, s.cacheSnap = now, out
	}
	s.mu.Unlock()
	return out
}

func matchProc(procs []string, target string) bool {
	tl := strings.ToLower(target)
	base := strings.TrimSuffix(tl, ".exe")
	return slices.ContainsFunc(procs, func(p string) bool {
		pl := strings.ToLower(p)
		return pl == tl || strings.TrimSuffix(pl, ".exe") == base
	})
}

func latestUnder(root string, match func(string) bool) (string, time.Time) {
	var best string
	var bestT time.Time
	rootDepth, visited := strings.Count(filepath.Clean(root), string(filepath.Separator)), 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if visited++; visited > 2000 {
			return fs.SkipAll
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "node_modules" || strings.Count(p, string(filepath.Separator))-rootDepth > 4 {
				return filepath.SkipDir
			}
			return nil
		}
		if match(d.Name()) {
			if fi, e := d.Info(); e == nil && fi.ModTime().After(bestT) {
				best, bestT = p, fi.ModTime()
			}
		}
		return nil
	})
	return best, bestT
}

func sessionState(now, at time.Time, cfg Config) (string, bool) {
	if at.IsZero() || now.Sub(at) > time.Duration(cfg.IdleMinutes)*time.Minute {
		return "", false
	}
	if now.Sub(at) > time.Duration(cfg.StaleBusyMinutes)*time.Minute {
		return "Waiting", true
	}
	return "Working", true
}

func readHeadTail(path string, headMax, tailMax int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	if fi.Size() <= headMax+tailMax {
		b, _ := io.ReadAll(io.LimitReader(f, headMax+tailMax))
		return b
	}
	head, tail := make([]byte, headMax), make([]byte, tailMax)
	hn, _ := io.ReadFull(f, head)
	tn, _ := f.ReadAt(tail, fi.Size()-tailMax)
	return append(append(head[:hn], '\n'), tail[:tn]...)
}

type jsonlFields struct {
	Model           string `json:"model"`
	Effort          string `json:"effort"`
	EffortLevel     string `json:"effort_level"`
	Reasoning       string `json:"reasoning"`
	ReasoningEffort string `json:"reasoning_effort"`
	ModelReasoning  string `json:"model_reasoning_effort"`
	Thinking        string `json:"thinking"`
	ThinkingLevel   string `json:"thinking_level"`
	Cwd             string `json:"cwd"`
}

func parseJSONLLog(path string, mtime time.Time) (model, effort, project string, last time.Time) {
	last = mtime
	for _, line := range strings.Split(string(readHeadTail(path, 4<<10, 64<<10)), "\n") {
		if line = strings.TrimSpace(line); line == "" || line[0] != '{' {
			continue
		}
		var r struct {
			jsonlFields
			Timestamp *time.Time `json:"timestamp"`
			Time      *time.Time `json:"time"`
			Project   string     `json:"project"`
			Message   struct {
				Model string `json:"model"`
			} `json:"message"`
			Payload struct {
				jsonlFields
				Info struct {
					Model  string `json:"model"`
					Effort string `json:"effort"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &r) != nil {
			continue
		}
		for _, m := range []string{r.Model, r.Message.Model, r.Payload.Model, r.Payload.Info.Model} {
			if m != "" {
				model = m
			}
		}
		for _, ef := range []string{r.Effort, r.EffortLevel, r.Reasoning, r.ReasoningEffort, r.ModelReasoning, r.Thinking, r.ThinkingLevel,
			r.Payload.Effort, r.Payload.Reasoning, r.Payload.ReasoningEffort, r.Payload.ModelReasoning, r.Payload.Info.Effort} {
			if ef != "" {
				effort = ef
			}
		}
		for _, c := range []string{r.Cwd, r.Payload.Cwd} {
			if c != "" {
				project = filepath.Base(c)
			}
		}
		if r.Project != "" && r.Cwd == "" && r.Payload.Cwd == "" {
			project = r.Project
		}
		if r.Timestamp != nil && r.Timestamp.After(last) {
			last = *r.Timestamp
		} else if r.Time != nil && r.Time.After(last) {
			last = *r.Time
		}
	}
	return
}

func finalize(snap Snapshot, tool, surface string, cfg Config) Snapshot {
	snap.Tool, snap.Surface, snap.LogoURL = tool, surface, firstNonEmpty(ResolveLogo(tool, cfg.Logo, cfg.Logos), httpsURL(cfg.LargeImage))
	details := FormatModel(snap.Model, cfg.ModelStyle)
	if cfg.ShowEffort && snap.Effort != "" {
		if details != "" {
			details += " · " + snap.Effort
		} else {
			details = snap.Effort
		}
	}
	details = firstNonEmpty(details, snap.State)
	snap.Details, snap.StateLine, snap.ClientID = details, firstNonEmpty(snap.State, surface), cfg.ClientID
	if cfg.ShowProject && snap.Project != "" && (len(cfg.Projects) == 0 || slices.ContainsFunc(cfg.Projects, func(p string) bool { return strings.EqualFold(p, snap.Project) })) {
		snap.StateLine += " · " + snap.Project
	} else {
		snap.Project = ""
	}
	return snap
}
