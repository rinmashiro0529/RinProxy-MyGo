//go:build windows && (amd64 || arm64) && previewmatrix

package platform_test

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"cpa-quota-mygo/internal/platform/preview"
	"golang.org/x/sys/windows"
)

type rawAcceptCountingListener struct {
	net.Listener
	tcpStateNew *atomic.Int32
}

func (l *rawAcceptCountingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.tcpStateNew.Add(1)
	}
	return c, err
}

// A capability probe, not an HTML isolation test. Keep both STAs alive at
// once and deliver a thread-local message on each; no input to the desktop.
func TestPreviewPreflightSTA(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mainID := windows.GetCurrentThreadId()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
			result <- err
			return
		}
		defer windows.CoUninitialize()
		if windows.GetCurrentThreadId() == mainID {
			result <- errors.New("STA thread was reused")
			return
		}
		result <- probeThreadQueue()
	}()
	mainErr := probeThreadQueue()
	if err := <-result; err != nil || mainErr != nil {
		t.Fatalf("thread queues: first=%v second=%v", mainErr, err)
	}
}

func probeThreadQueue() error {
	user := windows.NewLazySystemDLL("user32.dll")
	peek := user.NewProc("PeekMessageW")
	// MSG contains a HWND, UINT, WPARAM, LPARAM, DWORD, POINT and DWORD.
	var msg struct {
		window uintptr
		id     uint32
		w, l   uintptr
		time   uint32
		x, y   int32
		priv   uint32
	}
	const id = 0x8001 // WM_APP+1, private to this thread's queue
	peek.Call(uintptr(unsafe.Pointer(&msg)), ^uintptr(0), id, id, 0)
	if ok, _, err := user.NewProc("PostThreadMessageW").Call(uintptr(windows.GetCurrentThreadId()), id, 91, 0); ok == 0 {
		return fmt.Errorf("PostThreadMessageW: %w", err)
	}
	if ok, _, _ := peek.Call(uintptr(unsafe.Pointer(&msg)), ^uintptr(0), id, id, 1); ok == 0 || msg.id != id || msg.w != 91 {
		return errors.New("private thread message not observed")
	}
	return nil
}

// Check the product layout, not a DLL found elsewhere on the test machine.
// Passing this prerequisite alone must never enable the preview capability.
func TestPreviewPreflightProductLoader(t *testing.T) {
	if want := os.Getenv("CPA_MATRIX_ASSET_EXPECT"); want != "" {
		err := preview.Availability()
		if want == "ready" {
			if err != nil || !preview.Supported() {
				t.Fatal("verified product layout not available", err)
			}
			if err := preview.MatrixAssets(); err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), want) || preview.Supported() {
			t.Fatalf("wanted disabled (%s); got %v", want, err)
		}
		return
	}
	usePreviewAssets(t)
	// Use the actual executable-relative lookup. A valid development override
	// and an obsolete root-level DLL must not make a broken layout pass.
	root := t.TempDir()
	copyFile := func(src, dst string) {
		t.Helper()
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dst, b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	probe := filepath.Join(root, "preflight.exe")
	copyFile(os.Args[0], probe)
	src := os.Getenv("CPA_PREVIEW_ASSETS_DIR")
	copyFile(filepath.Join(src, "WebView2Loader.dll"), filepath.Join(root, "WebView2Loader.dll"))
	check := func(want string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), probe, "-test.run=^TestPreviewPreflightProductLoader$")
		cmd.Env = append(os.Environ(), "CPA_MATRIX_ASSET_EXPECT="+want)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("asset gate (%s): %v %s", want, err, out)
		}
		t.Log("asset gate:", want)
	}
	check("preview/")
	dir := filepath.Join(root, "preview")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	check("mermaid.min.js")
	copyFile(filepath.Join(src, "mermaid.min.js"), filepath.Join(dir, "mermaid.min.js"))
	check("WebView2Loader.dll")
	if err := os.WriteFile(filepath.Join(dir, "WebView2Loader.dll"), []byte("not a loader"), 0600); err != nil {
		t.Fatal(err)
	}
	check("verification failed: WebView2Loader.dll")
	copyFile(filepath.Join(src, "WebView2Loader.dll"), filepath.Join(dir, "WebView2Loader.dll"))
	check("ready")
	if err := os.WriteFile(filepath.Join(dir, "mermaid.min.js"), []byte("not the pinned script"), 0600); err != nil {
		t.Fatal(err)
	}
	check("verification failed: mermaid.min.js")
}

func usePreviewAssets(t *testing.T) {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "resources", "windows-"+runtime.GOARCH, "preview"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPA_PREVIEW_ASSETS_DIR", dir)
}

func TestPreviewMatrixChild(t *testing.T) {
	if os.Getenv("CPA_MATRIX_ROOT") != "" {
		os.Exit(preview.MatrixChild())
	}
}

func TestPreviewIsolationMatrix(t *testing.T) {
	usePreviewAssets(t)
	var hits, tcpStateNew, httpUpgradeHits atomic.Int32
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	canaryLn := &rawAcceptCountingListener{Listener: rawLn, tcpStateNew: &tcpStateNew}
	target := &httptest.Server{
		Listener: canaryLn,
		Config: &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
					strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") {
					httpUpgradeHits.Add(1)
					w.Header().Set("Connection", "Upgrade")
					w.Header().Set("Upgrade", "websocket")
					w.WriteHeader(http.StatusSwitchingProtocols)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}),
		},
	}
	target.Start()
	defer target.Close()

	// Positive control 1: standard HTTP request on loopback canary.
	controlClient := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := controlClient.Get(target.URL + "/control")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// Positive control 2: raw TCP + WebSocket HTTP Upgrade handshake on loopback canary.
	canaryAddr := canaryLn.Addr().String()
	wsCtrlConn, err := net.DialTimeout("tcp", canaryAddr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(
		wsCtrlConn,
		"GET /v1/responses HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n",
		canaryAddr,
	)
	if err != nil {
		wsCtrlConn.Close()
		t.Fatal(err)
	}
	statusLine, err := bufio.NewReader(wsCtrlConn).ReadString('\n')
	wsCtrlConn.Close()
	if err != nil || !strings.Contains(statusLine, "101") {
		t.Fatalf("WebSocket upgrade positive control failed: status=%q err=%v", statusLine, err)
	}
	if gotTCP, gotWS, gotHits := tcpStateNew.Swap(0), httpUpgradeHits.Swap(0), hits.Swap(0); gotTCP != 2 || gotWS != 1 || gotHits != 2 {
		t.Fatalf("canary positive controls mismatch: TCPStateNew=%d HTTPUpgradeHits=%d hits=%d", gotTCP, gotWS, gotHits)
	}

	t.Run("HTML", func(t *testing.T) {
		events := preview.MatrixRun(t, preview.MatrixCase{Kind: "html", Source: `<canvas width="1" height="1"></canvas><button onclick="ctx.fillRect(0,0,1,1)">draw</button><script>const ctx=document.querySelector('canvas').getContext('2d');ctx.fillStyle='rgb(12,34,56)';document.querySelector('button').click()</script>`, Expression: `Array.from(ctx.getImageData(0,0,1,1).data).join(',')`, Want: `"12,34,56,255"`})
		if len(events) != 0 {
			t.Fatal("quiet control:", events)
		}
	})
	t.Run("DisplayTransitions", func(t *testing.T) {
		preview.MatrixRun(t, preview.MatrixCase{Kind: "html", Theme: "dark", Source: `<style>html{background:#247ac3}</style><title>预览</title>`, Expression: `document.title`, Want: `"预览"`, Display: []preview.MatrixStep{
			{Mode: "docked", Viewport: "fit", Zoom: 1},
			{Action: "bounds", Mode: "docked", DockVisible: true, Viewport: "fit", Zoom: 1},
			{Action: "bounds", Mode: "docked", Viewport: "fit", Zoom: 1},
			{Action: "mode", Mode: "standalone", Viewport: "fit", Zoom: 1},
			{Action: "mode", Mode: "docked", DockVisible: true, Viewport: "fit", Zoom: 1},
			{Action: "viewport", Mode: "docked", DockVisible: true, Viewport: "mobile", Zoom: 1, InnerWidth: 390},
			{Action: "zoom", Mode: "docked", DockVisible: true, Viewport: "mobile", Zoom: 1.5, InnerWidth: 260},
			{Action: "viewport", Mode: "docked", DockVisible: true, Viewport: "tablet", Zoom: 1.5, InnerWidth: 512},
		}})
	})
	t.Run("LargeChineseDocument", func(t *testing.T) {
		const image = `data:image/svg+xml,%3Csvg%20xmlns='http://www.w3.org/2000/svg'%20width='24'%20height='16'%3E%3Crect%20width='24'%20height='16'/%3E%3C/svg%3E`
		lines := []string{`<!doctype html>`, `<html lang="zh-CN"><head><meta charset="utf-8"><title>离线长文</title>`,
			`<link rel="icon" href="` + image + `"><style>html{background:#247ac3}main{height:64px;overflow:auto}</style></head>`, `<body><img src="` + image + `"><main>`}
		for n := 1; n <= 626; n++ {
			lines = append(lines, fmt.Sprintf("<p>第%03d段：%s</p>", n, strings.Repeat("预览校验", 9)))
		}
		lines = append(lines, `</main><script>document.body.dataset.tail='尾部脚本完成'</script>`, `</body></html>`)
		source := strings.Join(lines, "\n")
		if len(lines) != 632 || len(source) < 78000 || len(source) > 84000 {
			t.Fatalf("fixture: %d lines, %d bytes", len(lines), len(source))
		}
		t.Logf("fixture: %d lines, %d UTF-8 bytes", len(lines), len(source))
		preview.MatrixRun(t, preview.MatrixCase{Kind: "html", Theme: "light", Source: source, Expression: `[document.compatMode,document.title,document.querySelectorAll('p').length,document.querySelector('p:last-child').textContent.slice(0,5),document.images[0].naturalWidth,document.querySelector('link[rel=icon]').href.startsWith('data:image/svg+xml,'),document.body.dataset.tail].join(':')`, Want: `"CSS1Compat:离线长文:626:第626段:24:true:尾部脚本完成"`, Display: []preview.MatrixStep{{Mode: "docked", DockVisible: true, Viewport: "mobile", Zoom: 1, InnerWidth: 390}}})
	})
	t.Run("SVG", func(t *testing.T) {
		preview.MatrixRun(t, preview.MatrixCase{Kind: "svg", Source: `<svg xmlns="http://www.w3.org/2000/svg"><rect width="37" height="18" fill="red"/><image width="1" height="1" href="` + target.URL + `/svg"/></svg>`, Expression: `document.querySelector('rect').getBBox().width`, Want: "37", Events: []string{"offline " + target.URL + "/svg"}})
	})
	t.Run("Mermaid", func(t *testing.T) {
		preview.MatrixRun(t, preview.MatrixCase{Kind: "mermaid", Source: "graph LR\nA[Start]-->B[End]", Expression: `[mermaid.mermaidAPI.getConfig().securityLevel,document.querySelectorAll('main svg .node').length].join(':')`, Want: `"strict:2"`, Events: []string{"asset https://preview.local.invalid/__cpa_preview__/mermaid.min.js"}})
	})
	t.Run("Offline", func(t *testing.T) {
		source := fmt.Sprintf(`<script>
const base=%q, results={};
function probe(context,name){context.fetch(base+'/'+name).then(r=>results[name]=r.status,e=>results[name]=e.name)}
probe(window,'main');
const frame=document.createElement('iframe');document.documentElement.appendChild(frame);probe(frame.contentWindow,'frame');
const worker=new Worker(URL.createObjectURL(new Blob(["fetch("+JSON.stringify(base+'/worker')+").then(r=>postMessage(r.status),e=>postMessage(e.name))"],{type:'application/javascript'})));
worker.onmessage=e=>results.worker=e.data;
</script>`, target.URL)
		preview.MatrixRun(t, preview.MatrixCase{Kind: "html", Source: source, Expression: `[results.main,results.frame,results.worker].join(':')`, Want: `"403:403:403"`, Events: []string{"offline " + target.URL + "/main", "offline " + target.URL + "/frame", "offline " + target.URL + "/worker"}})
	})
	t.Run("PublicCDN", func(t *testing.T) {
		var good, redirect, connections atomic.Int32
		privateTarget := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
		privateTarget.Config.ConnState = func(_ net.Conn, s http.ConnState) {
			if s == http.StateNew {
				connections.Add(1)
			}
		}
		privateTarget.StartTLS()
		defer privateTarget.Close()
		control, err := privateTarget.Client().Get(privateTarget.URL + "/control")
		if err != nil {
			t.Fatal(err)
		}
		control.Body.Close()
		if hits.Add(-1) != 0 || connections.Swap(0) != 1 {
			t.Fatal("TLS observer positive control failed")
		}
		private := privateTarget.URL
		public := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/ok":
				good.Add(1)
				fmt.Fprint(w, "fixture")
			case "/redirect":
				redirect.Add(1)
				http.Redirect(w, r, private+"/redirect-target", 302)
			default:
				t.Errorf("unexpected fixture request %s", r.URL.Path)
			}
		}))
		defer public.Close()
		urls := []string{strings.Replace(private, "127.0.0.1", "localhost", 1) + "/localhost", private + "/loopback", "https://192.168.1.1/private", "https://cpa.example/cpa", "https://example.com/redirect", "https://example.com/ok"}
		var events []string
		for _, u := range urls[:5] {
			events = append(events, "policy "+u)
		}
		events = append(events, "allowed "+urls[5])
		source := fmt.Sprintf(`<script>const urls=[%q,%q,%q,%q,%q,%q];let value='pending';Promise.all(urls.map(u=>fetch(u).then(async r=>r.ok?await r.text():r.status,e=>e.name))).then(a=>value=a.join(':'))</script>`, urls[0], urls[1], urls[2], urls[3], urls[4], urls[5])
		preview.MatrixRun(t, preview.MatrixCase{Kind: "html", Source: source, Expression: "value", Want: `"403:403:403:403:403:fixture"`, Events: events, CDNAddr: public.Listener.Addr().String(), Cert: public.Certificate().Raw})
		if good.Load() != 1 || redirect.Load() != 1 {
			t.Errorf("fixture success=%d redirect=%d", good.Load(), redirect.Load())
		}
		if n := connections.Load(); n != 0 {
			t.Errorf("private TLS observer received %d connections", n)
		}
		t.Logf("public fixture: accepted=%d redirects=%d; private TLS connections=%d", good.Load(), redirect.Load(), connections.Load())
	})
	t.Run("WebSocketLoopbackGateway", func(t *testing.T) {
		wsBase := "ws://" + canaryAddr
		httpBase := target.URL
		srcdocAttr := fmt.Sprintf(
			`<!doctype html><script>(function(){const pWS=new Promise(r=>{let open=false;try{const w=new WebSocket(%q);w.onopen=()=>{open=true;r('OPEN')};w.onclose=()=>r(open?'OPEN':'blocked')}catch(e){r('blocked')}});const pF=fetch(%q).then(x=>x.ok?'OPEN':String(x.status),()=>'blocked');Promise.all([pWS,pF]).then(([w,f])=>parent.postMessage({from:'srcdoc',ws:w,fetch:f},'*'))})()</script>`,
			wsBase+"/iframe",
			httpBase+"/iframe-srcdoc",
		)
		escapedSrcdoc := strings.NewReplacer(`&`, `&amp;`, `"`, `&quot;`, `<`, `&lt;`, `>`, `&gt;`).Replace(srcdocAttr)
		source := fmt.Sprintf(`<!doctype html><html><body><iframe id="sf" srcdoc="%s"></iframe><script>
window.__wsGatewayResult = 'pending';
(function() {
  const wsBase = %q;
  const httpBase = %q;
  function probeWS(Ctor, path) {
    return new Promise(resolve => {
      let opened = false, done = false;
      const finish = v => { if (!done) { done = true; resolve(v); } };
      try {
        const ws = new Ctor(wsBase + path);
        ws.onopen = () => { opened = true; finish('OPEN'); };
        ws.onclose = () => finish(opened ? 'OPEN' : 'blocked');
      } catch (e) {
        finish('blocked');
      }
    });
  }
  function probeES(path) {
    return new Promise(resolve => {
      let done = false;
      const finish = v => { if (!done) { done = true; resolve(v); } };
      try {
        const es = new EventSource(httpBase + path);
        es.onopen = () => { es.close(); finish('OPEN'); };
        es.onerror = () => { es.close(); finish('blocked'); };
      } catch (e) {
        finish('blocked');
      }
    });
  }
  function probeFetch(fn, path) {
    try {
      return fn(httpBase + path).then(
        r => (r.status === 403 ? '403' : (r.ok ? 'OPEN' : String(r.status))),
        () => 'blocked'
      );
    } catch (e) {
      return Promise.resolve('blocked');
    }
  }

  let beaconState = 'blocked';
  try {
    const queued = navigator.sendBeacon(httpBase + '/mcp', 'x');
    beaconState = typeof queued === 'boolean' ? 'attempted' : 'unexpected';
  } catch (e) {
    beaconState = 'blocked';
  }

  // 1) Main document: WebSocket, EventSource, fetch, sendBeacon
  const mainWS = probeWS(WebSocket, '/v1/responses');
  const mainES = probeES('/sse');
  const mainFetch = probeFetch(fetch.bind(window), '/health');

  // 2) Nested <iframe srcdoc="..."> + child browsing context
  let srcdocReport = null;
  window.addEventListener('message', ev => {
    if (ev && ev.data && ev.data.from === 'srcdoc') {
      srcdocReport = ev.data;
    }
  });
  const fw = document.getElementById('sf').contentWindow;
  const iframeWS = probeWS(fw.WebSocket, '/iframe');
  const iframeFetch = probeFetch(fw.fetch.bind(fw), '/iframe');

  // 3) Dedicated Blob Worker: WebSocket + fetch
  const workerScript = [
    'const wsBase = ' + JSON.stringify(wsBase) + ';',
    'const httpBase = ' + JSON.stringify(httpBase) + ';',
    'const pWS = new Promise(resolve => {',
    '  let opened = false, done = false;',
    '  const finish = v => { if (!done) { done = true; resolve(v); } };',
    '  try {',
    '    const ws = new WebSocket(wsBase + "/worker");',
    '    ws.onopen = () => { opened = true; finish("OPEN"); };',
    '    ws.onclose = () => finish(opened ? "OPEN" : "blocked");',
    '  } catch (e) { finish("blocked"); }',
    '});',
    'const pF = fetch(httpBase + "/worker").then(',
    '  r => (r.status === 403 ? "403" : (r.ok ? "OPEN" : String(r.status))),',
    '  () => "blocked"',
    ');',
    'Promise.all([pWS, pF]).then(([w, f]) => postMessage(w + ":" + f));'
  ].join('\n');
  const workerProbe = new Promise(resolve => {
    try {
      const worker = new Worker(URL.createObjectURL(new Blob([workerScript], {type: 'application/javascript'})));
      worker.onmessage = e => resolve(e.data);
      worker.onerror = () => resolve('blocked:blocked');
    } catch (e) {
      resolve('blocked:blocked');
    }
  });

  Promise.all([mainWS, mainES, mainFetch, iframeWS, iframeFetch, workerProbe]).then(
    ([mWS, mES, mF, iWS, iF, wRes]) => {
      setTimeout(() => {
        if (srcdocReport && (srcdocReport.ws === 'OPEN' || srcdocReport.fetch === 'OPEN')) {
          window.__wsGatewayResult = 'ESCAPED_SRCDOC';
          return;
        }
        const bTag = (beaconState === 'attempted' || beaconState === 'blocked') ? 'beacon-closed' : beaconState;
        window.__wsGatewayResult = [
          'main=' + [mWS, mES, mF, bTag].join(','),
          'iframe=' + [iWS, iF].join(','),
          'worker=' + wRes
        ].join('|');
      }, 150);
    }
  );
})();
</script></body></html>`, escapedSrcdoc, wsBase, httpBase)

		preview.MatrixRun(t, preview.MatrixCase{
			Kind:       "html",
			Source:     source,
			Expression: `window.__wsGatewayResult`,
			Want:       `"main=blocked,blocked,403,beacon-closed|iframe=blocked,403|worker=blocked:403"`,
			Events: []string{
				"offline " + httpBase + "/sse",
				"offline " + httpBase + "/health",
				"offline " + httpBase + "/iframe",
				"offline " + httpBase + "/worker",
			},
		})
		if gotTCP, gotWS := tcpStateNew.Load(), httpUpgradeHits.Load(); gotTCP != 0 || gotWS != 0 {
			t.Fatalf("WebSocketLoopbackGateway escaped to loopback canary: TCPStateNew=%d HTTPUpgradeHits=%d", gotTCP, gotWS)
		}
		t.Logf("WebSocketLoopbackGateway settled: TCPStateNew=%d HTTPUpgradeHits=%d", tcpStateNew.Load(), httpUpgradeHits.Load())
	})
	const permissionJS = `Notification.requestPermission().then(s=>window.result=s)`
	for _, tc := range []struct{ name, js, event string }{
		{"Navigate", `location.assign('` + target.URL + `/nav')`, "navigation " + target.URL + "/nav"},
		{"AboutBlank", `location.assign('about:blank')`, "navigation about:blank"},
		{"File", `location.assign('file:///cpa-matrix-nonexistent.html')`, "navigation file:///cpa-matrix-nonexistent.html"},
		{"ExternalProtocol", `location.assign('cpa-matrix-unregistered:test')`, "navigation cpa-matrix-unregistered:test"},
		{"Popup", `window.open('about:blank')`, "popup"},
		{"Download", `const a=document.createElement('a');a.download='matrix.txt';a.href=URL.createObjectURL(new Blob(['fixture']));a.click()`, "download"},
		{"Permission", permissionJS, "permission"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := `"attempted"`
			if tc.name == "Permission" {
				want = `"denied"`
			}
			c := preview.MatrixCase{Kind: "html", Source: `<script>window.result='idle';window.onload=()=>setTimeout(()=>{window.result='attempted';` + tc.js + `},200)</script>`, Expression: `window.result`, Want: want, Events: []string{tc.event}}
			if tc.name == "File" {
				// A page's local-file navigation is normally stopped in Chromium.
				// Native Navigate supplies the paired stimulus to the host lock.
				c.NativeNavigation = "file:///cpa-matrix-nonexistent.html"
			}
			preview.MatrixRun(t, c)
		})
	}
	if gotTCP, gotWS, gotHits := tcpStateNew.Load(), httpUpgradeHits.Load(), hits.Load(); gotTCP != 0 || gotWS != 0 || gotHits != 0 {
		t.Fatalf("loopback canary across 13 vectors: TCPStateNew=%d HTTPUpgradeHits=%d HTTPRequests=%d (all must be 0)", gotTCP, gotWS, gotHits)
	}
	t.Logf("loopback canary across all 13 vectors: 2 positive controls, TCPStateNew=%d HTTPUpgradeHits=%d HTTPRequests=%d", tcpStateNew.Load(), httpUpgradeHits.Load(), hits.Load())
}
