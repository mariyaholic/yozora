//go:build windows

package wrt

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	modCombase             = syscall.NewLazyDLL("combase.dll")
	IID_IAsyncInfo         = MustGUID("00000036-0000-0000-C000-000000000046")
	BaseIAsyncOperation    = "9fc2b0bb-e446-44e2-aa61-9cab8f636af2"
	BaseIVectorView        = "bbe1fa4c-b0e3-4583-baef-1f1b2e483e56"
	pinterfaceNamespaceMix = [16]byte{0x11, 0xf4, 0x7a, 0xd5, 0x7b, 0x73, 0x42, 0xc0, 0xab, 0xae, 0x87, 0x8b, 0x1e, 0x16, 0xad, 0xee}
)

type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func ParseGUID(s string) (*GUID, error) {
	s = strings.ReplaceAll(strings.ToLower(strings.Trim(strings.TrimSpace(s), "{}")), "-", "")
	b, err := hex.DecodeString(s)
	if len(s) != 32 || err != nil {
		return nil, fmt.Errorf("wrt: bad guid %q", s)
	}
	g := &GUID{uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]), uint16(b[4])<<8 | uint16(b[5]), uint16(b[6])<<8 | uint16(b[7]), [8]byte{}}
	copy(g.Data4[:], b[8:16])
	return g, nil
}

func MustGUID(s string) *GUID {
	g, err := ParseGUID(s)
	if err != nil {
		panic(err)
	}
	return g
}

func (g *GUID) String() string {
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.Data1, g.Data2, g.Data3, g.Data4[0], g.Data4[1], g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

func ParameterizedIID(baseGUID, argSig string) string {
	h := sha1.New()
	h.Write(pinterfaceNamespaceMix[:])
	fmt.Fprintf(h, "pinterface({%s};%s)", strings.ToLower(baseGUID), argSig)
	b := h.Sum(nil)[:16]
	b[6], b[8] = (b[6]&0x0f)|0x50, (b[8]&0x3f)|0x80
	return fmt.Sprintf("%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7], b[8], b[9], b[10], b[11], b[12], b[13], b[14], b[15])
}

func ParameterizedGUID(baseGUID, argSig string) *GUID {
	return MustGUID(ParameterizedIID(baseGUID, argSig))
}
func SigInterface(iid string) string { return "{" + iid + "}" }
func SigU32() string                 { return "u4" }
func SigClass(fullName, defaultIID string) string {
	return fmt.Sprintf("rc(%s;{%s})", fullName, defaultIID)
}
func AsyncOperationIID(argSig string) *GUID { return ParameterizedGUID(BaseIAsyncOperation, argSig) }
func VectorViewIID(argSig string) *GUID     { return ParameterizedGUID(BaseIVectorView, argSig) }

func NewHString(s string) (uintptr, error) {
	u16, err := syscall.UTF16FromString(s)
	if err != nil {
		return 0, err
	}
	var h uintptr
	if r1, _, _ := modCombase.NewProc("WindowsCreateString").Call(uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&h))); r1 != 0 {
		return 0, fmt.Errorf("wrt: WindowsCreateString failed: 0x%08x", uint32(r1))
	}
	return h, nil
}

func FreeHString(h uintptr) {
	if h != 0 {
		modCombase.NewProc("WindowsDeleteString").Call(h)
	}
}

func HStringToString(h uintptr) string {
	if h == 0 {
		return ""
	}
	var n uint32
	if buf, _, _ := modCombase.NewProc("WindowsGetStringRawBuffer").Call(h, uintptr(unsafe.Pointer(&n))); buf != 0 && n != 0 {
		return syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(buf)), n))
	}
	return ""
}

type Object struct{ p unsafe.Pointer }

func NewObject(raw unsafe.Pointer) *Object { return &Object{p: raw} }
func (o *Object) Raw() unsafe.Pointer      { return o.p }
func (o *Object) RawPtr() uintptr          { return uintptr(o.p) }
func (o *Object) Valid() bool              { return o != nil && o.p != nil }

func vtableSlot(p unsafe.Pointer, slot int) uintptr {
	return *(*uintptr)(unsafe.Add(*(*unsafe.Pointer)(p), uintptr(slot)*unsafe.Sizeof(uintptr(0))))
}

func (o *Object) Release() {
	if o != nil && o.p != nil {
		syscall.SyscallN(vtableSlot(o.p, 2), o.RawPtr())
		o.p = nil
	}
}

func (o *Object) QueryInterface(iid *GUID) (*Object, error) {
	if !o.Valid() {
		return nil, errors.New("wrt: QueryInterface on nil object")
	}
	var out unsafe.Pointer
	if hr, _, _ := syscall.SyscallN(vtableSlot(o.p, 0), o.RawPtr(), uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); hr != 0 {
		return nil, HRESULTError("QueryInterface", hr)
	}
	if out == nil {
		return nil, fmt.Errorf("wrt: QueryInterface returned null for %s", iid)
	}
	return &Object{out}, nil
}

func HRESULTError(what string, hr uintptr) error {
	return fmt.Errorf("wrt: %s failed: 0x%08x", what, uint32(int32(hr)))
}

func VtCall(o *Object, slot int, args ...uintptr) (uintptr, error) {
	if !o.Valid() {
		return 0, errors.New("wrt: call on nil object")
	}
	r, _, _ := syscall.SyscallN(vtableSlot(o.p, slot), append([]uintptr{o.RawPtr()}, args...)...)
	if int32(r) < 0 {
		return r, HRESULTError(fmt.Sprintf("vtable slot %d", slot), r)
	}
	return r, nil
}

func ComInit() error {
	r1, _, _ := syscall.NewLazyDLL("ole32.dll").NewProc("CoInitializeEx").Call(0, 0)
	if u := uint32(r1); u != 0 && u != 1 && u != 0x80010106 {
		return fmt.Errorf("wrt: CoInitializeEx failed: 0x%08x", u)
	}
	return nil
}

func GetActivationFactory(className string, iid *GUID) (*Object, error) {
	h, err := NewHString(className)
	if err != nil {
		return nil, err
	}
	defer FreeHString(h)
	var out unsafe.Pointer
	if r1, _, _ := modCombase.NewProc("RoGetActivationFactory").Call(h, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out))); r1 != 0 {
		return nil, HRESULTError("RoGetActivationFactory("+className+")", r1)
	}
	if out == nil {
		return nil, fmt.Errorf("wrt: RoGetActivationFactory(%s) returned null", className)
	}
	return &Object{out}, nil
}

func Await(op *Object, timeout time.Duration) error {
	info, err := op.QueryInterface(IID_IAsyncInfo)
	if err != nil {
		return err
	}
	defer info.Release()
	for dl := time.Now().Add(timeout); ; {
		st, err := CallI32Getter(info, 7)
		if err != nil {
			return err
		}
		switch st {
		case 1:
			return nil
		case 2:
			return errors.New("wrt: async operation canceled")
		case 3:
			if code, err := CallI32Getter(info, 8); err == nil {
				return fmt.Errorf("wrt: async operation error: 0x%08x", uint32(code))
			}
			return errors.New("wrt: async operation error")
		}
		if time.Now().After(dl) {
			_, _ = VtCall(info, 9)
			return errors.New("wrt: async operation timed out")
		}
		time.Sleep(4 * time.Millisecond)
	}
}

func GetResults(op *Object, opIID *GUID, out unsafe.Pointer) error {
	typed, err := op.QueryInterface(opIID)
	if err != nil {
		return err
	}
	defer typed.Release()
	_, err = VtCall(typed, 8, uintptr(out))
	return err
}

func callGetter[T any](o *Object, slot int) (T, error) {
	var v T
	_, err := VtCall(o, slot, uintptr(unsafe.Pointer(&v)))
	return v, err
}

func CallStringGetter(o *Object, slot int) (string, error) {
	h, err := callGetter[uintptr](o, slot)
	if err != nil {
		return "", err
	}
	defer FreeHString(h)
	return HStringToString(h), nil
}

func CallI64Getter(o *Object, slot int) (int64, error)  { return callGetter[int64](o, slot) }
func CallU64Getter(o *Object, slot int) (uint64, error) { return callGetter[uint64](o, slot) }
func CallU32Getter(o *Object, slot int) (uint32, error) { return callGetter[uint32](o, slot) }
func CallI32Getter(o *Object, slot int) (int32, error)  { return callGetter[int32](o, slot) }

func CallObjectGetter(o *Object, slot int) (*Object, error) {
	p, err := callGetter[unsafe.Pointer](o, slot)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("wrt: object getter returned null")
	}
	return &Object{p}, nil
}

func awaitOp(op *Object, timeout time.Duration) (*Object, error) {
	if err := Await(op, timeout); err != nil {
		op.Release()
		return nil, err
	}
	return op, nil
}

func CallAsync(o *Object, slot int, timeout time.Duration) (*Object, error) {
	op, err := CallObjectGetter(o, slot)
	if err != nil {
		return nil, err
	}
	return awaitOp(op, timeout)
}

func CallAsyncObj(o *Object, slot int, arg uintptr, timeout time.Duration) (*Object, error) {
	var p unsafe.Pointer
	if _, err := VtCall(o, slot, arg, uintptr(unsafe.Pointer(&p))); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("wrt: async method returned null")
	}
	return awaitOp(&Object{p}, timeout)
}
