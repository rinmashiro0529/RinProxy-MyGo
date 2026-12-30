package bridge_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/gateway/budget"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/gateway/flight_recorder"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
	"cpa-quota-mygo/internal/platform/secret"
	"github.com/egoist/mygo"

	_ "modernc.org/sqlite"
)

type memSecretVault struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemSecretVault() *memSecretVault {
	return &memSecretVault{data: make(map[string][]byte)}
}

func (m *memSecretVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[string(ns)+"\x00"+id]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memSecretVault) Put(ns ports.Namespace, id string, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[string(ns)+"\x00"+id] = append([]byte(nil), b...)
	return nil
}

func (m *memSecretVault) Delete(ns ports.Namespace, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := string(ns) + "\x00" + id
	if _, ok := m.data[k]; !ok {
		return ports.ErrNotFound
	}
	delete(m.data, k)
	return nil
}

func TestGatewayServiceMainCallerAndOperations(t *testing.T) {
	baseCtx := t.Context()
	tmpDir := t.TempDir()

	chatStore, err := storage.Open(baseCtx, tmpDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer chatStore.Close()

	telStore, err := telemetry.Open(baseCtx, tmpDir, telemetry.StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer telStore.Close()

	vault := newMemSecretVault()
	aead := secret.NewAEADEnvelope(vault)
	defer aead.Close()

	fr, err := flight_recorder.New(baseCtx, flight_recorder.Config{
		Persistence: flight_recorder.NewTelemetryPersistence(telStore),
		Cipher:      aead,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer fr.Close()

	edgeSrv := edge.NewServer(edge.Config{
		ChatStore:      chatStore,
		TelemetryStore: telStore,
		FlightRecorder: fr,
	})

	gw := app.NewGatewayWorkspace(edgeSrv, chatStore, telStore, vault)

	pagePtr := new(atomic.Pointer[mygo.Page])
	mainPage := new(mygo.Page)
	pagePtr.Store(mainPage)
	svc := bridge.NewGatewayService(gw, pagePtr, func() uintptr { return 0x42 })

	// 1) Wrong page or nil page caller MUST be rejected on every method.
	otherPage := new(mygo.Page)
	for _, badCtx := range []context.Context{context.Background(), capCaller{baseCtx, otherPage}} {
		if _, err := svc.GetStatus(badCtx); err == nil {
			t.Fatal("unauthorized GetStatus succeeded")
		}
		if _, err := svc.SetFlightRecorderEnabled(badCtx, false); err == nil {
			t.Fatal("unauthorized SetFlightRecorderEnabled succeeded")
		}
		if _, err := svc.ShredFlightRecorder(badCtx); err == nil {
			t.Fatal("unauthorized ShredFlightRecorder succeeded")
		}
		if _, err := svc.ListVirtualKeys(badCtx); err == nil {
			t.Fatal("unauthorized ListVirtualKeys succeeded")
		}
		if _, err := svc.UpsertVirtualKey(badCtx, app.UpsertVirtualKeyRequest{Name: "x"}); err == nil {
			t.Fatal("unauthorized UpsertVirtualKey succeeded")
		}
		if _, err := svc.ListRoutingRules(badCtx); err == nil {
			t.Fatal("unauthorized ListRoutingRules succeeded")
		}
		if _, err := svc.UpsertRoutingRule(badCtx, app.UpsertRoutingRuleRequest{Name: "r"}); err == nil {
			t.Fatal("unauthorized UpsertRoutingRule succeeded")
		}
		if err := svc.DeleteRoutingRule(badCtx, "r"); err == nil {
			t.Fatal("unauthorized DeleteRoutingRule succeeded")
		}
		if _, err := svc.EvaluateRouteDryRun(badCtx, app.DryRunSpec{Model: "gpt-5"}); err == nil {
			t.Fatal("unauthorized EvaluateRouteDryRun succeeded")
		}
	}

	// 2) Authorized main window caller exercises status, virtual key lifecycle, and flight recorder toggle/shred.
	authCtx := capCaller{baseCtx, mainPage}

	st, err := svc.GetStatus(authCtx)
	if err != nil || !st.FlightRecorder.Enabled || st.FlightRecorder.DEKGeneration != 1 {
		t.Fatalf("unexpected initial GatewayStatus: %+v (%v)", st, err)
	}

	created, err := svc.UpsertVirtualKey(authCtx, app.UpsertVirtualKeyRequest{
		Name:                  "Codex Local Key",
		Scope:                 "codex",
		PrimaryTier:           string(ports.BillingTier0Subscription),
		SpilloverPolicy:       string(ports.SpilloverFailClosed),
		FlightRecorderEnabled: true,
		Enabled:               true,
	})
	if err != nil || !strings.HasPrefix(created.GeneratedSecret, "cpa_vk_") || created.VirtualKey.VirtualKeyID == "" {
		t.Fatalf("UpsertVirtualKey create failed: %+v (%v)", created, err)
	}

	// Updating metadata without RotateSecret must NOT re-expose secret or leak hash in ListVirtualKeys.
	updated, err := svc.UpsertVirtualKey(authCtx, app.UpsertVirtualKeyRequest{
		VirtualKeyID:          created.VirtualKey.VirtualKeyID,
		Name:                  "Codex Local Key Renamed",
		Scope:                 "codex",
		PrimaryTier:           string(ports.BillingTier0Subscription),
		SpilloverPolicy:       string(ports.SpilloverFailClosed),
		FlightRecorderEnabled: true,
		Enabled:               true,
		RotateSecret:          false,
	})
	if err != nil || updated.GeneratedSecret != "" {
		t.Fatalf("expected empty GeneratedSecret on metadata update, got %+v (%v)", updated, err)
	}

	list, err := svc.ListVirtualKeys(authCtx)
	if err != nil || len(list) != 1 || list[0].Name != "Codex Local Key Renamed" {
		t.Fatalf("ListVirtualKeys mismatch: %+v (%v)", list, err)
	}
	listJSON, _ := json.Marshal(list)
	if strings.Contains(string(listJSON), created.GeneratedSecret) {
		t.Fatal("ListVirtualKeys leaked raw secret")
	}

	// FlightRecorder toggle & CryptoShred via Bridge.
	stOff, err := svc.SetFlightRecorderEnabled(authCtx, false)
	if err != nil || stOff.FlightRecorder.Enabled {
		t.Fatalf("expected flight recorder disabled: %+v (%v)", stOff, err)
	}
	stShred, err := svc.ShredFlightRecorder(authCtx)
	if err != nil || stShred.FlightRecorder.DEKGeneration != 2 || !stShred.FlightRecorder.Enabled {
		t.Fatalf("expected DEKGeneration=2 and active after CryptoShred, got %+v (%v)", stShred, err)
	}
}

func TestGatewayServiceRoutingRulesAndEvaluateRouteDryRun(t *testing.T) {
	baseCtx := t.Context()
	tmpDir := t.TempDir()

	chatStore, err := storage.Open(baseCtx, tmpDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer chatStore.Close()

	vault := newMemSecretVault()
	edgeSrv := edge.NewServer(edge.Config{
		ChatStore: chatStore,
	})
	gw := app.NewGatewayWorkspace(edgeSrv, chatStore, nil, vault)

	pagePtr := new(atomic.Pointer[mygo.Page])
	mainPage := new(mygo.Page)
	pagePtr.Store(mainPage)
	svc := bridge.NewGatewayService(gw, pagePtr, func() uintptr { return 0x42 })
	authCtx := capCaller{baseCtx, mainPage}

	// Mint Tier 0 fail_closed and Tier 0 spillover=allow Virtual Keys.
	vkClosed, err := svc.UpsertVirtualKey(authCtx, app.UpsertVirtualKeyRequest{
		VirtualKeyID:      "vk-dryrun-closed",
		Name:              "DryRun FailClosed",
		Scope:             "studio-dev",
		PrimaryTier:       string(ports.BillingTier0Subscription),
		SpilloverPolicy:   string(ports.SpilloverFailClosed),
		BudgetLimitMicros: 25_000,
		AllowedModels:     []string{"gpt-5*", "claude-sonnet-*"},
		Enabled:           true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vkAllow, err := svc.UpsertVirtualKey(authCtx, app.UpsertVirtualKeyRequest{
		VirtualKeyID:      "vk-dryrun-allow",
		Name:              "DryRun Allow",
		Scope:             "studio-dev",
		PrimaryTier:       string(ports.BillingTier0Subscription),
		SpilloverPolicy:   string(ports.SpilloverAllow),
		BudgetLimitMicros: 25_000,
		AllowedModels:     []string{"gpt-5*", "claude-sonnet-*"},
		Enabled:           true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create routing rules via Bridge and verify priority ASC, rule_id ASC ordering.
	ruleFallback, err := svc.UpsertRoutingRule(authCtx, app.UpsertRoutingRuleRequest{
		RuleID:          "rule-20-general",
		Name:            "General OpenAI Rule",
		Priority:        20,
		MatchScope:      "*",
		MatchProtocol:   "*",
		MatchModelGlob:  "gpt-*",
		TargetNodeID:    "local",
		TargetProvider:  "codex",
		TargetModel:     "gpt-5-general",
		BillingTier:     string(ports.BillingTier0Subscription),
		SpilloverPolicy: string(ports.SpilloverFailClosed),
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rulePrimary, err := svc.UpsertRoutingRule(authCtx, app.UpsertRoutingRuleRequest{
		RuleID:          "rule-10-responses",
		Name:            "Responses Codex Fast",
		Priority:        10,
		MatchScope:      "studio-dev",
		MatchProtocol:   string(ports.ProtocolOpenAIResponses),
		MatchModelGlob:  "gpt-5*",
		TargetNodeID:    "local",
		TargetProvider:  "codex",
		TargetModel:     "gpt-5-codex",
		BillingTier:     string(ports.BillingTier0Subscription),
		SpilloverPolicy: string(ports.SpilloverFailClosed),
		FallbackChain:   []string{"local:openai/gpt-5-mini"},
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rules, err := svc.ListRoutingRules(authCtx)
	if err != nil || len(rules) != 2 || rules[0].RuleID != rulePrimary.RuleID || rules[1].RuleID != ruleFallback.RuleID {
		t.Fatalf("ListRoutingRules priority order mismatch: %+v (%v)", rules, err)
	}

	// 1) Valid single-line restricted grammar evaluation.
	res1, err := svc.EvaluateRouteDryRun(authCtx, app.DryRunSpec{
		Query: "client=vk-dryrun-closed model=gpt-5-pro protocol=openai_responses at=2026-12-29T17:00:00Z",
	})
	if err != nil {
		t.Fatalf("EvaluateRouteDryRun valid query failed: %v", err)
	}
	if !res1.Allowed || res1.MatchedRule == nil || res1.MatchedRule.RuleID != "rule-10-responses" ||
		res1.TargetModel != "gpt-5-codex" || res1.EffectiveTier != string(ports.BillingTier0Subscription) {
		t.Fatalf("unexpected dry-run match: %+v", res1)
	}

	// 2) Fuzz / malicious grammar, path traversal, raw URL, metacharacter, and secret token rejections.
	badInputs := []app.DryRunSpec{
		{Query: "client=vk-dryrun-closed unknown=1 model=gpt-5"},
		{Query: "model=gpt-5 model=gpt-4"},
		{Query: "model=https://attacker.invalid/v1"},
		{Query: "model=../../etc/shadow"},
		{Query: `model=..\secret.json`},
		{Query: "client=sk-live-secret12345 model=gpt-5"},
		{Query: "client=" + vkClosed.GeneratedSecret + " model=gpt-5"},
		{Query: "client=Bearer mytoken model=gpt-5"},
		{Query: "model=gpt-5;rm -rf /"},
		{Query: "model=gpt-5\r\nprotocol=openai_chat"},
		{Query: "model=gpt-5 at=not-a-timestamp"},
		{Client: "sk-injected-struct-secret", Model: "gpt-5"},
	}
	for _, bad := range badInputs {
		_, err := svc.EvaluateRouteDryRun(authCtx, bad)
		var verr *app.DryRunValidationError
		if !errors.As(err, &verr) || verr == nil || verr.Field == "" || verr.Reason == "" || verr.Offset < 0 {
			t.Fatalf("expected structured *DryRunValidationError for %+v, got %T (%v)", bad, err, err)
		}
	}

	// 3) Tier 0 exhaustion: FAIL_CLOSED blocks vs ALLOW spills over to Tier 1 metered budget without mutating ledger.
	if err := edgeSrv.BudgetLedger().ConfigureKey(budget.KeyBudgetConfig{
		VirtualKeyID:      vkClosed.VirtualKey.VirtualKeyID,
		Spillover:         ports.SpilloverFailClosed,
		Tier0Enabled:      true,
		Tier0LimitUnits:   0,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 25_000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := edgeSrv.BudgetLedger().ConfigureKey(budget.KeyBudgetConfig{
		VirtualKeyID:      vkAllow.VirtualKey.VirtualKeyID,
		Spillover:         ports.SpilloverAllow,
		Tier0Enabled:      true,
		Tier0LimitUnits:   0,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 25_000,
	}); err != nil {
		t.Fatal(err)
	}

	closedRes, err := svc.EvaluateRouteDryRun(authCtx, app.DryRunSpec{
		Query: "client=vk-dryrun-closed model=gpt-5-pro protocol=openai_responses",
	})
	if err != nil {
		t.Fatal(err)
	}
	if closedRes.Allowed || closedRes.BlockedReason != "tier_spillover_fail_closed" {
		t.Fatalf("expected tier_spillover_fail_closed on FAIL_CLOSED key, got %+v", closedRes)
	}

	allowRes, err := svc.EvaluateRouteDryRun(authCtx, app.DryRunSpec{
		Query: "client=vk-dryrun-allow model=gpt-5-pro protocol=openai_responses",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !allowRes.Allowed || !allowRes.SpilloverTriggered || allowRes.EffectiveTier != string(ports.BillingTier1Metered) {
		t.Fatalf("expected spillover to tier1_metered on ALLOW key, got %+v", allowRes)
	}

	if err := svc.DeleteRoutingRule(authCtx, ruleFallback.RuleID); err != nil {
		t.Fatalf("DeleteRoutingRule failed: %v", err)
	}
	remaining, err := svc.ListRoutingRules(authCtx)
	if err != nil || len(remaining) != 1 || remaining[0].RuleID != rulePrimary.RuleID {
		t.Fatalf("unexpected remaining rules after delete: %+v (%v)", remaining, err)
	}
}
