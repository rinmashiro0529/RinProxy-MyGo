package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

var ErrLoopbackViolation = errors.New("loopback trust-zone violation")

type LookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)
type DialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type ManagementTransportOptions struct {
	Lookup LookupNetIPFunc
	Dial   DialContextFunc
}

type plaintextDialKey struct{}

// WithPlaintextLoopbackOnly marks ctx so DialContext enforces strict loopback
// verification even when invoked outside http.Transport's scheme dispatcher.
func WithPlaintextLoopbackOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, plaintextDialKey{}, true)
}

func isPlaintextLoopbackOnly(ctx context.Context) bool {
	v, _ := ctx.Value(plaintextDialKey{}).(bool)
	return v
}

func allowedTransportURL(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "%") {
		return false
	}
	lower := strings.ToLower(host)
	if strings.HasSuffix(lower, ".") || strings.HasSuffix(lower, ".localhost") {
		return false
	}
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || !strings.HasPrefix(u.Host, "[") || ip.Zone() != "" || ip.Unmap().IsUnspecified() {
			return false
		}
	} else if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.Unmap().IsUnspecified() {
			return false
		}
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return domain.IsLoopbackHost(host)
	default:
		return false
	}
}

// NewManagementDialContext enforces the anti-hosts-hijacking gate before any TCP SYN.
func NewManagementDialContext(lookup LookupNetIPFunc, dial DialContextFunc) DialContextFunc {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" || port == "" || strings.Contains(host, "%") {
			return nil, ErrLoopbackViolation
		}
		lower := strings.ToLower(host)
		if strings.HasSuffix(lower, ".") || strings.HasSuffix(lower, ".localhost") {
			return nil, ErrLoopbackViolation
		}
		parsedIP, ipErr := netip.ParseAddr(host)
		if ipErr == nil && (parsedIP.Zone() != "" || parsedIP.Unmap().IsUnspecified()) {
			return nil, ErrLoopbackViolation
		}

		if isPlaintextLoopbackOnly(ctx) || strings.EqualFold(host, "localhost") {
			if ipErr == nil {
				if parsedIP.Zone() != "" || !parsedIP.Unmap().IsLoopback() {
					return nil, ErrLoopbackViolation
				}
				return dial(ctx, network, net.JoinHostPort(parsedIP.Unmap().String(), port))
			}
			if !strings.EqualFold(host, "localhost") {
				return nil, ErrLoopbackViolation
			}
			ips, err := lookup(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, ErrLoopbackViolation
			}
			for _, ip := range ips {
				if !ip.IsValid() || ip.Zone() != "" || !ip.Unmap().IsLoopback() {
					return nil, ErrLoopbackViolation
				}
			}
			return dial(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
		}

		return dial(ctx, network, addr)
	}
}

type plaintextLoopbackGate struct{}

func (plaintextLoopbackGate) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || !allowedTransportURL(req.URL) || req.URL.Scheme != "http" {
		if req != nil && req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrLoopbackViolation
	}
	return nil, http.ErrSkipAltProtocol
}

// NewManagementRoundTripper uses the system trust store and the request hostname.
// No proxy lookup, mutable global transport, cookie jar or redirect handler.
func NewManagementRoundTripper() *http.Transport {
	return NewManagementRoundTripperWithOptions(ManagementTransportOptions{})
}

func NewManagementRoundTripperWithOptions(opts ManagementTransportOptions) *http.Transport {
	tr := &http.Transport{
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext:            NewManagementDialContext(opts.Lookup, opts.Dial),
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		IdleConnTimeout:        90 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns:           8,
		DisableCompression:     true,
		ForceAttemptHTTP2:      true,
	}
	tr.RegisterProtocol("http", plaintextLoopbackGate{})
	return tr
}
