//go:build windows && (amd64 || arm64)

package preview

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"math"
	"syscall"
	"unsafe"
)

var getLong = user32.NewProc("GetWindowLongPtrW")
var screenPoint = user32.NewProc("ClientToScreen")
var isIconic = user32.NewProc("IsIconic")
var windowPID = user32.NewProc("GetWindowThreadProcessId")
var setHook = user32.NewProc("SetWinEventHook")
var removeHook = user32.NewProc("UnhookWinEvent")
var hookState struct {
	w     *runWindow
	owner uintptr
}
var locationCallback = syscall.NewCallback(func(h, ev, window, obj, child, thread, at uintptr) uintptr {
	if window == hookState.owner && obj == 0 && hookState.w != nil && hookState.w.state.Mode == "docked" {
		if err := positionDock(hookState.w, window); err != nil {
			_ = hideWindow(hookState.w)
		}
	}
	return 0
})

func attachWindow(w *runWindow, d document) (func(), error) {
	var pid uint32
	windowPID.Call(d.Owner, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return nil, errors.New("main window not found")
	}
	t, err := windows.UTF16PtrFromString("CPA Quota — " + d.State.Title)
	if err != nil {
		return nil, err
	}
	user32.NewProc("SetWindowTextW").Call(w.hwnd, uintptr(unsafe.Pointer(t)))
	hookState.w = w
	hookState.owner = d.Owner
	h, _, er := setHook.Call(0x800b, 0x800b, 0, locationCallback, uintptr(pid), 0, 0)
	if h == 0 {
		return nil, er
	}
	unhook := func() {
		if hookState.w != nil {
			hookState.w = nil
			removeHook.Call(h)
		}
	}
	w.resize = func() {
		if w.ctl != 0 {
			if err := layout(w); err != nil {
				_ = hideWindow(w)
			}
		}
	}
	if err = applyWindow(w, d.State, d.Owner); err != nil {
		unhook()
		return nil, err
	}
	return unhook, nil
}
func windowLong(hwnd, index, value uintptr) error {
	setLong.Call(hwnd, index, value)
	got, _, _ := getLong.Call(hwnd, index)
	if got != value && (index == ^uintptr(7) || uint32(got) != uint32(value)) {
		return fmt.Errorf("preview window style or owner mismatch index %d got %#x want %#x", int(index), got, value)
	}
	return nil
}
func applyWindow(w *runWindow, s State, owner uintptr) error {
	old := w.state
	w.state = s
	hwnd := w.hwnd
	if old.Theme != s.Theme || old.Viewport != s.Viewport {
		user32.NewProc("InvalidateRect").Call(hwnd, 0, 1)
	}
	if old.Mode != s.Mode {
		if err := hideWindow(w); err != nil {
			return err
		}
		// Windows adds WS_EX_WINDOWEDGE to a captioned overlapped window.
		style, ex, owned := uintptr(0x06cf0000), uintptr(0x100), uintptr(0)
		if s.Mode == "docked" {
			style, ex, owned = 0x86000000, 0x80, owner
		}
		for _, v := range [][2]uintptr{{^uintptr(15), style}, {^uintptr(19), ex}, {^uintptr(7), owned}} {
			if err := windowLong(hwnd, v[0], v[1]); err != nil {
				return err
			}
		}
		if s.Mode == "standalone" {
			sys := user32.NewProc("GetSystemMetrics")
			x, _, _ := sys.Call(0)
			y, _, _ := sys.Call(1)
			ok, _, err := setPos.Call(hwnd, 0, uintptr((int(x)-960)/2), uintptr((int(y)-720)/2), 960, 720, 0x20|0x40|4)
			if ok == 0 {
				return err
			}
		}
	}
	if s.Mode == "docked" {
		return positionDock(w, owner)
	}
	return layout(w)
}

// Hide the controller before its HWND, even if the controller reports an error.
func hideWindow(w *runWindow) error {
	var err error
	if w.ctl != 0 {
		err = checkHR("hide preview controller", call(w.ctl, 4, 0))
	}
	show.Call(w.hwnd, 0)
	return err
}
func positionDock(w *runWindow, owner uintptr) error {
	b := w.state.Bounds
	mini, _, _ := isIconic.Call(owner)
	if !b.Visible || mini != 0 || b.Width <= 0 || b.Height <= 0 {
		if err := hideWindow(w); err != nil {
			return err
		}
		return layout(w)
	}
	pt := [2]int32{int32(math.Round(b.X * b.DPR)), int32(math.Round(b.Y * b.DPR))}
	r, _, err := screenPoint.Call(owner, uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return err
	}
	r, _, err = setPos.Call(w.hwnd, 0, uintptr(pt[0]), uintptr(pt[1]), uintptr(math.Round(b.Width*b.DPR)), uintptr(math.Round(b.Height*b.DPR)), 0x20|0x10|0x40|4)
	if r == 0 {
		return err
	}
	return layout(w)
}
func layout(w *runWindow) error {
	var r [4]int32
	ok, _, er := clientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return er
	}
	width := float64(r[2])
	if width <= 0 || r[3] <= 0 {
		return nil
	}
	d, _, _ := user32.NewProc("GetDpiForWindow").Call(w.hwnd)
	if d == 0 {
		d = 96
	}
	zoom := w.state.Zoom
	if zoom == 0 {
		zoom = 1
	}
	target := map[string]float64{"desktop": 1280, "tablet": 768, "mobile": 390}[w.state.Viewport] * float64(d) / 96
	if target > 0 {
		scale := math.Min(1, width/target)
		zoom *= scale
		pw := int32(math.Round(target * scale))
		r[0] = (r[2] - pw) / 2
		r[2] = r[0] + pw
	}
	if err := checkHR("preview viewport", call(w.ctl, 6, uintptr(unsafe.Pointer(&r)))); err != nil {
		return err
	}
	if err := checkHR("preview zoom", call(w.ctl, 8, uintptr(math.Float64bits(zoom)))); err != nil {
		return err
	}
	if visible, _, _ := user32.NewProc("IsWindowVisible").Call(w.hwnd); visible != 0 {
		return checkHR("show preview controller", call(w.ctl, 4, 1))
	}
	return nil
}
