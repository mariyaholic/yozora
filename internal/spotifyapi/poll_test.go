//go:build windows

package spotifyapi

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPollIncludesEpisodeTypeAndExtractsImages(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantTitle  string
		wantArtist string
		wantAlbum  string
		wantArt    string
		wantListen string
	}{
		{
			name: "track album image",
			body: `{
				"is_playing": true,
				"progress_ms": 12000,
				"item": {
					"name": "Track Title",
					"artists": [{"name": "Artist A"}],
					"album": {"name": "Album A", "images": [{"url": "https://i.scdn.co/image/album"}]},
					"duration_ms": 210000,
					"external_urls": {"spotify": "https://open.spotify.com/track/123"}
				}
			}`,
			wantTitle:  "Track Title",
			wantArtist: "Artist A",
			wantAlbum:  "Album A",
			wantArt:    "https://i.scdn.co/image/album",
			wantListen: "https://open.spotify.com/track/123",
		},
		{
			name: "podcast episode image",
			body: `{
				"is_playing": true,
				"progress_ms": 5000,
				"item": {
					"name": "Episode One",
					"images": [{"url": "https://i.scdn.co/image/ep"}],
					"show": {"name": "Show Name", "images": [{"url": "https://i.scdn.co/image/show"}]},
					"duration_ms": 600000,
					"external_urls": {"spotify": "https://open.spotify.com/episode/456"}
				}
			}`,
			wantTitle:  "Episode One",
			wantArtist: "Show Name",
			wantAlbum:  "Show Name",
			wantArt:    "https://i.scdn.co/image/ep",
			wantListen: "https://open.spotify.com/episode/456",
		},
		{
			name: "podcast show image fallback",
			body: `{
				"is_playing": true,
				"progress_ms": 5000,
				"item": {
					"name": "Episode Two",
					"show": {"name": "Show Name", "images": [{"url": "https://i.scdn.co/image/show"}]},
					"duration_ms": 600000,
					"external_urls": {"spotify": "https://open.spotify.com/episode/789"}
				}
			}`,
			wantTitle:  "Episode Two",
			wantArtist: "Show Name",
			wantAlbum:  "Show Name",
			wantArt:    "https://i.scdn.co/image/show",
			wantListen: "https://open.spotify.com/episode/789",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotTypes string
			p := New("cid", time.Second)
			p.Market = "JP"
			p.access = "valid-access-token"
			p.accessExp = time.Now().Add(time.Hour)
			p.http = &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					gotTypes = r.URL.Query().Get("additional_types")
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(tc.body)),
					}, nil
				}),
			}

			got, err := p.Poll()
			if err != nil {
				t.Fatalf("Poll: %v", err)
			}
			if gotTypes != "track,episode" {
				t.Fatalf("additional_types = %q, want track,episode", gotTypes)
			}
			if got == nil {
				t.Fatal("Poll returned nil track")
			}
			if got.Title != tc.wantTitle || got.Artist != tc.wantArtist || got.Album != tc.wantAlbum || got.ArtURL != tc.wantArt || got.ListenURL != tc.wantListen {
				t.Fatalf("got track %+v, want title=%q artist=%q album=%q art=%q listen=%q",
					got, tc.wantTitle, tc.wantArtist, tc.wantAlbum, tc.wantArt, tc.wantListen)
			}
		})
	}
}
