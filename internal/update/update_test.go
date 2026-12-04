package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type handlerTransport func(*http.Request) (*http.Response, error)

func (f handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fnTransport(h http.HandlerFunc) http.RoundTripper {
	return handlerTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		h(w, r)
		return w.Result(), nil
	})
}
func newTestService(t *testing.T, version string, enabled bool) (*Service, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	s := New(version, filepath.Join(t.TempDir(), "update.json"), func() bool { return enabled })
	s.jitter = func() time.Duration { return 0 }
	s.fetch = func(context.Context) (string, error) { calls.Add(1); return "0.1.9", nil }
	return s, &calls
}
func sumLine(content, name string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:]) + "  " + name + "\n"
}

func TestVersionDelayStateAndSchedule(t *testing.T) {
	for _, c := range []struct {
		cur, latest string
		want        bool
	}{{"0.1.9", "v0.1.10", true}, {"0.1.10", "v0.1.9", false}, {"0.1.5", "v0.2.0", true}, {"0.2.0", "v0.1.99", false}, {"dev", "v0.1.5", false}, {"0.1.5", "v0.1.5-rc1", false}} {
		if Newer(c.cur, c.latest) != c.want {
			t.Errorf("Newer(%q,%q) != %v", c.cur, c.latest, c.want)
		}
	}
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		st   State
		want time.Duration
	}{
		{State{}, StartupDelay}, {State{CheckedAt: now.Add(-time.Hour), AttemptAt: now.Add(-time.Hour)}, 23 * time.Hour},
		{State{CheckedAt: now.Add(-30 * time.Hour)}, StartupDelay}, {State{CheckedAt: now.Add(-2 * time.Hour), AttemptAt: now}, time.Hour},
		{State{CheckedAt: now.Add(100 * 24 * time.Hour)}, Interval},
	} {
		if got := NextDelay(c.st, now, 0); got != c.want {
			t.Errorf("NextDelay = %v, want %v", got, c.want)
		}
	}
	p := filepath.Join(t.TempDir(), "update.json")
	_ = os.WriteFile(p, []byte(`{"latest":"bad"`), 0o600)
	if st := loadState(p); st.Latest != "" {
		t.Fatalf("garbage state = %+v", st)
	}
	synctest.Test(t, func(t *testing.T) {
		s, calls := newTestService(t, "0.1.2", true)
		ctx, cancel := context.WithCancel(context.Background())
		go s.Run(ctx)
		time.Sleep(StartupDelay - time.Second)
		synctest.Wait()
		if calls.Load() != 0 {
			t.Fatal("checked early")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("calls = %d", calls.Load())
		}
		time.Sleep(time.Hour)
		_ = s.CheckNow(ctx)
		synctest.Wait()
		time.Sleep(Interval - time.Hour + time.Second)
		synctest.Wait()
		if calls.Load() != 2 {
			t.Fatalf("old timer fired: %d", calls.Load())
		}
		cancel()
		synctest.Wait()
		dev, devCalls := newTestService(t, "dev", true)
		dev.Run(context.Background())
		if devCalls.Load() != 0 || !dev.Status().DevBuild {
			t.Fatal("dev build ran check")
		}
		st, _ := newTestService(t, "0.1.2", true)
		st.fetch = func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }
		done := make(chan error, 1)
		go func() { done <- st.CheckNow(context.Background()) }()
		time.Sleep(checkTimeout + time.Second)
		synctest.Wait()
		if err := <-done; err != context.DeadlineExceeded || st.Status().Checking {
			t.Fatalf("timeout err=%v checking=%v", err, st.Status().Checking)
		}
	})
}

func TestRateLimitsDownloadGuardsAndInstallLifecycle(t *testing.T) {
	reset := time.Date(2026, 11, 26, 14, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		code                    int
		retry, remaining, reset string
		want                    string
	}{
		{403, "42", "0", strconv.FormatInt(reset.Unix(), 10), "github rate limit exceeded; retry after 42s"},
		{429, reset.Format(http.TimeFormat), "", "", "github rate limit exceeded; retry after 14:30 UTC"},
		{429, "", "", "", "github rate limit exceeded"}, {403, "", "1", "", "github answered 403 Forbidden"},
	} {
		cl := &http.Client{Transport: fnTransport(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", c.retry)
			w.Header().Set("X-RateLimit-Remaining", c.remaining)
			w.Header().Set("X-RateLimit-Reset", c.reset)
			w.WriteHeader(c.code)
		})}
		if _, err := fetchLatest(context.Background(), cl, latestURL, "0.1.3"); err == nil || err.Error() != c.want {
			t.Fatalf("got %v, want %q", err, c.want)
		}
	}
	for raw, want := range map[string]bool{
		"https://github.com/mariyaholic/yozora/releases/download/v0.1.1/x": true, "https://objects.githubusercontent.com/abc": true,
		"http://github.com/x": false, "https://github.com.evil.example/x": false, "https://github.com:8443/x": false,
	} {
		if u, _ := url.Parse(raw); DefaultAllowURL(u) != want {
			t.Errorf("DefaultAllowURL(%s) != %v", raw, want)
		}
	}
	var hit atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Store(true) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/redir"):
			http.Redirect(w, r, other.URL+"/x", http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "/big"):
			w.Write([]byte(strings.Repeat("a", 2000)))
		default:
			w.Write([]byte("installer bytes"))
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	d := newDownloader(srv.URL, func(v *url.URL) bool { return v.Host == u.Host }, t.TempDir())
	if _, err := d.fetch(context.Background(), "0.1.2", "redir", filepath.Join(t.TempDir(), "x"), 1<<20, nil); err == nil || hit.Load() {
		t.Fatal("off-host redirect followed")
	}
	if _, err := d.fetch(context.Background(), "0.1.2", "big", filepath.Join(t.TempDir(), "x"), 1000, nil); err == nil {
		t.Fatal("oversize accepted")
	}
	const payload = "installer bytes"
	s, _ := newTestService(t, "0.1.2", true)
	_ = s.CheckNow(context.Background())
	s.dl = newDownloader(srv.URL, func(v *url.URL) bool { return v.Host == u.Host }, t.TempDir())
	s.dl.client.Transport = fnTransport(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+installerName) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.Write([]byte(payload))
		} else {
			w.Write([]byte(sumLine(payload, installerName)))
		}
	})
	var launched []string
	s.selfSig, s.fileSig = func() Signature { return Signature{true, "CN=SignPath"} }, func(string) Signature { return Signature{true, "cn=signpath"} }
	s.launch = func(p string, args []string) error { launched = append([]string{p}, args...); return nil }
	if err := s.Install(context.Background()); err != nil || len(launched) == 0 || s.Status().Verification != ModeSignature || s.Install(context.Background()) != ErrBusy {
		t.Fatalf("install failed: %+v", s.Status())
	}
	s2, _ := newTestService(t, "0.1.2", true)
	_ = s2.CheckNow(context.Background())
	s2.dl = newDownloader(srv.URL, func(v *url.URL) bool { return v.Host == u.Host }, t.TempDir())
	s2.dl.client.Transport = fnTransport(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/"+installerName) {
			w.Write([]byte(payload))
		} else {
			w.Write([]byte(sumLine("wrong", installerName)))
		}
	})
	s2.selfSig, s2.fileSig = func() Signature { return Signature{} }, func(string) Signature { return Signature{} }
	_ = s2.Install(context.Background())
	a1 := s2.Status().Install.Attempt
	_ = s2.Install(context.Background())
	a2 := s2.Status().Install.Attempt
	if s2.DismissErrorAttempt(a1) || !s2.DismissErrorAttempt(a2) || s2.Status().Install.State != PhaseIdle {
		t.Fatalf("attempt-guarded dismiss failed: %d/%d %+v", a1, a2, s2.Status().Install)
	}
}
