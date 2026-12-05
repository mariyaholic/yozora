//go:build windows

package player

import (
	"slices"
	"strings"
	"time"
)

type Track struct {
	Source, Service, VideoID, Channel, AppID, Player string
	Title, Artist, Album                             string
	TrackNumber                                      int32
	Playing                                          bool
	PositionSec, DurationSec                         float64
	LastUpdated                                      time.Time
	ArtURL, ListenURL                                string
	Thumb                                            func() ([]byte, error)
}

func (t Track) ElapsedSec(now time.Time) float64 {
	if t.Playing && !t.LastUpdated.IsZero() {
		return t.PositionSec + max(now.Sub(t.LastUpdated).Seconds(), 0)
	}
	return t.PositionSec
}

func (t Track) Identity() string {
	return strings.Join([]string{t.Source, t.Title, t.Artist, t.Album}, "\x00")
}

func (t Track) IdentityPlaying() string {
	if t.Playing {
		return t.Identity() + "\x00y"
	}
	return t.Identity() + "\x00p"
}

func IsBlocked(t Track, blocked []string) bool {
	app, src, svc := strings.ToLower(t.AppID), fold(t.Source), fold(t.Service)
	for _, b := range blocked {
		f := fold(b)
		reserved := f == "youtube" || f == "youtubemusic" || f == "youtube_tabs" || f == "twitch"
		if f != "" && (f == src || f == svc || (!reserved && strings.Contains(app, f))) {
			return true
		}
	}
	return false
}

func Arbitrate(tracks []Track, order, blocked []string) *Track {
	return ArbitrateKeeping(tracks, order, blocked, nil)
}

// ArbitrateKeeping picks the track to show: playing beats paused, then the
// source order decides. Tracks tied on both (two browser tabs, two local
// players) would otherwise go to whichever session Windows lists first, an
// order that changes as sessions update, so among them the shown track stays:
// first the same track, then the same player. shown may be nil.
func ArbitrateKeeping(tracks []Track, order, blocked []string, shown *Track) *Track {
	best, bestKey, bestStay := -1, [2]int{}, 0
	for i := range tracks {
		if IsBlocked(tracks[i], blocked) || strings.TrimSpace(tracks[i].Title) == "" {
			continue
		}
		p := slices.Index(order, tracks[i].Source)
		if p < 0 {
			p = len(order) + 1
		}
		playing := 0
		if tracks[i].Playing {
			playing = 1
		}
		key, stay := [2]int{playing, -p}, staysShown(tracks[i], shown)
		if best < 0 || key[0] > bestKey[0] || (key[0] == bestKey[0] && (key[1] > bestKey[1] || (key[1] == bestKey[1] && stay > bestStay))) {
			best, bestKey, bestStay = i, key, stay
		}
	}
	if best < 0 {
		return nil
	}
	return &tracks[best]
}

// staysShown ranks how closely t continues the shown track: 2 for the same
// track, 1 for the same player, 0 otherwise.
func staysShown(t Track, shown *Track) int {
	switch {
	case shown == nil:
		return 0
	case t.Identity() == shown.Identity():
		return 2
	case t.Source == shown.Source && t.AppID != "" && strings.EqualFold(t.AppID, shown.AppID) && t.Player == shown.Player:
		return 1
	}
	return 0
}

type HiddenRule struct {
	Artist string `toml:"artist" json:"artist"`
	Title  string `toml:"title" json:"title"`
}

func fold(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (r HiddenRule) Usable() bool {
	return strings.Trim(strings.TrimSpace(r.Artist), "*\t ") != "" || strings.Trim(strings.TrimSpace(r.Title), "*\t ") != ""
}

func (r HiddenRule) Same(o HiddenRule) bool {
	return fold(r.Artist) == fold(o.Artist) && fold(r.Title) == fold(o.Title)
}

func (r HiddenRule) Matches(t Track) bool {
	return r.Usable() &&
		(fold(r.Artist) == "" || globMatch(fold(r.Artist), fold(t.Artist))) &&
		(fold(r.Title) == "" || globMatch(fold(r.Title), fold(t.Title)))
}

func IsHidden(t Track, rules []HiddenRule) bool { return len(MatchingHiddenRules(t, rules)) > 0 }

func MatchingHiddenRules(t Track, rules []HiddenRule) []HiddenRule {
	var out []HiddenRule
	for _, r := range rules {
		if r.Matches(t) {
			out = append(out, r)
		}
	}
	return out
}

func globMatch(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(s, mid)
		if i < 0 {
			return false
		}
		s = s[i+len(mid):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}
