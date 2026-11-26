//go:build windows

package tray

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestImageIconMatchesWin32Value(t *testing.T) {
	if imageIcon != 1 {
		t.Fatalf("IMAGE_ICON = %d, want 1", imageIcon)
	}
}

func TestWindowMessagePumpDispatchesTrayNotification(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	p, actions := newTestPanel()
	hwnd := createHostWindow(p)
	if hwnd == 0 {
		t.Fatal("createHostWindow failed")
	}
	p.hostHwnd.Store(hwnd)
	defer procDestroyWindow.Call(hwnd)

	threadID, _, _ := modKernel32.NewProc("GetCurrentThreadId").Call()
	postThreadMessage := modUser32.NewProc("PostThreadMessageW")
	go func() {
		time.Sleep(50 * time.Millisecond)
		procPostMessageW.Call(hwnd, wmAppTray, 0, wmLButtonUp)
		time.Sleep(50 * time.Millisecond)
		postThreadMessage.Call(threadID, wmQuit, 0, 0)
	}()
	p.messageLoop()
	if len(actions.fired) != 1 || actions.fired[0] != "show" {
		t.Fatalf("tray callback dispatched %v, want [show]", actions.fired)
	}
}

func TestWindowProcReadsMenuCommandFromWParam(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	p, actions := newTestPanel()
	hwnd := createHostWindow(p)
	if hwnd == 0 {
		t.Fatal("createHostWindow failed")
	}
	p.hostHwnd.Store(hwnd)
	defer procDestroyWindow.Call(hwnd)
	modUser32.NewProc("SendMessageW").Call(hwnd, wmCommand, cmdOpenPanel, 0)
	if len(actions.fired) != 1 || actions.fired[0] != "show" {
		t.Fatalf("WM_COMMAND dispatched %v, want [show]", actions.fired)
	}
}

func TestPopupMenuReturnCommandDispatches(t *testing.T) {
	p, actions := newTestPanel()
	if !p.dispatchMenuSelection(cmdQuit) {
		t.Fatal("popup command was not dispatched")
	}
	if len(actions.fired) != 1 || actions.fired[0] != "quit" {
		t.Fatalf("popup command dispatched %v, want [quit]", actions.fired)
	}
	if p.dispatchMenuSelection(0) {
		t.Fatal("dismissed popup was dispatched")
	}
}

func TestTrackPopupReturnsCommandFlag(t *testing.T) {
	if tpmReturnCmd != 0x0100 {
		t.Fatalf("TPM_RETURNCMD = %#x", tpmReturnCmd)
	}
}

type fakeActions struct {
	fired []string
}

func (f *fakeActions) ShowPanel() { f.fired = append(f.fired, "show") }
func (f *fakeActions) Quit()      { f.fired = append(f.fired, "quit") }

func newTestPanel() (*Panel, *fakeActions) {
	a := &fakeActions{}
	return New(a), a
}

// fakeController adds the richer menu's state and calls to fakeActions.
type fakeController struct {
	fakeActions
	state State
}

func (f *fakeController) MenuState() State         { return f.state }
func (f *fakeController) PauseFor(d time.Duration) { f.fired = append(f.fired, "pause:"+d.String()) }
func (f *fakeController) PauseUntilResumed()       { f.fired = append(f.fired, "pause:open") }
func (f *fakeController) Resume()                  { f.fired = append(f.fired, "resume") }
func (f *fakeController) SetSource(key string, on bool) {
	f.fired = append(f.fired, fmt.Sprintf("source:%s=%v", key, on))
}

func labelsOf(rows []menuRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		switch {
		case r.Separator:
			out[i] = "-"
		case r.Checked:
			out[i] = "[x] " + r.Label
		case r.Disabled:
			out[i] = "(" + r.Label + ")"
		default:
			out[i] = r.Label
		}
	}
	return out
}

func TestBuildMenuWithoutControllerKeepsFixedRows(t *testing.T) {
	got := labelsOf(buildMenu("en", nil, ""))
	if !reflect.DeepEqual(got, []string{"Open control panel", "Quit Yozora"}) {
		t.Fatalf("menu = %q", got)
	}
}

func TestBuildMenuStates(t *testing.T) {
	playing := State{Title: "Let Down", Artist: "Radiohead", Sources: map[string]bool{"youtube": true, "twitch": false, "youtube_tabs": true}}
	paused := State{Paused: true, Sources: map[string]bool{}}
	for _, c := range []struct {
		name string
		lang string
		st   State
		want []string
	}{
		{"playing en", "en", playing, []string{"(Let Down \u2013 Radiohead)", "Open control panel", "Pause sharing for 1 hour", "Pause until I resume",
			"-", "[x] YouTube", "Twitch", "[x] Background Edge tabs", "-", "Quit Yozora"}},
		{"paused en", "en", paused, []string{"(Nothing playing)", "Open control panel", "Resume sharing",
			"-", "YouTube", "Twitch", "Background Edge tabs", "-", "Quit Yozora"}},
		{"playing ja", "ja", playing, []string{"(Let Down \u2013 Radiohead)", "コントロールパネルを開く", "共有を 1 時間一時停止", "再開するまで一時停止",
			"-", "[x] YouTube", "Twitch", "[x] バックグラウンドの Edge タブ", "-", "Yozora を終了"}},
		{"paused ja", "ja", paused, []string{"(再生中の曲はありません)", "コントロールパネルを開く", "共有を再開",
			"-", "YouTube", "Twitch", "バックグラウンドの Edge タブ", "-", "Yozora を終了"}},
	} {
		st := c.st
		if got := labelsOf(buildMenu(c.lang, &st, "")); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestBuildMenuTrackVisibilityRows(t *testing.T) {
	for _, tc := range []struct {
		name, lang string
		state      State
		wantID     uintptr
		wantLabel  string
	}{
		{"hide en", "en", State{Title: "Song", CanHide: true}, cmdHideTrack, "Hide this song"},
		{"show en", "en", State{Title: "Song", CanHide: true, Hidden: true}, cmdUnhideTrack, "Show this song on Discord"},
		{"hide ja", "ja", State{Title: "Song", CanHide: true}, cmdHideTrack, "この曲を非表示"},
		{"show ja", "ja", State{Title: "Song", CanHide: true, Hidden: true}, cmdUnhideTrack, "この曲を Discord に表示"},
		{"blank title", "en", State{Title: " \t", CanHide: true, Hidden: true}, 0, ""},
		{"unavailable", "en", State{Title: "Song", Hidden: true}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var id uintptr
			var label string
			for _, row := range buildMenu(tc.lang, &tc.state, "") {
				if row.ID == cmdHideTrack || row.ID == cmdUnhideTrack {
					if id != 0 || row.Disabled || row.Checked {
						t.Fatalf("unexpected track visibility row %+v", row)
					}
					id, label = row.ID, row.Label
				}
			}
			if id != tc.wantID || label != tc.wantLabel {
				t.Fatalf("visibility row = (%d, %q), want (%d, %q)", id, label, tc.wantID, tc.wantLabel)
			}
		})
	}
}

type hidingController struct{ fakeController }

func (h *hidingController) HideTrack(title, artist string) {
	h.fired = append(h.fired, "hide:"+title+":"+artist)
}

func (h *hidingController) UnhideTrack(title, artist string) {
	h.fired = append(h.fired, "unhide:"+title+":"+artist)
}

func TestTrackVisibilityCommandsUseMenuSnapshot(t *testing.T) {
	h := &hidingController{}
	p := New(h)
	for _, tc := range []struct {
		state State
		id    uintptr
	}{
		{State{Title: "Night Walk", Artist: "Mira", CanHide: true}, cmdHideTrack},
		{State{Title: "Day Walk", Artist: "Ada", CanHide: true, Hidden: true}, cmdUnhideTrack},
	} {
		h.state = tc.state
		rows := p.menuRows("en")
		found := false
		for _, row := range rows {
			if row.ID == tc.id {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("menu omitted command %d for %+v", tc.id, tc.state)
		}
		h.state = State{Title: "Next song", Artist: "Next artist", CanHide: true}
		if !p.dispatchMenuSelection(tc.id) {
			t.Fatalf("command %d was not handled", tc.id)
		}
	}
	if want := []string{"hide:Night Walk:Mira", "unhide:Day Walk:Ada"}; !reflect.DeepEqual(h.fired, want) {
		t.Fatalf("commands fired = %v, want %v", h.fired, want)
	}

	plain, actions := newTestPanel()
	plain.Dispatch(wmCommand, cmdHideTrack)
	plain.Dispatch(wmCommand, cmdUnhideTrack)
	if len(actions.fired) != 0 {
		t.Fatalf("commands fired without TrackHider: %v", actions.fired)
	}
}

func TestBuildMenuRowIDsAreDistinct(t *testing.T) {
	st := State{}
	seen := map[uintptr]bool{}
	for _, r := range buildMenu("en", &st, "") {
		if r.Separator {
			continue
		}
		if seen[r.ID] {
			t.Fatalf("id %d repeated", r.ID)
		}
		seen[r.ID] = true
	}
}

func TestHeaderLabelTruncatesAndTidies(t *testing.T) {
	if got := headerLabel("en", State{Title: "Solo"}); got != "Solo" {
		t.Fatalf("title only = %q", got)
	}
	if got := headerLabel("en", State{Title: "  Spaced \n Out ", Artist: " A  "}); got != "Spaced Out \u2013 A" {
		t.Fatalf("whitespace = %q", got)
	}
	long := headerLabel("en", State{Title: strings.Repeat("a", 80), Artist: "b"})
	if r := []rune(long); len(r) != maxHeaderRunes || r[len(r)-1] != '\u2026' {
		t.Fatalf("long = %q (%d runes)", long, len(r))
	}
	jp := headerLabel("ja", State{Title: strings.Repeat("あ", 80)})
	if r := []rune(jp); len(r) != maxHeaderRunes || !utf8.ValidString(jp) {
		t.Fatalf("multibyte truncation = %q (%d runes)", jp, len(r))
	}
	if got := headerLabel("en", State{Artist: "Only artist"}); got != "Nothing playing" {
		t.Fatalf("no title = %q", got)
	}
}

func TestControllerMenuCommands(t *testing.T) {
	c := &fakeController{state: State{Sources: map[string]bool{"youtube": true, "twitch": false}}}
	p := New(c)
	for _, id := range []uintptr{cmdPauseHour, cmdPauseOpen, cmdResume, cmdSourceBase, cmdSourceBase + 1} {
		if !p.Dispatch(wmCommand, id) {
			t.Fatalf("command %d not handled", id)
		}
	}
	want := []string{"pause:1h0m0s", "pause:open", "resume", "source:youtube=false", "source:twitch=true"}
	if !reflect.DeepEqual(c.fired, want) {
		t.Fatalf("fired %q, want %q", c.fired, want)
	}
	if p.Dispatch(wmCommand, cmdSourceBase+uintptr(len(sourceToggles))) {
		t.Fatal("a toggle past the table was handled")
	}
	// Without a controller the pause and toggle commands do nothing, and nothing panics.
	plain, a := newTestPanel()
	plain.Dispatch(wmCommand, cmdPauseHour)
	if plain.Dispatch(wmCommand, cmdSourceBase) || len(a.fired) != 0 {
		t.Fatalf("plain actions fired %v", a.fired)
	}
}

func TestTrayClickOpensPanel(t *testing.T) {
	for _, ev := range []uintptr{wmLButtonUp, wmLButtonDblClk} {
		p, a := newTestPanel()
		if !p.Dispatch(wmAppTray, ev) {
			t.Fatalf("WM_APP mouse event 0x%x was not handled", ev)
		}
		if len(a.fired) != 1 || a.fired[0] != "show" {
			t.Fatalf("event 0x%x dispatched %v, want [show]", ev, a.fired)
		}
	}
}

func TestTrayMenuQuitStopsPanel(t *testing.T) {
	p, a := newTestPanel()
	if !p.Dispatch(wmCommand, cmdQuit) {
		t.Fatal("WM_COMMAND(cmdQuit) was not handled")
	}
	if len(a.fired) != 1 || a.fired[0] != "quit" {
		t.Fatalf("quit dispatched %v, want [quit]", a.fired)
	}
}

func TestTrayMenuOpenPanel(t *testing.T) {
	p, a := newTestPanel()
	if !p.Dispatch(wmCommand, cmdOpenPanel) {
		t.Fatal("WM_COMMAND(cmdOpenPanel) was not handled")
	}
	if len(a.fired) != 1 || a.fired[0] != "show" {
		t.Fatalf("open dispatched %v, want [show]", a.fired)
	}
}

func TestTrayIgnoresUnknownMessages(t *testing.T) {
	p, a := newTestPanel()
	if p.Dispatch(0x0084, 0) {
		t.Fatal("WM_NCHITTEST should not be intercepted")
	}
	if len(a.fired) != 0 {
		t.Fatalf("actions fired on unrelated message: %v", a.fired)
	}
}

func TestTrayTooltipShape(t *testing.T) {
	p, _ := newTestPanel()
	r := p.Recipe()
	if r.Tooltip != "Yozora" {
		t.Fatalf("tooltip = %q, want Yozora", r.Tooltip)
	}
	if r.IconID != iconResource {
		t.Fatalf("icon id = %d, want %d", r.IconID, iconResource)
	}
}

func TestMenuLabelsShape(t *testing.T) {
	labelOf := func(lang string, id uintptr) string {
		for i, item := range menuItems {
			if item.ID == id {
				return menuLabels(lang)[i]
			}
		}
		t.Fatalf("no menu item %d", id)
		return ""
	}
	if got := labelOf("en", cmdOpenPanel); got != "Open control panel" {
		t.Fatalf("English open label = %q", got)
	}
	if got := labelOf("en", cmdQuit); got != "Quit Yozora" {
		t.Fatalf("English quit label = %q", got)
	}
	if got := labelOf("ja", cmdOpenPanel); got != "コントロールパネルを開く" {
		t.Fatalf("Japanese open label = %q", got)
	}
	if got := labelOf("ja", cmdQuit); got != "Yozora を終了" {
		t.Fatalf("Japanese quit label = %q", got)
	}
	if got := labelOf("fr", cmdOpenPanel); got != "Open control panel" {
		t.Fatalf("unknown language labels = %q", got)
	}
	if menuItems[0].ID != cmdOpenPanel || menuItems[len(menuItems)-1].ID != cmdQuit {
		t.Fatal("Open control panel must stay first and Quit last")
	}
}

type updateActions struct {
	fakeActions
	version string
}

func (u *updateActions) UpdateVersion() string { return u.version }
func (u *updateActions) InstallUpdate()        { u.fired = append(u.fired, "update") }

func TestTrayMenuUpdateRow(t *testing.T) {
	a := &updateActions{version: "0.1.9"}
	p := New(a)
	if got := p.updateVersion(); got != "0.1.9" {
		t.Fatalf("updateVersion = %q", got)
	}
	if !p.Dispatch(wmCommand, cmdUpdate) || len(a.fired) != 1 || a.fired[0] != "update" {
		t.Fatalf("update row dispatched %v", a.fired)
	}
	for lang, want := range map[string]string{"en": "Update to 0.1.9", "ja": "0.1.9 に更新"} {
		for i, item := range menuItems {
			if item.ID == cmdUpdate && fmt.Sprintf(menuLabels(lang)[i], "0.1.9") != want {
				t.Errorf("%s update label = %q", lang, menuLabels(lang)[i])
			}
		}
	}
	// Nothing to offer, or an owner that cannot update: no row, and the command does nothing.
	if v := New(&updateActions{}).updateVersion(); v != "" {
		t.Fatalf("empty offer = %q", v)
	}
	plain, pa := newTestPanel()
	if plain.updateVersion() != "" || !plain.Dispatch(wmCommand, cmdUpdate) || len(pa.fired) != 0 {
		t.Fatalf("plain actions: version %q, fired %v", plain.updateVersion(), pa.fired)
	}
}

func TestMenuLanguageFollowsSettingThenWindows(t *testing.T) {
	const japanese, english, englishUK = 0x0411, 0x0409, 0x0809
	for _, c := range []struct {
		setting string
		ui      uint16
		want    string
	}{
		{"ja", english, "ja"},
		{"en", japanese, "en"},
		{"system", japanese, "ja"},
		{"system", englishUK, "en"},
		{"", japanese, "ja"},
		{"fr", japanese, "en"},
	} {
		if got := menuLanguage(c.setting, c.ui); got != c.want {
			t.Errorf("menuLanguage(%q, %#x) = %q, want %q", c.setting, c.ui, got, c.want)
		}
	}
}

func TestUnknownMenuCommandIsNotHandled(t *testing.T) {
	p, a := newTestPanel()
	if p.Dispatch(wmCommand, 4242) {
		t.Fatal("unknown menu command was handled")
	}
	if len(a.fired) != 0 {
		t.Fatalf("actions fired on unknown command: %v", a.fired)
	}
}

func TestMenuItemIDsAreUnique(t *testing.T) {
	seen := map[uintptr]bool{}
	for _, item := range menuItems {
		if item.ID == 0 || seen[item.ID] {
			t.Fatalf("menu id %d is zero or repeated", item.ID)
		}
		if item.Labels["en"] == "" || item.Labels["ja"] == "" || item.run == nil {
			t.Fatalf("menu item %d is incomplete", item.ID)
		}
		seen[item.ID] = true
	}
}

func TestPostCloseBeforeRunStopsTray(t *testing.T) {
	p, _ := newTestPanel()
	p.PostClose()
	done := make(chan error, 1)
	go func() { done <- p.Run() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run ignored a close requested before its window existed")
	}
	if p.HostHandle() != 0 {
		t.Fatal("host window survived Run")
	}
}

func TestRunStopsOnPostClose(t *testing.T) {
	p, _ := newTestPanel()
	done := make(chan error, 1)
	go func() { done <- p.Run() }()
	deadline := time.Now().Add(5 * time.Second)
	for p.HostHandle() == 0 {
		select {
		case err := <-done:
			t.Fatalf("Run returned early: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("host window never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.PostClose()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on PostClose")
	}
	if p.HostHandle() != 0 {
		t.Fatal("host window survived Run")
	}
}

func TestBuildMenuUpdateRowOnlyWhenOffered(t *testing.T) {
	st := State{Title: "Song", Artist: "Band"}
	for _, r := range buildMenu("en", &st, "") {
		if r.ID == cmdUpdate {
			t.Fatal("update row shown with nothing to offer")
		}
	}
	rows := buildMenu("ja", &st, "0.1.9")
	if rows[0].ID != cmdHeader || rows[1].ID != cmdOpenPanel || rows[2].ID != cmdUpdate || rows[2].Label != "0.1.9 に更新" {
		t.Fatalf("rows = %+v", rows[:3])
	}
	if got := buildMenu("en", nil, "0.1.9"); len(got) != 3 || got[1].Label != "Update to 0.1.9" {
		t.Fatalf("no-controller rows = %+v", got)
	}
}
