//go:build windows && (amd64 || arm64)

package preview

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var postMsg = user32.NewProc("PostMessageW")
var createWindow = user32.NewProc("CreateWindowExW")
var setLong = user32.NewProc("SetWindowLongPtrW")
var defWindow = user32.NewProc("DefWindowProcW")
var gdi32 = windows.NewLazySystemDLL("gdi32.dll")
var setPos = user32.NewProc("SetWindowPos")
var show = user32.NewProc("ShowWindow")
var destroy = user32.NewProc("DestroyWindow")
var quit = user32.NewProc("PostQuitMessage")
var getMsg = user32.NewProc("GetMessageW")
var translate = user32.NewProc("TranslateMessage")
var dispatch = user32.NewProc("DispatchMessageW")
var clientRect = user32.NewProc("GetClientRect")

const taskMsg = 0x8042

var winMap sync.Map
var wndProc = syscall.NewCallback(windowMessage)

var previewClassName, _ = windows.UTF16PtrFromString("CPAQuotaArtifactPreview")
var previewClass = sync.OnceValues(func() (windows.Handle, error) {
	var instance windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &instance); err != nil {
		return 0, err
	}
	// WNDCLASSEXW. No class brush: WM_ERASEBKGND uses the current theme.
	class := struct {
		size, style              uint32
		proc                     uintptr
		classExtra, windowExtra  int32
		instance                 windows.Handle
		icon, cursor, background uintptr
		menu, name               *uint16
		smallIcon                uintptr
	}{style: 3, proc: wndProc, instance: instance, name: previewClassName}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, err := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class))); atom == 0 && err != windows.ERROR_CLASS_ALREADY_EXISTS {
		return 0, fmt.Errorf("register preview class: %w", err)
	}
	return instance, nil
})

type runWindow struct {
	*engine
	mu      sync.Mutex
	queue   []func()
	dead    bool
	resize  func()
	closing func()
	state   State
}

func (w *runWindow) enqueue(f func()) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dead {
		return false
	}
	w.queue = append(w.queue, f)
	r, _, _ := postMsg.Call(w.hwnd, taskMsg, 0, 0)
	return r != 0
}
func windowMessage(hwnd, msg, wp, lp uintptr) uintptr {
	v, ok := winMap.Load(hwnd)
	if !ok {
		r, _, _ := defWindow.Call(hwnd, msg, wp, lp)
		return r
	}
	w := v.(*runWindow)
	switch msg {
	case taskMsg:
		w.mu.Lock()
		q := w.queue
		w.queue = nil
		w.mu.Unlock()
		for _, f := range q {
			f()
		}
		return 0
	case 5:
		if w.resize != nil {
			w.resize()
		}
	case 0x14: // WM_ERASEBKGND; WS_CLIPCHILDREN excludes the WebView.
		var r [4]int32
		clientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		color := uintptr(0xf7f5f4) // COLORREF, #f4f5f7
		if w.state.Theme == "dark" {
			color = 0x140e0b
		}
		brush, _, _ := gdi32.NewProc("GetStockObject").Call(18) // DC_BRUSH
		prev, _, _ := gdi32.NewProc("SetDCBrushColor").Call(wp, color)
		ok, _, _ := user32.NewProc("FillRect").Call(wp, uintptr(unsafe.Pointer(&r)), brush)
		gdi32.NewProc("SetDCBrushColor").Call(wp, prev)
		return ok
	case 16:
		if w.closing != nil {
			w.closing()
		}
		quit.Call(0)
		return 0
	}
	r, _, _ := defWindow.Call(hwnd, msg, wp, lp)
	return r
}

// runSTA owns all COM pointers until it leaves the message loop. It is only
// entered in a dedicated preview helper or in the isolated test child.
func runSTA(e *engine, development, disableGPU bool, start func(*runWindow)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		return err
	}
	defer windows.CoUninitialize()
	module, create, js, err := loadPreviewAssets(development)
	if err != nil {
		return err
	}
	defer windows.FreeLibrary(module)
	e.script = js
	instance, err := previewClass()
	if err != nil {
		return err
	}
	hwnd, _, we := createWindow.Call(0x80, uintptr(unsafe.Pointer(previewClassName)), 0, 0x80800000|0x06000000, 0, 0, 800, 600, 0, 0, uintptr(instance), 0)
	if hwnd == 0 {
		return fmt.Errorf("create preview HWND: %w", we)
	}
	e.hwnd = hwnd
	w := &runWindow{engine: e}
	winMap.Store(hwnd, w)
	defer winMap.Delete(hwnd)
	defer destroy.Call(hwnd)
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.slots = make(chan struct{}, 8)
	e.post = w.enqueue
	defer e.close()
	defer func() { w.mu.Lock(); w.dead = true; w.mu.Unlock() }()
	var result error
	e.ready = func(er error) {
		e.ready = nil
		if er != nil {
			result = er
			quit.Call(0)
			return
		}
		start(w)
	}
	if err = e.start(create, disableGPU); err != nil {
		return err
	}
	var msg struct {
		window  uintptr
		id      uint32
		wp, lp  uintptr
		time    uint32
		x, y    int32
		private uint32
	}
	for {
		r, _, er := getMsg.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) < 0 {
			return er
		}
		if r == 0 {
			break
		}
		translate.Call(uintptr(unsafe.Pointer(&msg)))
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
	return result
}
func (e *engine) execute(script string, done func(string, error)) error {
	p, err := windows.UTF16PtrFromString(script)
	if err != nil {
		return err
	}
	cb := newCallback("49511172-cc67-4bca-9923-137112f4c4cc", func(hr, s uintptr) uintptr {
		er := checkHR("script result", hr)
		if er != nil || s == 0 {
			if er == nil {
				er = errors.New("no script result")
			}
			done("", er)
		} else {
			done(windows.UTF16PtrToString((*uint16)(nativePtr(s))), nil)
		}
		return 0
	})
	defer release(cb)
	return checkHR("execute script", call(e.web, 29, uintptr(unsafe.Pointer(p)), cb))
}
