package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

func TestManagementTransportPolicy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	w := NewManagementRoundTripper()
	if w.Proxy != nil || !w.DisableCompression || w.TLSClientConfig.MinVersion != tls.VersionTLS12 || w.TLSClientConfig.InsecureSkipVerify || w.TLSClientConfig.RootCAs != nil || w.TLSClientConfig.ServerName != "" || w.ResponseHeaderTimeout == 0 || w.MaxResponseHeaderBytes == 0 {
		t.Fatal("unsafe management transport")
	}
}

func TestEndpointReadBudget(t *testing.T) {
	for _, prefix := range []bool{true, false} {
		b := &countBody{left: 1024}
		c := NewClient(trip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: -1, Body: b}, nil
		}), nil)
		r, e := c.ReadManagement(request(t, t.Context()), 8, prefix)
		if prefix {
			if e != nil || len(r.Body) != 9 {
				t.Fatal("no bounded prefix", e)
			}
		} else {
			wantError(t, e, domain.ResponseTooLarge, domain.Management, 200)
		}
		if b.read != 9 || b.closed != 1 {
			t.Fatal(b)
		}
	}
}

func TestT13a_PoisonedLocalhostTransmitsZeroBytes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var acceptedConns atomic.Int64
	var receivedBytes atomic.Int64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			acceptedConns.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				n, _ := io.Copy(io.Discard, c)
				receivedBytes.Add(n)
			}(conn)
		}
	}()

	_, canaryPort, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	poisonCases := []struct {
		name string
		ips  []netip.Addr
		err  error
	}{
		{
			name: "public-ip",
			ips:  []netip.Addr{netip.MustParseAddr("93.184.216.34")},
		},
		{
			name: "lan-ip",
			ips:  []netip.Addr{netip.MustParseAddr("192.168.1.50")},
		},
		{
			name: "dual-record-loopback-and-lan",
			ips:  []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.168.1.50")},
		},
		{
			name: "dual-record-ipv6-loopback-and-private",
			ips:  []netip.Addr{netip.MustParseAddr("::1"), netip.MustParseAddr("10.0.0.8")},
		},
		{
			name: "unspecified-v4",
			ips:  []netip.Addr{netip.MustParseAddr("0.0.0.0")},
		},
		{
			name: "unspecified-v6",
			ips:  []netip.Addr{netip.MustParseAddr("::")},
		},
		{
			name: "ipv6-zone",
			ips:  []netip.Addr{netip.MustParseAddr("fe80::1%eth0")},
		},
		{
			name: "empty-resolution",
			ips:  nil,
		},
		{
			name: "dns-error",
			err:  errors.New("lookup failed"),
		},
	}

	for _, tc := range poisonCases {
		t.Run(tc.name, func(t *testing.T) {
			var dialAttempts atomic.Int64
			tr := NewManagementRoundTripperWithOptions(ManagementTransportOptions{
				Lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
					if host != "localhost" && host != "LOCALHOST" {
						t.Fatalf("unexpected lookup host %q", host)
					}
					return tc.ips, tc.err
				},
				Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
					dialAttempts.Add(1)
					return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
				},
			})
			defer tr.CloseIdleConnections()
			client := NewClient(tr, nil)

			for _, rawURL := range []string{
				"http://localhost:" + canaryPort + "/v8/management/config",
				"https://localhost:" + canaryPort + "/v8/management/config",
			} {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer synthetic-canary-token")

				_, doErr := client.Do(req, domain.Management)
				wantError(t, doErr, domain.InvalidServer, domain.Local, 0)

				_, rtErr := tr.RoundTrip(req.Clone(t.Context()))
				if !errors.Is(rtErr, ErrLoopbackViolation) {
					t.Fatalf("expected ErrLoopbackViolation from RoundTrip on %s, got %v", rawURL, rtErr)
				}
			}

			if dialAttempts.Load() != 0 || acceptedConns.Load() != 0 || receivedBytes.Load() != 0 {
				t.Fatalf("expected 0 dials/conns/bytes, got dials=%d conns=%d bytes=%d",
					dialAttempts.Load(), acceptedConns.Load(), receivedBytes.Load())
			}
		})
	}
}

func TestT13a_LoopbackHTTPRejectedAndAcceptedMatrix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-loopback-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	var lookupCalls atomic.Int64
	var dialCalls atomic.Int64
	var lastDialAddr atomic.Value
	tr := NewManagementRoundTripperWithOptions(ManagementTransportOptions{
		Lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			lookupCalls.Add(1)
			return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialCalls.Add(1)
			lastDialAddr.Store(addr)
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	})
	defer tr.CloseIdleConnections()
	client := NewClient(tr, nil)

	rejectedURLs := []string{
		"http://0.0.0.0:" + port + "/v8/management/config",
		"https://0.0.0.0:" + port + "/v8/management/config",
		"http://[::]:" + port + "/v8/management/config",
		"https://[::]:" + port + "/v8/management/config",
		"http://sub.localhost:" + port + "/v8/management/config",
		"https://sub.localhost:" + port + "/v8/management/config",
		"http://localhost.:" + port + "/v8/management/config",
		"https://localhost.:" + port + "/v8/management/config",
		"http://192.168.1.10:" + port + "/v8/management/config",
		"http://10.0.0.1:" + port + "/v8/management/config",
		"http://127.0.0.1.nip.io:" + port + "/v8/management/config",
		"http://cpa.example:" + port + "/v8/management/config",
		"ftp://127.0.0.1:" + port + "/v8/management/config",
	}

	for _, rawURL := range rejectedURLs {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(rawURL, err)
		}
		req.Header.Set("Authorization", "Bearer synthetic-loopback-token")
		_, doErr := client.Do(req, domain.Management)
		wantError(t, doErr, domain.InvalidServer, domain.Local, 0)

		if req.URL.Scheme == "http" {
			_, rtErr := tr.RoundTrip(req.Clone(t.Context()))
			if !errors.Is(rtErr, ErrLoopbackViolation) {
				t.Fatalf("expected direct RoundTrip rejection for %s, got %v", rawURL, rtErr)
			}
		}
	}
	if dialCalls.Load() != 0 || lookupCalls.Load() != 0 {
		t.Fatalf("rejected URLs triggered network activity: dials=%d lookups=%d", dialCalls.Load(), lookupCalls.Load())
	}

	acceptedCases := []struct {
		url          string
		wantDialAddr string
		wantLookups  int64
	}{
		{
			url:          "http://127.0.0.1:" + port + "/v8/management/config",
			wantDialAddr: "127.0.0.1:" + port,
			wantLookups:  0,
		},
		{
			url:          "http://localhost:" + port + "/v8/management/config",
			wantDialAddr: "127.0.0.1:" + port,
			wantLookups:  1,
		},
		{
			url:          "http://[::1]:" + port + "/v8/management/config",
			wantDialAddr: "[::1]:" + port,
			wantLookups:  1,
		},
		{
			url:          "http://127.42.0.9:" + port + "/v8/management/config",
			wantDialAddr: "127.42.0.9:" + port,
			wantLookups:  1,
		},
	}

	for _, tc := range acceptedCases {
		tr.CloseIdleConnections()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
		if err != nil {
			t.Fatal(tc.url, err)
		}
		req.Header.Set("Authorization", "Bearer synthetic-loopback-token")
		resp, err := client.Do(req, domain.Management)
		if err != nil || resp.StatusCode != http.StatusOK || string(resp.Body) != `{"ok":true}` {
			t.Fatalf("expected 200 OK for %s, got resp=%+v err=%v", tc.url, resp, err)
		}
		if got, _ := lastDialAddr.Load().(string); got != tc.wantDialAddr {
			t.Fatalf("for %s dialed %q, want %q", tc.url, got, tc.wantDialAddr)
		}
		if lookupCalls.Load() != tc.wantLookups {
			t.Fatalf("for %s lookupCalls=%d, want %d", tc.url, lookupCalls.Load(), tc.wantLookups)
		}
	}
}
