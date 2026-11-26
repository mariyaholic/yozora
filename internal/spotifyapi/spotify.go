//go:build windows

package spotifyapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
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
)

type Provider struct {
	ClientID  string
	Market    string
	PollEvery time.Duration

	Out chan player.Track

	http       *http.Client
	access     string
	accessExp  time.Time
	errMu      sync.RWMutex
	lastErr    string
	retryUntil time.Time
}

func New(clientID string, poll time.Duration) *Provider {
	return &Provider{
		ClientID:  clientID,
		PollEvery: poll,
		Out:       make(chan player.Track, 1),
		http:      &http.Client{Timeout: 10 * time.Second},
	}
}

func HasRefreshToken() bool {
	_, err := credman.Get(credKey)
	return err == nil
}

func StoreRefreshToken(tok string) error { return credman.Set(credKey, tok) }

// ClearRefreshToken treats a missing credential as already deleted, while
// preserving other Windows Credential Manager failures for the caller.
func ClearRefreshToken() error { return clearRefreshToken(credman.Delete) }

func clearRefreshToken(deleteCredential func(string) error) error {
	err := deleteCredential(credKey)
	const errorNotFound syscall.Errno = 1168 // ERROR_NOT_FOUND
	if errors.Is(err, errorNotFound) {
		return nil
	}
	return err
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

func (p *Provider) Token() (string, error) {
	if p.access != "" && time.Now().Before(p.accessExp) {
		return p.access, nil
	}
	refresh, err := credman.Get(credKey)
	if err != nil || refresh == "" {
		return "", errors.New("spotify: no refresh token stored (run setup)")
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refresh)
	if p.ClientID != "" {
		form.Set("client_id", p.ClientID)
	}
	req, _ := http.NewRequest(http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("spotify: token refresh: status %d", resp.StatusCode)
	}
	var tr tokenResp
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return "", err
	}
	// PKCE clients get a rotated refresh token; the old one may stop working, so keep the new one.
	if tr.RefreshToken != "" && tr.RefreshToken != refresh {
		if err := StoreRefreshToken(tr.RefreshToken); err != nil {
			log.Printf("spotify: could not store the rotated refresh token: %v", err)
		}
	}
	p.access = tr.AccessToken
	p.accessExp = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second / 2)
	return p.access, nil
}

type apiImage struct {
	URL string `json:"url"`
}

type npResp struct {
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

func (p *Provider) Poll() (*player.Track, error) {
	tok, err := p.Token()
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("additional_types", "track,episode")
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
	var np npResp
	if err := json.NewDecoder(resp.Body).Decode(&np); err != nil {
		return nil, err
	}
	if np.Item == nil || strings.TrimSpace(np.Item.Name) == "" {
		return nil, nil
	}
	album := np.Item.Album.Name
	if album == "" {
		album = np.Item.Show.Name
	}
	artURL := firstImage(np.Item.Album.Images)
	if artURL == "" {
		artURL = firstImage(np.Item.Images)
	}
	if artURL == "" {
		artURL = firstImage(np.Item.Show.Images)
	}
	t := &player.Track{
		Source:      "spotifyapi",
		AppID:       "api.spotify.com",
		Player:      "Spotify",
		Title:       np.Item.Name,
		Album:       album,
		Playing:     np.IsPlaying,
		PositionSec: float64(np.ProgressMS) / 1000,
		DurationSec: float64(np.Item.DurationMS) / 1000,
		LastUpdated: time.Now(),
		ArtURL:      artURL,
	}
	if len(np.Item.Artists) > 0 {
		t.Artist = np.Item.Artists[0].Name
	} else if np.Item.Show.Name != "" {
		t.Artist = np.Item.Show.Name
	}
	if u, ok := np.Item.ExternalUrls["spotify"]; ok {
		t.ListenURL = u
	}
	return t, nil
}

func retryDelay(header string, now time.Time) time.Duration {
	const minDelay, maxDelay = 5 * time.Second, 15 * time.Minute
	header = strings.TrimSpace(header)
	if header != "" && !strings.ContainsFunc(header, func(r rune) bool { return r < '0' || r > '9' }) {
		// ParseUint returns the largest uint64 when the delta overflows.
		seconds, _ := strconv.ParseUint(header, 10, 64)
		seconds = min(max(seconds, uint64(minDelay/time.Second)), uint64(maxDelay/time.Second))
		return time.Duration(seconds) * time.Second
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

func firstImage(imgs []apiImage) string {
	for _, im := range imgs {
		if im.URL != "" {
			return im.URL
		}
	}
	return ""
}

// publishLatest replaces a stale queued snapshot instead of blocking the
// poller or allowing an older track to win after the consumer catches up.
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

func (p *Provider) RunLoop(stop <-chan struct{}) {
	p.runLoop(stop, p.Poll)
}

func (p *Provider) runLoop(stop <-chan struct{}, poll func() (*player.Track, error)) {
	ticker := time.NewTicker(p.PollEvery)
	defer ticker.Stop()
	for {
		if until := p.RetryAfter(); until.After(time.Now()) {
			waitTimer := time.NewTimer(time.Until(until))
			select {
			case <-stop:
				waitTimer.Stop()
				return
			case <-waitTimer.C:
			}
			ticker.Reset(p.PollEvery)
		} else {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
		}
		// Check for shutdown again before starting a poll.
		select {
		case <-stop:
			return
		default:
		}
		t, err := poll()
		// The HTTP request has its own timeout. Discard a result that arrives
		// after shutdown rather than publishing it into the next lifecycle.
		select {
		case <-stop:
			return
		default:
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
			// A successful no-content response means there is no active item now.
			t = &player.Track{Source: "spotifyapi", Player: "Spotify", LastUpdated: time.Now()}
		}
		publishLatest(p.Out, *t)
	}
}

func (p *Provider) Err() string {
	p.errMu.RLock()
	defer p.errMu.RUnlock()
	return p.lastErr
}

// RetryAfter returns the cooldown deadline from the latest rate-limited poll.
func (p *Provider) RetryAfter() time.Time {
	p.errMu.RLock()
	defer p.errMu.RUnlock()
	return p.retryUntil
}
