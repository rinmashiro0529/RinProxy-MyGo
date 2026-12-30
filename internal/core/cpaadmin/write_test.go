package cpaadmin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
)

type writeDoer func(*http.Request, domain.Layer) (ports.HTTPResponse, error)

func (f writeDoer) Do(r *http.Request, l domain.Layer) (ports.HTTPResponse, error) { return f(r, l) }

func writer(t *testing.T, h writeDoer) *Client {
	t.Helper()
	s, _ := domain.NewCPAServer("https://admin.invalid/prefix")
	k, _ := domain.NewManagementKey("test-management-key")
	return NewClient(s, k, h, transport.NewManagementCoordinator(nil), t.Context())
}

type wireStep struct {
	method, route, body, response string
	status                        int
}

func step(method, route, body, response string) wireStep {
	return wireStep{method, route, body, response, 200}
}
func get(route, response string) wireStep { return step("GET", route, "", response) }

func scripted(t *testing.T, steps ...wireStep) *Client {
	t.Helper()
	n := 0
	t.Cleanup(func() {
		if n != len(steps) {
			t.Errorf("wire count %d want %d", n, len(steps))
		}
	})
	return writer(t, func(r *http.Request, l domain.Layer) (ports.HTTPResponse, error) {
		t.Helper()
		if n >= len(steps) {
			t.Fatalf("unexpected exchange %s %s", r.Method, r.URL.RequestURI())
		}
		s := steps[n]
		n++
		if r.Method != s.method || r.URL.RequestURI() != "/prefix/v8/management/"+s.route || r.URL.Host != "admin.invalid" || r.Header.Get("Authorization") != "Bearer test-management-key" || l != domain.Management || r.GetBody != nil {
			t.Fatalf("wrong route, authorization or rewindable request: got %s %s, want %s /prefix/v8/management/%s", r.Method, r.URL.RequestURI(), s.method, s.route)
		}
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		if s.body == "" {
			if len(raw) != 0 {
				t.Fatalf("unexpected request body %s", string(raw))
			}
		} else {
			a, e := decode(raw)
			b, f := decode([]byte(s.body))
			if e != nil || f != nil || !reflect.DeepEqual(a, b) {
				t.Fatalf("request fields differ for %s %s: got %s want %s", s.method, s.route, string(raw), s.body)
			}
		}
		return ports.HTTPResponse{StatusCode: s.status, Body: []byte(s.response)}, nil
	})
}

func verified(t *testing.T, r WriteOutcome, e error, areas ...string) {
	t.Helper()
	if e != nil || !r.PersistedVerified || !slices.Equal(r.AffectedAreas, areas) {
		t.Fatalf("outcome %+v err %v", r, e)
	}
}

func ptr[T any](v T) *T { return &v }

func TestWriteAccounts(t *testing.T) {
	ctx := t.Context()
	const inventory = `{"files":[{"name":"a.json","auth_index":"ax","disabled":false,"priority":0,"note":"ok","websockets":false,"last_refresh":"2026-01-01T00:00:00Z","unavailable":false,"cooldowns":[]}]}`
	c := scripted(t,
		step("PATCH", "credentials/status", `{"name":"a.json","auth_index":"ax","disabled":false}`, `{}`), get("credentials", inventory),
		step("PATCH", "credentials/fields", `{"name":"a.json","priority":0,"note":"ok","weight":null,"request_retry":null,"websockets":false}`, `{}`), get("credentials", inventory),
		step("POST", "credentials/refresh", `{"name":"a.json","auth_index":"ax"}`, `{"ok":true,"auth":{"metadata":{"token":"sensitive-refresh"},"attributes":{"k":"attr-canary"},"proxy_url":"http://credential@proxy.invalid","last_refreshed_at":"2026-01-01T00:00:00Z"}}`), get("credentials", inventory),
		step("POST", "credentials/refresh", `{"all":true}`, `{"ok":true,"results":[{"success":true},{"success":false,"error":"sensitive-refresh"}]}`),
		step("POST", "routing/cooldown/reset", `{"auth_index":"ax"}`, `{}`), get("credentials", inventory),
		step("DELETE", "plugins/demo/quota?auth_index=ax", "", `{}`), get("credentials", inventory),
	)
	r, e := c.SetAuthFileStatus(ctx, "a.json", "ax", false)
	verified(t, r, e, "accounts", "quotas")
	if !r.RuntimeVerified {
		t.Fatal("expected observed runtime")
	}
	r, e = c.PatchAuthFileFields(ctx, "a.json", AuthFileFieldsPatch{Priority: ptr(0), Note: ptr("ok"), Websockets: ptr(false), ClearWeight: true, ClearRequestRetry: true})
	verified(t, r, e, "accounts", "quotas")
	for _, all := range []bool{false, true} {
		name, id := "a.json", "ax"
		if all {
			name, id = "", ""
		}
		r, e := c.RefreshAuthFile(ctx, name, id, all)
		j, _ := json.Marshal(r)
		if e != nil || r.Succeeded != 1 || all != (r.Failed == 1) || ContainsAnySecret(string(j), []string{"metadata", "attributes", "proxy_url", "sensitive-refresh", "attr-canary", "credential@"}) {
			t.Fatal("refresh projection", e)
		}
	}
	for _, plugin := range []string{"", "demo"} {
		r, e = c.ResetQuota(ctx, "ax", plugin)
		verified(t, r, e, "accounts", "quotas")
	}
}

func TestWriteRejectsUnexpectedFieldsAndL4(t *testing.T) {
	c := scripted(t)
	ctx := t.Context()
	for _, k := range []string{"auth_index", "access_token", "op", "metadata", "proxy_url"} {
		var p AuthFileFieldsPatch
		if json.Unmarshal([]byte(`{"priority":1,"`+k+`":"secret"}`), &p) == nil {
			t.Fatal("accepted", k)
		}
	}
	for _, p := range []AuthFileFieldsPatch{{}, {Weight: ptr(2), ClearWeight: true}, {RequestRetry: ptr(4), ClearRequestRetry: true}} {
		if _, e := c.PatchAuthFileFields(ctx, "foo", p); e == nil {
			t.Fatal("invalid patch")
		}
	}
	for _, op := range []Operation{
		{"GET", "observability/usage/queue", L4},
		{"POST", "requests/api-call", L4},
		{"POST", "plugins/store/:id/install", L4},
		{"POST", "plugin-routes/*", L4},
		{"DELETE", "https://remote.invalid", L4},
	} {
		if _, e := c.mutate(ctx, op.Method, op.Path, "", nil, nil); e == nil {
			t.Fatal("unsafe route", op.Path)
		}
	}
	if _, e := c.ResetQuota(ctx, "ax", "../plugin"); e == nil {
		t.Fatal("unsafe plugin id")
	}
	if _, e := c.RefreshAuthFile(ctx, "one.json", "", true); e == nil {
		t.Fatal("ambiguous all")
	}
}

func TestRuntimeSettingsWireAndReconciliation(t *testing.T) {
	for key, spec := range settingSpecs {
		t.Run(key, func(t *testing.T) {
			var input, value any
			var secret []byte
			switch spec.kind {
			case "bool":
				input = true
			case "int":
				input = 3
			case "enum":
				input = "weighted-round-robin"
			case "proxy":
				secret = []byte(proxy)
			}
			value = input
			if secret != nil {
				value = proxy
			}
			j, _ := json.Marshal(value)
			c := scripted(t, step("PUT", spec.route, string(j), `{"status":"ok"}`), get(spec.route, string(j)))
			r, e := c.UpdateRuntimeSetting(t.Context(), key, input, secret)
			verified(t, r, e, "config")
			if r.RuntimeVerified || !bytes.Equal(secret, make([]byte, len(secret))) {
				t.Fatal("unexpected runtime proof or retained secret")
			}
		})
	}
	c := scripted(t, step("DELETE", "config/requests/proxy-url", "", `{"status":"ok"}`), wireStep{"GET", "config/requests/proxy-url", "", `{"error":"not_found"}`, 404})
	r, e := c.UpdateRuntimeSetting(t.Context(), "proxy-url", nil, nil)
	verified(t, r, e, "config")
	for k, v := range map[string]any{"config": "test", "routing/strategy": "typo", "debug": 1, "request-retry": 0.5, "proxy-url": proxy} {
		if _, e := c.UpdateRuntimeSetting(t.Context(), k, v, nil); e == nil {
			t.Fatal(k)
		}
	}
}

func TestProviderPatchMatrixAndOmission(t *testing.T) {
	for pool, p := range pools {
		t.Run(pool, func(t *testing.T) {
			ref := ResourceRef{Pool: pool, Index: 0}
			before := `[{"name":"pool","prefix":"old","base-url":"https://api.invalid","disable-cooling":true,"keys":[{"api-key":"synthetic-key","weight":5,"auth_index":"derived"}]}]`
			after := `[{"name":"pool","prefix":"new","base-url":"https://api.invalid","keys":[{"api-key":"synthetic-key","auth_index":"derived"}]}]`
			if pool == "openai-compatibility" {
				ref.MatchName = "pool"
				after = `[{"name":"pool","prefix":"new","base-url":"https://api.invalid","keys":[{"api-key":"synthetic-key","weight":5,"auth_index":"derived"}]}]`
			}
			c := scripted(t,
				get(p.route, before),
				step("PUT", p.route, after, `{"status":"ok"}`),
				get(p.route, after),
				get(p.route, after),
				step("PUT", p.route, `[]`, `{"status":"ok"}`),
				get(p.route, `[]`),
			)
			r, e := c.PatchProvider(t.Context(), ref, ProviderPatch{Prefix: ptr("new"), ClearWeight: pool != "openai-compatibility", ClearDisableCooling: true}, nil, nil)
			verified(t, r, e, "providers", "accounts", "quotas")
			r, e = c.DeleteProvider(t.Context(), ref)
			verified(t, r, e, "providers", "accounts", "quotas")
			bad := ProviderPatch{Disabled: ptr(true)}
			if pool == "openai-compatibility" {
				bad = ProviderPatch{Priority: ptr(1)}
			}
			if _, e = c.PatchProvider(t.Context(), ref, bad, nil, nil); e == nil {
				t.Fatal("unsupported patch accepted")
			}
		})
	}
}

func TestProviderSecretAndEmptyDeleteGuards(t *testing.T) {
	ctx := t.Context()
	for _, pool := range []string{"openai-compatibility", "xai", "codex", "gemini", "interactions", "vertex"} {
		p := pools[pool]
		var steps []wireStep
		patch := ProviderPatch{BaseURL: ptr("")}
		var key []byte
		if pool == "vertex" {
			patch = ProviderPatch{}
			key = []byte("  ")
		}
		if pool == "gemini" || pool == "interactions" {
			steps = []wireStep{get(p.route, `[{"base-url":"https://only.invalid","keys":[{}]}]`)}
		}
		c := scripted(t, steps...)
		if _, e := c.PatchProvider(ctx, ResourceRef{Pool: pool}, patch, key, nil); e == nil {
			t.Fatal("implicit deletion", pool)
		}
	}
	c := scripted(t,
		get("config/api-keys/codex", `[{"name":"codex-1","keys":[{}]}]`),
		step("PUT", "config/api-keys/codex", `[{"name":"codex-1","proxy-url":"`+proxy+`","keys":[{"api-key":"synthetic-new"}]}]`, `{"status":"ok"}`),
		get("config/api-keys/codex", `[{"name":"codex-1","proxy-url":"`+proxy+`","keys":[{"api-key":"synthetic-new"}]}]`),
	)
	k, u := []byte("synthetic-new"), []byte(proxy)
	r, e := c.PatchProvider(ctx, ResourceRef{Pool: "codex"}, ProviderPatch{}, k, u)
	verified(t, r, e, "providers", "accounts", "quotas")
	if !bytes.Equal(k, make([]byte, len(k))) || !bytes.Equal(u, make([]byte, len(u))) {
		t.Fatal("retained secret")
	}
	if _, e := c.PatchProvider(ctx, ResourceRef{Pool: "codex"}, ProviderPatch{Websockets: ptr(true)}, nil, nil); e == nil {
		t.Fatal("codex websockets")
	}
}

func TestClientKeyWritesAndClearLogs(t *testing.T) {
	ctx := t.Context()
	keys := func(s string) wireStep { return get("config/access/api-keys", `[`+s+`]`) }
	c := scripted(t,
		keys(`"old"`),
		step("PUT", "config/access/api-keys", `["old","new"]`, `{"status":"ok"}`),
		keys(`"old","new"`),
		keys(`"old","new"`),
		step("PUT", "config/access/api-keys", `["old","different"]`, `{"status":"ok"}`),
		keys(`"old","different"`),
		keys(`"old","different"`),
		step("PUT", "config/access/api-keys", `["different"]`, `{"status":"ok"}`),
		keys(`"different"`),
		step("DELETE", "observability/logs", "", `{"success":true,"removed":3,"message":"sensitive"}`),
		get("observability/logs?limit=1", `{"lines":[]}`),
	)
	k := []byte("new")
	r, e := c.AddClientAPIKey(ctx, k)
	verified(t, r, e, "providers", "inference")
	if !bytes.Equal(k, make([]byte, len(k))) {
		t.Fatal("add key retained")
	}
	k = []byte("different")
	r, e = c.ReplaceClientAPIKey(ctx, 1, k)
	verified(t, r, e, "providers", "inference")
	if !bytes.Equal(k, make([]byte, len(k))) {
		t.Fatal("replace key retained")
	}
	r, e = c.DeleteClientAPIKey(ctx, 0)
	verified(t, r, e, "providers", "inference")
	result, e := c.ClearLogs(ctx)
	verified(t, result.WriteOutcome, e, "logs")
	if result.Removed != 3 {
		t.Fatal("log count")
	}
}

func TestV8OperationalWrites(t *testing.T) {
	c := scripted(t,
		step("POST", "models/refresh", "", `{"status":"ok"}`),
		step("DELETE", "routing/session-affinity", "", `{"status":"ok"}`),
	)
	r, e := c.RefreshModels(t.Context())
	verified(t, r, e, "models")
	r, e = c.DeleteSessionAffinity(t.Context())
	verified(t, r, e, "routing")
}

func TestUnverifiedNeverRetriesAnd403TripsCircuit(t *testing.T) {
	ctx := t.Context()
	route := settingSpecs["debug"].route
	for _, read := range []wireStep{get(route, `false`), get(route, `{}`), {method: "GET", route: route, status: 503, response: "sensitive"}} {
		c := scripted(t, step("PUT", route, `true`, `{"status":"ok"}`), read)
		r, e := c.UpdateRuntimeSetting(ctx, "debug", true, nil)
		if e != nil || r.Status != "persisted_unverified" || r.PersistedVerified || r.RuntimeVerified {
			t.Fatal("false verification", e)
		}
	}
	c := scripted(t, wireStep{"PUT", route, `true`, "secret error", 403})
	for range 2 {
		_, e := c.UpdateRuntimeSetting(ctx, "debug", true, nil)
		var ce *domain.CPAError
		if !errors.As(e, &ce) || ce.Kind != domain.ManagementForbidden {
			t.Fatal("403 circuit", e)
		}
	}
}

func TestWriteSingleFlightThroughReadback(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	c := writer(t, func(r *http.Request, _ domain.Layer) (ports.HTTPResponse, error) {
		body := `{}`
		if r.Method == "GET" {
			close(entered)
			<-release
			body = `true`
		}
		return ports.HTTPResponse{StatusCode: 200, Body: []byte(body)}, nil
	})
	done := make(chan error, 1)
	go func() { _, e := c.UpdateRuntimeSetting(t.Context(), "debug", true, nil); done <- e }()
	<-entered
	_, e := c.DeleteClientAPIKey(t.Context(), 0)
	close(release)
	if !errors.Is(e, ErrWriteBusy) || <-done != nil {
		t.Fatal("concurrent write entered")
	}
}

func TestLogPageRedactsEarlierFreeTextEcho(t *testing.T) {
	c := clientFor(t, t.Context(), func(*http.Request) (int, string) {
		return 200, `{"lines":["level=info msg=\"server rejected tiny-alias\"","level=warn authorization=\"Bearer tiny-alias\""]}`
	})
	page, e := c.Logs(t.Context(), "", 0, 10)
	if e != nil || strings.Contains(strings.Join(page.Lines, " "), "tiny-alias") {
		t.Fatal("free-text credential echo escaped page projection", e)
	}
}

func TestLogDiagnosticsWithoutCredentialEcho(t *testing.T) {
	b, e := newBroker(nil, "management-fixture")
	if e != nil {
		t.Fatal(e)
	}
	msg := `level=error msg="upstream request failed" provider=codex status=429`
	if s := b.logLine(msg); s != msg {
		t.Fatal("ordinary diagnostic fields were lost")
	}
	for _, s := range []string{msg + ` api_key="secret value"`, `msg="management-fixture"`, `msg="Basic shortCanary"`, `msg="Token shortCanary"`, `msg="proxy https://userCanary:shortCanary@proxy.invalid/"`, `msg="failed" authorization="Bearer shortCanary"`, `cookie=key=shortCanary; second=secret`, `msg="failed password: secret value"`} {
		if ContainsAnySecret(b.logLine(s), []string{"management-fixture", "userCanary", "shortCanary", "secret value"}) {
			t.Fatal("log projection leaked")
		}
	}
	if len([]rune(b.logLine(`msg="`+strings.Repeat("界", 800)+`"`))) != 512 {
		t.Fatal("diagnostic limit")
	}
}
