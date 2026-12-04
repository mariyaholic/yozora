//go:build windows

package localplayer

import (
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"uika-resonance/internal/player"
)

var (
	user32, kernel32 = syscall.NewLazyDLL("user32.dll"), syscall.NewLazyDLL("kernel32.dll")
	enumMu           sync.Mutex
	enumState        struct {
		smtcMap map[string]bool
		tracks  []player.Track
		now     time.Time
	}
	enumCB = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		if v, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); v == 0 {
			return 1
		}
		var buf [512]uint16
		n, _, _ := user32.NewProc("GetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		title := strings.TrimSpace(syscall.UTF16ToString(buf[:n]))
		if n == 0 || title == "" {
			return 1
		}
		var pid uint32
		user32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 {
			return 1
		}
		hProc, _, _ := kernel32.NewProc("OpenProcess").Call(0x1000, 0, uintptr(pid))
		if hProc == 0 {
			return 1
		}
		var pathBuf [1024]uint16
		size := uint32(len(pathBuf))
		ret, _, _ := kernel32.NewProc("QueryFullProcessImageNameW").Call(hProc, 0, uintptr(unsafe.Pointer(&pathBuf[0])), uintptr(unsafe.Pointer(&size)))
		kernel32.NewProc("CloseHandle").Call(hProc)
		if ret == 0 {
			return 1
		}
		exe := exeBase(syscall.UTF16ToString(pathBuf[:size]))
		if enumState.smtcMap[exe] {
			return 1
		}
		if name, artist, trackTitle, playing, ok := ParseWindowTitle(exe, title); ok && !enumState.smtcMap[strings.ToLower(name)] {
			enumState.tracks = append(enumState.tracks, player.Track{
				Source: "generic", AppID: exe, Player: name, Title: trackTitle, Artist: artist, Playing: playing, LastUpdated: enumState.now,
			})
		}
		return 1
	})
)

func Enumerate(smtcActive []player.Track) []player.Track {
	smtcMap := make(map[string]bool, len(smtcActive)*2)
	for _, t := range smtcActive {
		if t.AppID != "" {
			smtcMap[exeBase(t.AppID)], smtcMap[strings.ToLower(t.AppID)] = true, true
		}
		if t.Player != "" {
			smtcMap[strings.ToLower(t.Player)] = true
		}
	}
	enumMu.Lock()
	defer enumMu.Unlock()
	enumState.smtcMap, enumState.tracks, enumState.now = smtcMap, nil, time.Now()
	user32.NewProc("EnumWindows").Call(enumCB, 0)
	out := enumState.tracks
	enumState.smtcMap, enumState.tracks = nil, nil
	return out
}
