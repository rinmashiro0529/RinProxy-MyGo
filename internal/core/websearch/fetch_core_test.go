package websearch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/netguard"
)

func TestCoreFetchLocalWire(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		for _, h := range []string{"Authorization", "Cookie", "Referer", "X-Api-Key"} {
			if r.Header.Get(h) != "" {
				t.Error("unexpected header", h)
			}
		}
		switch r.URL.Path {
		case "/redirect":
			w.Header().Set("Set-Cookie", "secret=a")
			http.Redirect(w, r, "http://other.example/html", 302)
		case "/private":
			http.Redirect(w, r, "http://127.0.0.1/private", 302)
		case "/loop":
			http.Redirect(w, r, "/loop", 302)
		case "/html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<title>T &amp; T</title><body><script>bad</script><p>hello <b>world</b></p><style>bad</style><noscript>bad</noscript><svg><text>bad</text></svg>`)
		case "/mime":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, "{}")
		case "/large", "/chunked":
			w.Header().Set("Content-Type", "text/plain")
			if r.URL.Path == "/large" {
				w.Header().Set("Content-Length", strconv.Itoa(FetchResponseLimit+1))
			} else {
				w.(http.Flusher).Flush()
			}
			fmt.Fprint(w, strings.Repeat("x", FetchResponseLimit+1))
		default:
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, strings.Repeat("界", MaxFetchRunes+1))
		}
	}))
	defer srv.Close()
	g := netguard.Guard{Lookup: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}, Dial: func(ctx context.Context, n, addr string) (net.Conn, error) {
		if addr != "1.1.1.1:80" {
			t.Error("non-pinned dial", addr)
			return nil, errors.New("invalid dial")
		}
		return (&net.Dialer{}).DialContext(ctx, n, srv.Listener.Addr().String())
	}}
	f := coreFetcher{g}
	run := func(path string) FetchOutcome {
		return f.Fetch(t.Context(), []byte(conformanceCanary), FetchRequest{URL: "http://page.example" + path})
	}
	out := run("/redirect")
	if out.Reason != ReasonCompleted || out.URL != "http://other.example/html" || out.Title != "T & T" || out.Content != "hello world" {
		t.Fatal(out)
	}
	if out := run("/plain"); out.Reason != ReasonCompleted || len([]rune(out.Content)) != MaxFetchRunes {
		t.Fatal("wrong plain text")
	}
	for _, p := range []string{"/mime", "/private", "/large", "/chunked"} {
		if run(p).Reason == ReasonCompleted {
			t.Error(p)
		}
	}
	before := hits.Load()
	if run("/loop").Reason != ReasonBlocked || hits.Load()-before != 6 {
		t.Error("wrong redirect limit", hits.Load()-before)
	}
	f.guard.Excluded = []string{"cpa.example"}
	before = hits.Load()
	if run("/html").Reason != ReasonBlocked || hits.Load() != before {
		t.Error("CPA alias dialed")
	}
}
