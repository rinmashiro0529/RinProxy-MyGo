package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

const MaxResponseBytes = 4 << 20
const RequestTimeout = 75 * time.Second

type Client struct {
	wire  http.RoundTripper
	clock ports.Clock
}

var _ ports.HTTPDoer = (*Client)(nil)

// A single RoundTrip never processes redirects, cookies or authentication challenges.
func NewClient(wire http.RoundTripper, clock ports.Clock) *Client {
	if wire == nil {
		wire = http.DefaultTransport
	}
	if clock == nil {
		clock = ports.SystemClock{}
	}
	return &Client{wire, clock}
}
func failure(k domain.ErrorKind, l domain.Layer, status int) *domain.CPAError {
	return &domain.CPAError{Kind: k, Layer: l, StatusCode: status}
}
func ioFailure(e error, l domain.Layer) error {
	var n net.Error
	switch {
	case errors.Is(e, ErrLoopbackViolation):
		return failure(domain.InvalidServer, domain.Local, 0)
	case errors.Is(e, context.Canceled):
		return failure(domain.Cancelled, l, 0)
	case errors.Is(e, context.DeadlineExceeded), errors.As(e, &n) && n.Timeout():
		return failure(domain.Timeout, l, 0)
	default:
		return failure(domain.Network, l, 0)
	}
}
func httpFailure(status int, h http.Header, l domain.Layer, now time.Time) error {
	var kind domain.ErrorKind
	switch {
	case status < 100 || status > 599:
		return failure(domain.InvalidResponse, l, 0)
	case status >= 200 && status < 300:
		return nil
	case status >= 300 && status < 400:
		kind = domain.RedirectRefused
	case status == 429:
		kind = domain.RateLimited
	case l == domain.CAPResource:
		kind = domain.ResourceRejected
	case status == 401:
		kind = domain.ManagementUnauthorized
	case status == 403:
		kind = domain.ManagementForbidden
	case status == 404 || status == 501:
		kind = domain.EndpointUnavailable
	default:
		kind = domain.RequestRejected
	}
	err := failure(kind, l, status)
	for _, s := range h.Values("Retry-After") {
		if t := ParseRetryAfter(s, now); t != nil {
			err.RetryAt = t
			break
		}
	}
	if kind == domain.RateLimited && (err.RetryAt == nil || l == domain.CAPResource && !err.RetryAt.After(now)) {
		t := now.Add(time.Minute)
		err.RetryAt = &t
	}
	return err
}

// Do consumes and closes the response (including on cancellation). An anonymous
// CAP request cannot accidentally inherit Authorization or Cookie from its caller.
func (c *Client) Do(req *http.Request, layer domain.Layer) (ports.HTTPResponse, error) {
	return c.read(req, layer, MaxResponseBytes, false)
}

// ReadManagement also permits a bounded prefix for structured log diagnostics.
// Prefix mode returns at most limit+1 bytes: the sentinel byte indicates truncation.
func (c *Client) ReadManagement(req *http.Request, limit int, prefix bool) (ports.HTTPResponse, error) {
	if limit <= 0 || limit > MaxResponseBytes {
		return ports.HTTPResponse{}, failure(domain.RequestRejected, domain.Local, 0)
	}
	return c.read(req, domain.Management, limit, prefix)
}

func (c *Client) read(req *http.Request, layer domain.Layer, limit int, prefix bool) (ports.HTTPResponse, error) {
	var zero ports.HTTPResponse
	if req == nil || !allowedTransportURL(req.URL) || (layer != domain.Management && layer != domain.CAPResource) {
		return zero, failure(domain.InvalidServer, domain.Local, 0)
	}
	baseCtx := req.Context()
	if req.URL.Scheme == "http" {
		baseCtx = WithPlaintextLoopbackOnly(baseCtx)
	}
	ctx, cancel := context.WithTimeout(baseCtx, RequestTimeout)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return zero, ioFailure(e, layer)
	}
	req = req.Clone(ctx)
	for name := range req.Header {
		if strings.EqualFold(name, "Cookie") || layer == domain.CAPResource && strings.EqualFold(name, "Authorization") {
			delete(req.Header, name)
		}
	}
	resp, e := c.wire.RoundTrip(req)
	if e != nil {
		if ctx.Err() != nil {
			e = ctx.Err()
		}
		return zero, ioFailure(e, layer)
	}
	if resp == nil || resp.Body == nil {
		return zero, failure(domain.InvalidResponse, layer, 0)
	}
	var once sync.Once
	closeBody := func() { once.Do(func() { _ = resp.Body.Close() }) }
	stop := context.AfterFunc(ctx, closeBody)
	defer func() { stop(); closeBody() }()
	if e := httpFailure(resp.StatusCode, resp.Header, layer, c.clock.NowUTC()); e != nil {
		return zero, e
	}
	if e := ctx.Err(); e != nil {
		return zero, ioFailure(e, layer)
	}
	if !prefix && resp.ContentLength > int64(limit) {
		return zero, failure(domain.ResponseTooLarge, layer, resp.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if ctx.Err() != nil {
		return zero, ioFailure(ctx.Err(), layer)
	}
	if !prefix && len(body) > limit {
		return zero, failure(domain.ResponseTooLarge, layer, resp.StatusCode)
	}
	if e != nil {
		return zero, ioFailure(e, layer)
	}
	return ports.HTTPResponse{StatusCode: resp.StatusCode, Header: resp.Header.Clone(), Body: body}, nil
}
