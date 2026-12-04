package localplayer

import "strings"

var (
	knownPlayers = map[string]string{
		"vlc.exe": "VLC", "wmplayer.exe": "Windows Media Player", "mpc-hc64.exe": "MPC-HC", "mpc-hc.exe": "MPC-HC",
		"mpc-be64.exe": "MPC-BE", "mpc-be.exe": "MPC-BE", "mpv.exe": "MPV", "mpvnet.exe": "MPV.net",
		"potplayermini64.exe": "PotPlayer", "potplayermini.exe": "PotPlayer", "winamp.exe": "Winamp", "wacup.exe": "WACUP",
		"foobar2000.exe": "foobar2000", "aimp.exe": "AIMP", "musicbee.exe": "MusicBee", "strawberry.exe": "Strawberry",
		"clementine.exe": "Clementine", "audacious.exe": "Audacious", "dopamine.exe": "Dopamine", "qmmp.exe": "qmmp", "kodi.exe": "Kodi",
	}
	playerSuffixes = []string{
		" - VLC media player", " - Windows Media Player", " - Media Player Classic Home Cinema", " - Media Player Classic",
		" - MPC-HC", " - MPC-BE", " - mpv.net", " - mpv", " - PotPlayer", " - Winamp", " - WACUP", " - foobar2000",
		" - AIMP", " - MusicBee", " - Strawberry", " - Clementine", " - Audacious", " - Dopamine", " - qmmp", " - Kodi",
	}
	mediaExts = []string{".mp3", ".flac", ".m4a", ".opus", ".ogg", ".wav", ".wma", ".aac", ".mkv", ".mp4", ".avi", ".webm", ".mov", ".m4v", ".ts", ".m3u", ".m3u8"}
)

func exeBase(exe string) string {
	s := strings.ToLower(strings.TrimSpace(exe))
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		return s[i+1:]
	}
	return s
}

func IsKnownPlayerExe(exe string) bool { _, ok := knownPlayers[exeBase(exe)]; return ok }

func stripMediaExt(s string) string {
	lower := strings.ToLower(s)
	for _, ext := range mediaExts {
		if strings.HasSuffix(lower, ext) {
			return strings.TrimSpace(s[:len(s)-len(ext)])
		}
	}
	return s
}

func ParseWindowTitle(exe, title string) (playerName, artist, trackTitle string, playing, ok bool) {
	playerName, ok = knownPlayers[exeBase(exe)]
	trimmed := strings.TrimSpace(title)
	if !ok || trimmed == "" {
		return "", "", "", false, false
	}
	playing = true
	for _, stop := range []string{" [stopped]", " (stopped)", " - stopped"} {
		if strings.HasSuffix(strings.ToLower(trimmed), stop) {
			return "", "", "", false, false
		}
	}
	for _, pause := range []string{" [paused]", " (paused)", " - paused"} {
		if strings.HasSuffix(strings.ToLower(trimmed), pause) {
			playing, trimmed = false, strings.TrimSpace(trimmed[:len(trimmed)-len(pause)])
		}
	}
	for _, sfx := range playerSuffixes {
		if strings.HasSuffix(strings.ToLower(trimmed), strings.ToLower(sfx)) {
			trimmed = strings.TrimSpace(trimmed[:len(trimmed)-len(sfx)])
		}
	}
	if i := strings.Index(strings.ToLower(trimmed), " [foobar2000"); i > 0 {
		trimmed = strings.TrimSpace(trimmed[:i])
	}
	lower := strings.ToLower(trimmed)
	if lower == "" || lower == strings.ToLower(playerName) || lower == "vlc media player" || lower == "windows media player" {
		return "", "", "", false, false
	}
	if len(trimmed) > 3 && trimmed[0] >= '0' && trimmed[0] <= '9' {
		if idx := strings.Index(trimmed, ". "); idx > 0 && idx < 5 {
			trimmed = strings.TrimSpace(trimmed[idx+2:])
		}
	}
	trimmed = stripMediaExt(trimmed)
	if a, b, found := strings.Cut(trimmed, " - "); found {
		artist, trackTitle = strings.TrimSpace(a), stripMediaExt(strings.TrimSpace(b))
	} else {
		trackTitle = trimmed
	}
	return playerName, artist, trackTitle, playing, trackTitle != ""
}
