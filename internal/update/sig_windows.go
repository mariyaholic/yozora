//go:build windows

package update

import (
	"syscall"
	"unsafe"
)

var (
	modWintrust           = syscall.NewLazyDLL("wintrust.dll")
	procVerify            = modWintrust.NewProc("WinVerifyTrust")
	procProvData          = modWintrust.NewProc("WTHelperProvDataFromStateData")
	procProvSgnr          = modWintrust.NewProc("WTHelperGetProvSignerFromChain")
	procProvCert          = modWintrust.NewProc("WTHelperGetProvCertFromChain")
	procNameStr           = syscall.NewLazyDLL("crypt32.dll").NewProc("CertGetNameStringW")
	procMove              = syscall.NewLazyDLL("kernel32.dll").NewProc("RtlMoveMemory")
	actionGenericVerifyV2 = [16]byte{0x6b, 0xc5, 0x0a, 0x00, 0x44, 0xcd, 0xd0, 0x11, 0x8c, 0xc2, 0x00, 0xc0, 0x4f, 0xc2, 0x95, 0xee}
)

type wintrustFileInfo struct {
	cbStruct     uint32
	filePath     *uint16
	file         uintptr
	knownSubject uintptr
}

type wintrustData struct {
	cbStruct          uint32
	policyCallback    uintptr
	sipClient         uintptr
	uiChoice          uint32
	revocationChecks  uint32
	unionChoice       uint32
	file              *wintrustFileInfo
	stateAction       uint32
	stateData         uintptr
	urlReference      *uint16
	provFlags         uint32
	uiContext         uint32
	signatureSettings uintptr
}

func FileSignature(path string) Signature {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return Signature{}
	}
	file := wintrustFileInfo{filePath: p}
	file.cbStruct = uint32(unsafe.Sizeof(file))
	data := wintrustData{uiChoice: 2, unionChoice: 1, file: &file, stateAction: 1, provFlags: 0x1000}
	data.cbStruct = uint32(unsafe.Sizeof(data))
	r, _, _ := procVerify.Call(^uintptr(0), uintptr(unsafe.Pointer(&actionGenericVerifyV2)), uintptr(unsafe.Pointer(&data)))
	defer func() {
		data.stateAction = 2
		procVerify.Call(^uintptr(0), uintptr(unsafe.Pointer(&actionGenericVerifyV2)), uintptr(unsafe.Pointer(&data)))
	}()
	if int32(r) != 0 {
		return Signature{}
	}
	subject := signerSubject(data.stateData)
	if subject == "" {
		return Signature{}
	}
	return Signature{Valid: true, Subject: subject}
}

func signerSubject(state uintptr) string {
	if state == 0 {
		return ""
	}
	prov, _, _ := procProvData.Call(state)
	if prov == 0 {
		return ""
	}
	sgnr, _, _ := procProvSgnr.Call(prov, 0, 0, 0)
	if sgnr == 0 {
		return ""
	}
	cert, _, _ := procProvCert.Call(sgnr, 0)
	if cert == 0 {
		return ""
	}
	var ctx uintptr
	procMove.Call(uintptr(unsafe.Pointer(&ctx)), cert+unsafe.Sizeof(uintptr(0)), unsafe.Sizeof(ctx))
	if ctx == 0 {
		return ""
	}
	var buf [512]uint16
	strType := uint32(3)
	if n, _, _ := procNameStr.Call(ctx, 2, 0, uintptr(unsafe.Pointer(&strType)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n <= 1 {
		return ""
	}
	return syscall.UTF16ToString(buf[:])
}
