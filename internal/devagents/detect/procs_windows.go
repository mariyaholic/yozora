//go:build windows && yozoradev

package detect

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RunningProcesses lists running executables whose name appears in apps. Only
// those processes have their full path read.
func RunningProcesses(apps []App) ([]Process, error) {
	want := map[string]bool{}
	for _, a := range apps {
		want[strings.ToLower(a.Exe)] = true
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []Process
	seen := map[string]bool{}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		name := windows.UTF16ToString(e.ExeFile[:])
		if !want[strings.ToLower(name)] {
			continue
		}
		p := Process{Exe: name, Path: imagePath(e.ProcessID)}
		key := strings.ToLower(name + "\x00" + p.Path)
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}
