package cap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
}

type clock struct {
	ports.SystemClock
	now time.Time
}

func (c *clock) NowUTC() time.Time { return c.now }
func clientFor(tr roundTrip) (*Client, *transport.ManagementCoordinator, *clock, Query) {
	s, _ := domain.NewCPAServer("https://cap.invalid/proxy")
	key, _ := domain.NewManagementKey("fixture-only")
	clock := &clock{now: time.Date(2026, 3, 31, 14, 25, 59, 0, time.UTC)}
	coord := transport.NewManagementCoordinator(clock)
	w, _ := NewWindow("1800", clock.now)
	return NewClient(s, key, transport.NewClient(tr, clock), coord, WithV8Verified(true)), coord, clock, Query{Window: w, AccessMode: Anonymous, Limit: 500}
}

func unverifiedClientFor(tr roundTrip) (*Client, *transport.ManagementCoordinator, *clock, Query) {
	s, _ := domain.NewCPAServer("https://cap.invalid/proxy")
	key, _ := domain.NewManagementKey("fixture-only")
	clock := &clock{now: time.Date(2026, 3, 31, 14, 25, 59, 0, time.UTC)}
	coord := transport.NewManagementCoordinator(clock)
	w, _ := NewWindow("1800", clock.now)
	return NewClient(s, key, transport.NewClient(tr, clock), coord), coord, clock, Query{Window: w, AccessMode: Anonymous, Limit: 500}
}
func TestRoutesModesAndLocalRejection(t *testing.T) {
	for _, mode := range []string{Anonymous, ManagementKey} {
		for _, resource := range []Resource{Stats, Initial, Trends, Costs, Groups, Requests} {
			calls := 0
			c, _, _, q := clientFor(func(r *http.Request) (*http.Response, error) {
				calls++
				want := "/proxy/v0/resource/plugins/cap-token-usage-tracker/" + map[Resource]string{Initial: "stats/initial", Trends: "stats/trends", Costs: "costs", Groups: "stats/groups", Requests: "requests"}[resource]
				if resource == Stats {
					want = "/proxy/v0/management/plugins/cap-token-usage-tracker/stats"
				}
				params := r.URL.Query()
				if r.Method != "GET" || r.Body != nil || r.URL.Path != want || params.Get("range") != "custom" || params.Get("start") != "2026-03-31T13:55:00Z" || params.Get("end") != "2026-03-31T14:25:00Z" {
					t.Fatal(r.URL)
				}
				if resource == Groups || resource == Requests {
					if params.Get("limit") != "500" || params.Get("offset") != "0" {
						t.Fatal(params)
					}
				} else if len(params) != 3 {
					t.Fatal(params)
				}
				if mode == ManagementKey || resource == Stats {
					if r.Header.Get("Authorization") != "Bearer fixture-only" {
						t.Fatal("missing auth")
					}
				} else if len(r.Header.Values("Authorization")) != 0 {
					t.Fatal("anonymous escalated")
				}
				return response(200, validBodies[resource]), nil
			})
			q.AccessMode = mode
			if _, _, e := c.Fetch(t.Context(), resource, q); e != nil || calls != 1 {
				t.Fatal(mode, resource, e, calls)
			}
			for _, n := range []uint64{0, 501} {
				q.Limit = n
				if _, _, e := c.Fetch(t.Context(), Groups, q); e == nil || calls != 1 {
					t.Fatal("invalid page sent")
				}
			}
		}
	}
}
func TestScopedFailures(t *testing.T) {
	for _, status := range []int{401, 403, 404, 429} {
		for _, retry := range []string{"", "Sat, 01 Jan 2000 00:00:00 GMT"} {
			calls := 0
			c, coord, clk, q := clientFor(func(r *http.Request) (*http.Response, error) {
				calls++
				res := response(status, "not projected")
				if retry != "" {
					res.Header.Set("Retry-After", retry)
				}
				return res, nil
			})
			_, _, err := c.Fetch(t.Context(), Initial, q)
			if err == nil || calls != 1 || coord.Check(transport.Scope{}) != nil {
				t.Fatal(status, err, calls)
			}
			var ce *domain.CPAError
			switch status {
			case 404:
				if !errors.Is(err, ErrPluginUnavailable) {
					t.Fatal(err)
				}
			case 401, 403:
				if !errors.As(err, &ce) || ce.Kind != domain.ResourceRejected || ce.Layer != domain.CAPResource {
					t.Fatal(err)
				}
			case 429:
				if !errors.As(err, &ce) || ce.RetryAt == nil || !ce.RetryAt.Equal(clk.now.Add(time.Minute)) {
					t.Fatal(err)
				}
				if _, _, e := c.Fetch(t.Context(), Costs, q); e == nil || calls != 1 {
					t.Fatal("cross-resource cooldown bypassed")
				}
				clk.now = clk.now.Add(time.Minute)
				_, _, _ = c.Fetch(t.Context(), Groups, q)
				if calls != 2 {
					t.Fatal("cooldown did not expire")
				}
			}
		}
	}
}
func TestSharedAdmissionAndManagementCircuit(t *testing.T) {
	var calls atomic.Int32
	c, coord, _, q := clientFor(func(r *http.Request) (*http.Response, error) { calls.Add(1); return response(401, ""), nil })
	entered := make(chan struct{}, transport.BulkLanePermits)
	release := make(chan struct{}, transport.BulkLanePermits)
	defer close(release)
	for range transport.BulkLanePermits {
		go func() {
			_ = coord.WithLanePermit(t.Context(), transport.LaneBulk, c.anonymous, "", func() error { entered <- struct{}{}; <-release; return nil })
		}()
	}
	for range transport.BulkLanePermits {
		<-entered
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	_, _, err := c.Fetch(ctx, Initial, q)
	if err == nil || calls.Load() != 0 {
		t.Fatal("bulk CAP request did not queue behind bulk lane limit", err)
	}
	release <- struct{}{}
	if _, _, err = c.Fetch(t.Context(), Stats, q); err == nil || calls.Load() != 1 {
		t.Fatal(err)
	}
	if _, _, err = c.Fetch(t.Context(), Initial, q); err == nil || calls.Load() != 1 || coord.Check(transport.Scope{}) == nil {
		t.Fatal("management circuit bypassed")
	}
}

func TestKeyedResourceSharesManagementBlock(t *testing.T) {
	for _, status := range []int{401, 403, 429} {
		calls := 0
		c, coord, clk, q := clientFor(func(*http.Request) (*http.Response, error) { calls++; return response(status, ""), nil })
		q.AccessMode = ManagementKey
		if _, _, e := c.Fetch(t.Context(), Costs, q); e == nil || coord.Check(transport.Scope{}) == nil {
			t.Fatal(status, e)
		}
		q.AccessMode = Anonymous
		if _, _, e := c.Fetch(t.Context(), Initial, q); e == nil || calls != 1 {
			t.Fatal("management block bypassed", status, calls)
		}
		clk.now = clk.now.Add(4 * time.Second)
		if coord.Check(transport.Scope{}) == nil {
			t.Fatal("block expired prematurely", status)
		}
		clk.now = clk.now.Add(time.Hour)
		if status == 429 {
			if coord.Check(transport.Scope{}) != nil {
				t.Fatal("rate-limit cooldown did not expire", status)
			}
		} else if coord.AuthState() != transport.AuthHalfOpen {
			t.Fatalf("auth circuit did not enter Half-Open after backoff: status=%d state=%v", status, coord.AuthState())
		}
	}
}
func TestPageBudgetsAndCompleteness(t *testing.T) {
	for _, tc := range []struct {
		name, mark, reason string
		calls, rows        int
	}{
		{"one", "singlePage", "", 1, 2}, {"two", "offsetUnverified", "", 2, 501}, {"drift", "truncated", "totalDrift", 2, 501}, {"duplicate", "truncated", "duplicateSequence", 2, 500}, {"over", "truncated", "exceedsTotal", 1, 2}, {"short", "truncated", "shortPage", 1, 2}, {"ten", "truncated", "pageLimit", 10, 5000}, {"bytes", "truncated", "byteReserve", 2, 1000}, {"exact8", "offsetUnverified", "", 2, 501},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c, _, clk, q := clientFor(func(r *http.Request) (*http.Response, error) {
				offset := calls * 500
				calls++
				if q := r.URL.Query(); q.Get("limit") != "500" || q.Get("offset") != strconv.Itoa(offset) || q.Get("end") != "2026-03-31T14:25:00Z" {
					t.Fatal(q)
				}
				n, total := 500, 501
				switch tc.name {
				case "one":
					n, total = 2, 2
				case "over":
					n, total = 2, 1
				case "short":
					n, total = 2, 3
				case "ten", "bytes":
					total = 7000
				default:
					if calls == 2 {
						n = 1
					}
					if tc.name == "drift" && calls == 2 {
						total = 502
					}
				}
				rows := make([]string, n)
				for i := range rows {
					rows[i] = "{}"
				}
				if tc.name == "duplicate" {
					rows[0] = `{"sequence":0}`
				}
				body := fmt.Sprintf(`{"total":%d,"limit":500,"offset":%d,"items":[%s]}`, total, offset, strings.Join(rows, ","))
				if tc.name == "bytes" {
					body += strings.Repeat(" ", (2<<20)+1-len(body))
				}
				if tc.name == "exact8" {
					body += strings.Repeat(" ", (4<<20)-len(body))
				}
				return response(200, body), nil
			})
			clk.now = clk.now.Add(time.Hour)
			r, err := c.Sample(t.Context(), q)
			if err != nil || calls != tc.calls || r.Completeness != tc.mark || r.TruncatedReason != tc.reason || len(r.Items) != tc.rows {
				t.Fatal(err, calls, r)
			}
		})
	}
	for _, body := range []string{`{"total":0,"limit":500,"offset":1,"items":[]}`, `{"total":0,"limit":499,"offset":0,"items":[]}`, `{"total":-1,"limit":500,"offset":0,"items":[]}`, `{"total":501,"limit":500,"offset":0,"items":[` + strings.Repeat("{},", 500) + `{}]}`, strings.Repeat(" ", (4<<20)+1)} {
		c, _, _, q := clientFor(func(*http.Request) (*http.Response, error) { return response(200, body), nil })
		_, err := c.Sample(t.Context(), q)
		var ce *domain.CPAError
		if !errors.As(err, &ce) || ce.Kind != domain.InvalidResponse {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c, _, _, q := clientFor(func(*http.Request) (*http.Response, error) { t.Fatal("cancelled sample sent request"); return nil, nil })
	if _, err := c.Sample(ctx, q); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestV8GateAndINV013Isolation_T12(t *testing.T) {
	t.Run("unverified_client_probes_v8_before_cap_and_isolates_anonymous_401_403", func(t *testing.T) {
		for _, capStatus := range []int{401, 403} {
			var routes []string
			c, coord, _, q := unverifiedClientFor(func(r *http.Request) (*http.Response, error) {
				routes = append(routes, r.URL.Path)
				if r.URL.Path == "/proxy/v8/management/config" {
					res := response(200, `{"config-version":8}`)
					res.Header.Set("X-Cpa-Version", "v8.1.40")
					return res, nil
				}
				if r.URL.Path == "/proxy/v0/resource/plugins/cap-token-usage-tracker/stats/initial" {
					if len(r.Header.Values("Authorization")) != 0 {
						t.Fatal("anonymous CAP leaked management Authorization")
					}
					return response(capStatus, "denied"), nil
				}
				t.Fatalf("unexpected path %s", r.URL.Path)
				return response(500, ""), nil
			})
			_, _, err := c.Fetch(t.Context(), Initial, q)
			var ce *domain.CPAError
			if !errors.As(err, &ce) || ce.Kind != domain.ResourceRejected || ce.Layer != domain.CAPResource {
				t.Fatalf("want CAPResource ResourceRejected, got %v", err)
			}
			// INV-013: anonymous CAP 401/403 must never trip the management auth circuit.
			if coord.Check(transport.Scope{}) != nil {
				t.Fatal("anonymous CAP 401/403 tripped management circuit")
			}
			if !c.IsV8Verified() || c.ServerVersion() != "v8.1.40" {
				t.Fatalf("v8 state not recorded: verified=%v ver=%q", c.IsV8Verified(), c.ServerVersion())
			}
			if !slices.Equal(routes, []string{"/proxy/v8/management/config", "/proxy/v0/resource/plugins/cap-token-usage-tracker/stats/initial"}) {
				t.Fatalf("routes=%v", routes)
			}
		}
	})

	t.Run("legacy_v0_aborts_before_cap_plugin_routes_zero_writes", func(t *testing.T) {
		var routes []string
		var writes atomic.Int32
		c, _, _, q := unverifiedClientFor(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				writes.Add(1)
			}
			routes = append(routes, r.URL.Path)
			if r.URL.Path == "/proxy/v8/management/config" {
				return response(404, ""), nil
			}
			if r.URL.Path == "/proxy/v0/management/config" {
				res := response(200, `{}`)
				res.Header.Set("X-Cpa-Version", "v7.3.12-3-plus")
				return res, nil
			}
			t.Fatalf("CAP plugin route called on legacy v0 server: %s", r.URL.Path)
			return response(500, ""), nil
		})
		_, _, err := c.Fetch(t.Context(), Initial, q)
		if !errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
			t.Fatalf("want ErrLegacyV0UpgradeRequired, got %v", err)
		}
		if writes.Load() != 0 || c.IsV8Verified() {
			t.Fatalf("writes=%d verified=%v", writes.Load(), c.IsV8Verified())
		}
		if !slices.Equal(routes, []string{"/proxy/v8/management/config", "/proxy/v0/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})

	t.Run("v8_401_403_never_probes_v0_or_cap", func(t *testing.T) {
		for _, status := range []int{401, 403} {
			var routes []string
			c, _, _, q := unverifiedClientFor(func(r *http.Request) (*http.Response, error) {
				routes = append(routes, r.URL.Path)
				return response(status, "denied"), nil
			})
			_, _, err := c.Fetch(t.Context(), Initial, q)
			var ce *domain.CPAError
			want := domain.ManagementUnauthorized
			if status == 403 {
				want = domain.ManagementForbidden
			}
			if !errors.As(err, &ce) || ce.Kind != want {
				t.Fatalf("want %s, got %v", want, err)
			}
			if !slices.Equal(routes, []string{"/proxy/v8/management/config"}) {
				t.Fatalf("routes=%v", routes)
			}
		}
	})
}
