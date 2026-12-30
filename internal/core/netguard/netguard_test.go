package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPublicAddresses(t *testing.T) {
	for _, s := range strings.Fields("0.0.0.1 10.0.0.1 100.64.0.1 127.0.0.1 169.254.0.1 172.16.0.1 172.31.255.254 192.168.1.1 192.0.0.1 192.0.2.1 192.88.99.1 198.18.0.1 198.51.100.1 203.0.113.1 224.0.0.1 240.0.0.1 :: ::1 ::ffff:127.0.0.1 ::ffff:10.0.0.1 ::ffff:192.168.1.1 fc00::1 fd12:3456::1 fe80::1 ff02::1 64:ff9b::1 2001::1 2001:db8::1 2002::1 3fff::1") {
		if IsPublicIP(netip.MustParseAddr(s)) {
			t.Error(s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "9.9.9.9", "2606:4700:4700::1111"} {
		if !IsPublicIP(netip.MustParseAddr(s)) {
			t.Error(s)
		}
	}
}

func TestNameAndExclusions(t *testing.T) {
	ctx := t.Context()
	public := netip.MustParseAddr("1.1.1.1")
	cpa := netip.MustParseAddr("8.8.8.8")
	g := Guard{Excluded: []string{"cpa.example"}, Lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "cpa.example":
			return []netip.Addr{cpa}, nil
		case "good.example":
			return []netip.Addr{public}, nil
		case "alias.example":
			return []netip.Addr{public, cpa}, nil
		case "mixed.example":
			return []netip.Addr{public, netip.MustParseAddr("::1")}, nil
		}
		t.Fatalf("unexpected DNS for %s", host)
		return nil, nil
	}}
	for _, name := range strings.Fields("a.localhost a.local a.internal a.invalid a.onion -a.example a..b a_.example cpa.example alias.example mixed.example") {
		if err := g.Validate(ctx, &url.URL{Scheme: "https", Host: name}, true); !errors.Is(err, ErrDenied) {
			t.Error(name, err)
		}
	}
	if err := g.Validate(ctx, &url.URL{Scheme: "https", Host: "good.example"}, true); err != nil {
		t.Fatal(err)
	}
	called := false
	g.Dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		called = true
		if addr != "1.1.1.1:443" {
			t.Error(addr)
		}
		return nil, nil
	}
	_, _ = g.DialContext(ctx, "tcp", "good.example:443")
	if !called {
		t.Fatal("no dial")
	}
	g.Lookup = func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("unresolved") }
	// Unresolvable target host must Fail-Closed, while an offline excluded node must not fail a public IP target.
	if e := g.Validate(ctx, &url.URL{Scheme: "https", Host: "unresolved.example"}, true); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
	if e := g.Validate(ctx, &url.URL{Scheme: "https", Host: "1.1.1.1"}, true); e != nil {
		t.Fatalf("offline excluded host wrongly failed public IP target: %v", e)
	}
}

func TestT13b_OfflineNodeToleranceAndCachedIPsAntiRebinding(t *testing.T) {
	nodeALive := netip.MustParseAddr("8.8.8.8")
	nodeACached := netip.MustParseAddr("8.8.4.4")
	nodeBCachedV4 := netip.MustParseAddr("9.9.9.9")
	nodeBCachedV6 := netip.MustParseAddr("2606:4700:4700::1111")
	publicTarget := netip.MustParseAddr("1.1.1.1")

	var lookupCount atomic.Int64
	g := NewGuard()
	g.SetExcludedNodes([]ExcludedNode{
		{
			Hostname:  "node-a.cpa.example",
			CachedIPs: []netip.Addr{nodeACached},
		},
		{
			Hostname:  "NODE-B.CPA.EXAMPLE.",
			CachedIPs: []netip.Addr{nodeBCachedV4, nodeBCachedV6},
		},
	})

	g.Lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		lookupCount.Add(1)
		switch host {
		case "node-a.cpa.example":
			return []netip.Addr{nodeALive}, nil
		case "node-b.cpa.example":
			return nil, errors.New("NXDOMAIN: node-b offline")
		case "public.search.example":
			return []netip.Addr{publicTarget}, nil
		case "rebind-b-v4.attacker.example":
			return []netip.Addr{nodeBCachedV4}, nil
		case "rebind-b-mapped.attacker.example":
			return []netip.Addr{netip.MustParseAddr("::ffff:9.9.9.9")}, nil
		case "rebind-b-v6.attacker.example":
			return []netip.Addr{nodeBCachedV6}, nil
		case "rebind-b-mixed.attacker.example":
			return []netip.Addr{publicTarget, nodeBCachedV4}, nil
		case "rebind-a-live.attacker.example":
			return []netip.Addr{nodeALive}, nil
		case "rebind-a-cached.attacker.example":
			return []netip.Addr{nodeACached}, nil
		case "empty.attacker.example":
			return nil, nil
		case "nxdomain.attacker.example":
			return nil, errors.New("NXDOMAIN")
		case "rebind-loopback.attacker.example":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case "rebind-rfc1918-10.attacker.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.42")}, nil
		case "rebind-rfc1918-172.attacker.example":
			return []netip.Addr{netip.MustParseAddr("172.20.0.5")}, nil
		case "rebind-rfc1918-192.attacker.example":
			return []netip.Addr{netip.MustParseAddr("192.168.1.99")}, nil
		case "rebind-cgnat.attacker.example":
			return []netip.Addr{netip.MustParseAddr("100.64.10.20")}, nil
		case "rebind-linklocal.attacker.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "rebind-v6-loopback.attacker.example":
			return []netip.Addr{netip.MustParseAddr("::1")}, nil
		case "rebind-v6-ula.attacker.example":
			return []netip.Addr{netip.MustParseAddr("fd00::1")}, nil
		case "rebind-v6-ll.attacker.example":
			return []netip.Addr{netip.MustParseAddr("fe80::1")}, nil
		default:
			t.Fatalf("unexpected lookup for %q", host)
			return nil, nil
		}
	}

	// 1. Exact hostname match against online Node A or offline Node B -> immediate ErrDenied with 0 DNS calls.
	for _, exact := range []string{"node-a.cpa.example", "node-b.cpa.example", "NODE-B.CPA.EXAMPLE"} {
		before := lookupCount.Load()
		err := g.Validate(t.Context(), &url.URL{Scheme: "https", Host: exact}, true)
		if !errors.Is(err, ErrDenied) || lookupCount.Load() != before {
			t.Fatalf("exact match %q should fail without DNS: err=%v lookups=%d", exact, err, lookupCount.Load()-before)
		}
	}

	// 2. Node A online + Node B offline (NXDOMAIN) -> normal public web search passes 100% and dials verified IP.
	if err := g.Validate(t.Context(), &url.URL{Scheme: "https", Host: "public.search.example"}, true); err != nil {
		t.Fatalf("offline Node B caused collateral failure for public target: %v", err)
	}
	var dialedAddr string
	g.Dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		dialedAddr = addr
		return nil, nil
	}
	if _, err := g.DialContext(t.Context(), "tcp", "public.search.example:443"); err != nil || dialedAddr != "1.1.1.1:443" {
		t.Fatalf("expected pinned dial to 1.1.1.1:443, got addr=%q err=%v", dialedAddr, err)
	}

	// 3. Rebinding to offline Node B's CachedIPs, Node A's live/cached IPs, private CIDRs, or failed target DNS -> 100% ErrDenied & 0 dials.
	g.Dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		t.Fatalf("unexpected dial to %s on denied target", addr)
		return nil, ErrDenied
	}
	deniedTargets := []string{
		"rebind-b-v4.attacker.example",
		"rebind-b-mapped.attacker.example",
		"rebind-b-v6.attacker.example",
		"rebind-b-mixed.attacker.example",
		"rebind-a-live.attacker.example",
		"rebind-a-cached.attacker.example",
		"empty.attacker.example",
		"nxdomain.attacker.example",
		"rebind-loopback.attacker.example",
		"rebind-rfc1918-10.attacker.example",
		"rebind-rfc1918-172.attacker.example",
		"rebind-rfc1918-192.attacker.example",
		"rebind-cgnat.attacker.example",
		"rebind-linklocal.attacker.example",
		"rebind-v6-loopback.attacker.example",
		"rebind-v6-ula.attacker.example",
		"rebind-v6-ll.attacker.example",
		"9.9.9.9",
		"[2606:4700:4700::1111]",
	}
	for _, host := range deniedTargets {
		if err := g.Validate(t.Context(), &url.URL{Scheme: "https", Host: host}, true); !errors.Is(err, ErrDenied) {
			t.Fatalf("expected ErrDenied for %s, got %v", host, err)
		}
		if _, err := g.DialContext(t.Context(), "tcp", net.JoinHostPort(strings.Trim(host, "[]"), "443")); !errors.Is(err, ErrDenied) {
			t.Fatalf("expected DialContext ErrDenied for %s, got %v", host, err)
		}
	}
}

func TestT13b_ExcludedNodeLookupSubContextTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cached := netip.MustParseAddr("9.9.9.9")
		g := NewGuard(ExcludedNode{
			Hostname:  "hanging-node.cpa.example",
			CachedIPs: []netip.Addr{cached},
		})
		g.Lookup = func(ctx context.Context, _, host string) ([]netip.Addr, error) {
			if host == "hanging-node.cpa.example" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if host == "public.example" {
				return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
			}
			if host == "rebind-hanging.example" {
				return []netip.Addr{cached}, nil
			}
			return nil, errors.New("unexpected")
		}

		start := time.Now()
		if err := g.Validate(t.Context(), &url.URL{Scheme: "https", Host: "public.example"}, true); err != nil {
			t.Fatalf("hanging excluded node DNS failed public target: %v", err)
		}
		if elapsed := time.Since(start); elapsed != ExcludedLookupTimeout {
			t.Fatalf("expected 1.5s sub-context timeout, elapsed=%v", elapsed)
		}
		if err := g.Validate(t.Context(), &url.URL{Scheme: "https", Host: "rebind-hanging.example"}, true); !errors.Is(err, ErrDenied) {
			t.Fatalf("expected CachedIPs block after timeout, got %v", err)
		}
	})
}

func TestSetExcludedNodesAndHostsConcurrency(t *testing.T) {
	g := NewGuard()
	g.Lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "node.cpa.example" {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				g.SetExcludedNodes([]ExcludedNode{{Hostname: "node.cpa.example", CachedIPs: []netip.Addr{netip.MustParseAddr("9.9.9.9")}}})
				g.SetExcludedHosts([]string{"node.cpa.example"})
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if err := g.Validate(t.Context(), &url.URL{Scheme: "https", Host: "good.example"}, true); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
