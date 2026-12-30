package websearch

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

func routeTestRouter(f roundTripFunc) *Router {
	return NewRouter(nil, conformanceVault{get: func(ports.Namespace, string) ([]byte, error) { return []byte(conformanceCanary), nil }}, f, nil, nil, nil)
}
func TestRouteChainAndBudget(t *testing.T) {
	for _, tc := range []struct {
		name          string
		limit, status int
		body          string
		reason        Reason
		calls         int
		exhausted     bool
	}{
		{"credits", 2, 402, "", ReasonCompleted, 2, false}, {"budget", 1, 503, "", ReasonFailed, 1, true}, {"blocked", 2, 400, `{"tag":"PROHIBITED_CONTENT"}`, ReasonBlocked, 1, false}, {"invalid", 2, 400, "", ReasonInvalidRequest, 1, false}, {"key", 2, 401, "", ReasonKeyRejected, 1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			var hosts []string
			r := routeTestRouter(func(req *http.Request) (*http.Response, error) {
				hosts = append(hosts, req.URL.Host)
				if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) > RouterSearchTimeout {
					t.Fatal("no search deadline")
				}
				if len(hosts) == 1 {
					return conformanceResponse(tc.status, tc.body), nil
				}
				return conformanceResponse(200, `{"organic":[]}`), nil
			})
			out := r.NewSession(RequestBudget{MaxRequests: tc.limit}).Search(t.Context(), SearchQuery{Text: "topic"}, []string{"exa", "serper"})
			if out.Outcome.Reason != tc.reason || out.BudgetExhausted != tc.exhausted || !slices.Equal(hosts, []string{"api.exa.ai", "google.serper.dev"}[:tc.calls]) {
				t.Fatal(hosts, out)
			}
			if tc.calls == 2 && (out.FallbackFrom != "exa" || out.FallbackReason != ReasonOutOfCredits || len(out.Attempts) != 2) {
				t.Fatal(out)
			}
		})
	}
}
func TestRouteMissingKeyAndHardCap(t *testing.T) {
	calls := 0
	r := routeTestRouter(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "google.serper.dev" {
			t.Fatal(req.URL.Host)
		}
		return conformanceResponse(200, `{"organic":[]}`), nil
	})
	r.vault = conformanceVault{get: func(_ ports.Namespace, id string) ([]byte, error) {
		if id == "exa" {
			return nil, ports.ErrNotFound
		}
		return []byte(conformanceCanary), nil
	}}
	for _, n := range []int{0, 100} {
		s := r.NewSession(RequestBudget{MaxRequests: n})
		before := calls
		for i := 0; i < 17; i++ {
			q := SearchQuery{Text: fmt.Sprintf("topic %d", i)}
			out := s.Search(t.Context(), q, []string{"exa", "serper"})
			if i == 16 {
				if !out.BudgetExhausted || out.Outcome.Reason != ReasonFailed {
					t.Fatal(out)
				}
			} else if out.Outcome.Reason != ReasonCompleted || out.Attempts[0].Sent || out.FallbackReason != ReasonNotConfigured {
				t.Fatal(out)
			}
		}
		if calls-before != 16 {
			t.Fatal(calls - before)
		}
	}
	r.cpaHosts = func() ([]string, error) { t.Fatal("empty chain resolved exclusions"); return nil, nil }
	if out := r.NewSession(RequestBudget{}).Fetch(t.Context(), FetchRequest{URL: "https://example.org"}, nil); out.Outcome.Reason != ReasonNotConfigured {
		t.Fatal(out)
	}
}

func TestCooldownBackoff(t *testing.T) {
	at := time.Unix(100, 0)
	tr := NewCooldownTracker(func() time.Time { return at })
	for _, sec := range []int{10, 20, 40, 60, 60} {
		tr.Record("exa", 0, ReasonUnavailable, 0)
		if !tr.CooldownUntil("exa").Equal(at.Add(time.Duration(sec) * time.Second)) {
			t.Fatal(sec)
		}
		at = tr.CooldownUntil("exa")
	}
	tr.Record("exa", 0, ReasonCompleted, 0)
	tr.Record("exa", 0, ReasonUnavailable, 0)
	if tr.CooldownUntil("exa").Sub(at) != 10*time.Second {
		t.Fatal("success did not reset backoff")
	}
	for _, tc := range []struct {
		reason      Reason
		retry, want time.Duration
	}{{ReasonRateLimited, 0, 30 * time.Second}, {ReasonRateLimited, 77 * time.Second, 77 * time.Second}, {ReasonOutOfCredits, 0, time.Hour}} {
		at = tr.CooldownUntil("exa")
		tr.Record("exa", 0, tc.reason, tc.retry)
		if tr.CooldownUntil("exa").Sub(at) != tc.want {
			t.Fatal(tc)
		}
	}
	tr.Record("exa", 0, ReasonKeyRejected, 0)
	tr.Record("exa", 0, ReasonCompleted, 0)
	if tr.CooldownUntil("exa") != PermanentCooldownUntil() {
		t.Fatal("rejected key thawed")
	}
	tr.NotifyKeyChanged("exa")
	tr.Record("exa", 0, ReasonOutOfCredits, 0)
	if tr.IsCoolingDown("exa") || tr.KeyRevision("exa") != 1 {
		t.Fatal("stale generation")
	}
}
func TestLate401AndRetryAfter(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	r := routeTestRouter(func(*http.Request) (*http.Response, error) {
		switch calls.Add(1) {
		case 1:
			close(entered)
			<-release
			return conformanceResponse(401, ""), nil
		case 2:
			resp := conformanceResponse(429, "")
			resp.Header.Set("Retry-After", "73")
			return resp, nil
		}
		return conformanceResponse(200, `{"organic":[]}`), nil
	})
	at := time.Unix(100, 0)
	r.cooldown = NewCooldownTracker(func() time.Time { return at })
	run := func(chain ...string) RouteSearchResult {
		return r.NewSession(RequestBudget{}).Search(t.Context(), SearchQuery{Text: "q"}, chain)
	}
	done := make(chan RouteSearchResult, 1)
	go func() { done <- run("exa") }()
	<-entered
	r.cooldown.NotifyKeyChanged("exa")
	close(release)
	if (<-done).Outcome.Reason != ReasonKeyRejected || r.cooldown.IsCoolingDown("exa") {
		t.Fatal("late 401 froze rotated key")
	}
	if run("exa").Outcome.Reason != ReasonRateLimited || r.cooldown.CooldownUntil("exa") != at.Add(73*time.Second) {
		t.Fatal("lost Retry-After")
	}
	if out := run("exa", "serper"); out.Outcome.Reason != ReasonCompleted || out.Attempts[0].Sent || calls.Load() != 3 {
		t.Fatal(out, calls.Load())
	}
}
func TestSessionSingleflightAndPermission(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	r := routeTestRouter(func(*http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return conformanceResponse(200, `{"results":[{"title":"A","url":"https://example.org","text":"x"}]}`), nil
	})
	var allowed atomic.Bool
	allowed.Store(true)
	s := r.NewSession(RequestBudget{MaxRequests: 1, Authorized: allowed.Load})
	run := func(ctx context.Context, text string) RouteSearchResult {
		return s.Search(ctx, SearchQuery{Text: text}, []string{"exa"})
	}
	done := make(chan RouteSearchResult, 12)
	go func() { done <- run(t.Context(), "two words") }()
	<-started
	for i := 0; i < 10; i++ {
		go func() { done <- run(t.Context(), " two   words ") }()
	}
	ctx, cancel := context.WithCancel(t.Context())
	waiter := make(chan RouteSearchResult, 1)
	go func() { waiter <- run(ctx, "two words") }()
	cancel()
	select {
	case out := <-waiter:
		if out.Outcome.Reason != ReasonFailed {
			t.Fatal(out)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter stuck")
	}
	close(release)
	hits := 0
	for i := 0; i < 11; i++ {
		out := <-done
		if out.Outcome.Reason != ReasonCompleted || out.Outcome.Sources[0].Title != "A" {
			t.Fatal(out)
		}
		out.Outcome.Sources[0].Title = "changed"
		if out.FromCache {
			hits++
		}
	}
	if calls.Load() != 1 || hits != 10 || !run(t.Context(), "another").BudgetExhausted {
		t.Fatal(calls.Load(), hits)
	}
	allowed.Store(false)
	if out := run(t.Context(), "two words"); out.FromCache || out.Outcome.Reason != ReasonBlocked {
		t.Fatal(out)
	}
	if out := r.NewSession(RequestBudget{}).Search(t.Context(), SearchQuery{Text: "two words"}, []string{"exa"}); out.FromCache || calls.Load() != 2 {
		t.Fatal("cross-generation cache")
	}
}
func TestCancelNeverFallsThrough(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var calls int
	r := routeTestRouter(func(*http.Request) (*http.Response, error) {
		calls++
		cancel()
		return conformanceResponse(503, ""), nil
	})
	out := r.NewSession(RequestBudget{}).Search(ctx, SearchQuery{Text: "q"}, []string{"exa", "serper"})
	if calls != 1 || out.Outcome.Reason != ReasonFailed {
		t.Fatal(calls, out)
	}
}
func TestRouteFetchPermissionsAndCache(t *testing.T) {
	var calls int
	r := routeTestRouter(func(req *http.Request) (*http.Response, error) {
		calls++
		if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) > RouterFetchTimeout {
			t.Fatal("no fetch deadline")
		}
		return conformanceResponse(200, `{"results":[{"url":"https://1.1.1.1/","text":"safe"}]}`), nil
	})
	var hosts []string
	r.cpaHosts = func() ([]string, error) { return hosts, nil }
	list := r.registry.RouteProviders()
	if len(list) != 6 || !slices.Contains(list[2].Capabilities, CapFetch) || list[5].ID != "corefetch" || list[5].NeedsKey || list[5].LegacyV1 {
		t.Fatal(list)
	}
	s := r.NewSession(RequestBudget{MaxRequests: 1})
	run := func(raw string) RouteFetchResult {
		return s.Fetch(t.Context(), FetchRequest{URL: raw}, []string{"exa", "corefetch"})
	}
	if run("http://127.0.0.1").Outcome.Reason != ReasonBlocked || calls != 0 {
		t.Fatal("private URL disclosed")
	}
	if a, b := run("https://1.1.1.1/"), run("https://1.1.1.1/"); a.Outcome.Content != "safe" || !b.FromCache || calls != 1 {
		t.Fatal(a, b)
	}
	hosts = []string{"1.1.1.1"}
	if out := run("https://1.1.1.1/"); out.Outcome.Reason != ReasonBlocked || out.FromCache || calls != 1 {
		t.Fatal(out)
	}
}
