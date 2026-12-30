//go:build windows && (amd64 || arm64) && previewmatrix

package preview

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only the tagged test executable has an observation channel. Results travel
// from the native STA to the test parent, never through a WebMessage bridge.
type MatrixCase struct {
	Kind, Source, Expression, Want string
	Events                         []string
	CDNAddr                        string
	Cert                           []byte
	NativeNavigation               string
	Display                        []MatrixStep
	Theme                          string
}

// Each step after open is sent over the existing helper command pipe.
type MatrixStep struct {
	Action, Mode, Viewport string
	DockVisible            bool
	Zoom                   float64
	InnerWidth             int // zero for fit (monitor dependent)
}

func (s MatrixStep) state(base State) State {
	base.Mode, base.Viewport, base.Zoom = s.Mode, s.Viewport, s.Zoom
	base.Bounds = Bounds{X: 40, Y: 40, Width: 960, Height: 480, DPR: 1, Visible: s.DockVisible}
	return base
}

func matrixNavigate(web uintptr, uri string) error {
	p, err := windows.UTF16PtrFromString(uri)
	if err != nil {
		return err
	}
	return checkHR("native fixture navigation", call(web, 5, uintptr(unsafe.Pointer(p))))
}

type matrixResult struct {
	Value, Error, Profile string
	DisplayLog            []string
	BrowserPID            uint32
	Events                map[string]int
}

func MatrixAssets() error {
	module, _, _, err := loadPreviewAssets(false)
	if err == nil {
		err = windows.FreeLibrary(module)
	}
	return err
}

func MatrixChild() int {
	root := os.Getenv("CPA_MATRIX_ROOT")
	var c MatrixCase
	b, err := os.ReadFile(filepath.Join(root, "case.json"))
	if err != nil || json.Unmarshal(b, &c) != nil {
		return 2
	}
	r := matrixResult{Events: map[string]int{}}
	configure := func(e *engine) {
		r.Profile = e.data
		e.observe = func(event, uri string) {
			if uri != "" {
				event += " " + uri
			}
			r.Events[event]++
		}
		if c.CDNAddr != "" {
			// The broker still validates and pins addresses. Only its final
			// socket and trust root point at the synthetic TLS origin.
			f := e.broker
			f.roots = x509.NewCertPool()
			cert, err := x509.ParseCertificate(c.Cert)
			if err != nil {
				panic(err)
			}
			f.roots.AddCert(cert)
			f.lookup = func(_ context.Context, _, h string) ([]netip.Addr, error) {
				switch h {
				case "example.com":
					return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
				case "cpa.example":
					return []netip.Addr{netip.MustParseAddr("8.8.4.4")}, nil
				default:
					return nil, fmt.Errorf("unexpected DNS: %s", h)
				}
			}
			f.dial = func(ctx context.Context, n, addr string) (net.Conn, error) {
				if addr != "8.8.8.8:443" {
					return nil, fmt.Errorf("unexpected dial: %s", addr)
				}
				return (&net.Dialer{}).DialContext(ctx, n, c.CDNAddr)
			}
		}
	}
	ready := func(w *runWindow) {
		publish := func(err error) {
			if err != nil {
				r.Error = err.Error()
			}
			b, err := json.Marshal(r)
			tmp := filepath.Join(root, "observation.tmp")
			if err != nil || os.WriteFile(tmp, b, 0600) != nil || os.Rename(tmp, filepath.Join(root, "observation.json")) != nil {
				os.Exit(3)
			}
		}
		if err := checkHR("get browser PID", call(w.web, 37, uintptr(unsafe.Pointer(&r.BrowserPID)))); err != nil {
			publish(err)
			return
		}
		if len(c.Display) != 0 {
			matrixDisplay(w, c, root, &r, publish)
			return
		}
		if err := w.setBounds(640, 480); err != nil {
			publish(err)
			return
		}
		deadline := time.Now().Add(8 * time.Second)
		navigate := c.NativeNavigation
		var poll func()
		poll = func() {
			err := w.execute(c.Expression, func(v string, err error) {
				r.Value = v
				if v == c.Want && navigate != "" {
					u := navigate
					navigate = ""
					if err := matrixNavigate(w.web, u); err != nil {
						publish(err)
						return
					}
				}
				ok := v == c.Want
				for _, k := range c.Events {
					ok = ok && r.Events[k] > 0
				}
				if err != nil || ok || time.Now().After(deadline) {
					publish(err)
					return
				}
				time.AfterFunc(50*time.Millisecond, func() { w.enqueue(poll) })
			})
			if err != nil {
				publish(err)
			}
		}
		poll()
	}
	return runHelper(os.Stdin, os.Stdout, true, os.Getenv("CPA_TEST_DISABLE_GPU") == "1", configure, ready)
}

// Probe the rendered desktop, not a capture of the controller's offscreen surface.
func matrixPixels(w *runWindow, b [4]int32) error {
	var text [256]uint16
	n, _, err := user32.NewProc("GetClassNameW").Call(w.hwnd, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	if n == 0 || strings.EqualFold(windows.UTF16ToString(text[:]), "STATIC") {
		return fmt.Errorf("invalid preview host class %q (%v)", windows.UTF16ToString(text[:]), err)
	}
	if w.state.Mode == "standalone" {
		user32.NewProc("GetWindowTextW").Call(w.hwnd, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
		if title := windows.UTF16ToString(text[:]); title != "CPA Quota — Display matrix" {
			return fmt.Errorf("unexpected standalone caption %q", title)
		}
	}
	p := [2]int32{(b[0] + b[2]) / 2, (b[1] + b[3]) / 2}
	if ok, _, err := screenPoint.Call(w.hwnd, uintptr(unsafe.Pointer(&p))); ok == 0 {
		return err
	}
	hit, _, _ := user32.NewProc("WindowFromPoint").Call(uintptr(uint32(p[0])) | uintptr(uint32(p[1]))<<32)
	if child, _, _ := user32.NewProc("IsChild").Call(w.hwnd, hit); child == 0 {
		return fmt.Errorf("screen point %v did not hit a WebView child (hit=%#x host=%#x); input desktop must be interactive and unobscured", p, hit, w.hwnd)
	}
	dc, _, err := user32.NewProc("GetDC").Call(0)
	if dc == 0 {
		return fmt.Errorf("desktop DC unavailable: %w", err)
	}
	defer user32.NewProc("ReleaseDC").Call(0, dc)
	pixel := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetPixel")
	readPixel := func(x, y int32) (uintptr, error) {
		// GetPixel on the desktop DC consumes physical screen pixels even for a DPI-virtualized HWND.
		pt := [2]int32{x, y}
		if ok, _, err := user32.NewProc("LogicalToPhysicalPointForPerMonitorDPI").Call(w.hwnd, uintptr(unsafe.Pointer(&pt))); ok == 0 {
			return 0, err
		}
		got, _, _ := pixel.Call(dc, uintptr(pt[0]), uintptr(pt[1]))
		return got, nil
	}
	if got, err := readPixel(p[0], p[1]); err != nil || got != 0xc37a24 {
		return fmt.Errorf("desktop center COLORREF=%#x, want #247ac3 (err=%v)", got, err)
	}
	if w.state.Viewport == "tablet" || w.state.Viewport == "mobile" {
		var client [4]int32
		if ok, _, err := clientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&client))); ok == 0 {
			return err
		}
		if b[0] <= 0 || client[2]-b[2] < b[0]-1 || client[2]-b[2] > b[0]+1 {
			return fmt.Errorf("viewport not centered: %v in %v", b, client)
		}
		origin := [2]int32{}
		if ok, _, err := screenPoint.Call(w.hwnd, uintptr(unsafe.Pointer(&origin))); ok == 0 {
			return err
		}
		want := uintptr(0xf7f5f4)
		if w.state.Theme == "dark" {
			want = 0x140e0b
		}
		// Sample inside both margins, away from the DWM frame/rounded corners.
		for _, dx := range []int32{b[0] / 4, b[0] / 2, b[2] + b[0]/2} {
			if got, err := readPixel(origin[0]+dx, origin[1]+12); err != nil || got != want {
				return fmt.Errorf("desktop margin x=%d COLORREF=%#x, want %#x (err=%v)", dx, got, want, err)
			}
		}
	}
	return nil
}

func matrixDisplay(w *runWindow, c MatrixCase, root string, r *matrixResult, publish func(error)) {
	var i int
	var pageID float64
	deadline := time.Now().Add(5 * time.Second)
	var poll func()
	retry := func(err error) {
		if time.Now().After(deadline) {
			publish(fmt.Errorf("display step %d: %w", i, err))
			return
		}
		time.AfterFunc(50*time.Millisecond, func() { w.enqueue(poll) })
	}
	poll = func() {
		s := c.Display[i]
		if i > 0 {
			if _, err := os.Stat(filepath.Join(root, fmt.Sprintf("applied-%d", i))); err != nil {
				retry(err)
				return
			}
		}
		if w.state != s.state(w.state) {
			publish(errors.New("helper did not apply requested state"))
			return
		}
		visible := s.DockVisible || s.Mode == "standalone"
		hwndVisible, _, _ := user32.NewProc("IsWindowVisible").Call(w.hwnd)
		var ctlVisible int32
		if err := checkHR("get_IsVisible", call(w.ctl, 3, uintptr(unsafe.Pointer(&ctlVisible)))); err != nil {
			publish(err)
			return
		}
		if (hwndVisible != 0) != visible || (ctlVisible != 0) != visible {
			publish(fmt.Errorf("step %d: HWND=%d controller=%d want visible=%t", i, hwndVisible, ctlVisible, visible))
			return
		}
		var b [4]int32
		if err := checkHR("get_Bounds", call(w.ctl, 5, uintptr(unsafe.Pointer(&b)))); err != nil {
			publish(err)
			return
		}
		if b[2] <= b[0] || b[3] <= b[1] {
			publish(fmt.Errorf("step %d: empty bounds %v", i, b))
			return
		}
		if visible {
			// Prevent unrelated application windows obscuring the desktop sample. Never show a hidden host here.
			setPos.Call(w.hwnd, ^uintptr(0), 0, 0, 0, 0, 0x13)
			pixelErr := matrixPixels(w, b)
			setPos.Call(w.hwnd, ^uintptr(1), 0, 0, 0, 0, 0x13)
			if pixelErr != nil {
				retry(pixelErr)
				return
			}
		}
		err := w.execute(`({value:(`+c.Expression+`), width:innerWidth, id:performance.timeOrigin})`, func(v string, err error) {
			var dom struct {
				Value json.RawMessage
				Width int
				ID    float64
			}
			if err == nil {
				err = json.Unmarshal([]byte(v), &dom)
			}
			if err != nil {
				publish(err)
				return
			}
			r.Value = string(dom.Value)
			if r.Value != c.Want || (s.InnerWidth != 0 && dom.Width != s.InnerWidth) {
				retry(fmt.Errorf("DOM=%s width=%d, want %s width=%d", r.Value, dom.Width, c.Want, s.InnerWidth))
				return
			}
			if i != 0 && dom.ID != pageID {
				publish(errors.New("page reloaded across display change"))
				return
			}
			pageID = dom.ID
			r.DisplayLog = append(r.DisplayLog, fmt.Sprintf("step %d HWND=%d controller=%d bounds=%v innerWidth=%d", i, hwndVisible, ctlVisible, b, dom.Width))
			i++
			if i == len(c.Display) {
				publish(nil)
				return
			}
			if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("next-%d", i)), nil, 0600); err != nil {
				publish(err)
				return
			}
			deadline = time.Now().Add(5 * time.Second)
			poll()
		})
		if err != nil {
			publish(err)
		}
	}
	poll()
}

func MatrixRun(t *testing.T, c MatrixCase) map[string]int {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"CPA_MATRIX_ROOT", "TEMP", "TMP", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(key, root)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "case.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	owner, _, _ := user32.NewProc("GetDesktopWindow").Call()
	mode := "offline"
	if c.CDNAddr != "" {
		mode = "public-cdn"
	}
	d := document{State: State{Open: true, Kind: c.Kind, Mode: "docked", Theme: "light", Viewport: "fit", NetworkMode: mode, Zoom: 1}, Source: c.Source, Owner: owner, Hosts: []string{"cpa.example"}}
	if len(c.Display) != 0 {
		desktop, _, err := user32.NewProc("OpenInputDesktop").Call(0, 0, 1) // DESKTOP_READOBJECTS
		if desktop == 0 {
			t.Fatalf("cannot verify display pixels: no accessible interactive input desktop (%v)", err)
		}
		user32.NewProc("CloseDesktop").Call(desktop)
		d.State = c.Display[0].state(d.State)
		d.State.Title, d.State.Theme = "Display matrix", c.Theme
	}
	p, err := startHelper(os.Args[0], []string{"-test.run=^TestPreviewMatrixChild$"}, d)
	if err != nil {
		t.Fatal(err)
	}
	h := p.(*helper)
	defer h.close()
	deadline := time.Now().Add(12 * time.Second)
	next := 1
	for {
		if next < len(c.Display) {
			if _, statErr := os.Stat(filepath.Join(root, fmt.Sprintf("next-%d", next))); statErr == nil {
				s := c.Display[next]
				if err := h.send(command{Action: s.Action, State: s.state(d.State)}); err != nil {
					t.Fatalf("step %d command %s: %v", next, s.Action, err)
				}
				if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("applied-%d", next)), nil, 0600); err != nil {
					t.Fatal(err)
				}
				next++
				deadline = time.Now().Add(12 * time.Second)
			}
		}
		b, err = os.ReadFile(filepath.Join(root, "observation.json"))
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || time.Now().After(deadline) {
			t.Fatal("no native observation:", err)
		}
		select {
		case <-h.done:
			t.Fatal("helper exited without an observation")
		case <-time.After(30 * time.Millisecond):
		}
	}
	var r matrixResult
	if err = json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(root, r.Profile)
	if err != nil || !filepath.IsLocal(rel) || filepath.Base(rel) != "profile" {
		t.Fatal("unexpected profile location", err)
	}
	if info, err := os.Stat(r.Profile); err != nil || !info.IsDir() {
		t.Fatal("live profile missing", err)
	}
	if r.BrowserPID == 0 || int(r.BrowserPID) == h.cmd.Process.Pid || h.cmd.Process.Pid == os.Getpid() {
		t.Fatal("expected distinct native helper and browser")
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, r.BrowserPID)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	if err = h.close(); err != nil || !h.cmd.ProcessState.Success() {
		t.Fatal("helper shutdown", err, h.cmd.ProcessState)
	}
	if state, err := windows.WaitForSingleObject(process, 5000); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatal("browser still alive", state, err)
	}
	if _, err = os.Stat(r.Profile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("profile survived close:", err)
	}
	t.Logf("helper=%d browser=%d exited; UDF removed; DOM=%s host=%v", h.cmd.Process.Pid, r.BrowserPID, r.Value, r.Events)
	for _, observation := range r.DisplayLog {
		t.Log(observation)
	}
	if r.Error != "" || r.Value != c.Want {
		t.Errorf("DOM wanted %s; native error=%q", c.Want, r.Error)
	}
	for _, k := range c.Events {
		if r.Events[k] == 0 {
			t.Errorf("missing host decision: %s", k)
		}
	}
	return r.Events
}
