//go:build windows

package cli

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	webview "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"

	"uika-resonance/internal/config"
	"uika-resonance/internal/player"
	"uika-resonance/internal/presence"
	"uika-resonance/internal/server"
	"uika-resonance/internal/sysutil"
	"uika-resonance/internal/tray"
	"uika-resonance/internal/update"
)

const (
	notifyInfo             = 0x40
	notifyError            = 0x10
	panelEntryClass        = "Static"
	panelEntryTitle        = "YozoraControlPanelEntry"
	panelHWNDProp          = "YozoraPanelHWND"
	hwndMessage            = ^uintptr(2)
	windowCSSWidth         = 560
	windowCSSHeight        = 760
	launcherSingletonName  = `Local\uika-resonance-control-panel`
	dashboardLaunchTimeout = 25 * time.Second
	trayPanelWait          = 3 * time.Second
	panelHandoffWait       = 2 * time.Second
	wmSize                 = 0x0005
	wmShowWindow           = 0x0018
	sizeRestored           = 0
	sizeMinimized          = 1
	sizeMaximized          = 2
	webViewSlotRelease     = 2
	webViewSlotTrySuspend  = 68
	webViewSlotResume      = 69
	webViewCtrlSlotClose   = 24
)

var (
	iidIUnknown          = [16]byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}
	iidTrySuspendHandler = [16]byte{0xA7, 0x06, 0xF2, 0x00, 0x17, 0x9D, 0x05, 0x46, 0x91, 0xF6, 0x4E, 0x8E, 0x4D, 0xE1, 0x92, 0xE3}
)

func webviewBrowserArgs() string {
	return "--disable-gpu --disable-gpu-compositing --disable-software-rasterizer --in-process-gpu --disable-background-networking --disable-component-update --disable-sync --disable-extensions --disable-default-apps --no-first-run --disable-breakpad --disable-features=Translate,MediaRouter,OptimizationHints,AutofillServerCommunication --renderer-process-limit=1 --js-flags=--max-old-space-size=32"
}

func configureWebViewEnv() {
	if strings.TrimSpace(os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS")) == "" {
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", webviewBrowserArgs())
	}
}

var (
	u32DLL                 = syscall.NewLazyDLL("user32.dll")
	k32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateWindowExW    = u32DLL.NewProc("CreateWindowExW")
	procIsPanelWindow      = u32DLL.NewProc("IsWindow")
	procDestroyPanelWindow = u32DLL.NewProc("DestroyWindow")
	procEmptyWorkingSet    = k32DLL.NewProc("K32EmptyWorkingSet")
)

type dashboardEndpoint struct {
	BaseURL string `json:"base_url"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
}

func dashboardEndpointPath(dataDir string) string { return filepath.Join(dataDir, "dashboard.json") }

func dashboardURL(ep dashboardEndpoint) (*url.URL, error) {
	u, err := url.Parse(ep.BaseURL)
	if err != nil {
		return nil, errors.New("invalid settings address")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port <= 0 || port > 65535 || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || ep.PID <= 0 {
		return nil, errors.New("settings address must be a local Yozora endpoint")
	}
	if tok, err := hex.DecodeString(ep.Token); err != nil || len(tok) != 16 {
		return nil, errors.New("invalid settings session")
	}
	u.RawQuery = url.Values{"t": {ep.Token}}.Encode()
	return u, nil
}

func writeDashboardEndpoint(path string, ep dashboardEndpoint) error {
	if _, err := dashboardURL(ep); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dashboard-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(ep); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func readDashboardEndpoint(path string) (dashboardEndpoint, error) {
	var ep dashboardEndpoint
	f, err := os.Open(path)
	if err != nil {
		return ep, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return ep, err
	}
	if len(data) > 4096 {
		return ep, errors.New("settings endpoint file exceeds size limit")
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if dec.Decode(&ep) != nil {
		return ep, errors.New("invalid settings endpoint file")
	}
	if dec.Decode(new(any)) != io.EOF {
		return ep, errors.New("invalid trailing settings endpoint data")
	}
	_, err = dashboardURL(ep)
	return ep, err
}

func ensureDashboardConfig(path string) error {
	cfg, err := config.Load(path)
	if err != nil || cfg.Server.Enabled {
		return err
	}
	cfg.Server.Enabled = true
	return config.Save(cfg, path)
}

func waitDashboard(ctx context.Context, path string) (dashboardEndpoint, error) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return dashboardEndpoint{}, ctx.Err()
		}
		if ep, err := readDashboardEndpoint(path); err == nil && probeDashboard(ctx, ep) {
			return ep, nil
		}
		select {
		case <-ctx.Done():
			return dashboardEndpoint{}, ctx.Err()
		case <-tick.C:
		}
	}
}

func probeDashboard(ctx context.Context, ep dashboardEndpoint) bool {
	u, err := dashboardURL(ep)
	if err != nil {
		return false
	}
	u.Path, u.RawQuery = "/api/sources", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("X-Uika-Token", ep.Token)
	resp, err := (&http.Client{Timeout: 750 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var result struct {
		Name    string          `json:"name"`
		Enabled map[string]bool `json:"enabled"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result) != nil || result.Name != "Yozora" {
		return false
	}
	for _, s := range config.ToggleKeys {
		if _, ok := result.Enabled[s]; !ok {
			return false
		}
	}
	return true
}

func Dashboard() int { return runDashboard(true) }
func trayPanel() int { return runDashboard(false) }

func runDashboard(startDaemon bool) int {
	if c, _, _ := k32DLL.NewProc("GetConsoleWindow").Call(); c != 0 {
		u32DLL.NewProc("ShowWindow").Call(c, 0)
	}
	owner, release, err := claimPanel(func() (bool, func(), error) { return sysutil.AcquireNamedMutex(launcherSingletonName) }, focusRunningPanel, panelHandoffWait, 100*time.Millisecond)
	if err != nil {
		launcherNotify("Yozora", "Could not start: "+err.Error(), notifyError)
		return 1
	}
	if !owner {
		return 0
	}
	defer release()
	cfgPath, dataDir, _ := config.Paths()
	if err := ensureDashboardConfig(cfgPath); err != nil {
		launcherNotify("Yozora", "Could not prepare the settings file:\n"+err.Error(), notifyError)
		return 1
	}
	endpointPath := dashboardEndpointPath(dataDir)
	wait := trayPanelWait
	if startDaemon {
		wait = dashboardLaunchTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if !startDaemon {
		ep, err := waitDashboard(ctx, endpointPath)
		if err != nil {
			launcherLog(dataDir, "tray panel: daemon endpoint unavailable; not opening")
			return 1
		}
		return presentDashboard(ep, dataDir)
	}
	if ep, err := readDashboardEndpoint(endpointPath); err == nil && probeDashboard(ctx, ep) {
		return presentDashboard(ep, dataDir)
	}
	exe, err := daemonExecutable()
	if err != nil {
		launcherNotify("Yozora", err.Error(), notifyError)
		return 1
	}
	if err := spawnSelf(exe, "serve", true); err != nil {
		launcherNotify("Yozora", "Could not start Yozora:\n"+err.Error(), notifyError)
		return 1
	}
	ep, err := waitDashboard(ctx, endpointPath)
	if err != nil {
		launcherNotify("Yozora", "Yozora did not open its control panel in time.\nDiagnose with:  Yozora.exe doctor", notifyError)
		return 1
	}
	return presentDashboard(ep, dataDir)
}

func claimPanel(acquire func() (bool, func(), error), focus func() bool, wait, step time.Duration) (bool, func(), error) {
	for dl := time.Now().Add(wait); ; {
		if owner, release, err := acquire(); err != nil || owner {
			return owner, release, err
		}
		if focus() || !time.Now().Before(dl) {
			return false, func() {}, nil
		}
		time.Sleep(step)
	}
}

func presentDashboard(ep dashboardEndpoint, dataDir string) int {
	if openDashboardWindow(ep, dataDir) {
		return 0
	}
	launcherNotify("Yozora", "WebView2 is unavailable, so the control panel is opening in your default browser instead.", notifyInfo)
	u, err := dashboardURL(ep)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	openBrowser(u.String())
	fmt.Println("Yozora control panel opened in your browser.")
	return 0
}

func daemonExecutable() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(self); err != nil || st.IsDir() {
		return "", fmt.Errorf("cannot find %s to start Yozora", self)
	}
	return self, nil
}

func spawnSelf(exe, arg string, hide bool) error {
	cmd := exec.Command(exe, arg)
	cmd.Dir = filepath.Dir(exe)
	if hide {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func createPanelEntry(panelHwnd uintptr) uintptr {
	title, _ := syscall.UTF16PtrFromString(panelEntryTitle)
	class, _ := syscall.UTF16PtrFromString(panelEntryClass)
	entry, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), 0, 0, 0, 0, 0, hwndMessage, 0, 0, 0)
	if entry != 0 {
		setPanelEntry(entry, panelHwnd)
	}
	return entry
}

func focusRunningPanel() bool {
	title, _ := syscall.UTF16PtrFromString(panelEntryTitle)
	class, _ := syscall.UTF16PtrFromString(panelEntryClass)
	entry, _, _ := u32DLL.NewProc("FindWindowExW").Call(hwndMessage, 0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	if entry == 0 {
		return false
	}
	prop, _ := syscall.UTF16PtrFromString(panelHWNDProp)
	panel, _, _ := u32DLL.NewProc("GetPropW").Call(entry, uintptr(unsafe.Pointer(prop)))
	if panel == 0 {
		return false
	}
	if live, _, _ := procIsPanelWindow.Call(panel); live == 0 {
		return false
	}
	u32DLL.NewProc("ShowWindow").Call(panel, 9)
	u32DLL.NewProc("SetForegroundWindow").Call(panel)
	return true
}

func scaledWindowSize() (uint, uint) {
	dpi, _, _ := u32DLL.NewProc("GetDpiForSystem").Call()
	if dpi == 0 {
		dpi = 96
	}
	return uint(windowCSSWidth * int(dpi) / 96), uint(windowCSSHeight * int(dpi) / 96)
}

func launcherNotify(title, message string, flags uintptr) {
	t, errT := syscall.UTF16PtrFromString(title)
	m, errM := syscall.UTF16PtrFromString(message)
	if errT == nil && errM == nil {
		u32DLL.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
	}
}

func openDashboardWindow(ep dashboardEndpoint, dataDir string) (ok bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	u, err := dashboardURL(ep)
	if err != nil {
		return false
	}
	defer func() {
		if r := recover(); r != nil {
			launcherLog(dataDir, fmt.Sprintf("webview panic: %v", r))
			ok = false
		}
	}()
	configureWebViewEnv()
	width, height := scaledWindowSize()
	session := &panelSession{dataDir: dataDir}
	session.initEntry()
	defer procDestroyPanelWindow.Call(session.entry)
	go watchDaemonExit(ep.PID, dataDir, session.Quit)
	return runPanelLifecycle(session, u.String(), func() panelView {
		w := webview.NewWithOptions(webview.WebViewOptions{
			AutoFocus: true, DataPath: filepath.Join(dataDir, "webview"),
			WindowOptions: webview.WindowOptions{Title: appWindowTitle, Width: width, Height: height, IconId: 1, Center: true},
		})
		if w == nil {
			return nil
		}
		return &nativePanelView{WebView: w, dataDir: dataDir}
	})
}

type panelSession struct {
	mu               sync.Mutex
	panel            panelView
	entry, panelHwnd uintptr
	dataDir          string
	quitRequested    atomic.Bool
}

func (a *panelSession) initEntry() {
	if a.entry = createPanelEntry(0); a.entry == 0 {
		launcherLog(a.dataDir, "panel entry unavailable; a second launch cannot focus this panel")
	}
}

func (a *panelSession) Quit() { a.quitRequested.Store(true); a.closePanel() }

func (a *panelSession) closePanel() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.panelHwnd != 0 {
		u32DLL.NewProc("PostMessageW").Call(a.panelHwnd, 0x0010, 0, 0)
	}
}

func watchDaemonExit(pid int, dataDir string, onExit func()) {
	h, _, err := k32DLL.NewProc("OpenProcess").Call(0x00100000, 0, uintptr(pid))
	if h == 0 {
		if err == syscall.Errno(87) {
			onExit()
		} else {
			launcherLog(dataDir, fmt.Sprintf("cannot watch daemon pid %d: %v", pid, err))
		}
		return
	}
	defer k32DLL.NewProc("CloseHandle").Call(h)
	k32DLL.NewProc("WaitForSingleObject").Call(h, 0xFFFFFFFF)
	onExit()
}

type panelWindowHook struct {
	original uintptr
	actions  *panelSession
}

var (
	panelWindowHooks = struct {
		sync.RWMutex
		windows map[uintptr]panelWindowHook
	}{windows: make(map[uintptr]panelWindowHook)}
	panelWindowProcCallback = syscall.NewCallback(panelWindowProc)
)

func installPanelWindowHook(hwnd uintptr, actions *panelSession) error {
	if hwnd == 0 {
		return fmt.Errorf("empty panel HWND")
	}
	name := "SetWindowLongPtrW"
	if unsafe.Sizeof(uintptr(0)) == 4 {
		name = "SetWindowLongW"
	}
	original, _, _ := u32DLL.NewProc(name).Call(hwnd, ^uintptr(3), panelWindowProcCallback)
	if original == 0 {
		return fmt.Errorf("%s(GWLP_WNDPROC) failed", name)
	}
	panelWindowHooks.Lock()
	panelWindowHooks.windows[hwnd] = panelWindowHook{original: original, actions: actions}
	panelWindowHooks.Unlock()
	return nil
}

func panelWindowProc(hwnd, msg, wp, lp uintptr) uintptr {
	panelWindowHooks.RLock()
	hook := panelWindowHooks.windows[hwnd]
	panelWindowHooks.RUnlock()
	if (msg == 0x0010 || msg == 0x0002) && hook.actions != nil {
		a := hook.actions
		a.mu.Lock()
		view := a.panel
		a.panel, a.panelHwnd = nil, 0
		a.mu.Unlock()
		setPanelEntry(a.entry, 0)
		if view != nil {
			view.teardown()
		}
	} else if hook.actions != nil && (msg == wmSize || msg == wmShowWindow) {
		var suspend *bool
		if msg == wmSize {
			switch wp {
			case sizeMinimized:
				v := true
				suspend = &v
			case sizeRestored, sizeMaximized:
				v := false
				suspend = &v
			}
		} else {
			v := wp == 0
			suspend = &v
		}
		if suspend != nil {
			a := hook.actions
			a.mu.Lock()
			view := a.panel
			a.mu.Unlock()
			if view != nil {
				view.setSuspended(*suspend)
			}
		}
	}
	r, _, _ := u32DLL.NewProc("CallWindowProcW").Call(hook.original, hwnd, msg, wp, lp)
	if msg == 0x0082 {
		panelWindowHooks.Lock()
		delete(panelWindowHooks.windows, hwnd)
		panelWindowHooks.Unlock()
	}
	return r
}

func launcherLog(dataDir, line string) {
	if f, err := os.OpenFile(filepath.Join(dataDir, "launcher.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
		_ = f.Close()
	}
}

type panelView interface {
	Navigate(string)
	Run()
	Window() unsafe.Pointer
	setSuspended(bool)
	teardown()
}

type nativePanelView struct {
	webview.WebView
	dataDir   string
	closed    bool
	suspended bool
}

type comTrySuspendVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	Invoke         uintptr
}

type comTrySuspendHandler struct {
	vtbl *comTrySuspendVtbl
}

var (
	panelSuspended atomic.Bool
	trySuspendVtbl = comTrySuspendVtbl{
		QueryInterface: syscall.NewCallback(func(this, refiid, object uintptr) uintptr {
			if object == 0 {
				return 0x80004003 // E_POINTER
			}
			if refiid != 0 {
				iid := *(*[16]byte)(unsafe.Pointer(refiid))
				if iid == iidIUnknown || iid == iidTrySuspendHandler {
					*(*uintptr)(unsafe.Pointer(object)) = this
					return 0
				}
			}
			*(*uintptr)(unsafe.Pointer(object)) = 0
			return 0x80004002 // E_NOINTERFACE
		}),
		AddRef:  syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
		Release: syscall.NewCallback(func(this uintptr) uintptr { return 1 }),
		Invoke: syscall.NewCallback(func(this, hr, isSuccessful uintptr) uintptr {
			if panelSuspended.Load() {
				trimPanelProcessTree()
			}
			return 0
		}),
	}
	trySuspendHandlerObj = comTrySuspendHandler{vtbl: &trySuspendVtbl}
)

func trimPanelProcessTree() {
	if err := procEmptyWorkingSet.Find(); err != nil {
		return
	}
	root := uint32(os.Getpid())
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		if h, err := windows.GetCurrentProcess(); err == nil {
			procEmptyWorkingSet.Call(uintptr(h))
		}
		return
	}
	defer windows.CloseHandle(snap)

	children := make(map[uint32][]uint32)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err == nil {
		for {
			children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
			if err := windows.Process32Next(snap, &entry); err != nil {
				break
			}
		}
	}

	seen := map[uint32]bool{root: true}
	queue := []uint32{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
			procEmptyWorkingSet.Call(uintptr(h))
			_ = windows.CloseHandle(h)
		}
		for _, ch := range children[pid] {
			if !seen[ch] {
				seen[ch] = true
				queue = append(queue, ch)
			}
		}
	}
}

func chromiumFromView(view any) (*edge.Chromium, bool) {
	v := reflect.ValueOf(view)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return nil, false
	}
	if field := v.Elem().FieldByName("browser"); field.IsValid() && field.CanAddr() {
		chromium, ok := reflect.NewAt(field.Type(), field.Addr().UnsafePointer()).Elem().Interface().(*edge.Chromium)
		return chromium, ok && chromium != nil
	}
	return nil, false
}

func callPanelCOM(object unsafe.Pointer, slot int) uintptr {
	return callPanelCOMArgs(object, slot)
}

func callPanelCOMArgs(object unsafe.Pointer, slot int, args ...uintptr) uintptr {
	table := *(*unsafe.Pointer)(object)
	method := *(*uintptr)(unsafe.Add(table, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 0, 1+len(args))
	callArgs = append(callArgs, uintptr(object))
	callArgs = append(callArgs, args...)
	r, _, _ := syscall.SyscallN(method, callArgs...)
	return r
}

func (v *nativePanelView) setSuspended(suspend bool) {
	if v.closed || v.suspended == suspend {
		return
	}
	browser, ok := chromiumFromView(v.WebView)
	if !ok {
		return
	}
	if suspend {
		panelSuspended.Store(true)
		if c := browser.GetController(); c != nil {
			_ = browser.Hide()
		}
		if wv3 := browser.GetICoreWebView2_3(); wv3 != nil {
			callPanelCOMArgs(unsafe.Pointer(wv3), webViewSlotTrySuspend, uintptr(unsafe.Pointer(&trySuspendHandlerObj)))
			callPanelCOM(unsafe.Pointer(wv3), webViewSlotRelease)
		}
		v.suspended = true
		trimPanelProcessTree()
	} else {
		panelSuspended.Store(false)
		if wv3 := browser.GetICoreWebView2_3(); wv3 != nil {
			callPanelCOMArgs(unsafe.Pointer(wv3), webViewSlotResume)
			callPanelCOM(unsafe.Pointer(wv3), webViewSlotRelease)
		}
		if c := browser.GetController(); c != nil {
			_ = browser.Show()
		}
		v.suspended = false
	}
	runtime.KeepAlive(browser)
}

func (v *nativePanelView) teardown() {
	if v.closed {
		return
	}
	v.closed = true
	browser, ok := chromiumFromView(v.WebView)
	if !ok {
		launcherLog(v.dataDir, "webview teardown: browser field unavailable or incompatible")
		return
	}
	if c := browser.GetController(); c != nil {
		if hr := callPanelCOM(unsafe.Pointer(c), webViewCtrlSlotClose); int32(hr) < 0 {
			launcherLog(v.dataDir, fmt.Sprintf("webview Close: HRESULT %#x", hr))
		}
		callPanelCOM(unsafe.Pointer(c), webViewSlotRelease)
	}
	if env := browser.Environment(); env != nil {
		callPanelCOM(unsafe.Pointer(env), webViewSlotRelease)
	}
	runtime.KeepAlive(browser)
}

func setPanelEntry(entry, panel uintptr) {
	if entry != 0 {
		prop, _ := syscall.UTF16PtrFromString(panelHWNDProp)
		u32DLL.NewProc("SetPropW").Call(entry, uintptr(unsafe.Pointer(prop)), panel)
	}
}

func runPanelLifecycle(a *panelSession, u string, factory func() panelView) bool {
	if a.quitRequested.Load() {
		return true
	}
	view := factory()
	if view == nil {
		launcherLog(a.dataDir, "webview unavailable; falling back to browser")
		return false
	}
	hwnd := uintptr(view.Window())
	a.mu.Lock()
	a.panel, a.panelHwnd = view, hwnd
	a.mu.Unlock()
	setPanelEntry(a.entry, hwnd)
	if err := installPanelWindowHook(hwnd, a); err != nil {
		launcherLog(a.dataDir, "panel close hook: "+err.Error())
	}
	view.Navigate(u)
	if a.quitRequested.Load() {
		a.closePanel()
	}
	view.Run()
	a.mu.Lock()
	remaining := a.panel
	a.panel, a.panelHwnd = nil, 0
	a.mu.Unlock()
	if remaining != nil {
		remaining.teardown()
	}
	setPanelEntry(a.entry, 0)
	return true
}

var (
	_ tray.Controller = (*daemonTray)(nil)
	_ tray.TrackHider = (*daemonTray)(nil)
)

type daemonTray struct {
	cfg       *config.Holder
	stop      func()
	dataDir   string
	panelLive bool
	eng       *presence.Engine
	quitting  atomic.Bool
	update    *update.Service
	dev       any
}

func (d *daemonTray) UpdateVersion() string {
	if d.update == nil || !d.update.Active() || !d.cfg.Get().Update.Check {
		return ""
	}
	v, _ := d.update.Available()
	return v
}

func (d *daemonTray) InstallUpdate() {
	go func() {
		if err := d.update.Install(context.Background()); err != nil && !errors.Is(err, update.ErrBusy) {
			log.Printf("tray: update: %v", err)
			launcherNotify("Yozora", "Could not update Yozora:\n"+err.Error(), notifyError)
		}
	}()
}

func (d *daemonTray) ShowPanel() {
	if d.quitting.Load() {
		return
	}
	if !d.panelLive {
		go func() {
			cfgPath, _, _ := config.Paths()
			if err := ensureDashboardConfig(cfgPath); err != nil {
				launcherNotify("Yozora", "Could not prepare the settings file:\n"+err.Error(), notifyError)
				return
			}
			launcherNotify("Yozora", "The control panel is not available in this session. Quit Yozora and open it again to use it.", notifyInfo)
		}()
		return
	}
	if focusRunningPanel() {
		return
	}
	u32DLL.NewProc("AllowSetForegroundWindow").Call(uintptr(0xFFFFFFFF))
	exe, err := daemonExecutable()
	if err == nil {
		err = spawnSelf(exe, "panel", false)
	}
	if err != nil {
		log.Printf("tray: open control panel: %v", err)
	}
}

func (d *daemonTray) Language() string {
	if d.cfg == nil {
		return config.DefaultLanguage
	}
	return d.cfg.Get().UI.Language
}

func (d *daemonTray) Quit() {
	if d.quitting.CompareAndSwap(false, true) {
		log.Println("tray: quit requested")
		d.stop()
	}
}

func (d *daemonTray) MenuState() tray.State {
	var st tray.State
	if d.eng != nil {
		s := d.eng.Status()
		st.Title, st.Artist, st.Paused, st.Hidden, st.CanHide = s.Title, s.Artist, s.Paused, s.Hidden, d.cfg != nil && strings.TrimSpace(s.Title) != "" && (s.Dev == nil || !s.Dev.Active)
	}
	if d.cfg != nil {
		blocked := d.cfg.Get().Sources.Blocked
		st.Sources = map[string]bool{}
		for _, key := range []string{"youtube", "twitch", "youtube_tabs"} {
			st.Sources[key] = !player.IsBlocked(player.Track{Source: key}, blocked)
		}
	}
	st.DevProjectNames = d.devProjectState()
	return st
}

func (d *daemonTray) asyncCfg(label string, fn func() error) {
	go func() {
		if err := fn(); err != nil {
			log.Printf("tray: %s: %v", label, err)
		}
	}()
}

func (d *daemonTray) HideTrack(title, artist string) {
	if d.cfg != nil && strings.TrimSpace(title) != "" {
		d.asyncCfg("hide song", func() error {
			return server.AddHiddenRule(d.cfg.Path(), d.cfg, player.HiddenRule{Artist: artist, Title: title})
		})
	}
}

func (d *daemonTray) UnhideTrack(title, artist string) {
	if d.cfg != nil && strings.TrimSpace(title) != "" {
		d.asyncCfg("show song", func() error {
			return server.UnhideTrack(d.cfg.Path(), d.cfg, player.Track{Title: title, Artist: artist})
		})
	}
}

func (d *daemonTray) SetSource(key string, on bool) {
	if d.cfg != nil {
		d.asyncCfg("save "+key+" switch", func() error { return server.SetSourceEnabled(d.cfg.Path(), d.cfg, key, on) })
	}
}

func (d *daemonTray) PauseFor(dur time.Duration) {
	if d.eng != nil {
		d.eng.Pause(time.Now().Add(dur))
	}
}
func (d *daemonTray) PauseUntilResumed() {
	if d.eng != nil {
		d.eng.Pause(time.Time{})
	}
}
func (d *daemonTray) Resume() {
	if d.eng != nil {
		d.eng.Resume()
	}
}

func startDaemonTray(cfg *config.Holder, stop func(), dataDir string, panelLive bool, eng *presence.Engine, upd *update.Service, dev any) func() {
	t, done := tray.New(&daemonTray{cfg: cfg, stop: stop, dataDir: dataDir, panelLive: panelLive, eng: eng, update: upd, dev: dev}), make(chan struct{})
	go func() {
		defer close(done)
		if err := t.Run(); err != nil {
			log.Printf("tray: %v", err)
		}
	}()
	return func() {
		t.PostClose()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}
