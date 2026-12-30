//go:build darwin && (amd64 || arm64)

package preview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"
)

const (
	darwinOfflineRulesJSON     = `[{"trigger":{"url-filter":".*"},"action":{"type":"block"}}]`
	darwinMermaidPinnedHash    = "c0891e4c0413d0710ad193b431d8cbbe9d031636e51c467d11daa4721ba22094"
	darwinMermaidPinnedSize    = 5756654
	darwinNSUTF8StringEncoding = 4

	darwinActivationPolicyAccessory = 1

	darwinStyleBorderless     = 0
	darwinStyleTitled         = 1 << 0
	darwinStyleClosable       = 1 << 1
	darwinStyleMiniaturizable = 1 << 2
	darwinStyleResizable      = 1 << 3
	darwinBackingBuffered     = 2
	darwinViewSizable         = 2 | 16 // NSViewWidthSizable | NSViewHeightSizable
	darwinAppDefinedEvent     = 15     // NSEventTypeApplicationDefined
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == HelperFlag {
		runtime.LockOSThread()
	}
}

type darwinPoint struct{ X, Y float64 }
type darwinSize struct{ Width, Height float64 }
type darwinRect struct {
	Origin darwinPoint
	Size   darwinSize
}

type darwinRuntime struct {
	msgSendAddr              uintptr
	poolPushFn               uintptr
	poolPopFn                uintptr
	cgSessionCopyCurrentDict uintptr
	cfRelease                uintptr

	msgInitRectID  func(obj objc.ID, sel objc.SEL, r darwinRect, cfg objc.ID) objc.ID
	msgInitWindow  func(obj objc.ID, sel objc.SEL, r darwinRect, style uint, backing uint, deferFlag bool) objc.ID
	msgSetRectBool func(obj objc.ID, sel objc.SEL, r darwinRect, display bool)
	msgSetFloat    func(obj objc.ID, sel objc.SEL, v float64)
	msgNextEvent   func(app objc.ID, sel objc.SEL, mask uint64, until objc.ID, mode objc.ID, dequeue bool) objc.ID
	msgOtherEvent  func(cls objc.ID, sel objc.SEL, typ uint, loc darwinPoint, flags uint, ts float64, wn int, ctx objc.ID, subtype int16, d1, d2 int) objc.ID
	msgDateSince   func(cls objc.ID, sel objc.SEL, seconds float64) objc.ID
}

var loadDarwinRuntime = sync.OnceValues(func() (*darwinRuntime, error) {
	openLib := func(path string) (uintptr, error) {
		h, err := purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			return 0, fmt.Errorf("dlopen %s: %w", path, err)
		}
		return h, nil
	}
	libObjC, err := openLib("/usr/lib/libobjc.A.dylib")
	if err != nil {
		return nil, err
	}
	libCF, err := openLib("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
	if err != nil {
		return nil, err
	}
	libCG, err := openLib("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
	if err != nil {
		return nil, err
	}
	if _, err := openLib("/System/Library/Frameworks/Foundation.framework/Foundation"); err != nil {
		return nil, err
	}
	if _, err := openLib("/System/Library/Frameworks/AppKit.framework/AppKit"); err != nil {
		return nil, err
	}
	if _, err := openLib("/System/Library/Frameworks/WebKit.framework/WebKit"); err != nil {
		return nil, err
	}

	rt := &darwinRuntime{}
	if rt.msgSendAddr, err = purego.Dlsym(libObjC, "objc_msgSend"); err != nil {
		return nil, err
	}
	if rt.poolPushFn, err = purego.Dlsym(libObjC, "objc_autoreleasePoolPush"); err != nil {
		return nil, err
	}
	if rt.poolPopFn, err = purego.Dlsym(libObjC, "objc_autoreleasePoolPop"); err != nil {
		return nil, err
	}
	if rt.cgSessionCopyCurrentDict, err = purego.Dlsym(libCG, "CGSessionCopyCurrentDictionary"); err != nil {
		return nil, err
	}
	if rt.cfRelease, err = purego.Dlsym(libCF, "CFRelease"); err != nil {
		return nil, err
	}

	purego.RegisterFunc(&rt.msgInitRectID, rt.msgSendAddr)
	purego.RegisterFunc(&rt.msgInitWindow, rt.msgSendAddr)
	purego.RegisterFunc(&rt.msgSetRectBool, rt.msgSendAddr)
	purego.RegisterFunc(&rt.msgSetFloat, rt.msgSendAddr)
	purego.RegisterFunc(&rt.msgNextEvent, rt.msgSendAddr)
	purego.RegisterFunc(&rt.msgOtherEvent, rt.msgSendAddr)
	purego.RegisterFunc(&rt.msgDateSince, rt.msgSendAddr)

	requiredClasses := []string{
		"NSApplication",
		"NSWindow",
		"NSString",
		"NSURL",
		"NSRunLoop",
		"NSDate",
		"NSEvent",
		"WKWebView",
		"WKWebViewConfiguration",
		"WKWebsiteDataStore",
		"WKUserContentController",
		"WKContentRuleListStore",
	}
	for _, cls := range requiredClasses {
		if objc.GetClass(cls) == 0 {
			return nil, fmt.Errorf("macOS Objective-C class %s unavailable", cls)
		}
	}
	return rt, nil
})

func (rt *darwinRuntime) class(name string) objc.ID {
	return objc.ID(objc.GetClass(name))
}

//go:uintptrescapes
func (rt *darwinRuntime) send(obj objc.ID, selector string, args ...uintptr) objc.ID {
	var a [10]uintptr
	a[0] = uintptr(obj)
	a[1] = uintptr(objc.RegisterName(selector))
	n := copy(a[2:], args)
	r, _, _ := purego.SyscallN(rt.msgSendAddr, a[:n+2]...)
	return objc.ID(r)
}

func (rt *darwinRuntime) sendBool(obj objc.ID, selector string, args ...uintptr) bool {
	return byte(rt.send(obj, selector, args...)) != 0
}

func (rt *darwinRuntime) alloc(className string) objc.ID {
	return rt.send(rt.send(rt.class(className), "alloc"), "init")
}

func (rt *darwinRuntime) retain(obj objc.ID) objc.ID {
	if obj == 0 {
		return 0
	}
	return rt.send(obj, "retain")
}

func (rt *darwinRuntime) release(obj objc.ID) {
	if obj != 0 {
		rt.send(obj, "release")
	}
}

func (rt *darwinRuntime) withPool(fn func()) {
	pool, _, _ := purego.SyscallN(rt.poolPushFn)
	defer purego.SyscallN(rt.poolPopFn, pool)
	fn()
}

func (rt *darwinRuntime) nsString(s string) objc.ID {
	var ptr uintptr
	if len(s) > 0 {
		ptr = uintptr(unsafe.Pointer(unsafe.StringData(s)))
	}
	str := rt.send(
		rt.send(rt.class("NSString"), "alloc"),
		"initWithBytes:length:encoding:",
		ptr,
		uintptr(len(s)),
		darwinNSUTF8StringEncoding,
	)
	runtime.KeepAlive(s)
	if str == 0 {
		return 0
	}
	return rt.send(str, "autorelease")
}

func (rt *darwinRuntime) goString(str objc.ID) string {
	if str == 0 {
		return ""
	}
	p := rt.send(str, "UTF8String")
	if p == 0 {
		return ""
	}
	n := int(rt.send(str, "lengthOfBytesUsingEncoding:", darwinNSUTF8StringEncoding))
	if n <= 0 {
		return ""
	}
	ptr := uintptr(p)
	return string(unsafe.Slice(*(**byte)(unsafe.Pointer(&ptr)), n))
}

func (rt *darwinRuntime) fileURL(path string) objc.ID {
	return rt.send(rt.class("NSURL"), "fileURLWithPath:", uintptr(rt.nsString(path)))
}

func Supported() bool { return Availability() == nil }

func Availability() error {
	if os.Getenv("CPA_PREVIEW_HEADLESS_TEST") == "1" {
		return errors.New("macOS WindowServer GUI session disabled in headless mode")
	}
	rt, err := loadDarwinRuntime()
	if err != nil {
		return err
	}
	sessionDict, _, _ := purego.SyscallN(rt.cgSessionCopyCurrentDict)
	if sessionDict == 0 {
		return errors.New("macOS WindowServer GUI session unavailable")
	}
	purego.SyscallN(rt.cfRelease, sessionDict)
	return nil
}

func attachDarwinParentDeathKqueue() error {
	ppid := os.Getppid()
	if ppid <= 1 {
		os.Exit(0)
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return fmt.Errorf("kqueue: %w", err)
	}
	unix.CloseOnExec(kq)
	ev := unix.Kevent_t{
		Ident:  uint64(ppid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ENABLE | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		_ = unix.Close(kq)
		if errors.Is(err, unix.ESRCH) {
			os.Exit(0)
		}
		return fmt.Errorf("kevent EVFILT_PROC: %w", err)
	}
	if os.Getppid() != ppid || os.Getppid() <= 1 {
		_ = unix.Close(kq)
		os.Exit(0)
	}
	go func() {
		var events [1]unix.Kevent_t
		for {
			n, err := unix.Kevent(kq, nil, events[:], nil)
			if err != nil {
				if errors.Is(err, unix.EINTR) {
					continue
				}
				os.Exit(0)
			}
			if n > 0 {
				os.Exit(0)
			}
		}
	}()
	return nil
}

// darwinContentRulesJSON returns the WebKit content blocker JSON applied before
// the first frame loads. WebKit's content blocker regex grammar prohibits "|"
// alternatives, "{n}" counted quantifiers, and "\d" character classes.
func darwinContentRulesJSON(networkMode string, excludedHosts []string) string {
	if networkMode != "public-cdn" {
		return darwinOfflineRulesJSON
	}
	type ruleTrigger struct {
		URLFilter string `json:"url-filter"`
	}
	type ruleAction struct {
		Type string `json:"type"`
	}
	type rule struct {
		Trigger ruleTrigger `json:"trigger"`
		Action  ruleAction  `json:"action"`
	}
	blockedPrefixes := []string{
		`^ws://`,
		`^wss://`,
		`^http://`,
		`^file://`,
		`^https://localhost([:/]|$)`,
		`^https://[^/]*\.localhost([:/]|$)`,
		`^https://[^/]*\.local([:/]|$)`,
		`^https://[^/]*\.internal([:/]|$)`,
		`^https://127\.`,
		`^https://0\.`,
		`^https://10\.`,
		`^https://192\.168\.`,
		`^https://169\.254\.`,
		`^https://172\.1[6-9]\.`,
		`^https://172\.2[0-9]\.`,
		`^https://172\.3[0-1]\.`,
		`^https://100\.6[4-9]\.`,
		`^https://100\.[7-9][0-9]\.`,
		`^https://100\.1[0-1][0-9]\.`,
		`^https://100\.12[0-7]\.`,
		`^https://\[`,
	}
	rules := make([]rule, 0, len(blockedPrefixes)+len(excludedHosts))
	for _, pat := range blockedPrefixes {
		rules = append(rules, rule{
			Trigger: ruleTrigger{URLFilter: pat},
			Action:  ruleAction{Type: "block"},
		})
	}
	for _, host := range excludedHosts {
		h := strings.TrimSpace(strings.ToLower(host))
		if h == "" {
			continue
		}
		var escaped strings.Builder
		for i := 0; i < len(h); i++ {
			ch := h[i]
			if strings.ContainsRune(`.+*?^$()[]{}|\`, rune(ch)) {
				escaped.WriteByte('\\')
			}
			escaped.WriteByte(ch)
		}
		rules = append(rules, rule{
			Trigger: ruleTrigger{URLFilter: `^https://` + escaped.String() + `([:/]|$)`},
			Action:  ruleAction{Type: "block"},
		})
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return darwinOfflineRulesJSON
	}
	return string(b)
}

func inlineVerifiedMermaidDarwin(source string) string {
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
		if err != nil || int64(len(b)) != darwinMermaidPinnedSize {
			continue
		}
		sum := sha256.Sum256(b)
		if hex.EncodeToString(sum[:]) != darwinMermaidPinnedHash {
			continue
		}
		safeScript := strings.ReplaceAll(string(b), "</script", "<\\/script")
		return strings.Replace(source, `<script src="`+mermaidURL+`"></script>`, "<script>"+safeScript+"</script>", 1)
	}
	return source
}

type darwinHelper struct {
	cmd     *exec.Cmd
	pgid    int
	in      io.WriteCloser
	out     io.ReadCloser
	enc     *json.Encoder
	replies chan string
	done    chan struct{}
	cleanup error
}

func (h *darwinHelper) doneChan() <-chan struct{} { return h.done }

func (h *darwinHelper) await() error {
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

func (h *darwinHelper) send(c command) error {
	if err := h.enc.Encode(c); err != nil {
		return err
	}
	return h.await()
}

func (h *darwinHelper) close() error {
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

func purgeDarwinProfile(path string) error {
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
	return startDarwinHelper(exe, []string{HelperFlag}, d)
}

func startDarwinHelper(exe string, args []string, d document) (process, error) {
	dir, err := os.MkdirTemp("", "cpa-quota-preview-*")
	if err != nil {
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			_ = purgeDarwinProfile(dir)
		}
	}()
	d.Data = filepath.Join(dir, "profile")
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
	h := &darwinHelper{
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
		h.cleanup = purgeDarwinProfile(dir)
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

func compileDarwinContentRuleListSync(rt *darwinRuntime, storeDir, rulesJSON string) (objc.ID, error) {
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		return 0, err
	}
	var (
		compiledList objc.ID
		compileErr   error
		done         bool
	)
	storeCls := rt.class("WKContentRuleListStore")
	var store objc.ID
	rt.withPool(func() {
		if rt.sendBool(storeCls, "respondsToSelector:", uintptr(objc.RegisterName("storeWithURL:"))) {
			store = rt.retain(rt.send(storeCls, "storeWithURL:", uintptr(rt.fileURL(storeDir))))
		}
		if store == 0 {
			store = rt.retain(rt.send(storeCls, "defaultStore"))
		}
	})
	if store == 0 {
		return 0, errors.New("WKContentRuleListStore unavailable")
	}
	defer rt.release(store)

	blk := objc.NewBlock(func(_ objc.Block, list, nsErr objc.ID) {
		if list != 0 {
			compiledList = rt.retain(list)
		} else if nsErr != 0 {
			desc := rt.goString(rt.send(nsErr, "localizedDescription"))
			if desc == "" {
				desc = "WKContentRuleList compilation failed"
			}
			compileErr = errors.New(desc)
		} else {
			compileErr = errors.New("WKContentRuleList returned nil list")
		}
		done = true
	})
	defer blk.Release()

	rt.withPool(func() {
		rt.send(
			store,
			"compileContentRuleListForIdentifier:encodedContentRuleList:completionHandler:",
			uintptr(rt.nsString("cpa-preview-sandbox")),
			uintptr(rt.nsString(rulesJSON)),
			uintptr(blk),
		)
	})

	runLoop := rt.send(rt.class("NSRunLoop"), "currentRunLoop")
	defaultMode := rt.retain(rt.nsString("kCFRunLoopDefaultMode"))
	defer rt.release(defaultMode)
	deadline := time.Now().Add(10 * time.Second)
	for !done {
		if time.Now().After(deadline) {
			return 0, errors.New("timed out compiling WKContentRuleList")
		}
		rt.withPool(func() {
			until := rt.msgDateSince(rt.class("NSDate"), objc.RegisterName("dateWithTimeIntervalSinceNow:"), 0.02)
			rt.send(runLoop, "runMode:beforeDate:", uintptr(defaultMode), uintptr(until))
		})
	}
	if compileErr != nil {
		rt.release(compiledList)
		return 0, compileErr
	}
	if compiledList == 0 {
		return 0, errors.New("WKContentRuleList unavailable")
	}
	return compiledList, nil
}

func applyDarwinWindowState(rt *darwinRuntime, win, web objc.ID, s State) {
	rt.withPool(func() {
		rt.send(win, "setTitle:", uintptr(rt.nsString("CPA Quota — "+s.Title)))
		zoom := s.Zoom
		if zoom <= 0 {
			zoom = 1
		}
		w := s.Bounds.Width
		h := s.Bounds.Height
		if s.Mode == "standalone" {
			w, h = 960, 720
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
		if rt.sendBool(web, "respondsToSelector:", uintptr(objc.RegisterName("setPageZoom:"))) {
			rt.msgSetFloat(web, objc.RegisterName("setPageZoom:"), zoom)
		}
		style := uint(darwinStyleBorderless)
		if s.Mode == "standalone" {
			style = darwinStyleTitled | darwinStyleClosable | darwinStyleMiniaturizable | darwinStyleResizable
		}
		rt.send(win, "setStyleMask:", uintptr(style))
		rect := darwinRect{
			Origin: darwinPoint{X: s.Bounds.X, Y: s.Bounds.Y},
			Size:   darwinSize{Width: w, Height: h},
		}
		rt.msgSetRectBool(win, objc.RegisterName("setFrame:display:"), rect, true)
		if s.Mode == "standalone" || (s.Bounds.Visible && s.Bounds.Width > 0 && s.Bounds.Height > 0) {
			rt.send(win, "orderFront:", 0)
		} else {
			rt.send(win, "orderOut:", 0)
		}
	})
}

func RunHelper() int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := attachDarwinParentDeathKqueue(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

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
		source = inlineVerifiedMermaidDarwin(source)
	}

	rt, err := loadDarwinRuntime()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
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

	var app, win, web, cfg, ucc, ruleList objc.ID
	var setupErr error
	rt.withPool(func() {
		app = rt.send(rt.class("NSApplication"), "sharedApplication")
		if app == 0 {
			setupErr = errors.New("NSApplication.sharedApplication returned nil")
			return
		}
		rt.send(app, "setActivationPolicy:", darwinActivationPolicyAccessory)
		rt.send(app, "finishLaunching")

		// Bridgeless ephemeral WKWebViewConfiguration:
		// - WKWebsiteDataStore.nonPersistentDataStore
		// - 0 WKScriptMessageHandler registrations on WKUserContentController
		cfg = rt.alloc("WKWebViewConfiguration")
		store := rt.send(rt.class("WKWebsiteDataStore"), "nonPersistentDataStore")
		if cfg == 0 || store == 0 {
			setupErr = errors.New("WKWebViewConfiguration / nonPersistentDataStore unavailable")
			return
		}
		rt.send(cfg, "setWebsiteDataStore:", uintptr(store))

		prefs := rt.send(cfg, "preferences")
		if prefs != 0 {
			rt.send(prefs, "setJavaScriptCanOpenWindowsAutomatically:", 0)
			nsFalse := rt.send(rt.class("NSNumber"), "numberWithBool:", 0)
			rt.send(prefs, "setValue:forKey:", uintptr(nsFalse), uintptr(rt.nsString("allowFileAccessFromFileURLs")))
			rt.send(prefs, "setValue:forKey:", uintptr(nsFalse), uintptr(rt.nsString("developerExtrasEnabled")))
		}

		ucc = rt.alloc("WKUserContentController")
		if ucc == 0 {
			setupErr = errors.New("WKUserContentController unavailable")
			return
		}
	})
	if setupErr != nil {
		reply(false)
		fmt.Fprintln(os.Stderr, setupErr)
		return 1
	}
	defer rt.release(cfg)
	defer rt.release(ucc)

	rulesJSON := darwinContentRulesJSON(d.State.NetworkMode, d.Hosts)
	ruleList, err = compileDarwinContentRuleListSync(rt, filepath.Join(d.Data, "rules"), rulesJSON)
	if err != nil {
		reply(false)
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer rt.release(ruleList)

	rt.withPool(func() {
		rt.send(ucc, "addContentRuleList:", uintptr(ruleList))
		rt.send(cfg, "setUserContentController:", uintptr(ucc))

		initialRect := darwinRect{Size: darwinSize{Width: 800, Height: 600}}
		web = rt.msgInitRectID(
			rt.send(rt.class("WKWebView"), "alloc"),
			objc.RegisterName("initWithFrame:configuration:"),
			initialRect,
			cfg,
		)
		if web == 0 {
			setupErr = errors.New("failed to initialize WKWebView")
			return
		}
		rt.send(web, "setAutoresizingMask:", darwinViewSizable)
		if rt.sendBool(web, "respondsToSelector:", uintptr(objc.RegisterName("setInspectable:"))) {
			rt.send(web, "setInspectable:", 0)
		}

		win = rt.msgInitWindow(
			rt.send(rt.class("NSWindow"), "alloc"),
			objc.RegisterName("initWithContentRect:styleMask:backing:defer:"),
			initialRect,
			darwinStyleBorderless,
			darwinBackingBuffered,
			false,
		)
		if win == 0 {
			setupErr = errors.New("failed to initialize preview NSWindow")
			return
		}
		rt.send(win, "setReleasedWhenClosed:", 0)
		rt.send(win, "setContentView:", uintptr(web))
		rt.send(web, "loadHTMLString:baseURL:", uintptr(rt.nsString(source)), 0)
	})
	if setupErr != nil {
		rt.release(web)
		rt.release(win)
		reply(false)
		fmt.Fprintln(os.Stderr, setupErr)
		return 1
	}
	defer rt.release(web)
	defer rt.release(win)

	applyDarwinWindowState(rt, win, web, d.State)
	reply(true)

	cmdCh := make(chan command, 8)
	quitCh := make(chan struct{})
	postWakeEvent := func() {
		rt.withPool(func() {
			ev := rt.msgOtherEvent(
				rt.class("NSEvent"),
				objc.RegisterName("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
				darwinAppDefinedEvent,
				darwinPoint{},
				0,
				0,
				0,
				0,
				0,
				0,
				0,
			)
			if ev != 0 {
				rt.send(app, "postEvent:atStart:", uintptr(ev), 1)
			}
		})
	}

	go func() {
		defer func() {
			close(quitCh)
			postWakeEvent()
		}()
		for {
			var c command
			if err := dec.Decode(&c); err != nil {
				return
			}
			cmdCh <- c
			postWakeEvent()
		}
	}()

	defaultMode := rt.retain(rt.nsString("kCFRunLoopDefaultMode"))
	defer rt.release(defaultMode)

	for {
		drained := false
		for !drained {
			select {
			case c := <-cmdCh:
				if !validState(c.State) {
					reply(false)
					continue
				}
				switch c.Action {
				case "mode", "bounds", "viewport", "zoom":
					d.State = c.State
					applyDarwinWindowState(rt, win, web, d.State)
					reply(true)
				case "devtools":
					rt.withPool(func() {
						if rt.sendBool(web, "respondsToSelector:", uintptr(objc.RegisterName("setInspectable:"))) {
							rt.send(web, "setInspectable:", 1)
						}
					})
					reply(true)
				default:
					reply(false)
				}
			default:
				drained = true
			}
		}

		select {
		case <-quitCh:
			rt.withPool(func() {
				rt.send(win, "orderOut:", 0)
				rt.send(win, "close")
			})
			return 0
		default:
		}

		rt.withPool(func() {
			distantFuture := rt.send(rt.class("NSDate"), "distantFuture")
			ev := rt.msgNextEvent(
				app,
				objc.RegisterName("nextEventMatchingMask:untilDate:inMode:dequeue:"),
				^uint64(0),
				distantFuture,
				defaultMode,
				true,
			)
			if ev != 0 {
				rt.send(app, "sendEvent:", uintptr(ev))
				rt.send(app, "updateWindows")
			}
		})
	}
}
