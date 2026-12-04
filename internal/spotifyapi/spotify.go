//go:build windows

package spotifyapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"uika-resonance/internal/credman"
	"uika-resonance/internal/player"
)

const (
	tokenURL      = "https://accounts.spotify.com/api/token"
	nowPlayingURL = "https://api.spotify.com/v1/me/player"
	credKey       = "spotify-refresh"
	PKCEFlowTTL   = 10 * time.Minute
)

var (
	clientIDPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	ErrNoPendingFlow  = errors.New("spotify: no authorization is waiting (start Connect again)")
	ErrFlowExpired    = errors.New("spotify: the authorization took too long (start Connect again)")
	ErrStateMismatch  = errors.New("spotify: authorization state does not match")
	ErrFlowSuperseded = errors.New("spotify: authorization was cancelled or replaced")
)

func ValidClientID(id string) bool       { return clientIDPattern.MatchString(id) }
func HasRefreshToken() bool              { _, err := credman.Get(credKey); return err == nil }
func StoreRefreshToken(tok string) error { return credman.Set(credKey, tok) }
func ClearRefreshToken() error           { return clearRefreshToken(credman.Delete) }

func clearRefreshToken(del func(string) error) error {
	if err := del(credKey); !errors.Is(err, syscall.Errno(1168)) {
		return err
	}
	return nil
}

type tokenReply struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

func postTokenForm(client *http.Client, endpoint string, form url.Values, label string) (tokenReply, error) {
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenReply{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return tokenReply{}, fmt.Errorf("spotify: %s: %w", label, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return tokenReply{}, fmt.Errorf("spotify: %s: status %d", label, resp.StatusCode)
	}
	var tr tokenReply
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&tr) != nil {
		return tokenReply{}, fmt.Errorf("spotify: %s: unreadable response", label)
	}
	return tr, nil
}

type Provider struct {
	ClientID, Market string
	PollEvery        time.Duration
	Out              chan player.Track
	http             *http.Client
	access           string
	accessExp        time.Time
	errMu            sync.RWMutex
	lastErr          string
	retryUntil       time.Time
}

func New(clientID string, poll time.Duration) *Provider {
	return &Provider{ClientID: clientID, PollEvery: poll, Out: make(chan player.Track, 1), http: &http.Client{Timeout: 10 * time.Second}}
}

func (p *Provider) Token() (string, error) {
	if p.access != "" && time.Now().Before(p.accessExp) {
		return p.access, nil
	}
	refresh, err := credman.Get(credKey)
	if err != nil || refresh == "" {
		return "", errors.New("spotify: no refresh token stored (run setup)")
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	if p.ClientID != "" {
		form.Set("client_id", p.ClientID)
	}
	tr, err := postTokenForm(p.http, tokenURL, form, "token refresh")
	if err != nil {
		return "", err
	}
	if tr.RefreshToken != "" && tr.RefreshToken != refresh {
		if err := StoreRefreshToken(tr.RefreshToken); err != nil {
			log.Printf("spotify: could not store the rotated refresh token: %v", err)
		}
	}
	p.access, p.accessExp = tr.AccessToken, time.Now().Add(time.Duration(tr.ExpiresIn)*time.Second/2)
	return p.access, nil
}

type apiImage struct {
	URL string `json:"url"`
}

func (p *Provider) Poll() (*player.Track, error) {
	tok, err := p.Token()
	if err != nil {
		return nil, err
	}
	q := url.Values{"additional_types": {"track,episode"}}
	if p.Market != "" && p.Market != "from_token" {
		q.Set("market", p.Market)
	}
	req, _ := http.NewRequest(http.MethodGet, nowPlayingURL+"?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		now := time.Now()
		delay := retryDelay(resp.Header.Get("Retry-After"), now)
		p.errMu.Lock()
		p.retryUntil = now.Add(delay)
		p.errMu.Unlock()
		return nil, fmt.Errorf("spotify: rate limited (retry in %ds)", int(math.Ceil(delay.Seconds())))
	}
	p.errMu.Lock()
	p.retryUntil = time.Time{}
	p.errMu.Unlock()
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
	case http.StatusUnauthorized:
		p.access = ""
		return nil, errors.New("spotify: unauthorized")
	default:
		return nil, fmt.Errorf("spotify: now-playing: status %d", resp.StatusCode)
	}
	var np struct {
		IsPlaying  bool  `json:"is_playing"`
		ProgressMS int64 `json:"progress_ms"`
		Item       *struct {
			Name    string `json:"name"`
			Artists []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				Name   string     `json:"name"`
				Images []apiImage `json:"images"`
			} `json:"album"`
			Images []apiImage `json:"images"`
			Show   struct {
				Name   string     `json:"name"`
				Images []apiImage `json:"images"`
			} `json:"show"`
			DurationMS   int64             `json:"duration_ms"`
			ExternalUrls map[string]string `json:"external_urls"`
		} `json:"item"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&np); err != nil {
		return nil, err
	}
	if np.Item == nil || strings.TrimSpace(np.Item.Name) == "" {
		return nil, nil
	}
	item := np.Item
	album, artist := item.Album.Name, item.Show.Name
	if album == "" {
		album = item.Show.Name
	}
	if len(item.Artists) > 0 {
		artist = item.Artists[0].Name
	}
	return &player.Track{
		Source: "spotifyapi", AppID: "api.spotify.com", Player: "Spotify",
		Title: item.Name, Artist: artist, Album: album, Playing: np.IsPlaying,
		PositionSec: float64(np.ProgressMS) / 1000, DurationSec: float64(item.DurationMS) / 1000,
		LastUpdated: time.Now(), ArtURL: firstImage(item.Album.Images, item.Images, item.Show.Images),
		ListenURL: item.ExternalUrls["spotify"],
	}, nil
}

func retryDelay(header string, now time.Time) time.Duration {
	const minDelay, maxDelay = 5 * time.Second, 15 * time.Minute
	header = strings.TrimSpace(header)
	if header != "" && !strings.ContainsFunc(header, func(r rune) bool { return r < '0' || r > '9' }) {
		seconds, _ := strconv.ParseUint(header, 10, 64)
		return time.Duration(min(max(seconds, uint64(minDelay/time.Second)), uint64(maxDelay/time.Second))) * time.Second
	}
	until, err := http.ParseTime(header)
	if err != nil {
		until, err = time.Parse(time.RFC1123, header)
	}
	if err == nil {
		return min(max(until.Sub(now), minDelay), maxDelay)
	}
	return 30 * time.Second
}

func firstImage(groups ...[]apiImage) string {
	for _, imgs := range groups {
		for _, im := range imgs {
			if im.URL != "" {
				return im.URL
			}
		}
	}
	return ""
}

func publishLatest(out chan player.Track, track player.Track) {
	select {
	case out <- track:
		return
	default:
	}
	select {
	case <-out:
	default:
	}
	select {
	case out <- track:
	default:
	}
}

func (p *Provider) RunLoop(stop <-chan struct{}) { p.runLoop(stop, p.Poll) }

func (p *Provider) runLoop(stop <-chan struct{}, poll func() (*player.Track, error)) {
	ticker := time.NewTicker(p.PollEvery)
	defer ticker.Stop()
	stopped := func() bool {
		select {
		case <-stop:
			return true
		default:
			return false
		}
	}
	for {
		if until := p.RetryAfter(); until.After(time.Now()) {
			wt := time.NewTimer(time.Until(until))
			select {
			case <-stop:
				wt.Stop()
				return
			case <-wt.C:
			}
			ticker.Reset(p.PollEvery)
		} else {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
		if stopped() {
			return
		}
		t, err := poll()
		if stopped() {
			return
		}
		p.errMu.Lock()
		if err != nil {
			p.lastErr = err.Error()
		} else {
			p.lastErr = ""
		}
		p.errMu.Unlock()
		if err != nil {
			if !strings.Contains(err.Error(), "no refresh token") {
				log.Printf("spotify: %v", err)
			}
			continue
		}
		if t == nil {
			t = &player.Track{Source: "spotifyapi", Player: "Spotify", LastUpdated: time.Now()}
		}
		publishLatest(p.Out, *t)
	}
}

func (p *Provider) Err() string { p.errMu.RLock(); defer p.errMu.RUnlock(); return p.lastErr }
func (p *Provider) RetryAfter() time.Time {
	p.errMu.RLock()
	defer p.errMu.RUnlock()
	return p.retryUntil
}

type pkceFlow struct {
	clientID, verifier, redirect, state string
	expires                             time.Time
}

type Link struct {
	TokenURL   string
	HTTP       *http.Client
	Now        func() time.Time
	Store      func(string) error
	mu         sync.Mutex
	pending    *pkceFlow
	lastErr    string
	generation uint64
	flowState  string
}

type LinkStatus struct {
	Waiting bool   `json:"waiting"`
	Error   string `json:"error,omitempty"`
}

func (l *Link) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func randomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (l *Link) Begin(clientID, redirect string) (string, error) {
	if !ValidClientID(clientID) {
		return "", errors.New("spotify: client ID must be 32 hexadecimal characters")
	}
	if u, err := url.Parse(redirect); err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		return "", errors.New("spotify: redirect must be a 127.0.0.1 loopback URL")
	}
	verifier, err := randomURLToken(64)
	if err != nil {
		return "", fmt.Errorf("spotify: generate verifier: %w", err)
	}
	state, err := randomURLToken(32)
	if err != nil {
		return "", fmt.Errorf("spotify: generate state: %w", err)
	}
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id": {clientID}, "response_type": {"code"}, "redirect_uri": {redirect},
		"scope": {"user-read-currently-playing user-read-playback-state"}, "state": {state},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
	}
	l.mu.Lock()
	l.generation++
	l.flowState, l.lastErr, l.pending = state, "", &pkceFlow{clientID, verifier, redirect, state, l.now().Add(PKCEFlowTTL)}
	l.mu.Unlock()
	return "https://accounts.spotify.com/authorize?" + q.Encode(), nil
}

func (l *Link) Cancel() { _ = l.CancelWith(nil) }

func (l *Link) CancelWith(disconnect func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.pending, l.flowState, l.lastErr = nil, "", ""
	if disconnect != nil {
		return disconnect()
	}
	return nil
}

func (l *Link) CancelState(state string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(l.flowState)) != 1 {
		return
	}
	l.generation++
	l.pending, l.flowState, l.lastErr = nil, "", ""
}

func (l *Link) Status() LinkStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending != nil && !l.now().Before(l.pending.expires) {
		l.pending, l.flowState, l.lastErr = nil, "", ErrFlowExpired.Error()
	}
	return LinkStatus{Waiting: l.pending != nil, Error: l.lastErr}
}

func (l *Link) Complete(state, code, denied string) (string, error) {
	return l.CompleteWithPhases(state, code, denied, nil, nil)
}
func (l *Link) CompleteWith(state, code, denied string, commit func(string) error) (string, error) {
	return l.CompleteWithPhases(state, code, denied, nil, commit)
}

func (l *Link) CompleteWithPhases(state, code, denied string, beforeStore func() error, commit func(string) error) (string, error) {
	l.mu.Lock()
	flow := l.pending
	if flow == nil {
		l.mu.Unlock()
		return "", ErrNoPendingFlow
	}
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(flow.state)) != 1 {
		l.mu.Unlock()
		return "", ErrStateMismatch
	}
	l.pending = nil
	generation := l.generation
	l.mu.Unlock()

	refresh, err := l.redeem(flow, code, denied)
	l.mu.Lock()
	defer l.mu.Unlock()
	if generation != l.generation {
		return "", ErrFlowSuperseded
	}
	l.flowState = ""
	if err == nil && beforeStore != nil {
		err = beforeStore()
	}
	if err == nil {
		store := l.Store
		if store == nil {
			store = StoreRefreshToken
		}
		if err = store(refresh); err != nil {
			err = fmt.Errorf("spotify: store token: %w", err)
		} else if commit != nil {
			err = commit(flow.clientID)
		}
	}
	if err != nil {
		l.lastErr = err.Error()
		return "", err
	}
	l.lastErr = ""
	return flow.clientID, nil
}

func (l *Link) redeem(flow *pkceFlow, code, denied string) (string, error) {
	if !l.now().Before(flow.expires) {
		return "", ErrFlowExpired
	}
	if denied != "" {
		if len(denied) > 64 || strings.Trim(denied, "abcdefghijklmnopqrstuvwxyz_") != "" {
			denied = "unknown"
		}
		return "", errors.New("spotify: authorization was not granted (" + denied + ")")
	}
	if code == "" {
		return "", errors.New("spotify: callback carried no authorization code")
	}
	endpoint, client := l.TokenURL, l.HTTP
	if endpoint == "" {
		endpoint = tokenURL
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	tr, err := postTokenForm(client, endpoint, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {flow.redirect},
		"client_id": {flow.clientID}, "code_verifier": {flow.verifier},
	}, "token exchange")
	if err != nil {
		return "", err
	}
	if tr.RefreshToken == "" {
		return "", errors.New("spotify: no refresh token in exchange response")
	}
	return tr.RefreshToken, nil
}

type Manager struct {
	out        chan player.Track
	opMu, mu   sync.Mutex
	provider   *Provider
	stop, done chan struct{}
	newLoop    func(*Provider, <-chan struct{})
}

func NewManager() *Manager                  { return &Manager{out: make(chan player.Track, 1)} }
func (m *Manager) Out() <-chan player.Track { return m.out }
func (m *Manager) Running() bool            { m.mu.Lock(); defer m.mu.Unlock(); return m.provider != nil }

func (m *Manager) Start(clientID, market string, every time.Duration) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopLocked()
	p := New(clientID, every)
	p.Market, p.Out = market, m.out
	stop, done, run := make(chan struct{}), make(chan struct{}), m.newLoop
	if run == nil {
		run = func(p *Provider, stop <-chan struct{}) { p.RunLoop(stop) }
	}
	m.mu.Lock()
	m.provider, m.stop, m.done = p, stop, done
	m.mu.Unlock()
	go func() { defer close(done); run(p, stop) }()
}

func (m *Manager) Stop() { m.opMu.Lock(); defer m.opMu.Unlock(); m.stopLocked() }

func (m *Manager) stopLocked() {
	m.mu.Lock()
	stop, done := m.stop, m.done
	m.provider, m.stop, m.done = nil, nil, nil
	m.mu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
	publishLatest(m.out, player.Track{Source: "spotifyapi", Player: "Spotify", LastUpdated: time.Now()})
}

func (m *Manager) getProvider() *Provider { m.mu.Lock(); defer m.mu.Unlock(); return m.provider }
func (m *Manager) Err() string {
	if p := m.getProvider(); p != nil {
		return p.Err()
	}
	return ""
}
func (m *Manager) RetryAfter() time.Time {
	if p := m.getProvider(); p != nil {
		return p.RetryAfter()
	}
	return time.Time{}
}
