package preview

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBrokerDenyBeforeDial(t *testing.T) {
	for _, host := range strings.Fields("localhost a.localhost a.local a.internal 127.0.0.1 [::1] 10.2.3.4 172.18.0.1 192.168.1.1 169.254.169.254 [fe80::1] 100.64.0.1 [fc00::1] 0.2.3.4 [::] 224.0.0.1 [ff02::1] [::ffff:127.0.0.1] cpa.example alias.example user@example.com") {
		t.Run(host, func(t *testing.T) {
			f := NewPublicCDNFetcher([]string{"cpa.example"})
			f.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
			}
			f.dial = func(context.Context, string, string) (net.Conn, error) {
				t.Error("unexpected dial")
				return nil, errDenied
			}
			if _, _, e := f.Fetch(t.Context(), "GET", "https://"+host+"/file"); !errors.Is(e, errDenied) {
				t.Fatal(e)
			}
		})
	}
	f := NewPublicCDNFetcher(nil)
	f.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("unexpected lookup")
		return nil, errDenied
	}
	for _, pair := range [][2]string{{"POST", "https://example.com/"}, {"GET", "http://example.com/"}, {"GET", "file:///path"}} {
		if _, _, e := f.Fetch(t.Context(), pair[0], pair[1]); e == nil {
			t.Fatal(pair)
		}
	}
}
func TestBrokerRebinding(t *testing.T) {
	f := NewPublicCDNFetcher(nil)
	n := 0
	f.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		n++
		ip := "8.8.8.8"
		if n > 1 {
			ip = "127.0.0.1"
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	f.dial = func(context.Context, string, string) (net.Conn, error) { t.Error("called dial"); return nil, errDenied }
	if _, _, e := f.Fetch(t.Context(), "GET", "https://example.com"); e == nil || n != 2 {
		t.Fatal(n, e)
	}
}
func TestBrokerTLSAndRedirect(t *testing.T) {
	var hits atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer private.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Referer() != "" {
			t.Error("credentials or referrer forwarded")
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, strings.Replace(private.URL, "http:", "https:", 1), 302)
		case "/large":
			w.Header().Set("Content-Length", "10485761")
		default:
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Write([]byte("body{}"))
		}
	}))
	defer s.Close()
	f := NewPublicCDNFetcher(nil)
	f.roots = x509.NewCertPool()
	f.roots.AddCert(s.Certificate())
	f.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	f.dial = func(ctx context.Context, n, a string) (net.Conn, error) {
		if a != "8.8.8.8:443" {
			return nil, errDenied
		}
		return (&net.Dialer{}).DialContext(ctx, n, s.Listener.Addr().String())
	}
	b, ct, e := f.Fetch(t.Context(), "GET", "https://example.com/file")
	if e != nil || string(b) != "body{}" || ct != "text/css" {
		t.Fatal(ct, e)
	}
	for _, p := range []string{"redirect", "large"} {
		if _, _, e := f.Fetch(t.Context(), "GET", "https://example.com/"+p); e == nil {
			t.Fatal(p)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("unexpected private requests")
	}
}
