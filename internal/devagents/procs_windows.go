//go:build windows && yozoradev

package devagents

import (
	"syscall"
	"unsafe"
)

func listRunningProcesses() []string {
	hSnap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(hSnap)

	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := syscall.Process32First(hSnap, &entry); err != nil {
		return nil
	}
	var procs []string
	for {
		if name := syscall.UTF16ToString(entry.ExeFile[:]); name != "" {
			procs = append(procs, name)
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		if err := syscall.Process32Next(hSnap, &entry); err != nil {
			break
		}
	}
	return procs
}
