//go:build windows

package art

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestResolverWebPCacheAndServer(t *testing.T) {
	dir := t.TempDir()
	r := New(dir, 1024*1024)
	if _, err := r.StartServer(0); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	webp := []byte("RIFF\x18\x00\x00\x00WEBPVP8 \x0c\x00\x00\x00012345678901")
	got := r.Resolve(Track{
		Source: "browser",
		Title:  "WebP Clip",
		Thumb:  func() ([]byte, error) { return webp, nil },
	}, "smtc")
	if got.Via != "smtc" {
		t.Fatalf("Via = %q, want smtc", got.Via)
	}
	if len(got.ImageURL) < len(".webp") || got.ImageURL[len(got.ImageURL)-5:] != ".webp" {
		t.Fatalf("ImageURL = %q, want .webp suffix", got.ImageURL)
	}

	resp, err := http.Get(got.ImageURL)
	if err != nil {
		t.Fatalf("GET %s: %v", got.ImageURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if !bytes.Equal(body, webp) {
		t.Fatalf("served bytes mismatch: got %q, want %q", body, webp)
	}

	r2 := New(dir, 1024*1024)
	r2.initCache()
	r2.mu.Lock()
	count := len(r2.files)
	r2.mu.Unlock()
	if count != 1 {
		t.Fatalf("initCache tracked %d files, want 1", count)
	}
}

func TestResolveLocalSkipsCatalogLookup(t *testing.T) {
	var catalogCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		catalogCalls.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer srv.Close()

	r := New(t.TempDir(), 1024*1024)
	r.itunesURL = srv.URL
	r.deezerURL = srv.URL
	if _, err := r.StartServer(0); err != nil {
		t.Fatalf("StartServer: %v", err)
	}

	miss := r.ResolveLocal(Track{
		Source: "generic",
		Title:  "Track",
		Artist: "Artist",
		Thumb:  func() ([]byte, error) { return nil, errors.New("not ready") },
	})
	if miss.ImageURL != "" {
		t.Fatalf("unexpected image on thumb error: %+v", miss)
	}

	ytmMiss := r.ResolveLocal(Track{
		Source: "youtubemusic",
		Title:  "Track",
		Thumb:  func() ([]byte, error) { return nil, errors.New("not ready") },
	})
	if ytmMiss.Via != "symbol" || ytmMiss.DiscordURL != YouTubeMusicSymbolURL {
		t.Fatalf("unexpected youtubemusic miss: %+v", ytmMiss)
	}

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00}
	hit := r.ResolveLocal(Track{
		Source: "youtubemusic",
		Title:  "Track",
		Thumb:  func() ([]byte, error) { return pngBytes, nil },
	})
	if hit.Via != "smtc" || hit.ImageURL == "" || hit.DiscordURL != YouTubeMusicSymbolURL {
		t.Fatalf("unexpected youtubemusic hit: %+v", hit)
	}
	if catalogCalls.Load() != 0 {
		t.Fatalf("ResolveLocal made %d catalog calls, want 0", catalogCalls.Load())
	}
}
