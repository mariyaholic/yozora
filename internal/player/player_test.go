//go:build windows

package player

import (
	"reflect"
	"testing"

	"uika-resonance/internal/smtc"
)

func TestBlockingAndArbitration(t *testing.T) {
	for _, b := range []string{" BrOwSeR ", "FIREFOX"} {
		tr := Track{Source: "browser", AppID: "org.mozilla.firefox", Title: "video", Playing: true}
		if !IsBlocked(tr, []string{b}) || Arbitrate([]Track{tr}, nil, []string{b}) != nil {
			t.Fatalf("filter %q did not block", b)
		}
	}
	if IsBlocked(Track{Source: "spotify", AppID: "Spotify.exe"}, []string{"", "browser"}) {
		t.Fatal("unrelated filter blocked music")
	}
	if got := Arbitrate([]Track{{Source: "browser", Title: "v", Playing: true}, {Source: "spotify", Title: "m", Playing: true}}, []string{"browser", "spotify"}, []string{"BROWSER"}); got == nil || got.Source != "spotify" {
		t.Fatalf("fallback = %+v", got)
	}
	if got := Arbitrate([]Track{{Source: "browser", AppID: "org.mozilla.firefox", Title: "A", Playing: true}}, []string{"browser"}, []string{"browser"}); got != nil {
		t.Fatalf("blocked kept: %+v", got)
	}
	music := Track{Source: "youtubemusic", AppID: "com.github.th-ch.youtube-music", Title: "song", Playing: true}
	pwa := Track{Source: "youtubemusic", AppID: "MSEdge._crx_cinhimbnkkaeohfgghhklpknlkffjgod"}
	youtube := Track{Source: "browser", Service: "youtube", Title: "video", Playing: true}
	for _, tc := range []struct {
		tr     Track
		filter string
		want   bool
	}{
		{music, "youtube", false}, {music, "youtubemusic", true}, {pwa, "MSEdge", true}, {youtube, "browser", true},
		{youtube, "youtube", true}, {Track{Source: "browser", AppID: "youtube_tabs"}, "youtube_tabs", false},
		{Track{Source: "browser", AppID: "youtube"}, "youtube", false}, {music, "th-ch", true},
		{Track{Source: "browser", Title: "plain", Playing: true}, "youtube", false},
	} {
		if got := IsBlocked(tc.tr, []string{tc.filter}); got != tc.want {
			t.Errorf("%+v/%s = %v", tc.tr, tc.filter, got)
		}
	}
	if got := Arbitrate([]Track{youtube, music}, []string{"browser", "youtubemusic"}, []string{"youtube"}); got == nil || got.Source != "youtubemusic" {
		t.Fatalf("no fallthrough: %+v", got)
	}
	for _, tc := range []struct {
		appID, filter string
		want          bool
	}{
		{"MSEdge", "msedge", true}, {"MSEdge.Profile1", "msedge", true}, {"MSEdge._crx_cinhimbnkkaeohfgghhklpknlkffjgod", "msedge", true},
		{"Chrome", "msedge", false}, {"foobar2000.exe", "foobar", true}, {"AppleInc.AppleTVWin_nzyj5cx40ttqa!App", "AppleTVWin", true},
		{"AppleInc.AppleMusicWin_nzyj5cx40ttqa!App", "AppleTVWin", false}, {"TIDAL.exe", "generic", true}, {"AppleInc.AppleTVWin_nzyj5cx40ttqa!App", "applemusic", false},
	} {
		tr := Track{Source: smtc.Classify(tc.appID), AppID: tc.appID, Player: smtc.FriendlyName(tc.appID), Title: "t", Playing: true}
		if got := IsBlocked(tr, []string{tc.filter}); got != tc.want {
			t.Errorf("IsBlocked(%q,%q)=%v", tc.appID, tc.filter, got)
		}
	}
	tracks := []Track{{Source: "browser", AppID: "MSEdge", Title: "v", Playing: true}, {Source: "spotify", AppID: "Spotify.exe", Title: "s", Playing: true}}
	if got := Arbitrate(tracks, []string{"browser", "spotify", "spotifyapi", "applemusic", "generic"}, nil); got == nil || got.Source != "browser" {
		t.Fatalf("priority: %+v", got)
	}
	if got := Arbitrate(tracks, []string{"spotify", "browser"}, nil); got == nil || got.Source != "spotify" {
		t.Fatalf("reversed: %+v", got)
	}
	partial := []Track{{Source: "spotifyapi", Title: "api", Playing: true}, {Source: "generic", Title: "gen", Playing: true}}
	if got := Arbitrate(partial, []string{"applemusic", "spotify", "spotifyapi", "browser", "generic"}, nil); got == nil || got.Source != "spotifyapi" {
		t.Fatalf("fallback: %+v", got)
	}
	if got := Arbitrate(append(partial, Track{Source: "browser", Title: "v", Playing: true}), []string{"applemusic", "spotify", "browser", "spotifyapi", "generic"}, nil); got == nil || got.Source != "browser" {
		t.Fatalf("browser top: %+v", got)
	}
	if got := Arbitrate([]Track{{Source: "browser", Title: "p", Playing: false}, {Source: "generic", Title: "y", Playing: true}}, []string{"browser", "generic"}, nil); got == nil || got.Source != "generic" {
		t.Fatalf("playing beats paused: %+v", got)
	}
	if got := Arbitrate([]Track{{Source: "unknown", Title: "m", Playing: true}, {Source: "browser", Title: "v", Playing: true}}, []string{"browser", "spotify"}, nil); got == nil || got.Source != "browser" {
		t.Fatalf("unknown last: %+v", got)
	}
}

func TestHiddenRules(t *testing.T) {
	track := Track{Title: "  Night Walk (Live) ", Artist: "Mira"}
	for _, c := range []struct {
		rule HiddenRule
		want bool
	}{
		{HiddenRule{Artist: "Mira"}, true}, {HiddenRule{Artist: "  mIRA "}, true}, {HiddenRule{Title: "night walk (live)"}, true},
		{HiddenRule{Artist: "Mira", Title: "Night Walk (Live)"}, true}, {HiddenRule{Artist: "Mira", Title: "Other"}, false},
		{HiddenRule{Artist: "Mir"}, false}, {HiddenRule{Title: "Night Walk*"}, true}, {HiddenRule{Title: "* (live)"}, true},
		{HiddenRule{Title: "night * (live)"}, true}, {HiddenRule{Title: "night * (remix)"}, false}, {HiddenRule{Title: "walk*night*"}, false},
		{HiddenRule{}, false}, {HiddenRule{Artist: "*", Title: " * "}, false}, {HiddenRule{Artist: "*", Title: "Night Walk (Live)"}, true},
	} {
		if got := IsHidden(track, []HiddenRule{c.rule}); got != c.want {
			t.Errorf("%+v = %v, want %v", c.rule, got, c.want)
		}
	}
	if IsHidden(track, nil) || !IsHidden(track, []HiddenRule{{Artist: "Nobody"}, {Artist: "mira"}}) || IsHidden(Track{Title: "x"}, []HiddenRule{{Artist: "Mira"}}) {
		t.Error("edge hidden checks failed")
	}
	if !(HiddenRule{Artist: " Mira ", Title: "A"}).Same(HiddenRule{Artist: "mira", Title: "a "}) || (HiddenRule{Artist: "Mira"}).Same(HiddenRule{Title: "Mira"}) {
		t.Error("Same() failed")
	}
	exact, artist, title, wc, other := HiddenRule{Artist: " mira ", Title: "night walk (live)"}, HiddenRule{Artist: "Mira"}, HiddenRule{Title: "Night Walk (Live)"}, HiddenRule{Title: "* (Live)"}, HiddenRule{Artist: "Mira", Title: "Day Walk"}
	tr2 := Track{Artist: "Mira", Title: "Night Walk (Live)"}
	for _, tc := range []struct {
		rules, want []HiddenRule
	}{
		{nil, nil}, {[]HiddenRule{other, {Title: "*"}}, nil}, {[]HiddenRule{other, exact}, []HiddenRule{exact}},
		{[]HiddenRule{artist, other}, []HiddenRule{artist}}, {[]HiddenRule{title, other}, []HiddenRule{title}},
		{[]HiddenRule{wc, other}, []HiddenRule{wc}}, {[]HiddenRule{wc, other, title, exact, artist}, []HiddenRule{wc, title, exact, artist}},
	} {
		if got := MatchingHiddenRules(tr2, tc.rules); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("MatchingHiddenRules = %+v, want %+v", got, tc.want)
		}
	}
}

func TestArbitrateKeepsTheShownTrackAmongEquals(t *testing.T) {
	order := []string{"browser", "spotify", "generic"}
	a := Track{Source: "browser", AppID: "MSEdge", Player: "Edge", Title: "tab a", Playing: true}
	b := Track{Source: "browser", AppID: "chrome.exe", Player: "Chrome", Title: "tab b", Playing: true}
	if got := ArbitrateKeeping([]Track{a, b}, order, nil, nil); got == nil || got.Title != "tab a" {
		t.Fatalf("nil shown keeps list order: %+v", got)
	}
	// Windows reorders its session list; the shown tab stays either way.
	for _, list := range [][]Track{{a, b}, {b, a}} {
		if got := ArbitrateKeeping(list, order, nil, &b); got == nil || got.Title != "tab b" {
			t.Fatalf("shown track flipped away: %+v", got)
		}
	}
	// The shown player moved on to its next song: it still beats an equal rival.
	next := b
	next.Title = "tab b, next song"
	if got := ArbitrateKeeping([]Track{a, next}, order, nil, &b); got == nil || got.Title != next.Title {
		t.Fatalf("same player lost to an equal rival: %+v", got)
	}
	// The rule only breaks ties: playing state and source order still win.
	paused := b
	paused.Playing = false
	if got := ArbitrateKeeping([]Track{a, paused}, order, nil, &paused); got == nil || got.Title != "tab a" {
		t.Fatalf("paused shown track beat a playing one: %+v", got)
	}
	sp := Track{Source: "spotify", AppID: "Spotify.exe", Player: "Spotify", Title: "s", Playing: true}
	if got := ArbitrateKeeping([]Track{sp, a}, order, nil, &sp); got == nil || got.Source != "browser" {
		t.Fatalf("shown track beat a higher source: %+v", got)
	}
	// A blocked shown track cannot hold the card.
	if got := ArbitrateKeeping([]Track{a, b}, order, []string{"chrome"}, &b); got == nil || got.Title != "tab a" {
		t.Fatalf("blocked shown track kept the card: %+v", got)
	}
	// Two sessions with no AppID are not treated as the same player.
	anon1 := Track{Source: "generic", Title: "x", Playing: true}
	anon2 := Track{Source: "generic", Title: "y", Playing: true}
	prev := Track{Source: "generic", Title: "old", Playing: true}
	if got := ArbitrateKeeping([]Track{anon1, anon2}, order, nil, &prev); got == nil || got.Title != "x" {
		t.Fatalf("empty AppID matched as the same player: %+v", got)
	}
}
