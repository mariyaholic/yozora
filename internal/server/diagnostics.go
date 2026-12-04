//go:build windows

package server

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"uika-resonance/internal/config"
	"uika-resonance/internal/player"
	"uika-resonance/internal/presence"
)

type diagInput struct {
	Version, OSBuild string
	Status           presence.Status
	Cfg              *config.Config
}

var (
	userPath  = regexp.MustCompile(`(?i)([a-z]:)?[\\/]+users[\\/]+[^\\/"']+(?:[\\/][^\s"']*)?`)
	urlQuery  = regexp.MustCompile(`\?[^\s"']*`)
	longToken = regexp.MustCompile(`[A-Za-z0-9_\-.~+/=]{32,}`)
	bigNumber = regexp.MustCompile(`\b\d{15,}\b`)
	spaces    = regexp.MustCompile(`\s+`)
)

func redactError(msg string, secrets ...string) string {
	msg = userPath.ReplaceAllString(msg, `%USERPROFILE%`)
	if name := os.Getenv("USERNAME"); len(name) >= 3 {
		msg = strings.ReplaceAll(msg, name, "<user>")
	}
	for _, s := range secrets {
		if s = strings.TrimSpace(s); len([]rune(s)) >= 2 {
			msg = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(s)).ReplaceAllLiteralString(msg, "<track>")
		}
	}
	msg = spaces.ReplaceAllString(strings.TrimSpace(bigNumber.ReplaceAllString(longToken.ReplaceAllString(urlQuery.ReplaceAllString(msg, "?..."), "<redacted>"), "<id>")), " ")
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "..."
	}
	return msg
}

func buildDiagnostics(in diagInput) string {
	st, discord, lastErr := in.Status, "not running", "none"
	if st.Connected {
		discord = "connected"
	}
	if st.LastErr != "" {
		lastErr = redactError(st.LastErr, st.Title, st.Artist, st.Album)
	}
	var enabled []string
	for _, key := range append(slices.Clone(in.Cfg.Sources.Order), config.ToggleKeys...) {
		if !slices.Contains(enabled, key) && !player.IsBlocked(player.Track{Source: key}, in.Cfg.Sources.Blocked) {
			enabled = append(enabled, key)
		}
	}
	or := func(s string) string {
		if s == "" {
			return "unknown"
		}
		return s
	}
	return fmt.Sprintf("Yozora diagnostics\nVersion: %s\nWindows: %s\nSource: %s\nArtwork route: %s\nDiscord: %s\nLast error: %s\nEnabled sources: %s\nTheme: %s\n",
		or(in.Version), or(in.OSBuild), or(st.Source), or(st.Via), discord, lastErr, or(strings.Join(enabled, ", ")), or(in.Cfg.UI.Theme))
}

// windowsBuild reads the true OS version; GetVersionEx lies to apps without a manifest.
func windowsBuild() string {
	proc := syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")
	if proc.Find() != nil {
		return ""
	}
	var v struct {
		size, major, minor, build, platform uint32
		csd                                 [128]uint16
	}
	v.size = uint32(unsafe.Sizeof(v))
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&v))); r != 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.build)
}

var osBuild = windowsBuild
