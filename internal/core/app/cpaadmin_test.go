package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/transport"

	_ "modernc.org/sqlite"
)

func TestCPAAdminPlanBindsEffectiveIntent(t *testing.T) {
	read := adminRead{epoch: "601", server: "https://fixture.invalid"}
	base := "https://provider.invalid/v1"
	priority := 8
	patch := ProviderPatchRequest{
		Ref:   cpaadmin.ResourceRef{Pool: "claude", Index: 0, HasAuthIndex: true},
		Patch: cpaadmin.ProviderPatch{BaseURL: &base, Priority: &priority},
	}
	req := ConfirmRequest{Action: "patchProvider", ProviderPatch: &patch}
	hash := func(read adminRead) string {
		t.Helper()
		plan, err := expectedAdminPlan(read, req)
		if err != nil || plan.Target != read.server || plan.RiskLevel != "L3" {
			t.Fatal("failed to derive a typed confirmation plan", err)
		}
		return plan.Hash()
	}
	initial := hash(read)
	patch.ConfirmHandleID = "a-confirmation-handle"
	patch.Ref.HasAuthIndex = false
	if hash(read) != initial {
		t.Fatal("confirmation handle and read-only reference metadata must not alter the plan")
	}
	for label, alter := range map[string]func(){
		"same host, different path": func() { base = "https://provider.invalid/another" },
		"secondary patch field":     func() { priority++ },
		"index":                     func() { patch.Ref.Index++ },
		"secret handle":             func() { patch.NewAPIKeyHandleID = "a-secret-handle" },
	} {
		t.Run(label, func(t *testing.T) {
			prevBase, prevPriority, prevPatch := base, priority, patch
			alter()
			defer func() { base, priority, patch = prevBase, prevPriority, prevPatch }()
			if hash(read) == initial {
				t.Fatal("changed effective mutation retained prior approval")
			}
		})
	}
	read.epoch = "602"
	if hash(read) == initial {
		t.Fatal("plan did not bind the epoch")
	}
	read.epoch, read.server = "601", "https://another.invalid"
	if hash(read) == initial {
		t.Fatal("plan did not bind the server")
	}
}

func TestCPAAdminSensitiveRuntimeSettingRejectsPlaintext(t *testing.T) {
	for _, req := range []RuntimeSettingUpdateRequest{
		{Key: "proxy-url", Value: "https://fixture.invalid"},
		{Key: "proxy-url"},
		{Key: "proxy-url", ClearProxy: true, SecretHandleID: "handle"},
		{Key: "debug", SecretHandleID: "handle"},
	} {
		if validRuntimeUpdate(req) {
			t.Errorf("invalid runtime update accepted for setting %s", req.Key)
		}
	}
	for _, req := range []RuntimeSettingUpdateRequest{
		{Key: "proxy-url", ClearProxy: true},
		{Key: "proxy-url", SecretHandleID: "handle"},
		{Key: "request-log", Value: true},
	} {
		if !validRuntimeUpdate(req) || !runtimeNeedsConfirm(req) {
			t.Errorf("sensitive setting %s was not classified as L3", req.Key)
		}
	}
	if runtimeNeedsConfirm(RuntimeSettingUpdateRequest{Key: "request-log", Value: false}) {
		t.Fatal("disabling request logs should stay L2")
	}
}

func TestCPAAdminPlanBindsDistributeCredentialByRef(t *testing.T) {
	read := adminRead{epoch: "701", server: "https://node-a.invalid"}
	dist := DistributeCredentialRefRequest{
		SourceNamespace: string(ports.SubAuth),
		SourceRef:       "codex-slot-1",
		CredentialName:  "codex-primary.json",
		Provider:        "codex",
		AuthIndex:       "ax-1",
	}
	req := ConfirmRequest{Action: "distributeCredentialByRef", DistributeRef: &dist}
	basePlan, err := expectedAdminPlan(read, req)
	if err != nil || basePlan.RiskLevel != "L3" {
		t.Fatalf("expected valid L3 plan, got err=%v", err)
	}
	baseHash := basePlan.Hash()

	dist.ConfirmHandleID = "opaque-confirm-handle"
	samePlan, err := expectedAdminPlan(read, req)
	if err != nil || samePlan.Hash() != baseHash {
		t.Fatal("ConfirmHandleID must not alter plan hash")
	}

	for _, bad := range []DistributeCredentialRefRequest{
		{SourceNamespace: "management", SourceRef: "codex-slot-1", CredentialName: "codex.json"},
		{SourceNamespace: string(ports.SubAuth), SourceRef: "../escape", CredentialName: "codex.json"},
		{SourceNamespace: string(ports.SubAuth), SourceRef: "codex-slot-1", CredentialName: "codex.txt"},
		{SourceNamespace: string(ports.SubAuth), SourceRef: "codex-slot-1", CredentialName: ".json"},
	} {
		b := bad
		if _, err := expectedAdminPlan(read, ConfirmRequest{Action: "distributeCredentialByRef", DistributeRef: &b}); err == nil {
			t.Fatalf("accepted invalid DistributeCredentialRefRequest: %+v", bad)
		}
	}
}

type testMemVault struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newTestMemVault() *testMemVault {
	return &testMemVault{data: make(map[string][]byte)}
}

func (v *testMemVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	b, ok := v.data[string(ns)+"\x00"+id]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

func (v *testMemVault) Put(ns ports.Namespace, id string, b []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[string(ns)+"\x00"+id] = append([]byte(nil), b...)
	return nil
}

func (v *testMemVault) Delete(ns ports.Namespace, id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	k := string(ns) + "\x00" + id
	if _, ok := v.data[k]; !ok {
		return ports.ErrNotFound
	}
	delete(v.data, k)
	return nil
}

type testMemPrefs struct {
	mu sync.Mutex
	v  ports.ConnectionPreferences
}

func (p *testMemPrefs) Load() (ports.ConnectionPreferences, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.v, nil
}

func (p *testMemPrefs) Save(v ports.ConnectionPreferences) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.v = v
	return nil
}

type testConfirmEntry struct {
	owner uintptr
	hash  string
}

type testConfirmPort struct {
	mu      sync.Mutex
	seq     int
	handles map[string]testConfirmEntry
}

func newTestConfirmPort() *testConfirmPort {
	return &testConfirmPort{handles: make(map[string]testConfirmEntry)}
}

func (c *testConfirmPort) PromptConfirm(_ context.Context, owner uintptr, plan ports.ConfirmPlan) (ports.ConfirmResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	id := "confirm-" + strings.Repeat("x", c.seq)
	c.handles[id] = testConfirmEntry{owner: owner, hash: plan.Hash()}
	return ports.ConfirmResult{HandleID: id}, nil
}

func (c *testConfirmPort) ConsumeConfirm(owner uintptr, planHash, handleID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.handles[handleID]
	if !ok {
		return errors.New("handle_not_found")
	}
	delete(c.handles, handleID)
	if entry.owner != owner || entry.hash != planHash {
		return errors.New("handle_mismatch")
	}
	return nil
}

type testRoundTrip func(*http.Request) (*http.Response, error)

func (f testRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testJSONResp(status int, body string) (*http.Response, error) {
	h := http.Header{}
	h.Set("X-Cpa-Version", "v8.1.40")
	return &http.Response{
		StatusCode:    status,
		Header:        h,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}, nil
}

func TestCPAAdminDualEvidenceControlStoreAndReconcile_T12(t *testing.T) {
	ctx := t.Context()
	store, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const mgmtKey = "CANARY_ADMIN_APP_MGMT_9012"
	const subSecret = "eyJ_CANARY_SUBAUTH_SECRET_TOKEN_3456"
	vault := newTestMemVault()
	if err := vault.Put(ports.SubAuth, "slot-codex", []byte(`{"access_token":"`+subSecret+`"}`)); err != nil {
		t.Fatal(err)
	}
	confirm := newTestConfirmPort()

	var (
		mu             sync.Mutex
		mode           = "fake200" // "fake200" | "read500" | "drift" | "verified"
		cooldownResets atomic.Int32
		uploaded       bool
	)

	rt := testRoundTrip(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		curMode := mode
		isUploaded := uploaded
		mu.Unlock()

		if r.URL.Path == "/v0/management/quota/providers" {
			return testJSONResp(http.StatusNotFound, `{}`)
		}
		route := strings.TrimPrefix(r.URL.Path, "/v8/management/")
		switch r.Method + " " + route {
		case "GET plugins":
			return testJSONResp(http.StatusOK, `{"plugins":[]}`)
		case "GET credentials":
			if isUploaded {
				return testJSONResp(http.StatusOK, `{"files":[{"name":"codex-slot.json","auth_index":"ax-slot","unavailable":false,"cooldowns":[]}]}`)
			}
			return testJSONResp(http.StatusOK, `{"files":[]}`)
		case "PUT config/observability/logs/debug":
			return testJSONResp(http.StatusOK, `{"status":"ok"}`)
		case "GET config/observability/logs/debug":
			switch curMode {
			case "fake200":
				return testJSONResp(http.StatusOK, `false`)
			case "read500":
				return testJSONResp(http.StatusInternalServerError, `{"error":"boom"}`)
			case "drift", "verified":
				return testJSONResp(http.StatusOK, `true`)
			default:
				return testJSONResp(http.StatusOK, `false`)
			}
		case "GET config":
			switch curMode {
			case "read500":
				return testJSONResp(http.StatusInternalServerError, `{"error":"boom"}`)
			case "verified":
				return testJSONResp(http.StatusOK, `{"config-version":8,"observability":{"logs":{"debug":true}}}`)
			default:
				return testJSONResp(http.StatusOK, `{"config-version":8,"observability":{"logs":{"debug":false}}}`)
			}
		case "POST credentials":
			if r.URL.Query().Get("name") != "codex-slot.json" {
				t.Fatalf("unexpected upload name query: %s", r.URL.RawQuery)
			}
			rawBody, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(rawBody), subSecret) || !strings.Contains(string(rawBody), `"type":"codex"`) {
				t.Fatalf("unexpected uploaded credential payload")
			}
			mu.Lock()
			uploaded = true
			mu.Unlock()
			return testJSONResp(http.StatusOK, `{"status":"ok"}`)
		case "POST routing/cooldown/reset":
			cooldownResets.Add(1)
			return testJSONResp(http.StatusOK, `{"status":"ok","auth_index":"ax-slot"}`)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			return nil, nil
		}
	})

	clock := ports.SystemClock{}
	mgr := connection.New(vault, &testMemPrefs{}, transport.NewClient(rt, clock), clock)
	srv, _ := domain.NewCPAServer("https://dual-evidence.invalid")
	if _, err := mgr.Connect(srv, []byte(mgmtKey), false); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		snap, ch := mgr.Watch()
		if snap.State == "connected" {
			break
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatal("connect timeout")
		}
	}

	ws := NewCPAAdminWorkspace(mgr, nil, confirm)
	defer ws.Close()
	ws.SetControlStore(store)
	ws.SetSecretStore(vault)
	ws.SetNodeID("node-alpha")
	ws.SetReadOnlyLock(false)

	// 1) Fake 200 drop-write -> persisted_unverified (never verified green checkmark).
	outFake, err := ws.UpdateRuntimeSetting(ctx, 42, RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil {
		t.Fatal(err)
	}
	if outFake.Status != "persisted_unverified" || outFake.RuntimeEvidence != "mismatched" || outFake.PersistedEvidence != "mismatched" || outFake.PersistedVerified || outFake.RuntimeVerified || outFake.ChangeID == "" || outFake.PlanHash == "" {
		t.Fatalf("unexpected fake200 outcome: %+v", outFake)
	}

	// 2) Read-back 500 -> read_failed (NEVER misclassified as persisted_drift).
	mu.Lock()
	mode = "read500"
	mu.Unlock()
	out500, err := ws.UpdateRuntimeSetting(ctx, 42, RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil {
		t.Fatal(err)
	}
	if out500.Status != "persisted_unverified" || out500.RuntimeEvidence != "read_failed" || out500.PersistedEvidence != "read_failed" {
		t.Fatalf("read500 misclassified: %+v", out500)
	}

	// 3) Runtime matched + Persisted config.yaml differs -> persisted_drift.
	mu.Lock()
	mode = "drift"
	mu.Unlock()
	outDrift, err := ws.UpdateRuntimeSetting(ctx, 42, RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil {
		t.Fatal(err)
	}
	if outDrift.Status != "persisted_drift" || outDrift.RuntimeEvidence != "matched" || outDrift.PersistedEvidence != "mismatched" || !outDrift.RuntimeVerified || outDrift.PersistedVerified {
		t.Fatalf("expected persisted_drift, got %+v", outDrift)
	}

	// 4) Both matched -> runtime_verified; then simulate external config.yaml edit and ReconcileRuntimeSettingChange -> persisted_drift.
	mu.Lock()
	mode = "verified"
	mu.Unlock()
	outOK, err := ws.UpdateRuntimeSetting(ctx, 42, RuntimeSettingUpdateRequest{Key: "debug", Value: true})
	if err != nil || outOK.Status != "runtime_verified" || !outOK.PersistedVerified || !outOK.RuntimeVerified {
		t.Fatalf("expected runtime_verified, got %+v (%v)", outOK, err)
	}
	mu.Lock()
	mode = "fake200" // External edit reverted config.yaml & reloaded runtime to false
	mu.Unlock()
	reconciled, err := ws.ReconcileRuntimeSettingChange(ctx, outOK.ChangeID)
	if err != nil || reconciled.Status != "persisted_drift" || reconciled.PersistedEvidence != "mismatched" {
		t.Fatalf("expected reconciled external config.yaml edit to report persisted_drift, got %+v (%v)", reconciled, err)
	}

	// 5) Patch-by-Ref via CPAAdminWorkspace: L3 confirm + Vault resolution + cooldown reset + 0 secret leak in DB/DTO.
	distReq := DistributeCredentialRefRequest{
		SourceNamespace: string(ports.SubAuth),
		SourceRef:       "slot-codex",
		CredentialName:  "codex-slot.json",
		Provider:        "codex",
	}
	promptRes, err := ws.PromptConfirm(ctx, 42, ConfirmRequest{Action: "distributeCredentialByRef", DistributeRef: &distReq})
	if err != nil || promptRes.Cancelled || promptRes.HandleID == "" {
		t.Fatalf("PromptConfirm failed: %+v (%v)", promptRes, err)
	}
	distReq.ConfirmHandleID = promptRes.HandleID
	distOut, err := ws.DistributeCredentialByRef(ctx, 42, distReq)
	if err != nil {
		t.Fatalf("DistributeCredentialByRef failed: %v", err)
	}
	if !distOut.CooldownReset || distOut.ResolvedAuthIndex != "ax-slot" || cooldownResets.Load() != 1 || distOut.Status != "runtime_verified" {
		t.Fatalf("unexpected DistributeCredentialByRef outcome: %+v (resets=%d)", distOut, cooldownResets.Load())
	}

	changes, err := ws.ListDesiredChanges(ctx)
	if err != nil || len(changes) < 5 {
		t.Fatalf("expected persisted control_desired_changes rows, got %d (%v)", len(changes), err)
	}
	rawJSON, _ := json.Marshal(listWithOutcome{Changes: changes, Dist: distOut})
	for _, canary := range []string{mgmtKey, subSecret} {
		if strings.Contains(string(rawJSON), canary) {
			t.Fatalf("canary leaked into control_desired_changes or DTO")
		}
	}
}

type listWithOutcome struct {
	Changes []DesiredChangeDTO         `json:"changes"`
	Dist    DistributeCredentialResult `json:"dist"`
}
