//go:build windows

package cli

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"

	"uika-resonance/internal/config"
	"uika-resonance/internal/player"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/spotifyapi"
)

const fixtureDashboardToken = "0123456789abcdef0123456789abcdef"

type fakePanelView struct {
	hwnd      unsafe.Pointer
	closed    int
	suspended []bool
	run       func()
}

func (v *fakePanelView) Navigate(string)        {}
func (v *fakePanelView) Window() unsafe.Pointer { return v.hwnd }
func (v *fakePanelView) Run()                   { v.run() }
func (v *fakePanelView) setSuspended(s bool)    { v.suspended = append(v.suspended, s) }
func (v *fakePanelView) teardown()              { v.closed++ }

func testPanelHWND(t *testing.T) unsafe.Pointer {
	t.Helper()
	class, _ := syscall.UTF16PtrFromString("Static")
	hwnd, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal("test window creation failed")
	}
	return *(*unsafe.Pointer)(unsafe.Pointer(&hwnd))
}

func pumpUntilDestroyed(t *testing.T, hwnd uintptr) {
	t.Helper()
	peek, dispatch := u32DLL.NewProc("PeekMessageW"), u32DLL.NewProc("DispatchMessageW")
	var msg [48]byte
	for dl := time.Now().Add(3 * time.Second); ; {
		if live, _, _ := procIsPanelWindow.Call(hwnd); live == 0 {
			return
		}
		if time.Now().After(dl) {
			t.Fatal("panel window never closed")
		}
		if r, _, _ := peek.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, 1); r != 0 {
			dispatch.Call(uintptr(unsafe.Pointer(&msg[0])))
			continue
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHotReloadDashboardSpotifyAndTray(t *testing.T) {
	flags, out, oldFile := log.Flags(), log.Writer(), logOut
	t.Cleanup(func() { log.SetFlags(flags); log.SetOutput(out); logOut = oldFile })
	logOut = nil
	log.SetOutput(io.Discard)

	path := filepath.Join(t.TempDir(), "cadence.toml")
	c := config.Defaults()
	c.Discord.AppName, c.Server.Enabled = "Custom", false
	_ = config.Save(c, path)
	h, _ := config.NewHolder(path)
	applyLogLevel(h.Get().Log.Level)
	watchLogLevel(h)
	c.Log.Level = "debug"
	_ = config.Save(c, path)
	_, _ = h.Reload()
	if log.Flags()&log.Lshortfile == 0 || ensureDashboardConfig(path) != nil {
		t.Fatal("log level or ensureDashboardConfig failed")
	}
	if loaded, _ := config.Load(path); !loaded.Server.Enabled || loaded.Discord.AppName != "Custom" {
		t.Fatalf("ensureDashboardConfig broke settings: %+v", loaded)
	}
	c.Art.Country = "jp"
	if artCountry(c) != "JP" {
		t.Fatal("artCountry failed")
	}

	var forwarded atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Add(1) }))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, http.StatusFound) }))
	defer redir.Close()
	if probeDashboard(context.Background(), dashboardEndpoint{BaseURL: redir.URL, Token: fixtureDashboardToken, PID: 1}) || forwarded.Load() != 0 {
		t.Fatal("probe followed redirect")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sources" || r.Header.Get("X-Uika-Token") != fixtureDashboardToken {
			http.Error(w, "unauth", 401)
			return
		}
		_, _ = w.Write([]byte(`{"name":"Yozora","enabled":{"applemusic":true,"spotify":true,"spotifyapi":true,"youtubemusic":true,"youtube":false,"youtube_tabs":false,"twitch":false,"browser":false,"generic":false}}`))
	}))
	defer srv.Close()
	ep := dashboardEndpoint{BaseURL: srv.URL, Token: fixtureDashboardToken, PID: 1}
	epPath := filepath.Join(t.TempDir(), "dashboard.json")
	if writeDashboardEndpoint(epPath, ep) != nil {
		t.Fatal("writeDashboardEndpoint failed")
	}
	if got, err := readDashboardEndpoint(epPath); err != nil || got != ep || !probeDashboard(context.Background(), got) {
		t.Fatalf("endpoint probe failed: %+v %v", got, err)
	}
	for _, bad := range []string{"https://example.test", "http://localhost:8756", "http://127.0.0.1:8756/x"} {
		if _, err := dashboardURL(dashboardEndpoint{BaseURL: bad, Token: fixtureDashboardToken, PID: 1}); err == nil {
			t.Errorf("accepted bad URL %s", bad)
		}
	}

	var form url.Values
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = r.PostForm
		_, _ = w.Write([]byte(`{"access_token":"a","refresh_token":"fixture-refresh"}`))
	}))
	defer tok.Close()
	var stored string
	link := &spotifyapi.Link{TokenURL: tok.URL, Store: func(r string) error { stored = r; return nil }}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	err := runSpotifyLink(link, fixtureDashboardToken, ln, func(authURL string) {
		u, _ := url.Parse(authURL)
		q := u.Query()
		go func() {
			if r, e := http.Get(q.Get("redirect_uri") + "?state=" + url.QueryEscape(q.Get("state")) + "&code=fixture-code"); e == nil {
				r.Body.Close()
			}
		}()
	}, 5*time.Second)
	if err != nil || stored != "fixture-refresh" || form.Get("code") != "fixture-code" {
		t.Fatalf("spotify setup failed: err=%v stored=%q", err, stored)
	}

	synctest.Test(t, func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.toml")
		c := config.Defaults()
		c.Sources.Blocked = []string{"twitch"}
		_ = config.Save(c, p)
		h, _ := config.NewHolder(p)
		tracks := make(chan player.Track, 1)
		d := &daemonTray{cfg: h, eng: presence.New(h, nil, nil, tracks, "")}
		d.eng.Art = nil
		d.PauseUntilResumed()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go d.eng.Run(ctx)
		tracks <- player.Track{Source: "spotifyapi", Title: "Night Walk", Artist: "Mira", Playing: true, LastUpdated: time.Now()}
		time.Sleep(time.Second)
		synctest.Wait()
		st := d.MenuState()
		if !st.Paused || !st.CanHide || st.Sources["twitch"] || !st.Sources["youtube"] {
			t.Fatalf("menu state = %+v", st)
		}
		d.HideTrack(st.Title, st.Artist)
		synctest.Wait()
		if !reflect.DeepEqual(h.Get().Sources.Hidden, []player.HiddenRule{{Artist: "Mira", Title: "Night Walk"}}) {
			t.Fatalf("hidden rules = %+v", h.Get().Sources.Hidden)
		}
		d.UnhideTrack(st.Title, st.Artist)
		synctest.Wait()
		if len(h.Get().Sources.Hidden) != 0 {
			t.Fatalf("unhide failed: %+v", h.Get().Sources.Hidden)
		}
	})
}

func TestPanelLifecycleWatchAndClaim(t *testing.T) {
	for _, mode := range []string{"user-close", "focus-running", "quit-open", "quit-during-factory", "no-entry"} {
		t.Run(mode, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			a := &panelSession{dataDir: t.TempDir()}
			if mode != "no-entry" {
				a.initEntry()
				defer procDestroyPanelWindow.Call(a.entry)
			}
			var view *fakePanelView
			factory := func() panelView {
				v := &fakePanelView{hwnd: testPanelHWND(t)}
				view = v
				if mode == "quit-during-factory" {
					a.Quit()
				}
				v.run = func() {
					hwnd := uintptr(v.hwnd)
					switch mode {
					case "focus-running":
						if !focusRunningPanel() {
							t.Fatal("focusRunningPanel failed")
						}
						fallthrough
					case "user-close", "no-entry":
						u32DLL.NewProc("SendMessageW").Call(hwnd, 0x0010, 0, 0)
					default:
						go a.Quit()
						pumpUntilDestroyed(t, hwnd)
					}
					if live, _, _ := procIsPanelWindow.Call(hwnd); live != 0 {
						t.Fatal("panel not destroyed")
					}
				}
				return v
			}
			if !runPanelLifecycle(a, "about:blank", factory) || view.closed != 1 {
				t.Fatalf("lifecycle failed: closed=%d", view.closed)
			}
		})
	}
	a := &panelSession{dataDir: t.TempDir()}
	a.Quit()
	called := false
	if !runPanelLifecycle(a, "about:blank", func() panelView { called = true; return nil }) || called {
		t.Fatal("quit before factory opened window")
	}
	if cmd := exec.Command("cmd", "/c", "ping -n 30 127.0.0.1 >nul"); cmd.Start() == nil {
		defer cmd.Process.Kill()
		done := make(chan struct{})
		go watchDaemonExit(cmd.Process.Pid, t.TempDir(), func() { close(done) })
		_ = cmd.Process.Kill()
		<-done
		_ = cmd.Wait()
	}
	tries := 0
	if owner, _, _ := claimPanel(func() (bool, func(), error) { tries++; return tries >= 3, func() {}, nil }, func() bool { return false }, time.Second, time.Millisecond); !owner || tries != 3 {
		t.Fatalf("claimPanel handoff: owner=%v tries=%d", owner, tries)
	}
	br := edge.NewChromium()
	if got, ok := chromiumFromView(&struct {
		browser interface{ Embed(uintptr) bool }
	}{br}); !ok || got != br {
		t.Fatal("chromiumFromView failed")
	}
}

func TestWebViewEnvAndSuspendLifecycle(t *testing.T) {
	args := webviewBrowserArgs()
	for _, flag := range []string{"--disable-gpu", "--disable-gpu-compositing", "--disable-software-rasterizer", "--renderer-process-limit=1"} {
		if !strings.Contains(args, flag) {
			t.Fatalf("webviewBrowserArgs missing %s: %q", flag, args)
		}
	}

	t.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "")
	configureWebViewEnv()
	if got := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"); got != args {
		t.Fatalf("configureWebViewEnv() = %q, want %q", got, args)
	}

	t.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--custom-flag")
	configureWebViewEnv()
	if got := os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"); got != "--custom-flag" {
		t.Fatalf("configureWebViewEnv() overwrote existing value: %q", got)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a := &panelSession{dataDir: t.TempDir()}
	var view *fakePanelView
	ok := runPanelLifecycle(a, "about:blank", func() panelView {
		v := &fakePanelView{hwnd: testPanelHWND(t)}
		view = v
		v.run = func() {
			hwnd := uintptr(v.hwnd)
			send := u32DLL.NewProc("SendMessageW")
			send.Call(hwnd, wmSize, sizeMinimized, 0)
			send.Call(hwnd, wmSize, sizeRestored, 0)
			send.Call(hwnd, wmShowWindow, 0, 0)
			send.Call(hwnd, wmShowWindow, 1, 0)
			send.Call(hwnd, 0x0010, 0, 0)
		}
		return v
	})
	if !ok || view.closed != 1 {
		t.Fatalf("suspend lifecycle failed: ok=%v closed=%d", ok, view.closed)
	}
	want := []bool{true, false, true, false}
	if !reflect.DeepEqual(view.suspended, want) {
		t.Fatalf("suspended sequence = %v, want %v", view.suspended, want)
	}
}
