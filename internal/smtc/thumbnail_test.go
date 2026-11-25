//go:build windows

package smtc

import (
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"uika-resonance/internal/wrt"
)

type thumbCOMFixture struct{ vt *[32]uintptr }

func newThumbCOMFixture() *thumbCOMFixture {
	f := &thumbCOMFixture{vt: new([32]uintptr)}
	fail := syscall.NewCallback(func(uintptr, uintptr) uintptr { return 0x80004005 })
	for i := range f.vt {
		f.vt[i] = fail
	}
	f.vt[2] = syscall.NewCallback(func(uintptr) uintptr { return 1 })
	return f
}
func (f *thumbCOMFixture) object() *wrt.Object { return wrt.NewObject(unsafe.Pointer(f)) }

//go:nocheckptr
func fixtureOut(out uintptr) unsafe.Pointer { return unsafe.Pointer(out) }

func fixtureObjectGetter(f *thumbCOMFixture, slot int, target *thumbCOMFixture) {
	f.vt[slot] = syscall.NewCallback(func(_ uintptr, out uintptr) uintptr {
		*(*unsafe.Pointer)(fixtureOut(out)) = unsafe.Pointer(target)
		return 0
	})
}
func TestCapturedThumbnailReusesFirstResult(t *testing.T) {
	sess, op, mp, ref := newThumbCOMFixture(), newThumbCOMFixture(), newThumbCOMFixture(), newThumbCOMFixture()
	fixtureObjectGetter(sess, 7, op)
	op.vt[0] = syscall.NewCallback(func(_ uintptr, _ uintptr, out uintptr) uintptr {
		*(*unsafe.Pointer)(fixtureOut(out)) = unsafe.Pointer(op)
		return 0
	})
	op.vt[7] = syscall.NewCallback(func(_ uintptr, out uintptr) uintptr { *(*int32)(fixtureOut(out)) = 1; return 0 })
	fixtureObjectGetter(op, 8, mp)
	fixtureObjectGetter(mp, 15, ref)

	sess.vt[6] = syscall.NewCallback(func(_ uintptr, out uintptr) uintptr { *(*uintptr)(fixtureOut(out)) = 0; return 0 })

	var warm uintptr
	syscall.SyscallN(sess.vt[6], uintptr(unsafe.Pointer(sess)), uintptr(unsafe.Pointer(&warm)))
	tr, err := (&Manager{}).session(sess.object())
	if err != nil || tr.Thumb == nil {
		t.Fatalf("capture: %v", err)
	}
	_, first := tr.Thumb()
	if first == nil || !strings.Contains(first.Error(), "not connected") {
		t.Fatalf("first read: %v", first)
	}
	_, second := tr.Thumb()
	if second == nil || second.Error() != first.Error() {
		t.Fatalf("reuse lost first result: first=%v second=%v", first, second)
	}
	runtime.KeepAlive([]*thumbCOMFixture{sess, op, mp, ref})
}

// growFixtureStack pre-expands the test goroutine stack so runtime.morestack does
// not relocate stack-backed uintptr out-parameters during Go COM callbacks.
func growFixtureStack(depth int) byte {
	var frame [256]byte
	frame[0] = byte(depth)
	if depth > 0 {
		return frame[0] + growFixtureStack(depth-1)
	}
	return frame[0]
}

var fixtureStackSink byte

func TestSessionSkipsAbsentThumbnail(t *testing.T) {
	sess, op, mp := newThumbCOMFixture(), newThumbCOMFixture(), newThumbCOMFixture()
	fixtureObjectGetter(sess, 7, op)
	op.vt[0] = syscall.NewCallback(func(_, _, out uintptr) uintptr {
		*(*unsafe.Pointer)(fixtureOut(out)) = unsafe.Pointer(op)
		return 0
	})
	op.vt[7] = syscall.NewCallback(func(_, out uintptr) uintptr { *(*int32)(fixtureOut(out)) = 1; return 0 })
	fixtureObjectGetter(op, 8, mp)
	mp.vt[15] = syscall.NewCallback(func(_, out uintptr) uintptr {
		*(*unsafe.Pointer)(fixtureOut(out)) = nil
		return 0
	})
	sess.vt[6] = syscall.NewCallback(func(_, out uintptr) uintptr { *(*uintptr)(fixtureOut(out)) = 0; return 0 })

	fixtureStackSink ^= growFixtureStack(48)
	var warm unsafe.Pointer
	syscall.SyscallN(op.vt[0], uintptr(unsafe.Pointer(op)), 0, uintptr(unsafe.Pointer(&warm)))
	tr, err := (&Manager{}).session(sess.object())
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if tr.Thumb != nil {
		t.Fatal("expected nil Thumb when SMTC thumbnail reference is absent")
	}
	runtime.KeepAlive([]*thumbCOMFixture{sess, op, mp})
}

func TestManagerThumbnailPreservesReadError(t *testing.T) {
	mgr, vec, views, sess := newThumbCOMFixture(), newThumbCOMFixture(), newThumbCOMFixture(), newThumbCOMFixture()
	fixtureObjectGetter(mgr, 7, vec)
	vec.vt[0] = syscall.NewCallback(func(_, _, out uintptr) uintptr {
		*(*unsafe.Pointer)(fixtureOut(out)) = unsafe.Pointer(views)
		return 0
	})
	views.vt[7] = syscall.NewCallback(func(_, out uintptr) uintptr {
		*(*uint32)(fixtureOut(out)) = 1
		return 0
	})
	views.vt[6] = syscall.NewCallback(func(_, _, out uintptr) uintptr {
		*(*unsafe.Pointer)(fixtureOut(out)) = unsafe.Pointer(sess)
		return 0
	})
	sess.vt[6] = syscall.NewCallback(func(_, out uintptr) uintptr { *(*uintptr)(fixtureOut(out)) = 0; return 0 })
	sess.vt[7] = syscall.NewCallback(func(_, out uintptr) uintptr { return 0x80004005 })

	fixtureStackSink ^= growFixtureStack(48)
	var warm unsafe.Pointer
	syscall.SyscallN(vec.vt[0], uintptr(unsafe.Pointer(vec)), 0, uintptr(unsafe.Pointer(&warm)))
	m := &Manager{mgr: mgr.object()}
	_, err := m.thumbnail("")
	if err == nil || !strings.Contains(err.Error(), "media properties") {
		t.Fatalf("thumbnail error = %v, want media properties failure", err)
	}
	m.Close()
	runtime.KeepAlive([]*thumbCOMFixture{mgr, vec, views, sess})
}
