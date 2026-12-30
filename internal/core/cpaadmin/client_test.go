package cpaadmin

import (
	"context"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/transport"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

const fakeKey = "sk-test-321abc987654CANARY"
const short = "abc897"
const token = "eyJtestCanary.payload.signature"
const user = "canaryUser"
const pass = "canaryPass"
const proxy = "https://" + user + ":" + pass + "@proxy.invalid:1234/v1"

var canaries = []string{fakeKey, short, token, user, pass}

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func clientFor(t *testing.T, life context.Context, f func(*http.Request) (int, string), opts ...ClientOption) *Client {
	t.Helper()
	s, _ := domain.NewCPAServer("https://cpa.invalid/prefix")
	k, _ := domain.NewManagementKey("management-fixture")
	wire := trip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer management-fixture" || r.URL.Host != "cpa.invalid" || !strings.HasPrefix(r.URL.Path, "/prefix/v8/management/") {
			t.Fatalf("unexpected wire request %s %s", r.Method, r.URL.String())
		}
		status, body := f(r)
		h := http.Header{}
		h.Set("X-Cpa-Version", "v8.1.40")
		h.Set("X-Cpa-Commit", "1234abcd")
		h.Set("X-Cpa-Build-Date", "2026-12-29")
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
	})
	return NewClient(s, k, transport.NewClient(wire, nil), transport.NewManagementCoordinator(nil), life, opts...)
}

func clean(t *testing.T, v any, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(v)
	if e != nil || ContainsAnySecret(string(b), canaries) {
		t.Fatal("secret in DTO or invalid serialization")
	}
}

func TestRedaction(t *testing.T) {
	for _, k := range strings.Fields("api-key apikey API_KEYS ApiKeys Access_Token refresh-token id-token token Secret Password cookie Authorization Proxy-Authorization X-Api-Key headers quota-probe account") {
		s, n, e := SanitizeRawJSON([]byte(`{"models":[{"` + k + `":"` + short + `"}]}`))
		clean(t, s, e)
		if n < 1 {
			t.Fatal(k)
		}
	}
	s, n, e := SanitizeRawJSON([]byte(`{"proxy-url":"` + proxy + `","headers":{"Authorization":"Bearer ` + token + `"},"api-key":"` + short + `","name":"echo ` + short + `"}`))
	clean(t, s, e)
	if n < 3 || !strings.Contains(s, "***:***@proxy.invalid:1234/v1") || !strings.Contains(s, "Bearer "+mask) || keyHint(short) != mask {
		t.Fatal("redaction policy")
	}
	if _, _, e = SanitizeRawJSON([]byte(`{"token":"` + token + `"}1`)); e == nil {
		t.Fatal("trailing JSON accepted")
	}
}

func TestReadEndpoints(t *testing.T) {
	ctx := t.Context()
	calls := 0
	cursor := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"file":"main.log","offset":1,"size":2,"modTime":2,"latestTimestamp":0,"fingerprint":"AQIDBAUGBwgJCgsM"}`))
	rows := map[string]string{
		"config": `{
			"config-version":8,
			"observability":{"logs":{"debug":true}},
			"requests":{"proxy-url":"` + proxy + `"},
			"access":{"api-keys":["` + short + `"]},
			"api-keys":{"codex":[{"name":"codex-1","keys":[{"api-key":"` + fakeKey + `"}]}]},
			"routing":{"strategy":"round-robin"},
			"quota-exceeded":{"switch-project":true}
		}`,
		"server/latest-version":                 `{"latest-version":"v8.2.0"}`,
		"server/server-id":                      `{"server-id":"srv-001"}`,
		"credentials":                           `{"files":[{"id":"a","auth_index":"ax","status":"active","account_type":"api_key","account":"` + short + `","status_message":"echo ` + short + `","id_token":{"plan_type":"pro","chatgpt_subscription_active_start":"yesterday","access-token":"` + token + `"},"cooldowns":[],"model_quotas":{"m":{"signals":{"window":"5h"}}},"quota_probe":{"headers":{"x-api-key":"` + fakeKey + `"}}}]}`,
		"credentials/models":                    `{"models":[{"id":"m","owned_by":"owner","display_name":"Model"}]}`,
		"config/access/api-keys":                `["` + short + `","` + fakeKey + `"]`,
		"observability/usage/api-keys":          `{"custom":{"` + proxy + `|` + fakeKey + `":{"success":2,"failed":1,"recent_requests":[{"time":"now","success":2}]}}}`,
		"plugins":                               `{"plugins":[{"id":"sample","enabled":true,"metadata":{"version":"0.2","api_key":"` + short + `"}}]}`,
		"config/plugins/configs/sample":         `{"name":"` + short + `","whatever":"` + token + `","proxy-url":"` + proxy + `"}`,
		"plugins/store":                         `{"plugins":[{"id":"p","installed_version":"v1","installed":true,"token":"` + token + `"}]}`,
		"config/oauth/excluded-models":          `{"codex":["skip-*"]}`,
		"config/oauth/model-alias":              `{"codex":[{"name":"m","alias":"m2"}]}`,
		"config/oauth/request-scoped-errors":    `{"codex":[{"status":400,"match":["quota"],"action":"stop"}]}`,
		"observability/logs":                    `{"lines":["[2026-01-02 03:04:05] [error] ` + short + ` ` + proxy + `"],"line-count":3,"latest-timestamp":5,"cursor-reset":true,"next-cursor":"` + cursor + `"}`,
		"observability/logs/errors":             `{"files":[{"name":"error-a.log","size":131,"modified":123}]}`,
		"observability/requests/in-flight":      `{"active":1}`,
	}
	for _, p := range pools {
		rows[p.route] = `[{"name":"example","priority":1,"models":[{"name":"m","alias":"m2"}],"prefix":"custom","excluded-models":["m*"],"proxy-url":"` + proxy + `","headers":{"X-Custom":"` + short + `"},"keys":[{"api-key":"` + fakeKey + `","auth_index":"ax"}]}]`
	}
	const logBody = "=== REQUEST INFO ===\nURL: /v1/chat/completions?token=" + token + "\nMethod: POST\n=== HEADERS ===\nAuthorization: Bearer " + token + "\nX-Other: " + short + "\n=== REQUEST BODY ===\n" + fakeKey + "\n=== API RESPONSE ===\nHTTP Status: 429\n" + pass + "\n"
	rows["observability/logs/errors/error-a.log"] = logBody
	rows["observability/logs/requests/req"] = logBody

	c := clientFor(t, ctx, func(r *http.Request) (int, string) {
		calls++
		p := strings.TrimPrefix(r.URL.Path, "/prefix/v8/management/")
		if p == "credentials/models" && r.URL.Query().Get("name") != "a &b.json" {
			t.Fatal("name query")
		}
		if p == "observability/logs" && (r.URL.Query().Get("limit") != "8" || r.URL.Query().Get("after") != "3" || r.URL.Query().Get("cursor") == "") {
			t.Fatal("log query")
		}
		body, ok := rows[p]
		if !ok {
			t.Fatalf("unknown route %q", p)
		}
		return 200, body
	}, WithLocalManaged(true))

	cfg, e := c.Config(ctx)
	clean(t, cfg, e)
	if cfg.ProxyHostMasked != "proxy.invalid:1234" || cfg.PoolCounts["codex"] != 1 || cfg.ClientKeyCount != 1 || cfg.Routing["strategy"] != "round-robin" || cfg.Settings["debug"] != true {
		t.Fatalf("config projection: %+v", cfg)
	}
	meta, e := c.LatestVersion(ctx)
	clean(t, meta, e)
	if meta.Version != "v8.1.40" || meta.LatestVersion != "v8.2.0" || meta.Capabilities["GET /observability/logs"] != Supported {
		t.Fatalf("meta: %+v", meta)
	}
	sid, e := c.ServerID(ctx)
	clean(t, sid, e)
	if sid != "srv-001" {
		t.Fatalf("server id: %q", sid)
	}
	a, e := c.AuthFiles(ctx)
	clean(t, a, e)
	if len(a) != 1 || a[0].IDTokenSummary.PlanType != "pro" || a[0].AccountMasked != mask || a[0].AuthIndex != "ax" || a[0].RedactedFieldCount < 2 {
		t.Fatal("auth projection")
	}
	models, e := c.AuthFileModels(ctx, "a &b.json")
	clean(t, models, e)
	if models.Models[0].DisplayName != "Model" {
		t.Fatal("models")
	}
	all := []ProviderEntry{}
	for pool := range pools {
		entries, e := c.Providers(ctx, pool)
		clean(t, entries, e)
		d := entries[0]
		if !d.Ref.HasAuthIndex || d.KeyCount != 1 || d.Ref.Pool != pool || !slices.Contains(d.HeaderKeys, "X-Custom") {
			t.Fatal(pool)
		}
		if slices.Contains(d.PatchCapabilities, "priority") != (pool == "claude" || pool == "xai" || pool == "meta") {
			t.Fatal("PATCH matrix", pool)
		}
		all = append(all, d)
	}
	index := BuildModelRouteIndex(all)
	if len(index["m"]) != 8 || !index["custom/m2"][0].Excluded {
		t.Fatal("route index")
	}
	keys, e := c.APIKeys(ctx)
	clean(t, keys, e)
	if keys.Count != 2 || keys.Keys[0].Hint != mask {
		t.Fatal("key projection")
	}
	usage, e := c.APIKeyUsage(ctx)
	clean(t, usage, e)
	if usage[0].Success != 2 || usage[0].RecentRequests[0].Success != 2 {
		t.Fatal("usage")
	}
	oauth, e := c.OAuthRules(ctx)
	clean(t, oauth, e)
	if oauth.RequestScopedErrors["codex"][0].Match[0] != "quota" {
		t.Fatal("oauth")
	}
	plugins, e := c.Plugins(ctx)
	clean(t, plugins, e)
	if !plugins[0].Enabled {
		t.Fatal("plugins")
	}
	config, n, e := c.PluginConfig(ctx, "sample")
	clean(t, config, e)
	if n < 1 {
		t.Fatal("plugin config")
	}
	store, e := c.PluginStore(ctx)
	clean(t, store, e)
	if !store[0].Installed {
		t.Fatal("store")
	}
	inflight, _, e := c.InFlightRequests(ctx)
	clean(t, inflight, e)
	page, e := c.Logs(ctx, cursor, 3, 8)
	clean(t, page, e)
	if page.NextCursor == "" || !page.CursorReset || page.LineCount != 3 || !strings.Contains(page.Lines[0], "ERROR") {
		t.Fatal("logs")
	}
	files, e := c.ErrorLogs(ctx)
	clean(t, files, e)
	if files[0].Size != 131 {
		t.Fatal("files")
	}
	for _, read := range []func() (ErrorLogDiagnosis, error){
		func() (ErrorLogDiagnosis, error) { return c.ErrorLog(ctx, "error-a.log") },
		func() (ErrorLogDiagnosis, error) { return c.RequestLog(ctx, "req") },
	} {
		d, e := read()
		clean(t, d, e)
		if d.Status != 429 || d.Truncated || d.Headers["Authorization"] != "Bearer "+mask || d.RequestInfo["URL"] != "/v1/chat/completions" {
			t.Fatal("diagnosis")
		}
	}
	if calls != len(rows) {
		t.Fatalf("not all routes exercised: got %d want %d", calls, len(rows))
	}
}

func TestProbeServerV8AndRemoteMetadataOnly_T12(t *testing.T) {
	newRawClient := func(t *testing.T, rt func(*http.Request) (*http.Response, error), opts ...ClientOption) *Client {
		t.Helper()
		s, _ := domain.NewCPAServer("https://cpa.invalid/prefix")
		k, _ := domain.NewManagementKey("management-fixture")
		return NewClient(s, k, transport.NewClient(trip(rt), nil), transport.NewManagementCoordinator(nil), t.Context(), opts...)
	}

	t.Run("v8_200_marks_verified_zero_v0_calls", func(t *testing.T) {
		var routes []string
		c := newRawClient(t, func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodGet {
				t.Fatalf("unexpected write %s", r.Method)
			}
			routes = append(routes, r.URL.Path)
			h := http.Header{}
			h.Set("X-Cpa-Version", "v8.1.40")
			h.Set("X-Cpa-Commit", "abcdef12")
			return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(`{"config-version":8}`))}, nil
		})
		meta, err := c.ProbeServerV8(t.Context())
		if err != nil || !c.IsV8Verified() || meta.Version != "v8.1.40" || meta.Capabilities["GET /credentials"] != Supported {
			t.Fatalf("probe failed: meta=%+v err=%v", meta, err)
		}
		for _, blocked := range []string{"POST /requests/api-call", "POST /plugins/store/:id/install", "GET /observability/usage/queue", "* /plugin-routes/*"} {
			if meta.Capabilities[blocked] != Blocked {
				t.Fatalf("L4 route %s not Blocked: %v", blocked, meta.Capabilities[blocked])
			}
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})

	for _, status := range []int{401, 403} {
		t.Run("v8_auth_error_zero_v0_calls_"+strconv.Itoa(status), func(t *testing.T) {
			var routes []string
			c := newRawClient(t, func(r *http.Request) (*http.Response, error) {
				routes = append(routes, r.URL.Path)
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"denied"}`))}, nil
			})
			_, err := c.ProbeServerV8(t.Context())
			var ce *domain.CPAError
			want := domain.ManagementUnauthorized
			if status == 403 {
				want = domain.ManagementForbidden
			}
			if !errors.As(err, &ce) || ce.Kind != want || c.IsV8Verified() {
				t.Fatalf("want %s, got %v", want, err)
			}
			if !slices.Equal(routes, []string{"/prefix/v8/management/config"}) {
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
				c := newRawClient(t, func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet {
						writes.Add(1)
					}
					routes = append(routes, r.URL.Path)
					h := http.Header{}
					if r.URL.Path == "/prefix/v8/management/config" {
						return &http.Response{StatusCode: v8Code, Header: h, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
					}
					if r.URL.Path == "/prefix/v0/management/config" {
						h.Set("X-Cpa-Version", "v7.3.12-3-plus")
						return &http.Response{StatusCode: v0Code, Header: h, Body: io.NopCloser(strings.NewReader(`{"debug":true}`))}, nil
					}
					t.Fatalf("unexpected path %s", r.URL.Path)
					return nil, nil
				})
				_, err := c.ProbeServerV8(t.Context())
				if !errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
					t.Fatalf("want ErrLegacyV0UpgradeRequired, got %v", err)
				}
				ver, ok := domain.IsLegacyV0UpgradeRequired(err)
				if !ok || (v0Code == 200 && ver != "v7.3.12-3-plus") {
					t.Fatalf("legacy version mismatch: ok=%v ver=%q", ok, ver)
				}
				if writes.Load() != 0 || c.IsV8Verified() {
					t.Fatalf("writes=%d verified=%v", writes.Load(), c.IsV8Verified())
				}
				if !slices.Equal(routes, []string{"/prefix/v8/management/config", "/prefix/v0/management/config"}) {
					t.Fatalf("routes=%v", routes)
				}
			})
		}
	}

	t.Run("non_cpa_404_returns_endpoint_unavailable", func(t *testing.T) {
		var routes []string
		c := newRawClient(t, func(r *http.Request) (*http.Response, error) {
			routes = append(routes, r.URL.Path)
			return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("missing"))}, nil
		})
		_, err := c.ProbeServerV8(t.Context())
		var ce *domain.CPAError
		if !errors.As(err, &ce) || ce.Kind != domain.EndpointUnavailable || errors.Is(err, domain.ErrLegacyV0UpgradeRequired) {
			t.Fatalf("want EndpointUnavailable, got %v", err)
		}
		if !slices.Equal(routes, []string{"/prefix/v8/management/config", "/prefix/v0/management/config"}) {
			t.Fatalf("routes=%v", routes)
		}
	})

	t.Run("remote_metadata_only_default_zero_detail_body_fetches", func(t *testing.T) {
		var detailCalls atomic.Int32
		var summaryCalls atomic.Int32
		c := clientFor(t, t.Context(), func(r *http.Request) (int, string) {
			p := strings.TrimPrefix(r.URL.Path, "/prefix/v8/management/")
			if p == "observability/logs/errors" {
				summaryCalls.Add(1)
				return 200, `{"files":[{"name":"error-1.log","size":4096,"modified":1700000000}]}`
			}
			if strings.HasPrefix(p, "observability/logs/errors/") || strings.HasPrefix(p, "observability/logs/requests/") {
				detailCalls.Add(1)
				return 200, "=== REQUEST INFO ===\nMethod: POST\n"
			}
			return 404, ""
		})
		if !c.MetadataOnly() {
			t.Fatal("NewClient must default to MetadataOnly=true for remote/unmanaged nodes")
		}
		files, err := c.ErrorLogs(t.Context())
		if err != nil || len(files) != 1 || summaryCalls.Load() != 1 {
			t.Fatalf("metadata summary read failed: files=%v err=%v", files, err)
		}
		if _, err := c.ErrorLog(t.Context(), "error-1.log"); !errors.Is(err, ErrMetadataOnly) {
			t.Fatalf("ErrorLog must be blocked under MetadataOnly, got %v", err)
		}
		if _, err := c.RequestLog(t.Context(), "req-1"); !errors.Is(err, ErrMetadataOnly) {
			t.Fatalf("RequestLog must be blocked under MetadataOnly, got %v", err)
		}
		if detailCalls.Load() != 0 {
			t.Fatalf("MetadataOnly leaked %d detail body fetches", detailCalls.Load())
		}
	})

	t.Run("subroute_logs_403_does_not_trip_credentials", func(t *testing.T) {
		c := clientFor(t, t.Context(), func(r *http.Request) (int, string) {
			p := strings.TrimPrefix(r.URL.Path, "/prefix/v8/management/")
			switch p {
			case "observability/logs":
				return 403, `{"error":"waf blocked"}`
			case "credentials":
				return 200, `{"files":[{"id":"ok","auth_index":"ax","status":"active"}]}`
			default:
				return 404, ""
			}
		})
		if _, err := c.Logs(t.Context(), "", 0, 10); err == nil {
			t.Fatal("expected 403 on observability/logs")
		}
		files, err := c.AuthFiles(t.Context())
		if err != nil || len(files) != 1 || files[0].ID != "ok" {
			t.Fatalf("sub-route 403 tripped credentials: files=%v err=%v", files, err)
		}
	})
}

func TestRejectAndCircuit(t *testing.T) {
	life, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	status := 404
	c := clientFor(t, life, func(*http.Request) (int, string) { calls++; return status, fakeKey })
	for _, p := range []string{"observability/usage/queue", "requests/api-call", "plugins/store/:id/install", "plugin-routes/demo/action", "../config"} {
		if _, e := c.read(t.Context(), p, "", nil, 32, false); e == nil {
			t.Fatal("unsafe route", p)
		}
	}
	for _, id := range []string{"..", "a/b", "a%2fb", "a?x=1"} {
		if _, _, e := c.PluginConfig(t.Context(), id); e == nil {
			t.Fatal("unsafe id")
		}
	}
	if calls != 0 {
		t.Fatal("rejection reached network")
	}
	if _, e := c.Config(t.Context()); e == nil || c.Meta().Capabilities["GET /config"] != Unsupported || c.Meta().Capabilities["GET /observability/usage/queue"] != Blocked {
		t.Fatal("negotiation")
	}
	status = 403
	for i := 0; i < 2; i++ {
		_, e := c.Config(t.Context())
		var ce *domain.CPAError
		if !errors.As(e, &ce) || ce.Kind != domain.ManagementForbidden || ContainsAnySecret(e.Error(), canaries) {
			t.Fatal("auth circuit")
		}
	}
	if calls != 2 {
		t.Fatal("sticky 403 retried")
	}
	cancel()
	_, e := c.AuthFiles(t.Context())
	if e == nil || calls != 2 {
		t.Fatal("retired session")
	}
}

func TestCursorShapesAndResourceNegotiation(t *testing.T) {
	for _, file := range []string{"main.log", "main.log.2", "main-2026-01-01T09-00-00.123.log.gz"} {
		b, _ := json.Marshal(cursorWire{Version: 1, File: file, Fingerprint: "AQIDBAUGBwgJCgsM"})
		s := base64.RawURLEncoding.EncodeToString(b)
		if _, e := safeCursor(s); e != nil {
			t.Fatal(file, e)
		}
	}
	c := clientFor(t, t.Context(), func(*http.Request) (int, string) { return 404, "missing" })
	if _, _, e := c.PluginConfig(t.Context(), "missing"); e == nil || c.Meta().Capabilities["GET /config/plugins/configs/:id"] != Unknown {
		t.Fatal("an absent plugin incorrectly disabled the endpoint")
	}
}

func TestCompatibilityNestedKeysAndManagementEcho(t *testing.T) {
	c := clientFor(t, t.Context(), func(*http.Request) (int, string) {
		return 200, `[{"name":"management-fixture","keys":[{"api-key":"` + short + `","auth_index":"abc"},{"api-key":"` + fakeKey + `"}]}]`
	})
	d, e := c.Providers(t.Context(), "openai-compatibility")
	clean(t, d, e)
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "management-fixture") || len(d) != 1 || d[0].KeyCount != 2 || !d[0].Ref.HasAuthIndex || d[0].KeyHint != mask {
		t.Fatal("nested key projection")
	}
}

func TestBoundedDiagnosis(t *testing.T) {
	c := clientFor(t, t.Context(), func(*http.Request) (int, string) {
		return 200, "=== REQUEST INFO ===\nMethod: GET\n=== REQUEST BODY ===\n" + strings.Repeat("x\n", ErrorLogMaxBytes)
	}, WithLocalManaged(true))
	d, e := c.RequestLog(t.Context(), "req")
	clean(t, d, e)
	if !d.Truncated || d.RequestInfo["Method"] != "GET" {
		t.Fatal("expected bounded prefix")
	}
}
