//go:build windows && (amd64 || arm64)

package preview

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const browserRestrictions = `--host-resolver-rules="MAP * ~NOTFOUND" --disable-background-networking --dns-prefetch-disable --no-pings --webrtc-ip-handling-policy=disable_non_proxied_udp --proxy-server="socks5://127.0.0.1:9" --proxy-bypass-list="<-loopback>"`
const envIID = "ee0eb9df-6f12-46ce-b53f-3f47b9c928e0"
const webIID = "db75dfc7-a857-4632-a398-6969dde26c0a"

var memStream = windows.NewLazySystemDLL("shlwapi.dll").NewProc("SHCreateMemStream")

type engine struct {
	hwnd, env, ctl, web uintptr
	data, doc, kind     string
	script              []byte
	allowFirst          bool
	firstScheme         string
	public              bool
	broker              *PublicCDNFetcher
	ctx                 context.Context
	cancel              context.CancelFunc
	slots               chan struct{}
	post                func(func()) bool
	ready               func(error)
	observe             func(string, string)
}

func (e *engine) note(event, uri string) {
	if e.observe != nil {
		e.observe(event, uri)
	}
}

func (e *engine) start(create uintptr, disableGPU bool) error {
	args := browserRestrictions
	if disableGPU {
		args += " --disable-gpu"
	}
	opt := makeCallback("2fde08a8-1e9a-4766-8c05-95a9ceb9d1c5", &optionsVTable[0], nil, args)
	defer release(opt)
	p, err := windows.UTF16PtrFromString(e.data)
	if err != nil {
		return err
	}
	cb := newCallback("4e8a3389-c9d8-4bd2-b6b5-124fee6cc14d", func(hr, env uintptr) uintptr {
		err := checkHR("environment completion", hr)
		if err == nil && env != 0 {
			err = e.environment(env)
		} else if err == nil {
			err = errors.New("nil preview environment")
		}
		if err != nil {
			e.ready(err)
		}
		return 0
	})
	defer release(cb)
	r, _, _ := syscall.SyscallN(create, 0, uintptr(unsafe.Pointer(p)), opt, cb)
	return checkHR("create environment", r)
}
func (e *engine) environment(env uintptr) error {
	var err error
	e.env, err = qi(env, envIID)
	if err != nil {
		return err
	}
	actual, err := comString(e.env, 15)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(actual), filepath.Clean(e.data)) {
		return errors.New("preview data directory was overridden")
	}
	opt, err := object(e.env, 20)
	if err != nil {
		return err
	}
	defer release(opt)
	if err = prop(opt, 5, 1); err != nil {
		return err
	}
	cb := newCallback("6c4819f3-c9b7-4260-8127-c9f5bde7f68c", func(hr, ctl uintptr) uintptr {
		err := checkHR("controller completion", hr)
		if err == nil && ctl != 0 {
			err = e.controller(ctl)
		} else if err == nil {
			err = errors.New("nil preview controller")
		}
		if err != nil {
			e.ready(err)
		}
		return 0
	})
	defer release(cb)
	return checkHR("create InPrivate controller", call(e.env, 21, e.hwnd, opt, cb))
}
func (e *engine) on(slot int, iid string, f func(uintptr, uintptr) uintptr) error {
	cb := newCallback(iid, f)
	defer release(cb)
	var token int64
	return checkHR("register preview event", call(e.web, slot, cb, uintptr(unsafe.Pointer(&token))))
}

// An event handler error is not an implicit cancellation in WebView2. If we
// cannot set a denial, stop the helper rather than return to page processing.
func enforce(hr uintptr) {
	if int32(hr) < 0 {
		os.Exit(76)
	}
}
func (e *engine) controller(ctl uintptr) error {
	call(ctl, 1)
	e.ctl = ctl
	base, err := object(ctl, 25)
	if err != nil {
		return err
	}
	defer release(base)
	e.web, err = qi(base, webIID)
	if err != nil {
		return err
	}
	settings, err := object(e.web, 3)
	if err != nil {
		return err
	}
	defer release(settings)
	for _, p := range [][2]int32{{3, 1}, {5, 0}, {7, 0}, {9, 0}, {11, 0}, {13, 0}, {15, 0}, {19, 0}} {
		if err = prop(settings, int(p[0]), p[1]); err != nil {
			return err
		}
	}
	profile, err := object(e.web, 105)
	if err != nil {
		return err
	}
	defer release(profile)
	if err = readBool(profile, 4, 1); err != nil {
		return err
	}
	for _, ev := range []struct {
		slot, set int
		val       uintptr
		iid, name string
	}{{17, 8, 1, "9adbe429-f36d-432b-9ddc-f8881fbd76e3", "frame"}, {44, 6, 1, "d4c185fe-c81c-4989-97af-2d3fa7ab5651", "popup"}, {23, 7, 2, "15e1c6a3-c72a-4df3-91d7-d097fbec6bfd", "permission"}, {75, 5, 1, "efedc989-c396-41ca-83f7-07f845a55724", "download"}, {117, 7, 1, "74f712e0-8165-43a9-a13f-0cce597e75df", "protocol"}} {
		if err = e.on(ev.slot, ev.iid, func(_, a uintptr) uintptr {
			enforce(call(a, ev.set, ev.val))
			e.note(ev.name, "")
			return 0
		}); err != nil {
			return err
		}
	}
	if err = e.on(7, "9adbe429-f36d-432b-9ddc-f8881fbd76e3", func(_, a uintptr) uintptr {
		uri, er := comString(a, 3)
		if e.allowFirst {
			switch {
			case strings.HasPrefix(uri, "data:"):
				e.firstScheme = "data"
			case uri == "about:blank":
				e.firstScheme = "about:blank"
			default:
				e.firstScheme = "other"
			}
		}
		if !e.allowFirst || er != nil || !firstDocumentURI(uri, e.doc) {
			enforce(call(a, 8, 1))
			e.note("navigation", uri)
		} else {
			e.allowFirst = false
		}
		return 0
	}); err != nil {
		return err
	}
	if err = e.on(55, "ab00b74c-15f1-4646-80e8-e76341d25d71", e.resource); err != nil {
		return err
	}
	wild, _ := windows.UTF16PtrFromString("*")
	if err = checkHR("register all resource source kinds", call(e.web, 123, uintptr(unsafe.Pointer(wild)), 0, 0xffffffff)); err != nil {
		return err
	}
	if err = e.on(15, "d33a35bf-1c49-4f98-93ab-006e0533fe1c", func(_, a uintptr) uintptr {
		if e.ready != nil {
			if er := readBool(a, 3, 1); er != nil {
				var status int32
				call(a, 4, uintptr(unsafe.Pointer(&status)))
				e.ready(fmt.Errorf("first navigation failed: scheme=%s status=%d", e.firstScheme, status))
			} else {
				e.ready(nil)
			}
		}
		return 0
	}); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(e.doc)
	if err != nil {
		return err
	}
	e.allowFirst = true
	return checkHR("navigate first document", call(e.web, 6, uintptr(unsafe.Pointer(p))))
}

// Only a pristine controller may consume the single NavigateToString token.
// Evergreen reports a data URI to NavigationStarting even though document.URL
// is about:blank. Compare the entire decoded payload, never just its scheme.
func firstDocumentURI(uri, doc string) bool {
	if uri == "about:blank" {
		return true
	}
	head, raw, ok := strings.Cut(uri, ",")
	if !ok {
		return false
	}
	switch strings.ToLower(head) {
	case "data:text/html;base64", "data:text/html;charset=utf-8;base64":
		b, e := base64.StdEncoding.DecodeString(raw)
		return e == nil && string(b) == doc
	case "data:text/html", "data:text/html;charset=utf-8":
		s, e := url.PathUnescape(raw)
		return e == nil && s == doc
	}
	return false
}
func (e *engine) response(a uintptr, status int, body []byte, mt string) error {
	var stream uintptr
	if len(body) > 0 {
		stream, _, _ = memStream.Call(uintptr(unsafe.Pointer(&body[0])), uintptr(len(body)))
		if stream == 0 {
			return errors.New("cannot create resource stream")
		}
		defer release(stream)
	}
	reason := "Forbidden"
	if status == 200 {
		reason = "OK"
	}
	r, _ := windows.UTF16PtrFromString(reason)
	h, err := windows.UTF16PtrFromString("Content-Type: " + mt + "\r\nCache-Control: no-store\r\nAccess-Control-Allow-Origin: *\r\nX-Content-Type-Options: nosniff")
	if err != nil {
		return err
	}
	var res uintptr
	if err = checkHR("create response", call(e.env, 4, stream, uintptr(status), uintptr(unsafe.Pointer(r)), uintptr(unsafe.Pointer(h)), uintptr(unsafe.Pointer(&res)))); err != nil {
		return err
	}
	if res == 0 {
		return errors.New("nil preview resource response")
	}
	defer release(res)
	return checkHR("set response", call(a, 5, res))
}
func (e *engine) resource(_, a uintptr) uintptr {
	if err := e.response(a, 403, nil, "text/plain"); err != nil {
		os.Exit(76)
	}
	req, err := object(a, 3)
	if err != nil {
		return 0
	}
	defer release(req)
	uri, err := comString(req, 3)
	if err != nil {
		return 0
	}
	method, err := comString(req, 5)
	if err != nil || method != "GET" {
		return 0
	}
	if e.kind == "mermaid" && uri == mermaidURL {
		if err = e.response(a, 200, e.script, "application/javascript; charset=utf-8"); err != nil {
			os.Exit(76)
		}
		e.note("asset", uri)
		return 0
	}
	if !e.public || e.broker == nil {
		e.note("offline", uri)
		return 0
	}
	select {
	case e.slots <- struct{}{}:
	default:
		return 0
	}
	d, err := object(a, 6)
	if err != nil {
		<-e.slots
		return 0
	}
	call(a, 1)
	ctx := e.ctx
	go func() {
		body, mt, err := e.broker.Fetch(ctx, method, uri)
		e.post(func() {
			defer func() { <-e.slots; release(a); release(d) }()
			if ctx.Err() == nil && err == nil && e.public {
				if e.response(a, 200, body, mt) != nil {
					os.Exit(76)
				}
				e.note("allowed", uri)
			} else if errors.Is(err, errDenied) {
				e.note("policy", uri)
			}
			enforce(call(d, 3))
		})
	}()
	return 0
}
func (e *engine) close() {
	if e.cancel != nil {
		e.cancel()
	}
	if e.ctl != 0 {
		call(e.ctl, 24)
	}
	release(e.web)
	release(e.ctl)
	release(e.env)
	e.web = 0
	e.ctl = 0
	e.env = 0
}
func (e *engine) setBounds(w, h int32) error {
	if e.ctl == 0 {
		return fmt.Errorf("preview not ready")
	}
	r := [4]int32{0, 0, w, h}
	return checkHR("set bounds", call(e.ctl, 6, uintptr(unsafe.Pointer(&r))))
}
