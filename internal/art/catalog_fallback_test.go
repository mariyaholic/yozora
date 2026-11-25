//go:build windows

package art

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestITunesEmptyArtworkRetriesCleanedQuery(t *testing.T) {
	var mu sync.Mutex
	var terms []string

	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		term := r.URL.Query().Get("term")
		mu.Lock()
		terms = append(terms, term)
		mu.Unlock()
		switch term {
		case "Night Drive (feat. Guest) Alpha, Beta":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]string{
					{"artworkUrl100": "", "trackViewUrl": "https://music.apple.com/empty"},
				},
			})
		case "Night Drive Alpha":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]string{
					{"artworkUrl100": "https://is1.mzstatic.com/100x100bb.jpg", "trackViewUrl": "https://music.apple.com/ok"},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}
	}))
	defer itunesSrv.Close()

	deezerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected Deezer request after cleaned iTunes hit")
	}))
	defer deezerSrv.Close()

	r := New(t.TempDir(), 1024*1024)
	r.itunesURL = itunesSrv.URL
	r.deezerURL = deezerSrv.URL

	got := r.Resolve(Track{
		Source: "spotify",
		Title:  "Night Drive (feat. Guest)",
		Artist: "Alpha, Beta",
	}, "catalog")
	if got.Via != "itunes" || got.ImageURL != "https://is1.mzstatic.com/600x600bb.jpg" {
		t.Fatalf("got %+v, want cleaned iTunes hit", got)
	}
	if len(terms) != 2 || terms[0] != "Night Drive (feat. Guest) Alpha, Beta" || terms[1] != "Night Drive Alpha" {
		t.Fatalf("unexpected iTunes query sequence: %+v", terms)
	}
}

func TestDeezerMultiArtistAndBracketFallback(t *testing.T) {
	itunesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	}))
	defer itunesSrv.Close()

	var mu sync.Mutex
	var queries []string
	deezerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		if q == `artist:"Artist One" track:"Night Drive"` {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"title":  "Night Drive Part 2",
						"artist": map[string]string{"name": "Artist One"},
						"album":  map[string]string{"cover_xl": "https://cdn-images.dzcdn.net/wrong.jpg"},
					},
					{
						"title":  "Night Drive",
						"artist": map[string]string{"name": "Artist One"},
						"album":  map[string]string{"cover_xl": "https://cdn-images.dzcdn.net/right.jpg"},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
	}))
	defer deezerSrv.Close()

	r := New(t.TempDir(), 1024*1024)
	r.itunesURL = itunesSrv.URL
	r.deezerURL = deezerSrv.URL

	got := r.Resolve(Track{
		Source: "spotify",
		Title:  "Night Drive (Remix)",
		Artist: "Artist One, Artist Two",
	}, "catalog")
	if got.Via != "deezer" || got.ImageURL != "https://cdn-images.dzcdn.net/right.jpg" {
		t.Fatalf("got %+v, want matching Deezer cover after rejecting weak hit", got)
	}
	if len(queries) != 2 {
		t.Fatalf("queries = %+v, want raw then cleaned fallback", queries)
	}
}

func TestCleanCatalogTermAndPrimaryArtist(t *testing.T) {
	cases := []struct {
		artist string
		want   string
	}{
		{"Hoshimachi Suisei - Topic", "Hoshimachi Suisei"},
		{"Lead Artist, Second Artist & Third", "Lead Artist"},
		{"Lead Artist feat. Guest", "Lead Artist"},
		{"Solo (Original)", "Solo"},
	}
	for _, tc := range cases {
		if got := primaryArtistName(tc.artist); got != tc.want {
			t.Errorf("primaryArtistName(%q) = %q, want %q", tc.artist, got, tc.want)
		}
	}
	if got := cleanCatalogTerm("Starlight (Official Video)", "Lead, Support"); got != "Starlight Lead" {
		t.Errorf("cleanCatalogTerm = %q, want %q", got, "Starlight Lead")
	}
}
