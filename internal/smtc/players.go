//go:build windows

package smtc

import (
	"path"
	"strings"
	"unicode"
)

const (
	SourceAppleMusic   = "applemusic"
	SourceSpotify      = "spotify"
	SourceYouTubeMusic = "youtubemusic"
	SourceBrowser      = "browser"
	SourceGeneric      = "generic"
)

type knownPlayer struct {
	source, name  string
	ids, contains []string
}

var knownPlayers = []knownPlayer{
	{SourceYouTubeMusic, "YouTube Music", []string{"music.youtube.com-5929f88e_vezhnr0wkvrcy", "com.github.th-ch.youtube-music", "com.squirrel.youtube_music_desktop_app.youtube-music-desktop-app", "youtube music.exe", "youtube-music-desktop-app.exe"}, []string{"_crx_cinhimbnkkaeohfgghhklpknlkffjgod"}},
	{SourceAppleMusic, "Apple Music", []string{"appleinc.applemusicwin_nzyj5cx40ttqa", "applemusic.exe", "music.apple.com-a5f611c_7vh1tm7h3g5s0"}, nil},
	{SourceGeneric, "Apple TV", []string{"appleinc.appletvwin_nzyj5cx40ttqa"}, nil},
	{SourceGeneric, "iTunes", []string{"itunes.exe"}, nil},
	{SourceSpotify, "Spotify", []string{"spotify.exe", "spotifyab.spotifymusic_zpdnekdrzrea0"}, nil},
	{SourceGeneric, "Tidal", []string{"tidal.exe", "com.squirrel.tidal.tidal", "wimpmusic.27241e05630ea_kn85bz84x7te4"}, nil},
	{SourceGeneric, "Deezer", []string{"deezer.exe", "com.deezer.deezer-desktop", "deezer.62021768415af_q7m17pa7q8kj0"}, nil},
	{SourceGeneric, "Qobuz", []string{"qobuz.exe", "com.squirrel.qobuz.qobuz"}, nil},
	{SourceGeneric, "Amazon Music", []string{"amazon music.exe", "amazonmobilellc.amazonmusic_kc6t79cpj4tp0", "music.amazon.com-a4232aae_pwn81ww419gp8"}, nil},
	{SourceGeneric, "Plexamp", []string{"plexamp.exe", "com.plexapp.plexamp"}, nil},
	{SourceGeneric, "Cider", []string{"cider.exe", "sh.cider.client"}, nil},
	{SourceGeneric, "Jellyfin", []string{"jellyfin.exe", "org.jellyfin.desktop"}, nil},
	{SourceGeneric, "foobar2000", []string{"foobar2000.exe", "resolute.foobar2000_cg7j1awqsza28", "resolute.foobar2000modern_cg7j1awqsza28"}, nil},
	{SourceGeneric, "MusicBee", []string{"musicbee.exe", "50072stevenmayall.musicbee_kcr266et74avj"}, nil},
	{SourceGeneric, "AIMP", []string{"aimp.exe", "aimpsmtc.exe", "nimigames68.aimpsmtc"}, nil},
	{SourceGeneric, "VLC", []string{"vlc.exe", "videolan.vlc_paz6r1rewnh0a"}, nil},
	{SourceGeneric, "Media Player", []string{"microsoft.zunemusic_8wekyb3d8bbwe"}, nil},
	{SourceGeneric, "Films & TV", []string{"microsoft.zunevideo_8wekyb3d8bbwe"}, nil},
	{SourceGeneric, "Windows Media Player", []string{"wmplayer.exe", "microsoft.windows.mediaplayer32"}, nil},
	{SourceGeneric, "MPC-HC", []string{"mpc-hc64.exe", "mpc-hc.exe"}, nil},
	{SourceGeneric, "MPC-BE", []string{"mpc-be64.exe", "mpc-be.exe"}, nil},
	{SourceGeneric, "MPV", []string{"mpv.exe", "mpvnet.exe"}, nil},
	{SourceGeneric, "PotPlayer", []string{"potplayermini64.exe", "potplayermini.exe"}, nil},
	{SourceGeneric, "Winamp", []string{"winamp.exe", "wacup.exe"}, nil},
	{SourceGeneric, "Dopamine", []string{"dopamine.exe"}, nil},
	{SourceGeneric, "Strawberry", []string{"strawberry.exe"}, nil},
	{SourceGeneric, "Clementine", []string{"clementine.exe"}, nil},
	{SourceGeneric, "Audacious", []string{"audacious.exe"}, nil},
	{SourceGeneric, "qmmp", []string{"qmmp.exe"}, nil},
	{SourceGeneric, "Kodi", []string{"kodi.exe"}, nil},
	{SourceBrowser, "Microsoft Edge", []string{"msedge", "msedgebeta", "msedgedev", "msedgecanary", "msedge.exe", "microsoft.microsoftedge_8wekyb3d8bbwe"}, nil},
	{SourceBrowser, "Google Chrome", []string{"chrome", "chromebeta", "chromedev", "chromecanary", "chrome.exe"}, nil},
	{SourceBrowser, "Chromium", []string{"chromium", "chromium.exe"}, nil},
	{SourceBrowser, "Brave", []string{"brave", "brave.exe"}, nil},
	{SourceBrowser, "Opera", []string{"opera", "operagx", "opera.exe"}, nil},
	{SourceBrowser, "Vivaldi", []string{"vivaldi", "vivaldi.exe"}, nil},
	{SourceBrowser, "Arc", []string{"thebrowsercompany.arc_ttt1ap7aakyb4", "arc.exe"}, nil},
	{SourceBrowser, "Firefox", []string{"firefox.exe", "308046b0af4a39cb", "6f193ccc56814779", "mozilla.firefox_n80bbvh6b1yt2"}, nil},
}

func Classify(appID string) string {
	if p := lookup(appID); p != nil {
		return p.source
	}
	return SourceGeneric
}

func FriendlyName(appID string) string {
	if p := lookup(appID); p != nil {
		return p.name
	}
	return fallbackName(appID)
}

func lookup(appID string) *knownPlayer {
	a := strings.ToLower(strings.TrimSpace(appID))
	if a == "" {
		return nil
	}
	base := a
	if idx := strings.LastIndexAny(a, `/\`); idx >= 0 {
		base = a[idx+1:]
	}
	family, _, packaged := strings.Cut(a, "!")
	for i := range knownPlayers {
		p := &knownPlayers[i]
		for _, c := range p.contains {
			if strings.Contains(a, c) {
				return p
			}
		}
		for _, id := range p.ids {
			if (strings.HasSuffix(id, ".exe") && base == id) || (!strings.HasSuffix(id, ".exe") && (a == id || (packaged && family == id) || (len(a) > len(id) && strings.HasPrefix(a, id) && (a[len(id)] == '.' || a[len(id)] == '!')))) {
				return p
			}
		}
	}
	return nil
}

func fallbackName(appID string) string {
	id, name := strings.TrimSpace(appID), ""
	if strings.HasSuffix(strings.ToLower(id), ".exe") {
		name = path.Base(strings.ReplaceAll(id, `\`, "/"))
		name = name[:len(name)-4]
	} else {
		family, app, _ := strings.Cut(id, "!")
		pkg, _, _ := strings.Cut(family, "_")
		name = pkg[strings.LastIndex(pkg, ".")+1:]
		if (opaque(name) || name == "") && app != "" && !strings.EqualFold(app, "app") {
			name = app
			if i := strings.LastIndex(app, "."); i >= 0 && i+1 < len(app) {
				name = app[i+1:]
			}
		}
	}
	if name = tidy(name); name == "" || opaque(name) {
		return "Media Player"
	}
	return name
}

func opaque(s string) bool {
	if len(s) < 6 {
		return false
	}
	digits := 0
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits++
		} else if !((r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return digits > 0
}

func tidy(s string) string {
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(s))
	for i, w := range words {
		if w == strings.ToLower(w) {
			r := []rune(w)
			r[0] = unicode.ToUpper(r[0])
			words[i] = string(r)
		}
	}
	return strings.Join(words, " ")
}
