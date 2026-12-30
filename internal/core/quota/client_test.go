package quota

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
)

type wireFunc func(*http.Request) (*http.Response, error)

func (f wireFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func replyWithHeaders(code int, body string, headers map[string]string) (*http.Response, error) {
	h := http.Header{}
	for k, v := range headers {
		h.Set(k, v)
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
}

type testClock struct {
	ports.SystemClock
	offset atomic.Int64
}

func (c *testClock) NowUTC() time.Time {
	return epoch.Add(time.Duration(c.offset.Load()) * time.Second)
}

func client(t *testing.T, f wireFunc) (*CPAClient, *testClock) {
	t.Helper()
	server, e := domain.NewCPAServer("https://fixture.invalid/prefix")
	if e != nil {
		t.Fatal(e)
	}
	key, e := domain.NewManagementKey("synthetic")
	if e != nil {
		t.Fatal(e)
	}
	clock := new(testClock)
	return NewCPAClient(server, key, transport.NewClient(f, clock), transport.NewManagementCoordinator(clock), clock), clock
}

func account(id, provider string) domain.QuotaAccountRecord {
	return domain.QuotaAccountRecord{Identity: domain.AccountIdentity{ID: id, AuthIndex: id, Provider: provider}}
}

func expectKind(t *testing.T, err error, kind domain.ErrorKind) {
	t.Helper()
	ce := failure(err)
	if ce == nil || ce.Kind != kind {
		t.Fatalf("want %s, got %v", kind, err)
	}
}

func TestProbeServerV8_T12(t *testing.T) {
	t.Run("v8_200_ok", func(t *testing.T) {
		var routes []string
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				t.Fatalf("unexpected write method %s", r.Method)
			}
			routes = append(routes, r.URL.Path)
			return replyWithHeaders(200, `{"config-version":8}`, map[string]string{"X-Cpa-Version": "v8.1.40"})
		})
		ver, err := c.ProbeServerV8(context.Background())
		if err != nil || ver != "v8.1.40" || !c.IsV8Verified() || c.ServerVersion() != "v8.1.40" {
			t.Fatalf("ver=%q verified=%v err=%v", ver, c.IsV8Verified(), err)
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})

	t.Run("v8_200_sanitizes_version_header", func(t *testing.T) {
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			return replyWithHeaders(200, `{}`, map[string]string{"X-Cpa-Version": "Bearer sk-secret"})
		})
		ver, err := c.ProbeServerV8(context.Background())
		if err != nil || ver != "" || !c.IsV8Verified() {
			t.Fatalf("unsanitized version accepted: ver=%q err=%v", ver, err)
		}
	})

	for _, status := range []int{401, 403} {
		t.Run("v8_auth_error_never_probes_v0_"+strconv.Itoa(status), func(t *testing.T) {
			var routes []string
			c, _ := client(t, func(r *http.Request) (*http.Response, error) {
				routes = append(routes, r.URL.Path)
				return reply(status, `{"error":"denied"}`)
			})
			_, err := c.ProbeServerV8(context.Background())
			wantKind := domain.ManagementUnauthorized
			if status == 403 {
				wantKind = domain.ManagementForbidden
			}
			expectKind(t, err, wantKind)
			if c.IsV8Verified() || !slices.Equal(routes, []string{"/prefix/v8/management/config"}) {
				t.Fatalf("probed /v0 on %d: routes=%v", status, routes)
			}
		})
	}

	for _, v8Code := range []int{404, 405, 501} {
		for _, v0Code := range []int{200, 401, 403} {
			name := "legacy_v0_v8_" + strconv.Itoa(v8Code) + "_v0_" + strconv.Itoa(v0Code)
			t.Run(name, func(t *testing.T) {
				var routes []string
				var writes atomic.Int32
				c, _ := client(t, func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet {
						writes.Add(1)
					}
					routes = append(routes, r.URL.Path)
					if r.URL.Path == "/prefix/v8/management/config" {
						return reply(v8Code, `{"error":"not found"}`)
					}
					if r.URL.Path == "/prefix/v0/management/config" {
						return replyWithHeaders(v0Code, `{"debug":true}`, map[string]string{"X-Cpa-Version": "v7.3.12-3-plus"})
					}
					t.Fatalf("unexpected path %s", r.URL.Path)
					return reply(500, "")
				})
				_, err := c.ProbeServerV8(context.Background())
				if !errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
					t.Fatalf("want ErrLegacyV0UpgradeRequired, got %v", err)
				}
				ver, ok := domain.IsLegacyV0UpgradeRequired(err)
				if !ok {
					t.Fatalf("IsLegacyV0UpgradeRequired false for %v", err)
				}
				if v0Code == 200 && ver != "v7.3.12-3-plus" {
					t.Fatalf("want version v7.3.12-3-plus, got %q", ver)
				}
				if c.IsV8Verified() || writes.Load() != 0 {
					t.Fatalf("verified=%v writes=%d", c.IsV8Verified(), writes.Load())
				}
				if !slices.Equal(routes, []string{"/prefix/v8/management/config", "/prefix/v0/management/config"}) {
					t.Fatalf("routes=%v", routes)
				}
			})
		}
	}

	t.Run("non_cpa_returns_endpoint_unavailable", func(t *testing.T) {
		var routes []string
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			return reply(404, "not found")
		})
		_, err := c.ProbeServerV8(context.Background())
		expectKind(t, err, domain.EndpointUnavailable)
		if errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
			t.Fatal("non-CPA 404 misclassified as legacy v0")
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config", "/prefix/v0/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})

	t.Run("v8_503_never_probes_v0", func(t *testing.T) {
		var routes []string
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			return reply(503, "busy")
		})
		_, err := c.ProbeServerV8(context.Background())
		if err == nil || errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
			t.Fatalf("unexpected err=%v", err)
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})
}

func TestDiscoveryPolicy(t *testing.T) {
	t.Run("client_api_keys_v8_primary_and_config_fallback_zero_v0", func(t *testing.T) {
		var routes []string
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			if r.Method != http.MethodGet || r.Body != nil || r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("Accept") != "application/json" {
				t.Error("management headers/method")
			}
			switch r.URL.Path {
			case "/prefix/v8/management/config/access/api-keys":
				return reply(200, `[" synth ","synth",false,"\n",42]`)
			default:
				t.Fatalf("unexpected route %s", r.URL.Path)
				return reply(404, "")
			}
		})
		keys, err := c.DiscoverClientAPIKeys(context.Background())
		if err != nil || len(keys) != 1 || !slices.Equal(routes, []string{"/prefix/v8/management/config/access/api-keys"}) {
			t.Fatalf("keys=%d err=%v routes=%v", len(keys), err, routes)
		}

		// When /config/access/api-keys is omitted (404), fall back to /v8/management/config only.
		routes = nil
		c2, _ := client(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			switch r.URL.Path {
			case "/prefix/v8/management/config/access/api-keys":
				return reply(404, `{"error":"not_found"}`)
			case "/prefix/v8/management/config":
				return reply(200, `{"access":{"api-keys":["k1","k2","k1"]}}`)
			default:
				t.Fatalf("unexpected route %s", r.URL.Path)
				return reply(404, "")
			}
		})
		keys, err = c2.DiscoverClientAPIKeys(context.Background())
		if err != nil || len(keys) != 2 || !slices.Equal(routes, []string{"/prefix/v8/management/config/access/api-keys", "/prefix/v8/management/config"}) {
			t.Fatalf("keys=%d err=%v routes=%v", len(keys), err, routes)
		}
	})

	t.Run("providers_v8_plugins_first_and_plus_fallback", func(t *testing.T) {
		var routes []string
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			switch r.URL.Path {
			case "/prefix/v8/management/config":
				return reply(200, `{}`)
			case "/prefix/v8/management/plugins":
				return reply(200, `{"plugins":[{"id":"codex-q","enabled":true,"effective_enabled":true,"supports_quota":true,"quota_provider":"Codex"},{"id":"off-q","enabled":false,"effective_enabled":false,"supports_quota":true,"quota_provider":"claude"}]}`)
			default:
				t.Fatalf("unexpected route %s", r.URL.Path)
				return reply(404, "")
			}
		})
		p, w, err := c.DiscoverProviders(context.Background())
		if err != nil || w != nil || len(p) != 1 || !p["codex"] || p["claude"] {
			t.Fatalf("providers=%v warn=%v err=%v", p, w, err)
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config", "/prefix/v8/management/plugins"}) {
			t.Fatalf("routes=%v", routes)
		}

		// Confirmed v8 node with empty /v8/management/plugins uses controlled Plus read-only fallback.
		for _, code := range []int{200, 401, 403, 404, 429, 501, 503} {
			t.Run("plus_fallback_"+strconv.Itoa(code), func(t *testing.T) {
				var hit []string
				cPlus, _ := client(t, func(r *http.Request) (*http.Response, error) {
					hit = append(hit, r.URL.Path)
					if r.URL.Path == "/prefix/v8/management/plugins" {
						return reply(200, `{"plugins":[]}`)
					}
					if r.URL.Path == "/prefix/v0/management/quota/providers" {
						return reply(code, `{"providers":["A",{"provider":"B","supported_providers":["C"]}]}`)
					}
					t.Fatalf("unexpected path %s", r.URL.Path)
					return reply(404, "")
				})
				cPlus.MarkV8Verified("v8.1.40")
				p, w, err := cPlus.DiscoverProviders(context.Background())
				switch code {
				case 200:
					if err != nil || w != nil || len(p) != 3 || !p["c"] {
						t.Fatalf("provider parsing: p=%v w=%v err=%v", p, w, err)
					}
				case 404, 501:
					if err != nil || w != nil || len(p) != 0 {
						t.Fatalf("optional endpoint: p=%v w=%v err=%v", p, w, err)
					}
				case 401, 403, 429:
					if !managementBlock(failure(err)) || w != nil {
						t.Fatalf("management block expected: err=%v w=%v", err, w)
					}
				case 503:
					if err != nil || w == nil || len(p) != 0 {
						t.Fatalf("missing capability warning: w=%v err=%v", w, err)
					}
				}
			})
		}
	})

	t.Run("unverified_legacy_v0_aborts_before_plugin_quota_providers", func(t *testing.T) {
		var routes []string
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			if r.URL.Path == "/prefix/v8/management/config" {
				return reply(404, "")
			}
			if r.URL.Path == "/prefix/v0/management/config" {
				return replyWithHeaders(200, `{}`, map[string]string{"X-Cpa-Version": "v7.3.12-3-plus"})
			}
			t.Fatalf("should not invoke %s on legacy v0 server", r.URL.Path)
			return reply(500, "")
		})
		_, _, err := c.DiscoverProviders(context.Background())
		if !errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
			t.Fatalf("want ErrLegacyV0UpgradeRequired, got %v", err)
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config", "/prefix/v0/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})
}

func TestFetchRouting(t *testing.T) {
	t.Run("api_call_token_bypass_deleted_zero_network_calls", func(t *testing.T) {
		for _, prov := range []string{"codex", "xai", "unrecognized"} {
			var calls atomic.Int32
			c, _ := client(t, func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				t.Fatalf("unexpected network call %s %s", r.Method, r.URL.Path)
				return reply(500, "")
			})
			c.MarkV8Verified("v8.1.40")
			a := account("a", prov)
			a.Identity.CodexAccountID = "cid"
			_, err := c.FetchAccountQuota(context.Background(), a, nil, false)
			expectKind(t, err, domain.UnsupportedProvider)
			if calls.Load() != 0 {
				t.Fatalf("provider %s triggered %d calls", prov, calls.Load())
			}
		}
	})

	t.Run("v8_native_plugin_quota_route", func(t *testing.T) {
		var calls atomic.Int32
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			switch r.URL.Path {
			case "/prefix/v8/management/credentials":
				return reply(200, `{"files":[{"id":"a","auth_index":"ax-1","provider":"codex","supports_quota":true,"quota_plugin_id":"codex-quota"}]}`)
			case "/prefix/v8/management/plugins/codex-quota/quota":
				if r.Method != http.MethodGet || r.URL.Query().Get("auth_index") != "ax-1" {
					t.Fatalf("unexpected plugin quota request %s %s", r.Method, r.URL.String())
				}
				return reply(200, `{"summary":[]}`)
			default:
				t.Fatalf("unexpected path %s", r.URL.Path)
				return reply(404, "")
			}
		})
		inv, err := c.LoadInventory(context.Background())
		if err != nil || len(inv.Accounts) != 1 {
			t.Fatalf("LoadInventory: %v", err)
		}
		if _, err := c.FetchAccountQuota(context.Background(), inv.Accounts[0], nil, false); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != 2 {
			t.Fatalf("calls=%d want 2", calls.Load())
		}
	})

	t.Run("confirmed_v8_plus_plugin_quota_fallback", func(t *testing.T) {
		for _, code := range []int{200, 501} {
			var calls atomic.Int32
			c, _ := client(t, func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				var m object
				if r.Method != http.MethodPost || r.URL.Path != "/prefix/v0/management/quota/fetch" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&m) != nil || len(m) != 1 || m.str("auth_index") != "a" {
					t.Fatalf("unexpected plus fallback request %s %s", r.Method, r.URL.Path)
				}
				return reply(code, `{"summary":[]}`)
			})
			c.MarkV8Verified("v8.1.40")
			a := account("a", "codex")
			a.SupportsPluginQuota = true
			_, err := c.FetchAccountQuota(context.Background(), a, nil, false)
			if code == 501 {
				expectKind(t, err, domain.UnsupportedProvider)
			} else if err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("calls=%d want 1", calls.Load())
			}
			a.Identity.AuthIndex = ""
			_, err = c.FetchAccountQuota(context.Background(), a, nil, true)
			expectKind(t, err, domain.AccountNotFound)
		}
	})

	t.Run("unverified_legacy_v0_blocks_quota_fetch_zero_writes", func(t *testing.T) {
		var writes atomic.Int32
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				writes.Add(1)
			}
			if r.URL.Path == "/prefix/v8/management/config" {
				return reply(404, "")
			}
			if r.URL.Path == "/prefix/v0/management/config" {
				return replyWithHeaders(200, `{}`, map[string]string{"X-Cpa-Version": "v7.3.12-3-plus"})
			}
			t.Fatalf("unexpected route %s", r.URL.Path)
			return reply(500, "")
		})
		a := account("a", "codex")
		a.SupportsPluginQuota = true
		_, err := c.FetchAccountQuota(context.Background(), a, nil, true)
		if !errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
			t.Fatalf("want ErrLegacyV0UpgradeRequired, got %v", err)
		}
		if writes.Load() != 0 {
			t.Fatalf("legacy v0 triggered %d write requests", writes.Load())
		}
	})
}

func TestActualCacheAndScopedCooldown(t *testing.T) {
	var calls atomic.Int32
	c, clock := client(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return reply(200, `{"summary":[]}`)
	})
	c.MarkV8Verified("v8.1.40")
	ctx := context.Background()
	a := account("a", "codex")
	a.SupportsPluginQuota = true
	fetch := func(force bool) error { _, e := c.FetchAccountQuota(ctx, a, nil, force); return e }
	for _, v := range []struct {
		age  int64
		want int32
	}{{0, 1}, {59, 1}, {60, 2}, {59, 3}} {
		clock.offset.Store(v.age)
		if e := fetch(false); e != nil || calls.Load() != v.want {
			t.Fatal("cache admission", v, e)
		}
	}
	until := clock.NowUTC().Add(time.Minute)
	_ = c.coord.WithPermit(ctx, transport.AccountScope(a.Identity.ID), func() error {
		return &domain.CPAError{Kind: domain.RateLimited, Layer: domain.Upstream, StatusCode: 429, RetryAt: &until}
	})
	expectKind(t, fetch(false), domain.RateLimited)
	expectKind(t, fetch(true), domain.RateLimited)
	if calls.Load() != 3 {
		t.Fatal("bypassed cooldown")
	}
	clock.offset.Store(119)
	if e := fetch(true); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 4 {
		t.Fatal("cooldown did not expire")
	}
}

// Waiting on the caller's Done proves it entered the select waiting on the shared flight.
type joiningContext struct {
	context.Context
	joined chan struct{}
	once   sync.Once
}

func (c *joiningContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.joined) })
	return c.Context.Done()
}

func recv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test barrier")
		var z T
		return z
	}
}

func TestNewerPassiveInvalidatesLiveCache(t *testing.T) {
	var fetches atomic.Int32
	c, _ := client(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/prefix/v8/management/credentials" {
			return reply(200, `[{"auth_index":"a","provider":"codex","supports_quota":true,"quota_plugin_id":"codex-q","quota":{"observed_at":1900000001,"signals":{"x-codex-primary-used-percent":40}}}]`)
		}
		fetches.Add(1)
		return reply(200, `{"summary":[]}`)
	})
	c.MarkV8Verified("v8.1.40")
	a := account("a", "codex")
	a.Identity.ServerIdentifier = c.server.Identifier()
	a.SupportsPluginQuota = true
	ctx := context.Background()
	if _, e := c.FetchAccountQuota(ctx, a, nil, false); e != nil {
		t.Fatal(e)
	}
	inv, e := c.LoadInventory(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.FetchAccountQuota(ctx, inv.Accounts[0], nil, false); e != nil || fetches.Load() != 2 {
		t.Fatal("reused older live cache", e)
	}
}

func TestReboundIdentityDoesNotShareFlight(t *testing.T) {
	entered := make(chan string, 2)
	release := make(chan struct{})
	c, _ := client(t, func(r *http.Request) (*http.Response, error) {
		idx := r.URL.Query().Get("auth_index")
		entered <- idx
		if idx == "a" {
			<-release
		}
		return reply(200, `{"subscription":{"plan":"`+idx+`"},"summary":[]}`)
	})
	c.MarkV8Verified("v8.1.40")
	c.mu.Lock()
	c.providerPlugins["codex"] = "codex-q"
	c.mu.Unlock()
	a := account("a", "codex")
	a.SupportsPluginQuota = true
	result := make(chan string, 2)
	fetch := func(ctx context.Context, r domain.QuotaAccountRecord) {
		s, e := c.FetchAccountQuota(ctx, r, nil, false)
		if e != nil {
			result <- "error"
			return
		}
		result <- s.Plan
	}
	go fetch(context.Background(), a)
	if recv(t, entered) != "a" {
		t.Fatal("old binding")
	}
	a.Identity.AuthIndex = "b"
	ctx := &joiningContext{Context: context.Background(), joined: make(chan struct{})}
	go fetch(ctx, a)
	recv(t, ctx.joined)
	close(release)
	if recv(t, entered) != "b" {
		t.Fatal("new binding")
	}
	plans := []string{recv(t, result), recv(t, result)}
	slices.Sort(plans)
	if !slices.Equal(plans, []string{"a", "b"}) {
		t.Fatal("mixed results", plans)
	}
}

func TestSingleflightRefcountAndNodeLifetime_T13(t *testing.T) {
	t.Run("cancel_first_4_including_leader_surviving_5th_succeeds_with_1_upstream", func(t *testing.T) {
		var calls atomic.Int32
		entered := make(chan struct{}, 2)
		release := make(chan struct{})
		upstreamCanceled := make(chan struct{}, 1)

		life, cancelLife := context.WithCancel(context.Background())
		defer cancelLife()
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			entered <- struct{}{}
			select {
			case <-r.Context().Done():
				upstreamCanceled <- struct{}{}
				return nil, r.Context().Err()
			case <-release:
				return reply(200, `{"subscription":{"plan":"pro"},"summary":[]}`)
			}
		})
		c.WithNodeLifetime(life)
		c.MarkV8Verified("v8.1.40")
		a := account("acct-sf-1", "codex")
		a.SupportsPluginQuota = true

		type outcome struct {
			snap *domain.QuotaSnapshot
			err  error
		}
		const n = 5
		cancels := make([]context.CancelFunc, n)
		joined := make([]chan struct{}, n)
		results := make([]chan outcome, n)

		// Launch caller 0 (initial flight leader) first and wait until upstream enters.
		ctx0, cancel0 := context.WithCancel(context.Background())
		cancels[0] = cancel0
		joined[0] = make(chan struct{})
		results[0] = make(chan outcome, 1)
		j0 := &joiningContext{Context: ctx0, joined: joined[0]}
		go func() {
			s, e := c.FetchAccountQuota(j0, a, nil, true)
			results[0] <- outcome{s, e}
		}()
		recv(t, entered)
		recv(t, joined[0])

		// Launch 4 more concurrent callers joining the exact same (identity, route) flight.
		for i := 1; i < n; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			cancels[i] = cancel
			joined[i] = make(chan struct{})
			results[i] = make(chan outcome, 1)
			ji := &joiningContext{Context: ctx, joined: joined[i]}
			go func(idx int, jctx context.Context) {
				s, e := c.FetchAccountQuota(jctx, a, nil, true)
				results[idx] <- outcome{s, e}
			}(i, ji)
			recv(t, joined[i])
		}
		defer cancels[n-1]()

		// Cancel first 4 callers (including leader #0). Each returns Cancelled immediately;
		// upstream HTTP must stay alive for the surviving 5th caller.
		for i := 0; i < n-1; i++ {
			cancels[i]()
			res := recv(t, results[i])
			expectKind(t, res.err, domain.Cancelled)
		}
		select {
		case <-upstreamCanceled:
			t.Fatal("canceling 4 of 5 callers aborted upstream HTTP prematurely")
		default:
		}

		// Release upstream HTTP; surviving 5th caller succeeds with 1 upstream request total.
		close(release)
		res5 := recv(t, results[n-1])
		if res5.err != nil || res5.snap == nil || res5.snap.Plan != "pro" {
			t.Fatalf("surviving 5th caller failed: snap=%v err=%v", res5.snap, res5.err)
		}
		if calls.Load() != 1 {
			t.Fatalf("upstream calls=%d want 1", calls.Load())
		}
	})

	t.Run("cancel_all_5_aborts_upstream_within_5ms", func(t *testing.T) {
		var calls atomic.Int32
		entered := make(chan struct{}, 2)
		upstreamDone := make(chan time.Time, 1)

		life, cancelLife := context.WithCancel(context.Background())
		defer cancelLife()
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			entered <- struct{}{}
			<-r.Context().Done()
			upstreamDone <- time.Now()
			return nil, r.Context().Err()
		})
		c.WithNodeLifetime(life)
		c.MarkV8Verified("v8.1.40")
		a := account("acct-sf-2", "codex")
		a.SupportsPluginQuota = true

		const n = 5
		cancels := make([]context.CancelFunc, n)
		results := make([]chan error, n)
		for i := 0; i < n; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			cancels[i] = cancel
			results[i] = make(chan error, 1)
			j := &joiningContext{Context: ctx, joined: make(chan struct{})}
			go func(idx int, jctx context.Context) {
				_, e := c.FetchAccountQuota(jctx, a, nil, true)
				results[idx] <- e
			}(i, j)
			if i == 0 {
				recv(t, entered)
			}
			recv(t, j.joined)
		}

		for i := 0; i < n-1; i++ {
			cancels[i]()
			expectKind(t, recv(t, results[i]), domain.Cancelled)
		}
		select {
		case <-upstreamDone:
			t.Fatal("upstream canceled before last waiter left")
		default:
		}

		canceledAt := time.Now()
		cancels[n-1]()
		expectKind(t, recv(t, results[n-1]), domain.Cancelled)
		doneAt := recv(t, upstreamDone)
		if elapsed := doneAt.Sub(canceledAt); elapsed >= 5*time.Millisecond {
			t.Fatalf("upstream cancel took %v, want <5ms", elapsed)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls=%d want 1", calls.Load())
		}
	})

	t.Run("cancel_nodeLifetime_aborts_upstream_within_5ms", func(t *testing.T) {
		var calls atomic.Int32
		entered := make(chan struct{}, 2)
		upstreamDone := make(chan time.Time, 1)

		life, cancelLife := context.WithCancel(context.Background())
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			entered <- struct{}{}
			<-r.Context().Done()
			upstreamDone <- time.Now()
			return nil, r.Context().Err()
		})
		c.WithNodeLifetime(life)
		c.MarkV8Verified("v8.1.40")
		a := account("acct-sf-3", "codex")
		a.SupportsPluginQuota = true

		const n = 5
		results := make([]chan error, n)
		for i := 0; i < n; i++ {
			results[i] = make(chan error, 1)
			j := &joiningContext{Context: context.Background(), joined: make(chan struct{})}
			go func(idx int, jctx context.Context) {
				_, e := c.FetchAccountQuota(jctx, a, nil, true)
				results[idx] <- e
			}(i, j)
			if i == 0 {
				recv(t, entered)
			}
			recv(t, j.joined)
		}

		canceledAt := time.Now()
		cancelLife()
		doneAt := recv(t, upstreamDone)
		if elapsed := doneAt.Sub(canceledAt); elapsed >= 5*time.Millisecond {
			t.Fatalf("nodeLifetime cancel took %v, want <5ms", elapsed)
		}
		for i := 0; i < n; i++ {
			expectKind(t, recv(t, results[i]), domain.Cancelled)
		}
		if calls.Load() != 1 {
			t.Fatalf("calls=%d want 1", calls.Load())
		}
	})

	t.Run("fresh_caller_after_all_aborted_does_not_join_doomed_flight", func(t *testing.T) {
		var calls atomic.Int32
		entered1 := make(chan struct{}, 1)
		unblock1 := make(chan struct{})
		c, _ := client(t, func(r *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			if n == 1 {
				entered1 <- struct{}{}
				<-r.Context().Done()
				<-unblock1
				return nil, r.Context().Err()
			}
			return reply(200, `{"subscription":{"plan":"fresh"},"summary":[]}`)
		})
		c.MarkV8Verified("v8.1.40")
		a := account("acct-sf-4", "codex")
		a.SupportsPluginQuota = true

		ctx1, cancel1 := context.WithCancel(context.Background())
		j1 := &joiningContext{Context: ctx1, joined: make(chan struct{})}
		err1 := make(chan error, 1)
		go func() {
			_, e := c.FetchAccountQuota(j1, a, nil, true)
			err1 <- e
		}()
		recv(t, entered1)
		recv(t, j1.joined)
		cancel1()
		expectKind(t, recv(t, err1), domain.Cancelled)

		// While flight 1's goroutine hasn't returned yet, caller 2 must start a fresh flight.
		snap, err := c.FetchAccountQuota(context.Background(), a, nil, true)
		close(unblock1)
		if err != nil || snap == nil || snap.Plan != "fresh" || calls.Load() != 2 {
			t.Fatalf("fresh caller failed: snap=%v err=%v calls=%d", snap, err, calls.Load())
		}
	})
}
