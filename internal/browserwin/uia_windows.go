//go:build windows && (amd64 || arm64)

package browserwin

import (
	"errors"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"

	"uika-resonance/internal/wrt"
)

type uiaVariant struct {
	VT         uint16
	Reserved   [3]uint16
	Data, Tail uint64
}

var (
	uiaBusy         atomic.Bool
	ole32           = syscall.NewLazyDLL("ole32.dll")
	oleaut32        = syscall.NewLazyDLL("oleaut32.dll")
	automationCLSID = wrt.MustGUID("ff48dba4-60ef-4201-aa87-54103eef594e")
	automationIID   = wrt.MustGUID("30cbe57d-d9d0-452a-ab13-7ac5ac4825ee")
	automation2IID  = wrt.MustGUID("34723aff-0c9d-49d0-9896-7ab52df8cd8a")
)

func clearVariant(v *uiaVariant) { oleaut32.NewProc("VariantClear").Call(uintptr(unsafe.Pointer(v))) }

//go:uintptrescapes
func uiaCall(o *wrt.Object, slot int, args ...uintptr) (uintptr, error) {
	hr, err := wrt.VtCall(o, slot, args...)
	runtime.KeepAlive(o)
	return hr, err
}

func openUIA(hwnd uintptr) (*wrt.Object, *wrt.Object, func(), error) {
	var cleanups []func()
	cleanup := func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}
	if !uiaBusy.CompareAndSwap(false, true) {
		return nil, nil, cleanup, ErrUIABusy
	}
	cleanups = append(cleanups, func() { uiaBusy.Store(false) })
	runtime.LockOSThread()
	cleanups = append(cleanups, runtime.UnlockOSThread)
	if hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 0); int32(hr) < 0 {
		return nil, nil, cleanup, errors.New("UIA COM initialization failed")
	}
	cleanups = append(cleanups, func() { ole32.NewProc("CoUninitialize").Call() })
	var p, a2Ptr, rootPtr unsafe.Pointer
	hr, _, _ := ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(automationCLSID)), 0, 1, uintptr(unsafe.Pointer(automationIID)), uintptr(unsafe.Pointer(&p)))
	automation := wrt.NewObject(p)
	cleanups = append(cleanups, automation.Release)
	if int32(hr) < 0 || !automation.Valid() {
		return nil, nil, cleanup, errors.New("UIA activation failed")
	}
	if _, err := uiaCall(automation, 0, uintptr(unsafe.Pointer(automation2IID)), uintptr(unsafe.Pointer(&a2Ptr))); err == nil {
		if a2 := wrt.NewObject(a2Ptr); a2.Valid() {
			_, _ = uiaCall(a2, 61, 1500)
			_, _ = uiaCall(a2, 63, 1500)
			a2.Release()
		}
	}
	_, err := uiaCall(automation, 6, hwnd, uintptr(unsafe.Pointer(&rootPtr)))
	root := wrt.NewObject(rootPtr)
	cleanups = append(cleanups, root.Release)
	if err != nil || !root.Valid() {
		return nil, nil, cleanup, errors.New("UIA window unavailable")
	}
	return automation, root, cleanup, nil
}

func ReadAddressBar(hwnd uintptr) (string, error) {
	automation, root, cleanup, err := openUIA(hwnd)
	defer cleanup()
	if err != nil {
		return "", err
	}
	var conds []*wrt.Object
	defer func() {
		for i := len(conds) - 1; i >= 0; i-- {
			conds[i].Release()
		}
	}()
	mk := func(slot int, args ...uintptr) (*wrt.Object, error) {
		var out unsafe.Pointer
		_, err := uiaCall(automation, slot, append(args, uintptr(unsafe.Pointer(&out)))...)
		o := wrt.NewObject(out)
		conds = append(conds, o)
		if err != nil || !o.Valid() {
			return nil, errors.New("UIA condition failed")
		}
		return o, nil
	}
	editVal := uiaVariant{VT: 3, Data: 50004}
	edit, err := mk(23, 30003, uintptr(unsafe.Pointer(&editVal)))
	if err != nil {
		return "", err
	}
	var orCond *wrt.Object
	for _, spec := range []struct {
		id   uintptr
		text string
	}{{30012, "OmniboxViewViews"}, {30011, "urlbar-input"}, {30005, "Address and search bar"}, {30011, "view_1017"}} {
		utf, err := syscall.UTF16FromString(spec.text)
		if err != nil {
			return "", err
		}
		b, _, _ := oleaut32.NewProc("SysAllocString").Call(uintptr(unsafe.Pointer(&utf[0])))
		if b == 0 {
			return "", errors.New("UIA BSTR allocation failed")
		}
		v := uiaVariant{VT: 8, Data: uint64(b)}
		c, err := mk(23, spec.id, uintptr(unsafe.Pointer(&v)))
		clearVariant(&v)
		if err != nil {
			return "", err
		}
		if orCond == nil {
			orCond = c
		} else if orCond, err = mk(28, orCond.RawPtr(), c.RawPtr()); err != nil {
			return "", err
		}
	}
	selector, err := mk(25, edit.RawPtr(), orCond.RawPtr())
	if err != nil {
		return "", err
	}
	var foundPtr unsafe.Pointer
	_, err = uiaCall(root, 5, 4, selector.RawPtr(), uintptr(unsafe.Pointer(&foundPtr)))
	found := wrt.NewObject(foundPtr)
	defer found.Release()
	if err != nil || !found.Valid() {
		return "", errors.New("UIA omnibox unavailable")
	}
	var focused int32
	if _, err = uiaCall(found, 26, uintptr(unsafe.Pointer(&focused))); err != nil || focused != 0 {
		return "", ErrOmniboxFocused
	}
	var value uiaVariant
	defer clearVariant(&value)
	if _, err = uiaCall(found, 10, 30045, uintptr(unsafe.Pointer(&value))); err != nil {
		return "", err
	}
	if value.VT != 8 || value.Data == 0 {
		return "", errors.New("UIA omnibox value unavailable")
	}
	n, _, _ := oleaut32.NewProc("SysStringLen").Call(uintptr(value.Data))
	if n > 8192 {
		return "", errors.New("UIA omnibox value too long")
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&value.Data))), int(n))), nil
}

func ReadTabNames(hwnd uintptr, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	automation, root, cleanup, err := openUIA(hwnd)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	value := uiaVariant{VT: 3, Data: 50019}
	var condPtr, arrPtr unsafe.Pointer
	_, err = uiaCall(automation, 23, 30003, uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&condPtr)))
	cond := wrt.NewObject(condPtr)
	defer cond.Release()
	if err != nil || !cond.Valid() {
		return nil, errors.New("UIA tab condition unavailable")
	}
	_, err = uiaCall(root, 6, 4, cond.RawPtr(), uintptr(unsafe.Pointer(&arrPtr)))
	arr := wrt.NewObject(arrPtr)
	defer arr.Release()
	if err != nil || !arr.Valid() {
		return nil, errors.New("UIA tabs unavailable")
	}
	var count int32
	if _, err = uiaCall(arr, 3, uintptr(unsafe.Pointer(&count))); err != nil || count < 0 {
		return nil, errors.New("UIA tab count unavailable")
	}
	count = min(count, int32(min(limit, 200)))
	names := make([]string, 0, int(count))
	for i := int32(0); i < count; i++ {
		var elemPtr, name unsafe.Pointer
		_, err := uiaCall(arr, 4, uintptr(i), uintptr(unsafe.Pointer(&elemPtr)))
		elem := wrt.NewObject(elemPtr)
		if err != nil || !elem.Valid() {
			elem.Release()
			return append(names, ""), errors.New("UIA tab unavailable")
		}
		_, err = uiaCall(elem, 23, uintptr(unsafe.Pointer(&name)))
		elem.Release()
		if err != nil {
			if name != nil {
				oleaut32.NewProc("SysFreeString").Call(uintptr(name))
			}
			return append(names, ""), errors.New("UIA tab name unavailable")
		}
		s := ""
		if name != nil {
			if n, _, _ := oleaut32.NewProc("SysStringLen").Call(uintptr(name)); n <= 1024 {
				s = syscall.UTF16ToString(unsafe.Slice((*uint16)(name), int(n)))
			}
			oleaut32.NewProc("SysFreeString").Call(uintptr(name))
		}
		names = append(names, s)
	}
	return names, nil
}
