package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	Repo              = "mariyaholic/yozora"
	latestURL         = "https://api.github.com/repos/" + Repo + "/releases/latest"
	downloadBase      = "https://github.com/" + Repo + "/releases/download"
	installerName     = "Yozora-Setup.exe"
	sumsName          = "SHA256SUMS.txt"
	ModeSignature     = "signature"
	ModeChecksum      = "checksum"
	PhaseIdle         = "idle"
	PhaseDownloading  = "downloading"
	PhaseVerifying    = "verifying"
	PhaseInstalling   = "installing"
	PhaseError        = "error"
	Interval          = 24 * time.Hour
	StartupDelay      = 2 * time.Minute
	RetryAfterFailure = time.Hour
	MaxJitter         = 90 * time.Second
	checkTimeout      = 15 * time.Second
	downloadLimit     = 10 * time.Minute
	installGrace      = 3 * time.Minute
	installTimeout    = 15 * time.Minute
	staleAfter        = 24 * time.Hour
	maxAPIBody        = 1 << 20
	maxInstaller      = 50 << 20
	maxSums           = 64 << 10
	tempPrefix        = "yozora-update-"
)

var (
	InstallerArgs    = []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/NORESTARTAPPLICATIONS"}
	ErrBusy          = errors.New("an update is already in progress")
	ErrNoUpdate      = errors.New("no update is available")
	ErrCheckDisabled = errors.New("update checks are disabled in this build or configuration")
	allowedHosts     = map[string]bool{
		"api.github.com": true, "github.com": true,
		"objects.githubusercontent.com": true, "release-assets.githubusercontent.com": true,
	}
)

type Signature struct {
	Valid   bool
	Subject string
}

type State struct {
	CheckedAt time.Time `json:"checked_at"`
	AttemptAt time.Time `json:"attempt_at"`
	Latest    string    `json:"latest"`
}

type InstallStatus struct {
	State           string `json:"state"`
	Error           string `json:"error,omitempty"`
	DownloadedBytes int64  `json:"downloaded_bytes,omitempty"`
	TotalBytes      int64  `json:"total_bytes,omitempty"`
	Attempt         uint64 `json:"attempt,omitempty"`
}

type Status struct {
	Version      string        `json:"version"`
	Latest       string        `json:"latest"`
	Available    bool          `json:"available"`
	URL          string        `json:"url"`
	Verification string        `json:"verification"`
	CheckEnabled bool          `json:"check_enabled"`
	Checking     bool          `json:"checking"`
	CheckedAt    *time.Time    `json:"checked_at,omitempty"`
	DevBuild     bool          `json:"dev_build,omitempty"`
	Install      InstallStatus `json:"install"`
}

func ParseVersion(s string) (v [3]int, ok bool) {
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		if p == "" || len(p) > 9 || strings.Trim(p, "0123456789") != "" {
			return v, false
		}
		v[i], _ = strconv.Atoi(p)
	}
	return v, true
}

func Newer(current, latest string) bool {
	c, okC := ParseVersion(current)
	l, okL := ParseVersion(latest)
	for i := range c {
		if okC && okL && l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

func ReleaseURL(version string) string {
	return "https://github.com/" + Repo + "/releases/tag/v" + strings.TrimPrefix(version, "v")
}

func NextDelay(st State, now time.Time, jitter time.Duration) time.Duration {
	due := now.Add(StartupDelay)
	if !st.CheckedAt.IsZero() {
		due = st.CheckedAt.Add(Interval)
	}
	if st.AttemptAt.After(st.CheckedAt) {
		if retry := st.AttemptAt.Add(RetryAfterFailure); st.CheckedAt.IsZero() || retry.Before(due) {
			due = retry
		}
	}
	return min(max(due.Sub(now), StartupDelay), Interval) + jitter
}

func DefaultAllowURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Port() == "" && u.User == nil && allowedHosts[strings.ToLower(u.Hostname())]
}

func newClient(allow func(*url.URL) bool, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if !allow(req.URL) {
			return fmt.Errorf("redirect to %s refused", req.URL.Host)
		}
		return nil
	}}
}

func Mode(self Signature) string {
	if self.Valid && self.Subject != "" {
		return ModeSignature
	}
	return ModeChecksum
}

func CheckSignature(self, installer Signature) error {
	if Mode(self) != ModeSignature {
		return nil
	}
	if !installer.Valid {
		return errors.New("the installer is not validly signed")
	}
	if !strings.EqualFold(installer.Subject, self.Subject) {
		return errors.New("the installer is signed by a different publisher")
	}
	return nil
}

func ParseSums(b []byte) map[string]string {
	sums := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))))
	for sc.Scan() {
		hash, name, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if name = strings.TrimPrefix(strings.TrimSpace(name), "*"); ok && name != "" && len(hash) == sha256.Size*2 {
			if _, err := hex.DecodeString(hash); err == nil {
				sums[name] = strings.ToLower(hash)
			}
		}
	}
	return sums
}

func VerifyChecksum(sums map[string]string, name, got string) error {
	want, ok := sums[name]
	if !ok {
		return fmt.Errorf("SHA256SUMS.txt has no entry for %s", name)
	}
	if !strings.EqualFold(want, got) {
		return fmt.Errorf("checksum mismatch for %s", name)
	}
	return nil
}

func loadState(path string) State {
	var s State
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if _, ok := ParseVersion(s.Latest); !ok {
		s.Latest = ""
	}
	return s
}

func saveState(path string, s State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".update-*.json")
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

func fetchLatest(ctx context.Context, client *http.Client, apiURL, version string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Yozora/"+version)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", githubResponseError(resp)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBody)).Decode(&rel); err != nil {
		return "", fmt.Errorf("release answer: %w", err)
	}
	if _, ok := ParseVersion(rel.TagName); !ok {
		return "", fmt.Errorf("release tag %q is not a version", rel.TagName)
	}
	return strings.TrimPrefix(rel.TagName, "v"), nil
}

func githubResponseError(resp *http.Response) error {
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		const rl = "github rate limit exceeded"
		retry := strings.TrimSpace(resp.Header.Get("Retry-After"))
		if secs, err := strconv.ParseInt(retry, 10, 64); err == nil && secs >= 0 {
			return fmt.Errorf("%s; retry after %ds", rl, secs)
		}
		if at, err := http.ParseTime(retry); err == nil {
			return fmt.Errorf("%s; retry after %s", rl, at.UTC().Format("15:04 UTC"))
		}
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset >= 0 {
				return fmt.Errorf("%s; retry after %s", rl, time.Unix(reset, 0).UTC().Format("15:04 UTC"))
			}
			return errors.New(rl)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			return errors.New(rl)
		}
	}
	return fmt.Errorf("github answered %s", resp.Status)
}

type downloader struct {
	base, tmp string
	client    *http.Client
	allow     func(*url.URL) bool
}

func newDownloader(base string, allow func(*url.URL) bool, tmp string) *downloader {
	return &downloader{base: base, allow: allow, tmp: tmp, client: newClient(allow, downloadLimit)}
}

type progressWriter struct {
	dst                      io.Writer
	total, written, reported int64
	onProgress               func(downloaded, total int64)
}

func (w *progressWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if w.written += int64(n); w.written-w.reported >= 64<<10 {
		w.reported = w.written
		w.onProgress(w.written, w.total)
	}
	return n, err
}

func (d *downloader) fetch(ctx context.Context, tag, name, dst string, maxBytes int64, onProgress func(int64, int64)) (string, error) {
	u, err := url.Parse(d.base + "/v" + tag + "/" + name)
	if err != nil || !d.allow(u) {
		return "", fmt.Errorf("refusing to download %s from %s", name, d.base)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Yozora")
	resp, err := d.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: github answered %s", name, resp.Status)
	}
	if resp.ContentLength > maxBytes {
		return "", fmt.Errorf("download %s: larger than the %d MB limit", name, maxBytes>>20)
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	writer, total := io.MultiWriter(f, h), max(0, resp.ContentLength)
	if onProgress != nil {
		writer = &progressWriter{dst: writer, total: total, onProgress: onProgress}
	}
	n, err := io.Copy(writer, io.LimitReader(resp.Body, maxBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("download %s: %w", name, err)
	}
	if n > maxBytes {
		return "", fmt.Errorf("download %s: larger than the %d MB limit", name, maxBytes>>20)
	}
	if onProgress != nil {
		onProgress(n, total)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (d *downloader) get(ctx context.Context, tag string, stage func(string), onProgress func(int64, int64)) (dir, installer, sum string, sums map[string]string, err error) {
	parent := d.tmp
	if parent == "" {
		parent = os.TempDir()
	}
	if entries, err := os.ReadDir(parent); err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), tempPrefix) {
				if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > staleAfter {
					_ = os.RemoveAll(filepath.Join(parent, e.Name()))
				}
			}
		}
	}
	dir, err = os.MkdirTemp(d.tmp, tempPrefix)
	if err != nil {
		return "", "", "", nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	stage(PhaseDownloading)
	installer = filepath.Join(dir, installerName)
	if sum, err = d.fetch(ctx, tag, installerName, installer, maxInstaller, onProgress); err != nil {
		return "", "", "", nil, err
	}
	sumsPath := filepath.Join(dir, sumsName)
	if _, err = d.fetch(ctx, tag, sumsName, sumsPath, maxSums, nil); err != nil {
		return "", "", "", nil, err
	}
	b, err := os.ReadFile(sumsPath)
	if err != nil {
		return "", "", "", nil, err
	}
	return dir, installer, sum, ParseSums(b), nil
}

func launch(path string, args []string) error {
	cmd := exec.Command(path, args...)
	cmd.Dir = filepath.Dir(path)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func randInt63n(n int64) int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil || n <= 0 {
		return 0
	}
	return int64(binary.LittleEndian.Uint64(b[:])>>1) % n
}

func selfSignature() Signature {
	if exe, err := os.Executable(); err == nil {
		return FileSignature(exe)
	}
	return Signature{}
}

type Service struct {
	version, statePath string
	enabled            func() bool
	fetch              func(context.Context) (string, error)
	launch             func(string, []string) error
	selfSig            func() Signature
	fileSig            func(string) Signature
	dl                 *downloader
	jitter             func() time.Duration
	wake               chan struct{}
	selfOnce           sync.Once
	self               Signature
	mu                 sync.Mutex
	st                 State
	phase, err         string
	dlBytes, dlTotal   int64
	attempt            uint64
	since              time.Time
	checking           bool
}

func New(version, statePath string, enabled func() bool) *Service {
	client := newClient(DefaultAllowURL, checkTimeout)
	return &Service{
		version: version, statePath: statePath, enabled: enabled, launch: launch,
		selfSig: selfSignature, fileSig: FileSignature,
		dl: newDownloader(downloadBase, DefaultAllowURL, ""), phase: PhaseIdle, wake: make(chan struct{}, 1),
		st:     loadState(statePath),
		fetch:  func(ctx context.Context) (string, error) { return fetchLatest(ctx, client, latestURL, version) },
		jitter: func() time.Duration { return time.Duration(randInt63n(int64(MaxJitter))) },
	}
}

func (s *Service) Active() bool { _, ok := ParseVersion(s.version); return ok }
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Service) state() State { s.mu.Lock(); defer s.mu.Unlock(); return s.st }

func (s *Service) Run(ctx context.Context) {
	if !s.Active() {
		return
	}
	timer := time.NewTimer(NextDelay(s.state(), time.Now(), s.jitter()))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.wake:
			timer.Reset(NextDelay(s.state(), time.Now(), s.jitter()))
			continue
		}
		d := Interval
		if s.enabled() {
			_ = s.CheckNow(ctx)
			d = NextDelay(s.state(), time.Now(), s.jitter())
		}
		timer.Reset(d)
	}
}

func (s *Service) CheckNow(ctx context.Context) error {
	if !s.Active() || !s.enabled() {
		return ErrCheckDisabled
	}
	s.mu.Lock()
	if s.checking || (s.phase != PhaseIdle && s.phase != PhaseError && !(s.phase == PhaseInstalling && time.Since(s.since) > installGrace)) {
		s.mu.Unlock()
		return ErrBusy
	}
	s.checking = true
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	now := time.Now()
	latest, err := s.fetch(ctx)
	s.mu.Lock()
	s.checking, s.st.AttemptAt = false, now
	if err == nil {
		s.st.CheckedAt, s.st.Latest = now, latest
		s.dismissErrorLocked()
	}
	if serr := saveState(s.statePath, s.st); serr != nil {
		log.Printf("update: remember check: %v", serr)
	}
	s.mu.Unlock()
	s.Wake()
	if err != nil {
		log.Printf("update: check failed: %v", err)
	}
	return err
}

func (s *Service) Available() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.availableLocked()
}
func (s *Service) availableLocked() (string, bool) {
	if s.st.Latest != "" && Newer(s.version, s.st.Latest) {
		return s.st.Latest, true
	}
	return "", false
}

func (s *Service) Status() Status {
	active := s.Active()
	st := Status{Version: s.version, Verification: Mode(s.selfSignature()), CheckEnabled: active && s.enabled(), DevBuild: !active}
	s.mu.Lock()
	defer s.mu.Unlock()
	if latest, ok := s.availableLocked(); ok {
		st.Available, st.Latest, st.URL = true, latest, ReleaseURL(latest)
	}
	st.Install = InstallStatus{State: s.phase, Error: s.err, Attempt: s.attempt}
	if s.phase == PhaseDownloading {
		st.Install.DownloadedBytes, st.Install.TotalBytes = s.dlBytes, s.dlTotal
	}
	st.Checking = s.checking
	if checkedAt := s.st.CheckedAt; !checkedAt.IsZero() {
		st.CheckedAt = &checkedAt
	}
	if s.phase == PhaseInstalling && time.Since(s.since) > installGrace {
		s.phase, st.Install.State = PhaseIdle, PhaseIdle
	}
	return st
}

func (s *Service) selfSignature() Signature {
	s.selfOnce.Do(func() { s.self = s.selfSig() })
	return s.self
}
func (s *Service) setPhase(phase, msg string) {
	s.mu.Lock()
	s.phase, s.err = phase, msg
	if phase != PhaseDownloading {
		s.dlBytes, s.dlTotal = 0, 0
	}
	s.mu.Unlock()
}

func (s *Service) DismissError() { s.DismissErrorAttempt(0) }
func (s *Service) DismissErrorAttempt(attempt uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != PhaseError {
		return true
	}
	if attempt != 0 && attempt != s.attempt {
		return false
	}
	s.dismissErrorLocked()
	return true
}

func (s *Service) dismissErrorLocked() {
	if s.phase == PhaseError {
		s.phase, s.err, s.dlBytes, s.dlTotal = PhaseIdle, "", 0, 0
	}
}

func (s *Service) begin() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checking {
		return "", ErrBusy
	}
	latest, ok := s.availableLocked()
	if !ok {
		return "", ErrNoUpdate
	}
	if s.phase == PhaseInstalling && time.Since(s.since) > installGrace {
		s.phase = PhaseIdle
	}
	if s.phase != PhaseIdle && s.phase != PhaseError {
		return "", ErrBusy
	}
	s.attempt++
	s.phase, s.err, s.dlBytes, s.dlTotal = PhaseDownloading, "", 0, 0
	return latest, nil
}

func (s *Service) StartInstall() error {
	latest, err := s.begin()
	if err != nil {
		return err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
		defer cancel()
		_ = s.run(ctx, latest)
	}()
	return nil
}

func (s *Service) Install(ctx context.Context) error {
	latest, err := s.begin()
	if err != nil {
		return err
	}
	return s.run(ctx, latest)
}

func (s *Service) run(ctx context.Context, latest string) (err error) {
	defer func() {
		if err != nil {
			log.Printf("update: install %s: %v", latest, err)
			s.setPhase(PhaseError, err.Error())
		}
	}()
	dir, installer, sum, sums, err := s.dl.get(ctx, latest, func(p string) { s.setPhase(p, "") }, func(dl, tot int64) {
		s.mu.Lock()
		s.dlBytes, s.dlTotal = dl, tot
		s.mu.Unlock()
	})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	s.setPhase(PhaseVerifying, "")
	if err = VerifyChecksum(sums, installerName, sum); err != nil {
		return err
	}
	if err = CheckSignature(s.selfSignature(), s.fileSig(installer)); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.phase, s.err, s.since = PhaseInstalling, "", time.Now()
	s.mu.Unlock()
	if err = s.launch(installer, InstallerArgs); err != nil {
		return err
	}
	log.Printf("update: installer for %s started", latest)
	return nil
}
