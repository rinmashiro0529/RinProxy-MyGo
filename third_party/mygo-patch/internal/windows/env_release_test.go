//go:build windows && (amd64 || arm64)

package windows

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo/internal/platform"
)

type fakeCOMObject struct {
	vtbl     *[32]uintptr
	releases atomic.Int32
	closes   atomic.Int32
}

var (
	fakeCOMOnce  sync.Once
	fakeCOMVtbl  [32]uintptr
	fakeCOMTable sync.Map
)

func newFakeCOMObject(t *testing.T) (*fakeCOMObject, uintptr) {
	t.Helper()
	fakeCOMOnce.Do(func() {
		noop := syscall.NewCallback(func(this uintptr) uintptr { return sOK })
		for i := range fakeCOMVtbl {
			fakeCOMVtbl[i] = noop
		}
		fakeCOMVtbl[2] = syscall.NewCallback(func(this uintptr) uintptr {
			if v, ok := fakeCOMTable.Load(this); ok {
				v.(*fakeCOMObject).releases.Add(1)
			}
			return 0
		})
		fakeCOMVtbl[24] = syscall.NewCallback(func(this uintptr) uintptr {
			if v, ok := fakeCOMTable.Load(this); ok {
				v.(*fakeCOMObject).closes.Add(1)
			}
			return sOK
		})
	})
	obj := &fakeCOMObject{vtbl: &fakeCOMVtbl}
	ptr := uintptr(unsafe.Pointer(obj))
	fakeCOMTable.Store(ptr, obj)
	t.Cleanup(func() {
		fakeCOMTable.Delete(ptr)
		runtime.KeepAlive(obj)
	})
	return obj, ptr
}

func waitPostedAndRun(t *testing.T, b *Backend, wait time.Duration) {
	t.Helper()
	time.Sleep(wait)
	b.runPosted()
}

func TestEnvReleaseOnZeroRefsAndRapidReopenRace(t *testing.T) {
	prevDelay := envReleaseDelay
	envReleaseDelay = 30 * time.Millisecond
	t.Cleanup(func() { envReleaseDelay = prevDelay })

	t.Run("zero_refs_releases_env_and_resets_flags", func(t *testing.T) {
		b := New()
		envObj, envPtr := newFakeCOMObject(t)
		ctlObj, ctlPtr := newFakeCOMObject(t)
		wvObj, wvPtr := newFakeCOMObject(t)
		setObj, setPtr := newFakeCOMObject(t)

		b.env = envPtr
		b.envStarted = true
		b.envErr = errors.New("transient")
		b.envUnthrottled = true
		b.envAutoplay = true
		b.envWarned = true
		b.envAutoplayWarned = true
		b.envResult.Store(1)

		b.retainEnv()
		w := &window{
			b:          b,
			opts:       &platform.WindowOptions{},
			hwnd:       0x1001,
			usesEnv:    true,
			controller: ctlPtr,
			webview:    wvPtr,
			settings:   setPtr,
		}
		b.windows[w.hwnd] = w

		w.cleanup()
		if w.usesEnv || b.envRefs != 0 {
			t.Fatalf("expected usesEnv=false and envRefs=0 after cleanup, got usesEnv=%v envRefs=%d", w.usesEnv, b.envRefs)
		}
		if ctlObj.closes.Load() != 1 || ctlObj.releases.Load() != 1 || wvObj.releases.Load() != 1 || setObj.releases.Load() != 1 {
			t.Fatal("expected controller/webview/settings COM references to close and release")
		}
		// Double cleanup must be idempotent and never underflow envRefs.
		w.cleanup()
		if b.envRefs != 0 {
			t.Fatalf("expected envRefs=0 on second cleanup, got %d", b.envRefs)
		}
		if b.env == 0 {
			t.Fatal("expected b.env to remain alive before 3s STA delay fires")
		}

		waitPostedAndRun(t, b, 60*time.Millisecond)
		if envObj.releases.Load() != 1 {
			t.Fatalf("expected 1 COM Release on b.env, got %d", envObj.releases.Load())
		}
		if b.env != 0 || b.envStarted || b.envErr != nil || b.envUnthrottled || b.envAutoplay || b.envWarned || b.envAutoplayWarned || b.envResult.Load() != 0 {
			t.Fatalf("expected environment state fully reset, got env=%#x started=%v result=%d", b.env, b.envStarted, b.envResult.Load())
		}
	})

	t.Run("rapid_reopen_envIdleGen_intercepts_stale_timer", func(t *testing.T) {
		b := New()
		envObj, envPtr := newFakeCOMObject(t)
		b.env = envPtr
		b.envStarted = true
		b.envResult.Store(1)

		// Window 1 opens and closes, arming generation-1 timer.
		b.retainEnv()
		b.releaseEnv()

		// Reopen Window 2 after 10ms (< 30ms delay) and keep it open.
		time.Sleep(10 * time.Millisecond)
		b.retainEnv()

		// Let generation-1 timer fire and marshal back to STA queue.
		waitPostedAndRun(t, b, 45*time.Millisecond)
		if envObj.releases.Load() != 0 || b.env != envPtr {
			t.Fatalf("stale timer released active environment: releases=%d env=%#x", envObj.releases.Load(), b.env)
		}

		// Now test rapid reopen + immediate second close: generation-2 timer must not
		// be prematurely triggered by an earlier timer from generation-N.
		b.releaseEnv() // schedules timer A at T=0
		time.Sleep(18 * time.Millisecond)
		b.retainEnv()  // quick reopen at T=18ms
		b.releaseEnv() // immediate close at T=18ms -> schedules timer B for T=48ms

		// At T=33ms timer A fires while envRefs==0, but envIdleGen has advanced!
		waitPostedAndRun(t, b, 15*time.Millisecond)
		if envObj.releases.Load() != 0 || b.env != envPtr {
			t.Fatalf("older idle generation timer released env prematurely: releases=%d", envObj.releases.Load())
		}

		// After timer B matures, env is cleanly released once.
		waitPostedAndRun(t, b, 35*time.Millisecond)
		if envObj.releases.Load() != 1 || b.env != 0 {
			t.Fatalf("expected final idle timer to release env once: releases=%d env=%#x", envObj.releases.Load(), b.env)
		}
	})

	t.Run("hasCookieViews_protects_env_until_cookie_views_close", func(t *testing.T) {
		b := New()
		envObj, envPtr := newFakeCOMObject(t)
		defaultCookieCtl, defaultCookieCtlPtr := newFakeCOMObject(t)
		defaultCookieWV, defaultCookieWVPtr := newFakeCOMObject(t)
		storeCookieCtl, storeCookieCtlPtr := newFakeCOMObject(t)
		storeCookieWV, storeCookieWVPtr := newFakeCOMObject(t)

		b.env = envPtr
		b.envStarted = true
		b.cookies.creating = true

		if !b.hasCookieViews() {
			t.Fatal("expected hasCookieViews=true when default cookie view is creating")
		}

		b.retainEnv()
		host := &window{b: b, opts: &platform.WindowOptions{Surface: true}}
		embedded := &window{b: b, host: host, opts: &platform.WindowOptions{}, usesEnv: true}
		host.webViews = []*window{embedded}
		embedded.closeWebView()
		if embedded.usesEnv || b.envRefs != 0 {
			t.Fatalf("expected embedded webview close to release envRef, got usesEnv=%v envRefs=%d", embedded.usesEnv, b.envRefs)
		}

		waitPostedAndRun(t, b, 55*time.Millisecond)
		if envObj.releases.Load() != 0 || b.env != envPtr {
			t.Fatal("env must not release while default cookie view is creating")
		}

		// Transition default cookie view to active controller and add a session store cookie view.
		b.cookies.creating = false
		b.cookies.controller = defaultCookieCtlPtr
		b.cookies.webview = defaultCookieWVPtr
		b.cookies.lossless = true
		store := &dataStore{b: b, closed: true}
		store.cookies.data = store
		store.cookies.controller = storeCookieCtlPtr
		store.cookies.webview = storeCookieWVPtr
		b.stores = []*dataStore{store}

		// Close default cookie view while store cookie view still exists.
		b.cookies.closing = true
		b.closeCookieViewOf(&b.cookies)
		if defaultCookieCtl.closes.Load() != 1 || defaultCookieWV.releases.Load() != 1 {
			t.Fatal("expected default cookie view closed")
		}
		if !b.hasCookieViews() {
			t.Fatal("expected hasCookieViews=true while session store cookie view remains open")
		}

		waitPostedAndRun(t, b, 55*time.Millisecond)
		if envObj.releases.Load() != 0 || b.env != envPtr {
			t.Fatal("env must not release while session store cookie view is still open")
		}

		// Close session store cookie view -> triggers scheduleEnvRelease().
		store.cookies.closing = true
		b.closeCookieViewOf(&store.cookies)
		if storeCookieCtl.closes.Load() != 1 || storeCookieWV.releases.Load() != 1 {
			t.Fatal("expected store cookie view closed")
		}
		if b.hasCookieViews() {
			t.Fatal("expected hasCookieViews=false after all cookie views closed")
		}

		waitPostedAndRun(t, b, 55*time.Millisecond)
		if envObj.releases.Load() != 1 || b.env != 0 {
			t.Fatalf("expected env released after last cookie view closed, got releases=%d env=%#x", envObj.releases.Load(), b.env)
		}
	})
}
