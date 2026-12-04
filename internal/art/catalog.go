//go:build windows

package art

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	DefaultCountry        = "US"
	YouTubeSymbolURL      = "https://raw.githubusercontent.com/mariyaholic/yozora/main/assets/presence/youtube.png"
	YouTubeMusicSymbolURL = "https://raw.githubusercontent.com/mariyaholic/yozora/main/assets/presence/youtube-music.png"
	TwitchSymbolURL       = "https://raw.githubusercontent.com/mariyaholic/yozora/main/assets/presence/twitch.png"
)

var (
	youtubeID   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	twitchLogin = regexp.MustCompile(`^[a-z0-9_]{3,25}$`)
)

func CountryCode(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexAny(s, "-_"); i >= 0 {
		s = s[i+1:]
	}
	if len(s) != 2 || strings.ContainsFunc(s, func(c rune) bool { return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') }) {
		return ""
	}
	return strings.ToUpper(s)
}

func (r *Resolver) SetCountry(c string) {
	if c = CountryCode(c); c == "" {
		c = DefaultCountry
	}
	r.mu.Lock()
	r.country = c
	r.mu.Unlock()
}
func (r *Resolver) Country() string { r.mu.Lock(); defer r.mu.Unlock(); return r.country }

func foldBracketed(s string, keep func(rune) bool) string {
	var b strings.Builder
	depth := 0
	for _, c := range s {
		switch {
		case c == '(' || c == '[' || c == '（':
			depth++
		case c == ')' || c == ']' || c == '）':
			depth = max(0, depth-1)
		case depth == 0 && keep(c):
			b.WriteRune(c)
		}
	}
	return b.String()
}

func normalizeName(s string) string {
	return foldBracketed(strings.ToLower(s), func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) })
}
func stripBracketedText(s string) string {
	return strings.Join(strings.Fields(foldBracketed(s, func(rune) bool { return true })), " ")
}
func sameTitle(a, b string) bool { a, b = normalizeName(a), normalizeName(b); return a != "" && a == b }

func sameArtist(a, b string) bool {
	a, b = normalizeName(a), normalizeName(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return len([]rune(a)) >= 3 && strings.Contains(b, a)
}

func primaryArtistName(s string) string {
	s = stripBracketedText(strings.TrimSuffix(strings.TrimSpace(s), " - Topic"))
	lower, cut := strings.ToLower(s), len(s)
	for _, sep := range []string{", ", " & ", " feat. ", " feat ", " ft. ", " ft ", "; ", " / ", " x ", " × "} {
		if idx := strings.Index(lower, sep); idx > 0 && idx < cut {
			cut = idx
		}
	}
	return strings.TrimSpace(s[:cut])
}

func cleanCatalogTerm(title, artist string) string {
	bt := stripBracketedText(title)
	if bt == "" {
		bt = strings.TrimSpace(title)
	}
	return strings.TrimSpace(bt + " " + primaryArtistName(artist))
}

func (r *Resolver) deezerArt(t Track) Lookup {
	if strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.Artist) == "" {
		return Lookup{}
	}
	key := keyOf("deezer", t.Title, t.Artist)
	if l, ok := r.cachedLookup(key); ok {
		return l
	}
	l, ok := r.queryDeezer(t.Artist, t.Title, t)
	if !ok {
		return Lookup{}
	}
	if l.ImageURL == "" {
		pa, bt := primaryArtistName(t.Artist), stripBracketedText(t.Title)
		if pa != "" && bt != "" && (pa != strings.TrimSpace(t.Artist) || bt != strings.TrimSpace(t.Title)) {
			if l, ok = r.queryDeezer(pa, bt, t); !ok {
				return Lookup{}
			}
		}
	}
	r.remember(key, l)
	return l
}

func (r *Resolver) queryDeezer(artist, title string, orig Track) (Lookup, bool) {
	clean := func(s string) string { return strings.ReplaceAll(s, `"`, " ") }
	q := url.Values{"q": {`artist:"` + clean(artist) + `" track:"` + clean(title) + `"`}, "limit": {"5"}}
	var out struct {
		Data []struct {
			Title  string `json:"title"`
			Artist struct {
				Name string `json:"name"`
			} `json:"artist"`
			Album struct {
				CoverXL  string `json:"cover_xl"`
				CoverBig string `json:"cover_big"`
			} `json:"album"`
		} `json:"data"`
	}
	if !r.getJSON(r.deezerURL+"?"+q.Encode(), "deezer", &out) {
		return Lookup{}, false
	}
	for _, d := range out.Data {
		if !sameTitle(d.Title, orig.Title) || !sameArtist(d.Artist.Name, orig.Artist) {
			continue
		}
		img := d.Album.CoverXL
		if img == "" {
			img = d.Album.CoverBig
		}
		if u, err := url.Parse(img); err == nil && u.Scheme == "https" {
			return Lookup{ImageURL: img, Via: "deezer"}, true
		}
	}
	return Lookup{}, true
}

func (r *Resolver) probeStatus(method, u string, timeout time.Duration, noRedirect bool) (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, false
	}
	cl := r.httpClient
	if noRedirect {
		c := *r.httpClient
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		cl = &c
	}
	resp, err := cl.Do(req)
	if err != nil {
		return 0, false
	}
	resp.Body.Close()
	return resp.StatusCode, true
}

func YouTubeThumbnail(id string, exists func(string) bool) (string, string) {
	if youtubeID.MatchString(id) {
		for _, name := range []string{"mqdefault.jpg", "hqdefault.jpg", "sddefault.jpg", "0.jpg"} {
			if u := "https://i.ytimg.com/vi/" + id + "/" + name; exists(u) {
				return u, "youtube"
			}
		}
	}
	return YouTubeSymbolURL, "symbol"
}

func (r *Resolver) YouTubeThumbnail(id string) (string, string) {
	checkURL := func(u string) bool {
		if code, ok := r.probeStatus(http.MethodHead, u, 2*time.Second, false); ok {
			if code == http.StatusOK {
				return true
			}
			if code != http.StatusMethodNotAllowed && code != http.StatusNotImplemented {
				return false
			}
		}
		code, ok := r.probeStatus(http.MethodGet, u, 2*time.Second, false)
		return ok && code == http.StatusOK
	}
	if res, via := YouTubeThumbnail(id, checkURL); via == "youtube" {
		return res, via
	}
	if youtubeID.MatchString(id) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.youtube.com/oembed?url=https://www.youtube.com/watch?v="+id+"&format=json", nil); err == nil {
			if resp, err := r.httpClient.Do(req); err == nil {
				defer resp.Body.Close()
				var oe struct {
					ThumbnailURL string `json:"thumbnail_url"`
				}
				if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&oe) == nil {
					if u, err := url.Parse(strings.TrimSpace(oe.ThumbnailURL)); err == nil && u.Scheme == "https" && u.Host != "" {
						return u.String(), "youtube-oembed"
					}
				}
			}
		}
	}
	return YouTubeSymbolURL, "symbol"
}

func TwitchPreviewURL(login string) string {
	return "https://static-cdn.jtvnw.net/previews-ttv/live_user_" + login + "-640x360.jpg"
}

func TwitchThumbnail(login string, live func(string) bool) (string, string) {
	if twitchLogin.MatchString(login) {
		if u := TwitchPreviewURL(login); live(u) {
			return u, "twitch"
		}
	}
	return TwitchSymbolURL, "symbol"
}

func (r *Resolver) TwitchThumbnail(login string) (string, string) {
	return TwitchThumbnail(login, func(u string) bool {
		code, ok := r.probeStatus(http.MethodHead, u, 3*time.Second, true)
		return ok && code == http.StatusOK
	})
}
