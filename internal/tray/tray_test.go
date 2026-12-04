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

type fakeActions struct{ fired []string }

func (f *fakeActions) ShowPanel() { f.fired = append(f.fired, "show") }
func (f *fakeActions) Quit()      { f.fired = append(f.fired, "quit") }

type fakeController struct {
	fakeActions
	state State
}

func (f *fakeController) MenuState() State         { return f.state }
func (f *fakeController) PauseFor(d time.Duration) { f.fired = append(f.fired, "pause:"+d.String()) }
func (f *fakeController) PauseUntilResumed()       { f.fired = append(f.fired, "pause:open") }
func (f *fakeController) Resume()                  { f.fired = append(f.fired, "resume") }
func (f *fakeController) SetSource(k string, on bool) {
	f.fired = append(f.fired, fmt.Sprintf("source:%s=%v", k, on))
}
func (f *fakeController) HideTrack(t, a string)   { f.fired = append(f.fired, "hide:"+t+":"+a) }
func (f *fakeController) UnhideTrack(t, a string) { f.fired = append(f.fired, "unhide:"+t+":"+a) }
func (f *fakeController) ToggleDevProjectNames()  { f.fired = append(f.fired, "dev-projects") }

type updateActions struct {
	fakeActions
	version string
}

func (u *updateActions) UpdateVersion() string { return u.version }
func (u *updateActions) InstallUpdate()        { u.fired = append(u.fired, "update") }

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

func TestTrayPumpMenuLabelsCommandsAndDevToggle(t *testing.T) {
	if imageIcon != 1 || tpmReturnCmd != 0x0100 {
		t.Fatalf("Win32 constants wrong: %d %#x", imageIcon, tpmReturnCmd)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	actions := &fakeActions{}
	p := New(actions)
	hwnd := createHostWindow(p)
	if hwnd == 0 {
		t.Fatal("createHostWindow failed")
	}
	p.hostHwnd.Store(hwnd)
	defer procDestroyWindow.Call(hwnd)
	tid, _, _ := modKernel32.NewProc("GetCurrentThreadId").Call()
	go func() {
		time.Sleep(40 * time.Millisecond)
		procPostMessageW.Call(hwnd, wmAppTray, 0, wmLButtonUp)
		time.Sleep(40 * time.Millisecond)
		modUser32.NewProc("PostThreadMessageW").Call(tid, wmQuit, 0, 0)
	}()
	p.messageLoop()
	modUser32.NewProc("SendMessageW").Call(hwnd, wmCommand, cmdOpenPanel, 0)
	if !reflect.DeepEqual(actions.fired, []string{"show", "show"}) {
		t.Fatalf("fired = %v", actions.fired)
	}
	p2 := New(&fakeActions{})
	p2.PostClose()
	if _ = p2.Run(); p2.HostHandle() != 0 {
		t.Fatal("host window survived Run")
	}

	if got := labelsOf(buildMenu("en", nil, "")); !reflect.DeepEqual(got, []string{"Open control panel", "Quit Yozora"}) {
		t.Fatalf("fixed rows = %q", got)
	}
	devOn := true
	playing := State{Title: "Let Down", Artist: "Radiohead", Sources: map[string]bool{"youtube": true, "youtube_tabs": true}, DevProjectNames: &devOn}
	paused := State{Paused: true, Sources: map[string]bool{}}
	if got := labelsOf(buildMenu("en", &playing, "")); !reflect.DeepEqual(got, []string{"(Let Down \u2013 Radiohead)", "Open control panel", "Pause sharing for 1 hour", "Pause until I resume", "-", "[x] YouTube", "Twitch", "[x] Background Edge tabs", "[x] Show project names", "-", "Quit Yozora"}) {
		t.Fatalf("playing en = %q", got)
	}
	if got := labelsOf(buildMenu("ja", &paused, "")); !reflect.DeepEqual(got, []string{"(再生中の曲はありません)", "コントロールパネルを開く", "共有を再開", "-", "YouTube", "Twitch", "バックグラウンドの Edge タブ", "-", "Yozora を終了"}) {
		t.Fatalf("paused ja = %q", got)
	}
	if rows := buildMenu("ja", &State{Title: "Song"}, "0.1.9"); rows[2].ID != cmdUpdate || rows[2].Label != "0.1.9 に更新" {
		t.Fatalf("update row = %+v", rows[2])
	}
	seen := map[uintptr]bool{}
	for _, it := range menuItems {
		if it.ID == 0 || seen[it.ID] || it.Labels["en"] == "" || it.Labels["ja"] == "" || it.run == nil {
			t.Fatalf("bad menu item: %+v", it)
		}
		seen[it.ID] = true
	}
	if got := headerLabel("en", State{Title: "  Spaced \n Out ", Artist: " A "}); got != "Spaced Out \u2013 A" {
		t.Fatalf("header = %q", got)
	}
	if jp := headerLabel("ja", State{Title: strings.Repeat("あ", 80)}); len([]rune(jp)) != maxHeaderRunes || !utf8.ValidString(jp) {
		t.Fatalf("jp truncation = %q", jp)
	}
	for _, tc := range []struct {
		s    string
		ui   uint16
		want string
	}{{"ja", 0x0409, "ja"}, {"en", 0x0411, "en"}, {"system", 0x0411, "ja"}, {"system", 0x0809, "en"}, {"fr", 0x0411, "en"}} {
		if got := menuLanguage(tc.s, tc.ui); got != tc.want {
			t.Errorf("menuLanguage(%q,%#x) = %q", tc.s, tc.ui, got)
		}
	}

	c := &fakeController{state: State{Title: "Night Walk", Artist: "Mira", CanHide: true, Sources: map[string]bool{"youtube": true}}}
	pm := New(c)
	pm.menuRows("en")
	c.state = State{Title: "Next", Artist: "Other", CanHide: true, Sources: map[string]bool{"youtube": true}}
	for _, id := range []uintptr{cmdHideTrack, cmdPauseHour, cmdPauseOpen, cmdResume, cmdSourceBase, cmdDevProjects, cmdQuit} {
		if !pm.dispatchMenuSelection(id) {
			t.Fatalf("unhandled %d", id)
		}
	}
	if !reflect.DeepEqual(c.fired, []string{"hide:Night Walk:Mira", "pause:1h0m0s", "pause:open", "resume", "source:youtube=false", "dev-projects", "quit"}) {
		t.Fatalf("fired = %v", c.fired)
	}
	ua := &updateActions{version: "0.1.9"}
	if !New(ua).Dispatch(wmCommand, cmdUpdate) || ua.fired[0] != "update" {
		t.Fatalf("update dispatch = %v", ua.fired)
	}
	pa := &fakeActions{}
	if plain := New(pa); plain.Dispatch(wmCommand, 4242) || plain.Dispatch(0x0084, 0) || len(pa.fired) != 0 || plain.Recipe().Tooltip != "Yozora" || plain.Recipe().IconID != iconResource {
		t.Fatalf("plain dispatch/recipe failed")
	}
}
