package bridge_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/transport"
	"cpa-quota-mygo/internal/platform/input"
	"github.com/egoist/mygo"

	_ "modernc.org/sqlite"
)

type adminRoundTrip func(*http.Request) (*http.Response, error)

func (f adminRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCPAAdminBridgeAccess(t *testing.T) {
	clock := ports.SystemClock{}
	wire := adminRoundTrip(func(*http.Request) (*http.Response, error) {
		t.Fatal("unauthorized, invalid or offline call reached transport")
		return nil, nil
	})
	w := app.NewCPAAdminWorkspace(connection.New(absent{}, &ramPrefs{}, transport.NewClient(wire, clock), clock), nil, nil)
	t.Cleanup(w.Close)
	owner := new(atomic.Pointer[mygo.Page])
	owner.Store(new(mygo.Page))
	var hwnd atomic.Uintptr
	svc := bridge.NewCPAAdminService(w, owner, hwnd.Load)
	main := capCaller{t.Context(), owner.Load()}
	denied := func(ctx context.Context) {
		t.Helper()
		v, err := svc.GetSnapshot(ctx)
		if v.Epoch != "" || err == nil || err.Error() != "invalid_caller" {
			t.Fatal("unauthorized snapshot")
		}
		_, a := svc.SetReadOnlyLock(ctx, false)
		_, b := svc.RefreshOverview(ctx)
		_, c := svc.RefreshSection(ctx, "?")
		_, d := svc.LoadAuthFileModels(ctx, "")
		_, e := svc.LoadPluginConfig(ctx, "")
		_, f := svc.LoadLogs(ctx, "", -1, 0)
		_, g := svc.LoadErrorLog(ctx, "")
		_, h := svc.LoadRequestLog(ctx, "")
		_, i := svc.ListDesiredChanges(ctx)
		_, j := svc.ReconcileRuntimeSettingChange(ctx, "chg-1")
		for _, err := range append([]error{a, b, c, d, e, f, g, h, i, j, svc.Watch(ctx, nil)}, callAdminWrites(ctx, svc)...) {
			if err == nil || err.Error() != "invalid_caller" {
				t.Fatal("caller validation must precede argument and session checks", err)
			}
		}
	}
	denied(main) // Correct page, no HWND.
	hwnd.Store(42)
	denied(t.Context())
	denied(capCaller{t.Context(), new(mygo.Page)})
	v, err := svc.GetSnapshot(main)
	if err != nil || !v.ReadOnlyLock || v.Epoch == "" {
		t.Fatal("invalid initial snapshot", err)
	}
	if _, err = svc.RefreshOverview(main); err == nil || err.Error() != "not_connected" {
		t.Fatal("expected safe offline failure", err)
	}
	if _, err = svc.LoadLogs(main, "", 0, 50); err == nil || err.Error() != "not_connected" {
		t.Fatal("expected safe offline detail failure", err)
	}
	_, a := svc.RefreshSection(main, "usage-queue")
	_, b := svc.LoadPluginConfig(main, "x/install")
	_, c := svc.LoadAuthFileModels(main, strings.Repeat("a", 256))
	_, d := svc.LoadErrorLog(main, "..")
	_, e := svc.LoadRequestLog(main, "\t")
	_, f := svc.LoadLogs(main, "", -1, 50)
	for _, err := range []error{a, b, c, d, e, f} {
		if err == nil || err.Error() != "invalid_argument" {
			t.Fatal("expected safe invalid-argument failure", err)
		}
	}
}

const (
	adminMgmtCanary  = "CANARY_SECRET_MANAGEMENT_8b09"
	adminKeyCanary   = "CANARY_SECRET_PROVIDER_15d7"
	adminShortCanary = "abc897"
	adminTokenCanary = "CANARY_SECRET_TOKEN_78f5"
	adminErrorCanary = "CANARY_SECRET_HTTP_BODY_3570"
)

func adminService(t *testing.T, wire adminRoundTrip) (*connection.Manager, *app.CPAAdminWorkspace, bridge.CPAAdminService, context.Context) {
	return adminServiceWithInput(t, wire, nil, nil)
}

func adminServiceWithInput(t *testing.T, wire adminRoundTrip, secret ports.NativeSecretInput, confirm ports.NativeConfirmInput) (*connection.Manager, *app.CPAAdminWorkspace, bridge.CPAAdminService, context.Context) {
	t.Helper()
	clock := ports.SystemClock{}
	m := connection.New(absent{}, &ramPrefs{}, transport.NewClient(wire, clock), clock)
	w := app.NewCPAAdminWorkspace(m, secret, confirm)
	t.Cleanup(w.Close)
	owner := new(atomic.Pointer[mygo.Page])
	owner.Store(new(mygo.Page))
	return m, w, bridge.NewCPAAdminService(w, owner, func() uintptr { return 42 }), capCaller{t.Context(), owner.Load()}
}

func adminConnect(t *testing.T, m *connection.Manager, addr string) string {
	t.Helper()
	old, _ := m.Watch()
	target := addr
	if !strings.Contains(target, "://") {
		target = "https://" + target
	}
	s, err := domain.NewCPAServer(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Connect(s, []byte(adminMgmtCanary), false); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		v, changed := m.Watch()
		if v.State == "connected" && v.Epoch != old.Epoch {
			return v.Epoch
		}
		if v.LastAttempt == "failed" {
			t.Fatal("mock connection failed", v.LastError)
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("mock connection not accepted")
		}
	}
}

func adminResponse(status int, body string) (*http.Response, error) {
	h := http.Header{}
	h.Set("X-Cpa-Version", "v8.1.40")
	h.Set("X-Cpa-Commit", "8f22abcb")
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}, nil
}

func assertAdminClean(t *testing.T, values ...any) {
	t.Helper()
	b, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range []string{adminMgmtCanary, adminKeyCanary, adminShortCanary, adminTokenCanary, adminErrorCanary, "canaryProxyUser", "canaryProxyPass"} {
		if strings.Contains(string(b), canary) {
			t.Fatal("secret found in serialized admin IPC")
		}
	}
}

func TestCPAAdminBridgeReads(t *testing.T) {
	const proxy = "https://canaryProxyUser:canaryProxyPass@proxy.invalid:1234/v1"
	const log = "=== REQUEST INFO ===\nURL: /v1/chat/completions?token=" + adminTokenCanary + "\nMethod: POST\n=== HEADERS ===\nAuthorization: Bearer " + adminMgmtCanary + "\nX-Custom: " + adminShortCanary + "\n=== REQUEST BODY ===\n" + adminKeyCanary + "\n=== API RESPONSE ===\nHTTP Status: 429\n" + adminErrorCanary + "\n"
	rows := map[string]string{
		"config": `{
			"config-version":8,
			"observability":{"logs":{"debug":true}},
			"requests":{"proxy-url":"` + proxy + `"},
			"access":{"api-keys":["` + adminShortCanary + `"]}
		}`,
		"credentials":                           `{"files":[{"id":"a","auth_index":"ax","name":"a.json","disabled":true,"status_message":"echo ` + adminMgmtCanary + `","account":"` + adminShortCanary + `","token":"` + adminTokenCanary + `"}]}`,
		"credentials/models":                    `{"models":[{"id":"m","display_name":"Model"}]}`,
		"config/access/api-keys":                `["` + adminShortCanary + `","` + adminKeyCanary + `"]`,
		"observability/usage/api-keys":          `{"custom":{"` + proxy + `|` + adminKeyCanary + `":{"success":2}}}`,
		"config/oauth/excluded-models":          `{"codex":["skip-*"]}`,
		"config/oauth/model-alias":              `{}`,
		"config/oauth/request-scoped-errors":    `{}`,
		"plugins":                               `{"plugins":[{"id":"sample","enabled":true,"supports_quota":true,"quota_provider":"codex","metadata":{"token":"` + adminTokenCanary + `"}}]}`,
		"plugins/store":                         `{"plugins":[{"id":"sample","installed":true,"token":"` + adminTokenCanary + `"}]}`,
		"config/plugins/configs/sample":         `{"name":"` + adminShortCanary + `","token":"` + adminTokenCanary + `","proxy-url":"` + proxy + `"}`,
		"observability/logs":                    `{"lines":["[2026-01-02 03:04:05] [error] ` + adminShortCanary + `"],"line-count":1,"latest-timestamp":5}`,
		"observability/logs/errors":             `{"files":[{"name":"error-a.log","size":131,"modified":123}]}`,
		"observability/logs/errors/error-a.log": log,
		"observability/logs/requests/req":       log,
	}
	pools := []string{"claude", "openai-compatibility", "gemini", "codex", "xai", "meta", "vertex", "interactions"}
	for _, pool := range pools {
		route := "config/api-keys/" + pool
		rows[route] = `[{"name":"example","models":[{"name":"m","alias":"m2"}],"prefix":"custom","proxy-url":"` + proxy + `","headers":{"X-Custom":"` + adminShortCanary + `"},"keys":[{"api-key":"` + adminKeyCanary + `"}]}]`
	}
	var latestAvailable atomic.Bool
	var remoteDetailFetches atomic.Int32
	m, w, svc, ctx := adminService(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+adminMgmtCanary {
			t.Error("unexpected mock request method or credential")
			return adminResponse(http.StatusBadRequest, "")
		}
		if r.URL.Host != "first.invalid" && r.URL.Host != "127.0.0.1:8317" {
			t.Errorf("unexpected mock host %q", r.URL.Host)
			return adminResponse(http.StatusBadRequest, "")
		}
		if r.URL.Path == "/v0/management/quota/providers" {
			return adminResponse(http.StatusNotFound, adminErrorCanary)
		}
		if !strings.HasPrefix(r.URL.Path, "/v8/management/") {
			t.Errorf("unexpected non-v8 route %q", r.URL.Path)
			return adminResponse(http.StatusBadRequest, "")
		}
		route := strings.TrimPrefix(r.URL.Path, "/v8/management/")
		if r.URL.Host == "first.invalid" && (strings.HasPrefix(route, "observability/logs/errors/") || strings.HasPrefix(route, "observability/logs/requests/")) {
			remoteDetailFetches.Add(1)
		}
		switch route {
		case "server/latest-version":
			if latestAvailable.Load() {
				return adminResponse(http.StatusOK, `{"latest-version":"v8.2.0"}`)
			}
			return adminResponse(http.StatusNotFound, adminErrorCanary)
		case "observability/logs/requests/missing":
			return adminResponse(http.StatusNotFound, adminErrorCanary)
		case "credentials/models":
			if r.URL.Query().Get("name") != "a.json" {
				t.Error("incorrect credentials/models name query")
			}
		case "observability/logs":
			if r.URL.Query().Get("after") != "3" || r.URL.Query().Get("limit") != "20" {
				t.Error("incorrect log page query")
			}
		}
		body, ok := rows[route]
		if !ok {
			t.Errorf("unexpected mock route %q", route)
			return adminResponse(http.StatusBadRequest, "")
		}
		return adminResponse(http.StatusOK, body)
	})
	epoch := adminConnect(t, m, "first.invalid")
	before, wake := w.Watch()
	overview, err := svc.RefreshOverview(ctx)
	if err != nil || overview.Epoch != epoch || overview.Config == nil || len(overview.AuthFiles) != 1 || len(overview.Plugins) != 1 || overview.LastLoadedAt == "" || overview.Meta.Version != "v8.1.40" || overview.SectionErrors["latestVersion"] != "endpointUnavailable" || overview.Meta.Capabilities["GET /server/latest-version"] != cpaadmin.Unsupported {
		t.Fatal("partial overview did not retain successful sections", err)
	}
	for _, route := range []string{"GET /observability/usage/queue", "POST /requests/api-call", "POST /plugins/store/:id/install", "* /plugin-routes/*"} {
		if overview.Meta.Capabilities[route] != cpaadmin.Blocked {
			t.Fatal("unsafe management operation is not blocked", route)
		}
	}
	select {
	case <-wake:
	default:
		t.Fatal("refresh did not wake workspace subscribers")
	}
	after, _ := w.Watch()
	if after.Seq != overview.Seq || after.Seq == before.Seq || after.Version != 1 || after.Kind != "snapshot" || after.Payload.Epoch != epoch {
		t.Fatal("refresh event metadata mismatch")
	}
	latestAvailable.Store(true)
	ready, err := svc.RefreshOverview(ctx)
	if err != nil || ready.SectionErrors["latestVersion"] != "" || ready.Meta.LatestVersion != "v8.2.0" || overview.SectionErrors["latestVersion"] == "" {
		t.Fatal("retry did not clear section error or mutated earlier snapshot", err)
	}
	providers, err := svc.RefreshSection(ctx, "providers")
	if err != nil || len(providers.Providers) != 8 || len(providers.ModelRoutes["m"]) != 8 || len(providers.ModelRoutes["custom/m2"]) != 8 || providers.APIKeys == nil || providers.APIKeys.Count != 2 || len(providers.APIKeyUsage) != 1 || providers.OAuthRules == nil || len(providers.OAuthRules.ExcludedModels["codex"]) != 1 {
		t.Fatal("missing provider, key, or route projections", err)
	}
	for _, pool := range pools {
		if len(providers.Providers[pool]) != 1 || providers.Providers[pool][0].Ref.Pool != pool {
			t.Fatal("missing pool projection", pool)
		}
	}
	plugins, err := svc.RefreshSection(ctx, "plugins")
	if err != nil || len(plugins.PluginStore) != 1 || !plugins.PluginStore[0].Installed {
		t.Fatal("missing plugin store", err)
	}
	archives, err := svc.RefreshSection(ctx, "errorLogs")
	if err != nil || len(archives.ErrorLogs) != 1 || archives.ErrorLogs[0].Name != "error-a.log" {
		t.Fatal("missing error log inventory", err)
	}
	models, err := svc.LoadAuthFileModels(ctx, "a.json")
	if err != nil || models.Name != "a.json" || len(models.Models) != 1 || models.Models[0].ID != "m" {
		t.Fatal("missing account models", err)
	}
	if _, err = svc.LoadPluginConfig(ctx, adminMgmtCanary); err == nil || err.Error() != "invalid_argument" {
		t.Fatal("management credential accepted as a plugin selector")
	}
	plugin, err := svc.LoadPluginConfig(ctx, "sample")
	if err != nil || plugin.ID != "sample" || !json.Valid([]byte(plugin.MaskedJSON)) || plugin.RedactedFieldCount < 1 {
		t.Fatal("missing masked plugin config", err)
	}
	page, err := svc.LoadLogs(ctx, "", 3, 20)
	if err != nil || page.LineCount != 1 || len(page.Lines) != 1 || !strings.Contains(page.Lines[0], "ERROR") {
		t.Fatal("missing sanitized log page", err)
	}

	// Remote non-loopback node strictly enforces 3B Metadata-Only (0 detail body fetches).
	if _, err = svc.LoadErrorLog(ctx, "error-a.log"); err == nil || err.Error() != "requestRejected" {
		t.Fatalf("remote node must block LoadErrorLog under Metadata-Only, got %v", err)
	}
	if _, err = svc.LoadRequestLog(ctx, "req"); err == nil || err.Error() != "requestRejected" {
		t.Fatalf("remote node must block LoadRequestLog under Metadata-Only, got %v", err)
	}
	if remoteDetailFetches.Load() != 0 {
		t.Fatalf("remote Metadata-Only leaked %d detail body fetches", remoteDetailFetches.Load())
	}

	for range 33 {
		if _, err = svc.LoadAuthFileModels(ctx, "a.json"); err != nil {
			t.Fatal(err)
		}
	}
	if history := w.Snapshot().RecentOps; len(history) != 32 || history[0].Target != "authFileModels" || history[0].ID == history[31].ID || history[31].At == "" {
		t.Fatal("recent history was not bounded to newest operations")
	}

	// Local loopback managed node permits bounded sanitized diagnostic log reads.
	adminConnect(t, m, "https://127.0.0.1:8317")
	diagnosis, err := svc.LoadErrorLog(ctx, "error-a.log")
	if err != nil || diagnosis.Status != 429 || diagnosis.RequestInfo["URL"] != "/v1/chat/completions" || diagnosis.Headers["Authorization"] == "" {
		t.Fatal("missing local error-log diagnosis", err)
	}
	request, err := svc.LoadRequestLog(ctx, "req")
	if err != nil || request.Status != 429 {
		t.Fatal("missing local request-log diagnosis", err)
	}
	if _, err = svc.LoadRequestLog(ctx, "missing"); err == nil || err.Error() != "endpointUnavailable" {
		t.Fatal("incorrect detail error projection", err)
	}
	assertAdminClean(t, overview, ready, providers, plugins, archives, models, plugin, page, diagnosis, request, err.Error(), w.Snapshot(), after)
}

func TestCPAAdminBridgeEpochInvalidation(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var delay atomic.Bool
	m, w, svc, ctx := adminService(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			return adminResponse(http.StatusOK, `{"files":[]}`)
		case "/v8/management/plugins":
			return adminResponse(http.StatusOK, `{"plugins":[]}`)
		case "/v0/management/quota/providers":
			return adminResponse(http.StatusNotFound, `{}`)
		case "/v8/management/config":
			if r.URL.Host == "first.invalid" && delay.Load() {
				close(entered)
				<-release // An uncooperative transport returns after lease cancellation.
			}
			return adminResponse(http.StatusOK, `{"config-version":8,"observability":{"logs":{"debug":true}}}`)
		default:
			t.Errorf("unexpected epoch-test route %s", r.URL.Path)
			return adminResponse(http.StatusBadRequest, "")
		}
	})
	defer closeIfOpen(release)
	assertCleared := func(ep string, old app.CPAAdminEvent, wake <-chan struct{}) app.CPAAdminSnapshot {
		t.Helper()
		// No new Snapshot()/Watch() call before this select: test active notification.
		select {
		case <-wake:
		case <-time.After(3 * time.Second):
			t.Fatal("connection retirement did not wake subscribers")
		}
		v, err := svc.GetSnapshot(ctx)
		oldSeq, _ := strconv.ParseUint(old.Seq, 10, 64)
		newSeq, _ := strconv.ParseUint(v.Seq, 10, 64)
		if err != nil || v.Epoch != ep || v.Epoch == old.Epoch || newSeq <= oldSeq || v.Config != nil || v.LastLoadedAt != "" || v.Meta.Version != "" || len(v.Meta.Capabilities)+len(v.SectionErrors)+len(v.RecentOps) != 0 || !v.ReadOnlyLock {
			t.Fatal("retired data or lock state carried over", err)
		}
		return v
	}
	adminConnect(t, m, "first.invalid")
	if v, err := svc.RefreshSection(ctx, "config"); err != nil || v.Config == nil {
		t.Fatal("missing active config", err)
	}
	if v, err := svc.SetReadOnlyLock(ctx, false); err != nil || v.ReadOnlyLock {
		t.Fatal("lock did not change", err)
	}
	delay.Store(true)
	result := make(chan error, 1)
	go func() { _, err := svc.RefreshSection(ctx, "config"); result <- err }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("old refresh did not enter transport")
	}
	if _, err := svc.RefreshOverview(ctx); err == nil || err.Error() != "busy" {
		t.Fatal("concurrent refresh was not throttled", err)
	}
	old, wake := w.Watch()
	v := assertCleared(adminConnect(t, m, "second.invalid"), old, wake)
	close(release)
	select {
	case err := <-result:
		if err == nil || err.Error() != "session_changed" {
			t.Fatal("late result did not fail safely", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("late refresh did not complete")
	}
	if got := w.Snapshot(); got.Seq != v.Seq || got.Config != nil {
		t.Fatal("late refresh republished an old result")
	}
	if v, err := svc.RefreshSection(ctx, "config"); err != nil || v.Config == nil {
		t.Fatal("new epoch could not refresh", err)
	}
	old, wake = w.Watch()
	if err := m.Forget(); err != nil {
		t.Fatal(err)
	}
	state, _ := m.Watch()
	assertCleared(state.Epoch, old, wake)
	if _, err := svc.RefreshOverview(ctx); err == nil || err.Error() != "not_connected" {
		t.Fatal("forgotten session remained usable", err)
	}
}

func callAdminWrites(ctx context.Context, svc bridge.CPAAdminService) []error {
	_, a := svc.SetAuthFileStatus(ctx, "a.json", "ax", true)
	_, b := svc.PatchAuthFileFields(ctx, "a.json", cpaadmin.AuthFileFieldsPatch{})
	_, c := svc.RefreshAuthFile(ctx, "a.json", "ax", false, "")
	_, d := svc.ResetQuota(ctx, "ax", "", "")
	_, e := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	_, f := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "request-log", Value: true})
	_, g := svc.PatchProvider(ctx, app.ProviderPatchRequest{})
	_, h := svc.DeleteProvider(ctx, cpaadmin.ResourceRef{Pool: "claude"}, "")
	_, i := svc.AddClientAPIKey(ctx, "secret", "")
	_, j := svc.ReplaceClientAPIKey(ctx, 0, "secret", "")
	_, k := svc.DeleteClientAPIKey(ctx, 0, "")
	_, l := svc.ClearLogs(ctx, "")
	_, m := svc.DistributeCredentialByRef(ctx, app.DistributeCredentialRefRequest{SourceNamespace: string(ports.SubAuth), SourceRef: "slot", CredentialName: "slot.json"})
	_, n := svc.PromptConfirm(ctx, app.ConfirmRequest{Action: "clearLogs"})
	_, o := svc.PromptAdminSecret(ctx, "client-api-key")
	return []error{a, b, c, d, e, f, g, h, i, j, k, l, m, n, o}
}

func TestCPAAdminBridgeWriteGuards(t *testing.T) {
	var requests atomic.Int32
	m, _, svc, ctx := adminService(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet ||
			(r.URL.Path != "/v8/management/credentials" &&
				r.URL.Path != "/v8/management/plugins" &&
				r.URL.Path != "/v0/management/quota/providers") {
			requests.Add(1)
		}
		if r.URL.Path == "/v8/management/plugins" {
			return adminResponse(http.StatusOK, `{"plugins":[]}`)
		}
		if r.URL.Path == "/v0/management/quota/providers" {
			return adminResponse(http.StatusNotFound, `{}`)
		}
		return adminResponse(http.StatusOK, `{"files":[]}`)
	})
	adminConnect(t, m, "locked.invalid")
	for i, err := range callAdminWrites(ctx, svc) {
		if err == nil || err.Error() != "admin_read_only_locked" {
			t.Errorf("guard %d: expected read-only lock, got %v", i, err)
		}
	}
	svc.SetReadOnlyLock(ctx, false)
	_, a := svc.PromptConfirm(ctx, app.ConfirmRequest{Action: "clearLogs"})
	_, b := svc.PromptAdminSecret(ctx, "client-api-key")
	_, c := svc.ClearLogs(ctx, "fake")
	for _, err := range []error{a, b, c} {
		if err == nil || err.Error() != "native_input_unavailable" {
			t.Fatal("nil native ports must fail closed", err)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("a rejected operation reached the transport")
	}
}

func TestCPAAdminBridgeWrites(t *testing.T) {
	const proxy = "https://canaryProxyUser:canaryProxyPass@proxy.invalid:1234/v1"
	const stamp = "2026-11-30T14:07:00Z"
	var mu sync.Mutex
	account := map[string]any{
		"name":        "a.json",
		"auth_index":  "ax",
		"disabled":    false,
		"unavailable": false,
		"cooldowns":   []any{},
		"token":       adminTokenCanary,
	}
	provider := []any{map[string]any{"base-url": "https://original.invalid", "keys": []any{map[string]any{"api-key": adminShortCanary}}}}
	keys := []any{adminShortCanary}
	settings := map[string]any{"debug": false, "request-log": false, "proxy-url": ""}
	lines := []string{"[error] " + adminErrorCanary}
	var inventoryReads, writes atomic.Int32
	var nativeValue string
	secret := input.NewAdminSecret(func(_ context.Context, owner uintptr, destination string) ([]byte, bool, error) {
		if owner != 42 || !strings.HasPrefix(destination, "https://writes.invalid · ") || !strings.Contains(destination, "epoch ") {
			t.Error("secret prompt lacked the trusted owner and session target")
		}
		return []byte(nativeValue), false, nil
	}, time.Now, 2*time.Minute)
	var lastPlan ports.ConfirmPlan
	var cancelled bool
	confirm := input.NewConfirm(func(_ context.Context, owner uintptr, plan ports.ConfirmPlan) (bool, error) {
		if owner != 42 || plan.Target != "https://writes.invalid" || plan.RiskLevel != "L3" || plan.Summary == "" {
			t.Error("confirmation must show the actual trusted target and risk")
		}
		lastPlan = plan
		return !cancelled, nil
	}, time.Now)
	m, w, svc, ctx := adminServiceWithInput(t, func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Host != "writes.invalid" || r.Header.Get("Authorization") != "Bearer "+adminMgmtCanary {
			t.Error("incorrect write request origin or credentials")
		}
		if r.URL.Path == "/v0/management/quota/providers" {
			return adminResponse(http.StatusNotFound, adminErrorCanary)
		}
		if !strings.HasPrefix(r.URL.Path, "/v8/management/") {
			t.Errorf("unexpected non-v8 path %s", r.URL.Path)
			return adminResponse(http.StatusBadRequest, "")
		}
		jsonResponse := func(v any) (*http.Response, error) {
			body, _ := json.Marshal(v)
			return adminResponse(http.StatusOK, string(body))
		}
		route := strings.TrimPrefix(r.URL.Path, "/v8/management/")
		if r.Method == http.MethodGet {
			switch route {
			case "credentials":
				inventoryReads.Add(1)
				return jsonResponse(map[string]any{"files": []any{account}})
			case "plugins":
				return adminResponse(http.StatusOK, `{"plugins":[]}`)
			case "config/api-keys/claude":
				return jsonResponse(provider)
			case "config/access/api-keys":
				return jsonResponse(keys)
			case "config":
				reqBlock := map[string]any{}
				if settings["proxy-url"] != "" {
					reqBlock["proxy-url"] = settings["proxy-url"]
				}
				return jsonResponse(map[string]any{
					"config-version": 8,
					"observability": map[string]any{
						"logs": map[string]any{
							"debug":       settings["debug"],
							"request-log": settings["request-log"],
						},
					},
					"requests": reqBlock,
					"access": map[string]any{
						"api-keys": keys,
					},
					"api-keys": map[string]any{
						"claude": provider,
					},
				})
			case "config/observability/logs/debug":
				return jsonResponse(settings["debug"])
			case "config/observability/logs/request-log":
				return jsonResponse(settings["request-log"])
			case "config/requests/proxy-url":
				if settings["proxy-url"] == "" {
					return adminResponse(http.StatusNotFound, `{"error":"not_found"}`)
				}
				return jsonResponse(settings["proxy-url"])
			case "observability/logs":
				return jsonResponse(map[string]any{"lines": lines})
			case "config/oauth/model-alias", "config/oauth/excluded-models", "config/oauth/request-scoped-errors":
				return jsonResponse(map[string]any{})
			case "config/api-keys/gemini", "config/api-keys/openai-compatibility", "config/api-keys/codex", "config/api-keys/xai", "config/api-keys/meta", "config/api-keys/vertex", "config/api-keys/interactions":
				return jsonResponse([]any{})
			case "observability/usage/api-keys":
				return jsonResponse(map[string]any{})
			default:
				t.Errorf("unexpected GET %s", route)
				return adminResponse(http.StatusNotFound, adminErrorCanary)
			}
		}
		writes.Add(1)
		var rawBody []byte
		if r.Body != nil {
			rawBody, _ = io.ReadAll(r.Body)
		}
		var bodyObj map[string]any
		if len(rawBody) > 0 {
			_ = json.Unmarshal(rawBody, &bodyObj)
		}
		switch r.Method + " " + route {
		case "PATCH credentials/status":
			if bodyObj["name"] != "a.json" || bodyObj["auth_index"] != "ax" {
				t.Error("status write used the wrong target")
			}
			account["disabled"] = bodyObj["disabled"]
		case "PATCH credentials/fields":
			if _, ok := bodyObj["auth_index"]; ok || len(bodyObj) != 3 {
				t.Error("auth fields patch did not enforce the whitelist")
			}
			account["priority"], account["weight"] = bodyObj["priority"], bodyObj["weight"]
		case "POST credentials/refresh":
			account["last_refresh"] = stamp
			return adminResponse(http.StatusOK, `{"ok":true,"auth":{"last_refreshed_at":"`+stamp+`","metadata":{"access_token":"`+adminTokenCanary+`"}}}`)
		case "POST routing/cooldown/reset":
			if bodyObj["auth_index"] != "ax" {
				t.Error("quota reset used the wrong target")
			}
			account["cooldowns"], account["unavailable"] = []any{}, false
		case "DELETE plugins/sample/quota":
			if r.URL.Query().Get("auth_index") != "ax" {
				t.Error("plugin quota reset used the wrong target")
			}
			account["cooldowns"], account["unavailable"] = []any{}, false
		case "PUT config/api-keys/claude":
			var nextList []any
			if err := json.Unmarshal(rawBody, &nextList); err != nil {
				t.Errorf("invalid claude pool PUT body: %v", err)
			}
			provider = nextList
		case "PUT config/observability/logs/debug":
			var val bool
			if err := json.Unmarshal(rawBody, &val); err != nil {
				t.Errorf("invalid debug PUT body: %v", err)
			}
			settings["debug"] = val
		case "PUT config/observability/logs/request-log":
			var val bool
			if err := json.Unmarshal(rawBody, &val); err != nil {
				t.Errorf("invalid request-log PUT body: %v", err)
			}
			settings["request-log"] = val
		case "PUT config/requests/proxy-url":
			var val string
			if err := json.Unmarshal(rawBody, &val); err != nil {
				t.Errorf("invalid proxy-url PUT body: %v", err)
			}
			settings["proxy-url"] = val
		case "DELETE config/requests/proxy-url":
			settings["proxy-url"] = ""
		case "PUT config/access/api-keys":
			var nextKeys []any
			if err := json.Unmarshal(rawBody, &nextKeys); err != nil {
				t.Errorf("invalid access/api-keys PUT body: %v", err)
			}
			keys = nextKeys
		case "DELETE observability/logs":
			n := len(lines)
			lines = lines[:0]
			return jsonResponse(map[string]any{"success": true, "removed": n})
		default:
			t.Errorf("unexpected write %s %s", r.Method, route)
			return adminResponse(http.StatusNotFound, adminErrorCanary)
		}
		return adminResponse(http.StatusOK, `{"ok":true}`)
	}, secret, confirm)
	epoch := adminConnect(t, m, "writes.invalid")
	svc.SetReadOnlyLock(ctx, false)
	mustReject := func(err error, code string) {
		t.Helper()
		if err == nil || err.Error() != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	approve := func(req app.ConfirmRequest) string {
		t.Helper()
		r, err := svc.PromptConfirm(ctx, req)
		if err != nil || r.Cancelled || r.HandleID == "" || r.PlanHash != lastPlan.Hash() {
			t.Fatal("invalid confirmation plan response", err)
		}
		assertAdminClean(t, r, lastPlan)
		return r.HandleID
	}
	inputSecret := func(target, value string) string {
		t.Helper()
		nativeValue = value
		r, err := svc.PromptAdminSecret(ctx, target)
		if err != nil || r.Cancelled || r.HandleID == "" || r.Hint != "••••" {
			t.Fatal("invalid opaque secret response", err)
		}
		assertAdminClean(t, r)
		return r.HandleID
	}
	verified := func(out app.WriteOutcome, err error) {
		t.Helper()
		if err != nil || !out.PersistedVerified || out.RuntimeEvidence != "matched" || out.PersistedEvidence != "matched" || out.ChangeID == "" || out.PlanHash == "" {
			t.Fatalf("write wasn't dual-evidence verified: %+v err=%v", out, err)
		}
		assertAdminClean(t, out)
	}

	ref := cpaadmin.ResourceRef{Pool: "claude", Index: 0, HasAuthIndex: true}
	refreshPlan := app.ConfirmRequest{Action: "refreshAuthFile", Name: "a.json", AuthIndex: "ax"}
	for _, attack := range []func() error{
		func() error { _, err := svc.RefreshAuthFile(ctx, "a.json", "ax", false, ""); return err },
		func() error { _, err := svc.ResetQuota(ctx, "ax", "", ""); return err },
		func() error {
			_, err := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "request-log", Value: true})
			return err
		},
		func() error {
			_, err := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "proxy-url", ClearProxy: true})
			return err
		},
		func() error {
			_, err := svc.PatchProvider(ctx, app.ProviderPatchRequest{Ref: ref, NewAPIKeyHandleID: "fake"})
			return err
		},
		func() error { _, err := svc.DeleteProvider(ctx, ref, ""); return err },
		func() error { _, err := svc.AddClientAPIKey(ctx, "fake", ""); return err },
		func() error { _, err := svc.ReplaceClientAPIKey(ctx, 0, "fake", ""); return err },
		func() error { _, err := svc.DeleteClientAPIKey(ctx, 0, ""); return err },
		func() error { _, err := svc.ClearLogs(ctx, ""); return err },
		func() error {
			_, err := svc.DistributeCredentialByRef(ctx, app.DistributeCredentialRefRequest{
				SourceNamespace: string(ports.SubAuth),
				SourceRef:       "slot-1",
				CredentialName:  "slot.json",
			})
			return err
		},
	} {
		mustReject(attack(), "invalid_confirm_handle")
	}
	h := approve(refreshPlan)
	_, err := svc.RefreshAuthFile(ctx, "b.json", "ax", false, h)
	mustReject(err, "invalid_confirm_handle")
	_, err = svc.RefreshAuthFile(ctx, "a.json", "ax", false, h)
	mustReject(err, "invalid_confirm_handle")
	cancelled = true
	r, err := svc.PromptConfirm(ctx, refreshPlan)
	if err != nil || !r.Cancelled || r.HandleID != "" || r.PlanHash != "" {
		t.Fatal("cancelled prompt issued approval", err)
	}
	cancelled = false
	if writes.Load() != 0 {
		t.Fatal("rejected confirmations reached writes")
	}
	var badPatch cpaadmin.AuthFileFieldsPatch
	if json.Unmarshal([]byte(`{"priority":1,"auth_index":"ax"}`), &badPatch) == nil {
		t.Fatal("unsafe patch fields crossed the typed boundary")
	}

	verified(svc.SetAuthFileStatus(ctx, "a.json", "ax", true))
	if got := w.Snapshot().AuthFiles; len(got) != 1 || !got[0].Disabled {
		t.Fatal("accounts partition did not refresh after status write")
	}
	priority, weight := 7, 3
	verified(svc.PatchAuthFileFields(ctx, "a.json", cpaadmin.AuthFileFieldsPatch{Priority: &priority, Weight: &weight}))
	verified(svc.PatchProvider(ctx, app.ProviderPatchRequest{Ref: ref, Patch: cpaadmin.ProviderPatch{Priority: &priority, Weight: &weight}}))
	verified(svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "debug", Value: true}))
	if cfg := w.Snapshot().Config; cfg == nil || cfg.Settings["debug"] != true {
		t.Fatal("runtime config partition did not refresh")
	}
	h = approve(refreshPlan)
	refresh, err := svc.RefreshAuthFile(ctx, "a.json", "ax", false, h)
	verified(refresh.WriteOutcome, err)
	assertAdminClean(t, refresh)
	_, err = svc.RefreshAuthFile(ctx, "a.json", "ax", false, h)
	mustReject(err, "invalid_confirm_handle")
	for _, plugin := range []string{"", "sample"} {
		h := approve(app.ConfirmRequest{Action: "resetQuota", AuthIndex: "ax", PluginID: plugin})
		verified(svc.ResetQuota(ctx, "ax", plugin, h))
	}
	for _, setting := range []app.RuntimeSettingUpdateRequest{
		{Key: "request-log", Value: true},
		{Key: "proxy-url", SecretHandleID: inputSecret("proxy-url", proxy)},
		{Key: "proxy-url", ClearProxy: true},
	} {
		setting.ConfirmHandleID = approve(app.ConfirmRequest{Action: "updateRuntimeSetting", RuntimeSetting: &setting})
		verified(svc.UpdateRuntimeSetting(ctx, setting))
	}
	for _, patch := range []app.ProviderPatchRequest{
		{Ref: ref, NewAPIKeyHandleID: inputSecret("provider-api-key", adminKeyCanary)},
	} {
		patch.ConfirmHandleID = approve(app.ConfirmRequest{Action: "patchProvider", ProviderPatch: &patch})
		verified(svc.PatchProvider(ctx, patch))
	}
	patched := w.Snapshot().Providers["claude"]
	if len(patched) != 1 || patched[0].Priority != priority || patched[0].Weight == nil || *patched[0].Weight != int64(weight) || !patched[0].KeyConfigured {
		t.Fatal("providers partition did not update")
	}
	patch := app.ProviderPatchRequest{Ref: ref, NewProxyURLHandleID: inputSecret("provider-proxy-url", proxy)}
	patch.ConfirmHandleID = approve(app.ConfirmRequest{Action: "patchProvider", ProviderPatch: &patch})
	verified(svc.PatchProvider(ctx, patch))
	verified(svc.DeleteProvider(ctx, ref, approve(app.ConfirmRequest{Action: "deleteProvider", ProviderRef: &ref})))

	for _, action := range []string{"addClientAPIKey", "replaceClientAPIKey", "deleteClientAPIKey"} {
		old, _ := m.InferenceLease(epoch)
		req := app.ConfirmRequest{Action: action, Index: 1}
		if action != "deleteClientAPIKey" {
			value := adminTokenCanary
			if action == "replaceClientAPIKey" {
				value = adminKeyCanary
			}
			req.SecretHandleID = inputSecret("client-api-key", value)
		}
		h := approve(req)
		switch action {
		case "addClientAPIKey":
			verified(svc.AddClientAPIKey(ctx, req.SecretHandleID, h))
		case "replaceClientAPIKey":
			verified(svc.ReplaceClientAPIKey(ctx, req.Index, req.SecretHandleID, h))
		case "deleteClientAPIKey":
			verified(svc.DeleteClientAPIKey(ctx, req.Index, h))
		}
		fresh, ok := m.InferenceLease(epoch)
		if !ok || old.Lifetime.Err() == nil || fresh.Lifetime.Err() != nil || fresh.CredentialRevision == old.CredentialRevision {
			t.Fatal("client-key write did not invalidate only prior inference", action)
		}
	}
	logs, err := svc.ClearLogs(ctx, approve(app.ConfirmRequest{Action: "clearLogs"}))
	verified(logs.WriteOutcome, err)
	if logs.Removed != 1 || inventoryReads.Load() < 8 {
		t.Fatal("missing log removal count or account reads")
	}
	v := w.Snapshot()
	if len(v.RecentOps) == 0 || v.RecentOps[len(v.RecentOps)-1].RiskLevel != "L3" || v.RecentOps[len(v.RecentOps)-1].Action != "clearLogs" {
		t.Fatal("write was not recorded in the redacted operation history")
	}
	assertAdminClean(t, patched, logs, v)
}

func TestCPAAdminAndFleetBridgeDualEvidenceAndPatchByRef_T12(t *testing.T) {
	baseCtx := t.Context()
	chatStore, err := storage.Open(baseCtx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer chatStore.Close()

	const subAuthCanary = "eyJ_CANARY_BRIDGE_SUBAUTH_TOKEN_6104"
	vault := newMemSecretVault()
	if err := vault.Put(ports.SubAuth, "codex-main", []byte(`{"access_token":"`+subAuthCanary+`"}`)); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ports.NodeSecret, "mgmt:node-remote", []byte(adminMgmtCanary)); err != nil {
		t.Fatal(err)
	}
	if err := chatStore.UpsertControlNode(baseCtx, storage.ControlNode{
		NodeID:              "node-remote",
		Name:                "Remote v8 Node",
		Kind:                "remote",
		BaseURL:             "https://fleet-target.invalid",
		ManagementSecretRef: "node:mgmt:node-remote",
		Enabled:             true,
		ReadOnlyLock:        false,
		UpdatedAt:           4001,
	}); err != nil {
		t.Fatal(err)
	}

	var (
		mu             sync.Mutex
		readMode       = "fake200"
		distributed    bool
		cooldownResets atomic.Int32
	)

	confirm := input.NewConfirm(func(_ context.Context, owner uintptr, plan ports.ConfirmPlan) (bool, error) {
		if owner != 42 || plan.RiskLevel != "L3" {
			t.Errorf("unexpected confirm owner=%d risk=%s", owner, plan.RiskLevel)
		}
		return true, nil
	}, time.Now)

	wire := adminRoundTrip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		curMode := readMode
		hasDist := distributed
		mu.Unlock()

		if r.URL.Path == "/v0/management/quota/providers" {
			return adminResponse(http.StatusNotFound, adminErrorCanary)
		}
		route := strings.TrimPrefix(r.URL.Path, "/v8/management/")
		switch r.Method + " " + route {
		case "GET plugins":
			return adminResponse(http.StatusOK, `{"plugins":[]}`)
		case "GET credentials":
			if hasDist {
				return adminResponse(http.StatusOK, `{"files":[{"name":"codex-main.json","auth_index":"ax-codex-main","unavailable":false,"cooldowns":[]}]}`)
			}
			return adminResponse(http.StatusOK, `{"files":[]}`)
		case "PUT config/observability/logs/debug":
			return adminResponse(http.StatusOK, `{"status":"ok"}`)
		case "GET config/observability/logs/debug":
			switch curMode {
			case "fake200":
				return adminResponse(http.StatusOK, `false`)
			case "read500":
				return adminResponse(http.StatusInternalServerError, adminErrorCanary)
			default:
				return adminResponse(http.StatusOK, `true`)
			}
		case "GET config":
			switch curMode {
			case "read500":
				return adminResponse(http.StatusInternalServerError, adminErrorCanary)
			case "verified":
				return adminResponse(http.StatusOK, `{"config-version":8,"observability":{"logs":{"debug":true}}}`)
			default:
				return adminResponse(http.StatusOK, `{"config-version":8,"observability":{"logs":{"debug":false}}}`)
			}
		case "POST credentials":
			if r.URL.Query().Get("name") != "codex-main.json" {
				t.Fatalf("unexpected credentials upload query: %s", r.URL.RawQuery)
			}
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), subAuthCanary) {
				t.Fatal("expected Vault secret inside outbound Go->v8 upload body")
			}
			mu.Lock()
			distributed = true
			mu.Unlock()
			return adminResponse(http.StatusOK, `{"status":"ok"}`)
		case "POST routing/cooldown/reset":
			cooldownResets.Add(1)
			return adminResponse(http.StatusOK, `{"status":"ok","auth_index":"ax-codex-main"}`)
		default:
			t.Fatalf("unexpected mock route %s %s", r.Method, r.URL.Path)
			return nil, nil
		}
	})

	m, w, svc, ctx := adminServiceWithInput(t, wire, nil, confirm)
	w.SetControlStore(chatStore)
	w.SetSecretStore(vault)
	w.SetNodeID("node-remote")
	adminConnect(t, m, "fleet-target.invalid")
	if _, err := svc.SetReadOnlyLock(ctx, false); err != nil {
		t.Fatal(err)
	}

	// 1) Fake 200 drop-write -> persisted_unverified (never verified).
	out1, err := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil || out1.Status != "persisted_unverified" || out1.RuntimeEvidence != "mismatched" || out1.PersistedEvidence != "mismatched" || out1.PersistedVerified || out1.RuntimeVerified {
		t.Fatalf("fake 200 drop-write outcome mismatch: %+v (%v)", out1, err)
	}

	// 2) Read-back 500 -> read_failed (NEVER drift).
	mu.Lock()
	readMode = "read500"
	mu.Unlock()
	out2, err := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil || out2.Status != "persisted_unverified" || out2.RuntimeEvidence != "read_failed" || out2.PersistedEvidence != "read_failed" {
		t.Fatalf("read 500 outcome mismatch: %+v (%v)", out2, err)
	}

	// 3) External config.yaml drift -> persisted_drift.
	mu.Lock()
	readMode = "drift"
	mu.Unlock()
	out3, err := svc.UpdateRuntimeSetting(ctx, app.RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil || out3.Status != "persisted_drift" || out3.RuntimeEvidence != "matched" || out3.PersistedEvidence != "mismatched" || !out3.RuntimeVerified || out3.PersistedVerified {
		t.Fatalf("drift outcome mismatch: %+v (%v)", out3, err)
	}

	// 4) FleetService Patch-by-Ref caller validation + L3 confirm + cooldown reset + zero secret leak.
	clock := ports.SystemClock{}
	fleetWS := app.NewFleetWorkspace(chatStore, vault, confirm, nil)
	fleetWS.SetHTTPDoer(transport.NewClient(wire, clock))

	ownerPtr := new(atomic.Pointer[mygo.Page])
	mainPage := new(mygo.Page)
	ownerPtr.Store(mainPage)
	fleetSvc := bridge.NewFleetService(fleetWS, ownerPtr, func() uintptr { return 42 })
	fleetCtx := capCaller{baseCtx, mainPage}

	// Unauthorized caller rejected on every FleetService method.
	badCtx := capCaller{baseCtx, new(mygo.Page)}
	if _, err := fleetSvc.ListNodes(badCtx); err == nil || err.Error() != "invalid_caller" {
		t.Fatalf("expected invalid_caller on ListNodes, got %v", err)
	}
	if _, err := fleetSvc.ListDesiredChanges(badCtx, ""); err == nil || err.Error() != "invalid_caller" {
		t.Fatalf("expected invalid_caller on ListDesiredChanges, got %v", err)
	}
	if _, err := fleetSvc.PromptConfirmDistribute(badCtx, app.DistributeCredentialRefRequest{}); err == nil || err.Error() != "invalid_caller" {
		t.Fatalf("expected invalid_caller on PromptConfirmDistribute, got %v", err)
	}
	if _, err := fleetSvc.DistributeCredentialByRef(badCtx, app.DistributeCredentialRefRequest{}); err == nil || err.Error() != "invalid_caller" {
		t.Fatalf("expected invalid_caller on DistributeCredentialByRef, got %v", err)
	}

	distReq := app.DistributeCredentialRefRequest{
		TargetNodeID:    "node-remote",
		SourceNamespace: string(ports.SubAuth),
		SourceRef:       "codex-main",
		CredentialName:  "codex-main.json",
		Provider:        "codex",
	}
	promptRes, err := fleetSvc.PromptConfirmDistribute(fleetCtx, distReq)
	if err != nil || promptRes.Cancelled || promptRes.HandleID == "" {
		t.Fatalf("PromptConfirmDistribute failed: %+v (%v)", promptRes, err)
	}
	distReq.ConfirmHandleID = promptRes.HandleID
	distRes, err := fleetSvc.DistributeCredentialByRef(fleetCtx, distReq)
	if err != nil || !distRes.CooldownReset || distRes.ResolvedAuthIndex != "ax-codex-main" || cooldownResets.Load() != 1 || distRes.Status != "runtime_verified" {
		t.Fatalf("FleetService DistributeCredentialByRef failed: %+v (%v)", distRes, err)
	}

	nodes, err := fleetSvc.ListNodes(fleetCtx)
	if err != nil || !slices.ContainsFunc(nodes, func(n app.FleetNodeDTO) bool { return n.NodeID == "node-remote" }) {
		t.Fatalf("ListNodes missing node-remote: %+v (%v)", nodes, err)
	}
	changes, err := fleetSvc.ListDesiredChanges(fleetCtx, "node-remote")
	if err != nil || len(changes) != 4 {
		t.Fatalf("expected 4 desired changes recorded for node-remote, got %d (%v)", len(changes), err)
	}

	rawIPC, _ := json.Marshal([]any{out1, out2, out3, promptRes, distRes, nodes, changes})
	if strings.Contains(string(rawIPC), subAuthCanary) || strings.Contains(string(rawIPC), adminMgmtCanary) || strings.Contains(string(rawIPC), adminErrorCanary) {
		t.Fatal("secret canary leaked in serialized Bridge DTO or desired change ledger")
	}
}

func closeIfOpen(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}
