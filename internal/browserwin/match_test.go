//go:build windows

package browserwin

import "testing"

func TestBrowserMatchingAndParsing(t *testing.T) {
	for _, title := range []string{
		"Video - YouTube", "Video - YouTube - Google Chrome",
		"Video - YouTube - Microsoft\u200b Edge", "Video - YouTube - Microsoft Edge",
		"Video - YouTube and 10 more pages - Microsoft Edge", "Video - YouTube and 1 more page - Microsoft Edge",
		"Video - YouTube and 1 more page - Microsoft\u200b Edge", "Video - YouTube and 1 more page - Personal - Microsoft Edge",
		"Video - YouTube and 1 more page - Personal - Microsoft\u200b Edge", "Video - YouTube - Personal - Microsoft\u200b Edge",
		"Video - YouTube and 10 more pages - Personal - Microsoft Edge", "Video - YouTube - Microsoft Edge Beta",
		"Video - YouTube - Personal - Microsoft\u200b Edge Canary", "Video - YouTube - Google Chrome Beta",
		"Video - YouTube - Brave", "Video - YouTube - Opera", "Video - YouTube - Opera GX",
		"Video - YouTube - Vivaldi", "Video - YouTube - Chromium", "Video - YouTube - Arc",
		"Video - YouTube \u2014 Mozilla Firefox", "Video - YouTube \u2014 Mozilla Firefox Private Browsing",
		"Video - YouTube - Mozilla Firefox", "Video - YouTube \u2014 Zen", "Video - YouTube - Floorp",
		"Video - YouTube - LibreWolf", "Video - YouTube - Waterfox", "(3) Video - YouTube - Google Chrome",
		"(999+) Video - YouTube", "▶ Video\u00a0- YouTube - Brave", "🔊 Video - YouTube - Google Chrome",
	} {
		if got := StripBrowserDecoration(title); got != "Video - YouTube" {
			t.Errorf("strip %q = %q", title, got)
		}
	}
	for _, tc := range []struct {
		titles []string
		want   int
	}{
		{[]string{"Video - YouTube - Google Chrome"}, 1}, {[]string{"(3) Video - YouTube - Microsoft Edge"}, 1},
		{[]string{"Video - YouTube", "Video - YouTube - Google Chrome"}, 2}, {[]string{"Video - YouTube Music - Google Chrome"}, 0},
		{[]string{"Video - YouTube extra - Google Chrome"}, 0}, {[]string{"Video - YouTube - trailer - Google Chrome"}, 0},
		{[]string{"Other Video - YouTube"}, 0}, {[]string{"(1000) Video - YouTube"}, 0}, {nil, 0},
	} {
		if i, c := MatchYouTubeTitle(tc.titles, "Video"); c != tc.want || (c == 1 && i != 0) || (c != 1 && i != -1) {
			t.Errorf("yt %v = (%d,%d)", tc.titles, i, c)
		}
	}
	if svc, idx, cnt := MatchBrowserService([]string{"Track - YouTube Music - Brave"}, "Track"); svc != "youtubemusic" || idx != 0 || cnt != 1 {
		t.Errorf("ytm = (%q,%d,%d)", svc, idx, cnt)
	}
	const exact = "Video - YouTube - Audio playing"
	for _, tc := range []struct {
		names []string
		title string
		want  bool
	}{
		{[]string{"(3) " + exact}, "Video", true}, {[]string{exact}, "Video", true},
		{[]string{"Video - YouTube - Playing audio"}, "Video", true}, {[]string{exact + " - Memory usage - 317 MB"}, "Video", true},
		{[]string{"Video - YouTube"}, "Video", false}, {[]string{exact, exact + " - Memory usage - 317 MB"}, "Video", true},
		{[]string{"Video - YouTube Music - Audio playing"}, "Video", false}, {[]string{exact + "ish"}, "Video", false},
		{[]string{"Other " + exact}, "Video", false}, {[]string{" - YouTube - Audio playing"}, "", false}, {[]string{"Other", exact}, "Video", true},
	} {
		if got := MatchYouTubeTabName(tc.names, tc.title); got != tc.want {
			t.Errorf("tab %v = %v, want %v", tc.names, got, tc.want)
		}
	}
	if svc, audio, ok := MatchTabService([]string{"Song - YouTube Music - Playing audio"}, "Song"); !ok || !audio || svc != "youtubemusic" {
		t.Fatalf("ytm tab = (%q,%v,%v)", svc, audio, ok)
	}
	if svc, audio, ok := MatchTabService([]string{"Video - YouTube"}, "Video"); !ok || audio || svc != "youtube" {
		t.Fatalf("paused tab = (%q,%v,%v)", svc, audio, ok)
	}
	for _, raw := range []string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=1s&list=PL123",
		"www.youtube.com/watch?v=dQw4w9WgXcQ", "youtube.com/watch?v=dQw4w9WgXcQ", "m.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ", "http://youtube.com/watch?v=dQw4w9WgXcQ",
		"https://youtube.com/watch?v=dQw4w9WgXcQ&v=dQw4w9WgXcQ", "https://youtube.com/shorts/dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ?feature=share", "https://www.youtube.com/live/dQw4w9WgXcQ",
		"https://www.youtube.com/embed/dQw4w9WgXcQ", "https://youtu.be/dQw4w9WgXcQ", "youtu.be/dQw4w9WgXcQ?t=42",
	} {
		if id, ok := ParseYouTubeWatchID(raw); !ok || id != "dQw4w9WgXcQ" {
			t.Errorf("valid watch %q -> (%q,%v)", raw, id, ok)
		}
	}
	for _, raw := range []string{
		"https://youtube.com.evil.com/watch?v=dQw4w9WgXcQ", "https://evilyoutube.com/watch?v=dQw4w9WgXcQ",
		"user@www.youtube.com/watch?v=dQw4w9WgXcQ", "https://user@www.youtube.com/watch?v=dQw4w9WgXcQ",
		"www.youtube.com:443/watch?v=dQw4w9WgXcQ", "https://www.youtube.com:/watch?v=dQw4w9WgXcQ",
		"https://youtube.com/watch?v=1234567890", "https://youtube.com/watch?v=123456789012",
		"https://youtube.com/watch?v=1234567890!", "https://youtube.com/watch?v=dQw4w9WgXcQ&v=Abc_1234-xy",
		"https://youtube.com/watch?v=dQw4w9WgXcQ&v=", "https://youtu.be/short", "https://youtube.com/shorts/too_short",
		"https://youtube.com/watch", "", "javascript:alert(1)", "ftp://youtube.com/watch?v=dQw4w9WgXcQ",
	} {
		if id, ok := ParseYouTubeWatchID(raw); ok || id != "" {
			t.Errorf("invalid watch %q -> (%q,%v)", raw, id, ok)
		}
	}
	for _, tc := range []struct {
		titles        []string
		title, artist string
		want          int
	}{
		{[]string{"streamer - Twitch - Google Chrome"}, "Stream title", "streamer", 1},
		{[]string{"Streamer - Twitch - Microsoft\u200b Edge"}, "Stream title", "streamer", 1},
		{[]string{"(2) streamer - Twitch - Microsoft Edge"}, "Stream title", "streamer", 1},
		{[]string{"streamer - Twitch - Personal - Microsoft Edge"}, "Stream title", "streamer", 1},
		{[]string{"streamer - Twitch and 3 more pages - Personal - Microsoft Edge"}, "Stream title", "streamer", 1},
		{[]string{"streamer - Twitch - Brave"}, "Stream title", "streamer", 1},
		{[]string{"streamer - Twitch \u2014 Mozilla Firefox"}, "Stream title", "streamer", 1},
		{[]string{"streamer - Twitch - Google Chrome"}, "streamer - Twitch", "", 1},
		{[]string{"streamer - Twitch - Google Chrome"}, "streamer", "", 1},
		{[]string{"streamer - Twitch", "streamer - Twitch - Google Chrome"}, "Stream title", "streamer", 2},
		{[]string{"other - Twitch - Google Chrome"}, "Stream title", "streamer", 0},
		{[]string{"streamer - YouTube - Google Chrome"}, "Stream title", "streamer", 0},
		{[]string{"Video - Twitch - YouTube - Microsoft Edge"}, "Video - Twitch", "", 0},
		{[]string{" - Twitch"}, "Stream title", "", 0}, {[]string{"streamer - Twitch"}, "", "streamer", 0},
	} {
		if i, c := MatchTwitchTitle(tc.titles, tc.title, tc.artist); c != tc.want || (c == 1) != (i >= 0) {
			t.Errorf("twitch %q: (%d,%d)", tc.titles, i, c)
		}
	}
	for raw, want := range map[string]string{
		"https://www.twitch.tv/Streamer": "streamer", "twitch.tv/streamer_01": "streamer_01",
		"https://m.twitch.tv/streamer/": "streamer", "https://www.twitch.tv/streamer?x=1": "streamer",
		"https://www.twitch.tv/videos/123456": "", "https://www.twitch.tv/directory": "",
		"https://www.twitch.tv/streamer/clip": "", "https://www.twitch.tv/": "",
		"https://evil.test/streamer": "", "https://user@www.twitch.tv/streamer": "",
		"ftp://www.twitch.tv/streamer": "", "https://www.twitch.tv/../x": "", "https://www.twitch.tv/ab": "",
	} {
		if got, ok := ParseTwitchChannel(raw); got != want || ok != (want != "") {
			t.Errorf("twitch url %q: (%q,%v)", raw, got, ok)
		}
	}
}
