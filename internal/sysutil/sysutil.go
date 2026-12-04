//go:build windows

package sysutil

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
)

const (
	singleInstanceName = `Local\uika-resonance-singleton`
	runKeySubkey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName       = "UikaResonance"
	trayHostClass      = "YozoraTrayHost"
	stillActive        = 259
	stopPollInterval   = 100 * time.Millisecond
)

func acquireNamedMutex(name string) (bool, func(), error) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false, func() {}, err
	}
	h, _, callErr := modKernel32.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if h == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno != 0 {
			return false, func() {}, fmt.Errorf("sysutil: create mutex %s: %w", name, errno)
		}
		return false, func() {}, fmt.Errorf("sysutil: CreateMutexW %s returned a null handle", name)
	}
	if callErr == syscall.ERROR_ALREADY_EXISTS {
		modKernel32.NewProc("CloseHandle").Call(h)
		return false, func() {}, nil
	}
	return true, func() { modKernel32.NewProc("CloseHandle").Call(h) }, nil
}

func AcquireNamedMutex(name string) (bool, func(), error) { return acquireNamedMutex(name) }
func AcquireSingleInstance() (bool, func(), error)        { return acquireNamedMutex(singleInstanceName) }

func openRunKey(create bool) (uintptr, error) {
	path, err := syscall.UTF16PtrFromString(runKeySubkey)
	if err != nil {
		return 0, err
	}
	var h, r1 uintptr
	if create {
		r1, _, _ = modAdvapi32.NewProc("RegCreateKeyExW").Call(0x80000001, uintptr(unsafe.Pointer(path)), 0, 0, 0, 0x0003, 0, uintptr(unsafe.Pointer(&h)), 0)
	} else {
		r1, _, _ = modAdvapi32.NewProc("RegOpenKeyExW").Call(0x80000001, uintptr(unsafe.Pointer(path)), 0, 0x0003, uintptr(unsafe.Pointer(&h)))
	}
	if r1 != 0 {
		return 0, fmt.Errorf("sysutil: run key: %w", syscall.Errno(r1))
	}
	return h, nil
}

func readRunValue(name string) (string, bool) {
	h, err := openRunKey(false)
	if err != nil {
		return "", false
	}
	defer modAdvapi32.NewProc("RegCloseKey").Call(h)
	vn, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	buf := make([]uint16, 512)
	for range 2 {
		var typ uint32
		sz := uint32(len(buf) * 2)
		switch r1, _, _ := modAdvapi32.NewProc("RegQueryValueExW").Call(h, uintptr(unsafe.Pointer(vn)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz))); r1 {
		case 0:
			return syscall.UTF16ToString(buf[:min(int(sz/2), len(buf))]), true
		case 234:
			buf = make([]uint16, sz/2+1)
		default:
			return "", false
		}
	}
	return "", false
}

func writeRunValue(name, command string) error {
	h, err := openRunKey(true)
	if err != nil {
		return err
	}
	defer modAdvapi32.NewProc("RegCloseKey").Call(h)
	vn, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	data, err := syscall.UTF16FromString(command)
	if err != nil {
		return err
	}
	if r1, _, _ := modAdvapi32.NewProc("RegSetValueExW").Call(h, uintptr(unsafe.Pointer(vn)), 0, 1, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2)); r1 != 0 {
		return fmt.Errorf("sysutil: set run value: %w", syscall.Errno(r1))
	}
	return nil
}

func deleteRunValue(name string) error {
	h, err := openRunKey(false)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer modAdvapi32.NewProc("RegCloseKey").Call(h)
	vn, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	if r1, _, _ := modAdvapi32.NewProc("RegDeleteValueW").Call(h, uintptr(unsafe.Pointer(vn))); r1 != 0 && syscall.Errno(r1) != syscall.ERROR_FILE_NOT_FOUND {
		return fmt.Errorf("sysutil: delete run value: %w", syscall.Errno(r1))
	}
	return nil
}

func autostartCommand(exe string) string { return `"` + exe + `" serve` }

func splitRunCommand(cmd string) (exe, args string) {
	cmd = strings.TrimSpace(cmd)
	if rest, ok := strings.CutPrefix(cmd, `"`); ok {
		if a, b, ok := strings.Cut(rest, `"`); ok {
			return a, strings.TrimSpace(b)
		}
		return rest, ""
	}
	a, b, _ := strings.Cut(cmd, " ")
	return a, strings.TrimSpace(b)
}

func samePath(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func withinDir(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(dir)), strings.ToLower(filepath.Clean(path)))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func autostartNeedsRewrite(registered, exe, tempDir string) bool {
	if strings.TrimSpace(exe) == "" || withinDir(exe, tempDir) {
		return false
	}
	path, args := splitRunCommand(registered)
	return !samePath(path, exe) || !strings.EqualFold(args, "serve")
}

func InstallAutostart() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return writeRunValue(runValueName, autostartCommand(exe))
}

func RemoveAutostart() error { return deleteRunValue(runValueName) }
func AutostartEnabled() bool { _, ok := readRunValue(runValueName); return ok }

func RepairAutostart() (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	return repairAutostart(runValueName, exe, os.TempDir())
}

func repairAutostart(name, exe, tempDir string) (bool, error) {
	registered, ok := readRunValue(name)
	if !ok || !autostartNeedsRewrite(registered, exe, tempDir) {
		return false, nil
	}
	return true, writeRunValue(name, autostartCommand(exe))
}

func UserRegion() string {
	for _, spec := range []struct {
		name string
		n    int
	}{{"GetUserDefaultGeoName", 16}, {"GetUserDefaultLocaleName", 86}} {
		if p := modKernel32.NewProc(spec.name); p.Find() == nil {
			buf := make([]uint16, spec.n)
			if n, _, _ := p.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n > 1 {
				return syscall.UTF16ToString(buf)
			}
		}
	}
	return ""
}

func endpointPID(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("sysutil: read dashboard endpoint: %w", err)
	}
	var e struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(b, &e) != nil {
		return 0, errors.New("sysutil: dashboard endpoint json malformed")
	}
	if e.PID <= 0 {
		return 0, errors.New("sysutil: dashboard endpoint pid absent or non-positive")
	}
	return e.PID, nil
}

func processImageName(h uintptr) string {
	var buf [32768]uint16
	sz := uint32(len(buf))
	if r, _, _ := modKernel32.NewProc("QueryFullProcessImageNameW").Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz))); r == 0 || sz == 0 || sz > uint32(len(buf)) {
		return ""
	}
	return syscall.UTF16ToString(buf[:sz])
}

func pidInfo(pid int) (image string, alive bool) {
	h, _, _ := modKernel32.NewProc("OpenProcess").Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		return "", false
	}
	defer modKernel32.NewProc("CloseHandle").Call(h)
	var code uint32
	r, _, _ := modKernel32.NewProc("GetExitCodeProcess").Call(h, uintptr(unsafe.Pointer(&code)))
	return processImageName(h), r != 0 && code == stillActive
}

func StopDaemon(dashboardJSONPath, expectedExe string) error {
	if strings.TrimSpace(expectedExe) == "" {
		return errors.New("sysutil: expected daemon path is empty")
	}
	pid, err := endpointPID(dashboardJSONPath)
	if err != nil {
		return err
	}
	guard, err := filepath.Abs(expectedExe)
	if err != nil {
		return fmt.Errorf("sysutil: resolve guard exe: %w", err)
	}
	guard = filepath.Clean(guard)
	h, _, _ := modKernel32.NewProc("OpenProcess").Call(0x1001, 0, uintptr(pid))
	if h == 0 {
		return fmt.Errorf("sysutil: cannot open daemon pid %d", pid)
	}
	defer modKernel32.NewProc("CloseHandle").Call(h)
	name := processImageName(h)
	if name == "" {
		return fmt.Errorf("sysutil: cannot read image path for pid %d", pid)
	}
	if !strings.EqualFold(filepath.Clean(name), guard) {
		return fmt.Errorf("sysutil: refusing to stop pid %d (image %q does not match %q)", pid, name, guard)
	}
	var code uint32
	if r, _, _ := modKernel32.NewProc("GetExitCodeProcess").Call(h, uintptr(unsafe.Pointer(&code))); r == 0 {
		return fmt.Errorf("sysutil: cannot read exit status for pid %d", pid)
	}
	if code != stillActive {
		return fmt.Errorf("sysutil: daemon pid %d is no longer running", pid)
	}
	if r, _, _ := modKernel32.NewProc("TerminateProcess").Call(h, 1); r == 0 {
		return fmt.Errorf("sysutil: terminate daemon pid %d failed", pid)
	}
	return nil
}

func StopRunning(dashboardJSONPath string, wait time.Duration) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return stopRunning(dashboardJSONPath, exe, trayHostClass, wait)
}

func stopRunning(dashboardJSONPath, exe, trayClass string, wait time.Duration) error {
	deadline, panelPID := time.Now().Add(wait), 0
	if class, err := syscall.UTF16PtrFromString(trayClass); err == nil {
		if hwnd, _, _ := modUser32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0); hwnd != 0 {
			var pid uint32
			modUser32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if img, _ := pidInfo(int(pid)); pid != 0 && samePath(img, exe) {
				panelPID = int(pid)
				modUser32.NewProc("PostMessageW").Call(hwnd, 0x0111, 1002, 0)
			}
		}
	}
	panelGone := func() bool { _, alive := pidInfo(panelPID); return panelPID == 0 || !alive }
	gone := func() bool { return panelGone() && !daemonRunning(dashboardJSONPath, exe) }
	for !panelGone() && time.Now().Before(deadline) {
		time.Sleep(stopPollInterval)
	}
	if daemonRunning(dashboardJSONPath, exe) {
		_ = StopDaemon(dashboardJSONPath, exe)
		for !gone() && time.Now().Before(deadline.Add(2*time.Second)) {
			time.Sleep(stopPollInterval)
		}
	}
	if !gone() {
		return errors.New("sysutil: Yozora is still running")
	}
	return nil
}

func daemonRunning(dashboardJSONPath, exe string) bool {
	pid, err := endpointPID(dashboardJSONPath)
	if err != nil {
		return false
	}
	name, alive := pidInfo(pid)
	guard, err := filepath.Abs(exe)
	return alive && name != "" && err == nil && strings.EqualFold(filepath.Clean(name), filepath.Clean(guard))
}
