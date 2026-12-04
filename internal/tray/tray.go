//go:build windows

package tray

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

//go:embed yozora-tray.ico
var trayICO []byte

var (
	modUser32         = syscall.NewLazyDLL("user32.dll")
	modShell          = syscall.NewLazyDLL("shell32.dll")
	modKernel32       = syscall.NewLazyDLL("kernel32.dll")
	procDestroyWindow = modUser32.NewProc("DestroyWindow")
	procPostMessageW  = modUser32.NewProc("PostMessageW")
	panels            sync.Map
)

const (
	trayClassName  = "YozoraTrayHost"
	trayTooltip    = "Yozora"
	imageIcon      = 1
	iconResource   = 1
	langJapanese   = 0x11
	maxHeaderRunes = 44

	wmAppTray       = 0x8000
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmCommand       = 0x0111
	wmClose         = 0x0010
	wmDestroy       = 0x0002
	wmQuit          = 0x0012
	tpmReturnCmd    = 0x0100
	tpmFlags        = 0x0008 | 0x0020 | 0x0002 | tpmReturnCmd

	cmdOpenPanel   = 1001
	cmdQuit        = 1002
	cmdPauseHour   = 1003
	cmdPauseOpen   = 1004
	cmdResume      = 1005
	cmdHeader      = 1010
	cmdUpdate      = 1011
	cmdHideTrack   = 1012
	cmdUnhideTrack = 1013
	cmdDevProjects = 1014
	cmdSourceBase  = 1100
)

type Actions interface {
	ShowPanel()
	Quit()
}
type Languager interface{ Language() string }
type Controller interface {
	MenuState() State
	PauseFor(time.Duration)
	PauseUntilResumed()
	Resume()
	SetSource(string, bool)
}
type TrackHider interface {
	HideTrack(title, artist string)
	UnhideTrack(title, artist string)
}
type DevProjectToggler interface{ ToggleDevProjectNames() }
type Updater interface {
	UpdateVersion() string
	InstallUpdate()
}

type State struct {
	Title, Artist   string
	Paused          bool
	CanHide, Hidden bool
	Sources         map[string]bool
	DevProjectNames *bool
}

type menuItem struct {
	ID     uintptr
	Labels map[string]string
	run    func(*Panel)
}

var (
	sourceToggles = []struct {
		Key    string
		Labels map[string]string
	}{
		{"youtube", map[string]string{"en": "YouTube", "ja": "YouTube"}},
		{"twitch", map[string]string{"en": "Twitch", "ja": "Twitch"}},
		{"youtube_tabs", map[string]string{"en": "Background Edge tabs", "ja": "バックグラウンドの Edge タブ"}},
	}
	menuItems = []menuItem{
		{cmdOpenPanel, map[string]string{"en": "Open control panel", "ja": "コントロールパネルを開く"}, func(p *Panel) { p.actions.ShowPanel() }},
		{cmdUpdate, map[string]string{"en": "Update to %s", "ja": "%s に更新"}, func(p *Panel) {
			if u, ok := p.actions.(Updater); ok {
				u.InstallUpdate()
			}
		}},
		{cmdHideTrack, map[string]string{"en": "Hide this song", "ja": "この曲を非表示"}, func(p *Panel) {
			if h, ok := p.actions.(TrackHider); ok {
				h.HideTrack(p.menuTrackTitle, p.menuTrackArtist)
			}
		}},
		{cmdUnhideTrack, map[string]string{"en": "Show this song on Discord", "ja": "この曲を Discord に表示"}, func(p *Panel) {
			if h, ok := p.actions.(TrackHider); ok {
				h.UnhideTrack(p.menuTrackTitle, p.menuTrackArtist)
			}
		}},
		{cmdPauseHour, map[string]string{"en": "Pause sharing for 1 hour", "ja": "共有を 1 時間一時停止"}, func(p *Panel) {
			if c := p.controller(); c != nil {
				c.PauseFor(time.Hour)
			}
		}},
		{cmdPauseOpen, map[string]string{"en": "Pause until I resume", "ja": "再開するまで一時停止"}, func(p *Panel) {
			if c := p.controller(); c != nil {
				c.PauseUntilResumed()
			}
		}},
		{cmdResume, map[string]string{"en": "Resume sharing", "ja": "共有を再開"}, func(p *Panel) {
			if c := p.controller(); c != nil {
				c.Resume()
			}
		}},
		{cmdQuit, map[string]string{"en": "Quit Yozora", "ja": "Yozora を終了"}, func(p *Panel) {
			p.actions.Quit()
			p.PostClose()
		}},
	}
	itemShown = map[uintptr]func(State) bool{
		cmdPauseHour:   func(s State) bool { return !s.Paused },
		cmdPauseOpen:   func(s State) bool { return !s.Paused },
		cmdResume:      func(s State) bool { return s.Paused },
		cmdHideTrack:   func(s State) bool { return s.CanHide && !s.Hidden && strings.TrimSpace(s.Title) != "" },
		cmdUnhideTrack: func(s State) bool { return s.CanHide && s.Hidden && strings.TrimSpace(s.Title) != "" },
	}
	nothingPlaying   = map[string]string{"en": "Nothing playing", "ja": "再生中の曲はありません"}
	devProjectLabels = map[string]string{"en": "Show project names", "ja": "プロジェクト名を表示"}
)

func pick(labels map[string]string, lang string) string {
	if l := labels[lang]; l != "" {
		return l
	}
	return labels["en"]
}

func headerLabel(lang string, st State) string {
	title, artist := strings.TrimSpace(st.Title), strings.TrimSpace(st.Artist)
	if title == "" {
		return pick(nothingPlaying, lang)
	}
	if artist != "" {
		title += " \u2013 " + artist
	}
	text := strings.Join(strings.Fields(title), " ")
	if r := []rune(text); len(r) > maxHeaderRunes {
		return strings.TrimRight(string(r[:maxHeaderRunes-1]), " ") + "\u2026"
	}
	return text
}

type menuRow struct {
	ID                           uintptr
	Label                        string
	Disabled, Checked, Separator bool
}

func buildMenu(lang string, st *State, update string) []menuRow {
	var rows []menuRow
	if st != nil {
		rows = append(rows, menuRow{ID: cmdHeader, Label: headerLabel(lang, *st), Disabled: true})
	}
	for _, item := range menuItems {
		if show, ok := itemShown[item.ID]; ok && (st == nil || !show(*st)) {
			continue
		}
		label := pick(item.Labels, lang)
		if item.ID == cmdUpdate {
			if update == "" {
				continue
			}
			label = fmt.Sprintf(label, update)
		}
		if item.ID == cmdQuit && st != nil {
			rows = append(rows, menuRow{Separator: true})
			for i, toggle := range sourceToggles {
				rows = append(rows, menuRow{ID: cmdSourceBase + uintptr(i), Label: pick(toggle.Labels, lang), Checked: st.Sources[toggle.Key]})
			}
			if st.DevProjectNames != nil {
				rows = append(rows, menuRow{ID: cmdDevProjects, Label: pick(devProjectLabels, lang), Checked: *st.DevProjectNames})
			}
			rows = append(rows, menuRow{Separator: true})
		}
		rows = append(rows, menuRow{ID: item.ID, Label: label})
	}
	return rows
}

func menuLanguage(setting string, uiLang uint16) string {
	if setting == "en" || setting == "ja" {
		return setting
	}
	if (setting == "" || setting == "system") && uiLang&0x3ff == langJapanese {
		return "ja"
	}
	return "en"
}

type Panel struct {
	tooltip                         string
	actions                         Actions
	menuTrackTitle, menuTrackArtist string
	hostHwnd                        atomic.Uintptr
	icon, taskbarCreated            uintptr
	iconAdded                       bool
	closing                         atomic.Bool
}

type recipe struct {
	Tooltip string
	IconID  uintptr
}

func New(actions Actions) *Panel        { return &Panel{tooltip: trayTooltip, actions: actions} }
func (p *Panel) HostHandle() uintptr    { return p.hostHwnd.Load() }
func (p *Panel) controller() Controller { c, _ := p.actions.(Controller); return c }
func (p *Panel) Recipe() recipe {
	tip := trayTooltip
	if p != nil && p.tooltip != "" {
		tip = p.tooltip
	}
	return recipe{Tooltip: tip, IconID: iconResource}
}

func (p *Panel) language() string {
	setting := "system"
	if l, ok := p.actions.(Languager); ok {
		setting = l.Language()
	}
	id, _, _ := modKernel32.NewProc("GetUserDefaultUILanguage").Call()
	return menuLanguage(setting, uint16(id))
}

func (p *Panel) Dispatch(msg, lp uintptr) bool {
	if msg == wmAppTray {
		switch lp {
		case wmLButtonUp, wmLButtonDblClk:
			p.actions.ShowPanel()
			return true
		case wmRButtonUp:
			p.popupMenu()
			return true
		}
	} else if msg == wmCommand {
		return p.runCommand(lp)
	}
	return false
}

func (p *Panel) runCommand(id uintptr) bool {
	if i := int(id) - cmdSourceBase; id >= cmdSourceBase && i < len(sourceToggles) {
		if c := p.controller(); c != nil {
			key := sourceToggles[i].Key
			c.SetSource(key, !c.MenuState().Sources[key])
			return true
		}
		return false
	}
	if id == cmdDevProjects {
		if t, ok := p.actions.(DevProjectToggler); ok {
			t.ToggleDevProjectNames()
		}
		return true
	}
	for _, item := range menuItems {
		if item.ID == id {
			item.run(p)
			return true
		}
	}
	return false
}

func (p *Panel) menuRows(lang string) []menuRow {
	p.menuTrackTitle, p.menuTrackArtist = "", ""
	var state *State
	if c := p.controller(); c != nil {
		st := c.MenuState()
		_, canHide := p.actions.(TrackHider)
		st.CanHide = st.CanHide && canHide
		p.menuTrackTitle, p.menuTrackArtist, state = st.Title, st.Artist, &st
	}
	upd := ""
	if u, ok := p.actions.(Updater); ok {
		upd = u.UpdateVersion()
	}
	return buildMenu(lang, state, upd)
}

func (p *Panel) popupMenu() {
	menu, _, _ := modUser32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer modUser32.NewProc("DestroyMenu").Call(menu)
	appendMenu := modUser32.NewProc("AppendMenuW")
	for _, row := range p.menuRows(p.language()) {
		if row.Separator {
			appendMenu.Call(menu, 0x0800, 0, 0)
			continue
		}
		if text, err := syscall.UTF16PtrFromString(row.Label); err == nil {
			var flags uintptr
			if row.Disabled {
				flags |= 0x0001 | 0x0002
			}
			if row.Checked {
				flags |= 0x0008
			}
			appendMenu.Call(menu, flags, row.ID, uintptr(unsafe.Pointer(text)))
		}
	}
	host := p.HostHandle()
	modUser32.NewProc("SetForegroundWindow").Call(host)
	var pt struct{ X, Y int32 }
	modUser32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	if chosen, _, _ := modUser32.NewProc("TrackPopupMenuEx").Call(menu, tpmFlags, uintptr(pt.X), uintptr(pt.Y), host, 0); chosen != 0 {
		p.dispatchMenuSelection(chosen)
	}
	procPostMessageW.Call(host, 0, 0, 0)
}

func (p *Panel) dispatchMenuSelection(cmd uintptr) bool {
	return cmd != 0 && p.Dispatch(wmCommand, cmd)
}

func (p *Panel) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	p.taskbarCreated, _, _ = modUser32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(name)))
	hwnd := createHostWindow(p)
	if hwnd == 0 {
		return fmt.Errorf("tray: create host window failed")
	}
	p.hostHwnd.Store(hwnd)
	icon := loadTrayIcon()
	if icon == 0 {
		p.destroyHost()
		return fmt.Errorf("tray: no usable icon")
	}
	p.icon = icon
	defer func() {
		p.removeIcon()
		modUser32.NewProc("DestroyIcon").Call(icon)
		p.destroyHost()
	}()
	if p.closing.Load() {
		return nil
	}
	if !p.addIcon() {
		log.Println("tray: taskbar not ready; the icon will appear when it starts")
	}
	p.messageLoop()
	return nil
}

func (p *Panel) messageLoop() {
	var m struct {
		hwnd           uintptr
		message        uint32
		wParam, lParam uintptr
		time           uint32
		pt             struct{ X, Y int32 }
		lPrivate       uint32
	}
	getMsg, transMsg, dispMsg := modUser32.NewProc("GetMessageW"), modUser32.NewProc("TranslateMessage"), modUser32.NewProc("DispatchMessageW")
	for {
		if r, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); r == 0 || r == ^uintptr(0) {
			return
		}
		transMsg.Call(uintptr(unsafe.Pointer(&m)))
		dispMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (p *Panel) destroyHost() {
	if h := p.hostHwnd.Swap(0); h != 0 {
		procDestroyWindow.Call(h)
	}
}

func (p *Panel) PostClose() {
	p.closing.Store(true)
	if h := p.HostHandle(); h != 0 {
		procPostMessageW.Call(h, wmClose, 0, 0)
	}
}

func (p *Panel) addIcon() bool {
	if h := p.HostHandle(); h != 0 && p.icon != 0 {
		n := notifyData(h, p.icon)
		r, _, _ := modShell.NewProc("Shell_NotifyIconW").Call(0, uintptr(unsafe.Pointer(&n)))
		p.iconAdded = r != 0
		return p.iconAdded
	}
	return false
}

func (p *Panel) removeIcon() {
	if h := p.HostHandle(); h != 0 && p.iconAdded {
		p.iconAdded = false
		n := notifyData(h, 0)
		modShell.NewProc("Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&n)))
	}
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

func notifyData(wnd, icon uintptr) notifyIconDataW {
	n := notifyIconDataW{hWnd: wnd, uID: 1, uFlags: 0x07, uCallbackMessage: wmAppTray, hIcon: icon}
	n.cbSize = uint32(unsafe.Sizeof(n))
	if t, err := syscall.UTF16FromString(trayTooltip); err == nil {
		copy(n.szTip[:], t)
	}
	return n
}

func createHostWindow(p *Panel) uintptr {
	class, err := syscall.UTF16PtrFromString(trayClassName)
	if err != nil {
		return 0
	}
	wc := struct {
		cbSize, style                                uint32
		wndProc                                      uintptr
		clsExtra, wndExtra                           int32
		instance, icon, cursor, background, menuName uintptr
		className                                    *uint16
		iconSmall                                    uintptr
	}{wndProc: syscall.NewCallback(trayWndProc), className: class}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	modUser32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	title, _ := syscall.UTF16PtrFromString("Yozora tray host")
	hwnd, _, _ := modUser32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0, 0, 0, 0, 0, 0, 0, moduleHandle(), 0)
	if hwnd != 0 {
		panels.Store(hwnd, p)
	}
	return hwnd
}

func trayWndProc(hwnd, msg, wp, lp uintptr) uintptr {
	var p *Panel
	if v, ok := panels.Load(hwnd); ok {
		p = v.(*Panel)
	}
	if p != nil && p.taskbarCreated != 0 && msg == p.taskbarCreated {
		if !p.closing.Load() {
			p.addIcon()
		}
		return 0
	}
	if p != nil {
		val := lp
		if msg == wmCommand {
			val = wp & 0xffff
		}
		if p.Dispatch(msg, val) {
			return 0
		}
	}
	switch msg {
	case wmClose:
		if p != nil {
			p.removeIcon()
		}
		procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		panels.Delete(hwnd)
		modUser32.NewProc("PostQuitMessage").Call(0)
		if p != nil {
			p.hostHwnd.CompareAndSwap(hwnd, 0)
		}
		return 0
	}
	r, _, _ := modUser32.NewProc("DefWindowProcW").Call(hwnd, msg, wp, lp)
	return r
}

func moduleHandle() uintptr { h, _, _ := modKernel32.NewProc("GetModuleHandleW").Call(0); return h }

func icoEntry(ico []byte, size int) []byte {
	if len(ico) < 6 {
		return nil
	}
	var best []byte
	bestW := 0
	for i := 0; i < int(binary.LittleEndian.Uint16(ico[4:6])); i++ {
		e := 6 + 16*i
		if e+16 > len(ico) {
			break
		}
		w := int(ico[e])
		if w == 0 {
			w = 256
		}
		n, off := int(binary.LittleEndian.Uint32(ico[e+8:])), int(binary.LittleEndian.Uint32(ico[e+12:]))
		if off >= 0 && n > 0 && off+n <= len(ico) && (best == nil || (bestW < size && w > bestW) || (w >= size && w < bestW)) {
			best, bestW = ico[off:off+n], w
		}
	}
	return best
}

func loadTrayIcon() uintptr {
	size, _, _ := modUser32.NewProc("GetSystemMetrics").Call(49)
	if size == 0 {
		size = 16
	}
	if img := icoEntry(trayICO, int(size)); img != nil {
		if icon, _, _ := modUser32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&img[0])), uintptr(len(img)), 1, 0x00030000, size, size, 0); icon != 0 {
			return icon
		}
	}
	if icon, _, _ := modUser32.NewProc("LoadImageW").Call(moduleHandle(), iconResource, imageIcon, size, size, 0); icon != 0 {
		return icon
	}
	icon, _, _ := modUser32.NewProc("LoadIconW").Call(0, 32512)
	return icon
}
