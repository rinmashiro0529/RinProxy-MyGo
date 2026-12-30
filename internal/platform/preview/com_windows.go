//go:build windows && (amd64 || arm64)

package preview

import (
	"fmt"
	"golang.org/x/sys/windows"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// COM declarations correspond to Microsoft.Web.WebView2 1.0.4370.26 x64.
//
//go:uintptrescapes
func call(obj uintptr, slot int, args ...uintptr) uintptr {
	v := *(*uintptr)(nativePtr(obj))
	fn := *(*uintptr)(unsafe.Add(nativePtr(v), 8*slot))
	var argv [10]uintptr
	argv[0] = obj
	copy(argv[1:], args)
	r, _, _ := syscall.SyscallN(fn, argv[:1+len(args)]...)
	return r
}

//go:nocheckptr
func nativePtr(v uintptr) unsafe.Pointer { return unsafe.Pointer(v) }
func checkHR(op string, r uintptr) error {
	if int32(r) < 0 {
		return fmt.Errorf("%s: HRESULT 0x%08x", op, uint32(r))
	}
	return nil
}
func release(v uintptr) {
	if v != 0 {
		call(v, 2)
	}
}
func guid(s string) windows.GUID {
	g, e := windows.GUIDFromString("{" + s + "}")
	if e != nil {
		panic(e)
	}
	return g
}
func qi(v uintptr, s string) (uintptr, error) {
	g := guid(s)
	var out uintptr
	e := checkHR("QueryInterface "+s, call(v, 0, uintptr(unsafe.Pointer(&g)), uintptr(unsafe.Pointer(&out))))
	if e == nil && out == 0 {
		e = fmt.Errorf("nil interface %s", s)
	}
	return out, e
}
func object(v uintptr, slot int) (uintptr, error) {
	var out uintptr
	e := checkHR("get interface", call(v, slot, uintptr(unsafe.Pointer(&out))))
	if e == nil && out == 0 {
		e = fmt.Errorf("nil interface (slot %d)", slot)
	}
	return out, e
}
func prop(v uintptr, get int, want int32) error {
	if e := checkHR("set security option", call(v, get+1, uintptr(want))); e != nil {
		return e
	}
	return readBool(v, get, want)
}
func readBool(v uintptr, slot int, want int32) error {
	var got int32 = -1
	if e := checkHR("get security option", call(v, slot, uintptr(unsafe.Pointer(&got)))); e != nil {
		return e
	}
	if got != want {
		return fmt.Errorf("security option %d: got %d, want %d", slot, got, want)
	}
	return nil
}
func comString(v uintptr, slot int) (string, error) {
	var p *uint16
	if e := checkHR("get string", call(v, slot, uintptr(unsafe.Pointer(&p)))); e != nil {
		return "", e
	}
	if p == nil {
		return "", nil
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p), nil
}

// A callback advertises only IUnknown and its exact SDK interface. Pin the
// native-facing vtable pointer; Go closures and refcounts stay in the registry.
type comCallback struct {
	vt     *uintptr
	iid    windows.GUID
	refs   atomic.Int32
	pin    runtime.Pinner
	invoke func(uintptr, uintptr) uintptr
	args   string
}

var callbackMap sync.Map
var unknownIID = guid("00000000-0000-0000-c000-000000000046")
var callbackVTable [4]uintptr
var optionsVTable [11]uintptr

func cbOf(this uintptr) *comCallback { v, _ := callbackMap.Load(this); return v.(*comCallback) }
func newCallback(iid string, fn func(uintptr, uintptr) uintptr) uintptr {
	return makeCallback(iid, &callbackVTable[0], fn, "")
}
func makeCallback(iid string, vt *uintptr, fn func(uintptr, uintptr) uintptr, args string) uintptr {
	c := &comCallback{vt: vt, iid: guid(iid), invoke: fn, args: args}
	c.pin.Pin(c)
	c.refs.Store(1)
	p := uintptr(unsafe.Pointer(c))
	callbackMap.Store(p, c)
	return p
}
func init() {
	callbackVTable = [4]uintptr{syscall.NewCallback(func(this, iid, out uintptr) uintptr {
		if out == 0 || iid == 0 {
			return 0x80004003
		}
		p := (*uintptr)(nativePtr(out))
		*p = 0
		c := cbOf(this)
		g := *(*windows.GUID)(nativePtr(iid))
		if g != unknownIID && g != c.iid {
			return 0x80004002
		}
		*p = this
		c.refs.Add(1)
		return 0
	}), syscall.NewCallback(func(this uintptr) uintptr { return uintptr(cbOf(this).refs.Add(1)) }), syscall.NewCallback(func(this uintptr) uintptr {
		c := cbOf(this)
		n := c.refs.Add(-1)
		if n == 0 {
			callbackMap.Delete(this)
			c.pin.Unpin()
		}
		return uintptr(n)
	}), syscall.NewCallback(func(this, a, b uintptr) uintptr { return cbOf(this).invoke(a, b) })}
	copy(optionsVTable[:3], callbackVTable[:3])
	reject := syscall.NewCallback(func(this, p uintptr) uintptr { return 0x80004001 })
	for i := 4; i < 11; i += 2 {
		optionsVTable[i] = reject
	}
	optionsVTable[3] = syscall.NewCallback(func(this, out uintptr) uintptr { return taskString(out, cbOf(this).args) })
	optionsVTable[5] = syscall.NewCallback(func(this, out uintptr) uintptr { return taskString(out, "") })
	optionsVTable[7] = syscall.NewCallback(func(this, out uintptr) uintptr { return taskString(out, "158.0.4370.26") })
	optionsVTable[9] = syscall.NewCallback(func(this, out uintptr) uintptr {
		if out == 0 {
			return 0x80004003
		}
		*(*int32)(nativePtr(out)) = 0
		return 0
	})
}

var taskAlloc = windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemAlloc")

func taskString(out uintptr, s string) uintptr {
	if out == 0 {
		return 0x80004003
	}
	v, e := windows.UTF16FromString(s)
	if e != nil {
		return 0x80070057
	}
	p, _, _ := taskAlloc.Call(uintptr(2 * len(v)))
	*(*uintptr)(nativePtr(out)) = p
	if p == 0 {
		return 0x8007000e
	}
	copy(unsafe.Slice((*uint16)(nativePtr(p)), len(v)), v)
	return 0
}
