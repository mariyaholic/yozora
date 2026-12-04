//go:build windows

package art

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type closeTrackBody struct {
	io.Reader
	closed bool
}

func (b *closeTrackBody) Close() error { b.closed = true; return nil }

const itunesHit = `{"results":[{"artworkUrl100":"https://fixture.invalid/a/100x100bb.jpg","trackViewUrl":"https://fixture.invalid/song"}]}`

func TestBrowserAndYouTubeMusicResolution(t *testing.T) {
	r := New(t.TempDir(), 1<<20)
	r.httpClient.Transport = fixtureTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil })
	if got := r.Resolve(Track{Source: "browser", ArtURL: "https://fixture.invalid/s.jpg"}, "cdn"); got.ImageURL != "https://fixture.invalid/s.jpg" || got.ListenURL != "" {
		t.Fatalf("supplied URL changed: %+v", got)
	}
	for _, src := range []string{"browser", "youtubemusic"} {
		for _, hasThumb := range []bool{false, true} {
			r2 := New(t.TempDir(), 1<<20)
			r2.baseURL = "http://127.0.0.1:43210"
			r2.httpClient.Transport = fixtureTransport(func(*http.Request) (*http.Response, error) { t.Error("unexpected catalog lookup"); return nil, nil })
			tr := Track{Source: src, Title: "Clip"}
			if hasThumb {
				var buf bytes.Buffer
				_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
				tr.Thumb = func() ([]byte, error) { return buf.Bytes(), nil }
			}
			got := r2.Resolve(tr, "cdn")
			if (hasThumb && got.Via != "smtc") || (!hasThumb && src == "youtubemusic" && got.DiscordURL != YouTubeMusicSymbolURL) {
				t.Fatalf("%s thumb=%v: %+v", src, hasThumb, got)
			}
		}
	}
}

func TestCacheEvictionBudgetWebPAndResolveLocal(t *testing.T) {
	dir := t.TempDir()
	old, newer := keyOf("old")+".png", keyOf("newer")+".jpg"
	_ = os.WriteFile(filepath.Join(dir, old), []byte("123456"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, newer), []byte("123456"), 0o644)
	_ = os.Chtimes(filepath.Join(dir, old), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	_ = os.WriteFile(filepath.Join(dir, "default.png"), []byte("keep"), 0o644)
	New(dir, 6).initCache()
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Fatal("old thumbnail not evicted")
	}
	if _, err := os.Stat(filepath.Join(dir, "default.png")); err != nil {
		t.Fatal("default.png evicted")
	}
	r2 := New(t.TempDir(), 2)
	for i := 0; i < 8; i++ {
		name := keyOf(fmt.Sprint(i)) + ".png"
		_ = os.WriteFile(filepath.Join(r2.cacheDir, name), []byte("x"), 0o644)
		r2.files[name] = 1
		r2.trimLockedLimit(2, func(string) error { return os.ErrPermission })
		if len(r2.files) > 2 {
			t.Fatalf("cache index grew to %d", len(r2.files))
		}
	}
	r3 := New(t.TempDir(), 3)
	r3.baseURL = "http://127.0.0.1:43210"
	if got := r3.localArt(Track{Thumb: func() ([]byte, error) { return []byte("1234"), nil }}, keyOf("big")); got.ImageURL != "" {
		t.Fatalf("oversized returned URL: %+v", got)
	}
	r4 := New(t.TempDir(), 1<<20)
	if _, err := r4.StartServer(0); err != nil {
		t.Fatal(err)
	}
	webp := []byte("RIFF\x18\x00\x00\x00WEBPVP8 \x0c\x00\x00\x00012345678901")
	got := r4.Resolve(Track{Source: "browser", Title: "WebP", Thumb: func() ([]byte, error) { return webp, nil }}, "smtc")
	if !strings.HasSuffix(got.ImageURL, ".webp") {
		t.Fatalf("want .webp URL, got %q", got.ImageURL)
	}
	resp, err := http.Get(got.ImageURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(body, webp) {
		t.Fatal("served WebP mismatch")
	}
	if miss := r4.ResolveLocal(Track{Source: "generic", Thumb: func() ([]byte, error) { return nil, errors.New("no") }}); miss.ImageURL != "" {
		t.Fatalf("unexpected miss URL: %+v", miss)
	}
	if ytm := r4.ResolveLocal(Track{Source: "youtubemusic", Thumb: func() ([]byte, error) { return nil, errors.New("no") }}); ytm.Via != "symbol" {
		t.Fatalf("unexpected ytm miss: %+v", ytm)
	}
}

func TestCatalogITunesDeezerTwitchAndYouTube(t *testing.T) {
	for in, want := range map[string]string{"JP": "JP", "ja-JP": "JP", "en_GB": "GB", "001": "", "USA": ""} {
		if CountryCode(in) != want {
			t.Errorf("CountryCode(%q) = %q", in, CountryCode(in))
		}
	}
	if primaryArtistName("Hoshimachi Suisei - Topic") != "Hoshimachi Suisei" || primaryArtistName("A, B & C") != "A" || cleanCatalogTerm("Starlight (Official Video)", "Lead, Support") != "Starlight Lead" {
		t.Fatal("catalog term cleaning failed")
	}
	var deezerHits, itHits atomic.Int32
	dz := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deezerHits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
			{"title": "Night Drive Part 2", "artist": map[string]string{"name": "Artist One"}, "album": map[string]string{"cover_xl": "https://cdn.invalid/wrong.jpg"}},
			{"title": "Night Drive", "artist": map[string]string{"name": "Artist One"}, "album": map[string]string{"cover_xl": "https://cdn.invalid/right.jpg"}},
		}})
	}))
	defer dz.Close()
	it := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if itHits.Add(1) <= 2 {
			_, _ = w.Write([]byte(`{"results":[]}`))
		} else {
			_, _ = w.Write([]byte(itunesHit))
		}
	}))
	defer it.Close()
	r := New(t.TempDir(), 1<<20)
	r.itunesURL, r.deezerURL = it.URL, dz.URL
	r.SetCountry("ja-JP")
	if got := r.Resolve(Track{Source: "spotify", Title: "Night Drive (Remix)", Artist: "Artist One, Two"}, "cdn"); got.Via != "deezer" || got.ImageURL != "https://cdn.invalid/right.jpg" {
		t.Fatalf("deezer fallback failed: %+v", got)
	}
	before := deezerHits.Load()
	if got := r.Resolve(Track{Source: "spotify", Title: "Song B", Artist: "Artist"}, "cdn"); got.Via != "itunes" || deezerHits.Load() != before {
		t.Fatalf("itunes hit called deezer: %+v", got)
	}
	twSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "offline") {
			http.Redirect(w, r, "/placeholder.jpg", http.StatusFound)
			return
		}
		w.WriteHeader(200)
	}))
	defer twSrv.Close()
	rTw := New(t.TempDir(), 1<<20)
	rTw.httpClient = &http.Client{Transport: fixtureTransport(func(req *http.Request) (*http.Response, error) {
		out := req.Clone(req.Context())
		u, _ := http.NewRequest(req.Method, twSrv.URL+req.URL.Path, nil)
		out.URL, out.Host = u.URL, u.URL.Host
		return twSrv.Client().Transport.RoundTrip(out)
	}), CheckRedirect: rTw.httpClient.CheckRedirect}
	if _, via := rTw.TwitchThumbnail("online"); via != "twitch" {
		t.Fatalf("online twitch = %s", via)
	}
	if u, via := rTw.TwitchThumbnail("offline"); via != "symbol" || u != TwitchSymbolURL {
		t.Fatalf("offline twitch = %s %s", u, via)
	}

	// YouTube thumbnail probe order, timeouts, body closing, and oEmbed fallback.
	wantOrder := []string{"/mqdefault.jpg", "/hqdefault.jpg", "/sddefault.jpg", "/0.jpg"}
	for _, tc := range []struct {
		id             string
		success, calls int
		suffix, via    string
	}{{"dQw4w9WgXcQ", 1, 1, "/mqdefault.jpg", "youtube"}, {"dQw4w9WgXcQ", 2, 2, "/hqdefault.jpg", "youtube"}, {"dQw4w9WgXcQ", 3, 3, "/sddefault.jpg", "youtube"},
		{"dQw4w9WgXcQ", 4, 4, "/0.jpg", "youtube"}, {"dQw4w9WgXcQ", 0, 4, "", "symbol"}, {"../invalid", 0, 0, "", "symbol"}} {
		calls := 0
		u, via := YouTubeThumbnail(tc.id, func(u string) bool {
			calls++
			if u != "https://i.ytimg.com/vi/"+tc.id+wantOrder[calls-1] {
				t.Fatal(u)
			}
			return calls == tc.success
		})
		if calls != tc.calls || via != tc.via || (via == "symbol" && u != YouTubeSymbolURL) || (via == "youtube" && !strings.HasSuffix(u, tc.suffix)) {
			t.Fatalf("%s %s calls=%d", u, via, calls)
		}
	}
	var bodies []*closeTrackBody
	calls := 0
	rYT := &Resolver{httpClient: &http.Client{Transport: fixtureTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		dl, ok := req.Context().Deadline()
		if req.Method != http.MethodHead || req.URL.Host != "i.ytimg.com" || !ok || time.Until(dl) > 3*time.Second {
			t.Fatal("unexpected yt request")
		}
		b := &closeTrackBody{Reader: strings.NewReader("")}
		bodies = append(bodies, b)
		code := 204
		if calls == 2 {
			code = 200
		}
		return &http.Response{StatusCode: code, Body: b, Header: make(http.Header)}, nil
	})}}
	if u, via := rYT.YouTubeThumbnail("dQw4w9WgXcQ"); !strings.HasSuffix(u, "/hqdefault.jpg") || via != "youtube" || calls != 2 {
		t.Fatalf("%s %s %d", u, via, calls)
	}
	for _, b := range bodies {
		if !b.closed {
			t.Fatal("body not closed")
		}
	}
	rOE := &Resolver{httpClient: &http.Client{Transport: fixtureTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "www.youtube.com" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"thumbnail_url":"https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg"}`)), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}}
	if u, via := rOE.YouTubeThumbnail("dQw4w9WgXcQ"); via != "youtube-oembed" || u == "" {
		t.Fatalf("oembed fallback = (%q, %q)", u, via)
	}
}
