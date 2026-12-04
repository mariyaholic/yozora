//go:build windows

package sysutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const fakeTrayClass = "YozoraTrayHostTest"

func runFakeTray() {
	runtime.LockOSThread()
	inst, _, _ := modKernel32.NewProc("GetModuleHandleW").Call(0)
	class, _ := syscall.UTF16PtrFromString(fakeTrayClass)
	wc := struct {
		cbSize, style                    uint32
		wndProc                          uintptr
		clsExtra, wndExtra               int32
		instance, icon, cursor, bg, menu uintptr
		className                        *uint16
		iconSm                           uintptr
	}{instance: inst, className: class, wndProc: syscall.NewCallback(func(h, msg, wp, lp uintptr) uintptr {
		if msg == 0x0111 && wp&0xffff == 1002 {
			modUser32.NewProc("PostQuitMessage").Call(0)
			return 0
		}
		r, _, _ := modUser32.NewProc("DefWindowProcW").Call(h, msg, wp, lp)
		return r
	})}
	wc.cbSize = uint32(unsafe.Sizeof(wc))
	modUser32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))
	if h, _, _ := modUser32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, inst, 0); h == 0 {
		os.Exit(3)
	}
	var m [64]byte
	for {
		if r, _, _ := modUser32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m[0])), 0, 0, 0); r == 0 || r == ^uintptr(0) {
			os.Exit(0)
		}
		modUser32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m[0])))
	}
}

func TestMain(m *testing.M) {
	switch os.Getenv("YOZORA_SYSUTIL_HELPER") {
	case "tray":
		runFakeTray()
	case "daemon":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestAutostartMutexRegionAndStop(t *testing.T) {
	for _, c := range []struct{ in, exe, args string }{
		{`"C:\Program Files\Yozora\Yozora.exe" serve`, `C:\Program Files\Yozora\Yozora.exe`, "serve"},
		{`C:\Y\Yozora.exe serve`, `C:\Y\Yozora.exe`, "serve"}, {`"C:\Y\Yozora.exe"`, `C:\Y\Yozora.exe`, ""}, {"", "", ""},
	} {
		if exe, args := splitRunCommand(c.in); exe != c.exe || args != c.args {
			t.Errorf("splitRunCommand(%q) = %q, %q", c.in, exe, args)
		}
	}
	exe, tmp := `C:\Users\u\AppData\Local\Programs\Yozora\Yozora.exe`, `C:\Users\u\AppData\Local\Temp`
	for _, c := range []struct {
		reg, exe string
		want     bool
	}{{autostartCommand(exe), exe, false}, {`"D:\Old\Yozora.exe" serve`, exe, true}, {`"` + exe + `"`, exe, true}, {`"D:\Old\Yozora.exe" serve`, tmp + `\go-build123\yozora.exe`, false}} {
		if autostartNeedsRewrite(c.reg, c.exe, tmp) != c.want {
			t.Errorf("autostartNeedsRewrite(%q) != %v", c.reg, c.want)
		}
	}
	if !withinDir(`C:\Temp\a\b.exe`, `c:\temp`) || withinDir(`C:\Temporary\b.exe`, `C:\Temp`) {
		t.Fatal("withinDir failed")
	}
	name := "YozoraAutostartTest" + strconv.Itoa(os.Getpid())
	t.Cleanup(func() { _ = deleteRunValue(name) })
	if rewrote, err := repairAutostart(name, `C:\New\Yozora.exe`, t.TempDir()); err != nil || rewrote {
		t.Fatalf("absent: %v %v", rewrote, err)
	}
	_ = writeRunValue(name, `"C:\Old\Yozora.exe" serve`)
	if rewrote, err := repairAutostart(name, `C:\New\Yozora.exe`, t.TempDir()); err != nil || !rewrote {
		t.Fatalf("stale: %v %v", rewrote, err)
	}
	_ = deleteRunValue("YozoraAutostartMissingTest" + strconv.Itoa(os.Getpid()))
	_ = UserRegion()
	mname := `Local\yozora-test-` + strconv.Itoa(os.Getpid()) + `-` + strconv.FormatInt(time.Now().UnixNano(), 10)
	owned, rel, err := AcquireNamedMutex(mname)
	if err != nil || !owned {
		t.Fatalf("first mutex = %v %v", owned, err)
	}
	defer rel()
	if owned2, rel2, err2 := AcquireNamedMutex(mname); err2 != nil || owned2 {
		if rel2 != nil {
			rel2()
		}
		t.Fatalf("second mutex = %v %v", owned2, err2)
	}
	src, err := os.ReadFile(filepath.Join("..", "tray", "tray.go"))
	if err != nil || !regexp.MustCompile(`trayClassName\s*=\s*"`+trayHostClass+`"`).Match(src) || !regexp.MustCompile(`cmdQuit\s*=\s*1002\b`).Match(src) {
		t.Fatalf("tray constants mismatch: %v", err)
	}
	if StopRunning(filepath.Join(t.TempDir(), "missing.json"), time.Second) != nil || StopDaemon(filepath.Join(t.TempDir(), "missing.json"), `C:\Windows\System32\cmd.exe`) == nil {
		t.Fatal("missing file handling failed")
	}
	tmpJSON := filepath.Join(t.TempDir(), "dashboard.json")
	cmd := exec.Command(`C:\Windows\System32\cmd.exe`, "/c", "ping", "127.0.0.1", "-n", "60", ">NUL")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	_ = os.WriteFile(tmpJSON, []byte(`{"pid":`+strconv.Itoa(cmd.Process.Pid)+`}`), 0o644)
	if StopDaemon(tmpJSON, `C:\other.exe`) == nil || StopDaemon(tmpJSON, `C:\Windows\System32\cmd.exe`) != nil {
		t.Fatal("StopDaemon path guard/termination failed")
	}
}
