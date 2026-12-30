package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type countBody struct{ left, read, closed int }

func (b *countBody) Read(p []byte) (int, error) {
	n := min(b.left, len(p))
	if n == 0 {
		return 0, io.EOF
	}
	b.read += n
	b.left -= n
	return n, nil
}
func (b *countBody) Close() error { b.closed++; return nil }
func request(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()
	r, e := http.NewRequestWithContext(ctx, "GET", "https://example.invalid/path", nil)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func TestBoundedRead(t *testing.T) {
	for _, tc := range []struct {
		name           string
		length         int64
		size, wantRead int
		ok             bool
	}{{"declared", MaxResponseBytes + 1, 1, 0, false}, {"unknown", -1, MaxResponseBytes + 1000, MaxResponseBytes + 1, false}, {"underdeclared", 1, MaxResponseBytes + 100, MaxResponseBytes + 1, false}, {"at-limit", MaxResponseBytes, MaxResponseBytes, MaxResponseBytes, true}} {
		t.Run(tc.name, func(t *testing.T) {
			b := &countBody{left: tc.size}
			c := NewClient(trip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, ContentLength: tc.length, Body: b}, nil
			}), nil)
			resp, e := c.Do(request(t, t.Context()), domain.Management)
			if tc.ok {
				if e != nil || len(resp.Body) != tc.size {
					t.Fatal(e)
				}
			} else {
				wantError(t, e, domain.ResponseTooLarge, domain.Management, 200)
			}
			if b.closed != 1 || b.read != tc.wantRead {
				t.Fatal(b)
			}
		})
	}
}
func TestSingleHopAndNoCookies(t *testing.T) {
	for _, status := range []int{300, 302, 304, 307, 399} {
		for _, layer := range []domain.Layer{domain.Management, domain.CAPResource} {
			r := request(t, t.Context())
			r.Header.Set("Authorization", "Bearer synthetic")
			r.Header.Set("Cookie", "dummy=1")
			r.Header["cOoKiE"] = []string{"dummy=2"}
			if layer == domain.CAPResource {
				r.Header["authorization"] = []string{"synthetic"}
			}
			calls := 0
			c := NewClient(trip(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Header["cOoKiE"] != nil || req.Header["authorization"] != nil {
					t.Fatal("noncanonical header survived")
				}
				if req.URL.Host != "example.invalid" || req.Header.Get("Cookie") != "" || (req.Header.Get("Authorization") == "") != (layer == domain.CAPResource) {
					t.Fatal("unexpected destination or header")
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://other.invalid"}, "Set-Cookie": {"new=1"}}, Body: http.NoBody}, nil
			}), nil)
			_, e := c.Do(r, layer)
			wantError(t, e, domain.RedirectRefused, layer, status)
			if calls != 1 {
				t.Fatal(calls)
			}
		}
	}
}
func TestHTTPStatusMapping(t *testing.T) {
	now := time.Now()
	for status, k := range map[int]domain.ErrorKind{401: domain.ManagementUnauthorized, 403: domain.ManagementForbidden, 404: domain.EndpointUnavailable, 501: domain.EndpointUnavailable, 429: domain.RateLimited, 500: domain.RequestRejected} {
		ce := wantError(t, httpFailure(status, nil, domain.Management, now), k, domain.Management, status)
		if status == 429 && (ce.RetryAt == nil || !ce.RetryAt.Equal(now.Add(time.Minute))) {
			t.Fatal("missing fallback")
		}
	}
	wantError(t, httpFailure(403, nil, domain.CAPResource, now), domain.ResourceRejected, domain.CAPResource, 403)
}

type blockingBody struct {
	*io.PipeReader
	closes atomic.Int32
}

func (b *blockingBody) Close() error { b.closes.Add(1); return b.PipeReader.Close() }
func TestCancelOrTimeoutClosesOnce(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		t.Run(strconv.FormatBool(cancelled), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reader, w := io.Pipe()
				defer w.Close()
				body := &blockingBody{PipeReader: reader}
				c := NewClient(trip(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, ContentLength: -1, Body: body}, nil
				}), nil)
				done := make(chan error, 1)
				r := request(t, ctx)
				go func() { _, e := c.Do(r, domain.Management); done <- e }()
				synctest.Wait()
				kind := domain.Timeout
				if cancelled {
					kind = domain.Cancelled
					cancel()
				} else {
					time.Sleep(RequestTimeout)
				}
				wantError(t, <-done, kind, domain.Management, 0)
				if body.closes.Load() != 1 {
					t.Fatal("duplicate close")
				}
			})
		})
	}
}

// cancelAtLimit models a read delivering byte limit+1 as cancellation wins.
type cancelAtLimit struct {
	countBody
	cancel context.CancelFunc
}

func (b *cancelAtLimit) Read(p []byte) (int, error) {
	n, e := b.countBody.Read(p)
	if b.read > MaxResponseBytes {
		b.cancel()
	}
	return n, e
}
func TestCancelAtSizeLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &cancelAtLimit{countBody: countBody{left: MaxResponseBytes + 8}, cancel: cancel}
	c := NewClient(trip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: b, ContentLength: 1}, nil
	}), nil)
	r, e := c.Do(request(t, ctx), domain.Management)
	wantError(t, e, domain.Cancelled, domain.Management, 0)
	if r.Body != nil || b.closed != 1 || b.read != MaxResponseBytes+1 {
		t.Fatal("invalid cancellation completion")
	}
}

func TestErrorsSanitized(t *testing.T) {
	c := NewClient(trip(func(*http.Request) (*http.Response, error) { return nil, errors.New("private upstream body") }), nil)
	_, e := c.Do(request(t, t.Context()), domain.Management)
	wantError(t, e, domain.Network, domain.Management, 0)
	if strings.Contains(e.Error(), "private") {
		t.Fatal("raw error")
	}
}
