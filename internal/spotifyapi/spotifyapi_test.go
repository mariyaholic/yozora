//go:build windows

package spotifyapi

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"uika-resonance/internal/player"
)

const (
	testClientID = "0123456789abcdef0123456789abcdef"
	testRedirect = "http://127.0.0.1:50123/spotify/callback"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fakeTokenEndpoint struct {
	mu    sync.Mutex
	forms []url.Values
	reply string
	code  int
}

func (f *fakeTokenEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.forms = append(f.forms, r.PostForm)
	reply, code := f.reply, f.code
	f.mu.Unlock()
	if _, _, basic := r.BasicAuth(); basic {
		http.Error(w, "no secret allowed", http.StatusBadRequest)
		return
	}
	if code == 0 {
		code = http.StatusOK
	}
	w.WriteHeader(code)
	_, _ = w.Write([]byte(reply))
}

func newTestLink(t *testing.T, ep *fakeTokenEndpoint) (*Link, *[]string, *time.Time) {
	t.Helper()
	srv := httptest.NewServer(ep)
	t.Cleanup(srv.Close)
	stored, now := []string{}, time.Unix(1_760_000_000, 0)
	return &Link{TokenURL: srv.URL, HTTP: srv.Client(), Now: func() time.Time { return now }, Store: func(tok string) error { stored = append(stored, tok); return nil }}, &stored, &now
}

func authorizeQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "accounts.spotify.com" || u.Path != "/authorize" {
		t.Fatalf("bad authorize URL: %s (%v)", raw, err)
	}
	return u.Query()
}

func TestPKCEFlowValidationSupersededAndManager(t *testing.T) {
	ep := &fakeTokenEndpoint{reply: `{"access_token":"a","refresh_token":"refresh-secret","expires_in":3600}`}
	link, stored, now := newTestLink(t, ep)
	raw, err := link.Begin(testClientID, testRedirect)
	if err != nil {
		t.Fatal(err)
	}
	q := authorizeQuery(t, raw)
	for _, forged := range []string{"", "forged", q.Get("state") + "x"} {
		if _, err := link.Complete(forged, "code", ""); !errors.Is(err, ErrStateMismatch) {
			t.Fatalf("forged state %q -> %v", forged, err)
		}
	}
	if cid, err := link.Complete(q.Get("state"), "code", ""); err != nil || cid != testClientID || len(*stored) != 1 || (*stored)[0] != "refresh-secret" {
		t.Fatalf("complete failed: %q %v %v", cid, err, *stored)
	}
	sum := sha256.Sum256([]byte(ep.forms[0].Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") {
		t.Fatal("S256 challenge mismatch")
	}
	if _, err := link.Complete(q.Get("state"), "code", ""); !errors.Is(err, ErrNoPendingFlow) {
		t.Fatalf("replay err = %v", err)
	}
	raw2, _ := link.Begin(testClientID, testRedirect)
	*now = now.Add(PKCEFlowTTL)
	if _, err := link.Complete(authorizeQuery(t, raw2).Get("state"), "code", ""); !errors.Is(err, ErrFlowExpired) {
		t.Fatalf("expected expired, got %v", err)
	}
	raw3, _ := link.Begin(testClientID, testRedirect)
	if _, err := link.Complete(authorizeQuery(t, raw3).Get("state"), "", "<script>"); err == nil || strings.Contains(err.Error(), "<") {
		t.Fatalf("hostile error: %v", err)
	}
	for _, bad := range []string{"", "short", strings.ToUpper(testClientID)} {
		if _, err := link.Begin(bad, testRedirect); err == nil {
			t.Errorf("accepted bad client id %q", bad)
		}
	}
	for _, badRed := range []string{"", "https://127.0.0.1:1/cb", "http://localhost:1/cb", "http://evil.test:1/cb"} {
		if _, err := link.Begin(testClientID, badRed); err == nil {
			t.Errorf("accepted bad redirect %q", badRed)
		}
	}
	for _, tc := range []struct {
		code  int
		reply string
	}{{400, `{"error":"invalid_grant","refresh_token":"leak"}`}, {200, `{"access_token":"access-secret"}`}, {200, `not json`}} {
		l, st, _ := newTestLink(t, &fakeTokenEndpoint{code: tc.code, reply: tc.reply})
		r, _ := l.Begin(testClientID, testRedirect)
		if _, e := l.Complete(authorizeQuery(t, r).Get("state"), "the-code", ""); e == nil || len(*st) != 0 || strings.Contains(e.Error(), "leak") || strings.Contains(e.Error(), "access-secret") {
			t.Fatalf("bad failure handling: %v %v", e, *st)
		}
	}

	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"refresh_token":"old"}`))
	}))
	defer srv.Close()
	gotStored := false
	lSup := &Link{TokenURL: srv.URL, HTTP: srv.Client(), Store: func(string) error { gotStored = true; return nil }}
	rawS, _ := lSup.Begin(testClientID, testRedirect)
	done := make(chan error, 1)
	go func() {
		_, err := lSup.CompleteWith(authorizeQuery(t, rawS).Get("state"), "code", "", func(string) error { return nil })
		done <- err
	}()
	<-entered
	lSup.Cancel()
	close(release)
	if err := <-done; !errors.Is(err, ErrFlowSuperseded) || gotStored {
		t.Fatalf("superseded err=%v stored=%v", err, gotStored)
	}
	l2, st2, _ := newTestLink(t, &fakeTokenEndpoint{reply: `{"refresh_token":"new"}`})
	r2, _ := l2.Begin(testClientID, testRedirect)
	stopErr := errors.New("stop failed")
	if _, err := l2.CompleteWithPhases(authorizeQuery(t, r2).Get("state"), "code", "", func() error { return stopErr }, func(string) error { return nil }); !errors.Is(err, stopErr) || len(*st2) != 0 {
		t.Fatalf("pre-store err=%v stored=%v", err, *st2)
	}

	m, started := NewManager(), make(chan *Provider, 4)
	m.newLoop = func(p *Provider, stop <-chan struct{}) { started <- p; <-stop }
	m.Start(testClientID, "from_token", time.Minute)
	<-started
	m.out <- player.Track{Source: "spotifyapi", Title: "Song"}
	m.Start("ffffffffffffffffffffffffffffffff", "SE", time.Minute)
	if p := <-started; p.ClientID != "ffffffffffffffffffffffffffffffff" || (<-m.Out()).Title != "" {
		t.Fatal("restart failed")
	}
	m.Stop()
	if m.Running() || (<-m.Out()).Title != "" {
		t.Fatal("stop failed")
	}
	other := syscall.Errno(5)
	for _, tc := range []struct{ err, want error }{{nil, nil}, {fmt.Errorf("%w", syscall.Errno(1168)), nil}, {fmt.Errorf("%w", other), other}} {
		if got := clearRefreshToken(func(string) error { return tc.err }); (tc.want == nil && got != nil) || (tc.want != nil && !errors.Is(got, tc.want)) {
			t.Fatalf("clearRefreshToken(%v) = %v", tc.err, got)
		}
	}
}

func TestPollEpisodesRetryAfterAndCooldown(t *testing.T) {
	p := New("cid", time.Second)
	p.access, p.accessExp = "tok", time.Now().Add(time.Hour)
	p.http = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("additional_types") != "track,episode" {
			t.Fatal("missing additional_types")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"is_playing":true,"item":{"name":"Ep","show":{"name":"Show","images":[{"url":"https://i.scdn.co/s"}]},"duration_ms":60000,"external_urls":{"spotify":"https://open.spotify.com/episode/1"}}}`))}, nil
	})}
	if tr, err := p.Poll(); err != nil || tr.Title != "Ep" || tr.Artist != "Show" || tr.ArtURL != "https://i.scdn.co/s" {
		t.Fatalf("episode poll = %+v, err=%v", tr, err)
	}
	for _, tc := range []struct {
		name, header string
		offset, want time.Duration
	}{{"delta", "42", 0, 42 * time.Second}, {"date", http.TimeFormat, time.Minute, 59*time.Second + 750*time.Millisecond}, {"small", "1", 0, 5 * time.Second}, {"large", "3600", 0, 15 * time.Minute}, {"invalid", "tomorrow", 0, 30 * time.Second}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(250 * time.Millisecond)
				now, hdr := time.Now(), tc.header
				if tc.offset != 0 {
					hdr = now.Truncate(time.Second).Add(tc.offset).UTC().Format(tc.header)
				}
				prov := New("cid", time.Second)
				prov.access, prov.accessExp = "tok", now.Add(time.Hour)
				prov.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {hdr}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
				})}
				if _, err := prov.Poll(); err == nil || !prov.RetryAfter().Equal(now.Add(tc.want)) {
					t.Fatalf("RetryAfter=%v want=%v err=%v", prov.RetryAfter(), now.Add(tc.want), err)
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		prov := New("cid", time.Second)
		prov.access, prov.accessExp = "tok", time.Now().Add(time.Hour)
		prov.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"5"}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
			return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})}
		stop, done := make(chan struct{}), make(chan struct{})
		go func() { defer close(done); prov.RunLoop(stop) }()
		synctest.Wait()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("polled during cooldown: %d", calls.Load())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if calls.Load() != 2 || !prov.RetryAfter().IsZero() {
			t.Fatalf("did not poll at cooldown deadline: calls=%d", calls.Load())
		}
		close(stop)
		<-done
	})
}
