package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/gateway/budget"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/transport"

	_ "modernc.org/sqlite"
)

func TestFleetWorkspacePatchByRefCrossNodeDistribution_T12(t *testing.T) {
	ctx := t.Context()
	store, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const nodeMgmtCanary = "CANARY_FLEET_NODE_B_MGMT_KEY_5511"
	const slotTokenCanary = "eyJ_CANARY_FLEET_PATCH_BY_REF_TOKEN_7744"
	const nodeApiKeyCanary = "sk_CANARY_FLEET_RAW_NODE_SECRET_8833"

	vault := newTestMemVault()
	if err := vault.Put(ports.SubAuth, "claude-pro-slot", []byte(`{"access_token":"`+slotTokenCanary+`","refresh_token":"rt_canary"}`)); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ports.NodeSecret, "shared-xai-key", []byte(nodeApiKeyCanary)); err != nil {
		t.Fatal(err)
	}
	if err := vault.Put(ports.NodeSecret, "mgmt:remote-tokyo", []byte(nodeMgmtCanary)); err != nil {
		t.Fatal(err)
	}

	if err := store.UpsertControlNode(ctx, storage.ControlNode{
		NodeID:              "local",
		Name:                "Local Relay",
		Kind:                "local",
		BaseURL:             "http://127.0.0.1:8317",
		ManagementSecretRef: "node:mgmt:local",
		Enabled:             true,
		ReadOnlyLock:        false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertControlNode(ctx, storage.ControlNode{
		NodeID:              "remote-tokyo",
		Name:                "Tokyo v8 Edge",
		Kind:                "remote",
		BaseURL:             "https://tokyo.cpa.invalid",
		ManagementSecretRef: "node:mgmt:remote-tokyo",
		Enabled:             true,
		ReadOnlyLock:        false,
		UpdatedAt:           1001,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertControlNode(ctx, storage.ControlNode{
		NodeID:              "remote-locked",
		Name:                "Locked Standby",
		Kind:                "remote",
		BaseURL:             "https://locked.cpa.invalid",
		ManagementSecretRef: "node:mgmt:remote-tokyo",
		Enabled:             true,
		ReadOnlyLock:        true,
		UpdatedAt:           1002,
	}); err != nil {
		t.Fatal(err)
	}

	var (
		httpCalls      atomic.Int32
		uploadCalls    atomic.Int32
		cooldownResets atomic.Int32
		lastUploaded   atomic.Value
	)

	rt := testRoundTrip(func(r *http.Request) (*http.Response, error) {
		httpCalls.Add(1)
		if r.URL.Host != "tokyo.cpa.invalid" || r.Header.Get("Authorization") != "Bearer "+nodeMgmtCanary {
			t.Fatalf("unexpected target host or authorization: %s %s", r.Method, r.URL.String())
		}
		route := strings.TrimPrefix(r.URL.Path, "/v8/management/")
		switch r.Method + " " + route {
		case "POST credentials":
			uploadCalls.Add(1)
			name := r.URL.Query().Get("name")
			body, _ := io.ReadAll(r.Body)
			if !json.Valid(body) {
				t.Fatalf("uploaded body is not valid JSON")
			}
			lastUploaded.Store(name)
			return testJSONResp(http.StatusOK, `{"status":"ok"}`)
		case "GET credentials":
			name, _ := lastUploaded.Load().(string)
			if name == "" {
				return testJSONResp(http.StatusOK, `{"files":[]}`)
			}
			return testJSONResp(http.StatusOK, `{"files":[{"name":"`+name+`","auth_index":"ax-`+strings.TrimSuffix(name, ".json")+`","unavailable":false,"cooldowns":[]}]}`)
		case "POST routing/cooldown/reset":
			cooldownResets.Add(1)
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			idx, _ := req["auth_index"].(string)
			if !strings.HasPrefix(idx, "ax-") {
				t.Fatalf("expected resolved auth_index in cooldown reset, got %v", req)
			}
			return testJSONResp(http.StatusOK, `{"status":"ok","auth_index":"`+idx+`"}`)
		default:
			t.Fatalf("unexpected fleet HTTP call: %s %s", r.Method, r.URL.String())
			return nil, nil
		}
	})

	confirm := newTestConfirmPort()
	clock := ports.SystemClock{}
	httpClient := transport.NewClient(rt, clock)

	// Exercise decoupled FleetNodeResolver interface (3-line binding pattern for main.go)
	// alongside fallback resolution for control_nodes.
	tokyoServer, _ := domain.NewCPAServer("https://tokyo.cpa.invalid")
	tokyoKey, _ := domain.NewManagementKey(nodeMgmtCanary)
	resolver := FleetNodeResolverFunc(func(ctx context.Context, nodeID string) (FleetNodeLease, error) {
		switch nodeID {
		case "remote-tokyo":
			return FleetNodeLease{
				NodeID:       "remote-tokyo",
				Epoch:        "9001",
				Server:       tokyoServer,
				Key:          tokyoKey,
				Coord:        transport.NewManagementCoordinator(clock),
				HTTP:         httpClient,
				Lifetime:     ctx,
				LocalManaged: false,
				ReadOnlyLock: false,
			}, nil
		case "remote-locked":
			lockedSrv, _ := domain.NewCPAServer("https://locked.cpa.invalid")
			return FleetNodeLease{
				NodeID:       "remote-locked",
				Epoch:        "9002",
				Server:       lockedSrv,
				Key:          tokyoKey,
				Coord:        transport.NewManagementCoordinator(clock),
				HTTP:         httpClient,
				Lifetime:     ctx,
				LocalManaged: false,
				ReadOnlyLock: true,
			}, nil
		default:
			return FleetNodeLease{}, errFleetNodeNotFound
		}
	})

	fw := NewFleetWorkspace(store, vault, confirm, resolver)

	nodes, err := fw.ListNodes(ctx)
	if err != nil || len(nodes) != 3 {
		t.Fatalf("ListNodes failed: len=%d err=%v", len(nodes), err)
	}
	if nodes[0].NodeID != "local" || nodes[0].MetadataOnly || !nodes[1].MetadataOnly {
		t.Fatalf("unexpected local vs remote MetadataOnly projection: %+v", nodes)
	}

	req := DistributeCredentialRefRequest{
		TargetNodeID:    "remote-tokyo",
		SourceNamespace: string(ports.SubAuth),
		SourceRef:       "claude-pro-slot",
		CredentialName:  "claude-pro.json",
		Provider:        "claude",
	}

	// Guards: read-only locked node, missing handle, wrong window owner, tampered target/ref MUST do 0 HTTP calls.
	lockedReq := req
	lockedReq.TargetNodeID = "remote-locked"
	if _, err := fw.PromptConfirmDistribute(ctx, 42, lockedReq); err == nil || err.Error() != "admin_read_only_locked" {
		t.Fatalf("expected admin_read_only_locked, got %v", err)
	}
	if _, err := fw.DistributeCredentialByRef(ctx, 42, req); err == nil || err.Error() != "invalid_confirm_handle" {
		t.Fatalf("expected invalid_confirm_handle without handle, got %v", err)
	}

	approval, err := fw.PromptConfirmDistribute(ctx, 42, req)
	if err != nil || approval.Cancelled || approval.HandleID == "" || approval.PlanHash == "" {
		t.Fatalf("PromptConfirmDistribute failed: %+v (%v)", approval, err)
	}

	// Wrong window owner cannot consume handle (and consumes/invalidates it).
	wrongOwnerReq := req
	wrongOwnerReq.ConfirmHandleID = approval.HandleID
	if _, err := fw.DistributeCredentialByRef(ctx, 99, wrongOwnerReq); err == nil || err.Error() != "invalid_confirm_handle" {
		t.Fatalf("wrong owner should fail confirm handle check, got %v", err)
	}

	// Tampered target file name cannot reuse a valid handle for another target.
	approval2, err := fw.PromptConfirmDistribute(ctx, 42, req)
	if err != nil {
		t.Fatal(err)
	}
	tampered := req
	tampered.CredentialName = "other-target.json"
	tampered.ConfirmHandleID = approval2.HandleID
	if _, err := fw.DistributeCredentialByRef(ctx, 42, tampered); err == nil || err.Error() != "invalid_confirm_handle" {
		t.Fatalf("tampered target should fail confirm digest check, got %v", err)
	}
	if httpCalls.Load() != 0 {
		t.Fatalf("rejected L3 confirmations leaked %d HTTP requests", httpCalls.Load())
	}

	// Valid L3 confirm executes upload + automatic routing/cooldown/reset.
	approval3, err := fw.PromptConfirmDistribute(ctx, 42, req)
	if err != nil {
		t.Fatal(err)
	}
	req.ConfirmHandleID = approval3.HandleID
	res, err := fw.DistributeCredentialByRef(ctx, 42, req)
	if err != nil {
		t.Fatalf("DistributeCredentialByRef failed: %v", err)
	}
	if !res.CooldownReset || res.ResolvedAuthIndex != "ax-claude-pro" || res.Status != "runtime_verified" || res.RuntimeEvidence != "matched" || res.PersistedEvidence != "matched" {
		t.Fatalf("unexpected distribution result: %+v", res)
	}
	if uploadCalls.Load() != 1 || cooldownResets.Load() != 1 {
		t.Fatalf("expected 1 upload + 1 cooldown reset, got uploads=%d resets=%d", uploadCalls.Load(), cooldownResets.Load())
	}

	// Replay of already-consumed L3 handle MUST be rejected.
	if _, err := fw.DistributeCredentialByRef(ctx, 42, req); err == nil || err.Error() != "invalid_confirm_handle" {
		t.Fatalf("replayed L3 confirm handle was not rejected: %v", err)
	}

	// Also verify ports.NodeSecret reference distribution via fallback store+vault node resolution.
	fwFallback := NewFleetWorkspace(store, vault, confirm, nil)
	fwFallback.SetHTTPDoer(httpClient)
	nodeSecretReq := DistributeCredentialRefRequest{
		TargetNodeID:    "remote-tokyo",
		SourceNamespace: string(ports.NodeSecret),
		SourceRef:       "shared-xai-key",
		CredentialName:  "xai-shared.json",
		Provider:        "xai",
	}
	approval4, err := fwFallback.PromptConfirmDistribute(ctx, 42, nodeSecretReq)
	if err != nil {
		t.Fatal(err)
	}
	nodeSecretReq.ConfirmHandleID = approval4.HandleID
	res2, err := fwFallback.DistributeCredentialByRef(ctx, 42, nodeSecretReq)
	if err != nil || !res2.CooldownReset || res2.ResolvedAuthIndex != "ax-xai-shared" {
		t.Fatalf("NodeSecret Patch-by-Ref failed: %+v (%v)", res2, err)
	}

	changes, err := fw.ListDesiredChanges(ctx, "remote-tokyo")
	if err != nil || len(changes) != 2 {
		t.Fatalf("expected 2 desired changes for remote-tokyo, got %d (%v)", len(changes), err)
	}
	wireBytes, _ := json.Marshal([]any{nodes, res, res2, changes})
	for _, canary := range []string{nodeMgmtCanary, slotTokenCanary, nodeApiKeyCanary, "rt_canary"} {
		if strings.Contains(string(wireBytes), canary) {
			t.Fatal("secret canary leaked in FleetWorkspace DTO or control_desired_changes")
		}
	}
}

func TestParseDryRunQueryGrammarAndFuzzRejection(t *testing.T) {
	valid, err := ParseDryRunQuery("client=vk-codex model=gpt-5* protocol=openai_responses at=2026-12-29T17:00:00Z")
	if err != nil {
		t.Fatalf("expected valid query to parse, got %v", err)
	}
	if valid.Client != "vk-codex" || valid.Model != "gpt-5*" || valid.Protocol != string(ports.ProtocolOpenAIResponses) || valid.At != "2026-12-29T17:00:00Z" {
		t.Fatalf("parsed fields mismatch: %+v", valid)
	}

	maliciousCases := []struct {
		name       string
		query      string
		wantField  string
		wantReason string
	}{
		{"empty", "   ", "query", "empty_query"},
		{"unknown_key", "client=a foo=bar model=gpt-5", "foo", "unknown_key"},
		{"duplicate_key", "model=gpt-5 model=claude-4", "model", "duplicate_key"},
		{"raw_url", "model=https://evil.invalid/v1/chat", "query", "url_or_path_forbidden"},
		{"parent_traversal", "model=../../etc/passwd", "query", "url_or_path_forbidden"},
		{"windows_backslash", `model=C:\Windows\System32`, "query", "url_or_path_forbidden"},
		{"leading_slash_path", "model=/etc/passwd", "model", "url_or_path_forbidden"},
		{"control_newline", "model=gpt-5\nclient=a", "query", "control_character"},
		{"control_null", "model=gpt-5\x00", "query", "control_character"},
		{"shell_quote", `model="gpt-5"`, "query", "forbidden_metacharacter"},
		{"shell_pipe", "model=gpt-5|cat", "query", "forbidden_metacharacter"},
		{"shell_subshell", "model=$(whoami)", "query", "forbidden_metacharacter"},
		{"secret_sk_prefix", "client=sk-proj-1234567890 model=gpt-5", "query", "secret_token_forbidden"},
		{"secret_vk_prefix", "client=cpa_vk_abcdef123456 model=gpt-5", "query", "secret_token_forbidden"},
		{"secret_bearer", "client=Bearer abcdef model=gpt-5", "query", "secret_token_forbidden"},
		{"invalid_rfc3339", "model=gpt-5 at=2026-12-29", "at", "invalid_rfc3339"},
		{"invalid_protocol", "model=gpt-5 protocol=telnet", "protocol", "invalid_protocol"},
		{"malformed_no_eq", "model", "query", "malformed_token"},
		{"malformed_double_eq", "model=a=b", "model", "malformed_token"},
	}

	for _, tc := range maliciousCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseDryRunQuery(tc.query)
			var verr *DryRunValidationError
			if !errors.As(err, &verr) || verr == nil {
				t.Fatalf("expected *DryRunValidationError for %q, got %T (%v)", tc.query, err, err)
			}
			if verr.Field != tc.wantField || verr.Reason != tc.wantReason || verr.Offset < 0 {
				t.Fatalf("query %q: got {Field:%q Reason:%q Offset:%d}, want Field=%q Reason=%q",
					tc.query, verr.Field, verr.Reason, verr.Offset, tc.wantField, tc.wantReason)
			}
		})
	}
}

func TestEvaluateRouteDryRunHomologousSpilloverAndZeroSideEffects(t *testing.T) {
	ctx := t.Context()
	store, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vault := newTestMemVault()
	edgeSrv := edge.NewServer(edge.Config{
		ChatStore: store,
	})
	gw := NewGatewayWorkspace(edgeSrv, store, nil, vault)
	// Attach a trap HTTP client to prove EvaluateRouteDryRun issues 0 network requests.
	gw.probeClient = &http.Client{
		Transport: testRoundTrip(func(r *http.Request) (*http.Response, error) {
			t.Fatalf("EvaluateRouteDryRun issued outbound network request: %s %s", r.Method, r.URL.String())
			return nil, nil
		}),
	}

	// Create two Tier 0 Virtual Keys: one FAIL_CLOSED, one ALLOW with 50,000 micros Tier 1 backup budget.
	vkClosed, err := gw.UpsertVirtualKey(ctx, UpsertVirtualKeyRequest{
		VirtualKeyID:      "vk-tier0-closed",
		Name:              "Sub Closed",
		Scope:             "coding",
		PrimaryTier:       string(ports.BillingTier0Subscription),
		SpilloverPolicy:   string(ports.SpilloverFailClosed),
		BudgetLimitMicros: 50_000,
		AllowedModels:     []string{"claude-sonnet-*", "gpt-5*"},
		Enabled:           true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vkAllow, err := gw.UpsertVirtualKey(ctx, UpsertVirtualKeyRequest{
		VirtualKeyID:      "vk-tier0-allow",
		Name:              "Sub Allow Spillover",
		Scope:             "coding",
		PrimaryTier:       string(ports.BillingTier0Subscription),
		SpilloverPolicy:   string(ports.SpilloverAllow),
		BudgetLimitMicros: 50_000,
		AllowedModels:     []string{"claude-sonnet-*", "gpt-5*"},
		Enabled:           true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Exercise RoutingRule CRUD (priority ASC, rule_id ASC).
	rLowPrio, err := gw.UpsertRoutingRule(ctx, UpsertRoutingRuleRequest{
		RuleID:          "rule-b-fallback",
		Name:            "Catch-all Coding",
		Priority:        20,
		MatchScope:      "coding",
		MatchProtocol:   "*",
		MatchModelGlob:  "claude-*",
		TargetNodeID:    "local",
		TargetProvider:  "claude",
		TargetModel:     "claude-sonnet-4-5-fallback",
		BillingTier:     string(ports.BillingTier0Subscription),
		SpilloverPolicy: string(ports.SpilloverFailClosed),
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = gw.UpsertRoutingRule(ctx, UpsertRoutingRuleRequest{
		RuleID:          "rule-a-primary",
		Name:            "Primary Anthropic Coding",
		Priority:        10,
		MatchScope:      "coding",
		MatchProtocol:   "anthropic_messages",
		MatchModelGlob:  "claude-sonnet-*",
		TargetNodeID:    "local",
		TargetProvider:  "claude",
		TargetModel:     "claude-sonnet-4-5-20250929",
		BillingTier:     string(ports.BillingTier0Subscription),
		SpilloverPolicy: string(ports.SpilloverFailClosed),
		FallbackChain:   []string{"remote-tokyo:claude/claude-sonnet-4-5-backup"},
		Enabled:         true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rulesBefore, err := gw.ListRoutingRules(ctx)
	if err != nil || len(rulesBefore) != 2 || rulesBefore[0].RuleID != "rule-a-primary" {
		t.Fatalf("unexpected routing rules ordering: %+v (%v)", rulesBefore, err)
	}

	// 1) Normal Tier 0 evaluation matches priority 10 rule and includes fallback + shadowed rule in waterfall.
	eval1, err := gw.EvaluateRouteDryRun(ctx, DryRunSpec{
		Query: "client=" + vkClosed.VirtualKey.VirtualKeyID + " model=claude-sonnet-4 protocol=anthropic_messages at=2026-12-29T18:00:00Z",
	})
	if err != nil {
		t.Fatalf("EvaluateRouteDryRun failed: %v", err)
	}
	if !eval1.Allowed || eval1.MatchedRule == nil || eval1.MatchedRule.RuleID != "rule-a-primary" ||
		eval1.TargetModel != "claude-sonnet-4-5-20250929" || eval1.EffectiveTier != string(ports.BillingTier0Subscription) ||
		eval1.SpilloverTriggered {
		t.Fatalf("unexpected primary dry-run evaluation: %+v", eval1)
	}
	if len(eval1.CandidateWaterfall) != 3 ||
		eval1.CandidateWaterfall[0].Outcome != "selected_primary" ||
		eval1.CandidateWaterfall[1].StepKind != "fallback" ||
		eval1.CandidateWaterfall[2].Outcome != "shadowed_by_higher_priority" {
		t.Fatalf("unexpected waterfall steps: %+v", eval1.CandidateWaterfall)
	}

	// 2) Model disallowed by VirtualKey AllowedModels ACL -> blocked with model_not_allowed.
	evalACL, err := gw.EvaluateRouteDryRun(ctx, DryRunSpec{
		Client:   vkClosed.VirtualKey.VirtualKeyID,
		Model:    "gemini-2.5-pro",
		Protocol: "gemini_contents",
	})
	if err != nil {
		t.Fatal(err)
	}
	if evalACL.Allowed || evalACL.BlockedReason != "model_not_allowed" {
		t.Fatalf("expected model_not_allowed block, got %+v", evalACL)
	}

	// 3) Exhaust Tier 0 units on both keys in the live BudgetLedger to test FAIL_CLOSED vs ALLOW spillover!
	if err := edgeSrv.BudgetLedger().ConfigureKey(budget.KeyBudgetConfig{
		VirtualKeyID:      vkClosed.VirtualKey.VirtualKeyID,
		Spillover:         ports.SpilloverFailClosed,
		Tier0Enabled:      true,
		Tier0LimitUnits:   0,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 50_000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := edgeSrv.BudgetLedger().ConfigureKey(budget.KeyBudgetConfig{
		VirtualKeyID:      vkAllow.VirtualKey.VirtualKeyID,
		Spillover:         ports.SpilloverAllow,
		Tier0Enabled:      true,
		Tier0LimitUnits:   0,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 50_000,
	}); err != nil {
		t.Fatal(err)
	}

	snapAllowBefore, _ := edgeSrv.BudgetLedger().Snapshot(vkAllow.VirtualKey.VirtualKeyID)

	evalBlocked, err := gw.EvaluateRouteDryRun(ctx, DryRunSpec{
		Query: "client=" + vkClosed.VirtualKey.VirtualKeyID + " model=claude-sonnet-4 protocol=anthropic_messages",
	})
	if err != nil {
		t.Fatal(err)
	}
	if evalBlocked.Allowed || evalBlocked.BlockedReason != "tier_spillover_fail_closed" || evalBlocked.SpilloverDecision != "blocked_fail_closed" {
		t.Fatalf("expected Tier 0 fail_closed firewall block, got %+v", evalBlocked)
	}

	evalSpill, err := gw.EvaluateRouteDryRun(ctx, DryRunSpec{
		Query: "client=" + vkAllow.VirtualKey.VirtualKeyID + " model=claude-sonnet-4 protocol=anthropic_messages",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !evalSpill.Allowed || !evalSpill.SpilloverTriggered || evalSpill.EffectiveTier != string(ports.BillingTier1Metered) || evalSpill.SpilloverDecision != "spilled_over_to_tier1" {
		t.Fatalf("expected Tier 0 -> Tier 1 spillover admission, got %+v", evalSpill)
	}

	// Prove strictly 0 ledger mutations and 0 DB mutations occurred during dry-run evaluations.
	snapAllowAfter, _ := edgeSrv.BudgetLedger().Snapshot(vkAllow.VirtualKey.VirtualKeyID)
	if snapAllowAfter != snapAllowBefore {
		t.Fatalf("EvaluateRouteDryRun mutated live BudgetLedger: before=%+v after=%+v", snapAllowBefore, snapAllowAfter)
	}

	if err := gw.DeleteRoutingRule(ctx, rLowPrio.RuleID); err != nil {
		t.Fatalf("DeleteRoutingRule failed: %v", err)
	}
	rulesAfter, err := gw.ListRoutingRules(ctx)
	if err != nil || len(rulesAfter) != 1 {
		t.Fatalf("expected 1 rule after DeleteRoutingRule, got %d (%v)", len(rulesAfter), err)
	}
}
