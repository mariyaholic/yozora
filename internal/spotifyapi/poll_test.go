//go:build windows

package spotifyapi

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

func TestPollRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		dateOffset   time.Duration
		want         time.Duration
	}{
		{"delta seconds", "42", 0, 42 * time.Second},
		{"HTTP date", http.TimeFormat, time.Minute, 59*time.Second + 750*time.Millisecond},
		{"RFC1123 date", time.RFC1123, time.Minute, 59*time.Second + 750*time.Millisecond},
		{"small delta", "1", 0, 5 * time.Second},
		{"past date", http.TimeFormat, -time.Minute, 5 * time.Second},
		{"large delta", "3600", 0, 15 * time.Minute},
		{"overflowing delta", "9999999999999999999999", 0, 15 * time.Minute},
		{"distant date", http.TimeFormat, time.Hour, 15 * time.Minute},
		{"missing header", "", 0, 30 * time.Second},
		{"invalid header", "tomorrow", 0, 30 * time.Second},
		{"invalid numeric header", "9999999999999999999999x", 0, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(250 * time.Millisecond)
				now := time.Now()
				header := tc.header
				if tc.dateOffset != 0 {
					header = now.Truncate(time.Second).Add(tc.dateOffset).UTC().Format(tc.header)
				}
				p := testPlaybackProvider(time.Second, func(*http.Request) (*http.Response, error) {
					return playbackResponse(http.StatusTooManyRequests, header), nil
				})
				track, err := p.Poll()
				wantErr := fmt.Sprintf("spotify: rate limited (retry in %ds)", (tc.want+time.Second-1)/time.Second)
				if track != nil || err == nil || err.Error() != wantErr {
					t.Fatalf("Poll = %+v, %v, want nil and %q", track, err, wantErr)
				}
				if got := p.RetryAfter(); !got.Equal(now.Add(tc.want)) {
					t.Fatalf("RetryAfter = %v, want %v", got, now.Add(tc.want))
				}
			})
		})
	}
}

func TestRunLoopSkipsPollsDuringCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		p := testPlaybackProvider(time.Second, func(*http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				return playbackResponse(http.StatusTooManyRequests, "5"), nil
			}
			return playbackResponse(http.StatusNoContent, ""), nil
		})
		manager := NewManager()
		if !manager.RetryAfter().IsZero() {
			t.Fatal("inactive manager has a cooldown")
		}
		manager.provider = p
		stop := make(chan struct{})
		done := make(chan struct{})
		defer func() {
			close(stop)
			<-done
		}()
		go func() {
			defer close(done)
			p.RunLoop(stop)
		}()
		synctest.Wait()
		wantRetry := time.Now().Add(6 * time.Second)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if got := calls.Load(); got != 1 || !manager.RetryAfter().Equal(wantRetry) || p.Err() != "spotify: rate limited (retry in 5s)" {
			t.Fatalf("during cooldown, calls = %d, RetryAfter = %v, Err = %q", got, manager.RetryAfter(), p.Err())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := calls.Load(); got != 2 || !manager.RetryAfter().IsZero() || p.Err() != "" {
			t.Fatalf("after cooldown, calls = %d, RetryAfter = %v, Err = %q", got, manager.RetryAfter(), p.Err())
		}
	})
}

func TestRunLoopPollsAtCooldownDeadline(t *testing.T) {
	for _, every := range []time.Duration{3 * time.Second, 10 * time.Second} {
		t.Run(every.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				retried := make(chan time.Time, 1)
				p := testPlaybackProvider(every, func(*http.Request) (*http.Response, error) {
					switch calls.Add(1) {
					case 1:
						return playbackResponse(http.StatusTooManyRequests, "5"), nil
					case 2:
						retried <- time.Now()
					}
					return playbackResponse(http.StatusNoContent, ""), nil
				})
				stop := make(chan struct{})
				defer close(stop)
				go p.RunLoop(stop)
				synctest.Wait()

				deadline := time.Now().Add(every + 5*time.Second)
				time.Sleep(time.Until(deadline) - time.Nanosecond)
				synctest.Wait()
				if got := calls.Load(); got != 1 || p.Err() == "" {
					t.Fatalf("before deadline, calls = %d, error = %q", got, p.Err())
				}

				time.Sleep(time.Nanosecond)
				synctest.Wait()
				if got := calls.Load(); got != 2 || !p.RetryAfter().IsZero() || p.Err() != "" {
					t.Fatalf("at deadline %v, calls = %d, RetryAfter = %v, error = %q", deadline, got, p.RetryAfter(), p.Err())
				}
				if at := <-retried; !at.Equal(deadline) {
					t.Fatalf("retried at %v, want %v", at, deadline)
				}
			})
		})
	}
}

func TestPollClearsRetryAfterOnNon429Response(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNoContent, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			responseStatus := http.StatusTooManyRequests
			p := testPlaybackProvider(time.Second, func(*http.Request) (*http.Response, error) {
				return playbackResponse(responseStatus, ""), nil
			})
			if _, err := p.Poll(); err == nil || p.RetryAfter().IsZero() {
				t.Fatalf("rate-limited poll, RetryAfter = %v, error = %v", p.RetryAfter(), err)
			}
			responseStatus = status
			if _, err := p.Poll(); (err != nil) != (status >= 400) || !p.RetryAfter().IsZero() {
				t.Fatalf("non-429 poll, RetryAfter = %v, error = %v", p.RetryAfter(), err)
			}
		})
	}
}

func testPlaybackProvider(every time.Duration, transport roundTripFunc) *Provider {
	p := New("cid", every)
	p.access = "test-access-token"
	p.accessExp = time.Now().Add(time.Hour)
	p.http = &http.Client{Transport: transport}
	return p
}

func playbackResponse(status int, retryAfter string) *http.Response {
	resp := &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}
	if retryAfter != "" {
		resp.Header.Set("Retry-After", retryAfter)
	}
	return resp
}
