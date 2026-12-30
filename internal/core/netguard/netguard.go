// Package netguard validates public web destinations before disclosure or dialing.
package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

var ErrDenied = errors.New("public web destination denied")

const ExcludedLookupTimeout = 1500 * time.Millisecond

// ExcludedNode identifies a managed CPA endpoint whose hostname, live DNS IPs,
// and last-known CachedIPs must never be dialed by public web fetchers.
type ExcludedNode struct {
	Hostname  string
	CachedIPs []netip.Addr
}

// Prefixes not excluded by IsGlobalUnicast/IsPrivate. Deny transition and
// translation ranges as well: embedded IPv4 must not gain a second identity.
var special = func() []netip.Prefix {
	var r []netip.Prefix
	for _, s := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 240.0.0.0/4 2001::/23 2001:db8::/32 2002::/16 3fff::/20") {
		r = append(r, netip.MustParsePrefix(s))
	}
	return r
}()
var globalV6 = netip.MustParsePrefix("2000::/3")

func IsPublicIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !globalV6.Contains(ip) {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

type Guard struct {
	Excluded      []string // CPA endpoint hostnames, not URLs
	ExcludedNodes []ExcludedNode
	Lookup        func(context.Context, string, string) ([]netip.Addr, error)
	Dial          func(context.Context, string, string) (net.Conn, error)
	state         *atomic.Pointer[[]ExcludedNode]
}

func NewGuard(nodes ...ExcludedNode) *Guard {
	ptr := new(atomic.Pointer[[]ExcludedNode])
	cloned := cloneExcludedNodes(nodes)
	ptr.Store(&cloned)
	return &Guard{state: ptr}
}

func cloneExcludedNodes(nodes []ExcludedNode) []ExcludedNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]ExcludedNode, len(nodes))
	for i, n := range nodes {
		out[i] = ExcludedNode{
			Hostname:  n.Hostname,
			CachedIPs: slices.Clone(n.CachedIPs),
		}
	}
	return out
}

// SetExcludedNodes atomically replaces the guard's managed node exclusion list.
func (g *Guard) SetExcludedNodes(nodes []ExcludedNode) {
	cloned := cloneExcludedNodes(nodes)
	if g.state == nil {
		ptr := new(atomic.Pointer[[]ExcludedNode])
		ptr.Store(&cloned)
		g.state = ptr
		g.ExcludedNodes = nil
		g.Excluded = nil
		return
	}
	g.state.Store(&cloned)
}

// SetExcludedHosts updates excluded hostnames without cached IPs.
func (g *Guard) SetExcludedHosts(hosts []string) {
	nodes := make([]ExcludedNode, 0, len(hosts))
	for _, h := range hosts {
		nodes = append(nodes, ExcludedNode{Hostname: h})
	}
	g.SetExcludedNodes(nodes)
}

func normalizeHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return strings.TrimSuffix(h, ".")
}

func (g Guard) addresses(ctx context.Context, h string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(h); err == nil {
		return []netip.Addr{ip}, nil
	}
	lookup := g.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	return lookup(ctx, "ip", h)
}

func validHost(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return IsPublicIP(ip)
	}
	if !strings.Contains(h, ".") || len(h) > 253 {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	for _, s := range []string{".localhost", ".local", ".internal", ".invalid", ".onion"} {
		if strings.HasSuffix(h, s) {
			return false
		}
	}
	return true
}

func (g Guard) snapshotExcludedNodes() ([]ExcludedNode, error) {
	var base []ExcludedNode
	if g.state != nil {
		if p := g.state.Load(); p != nil {
			base = *p
		}
	} else {
		base = g.ExcludedNodes
	}
	out := make([]ExcludedNode, 0, len(base)+len(g.Excluded))
	for _, n := range base {
		nh := normalizeHost(n.Hostname)
		if nh == "" && len(n.CachedIPs) == 0 {
			return nil, ErrDenied
		}
		out = append(out, ExcludedNode{Hostname: nh, CachedIPs: n.CachedIPs})
	}
	for _, raw := range g.Excluded {
		nh := normalizeHost(raw)
		if nh == "" {
			return nil, ErrDenied
		}
		out = append(out, ExcludedNode{Hostname: nh})
	}
	return out, nil
}

func (g Guard) allowed(ctx context.Context, host string) ([]netip.Addr, error) {
	if ctx.Err() != nil {
		return nil, ErrDenied
	}
	h := normalizeHost(host)
	if !validHost(h) {
		return nil, ErrDenied
	}
	nodes, err := g.snapshotExcludedNodes()
	if err != nil {
		return nil, err
	}

	// 1. Exact normalized hostname match -> immediate ErrDenied without DNS.
	for _, n := range nodes {
		if n.Hostname != "" && n.Hostname == h {
			return nil, ErrDenied
		}
	}

	// 2. Seed blocked IP set with all CachedIPs (unmapped) and any IP-literal node hostnames.
	blocked := make(map[netip.Addr]bool)
	for _, n := range nodes {
		for _, ip := range n.CachedIPs {
			if ip.IsValid() {
				blocked[ip.Unmap()] = true
			}
		}
		if n.Hostname != "" {
			if ip, err := netip.ParseAddr(n.Hostname); err == nil {
				blocked[ip.Unmap()] = true
			}
		}
	}

	// 3. With a 1.5s sub-context timeout, attempt live DNS refresh of each non-IP
	// ExcludedNode.Hostname. If a node is offline (NXDOMAIN/timeout/DNS error),
	// skip its live refresh and never fail the public request.
	seenHosts := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.Hostname == "" || seenHosts[n.Hostname] {
			continue
		}
		seenHosts[n.Hostname] = true
		if _, ipErr := netip.ParseAddr(n.Hostname); ipErr == nil {
			continue
		}
		subCtx, cancel := context.WithTimeout(ctx, ExcludedLookupTimeout)
		ips, lookupErr := g.addresses(subCtx, n.Hostname)
		cancel()
		if ctx.Err() != nil {
			return nil, ErrDenied
		}
		if lookupErr != nil || len(ips) == 0 {
			continue
		}
		for _, ip := range ips {
			if ip.IsValid() {
				blocked[ip.Unmap()] = true
			}
		}
	}

	// 4. Mandatory live DNS resolution on target host; Fail-Closed on error,
	// empty result, any non-public-unicast IP, or any match in blocked.
	ips, e := g.addresses(ctx, h)
	if e != nil || len(ips) == 0 {
		return nil, ErrDenied
	}
	for _, ip := range ips {
		if !IsPublicIP(ip) || blocked[ip.Unmap()] {
			return nil, ErrDenied
		}
	}
	return ips, nil
}

func (g Guard) Validate(ctx context.Context, u *url.URL, httpsOnly bool) error {
	if u == nil || (u.Scheme != "https" && (httpsOnly || u.Scheme != "http")) || u.User != nil || u.Opaque != "" || u.Hostname() == "" {
		return ErrDenied
	}
	_, err := g.allowed(ctx, u.Hostname())
	return err
}

// DialContext revalidates all addresses on this connection, then dials a
// numeric address. The HTTP transport retains the original host for TLS.
func (g Guard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	h, p, e := net.SplitHostPort(address)
	if e != nil {
		return nil, ErrDenied
	}
	ips, e := g.allowed(ctx, h)
	if e != nil {
		return nil, e
	}
	dial := g.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return dial(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), p))
}
