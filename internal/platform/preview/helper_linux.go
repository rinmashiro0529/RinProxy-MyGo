//go:build linux && (amd64 || arm64)

package preview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	linuxMermaidPinnedHash = "c0891e4c0413d0710ad193b431d8cbbe9d031636e51c467d11daa4721ba22094"
	linuxMermaidPinnedSize = 5756654
)

func linuxCStr(s string) *byte {
	b := make([]byte, len(s)+1)
	copy(b, s)
	return &b[0]
}

func linuxNetnsSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setpgid:                    true,
		Pdeathsig:                  syscall.SIGKILL,
		Cloneflags:                 uintptr(unix.CLONE_NEWUSER | unix.CLONE_NEWNET),
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		GidMappingsEnableSetgroups: false,
	}
}

// enterLinuxHelperSandbox enforces parent-death SIGKILL and severs all host
// network access via user+network namespaces without bringing lo up.
func enterLinuxHelperSandbox() error {
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(unix.SIGKILL), 0, 0, 0); err != nil {
		return fmt.Errorf("prctl PR_SET_PDEATHSIG: %w", err)
	}
	if os.Getppid() <= 1 {
		return errors.New("preview helper parent process already exited")
	}
	if err := unix.Unshare(unix.CLONE_NEWUSER | unix.CLONE_NEWNET); err != nil {
		// Go spawns sysmon before main(), so unshare(CLONE_NEWUSER) returns EINVAL
		// in multi-threaded processes. When started via linuxNetnsSysProcAttr(),
		// the child already holds CAP_SYS_ADMIN in its new user namespace, so
		// unshare(CLONE_NEWNET) succeeds across Go threads and guarantees a fresh
		// empty network namespace where lo is DOWN.
		if errNet := unix.Unshare(unix.CLONE_NEWNET); errNet != nil {
			return fmt.Errorf("unshare CLONE_NEWUSER|CLONE_NEWNET (%v); CLONE_NEWNET (%w)", err, errNet)
		}
	}
	return verifyLinuxLoopbackDown()
}

func verifyLinuxLoopbackDown() error {
	ifaces, err := net.Interfaces()
	if err != nil {
		return fmt.Errorf("inspect netns interfaces: %w", err)
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp != 0 {
			return fmt.Errorf("netns interface %q unexpectedly UP (%v)", iface.Name, iface.Flags)
		}
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("probe socket: %w", err)
	}
	defer unix.Close(fd)
	connErr := unix.Connect(fd, &unix.SockaddrInet4{Port: 9, Addr: [4]byte{127, 0, 0, 1}})
	if !errors.Is(connErr, unix.ENETUNREACH) {
		return fmt.Errorf("expected ENETUNREACH on down loopback, got %v", connErr)
	}
	return nil
}

func runLinuxUserNetNamespaceProbe() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var bin string
	var args []string
	switch {
	case strings.HasSuffix(os.Args[0], ".test"):
		bin = os.Args[0]
		args = []string{"-test.run=^$"}
	case fileExists("/usr/bin/true"):
		bin = "/usr/bin/true"
	case fileExists("/bin/true"):
		bin = "/bin/true"
	case fileExists("/bin/sh"):
		bin = "/bin/sh"
		args = []string{"-c", ":"}
	default:
		return errors.New("no probe executable available for CLONE_NEWUSER|CLONE_NEWNET check")
	}

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.SysProcAttr = linuxNetnsSysProcAttr()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("unprivileged CLONE_NEWUSER|CLONE_NEWNET unavailable: %w", err)
	}
	return nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

var cachedLinuxNetnsProbe = sync.OnceValues(func() (bool, error) {
	if err := runLinuxUserNetNamespaceProbe(); err != nil {
		return false, err
	}
	return true, nil
})

type linuxWebKitRuntime struct {
	gtkInitCheck         func(argc, argv uintptr) int32
	gtkMain              func()
	gtkMainQuit          func()
	gtkWindowNew         func(winType int32) uintptr
	gtkWindowSetTitle    func(win uintptr, title *byte)
	gtkWindowResize      func(win uintptr, width, height int32)
	gtkWindowMove        func(win uintptr, x, y int32)
	gtkWindowSetDecor    func(win uintptr, setting int32)
	gtkContainerAdd      func(container, widget uintptr)
	gtkWidgetShowAll     func(widget uintptr)
	gtkWidgetHide        func(widget uintptr)
	gtkWidgetDestroy     func(widget uintptr)
	gIdleAdd             func(fn, data uintptr) uint32
	gObjectNew           func(gtype uintptr, k1 *byte, v1 uintptr, k2 *byte, v2 uintptr, end uintptr) uintptr
	gObjectUnref         func(obj uintptr)
	webkitDataMgrEphem   func() uintptr
	webkitCtxWithDataMgr func(mgr uintptr) uintptr
	webkitUCMNew         func() uintptr
	webkitWebViewGetType func() uintptr
	webkitLoadHTML       func(web uintptr, content, baseURI *byte)
	webkitSetZoomLevel   func(web uintptr, zoom float64)
	webkitGetSettings    func(web uintptr) uintptr
	webkitSetDevExtras   func(settings uintptr, enabled int32)
	webkitSetFileAccess  func(settings uintptr, enabled int32)
	webkitSetAutoPopup   func(settings uintptr, enabled int32)
}

var loadLinuxWebKitRuntime = sync.OnceValues(func() (*linuxWebKitRuntime, error) {
	openLib := func(names ...string) (uintptr, error) {
		var errs []string
		for _, n := range names {
			h, err := purego.Dlopen(n, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err == nil && h != 0 {
				return h, nil
			}
			if err != nil {
				errs = append(errs, err.Error())
			}
		}
		return 0, fmt.Errorf("cannot load %s (%s)", names[0], strings.Join(errs, "; "))
	}
	libGLib, err := openLib("libglib-2.0.so.0")
	if err != nil {
		return nil, err
	}
	libGObj, err := openLib("libgobject-2.0.so.0")
	if err != nil {
		return nil, err
	}
	libGTK, err := openLib("libgtk-3.so.0")
	if err != nil {
		return nil, err
	}
	libWK, err := openLib("libwebkit2gtk-4.1.so.0", "libwebkit2gtk-4.0.so.37")
	if err != nil {
		return nil, err
	}

	bindReq := func(lib uintptr, fptr any, symName string) error {
		sym, err := purego.Dlsym(lib, symName)
		if err != nil || sym == 0 {
			return fmt.Errorf("missing symbol %s: %w", symName, err)
		}
		purego.RegisterFunc(fptr, sym)
		return nil
	}
	bindOpt := func(lib uintptr, fptr any, symName string) {
		if sym, err := purego.Dlsym(lib, symName); err == nil && sym != 0 {
			purego.RegisterFunc(fptr, sym)
		}
	}

	rt := &linuxWebKitRuntime{}
	for _, b := range []struct {
		lib  uintptr
		fptr any
		name string
	}{
		{libGLib, &rt.gIdleAdd, "g_idle_add"},
		{libGObj, &rt.gObjectNew, "g_object_new"},
		{libGObj, &rt.gObjectUnref, "g_object_unref"},
		{libGTK, &rt.gtkInitCheck, "gtk_init_check"},
		{libGTK, &rt.gtkMain, "gtk_main"},
		{libGTK, &rt.gtkMainQuit, "gtk_main_quit"},
		{libGTK, &rt.gtkWindowNew, "gtk_window_new"},
		{libGTK, &rt.gtkWindowSetTitle, "gtk_window_set_title"},
		{libGTK, &rt.gtkWindowResize, "gtk_window_resize"},
		{libGTK, &rt.gtkWindowMove, "gtk_window_move"},
		{libGTK, &rt.gtkWindowSetDecor, "gtk_window_set_decorated"},
		{libGTK, &rt.gtkContainerAdd, "gtk_container_add"},
		{libGTK, &rt.gtkWidgetShowAll, "gtk_widget_show_all"},
		{libGTK, &rt.gtkWidgetHide, "gtk_widget_hide"},
		{libGTK, &rt.gtkWidgetDestroy, "gtk_widget_destroy"},
		{libWK, &rt.webkitDataMgrEphem, "webkit_website_data_manager_new_ephemeral"},
		{libWK, &rt.webkitCtxWithDataMgr, "webkit_web_context_new_with_website_data_manager"},
		{libWK, &rt.webkitUCMNew, "webkit_user_content_manager_new"},
		{libWK, &rt.webkitWebViewGetType, "webkit_web_view_get_type"},
		{libWK, &rt.webkitLoadHTML, "webkit_web_view_load_html"},
		{libWK, &rt.webkitSetZoomLevel, "webkit_web_view_set_zoom_level"},
		{libWK, &rt.webkitGetSettings, "webkit_web_view_get_settings"},
		{libWK, &rt.webkitSetDevExtras, "webkit_settings_set_enable_developer_extras"},
		{libWK, &rt.webkitSetFileAccess, "webkit_settings_set_allow_file_access_from_file_urls"},
	} {
		if err := bindReq(b.lib, b.fptr, b.name); err != nil {
			return nil, err
		}
	}
	bindOpt(libWK, &rt.webkitSetAutoPopup, "webkit_settings_set_javascript_can_open_windows_automatically")
	return rt, nil
})

func Supported() bool { return Availability() == nil }

func Availability() error {
	if os.Getenv("CPA_PREVIEW_HEADLESS_TEST") == "1" {
		return errors.New("linux GUI display disabled in headless mode")
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) == "" && strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) == "" {
		return errors.New("linux GUI display session unavailable (DISPLAY/WAYLAND_DISPLAY unset)")
	}
	if _, err := cachedLinuxNetnsProbe(); err != nil {
		return err
	}
	if _, err := loadLinuxWebKitRuntime(); err != nil {
		return fmt.Errorf("linux WebKit2GTK runtime unavailable: %w", err)
	}
	return nil
}

func inlineVerifiedMermaidLinux(source string) string {
	exe, err := os.Executable()
	if err != nil {
		return source
	}
	candidates := []string{filepath.Join(filepath.Dir(exe), "preview", "mermaid.min.js")}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "resources", "windows-amd64", "preview", "mermaid.min.js"))
	}
	for _, p := range candidates {
		b, err := os.ReadFile(p)
		if err != nil || int64(len(b)) != linuxMermaidPinnedSize {
			continue
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != linuxMermaidPinnedHash {
			continue
		}
		safeScript := strings.ReplaceAll(string(b), "</script", "<\\/script")
		return strings.Replace(source, `<script src="`+mermaidURL+`"></script>`, "<script>"+safeScript+"</script>", 1)
	}
	return source
}

type linuxHelper struct {
	cmd     *exec.Cmd
	pgid    int
	in      io.WriteCloser
	out     io.ReadCloser
	enc     *json.Encoder
	replies chan string
	done    chan struct{}
	cleanup error
}

func (h *linuxHelper) doneChan() <-chan struct{} { return h.done }

func (h *linuxHelper) await() error {
	select {
	case r, ok := <-h.replies:
		if ok && r == "ok" {
			return nil
		}
		return ErrUnavailable
	case <-h.done:
		return ErrUnavailable
	case <-time.After(20 * time.Second):
		return errors.New("preview helper timed out")
	}
}

func (h *linuxHelper) send(c command) error {
	if err := h.enc.Encode(c); err != nil {
		return err
	}
	return h.await()
}

func (h *linuxHelper) close() error {
	_ = h.in.Close()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		if h.pgid > 0 {
			_ = syscall.Kill(-h.pgid, syscall.SIGKILL)
		} else if h.cmd.Process != nil {
			_ = h.cmd.Process.Kill()
		}
		<-h.done
	}
	return h.cleanup
}

func purgeLinuxProfile(path string) error {
	deadline := time.Now().Add(4 * time.Second)
	for {
		err := os.RemoveAll(path)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func launchHelper(d document) (process, error) {
	if !Supported() {
		return nil, ErrUnavailable
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return startLinuxHelper(exe, []string{HelperFlag}, d)
}

func startLinuxHelper(exe string, args []string, d document) (process, error) {
	dir, err := os.MkdirTemp("", "cpa-quota-preview-*")
	if err != nil {
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			_ = purgeLinuxProfile(dir)
		}
	}()
	d.Data = filepath.Join(dir, "profile")
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = linuxNetnsSysProcAttr()
	cmd.Env = append(os.Environ(), "CPA_PREVIEW_NETNS_REEXEC=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	owned = false
	h := &linuxHelper{
		cmd:     cmd,
		pgid:    cmd.Process.Pid,
		in:      in,
		out:     out,
		enc:     json.NewEncoder(in),
		replies: make(chan string, 1),
		done:    make(chan struct{}),
	}
	go func() {
		dec := json.NewDecoder(out)
		for {
			var r string
			if dec.Decode(&r) != nil {
				break
			}
			h.replies <- r
		}
		close(h.replies)
		_ = cmd.Wait()
		_ = in.Close()
		h.cleanup = purgeLinuxProfile(dir)
		close(h.done)
	}()
	if err := h.enc.Encode(d); err == nil {
		err = h.await()
	}
	if err != nil {
		cleanup := h.close()
		return nil, errors.Join(err, cleanup)
	}
	return h, nil
}

func applyLinuxWindowState(rt *linuxWebKitRuntime, win, web uintptr, s State) {
	rt.gtkWindowSetTitle(win, linuxCStr("CPA Quota — "+s.Title))
	zoom := s.Zoom
	if zoom <= 0 {
		zoom = 1
	}
	w := s.Bounds.Width
	h := s.Bounds.Height
	decorated := int32(0)
	if s.Mode == "standalone" {
		w, h = 960, 720
		decorated = 1
	}
	if w <= 0 {
		w = 800
	}
	if h <= 0 {
		h = 600
	}
	target := map[string]float64{"desktop": 1280, "tablet": 768, "mobile": 390}[s.Viewport]
	if target > 0 && w < target {
		zoom *= math.Min(1, w/target)
	}
	rt.gtkWindowSetDecor(win, decorated)
	rt.webkitSetZoomLevel(web, zoom)
	rt.gtkWindowResize(win, int32(math.Round(w)), int32(math.Round(h)))
	if s.Mode == "docked" {
		rt.gtkWindowMove(win, int32(math.Round(s.Bounds.X)), int32(math.Round(s.Bounds.Y)))
	}
	if s.Mode == "standalone" || (s.Bounds.Visible && s.Bounds.Width > 0 && s.Bounds.Height > 0) {
		rt.gtkWidgetShowAll(win)
	} else {
		rt.gtkWidgetHide(win)
	}
}

func RunHelper() int {
	// First action: enforce parent-death SIGKILL and enter isolated user+network
	// namespace with lo left DOWN, severing 127.0.0.1:8317 and all host NICs.
	if err := enterLinuxHelperSandbox(); err != nil {
		if os.Getenv("CPA_PREVIEW_NETNS_REEXEC") == "" {
			exe, exeErr := os.Executable()
			if exeErr == nil {
				cmd := exec.Command(exe, HelperFlag)
				cmd.SysProcAttr = linuxNetnsSysProcAttr()
				cmd.Env = append(os.Environ(), "CPA_PREVIEW_NETNS_REEXEC=1")
				cmd.Stdin = os.Stdin
				cmd.Stdout = os.Stdout
				cmd.Stderr = os.Stderr
				if runErr := cmd.Run(); runErr == nil {
					return 0
				}
			}
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	dec := json.NewDecoder(os.Stdin)
	dec.DisallowUnknownFields()
	var d document
	if err := dec.Decode(&d); err != nil || !validState(d.State) || !filepath.IsAbs(d.Data) {
		return 2
	}
	source, err := renderDocument(d.State.Kind, d.Source, d.State.Theme)
	if err != nil {
		return 2
	}
	if d.State.Kind == "mermaid" {
		source = inlineVerifiedMermaidLinux(source)
	}

	rt, err := loadLinuxWebKitRuntime()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if rt.gtkInitCheck(0, 0) == 0 {
		fmt.Fprintln(os.Stderr, "gtk_init_check failed")
		return 1
	}

	enc := json.NewEncoder(os.Stdout)
	var replyMu sync.Mutex
	reply := func(ok bool) {
		replyMu.Lock()
		defer replyMu.Unlock()
		msg := "error"
		if ok {
			msg = "ok"
		}
		if enc.Encode(msg) != nil {
			os.Exit(1)
		}
	}

	// Ephemeral bridgeless WebKitWebView:
	// - webkit_website_data_manager_new_ephemeral()
	// - 0 script message handlers registered on WebKitUserContentManager
	dataMgr := rt.webkitDataMgrEphem()
	if dataMgr == 0 {
		reply(false)
		return 1
	}
	webCtx := rt.webkitCtxWithDataMgr(dataMgr)
	rt.gObjectUnref(dataMgr)
	if webCtx == 0 {
		reply(false)
		return 1
	}
	defer rt.gObjectUnref(webCtx)

	ucm := rt.webkitUCMNew()
	if ucm == 0 {
		reply(false)
		return 1
	}
	defer rt.gObjectUnref(ucm)

	web := rt.gObjectNew(
		rt.webkitWebViewGetType(),
		linuxCStr("web-context"), webCtx,
		linuxCStr("user-content-manager"), ucm,
		0,
	)
	if web == 0 {
		reply(false)
		return 1
	}

	settings := rt.webkitGetSettings(web)
	if settings != 0 {
		rt.webkitSetDevExtras(settings, 0)
		rt.webkitSetFileAccess(settings, 0)
		if rt.webkitSetAutoPopup != nil {
			rt.webkitSetAutoPopup(settings, 0)
		}
	}

	win := rt.gtkWindowNew(0) // GTK_WINDOW_TOPLEVEL
	if win == 0 {
		reply(false)
		return 1
	}
	rt.gtkContainerAdd(win, web)
	rt.webkitLoadHTML(web, linuxCStr(source), nil)
	applyLinuxWindowState(rt, win, web, d.State)
	reply(true)

	var queueMu sync.Mutex
	var queue []func()
	drainCb := purego.NewCallback(func(_ uintptr) int32 {
		queueMu.Lock()
		tasks := queue
		queue = nil
		queueMu.Unlock()
		for _, fn := range tasks {
			fn()
		}
		return 0 // G_SOURCE_REMOVE
	})

	enqueue := func(fn func()) {
		queueMu.Lock()
		queue = append(queue, fn)
		queueMu.Unlock()
		rt.gIdleAdd(drainCb, 0)
	}

	go func() {
		for {
			var c command
			if err := dec.Decode(&c); err != nil {
				enqueue(func() {
					rt.gtkWidgetDestroy(win)
					rt.gtkMainQuit()
				})
				return
			}
			cmdCopy := c
			enqueue(func() {
				if !validState(cmdCopy.State) {
					reply(false)
					return
				}
				switch cmdCopy.Action {
				case "mode", "bounds", "viewport", "zoom":
					d.State = cmdCopy.State
					applyLinuxWindowState(rt, win, web, d.State)
					reply(true)
				case "devtools":
					if settings != 0 {
						rt.webkitSetDevExtras(settings, 1)
					}
					reply(true)
				default:
					reply(false)
				}
			})
		}
	}()

	rt.gtkMain()
	return 0
}
