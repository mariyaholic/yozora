//go:build windows

package browserwin

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	ErrUIABusy         = errors.New("UIA busy")
	ErrOmniboxFocused  = errors.New("UIA omnibox focused or unavailable")
	notificationPrefix = regexp.MustCompile(`^\(\d{1,3}\+?\) `)
	profileSuffix      = regexp.MustCompile(`( - YouTube(?: Music)?(?: and \d+ more pages?)?) - .+$`)
	twitchProfile      = regexp.MustCompile(`( - Twitch(?: and \d+ more pages?)?) - [^-]+$`)
	morePages          = regexp.MustCompile(` and \d+ more pages?$`)
	multiSpace         = regexp.MustCompile(`\s+`)
	watchID            = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	twitchLogin        = regexp.MustCompile(`^[A-Za-z0-9_]{3,25}$`)
	titleCleanReplacer = strings.NewReplacer("\u00a0", " ", "\u200b", "", "\u200c", "", "\u200d", "", "\ufeff", "")
	browserSuffixes    = []string{
		" - Microsoft Edge Canary", " - Microsoft Edge Dev", " - Microsoft Edge Beta", " - Microsoft Edge",
		" - Google Chrome Canary", " - Google Chrome Dev", " - Google Chrome Beta", " - Google Chrome",
		" - Chromium", " - Brave", " - Opera GX", " - Opera", " - Vivaldi", " - Arc",
		" \u2014 Mozilla Firefox Private Browsing", " - Mozilla Firefox Private Browsing",
		" \u2014 Mozilla Firefox", " - Mozilla Firefox",
		" \u2014 Zen Browser", " - Zen Browser", " \u2014 Zen", " - Zen",
		" \u2014 Floorp", " - Floorp", " \u2014 LibreWolf", " - LibreWolf", " \u2014 Waterfox", " - Waterfox",
	}
	audioTabSuffixes = []string{" - Audio playing", " - Playing audio", " (Audio playing)", " (Playing audio)"}
	twitchReserved   = map[string]bool{
		"directory": true, "videos": true, "settings": true, "search": true, "downloads": true,
		"jobs": true, "p": true, "turbo": true, "subscriptions": true, "inventory": true,
		"wallet": true, "drops": true, "friends": true, "messages": true, "following": true,
		"prime": true, "store": true, "login": true, "signup": true, "moderator": true,
		"popout": true, "clips": true, "collections": true, "u": true, "team": true,
	}
)

func cleanTitleText(title string) string {
	title = strings.TrimSpace(multiSpace.ReplaceAllString(titleCleanReplacer.Replace(title), " "))
	for trimmed := true; trimmed; {
		trimmed = false
		for _, pfx := range []string{"▶ ", "🔊 ", "🔇 "} {
			if rest, ok := strings.CutPrefix(title, pfx); ok {
				title, trimmed = strings.TrimSpace(rest), true
			}
		}
	}
	return title
}

func StripBrowserDecoration(title string) string {
	title = cleanTitleText(title)
	for _, sfx := range browserSuffixes {
		if rest, ok := strings.CutSuffix(title, sfx); ok {
			title = rest
			if strings.HasPrefix(sfx, " - Microsoft Edge") {
				title = profileSuffix.ReplaceAllString(title, "${1}")
			}
			break
		}
		if i := strings.LastIndex(title, sfx+" - "); i > 0 {
			title = title[:i]
			break
		}
	}
	title = morePages.ReplaceAllString(title, "")
	return strings.TrimSpace(notificationPrefix.ReplaceAllString(title, ""))
}

func MatchYouTubeTitle(titles []string, smtcTitle string) (int, int) {
	if svc, idx, cnt := MatchBrowserService(titles, smtcTitle); svc == "youtube" {
		return idx, cnt
	}
	return -1, 0
}

func MatchBrowserService(titles []string, smtcTitle string) (string, int, int) {
	smtcNorm := cleanTitleText(smtcTitle)
	if smtcNorm == "" {
		return "", -1, 0
	}
	ytIdx, ytCount, ytmIdx, ytmCount := -1, 0, -1, 0
	for i, title := range titles {
		switch StripBrowserDecoration(title) {
		case smtcNorm + " - YouTube":
			ytIdx, ytCount = i, ytCount+1
		case smtcNorm + " - YouTube Music":
			ytmIdx, ytmCount = i, ytmCount+1
		}
	}
	for _, c := range []struct {
		svc      string
		idx, cnt int
	}{{"youtube", ytIdx, ytCount}, {"youtubemusic", ytmIdx, ytmCount}} {
		if c.cnt > 0 {
			if c.cnt != 1 {
				c.idx = -1
			}
			return c.svc, c.idx, c.cnt
		}
	}
	return "", -1, 0
}

func MatchYouTubeTabName(names []string, smtcTitle string) bool {
	svc, audio, ok := MatchTabService(names, smtcTitle)
	return ok && audio && svc == "youtube"
}

func MatchTabService(names []string, smtcTitle string) (string, bool, bool) {
	smtcNorm := cleanTitleText(smtcTitle)
	if smtcNorm == "" {
		return "", false, false
	}
	targets, pausedSvc := map[string]string{smtcNorm + " - YouTube": "youtube", smtcNorm + " - YouTube Music": "youtubemusic"}, ""
	for _, raw := range names {
		trim := strings.TrimSpace(raw)
		hasAudio := strings.HasPrefix(trim, "▶ ") || strings.HasPrefix(trim, "🔊 ")
		base := StripBrowserDecoration(raw)
		for _, sfx := range audioTabSuffixes {
			if idx := strings.Index(base, sfx); idx >= 0 {
				if rest := base[idx+len(sfx):]; rest == "" || strings.HasPrefix(rest, " - ") {
					base, hasAudio = strings.TrimSpace(base[:idx]), true
					break
				}
			}
		}
		if svc, ok := targets[base]; ok {
			if hasAudio {
				return svc, true, true
			}
			if pausedSvc == "" {
				pausedSvc = svc
			}
		}
	}
	return pausedSvc, false, pausedSvc != ""
}

func MatchTwitchTitle(titles []string, smtcTitle, smtcArtist string) (index, count int) {
	index = -1
	if smtcTitle == "" {
		return
	}
	for i, title := range titles {
		stripped := StripBrowserDecoration(title)
		if strings.HasSuffix(stripped, " - YouTube") {
			continue
		}
		if !strings.HasSuffix(stripped, " - Twitch") {
			stripped = morePages.ReplaceAllString(twitchProfile.ReplaceAllString(stripped, "${1}"), "")
		}
		if page, ok := strings.CutSuffix(stripped, " - Twitch"); ok && page != "" && (page == smtcTitle || smtcTitle == page+" - Twitch" || (smtcArtist != "" && strings.EqualFold(page, smtcArtist))) {
			index, count = i, count+1
		}
	}
	if count != 1 {
		index = -1
	}
	return
}

func parseWebURL(raw string) (*url.URL, bool) {
	if raw = strings.TrimSpace(raw); raw == "" {
		return nil, false
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	return u, err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil
}

func ParseYouTubeWatchID(raw string) (string, bool) {
	u, ok := parseWebURL(raw)
	if !ok {
		return "", false
	}
	switch strings.ToLower(u.Host) {
	case "youtu.be":
		if seg := strings.Trim(u.Path, "/"); watchID.MatchString(seg) {
			return seg, true
		}
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if u.Path == "/watch" {
			q, err := url.ParseQuery(u.RawQuery)
			if err != nil {
				return "", false
			}
			id := ""
			for _, v := range q["v"] {
				if !watchID.MatchString(v) || (id != "" && id != v) {
					return "", false
				}
				id = v
			}
			return id, id != ""
		}
		for _, pfx := range []string{"/shorts/", "/live/", "/embed/"} {
			if rest, ok := strings.CutPrefix(u.Path, pfx); ok {
				seg, _, _ := strings.Cut(strings.Trim(rest, "/"), "/")
				if watchID.MatchString(seg) {
					return seg, true
				}
			}
		}
	}
	return "", false
}

func ParseTwitchChannel(raw string) (string, bool) {
	u, ok := parseWebURL(raw)
	if !ok {
		return "", false
	}
	switch strings.ToLower(u.Host) {
	case "twitch.tv", "www.twitch.tv", "m.twitch.tv":
		if login := strings.ToLower(strings.Trim(u.Path, "/")); twitchLogin.MatchString(login) && !twitchReserved[login] {
			return login, true
		}
	}
	return "", false
}
