package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/gateway/budget"
	"cpa-quota-mygo/internal/core/gateway/edge"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
)

var (
	ErrGatewayUnavailable     = errors.New("gateway_unavailable")
	ErrInvalidVirtualKeySpec  = errors.New("invalid_virtual_key_spec")
	ErrInvalidRoutingRuleSpec = errors.New("invalid_routing_rule_spec")
)

type FlightRecorderStatusDTO struct {
	Enabled          bool   `json:"enabled"`
	Shredding        bool   `json:"shredding"`
	DisabledReason   string `json:"disabledReason"`
	DEKGeneration    int64  `json:"dekGeneration"`
	Enqueued         int64  `json:"enqueued"`
	Persisted        int64  `json:"persisted"`
	DroppedQueueFull int64  `json:"droppedQueueFull"`
	SealFailures     int64  `json:"sealFailures"`
}

type GatewayStatusDTO struct {
	Ready            bool                    `json:"ready"`
	Draining         bool                    `json:"draining"`
	InFlight         int64                   `json:"inFlight"`
	TelemetryDropped int64                   `json:"telemetryDropped"`
	LedgerCorrupt    bool                    `json:"ledgerCorrupt"`
	ScannerReady     bool                    `json:"scannerReady"`
	AdapterReady     bool                    `json:"adapterReady"`
	ModelsCount      int                     `json:"modelsCount"`
	ListenAddr       string                  `json:"listenAddr"`
	Mode             string                  `json:"mode"`
	FlightRecorder   FlightRecorderStatusDTO `json:"flightRecorder"`
}

type VirtualKeyDTO struct {
	VirtualKeyID          string   `json:"virtualKeyId"`
	Name                  string   `json:"name"`
	Scope                 string   `json:"scope"`
	KeyHint               string   `json:"keyHint"`
	PrimaryTier           string   `json:"primaryTier"`
	SpilloverPolicy       string   `json:"spilloverPolicy"`
	BudgetLimitMicros     int64    `json:"budgetLimitMicros"`
	BudgetWindow          string   `json:"budgetWindow"`
	FlightRecorderEnabled bool     `json:"flightRecorderEnabled"`
	AllowedModels         []string `json:"allowedModels"`
	Enabled               bool     `json:"enabled"`
	CreatedAt             int64    `json:"createdAt"`
	UpdatedAt             int64    `json:"updatedAt"`
}

type UpsertVirtualKeyRequest struct {
	VirtualKeyID          string   `json:"virtualKeyId"`
	Name                  string   `json:"name"`
	Scope                 string   `json:"scope"`
	PrimaryTier           string   `json:"primaryTier"`
	SpilloverPolicy       string   `json:"spilloverPolicy"`
	BudgetLimitMicros     int64    `json:"budgetLimitMicros"`
	BudgetWindow          string   `json:"budgetWindow"`
	FlightRecorderEnabled bool     `json:"flightRecorderEnabled"`
	AllowedModels         []string `json:"allowedModels"`
	Enabled               bool     `json:"enabled"`
	RotateSecret          bool     `json:"rotateSecret"`
}

type UpsertVirtualKeyResult struct {
	VirtualKey      VirtualKeyDTO `json:"virtualKey"`
	GeneratedSecret string        `json:"generatedSecret,omitempty"`
}

// GatewayWorkspace coordinates local Relay Edge status, FlightRecorder controls,
// and Virtual Key management for both the desktop Bridge and headless CLI.
type GatewayWorkspace struct {
	edge           *edge.Server
	chatStore      *storage.ChatStore
	telemetryStore *telemetry.Store
	vault          ports.SecretStore
	probeClient    *http.Client
}

func NewGatewayWorkspace(
	edgeServer *edge.Server,
	chatStore *storage.ChatStore,
	telemetryStore *telemetry.Store,
	vault ports.SecretStore,
) *GatewayWorkspace {
	return &GatewayWorkspace{
		edge:           edgeServer,
		chatStore:      chatStore,
		telemetryStore: telemetryStore,
		vault:          vault,
		probeClient:    &http.Client{Timeout: 800 * time.Millisecond},
	}
}

func toGatewayStatusDTO(h edge.HealthReport) GatewayStatusDTO {
	return GatewayStatusDTO{
		Ready:            h.Ready,
		Draining:         h.Draining,
		InFlight:         h.InFlight,
		TelemetryDropped: int64(h.TelemetryDropped),
		LedgerCorrupt:    h.LedgerCorrupt,
		ScannerReady:     h.ScannerReady,
		AdapterReady:     h.AdapterReady,
		ModelsCount:      h.ModelsCount,
		ListenAddr:       h.ListenAddr,
		Mode:             h.Mode,
		FlightRecorder: FlightRecorderStatusDTO{
			Enabled:          h.FlightRecorder.Enabled,
			Shredding:        h.FlightRecorder.Shredding,
			DisabledReason:   h.FlightRecorder.DisabledReason,
			DEKGeneration:    int64(h.FlightRecorder.DEKGeneration),
			Enqueued:         h.FlightRecorder.Enqueued,
			Persisted:        h.FlightRecorder.Persisted,
			DroppedQueueFull: h.FlightRecorder.DroppedQueueFull,
			SealFailures:     h.FlightRecorder.SealFailures,
		},
	}
}

func toVirtualKeyDTO(vk storage.ControlVirtualKey) VirtualKeyDTO {
	models := slices.Clone(vk.AllowedModels)
	if models == nil {
		models = []string{}
	}
	return VirtualKeyDTO{
		VirtualKeyID:          vk.VirtualKeyID,
		Name:                  vk.Name,
		Scope:                 vk.Scope,
		KeyHint:               vk.KeyHint,
		PrimaryTier:           vk.PrimaryTier,
		SpilloverPolicy:       vk.SpilloverPolicy,
		BudgetLimitMicros:     vk.BudgetLimitMicros,
		BudgetWindow:          vk.BudgetWindow,
		FlightRecorderEnabled: vk.FlightRecorderEnabled,
		AllowedModels:         models,
		Enabled:               vk.Enabled,
		CreatedAt:             vk.CreatedAt,
		UpdatedAt:             vk.UpdatedAt,
	}
}

func (w *GatewayWorkspace) GetStatus(ctx context.Context) (GatewayStatusDTO, error) {
	if w == nil || w.edge == nil {
		return GatewayStatusDTO{}, ErrGatewayUnavailable
	}
	localSnap := w.edge.HealthSnapshot(ctx)
	if localSnap.Mode == "observer_only" && localSnap.ListenAddr != "" && w.probeClient != nil {
		if remote, ok := w.probeExternalGateway(ctx, localSnap.ListenAddr); ok {
			remote.Mode = "observer_only"
			return toGatewayStatusDTO(remote), nil
		}
	}
	return toGatewayStatusDTO(localSnap), nil
}

func (w *GatewayWorkspace) probeExternalGateway(ctx context.Context, addr string) (edge.HealthReport, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return edge.HealthReport{}, false
	}
	req.Host = addr
	resp, err := w.probeClient.Do(req)
	if err != nil {
		return edge.HealthReport{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return edge.HealthReport{}, false
	}
	var out edge.HealthReport
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return edge.HealthReport{}, false
	}
	out.ListenAddr = addr
	return out, true
}

func (w *GatewayWorkspace) SetFlightRecorderEnabled(ctx context.Context, enabled bool) (GatewayStatusDTO, error) {
	if w == nil || w.edge == nil || w.edge.FlightRecorder() == nil {
		return GatewayStatusDTO{}, ErrGatewayUnavailable
	}
	if err := w.edge.FlightRecorder().SetEnabled(ctx, enabled); err != nil {
		return GatewayStatusDTO{}, err
	}
	return w.GetStatus(ctx)
}

func (w *GatewayWorkspace) ShredFlightRecorder(ctx context.Context) (GatewayStatusDTO, error) {
	if w == nil || w.edge == nil || w.edge.FlightRecorder() == nil {
		return GatewayStatusDTO{}, ErrGatewayUnavailable
	}
	if err := w.edge.FlightRecorder().CryptoShred(ctx); err != nil {
		return GatewayStatusDTO{}, err
	}
	return w.GetStatus(ctx)
}

func (w *GatewayWorkspace) ListVirtualKeys(ctx context.Context) ([]VirtualKeyDTO, error) {
	if w == nil || w.chatStore == nil {
		return nil, ErrGatewayUnavailable
	}
	rows, err := w.chatStore.ListControlVirtualKeys(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]VirtualKeyDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toVirtualKeyDTO(r))
	}
	return out, nil
}

func MintVirtualKeySecret() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "cpa_vk_" + hex.EncodeToString(raw[:]), nil
}

func (w *GatewayWorkspace) UpsertVirtualKey(ctx context.Context, req UpsertVirtualKeyRequest) (UpsertVirtualKeyResult, error) {
	if w == nil || w.chatStore == nil {
		return UpsertVirtualKeyResult{}, ErrGatewayUnavailable
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return UpsertVirtualKeyResult{}, ErrInvalidVirtualKeySpec
	}
	if req.BudgetLimitMicros < 0 {
		return UpsertVirtualKeyResult{}, ErrInvalidVirtualKeySpec
	}

	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = "default"
	}
	tier := strings.TrimSpace(req.PrimaryTier)
	if tier == "" {
		tier = string(ports.BillingTier0Subscription)
	}
	if tier != string(ports.BillingTier0Subscription) && tier != string(ports.BillingTier1Metered) {
		return UpsertVirtualKeyResult{}, ErrInvalidVirtualKeySpec
	}
	spill := strings.TrimSpace(req.SpilloverPolicy)
	if spill == "" {
		spill = string(ports.SpilloverFailClosed)
	}
	if spill != string(ports.SpilloverFailClosed) && spill != string(ports.SpilloverAllow) {
		return UpsertVirtualKeyResult{}, ErrInvalidVirtualKeySpec
	}
	window := strings.TrimSpace(req.BudgetWindow)
	if window == "" {
		window = "daily"
	}
	switch window {
	case "daily", "weekly", "monthly", "total":
	default:
		return UpsertVirtualKeyResult{}, ErrInvalidVirtualKeySpec
	}

	vkID := strings.TrimSpace(req.VirtualKeyID)
	isNew := false
	var existing storage.ControlVirtualKey
	if vkID == "" {
		vkID = "vk-" + strings.ToLower(rand.Text()[:12])
		isNew = true
	} else {
		got, err := w.chatStore.GetControlVirtualKey(ctx, vkID)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				isNew = true
			} else {
				return UpsertVirtualKeyResult{}, err
			}
		} else {
			existing = got
		}
	}

	nowMs := time.Now().UTC().UnixMilli()
	createdAt := existing.CreatedAt
	if createdAt == 0 {
		createdAt = nowMs
	}

	keyHash := existing.KeyHash
	keyHint := existing.KeyHint
	var generatedSecret string

	if isNew || req.RotateSecret || keyHash == "" {
		secret, err := MintVirtualKeySecret()
		if err != nil {
			return UpsertVirtualKeyResult{}, err
		}
		generatedSecret = secret
		keyHash = edge.HashVirtualKey(secret)
		keyHint = edge.VirtualKeyHint(secret)
		if w.vault != nil {
			rawBytes := []byte(secret)
			_ = w.vault.Put(ports.SubAuth, vkID, rawBytes)
			clear(rawBytes)
		}
	}

	record := storage.ControlVirtualKey{
		VirtualKeyID:          vkID,
		Name:                  name,
		Scope:                 scope,
		KeyHash:               keyHash,
		KeyHint:               keyHint,
		PrimaryTier:           tier,
		SpilloverPolicy:       spill,
		BudgetLimitMicros:     req.BudgetLimitMicros,
		BudgetWindow:          window,
		FlightRecorderEnabled: req.FlightRecorderEnabled,
		AllowedModels:         slices.Clone(req.AllowedModels),
		Enabled:               req.Enabled,
		CreatedAt:             createdAt,
		UpdatedAt:             nowMs,
	}

	if err := w.chatStore.UpsertControlVirtualKey(ctx, record); err != nil {
		return UpsertVirtualKeyResult{}, err
	}
	if w.edge != nil {
		_ = w.edge.RegisterVirtualKey(record, generatedSecret)
	}

	return UpsertVirtualKeyResult{
		VirtualKey:      toVirtualKeyDTO(record),
		GeneratedSecret: generatedSecret,
	}, nil
}

type RoutingRuleDTO struct {
	RuleID          string   `json:"ruleId"`
	Name            string   `json:"name"`
	Priority        int64    `json:"priority"`
	MatchScope      string   `json:"matchScope"`
	MatchProtocol   string   `json:"matchProtocol"`
	MatchModelGlob  string   `json:"matchModelGlob"`
	TargetNodeID    string   `json:"targetNodeId"`
	TargetProvider  string   `json:"targetProvider"`
	TargetModel     string   `json:"targetModel"`
	BillingTier     string   `json:"billingTier"`
	SpilloverPolicy string   `json:"spilloverPolicy"`
	FallbackChain   []string `json:"fallbackChain"`
	Enabled         bool     `json:"enabled"`
	CreatedAt       int64    `json:"createdAt"`
	UpdatedAt       int64    `json:"updatedAt"`
}

type UpsertRoutingRuleRequest struct {
	RuleID          string   `json:"ruleId"`
	Name            string   `json:"name"`
	Priority        int64    `json:"priority"`
	MatchScope      string   `json:"matchScope"`
	MatchProtocol   string   `json:"matchProtocol"`
	MatchModelGlob  string   `json:"matchModelGlob"`
	TargetNodeID    string   `json:"targetNodeId"`
	TargetProvider  string   `json:"targetProvider"`
	TargetModel     string   `json:"targetModel"`
	BillingTier     string   `json:"billingTier"`
	SpilloverPolicy string   `json:"spilloverPolicy"`
	FallbackChain   []string `json:"fallbackChain"`
	Enabled         bool     `json:"enabled"`
}

func toRoutingRuleDTO(rule storage.ControlRoutingRule) RoutingRuleDTO {
	chain := slices.Clone(rule.FallbackChain)
	if chain == nil {
		chain = []string{}
	}
	return RoutingRuleDTO{
		RuleID:          rule.RuleID,
		Name:            rule.Name,
		Priority:        rule.Priority,
		MatchScope:      rule.MatchScope,
		MatchProtocol:   rule.MatchProtocol,
		MatchModelGlob:  rule.MatchModelGlob,
		TargetNodeID:    rule.TargetNodeID,
		TargetProvider:  rule.TargetProvider,
		TargetModel:     rule.TargetModel,
		BillingTier:     rule.BillingTier,
		SpilloverPolicy: rule.SpilloverPolicy,
		FallbackChain:   chain,
		Enabled:         rule.Enabled,
		CreatedAt:       rule.CreatedAt,
		UpdatedAt:       rule.UpdatedAt,
	}
}

func isValidRuleScope(s string) bool {
	if s == "*" {
		return true
	}
	if s == "" || len(s) > 64 || s == "." || s == ".." || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func (w *GatewayWorkspace) ListRoutingRules(ctx context.Context) ([]RoutingRuleDTO, error) {
	if w == nil || w.chatStore == nil {
		return nil, ErrGatewayUnavailable
	}
	rows, err := w.chatStore.ListControlRoutingRules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RoutingRuleDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRoutingRuleDTO(r))
	}
	return out, nil
}

func (w *GatewayWorkspace) UpsertRoutingRule(ctx context.Context, req UpsertRoutingRuleRequest) (RoutingRuleDTO, error) {
	if w == nil || w.chatStore == nil {
		return RoutingRuleDTO{}, ErrGatewayUnavailable
	}
	name := strings.TrimSpace(req.Name)
	if !safeConfirmText(name, 128) {
		return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
	}

	matchScope := strings.TrimSpace(req.MatchScope)
	if matchScope == "" {
		matchScope = "*"
	}
	if !isValidRuleScope(matchScope) {
		return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
	}

	matchProto := strings.TrimSpace(req.MatchProtocol)
	if matchProto == "" || matchProto == "*" {
		matchProto = "*"
	} else {
		normProto, ok := normalizeDryRunProtocol(matchProto)
		if !ok {
			return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
		}
		matchProto = string(normProto)
	}

	matchGlob := strings.TrimSpace(req.MatchModelGlob)
	if matchGlob == "" {
		matchGlob = "*"
	}
	if matchGlob != "*" {
		if reason := validateDryRunModelToken(matchGlob); reason != "" {
			return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
		}
	}

	targetNodeID := strings.TrimSpace(req.TargetNodeID)
	if targetNodeID == "" {
		targetNodeID = "local"
	}
	if !safeConfirmText(targetNodeID, 128) || strings.ContainsAny(targetNodeID, `/\?#:`) || strings.Contains(targetNodeID, "..") {
		return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
	}

	targetProvider := strings.TrimSpace(req.TargetProvider)
	if targetProvider != "" && (!safeConfirmText(targetProvider, 128) || strings.ContainsAny(targetProvider, `/\?#:`)) {
		return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
	}

	targetModel := strings.TrimSpace(req.TargetModel)
	if targetModel != "" {
		if reason := validateDryRunModelToken(targetModel); reason != "" {
			return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
		}
	}

	billingTier := strings.TrimSpace(req.BillingTier)
	if billingTier == "" {
		billingTier = string(ports.BillingTier0Subscription)
	}
	if billingTier != string(ports.BillingTier0Subscription) && billingTier != string(ports.BillingTier1Metered) {
		return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
	}

	spillover := strings.TrimSpace(req.SpilloverPolicy)
	if spillover == "" {
		spillover = string(ports.SpilloverFailClosed)
	}
	if spillover != string(ports.SpilloverFailClosed) && spillover != string(ports.SpilloverAllow) {
		return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
	}

	cleanChain := make([]string, 0, len(req.FallbackChain))
	for _, item := range req.FallbackChain {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || !safeConfirmText(trimmed, 160) || hasDryRunSecretShape(trimmed) || strings.Contains(trimmed, "://") || strings.Contains(trimmed, "..") || strings.ContainsRune(trimmed, '\\') {
			return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
		}
		cleanChain = append(cleanChain, trimmed)
	}

	ruleID := strings.TrimSpace(req.RuleID)
	var existing storage.ControlRoutingRule
	if ruleID == "" {
		ruleID = "rule-" + strings.ToLower(rand.Text()[:12])
	} else {
		if !validWriteSegment(ruleID) || len(ruleID) > 128 {
			return RoutingRuleDTO{}, ErrInvalidRoutingRuleSpec
		}
		got, err := w.chatStore.GetControlRoutingRule(ctx, ruleID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return RoutingRuleDTO{}, err
		}
		if err == nil {
			existing = got
		}
	}

	nowMs := time.Now().UTC().UnixMilli()
	createdAt := existing.CreatedAt
	if createdAt == 0 {
		createdAt = nowMs
	}

	record := storage.ControlRoutingRule{
		RuleID:          ruleID,
		Name:            name,
		Priority:        req.Priority,
		MatchScope:      matchScope,
		MatchProtocol:   matchProto,
		MatchModelGlob:  matchGlob,
		TargetNodeID:    targetNodeID,
		TargetProvider:  targetProvider,
		TargetModel:     targetModel,
		BillingTier:     billingTier,
		SpilloverPolicy: spillover,
		FallbackChain:   cleanChain,
		Enabled:         req.Enabled,
		CreatedAt:       createdAt,
		UpdatedAt:       nowMs,
	}
	if err := w.chatStore.UpsertControlRoutingRule(ctx, record); err != nil {
		return RoutingRuleDTO{}, err
	}
	return toRoutingRuleDTO(record), nil
}

func (w *GatewayWorkspace) DeleteRoutingRule(ctx context.Context, ruleID string) error {
	if w == nil || w.chatStore == nil {
		return ErrGatewayUnavailable
	}
	ruleID = strings.TrimSpace(ruleID)
	if !validWriteSegment(ruleID) {
		return ErrInvalidRoutingRuleSpec
	}
	return w.chatStore.DeleteControlRoutingRule(ctx, ruleID)
}

// DryRunSpec accepts structured route-evaluation parameters AND/OR a single-line
// restricted query expression (`client=<id> model=<glob_or_name> protocol=<proto> at=<RFC3339>`).
type DryRunSpec struct {
	Query    string `json:"query,omitempty"`
	Client   string `json:"client,omitempty"`
	Model    string `json:"model,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	At       string `json:"at,omitempty"`
}

type DryRunValidationError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
	Offset int    `json:"offset"`
}

func (e *DryRunValidationError) Error() string {
	if e == nil {
		return "invalid_dry_run_query"
	}
	return fmt.Sprintf("invalid_dry_run_query: field=%s reason=%s offset=%d", e.Field, e.Reason, e.Offset)
}

type DryRunWaterfallStepDTO struct {
	StepIndex       int    `json:"stepIndex"`
	StepKind        string `json:"stepKind"`
	RuleID          string `json:"ruleId,omitempty"`
	RuleName        string `json:"ruleName,omitempty"`
	Priority        int64  `json:"priority,omitempty"`
	TargetNodeID    string `json:"targetNodeId,omitempty"`
	TargetProvider  string `json:"targetProvider,omitempty"`
	TargetModel     string `json:"targetModel,omitempty"`
	BillingTier     string `json:"billingTier,omitempty"`
	SpilloverPolicy string `json:"spilloverPolicy,omitempty"`
	Matched         bool   `json:"matched"`
	Selected        bool   `json:"selected"`
	Outcome         string `json:"outcome"`
	Reason          string `json:"reason,omitempty"`
}

type DryRunEvaluationDTO struct {
	Allowed              bool                     `json:"allowed"`
	BlockedReason        string                   `json:"blockedReason,omitempty"`
	NormalizedQuery      string                   `json:"normalizedQuery"`
	Client               string                   `json:"client"`
	ResolvedVirtualKeyID string                   `json:"resolvedVirtualKeyId,omitempty"`
	EffectiveScope       string                   `json:"effectiveScope"`
	RequestedModel       string                   `json:"requestedModel"`
	EffectiveProtocol    string                   `json:"effectiveProtocol"`
	EvaluatedAt          string                   `json:"evaluatedAt"`
	TargetNodeID         string                   `json:"targetNodeId"`
	TargetProvider       string                   `json:"targetProvider,omitempty"`
	TargetModel          string                   `json:"targetModel"`
	PrimaryTier          string                   `json:"primaryTier"`
	EffectiveTier        string                   `json:"effectiveTier"`
	SpilloverPolicy      string                   `json:"spilloverPolicy"`
	SpilloverDecision    string                   `json:"spilloverDecision"`
	SpilloverTriggered   bool                     `json:"spilloverTriggered"`
	MatchedRule          *RoutingRuleDTO          `json:"matchedRule,omitempty"`
	CandidateWaterfall   []DryRunWaterfallStepDTO `json:"candidateWaterfall"`
}

var dryRunForbiddenSecretMarkers = []string{
	"bearer ",
	"basic ",
	"cpa_vk_",
	"sk-",
	"pk_live_",
	"rk_live_",
	"ghp_",
	"gho_",
	"ghu_",
	"ghs_",
	"ghr_",
	"github_pat_",
	"xoxb-",
	"xoxp-",
	"aiza",
	"ya29.",
	"eyj",
}

func findDryRunSecretMarker(s string) int {
	lower := strings.ToLower(s)
	best := -1
	for _, marker := range dryRunForbiddenSecretMarkers {
		if idx := strings.Index(lower, marker); idx >= 0 {
			if best < 0 || idx < best {
				best = idx
			}
		}
	}
	return best
}

func hasDryRunSecretShape(s string) bool {
	return findDryRunSecretMarker(s) >= 0
}

func isDryRunMetachar(r rune) bool {
	switch r {
	case '\'', '"', '`', ';', '|', '&', '$', '(', ')', '<', '>', '{', '}', '[', ']', '!', '#', '%', '~':
		return true
	default:
		return false
	}
}

func isDryRunControlRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
}

func normalizeDryRunProtocol(raw string) (ports.WireProtocol, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ports.ProtocolOpenAIChat), "openai":
		return ports.ProtocolOpenAIChat, true
	case string(ports.ProtocolOpenAIResponses), "responses":
		return ports.ProtocolOpenAIResponses, true
	case string(ports.ProtocolAnthropic), "anthropic":
		return ports.ProtocolAnthropic, true
	case string(ports.ProtocolGemini), "gemini":
		return ports.ProtocolGemini, true
	default:
		return "", false
	}
}

func validateDryRunClientToken(val string) string {
	if val == "" || len(val) > 128 {
		return "invalid_client"
	}
	if hasDryRunSecretShape(val) {
		return "secret_token_forbidden"
	}
	if strings.Contains(val, "://") || strings.Contains(val, "..") || strings.ContainsAny(val, `/\`) {
		return "url_or_path_forbidden"
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == ':' {
			continue
		}
		return "invalid_client"
	}
	return ""
}

func validateDryRunModelToken(val string) string {
	if val == "" || len(val) > 128 {
		return "invalid_model"
	}
	if hasDryRunSecretShape(val) {
		return "secret_token_forbidden"
	}
	if strings.Contains(val, "://") || strings.Contains(val, "..") || strings.ContainsRune(val, '\\') ||
		strings.Contains(val, "//") || strings.HasPrefix(val, "/") || strings.HasSuffix(val, "/") ||
		strings.Count(val, "/") > 1 {
		return "url_or_path_forbidden"
	}
	if len(val) >= 2 && ((val[0] >= 'a' && val[0] <= 'z') || (val[0] >= 'A' && val[0] <= 'Z')) && val[1] == ':' {
		return "url_or_path_forbidden"
	}
	for i := 0; i < len(val); i++ {
		c := val[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == ':' || c == '*' || c == '+' || c == '/' {
			continue
		}
		return "invalid_model"
	}
	return ""
}

func scanDryRunRawSafety(field, s string, baseOffset int) *DryRunValidationError {
	if !utf8.ValidString(s) {
		return &DryRunValidationError{Field: field, Reason: "invalid_utf8", Offset: baseOffset}
	}
	for idx, r := range s {
		if isDryRunControlRune(r) {
			return &DryRunValidationError{Field: field, Reason: "control_character", Offset: baseOffset + idx}
		}
		if isDryRunMetachar(r) {
			return &DryRunValidationError{Field: field, Reason: "forbidden_metacharacter", Offset: baseOffset + idx}
		}
		if r == '\\' {
			return &DryRunValidationError{Field: field, Reason: "url_or_path_forbidden", Offset: baseOffset + idx}
		}
	}
	if idx := findDryRunSecretMarker(s); idx >= 0 {
		return &DryRunValidationError{Field: field, Reason: "secret_token_forbidden", Offset: baseOffset + idx}
	}
	for _, marker := range []string{"://", "..", "//"} {
		if idx := strings.Index(s, marker); idx >= 0 {
			return &DryRunValidationError{Field: field, Reason: "url_or_path_forbidden", Offset: baseOffset + idx}
		}
	}
	return nil
}

// ParseDryRunQuery validates and parses a single-line route dry-run expression:
// `client=<id> model=<glob_or_name> protocol=<proto> at=<RFC3339>`.
// Only keys `client`, `model`, `protocol`, and `at` (at most once each) are permitted.
func ParseDryRunQuery(raw string) (DryRunSpec, error) {
	if len(raw) > 512 {
		return DryRunSpec{}, &DryRunValidationError{Field: "query", Reason: "query_too_long", Offset: 512}
	}
	if err := scanDryRunRawSafety("query", raw, 0); err != nil {
		return DryRunSpec{}, err
	}
	if strings.TrimSpace(raw) == "" {
		return DryRunSpec{}, &DryRunValidationError{Field: "query", Reason: "empty_query", Offset: 0}
	}

	var out DryRunSpec
	out.Query = raw
	seen := make(map[string]bool, 4)

	i := 0
	for i < len(raw) {
		for i < len(raw) && raw[i] == ' ' {
			i++
		}
		if i >= len(raw) {
			break
		}
		tokStart := i
		for i < len(raw) && raw[i] != ' ' {
			i++
		}
		tok := raw[tokStart:i]
		eq := strings.IndexByte(tok, '=')
		if eq <= 0 || eq == len(tok)-1 {
			field := "query"
			if eq > 0 {
				field = tok[:eq]
			}
			return DryRunSpec{}, &DryRunValidationError{Field: field, Reason: "malformed_token", Offset: tokStart}
		}
		key := tok[:eq]
		val := tok[eq+1:]
		valOffset := tokStart + eq + 1
		if strings.IndexByte(val, '=') >= 0 {
			return DryRunSpec{}, &DryRunValidationError{Field: key, Reason: "malformed_token", Offset: valOffset}
		}

		switch key {
		case "client", "model", "protocol", "at":
		default:
			return DryRunSpec{}, &DryRunValidationError{Field: key, Reason: "unknown_key", Offset: tokStart}
		}

		if seen[key] {
			return DryRunSpec{}, &DryRunValidationError{Field: key, Reason: "duplicate_key", Offset: tokStart}
		}
		seen[key] = true

		switch key {
		case "client":
			if reason := validateDryRunClientToken(val); reason != "" {
				return DryRunSpec{}, &DryRunValidationError{Field: "client", Reason: reason, Offset: valOffset}
			}
			out.Client = val
		case "model":
			if reason := validateDryRunModelToken(val); reason != "" {
				return DryRunSpec{}, &DryRunValidationError{Field: "model", Reason: reason, Offset: valOffset}
			}
			out.Model = val
		case "protocol":
			normProto, ok := normalizeDryRunProtocol(val)
			if !ok {
				return DryRunSpec{}, &DryRunValidationError{Field: "protocol", Reason: "invalid_protocol", Offset: valOffset}
			}
			out.Protocol = string(normProto)
		case "at":
			if _, err := time.Parse(time.RFC3339Nano, val); err != nil {
				return DryRunSpec{}, &DryRunValidationError{Field: "at", Reason: "invalid_rfc3339", Offset: valOffset}
			}
			out.At = val
		}
	}

	return out, nil
}

type normalizedDryRunInput struct {
	client    string
	model     string
	protocol  ports.WireProtocol
	at        time.Time
	atRFC3339 string
	query     string
}

func normalizeDryRunInput(req DryRunSpec, nowUTC time.Time) (normalizedDryRunInput, error) {
	var parsed DryRunSpec
	if req.Query != "" {
		var err error
		parsed, err = ParseDryRunQuery(req.Query)
		if err != nil {
			return normalizedDryRunInput{}, err
		}
	}

	mergeField := func(field, fromQuery, fromStruct string) (string, error) {
		if fromStruct == "" {
			return fromQuery, nil
		}
		if len(fromStruct) > 256 {
			return "", &DryRunValidationError{Field: field, Reason: "value_too_long", Offset: 0}
		}
		if err := scanDryRunRawSafety(field, fromStruct, 0); err != nil {
			return "", err
		}
		if strings.TrimSpace(fromStruct) != fromStruct || strings.ContainsRune(fromStruct, ' ') {
			return "", &DryRunValidationError{Field: field, Reason: "whitespace_not_allowed", Offset: 0}
		}
		if fromQuery != "" && fromQuery != fromStruct {
			if field == "protocol" {
				if p1, ok1 := normalizeDryRunProtocol(fromQuery); ok1 {
					if p2, ok2 := normalizeDryRunProtocol(fromStruct); ok2 && p1 == p2 {
						return string(p1), nil
					}
				}
			}
			return "", &DryRunValidationError{Field: field, Reason: "conflicting_field", Offset: 0}
		}
		return fromStruct, nil
	}

	client, err := mergeField("client", parsed.Client, req.Client)
	if err != nil {
		return normalizedDryRunInput{}, err
	}
	if client != "" {
		if reason := validateDryRunClientToken(client); reason != "" {
			return normalizedDryRunInput{}, &DryRunValidationError{Field: "client", Reason: reason, Offset: 0}
		}
	}

	model, err := mergeField("model", parsed.Model, req.Model)
	if err != nil {
		return normalizedDryRunInput{}, err
	}
	if model == "" {
		return normalizedDryRunInput{}, &DryRunValidationError{Field: "model", Reason: "missing_model", Offset: 0}
	}
	if reason := validateDryRunModelToken(model); reason != "" {
		return normalizedDryRunInput{}, &DryRunValidationError{Field: "model", Reason: reason, Offset: 0}
	}

	protoRaw, err := mergeField("protocol", parsed.Protocol, req.Protocol)
	if err != nil {
		return normalizedDryRunInput{}, err
	}
	proto := ports.ProtocolOpenAIChat
	if protoRaw != "" {
		var ok bool
		proto, ok = normalizeDryRunProtocol(protoRaw)
		if !ok {
			return normalizedDryRunInput{}, &DryRunValidationError{Field: "protocol", Reason: "invalid_protocol", Offset: 0}
		}
	}

	atRaw, err := mergeField("at", parsed.At, req.At)
	if err != nil {
		return normalizedDryRunInput{}, err
	}
	evalTime := nowUTC.UTC()
	atStr := evalTime.Format(time.RFC3339)
	if atRaw != "" {
		parsedTime, tErr := time.Parse(time.RFC3339Nano, atRaw)
		if tErr != nil {
			return normalizedDryRunInput{}, &DryRunValidationError{Field: "at", Reason: "invalid_rfc3339", Offset: 0}
		}
		evalTime = parsedTime.UTC()
		atStr = atRaw
	}

	effectiveClient := client
	if effectiveClient == "" {
		effectiveClient = "studio-internal"
	}

	normQuery := fmt.Sprintf("client=%s model=%s protocol=%s at=%s", effectiveClient, model, string(proto), atStr)
	return normalizedDryRunInput{
		client:    effectiveClient,
		model:     model,
		protocol:  proto,
		at:        evalTime,
		atRFC3339: atStr,
		query:     normQuery,
	}, nil
}

func matchHomologousGlob(pattern, value string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	if strings.HasSuffix(pattern, "*") && !strings.ContainsAny(strings.TrimSuffix(pattern, "*"), "*?[") {
		prefix := strings.TrimSuffix(pattern, "*")
		return strings.HasPrefix(value, prefix)
	}
	if ok, err := path.Match(pattern, value); err == nil {
		return ok
	}
	return pattern == value
}

func virtualKeyAllowsModel(allowed []string, requestedModel string) bool {
	if len(allowed) == 0 {
		return true
	}
	if slices.Contains(allowed, requestedModel) {
		return true
	}
	for _, pat := range allowed {
		if matchHomologousGlob(pat, requestedModel) {
			return true
		}
	}
	return false
}

func parseFallbackTarget(raw string, defaultNodeID, defaultModel string) (nodeID, provider, model string) {
	nodeID = defaultNodeID
	model = defaultModel
	s := strings.TrimSpace(raw)
	if s == "" {
		return
	}
	if left, right, hasColon := strings.Cut(s, ":"); hasColon && left != "" && right != "" {
		nodeID = left
		s = right
	}
	if p, m, hasSlash := strings.Cut(s, "/"); hasSlash && p != "" && m != "" {
		provider = p
		model = m
	} else {
		model = s
	}
	return
}

// EvaluateRouteDryRun evaluates a DryRunSpec strictly read-only (0 DB writes, 0
// outbound HTTP calls) using the exact rule priority order (`priority ASC, rule_id ASC`),
// scope/protocol/model glob matching, VirtualKey AllowedModels + Tier 0/1 SpilloverPolicy,
// and fallback waterfall logic of local `:8317` Relay Edge.
func (w *GatewayWorkspace) EvaluateRouteDryRun(ctx context.Context, req DryRunSpec) (DryRunEvaluationDTO, error) {
	if w == nil || w.chatStore == nil {
		return DryRunEvaluationDTO{}, ErrGatewayUnavailable
	}
	in, err := normalizeDryRunInput(req, time.Now().UTC())
	if err != nil {
		return DryRunEvaluationDTO{}, err
	}

	vks, err := w.chatStore.ListControlVirtualKeys(ctx)
	if err != nil {
		return DryRunEvaluationDTO{}, err
	}
	rules, err := w.chatStore.ListControlRoutingRules(ctx)
	if err != nil {
		return DryRunEvaluationDTO{}, err
	}
	nodes, err := w.chatStore.ListControlNodes(ctx)
	if err != nil {
		return DryRunEvaluationDTO{}, err
	}
	nodesByID := make(map[string]storage.ControlNode, len(nodes))
	for _, n := range nodes {
		nodesByID[n.NodeID] = n
	}

	// Enforce identical rule sort invariant: priority ASC, rule_id ASC.
	slices.SortFunc(rules, func(a, b storage.ControlRoutingRule) int {
		if c := cmp.Compare(a.Priority, b.Priority); c != 0 {
			return c
		}
		return cmp.Compare(a.RuleID, b.RuleID)
	})

	// Resolve client -> ControlVirtualKey & effective scope.
	var (
		resolvedVK storage.ControlVirtualKey
		hasVK      bool
		scope      = "default"
	)
	if in.client == "studio-internal" || in.client == "studio" {
		resolvedVK = storage.ControlVirtualKey{
			VirtualKeyID:    "studio-internal",
			Name:            "Built-in Studio",
			Scope:           "*",
			PrimaryTier:     string(ports.BillingTier0Subscription),
			SpilloverPolicy: string(ports.SpilloverFailClosed),
			Enabled:         true,
		}
		hasVK = true
		scope = "default"
	} else {
		for _, cand := range vks {
			if cand.VirtualKeyID == in.client {
				resolvedVK = cand
				hasVK = true
				break
			}
		}
		if !hasVK {
			for _, cand := range vks {
				if cand.Name == in.client {
					resolvedVK = cand
					hasVK = true
					break
				}
			}
		}
		if !hasVK {
			for _, cand := range vks {
				if cand.Enabled && cand.Scope == in.client {
					resolvedVK = cand
					hasVK = true
					break
				}
			}
		}
		if hasVK {
			if resolvedVK.Scope != "" && resolvedVK.Scope != "*" {
				scope = resolvedVK.Scope
			}
		} else {
			scope = in.client
		}
	}

	out := DryRunEvaluationDTO{
		Allowed:            true,
		NormalizedQuery:    in.query,
		Client:             in.client,
		EffectiveScope:     scope,
		RequestedModel:     in.model,
		EffectiveProtocol:  string(in.protocol),
		EvaluatedAt:        in.atRFC3339,
		TargetNodeID:       "local",
		TargetModel:        in.model,
		PrimaryTier:        string(ports.BillingTier0Subscription),
		EffectiveTier:      string(ports.BillingTier0Subscription),
		SpilloverPolicy:    string(ports.SpilloverFailClosed),
		SpilloverDecision:  "primary_tier0_admitted",
		CandidateWaterfall: []DryRunWaterfallStepDTO{},
	}

	if hasVK {
		out.ResolvedVirtualKeyID = resolvedVK.VirtualKeyID
		if resolvedVK.PrimaryTier != "" {
			out.PrimaryTier = resolvedVK.PrimaryTier
			out.EffectiveTier = resolvedVK.PrimaryTier
		}
		if resolvedVK.SpilloverPolicy != "" {
			out.SpilloverPolicy = resolvedVK.SpilloverPolicy
		}
	}

	if !hasVK && strings.HasPrefix(in.client, "vk-") {
		out.Allowed = false
		out.BlockedReason = "virtual_key_not_found"
		out.SpilloverDecision = "blocked_auth"
		return out, nil
	}
	if hasVK && !resolvedVK.Enabled {
		out.Allowed = false
		out.BlockedReason = "virtual_key_disabled"
		out.SpilloverDecision = "blocked_auth"
		return out, nil
	}
	if hasVK && !virtualKeyAllowsModel(resolvedVK.AllowedModels, in.model) {
		out.Allowed = false
		out.BlockedReason = "model_not_allowed"
		out.SpilloverDecision = "blocked_model_acl"
		return out, nil
	}

	var matchedRule *storage.ControlRoutingRule
	stepIdx := 0
	for i := range rules {
		rule := rules[i]
		targetNode := rule.TargetNodeID
		if targetNode == "" {
			targetNode = "local"
		}
		targetModel := rule.TargetModel
		if targetModel == "" {
			targetModel = in.model
		}
		step := DryRunWaterfallStepDTO{
			StepIndex:       stepIdx,
			StepKind:        "rule",
			RuleID:          rule.RuleID,
			RuleName:        rule.Name,
			Priority:        rule.Priority,
			TargetNodeID:    targetNode,
			TargetProvider:  rule.TargetProvider,
			TargetModel:     targetModel,
			BillingTier:     rule.BillingTier,
			SpilloverPolicy: rule.SpilloverPolicy,
		}
		stepIdx++

		if !rule.Enabled {
			step.Outcome = "skipped_disabled"
			step.Reason = "rule_disabled"
			out.CandidateWaterfall = append(out.CandidateWaterfall, step)
			continue
		}
		if rule.MatchScope != "" && rule.MatchScope != "*" && rule.MatchScope != scope {
			step.Outcome = "skipped_scope"
			step.Reason = "scope_mismatch"
			out.CandidateWaterfall = append(out.CandidateWaterfall, step)
			continue
		}
		if rule.MatchProtocol != "" && rule.MatchProtocol != "*" {
			ruleProto, ok := normalizeDryRunProtocol(rule.MatchProtocol)
			if !ok {
				ruleProto = ports.WireProtocol(rule.MatchProtocol)
			}
			if ruleProto != in.protocol {
				step.Outcome = "skipped_protocol"
				step.Reason = "protocol_mismatch"
				out.CandidateWaterfall = append(out.CandidateWaterfall, step)
				continue
			}
		}
		if !matchHomologousGlob(rule.MatchModelGlob, in.model) {
			step.Outcome = "skipped_model"
			step.Reason = "model_mismatch"
			out.CandidateWaterfall = append(out.CandidateWaterfall, step)
			continue
		}

		if matchedRule == nil {
			matchedCp := rule
			matchedRule = &matchedCp
			dto := toRoutingRuleDTO(rule)
			out.MatchedRule = &dto
			out.TargetNodeID = targetNode
			out.TargetProvider = rule.TargetProvider
			out.TargetModel = targetModel

			step.Matched = true
			step.Selected = true
			step.Outcome = "selected_primary"
			if n, exists := nodesByID[targetNode]; exists && !n.Enabled {
				step.Reason = "target_node_disabled"
			}
			out.CandidateWaterfall = append(out.CandidateWaterfall, step)

			for _, fb := range rule.FallbackChain {
				fbNode, fbProv, fbModel := parseFallbackTarget(fb, targetNode, targetModel)
				out.CandidateWaterfall = append(out.CandidateWaterfall, DryRunWaterfallStepDTO{
					StepIndex:       stepIdx,
					StepKind:        "fallback",
					RuleID:          rule.RuleID,
					RuleName:        rule.Name,
					Priority:        rule.Priority,
					TargetNodeID:    fbNode,
					TargetProvider:  fbProv,
					TargetModel:     fbModel,
					BillingTier:     rule.BillingTier,
					SpilloverPolicy: rule.SpilloverPolicy,
					Matched:         true,
					Selected:        false,
					Outcome:         "standby_fallback",
				})
				stepIdx++
			}
		} else {
			step.Matched = true
			step.Selected = false
			step.Outcome = "shadowed_by_higher_priority"
			step.Reason = "lower_priority"
			out.CandidateWaterfall = append(out.CandidateWaterfall, step)
		}
	}

	if matchedRule == nil {
		out.CandidateWaterfall = append(out.CandidateWaterfall, DryRunWaterfallStepDTO{
			StepIndex:       stepIdx,
			StepKind:        "default_passthrough",
			TargetNodeID:    "local",
			TargetModel:     in.model,
			BillingTier:     out.PrimaryTier,
			SpilloverPolicy: out.SpilloverPolicy,
			Matched:         true,
			Selected:        true,
			Outcome:         "selected_passthrough",
		})
	} else if !hasVK {
		if matchedRule.BillingTier != "" {
			out.PrimaryTier = matchedRule.BillingTier
			out.EffectiveTier = matchedRule.BillingTier
		}
		if matchedRule.SpilloverPolicy != "" {
			out.SpilloverPolicy = matchedRule.SpilloverPolicy
		}
	}

	if n, exists := nodesByID[out.TargetNodeID]; exists && !n.Enabled {
		out.Allowed = false
		out.BlockedReason = "target_node_disabled"
		out.SpilloverDecision = "blocked_target_node"
		return out, nil
	}

	// Homologous Tier 0 / Tier 1 & FAIL_CLOSED vs ALLOW Spillover evaluation
	// using a strictly read-only in-memory BudgetLedger snapshot (0 mutations).
	var (
		ledgerSnap budget.KeySnapshot
		hasLedger  bool
	)
	if hasVK && w.edge != nil && w.edge.BudgetLedger() != nil {
		ledgerSnap, hasLedger = w.edge.BudgetLedger().Snapshot(resolvedVK.VirtualKeyID)
	}
	estimateMicros := edge.DefaultReserveEstimateMicros

	// Fail-closed ledger corruption gate identical to edge/server.go:697.
	if w.telemetryStore != nil && w.telemetryStore.LedgerCorruptOrMissing() {
		if out.PrimaryTier == string(ports.BillingTier1Metered) || (hasVK && resolvedVK.BudgetLimitMicros > 0) {
			out.Allowed = false
			out.BlockedReason = "ledger_unavailable"
			out.SpilloverDecision = "blocked_ledger_unavailable"
			return out, nil
		}
	}

	ruleRequiresTier1 := matchedRule != nil && matchedRule.BillingTier == string(ports.BillingTier1Metered)
	tier0Exhausted := hasLedger && ledgerSnap.Tier0RemainingUnits < 1

	switch ports.BillingTier(out.PrimaryTier) {
	case ports.BillingTier1Metered:
		out.EffectiveTier = string(ports.BillingTier1Metered)
		tier1Available := (!hasVK || resolvedVK.BudgetLimitMicros > 0) && (!hasLedger || ledgerSnap.Tier1RemainingMicros >= estimateMicros)
		if !tier1Available {
			out.Allowed = false
			out.BlockedReason = "budget_exceeded"
			out.SpilloverDecision = "blocked_tier1_budget_exceeded"
			return out, nil
		}
		out.SpilloverDecision = "primary_tier1_admitted"

	default: // BillingTier0Subscription
		if !tier0Exhausted && !ruleRequiresTier1 {
			out.EffectiveTier = string(ports.BillingTier0Subscription)
			if out.SpilloverPolicy == string(ports.SpilloverAllow) {
				out.SpilloverDecision = "primary_tier0_admitted_spillover_allow"
			} else {
				out.SpilloverDecision = "primary_tier0_admitted_fail_closed"
			}
			return out, nil
		}

		// Tier 0 is exhausted or the matched rule targets a Tier 1 metered pool:
		// enforce the FAIL_CLOSED vs ALLOW firewall identically to budget.Ledger.Reserve.
		if out.SpilloverPolicy != string(ports.SpilloverAllow) {
			out.Allowed = false
			out.EffectiveTier = string(ports.BillingTier0Subscription)
			out.BlockedReason = "tier_spillover_fail_closed"
			out.SpilloverDecision = "blocked_fail_closed"
			return out, nil
		}

		tier1Configured := !hasVK || resolvedVK.BudgetLimitMicros >= estimateMicros
		tier1HasBalance := !hasLedger || (ledgerSnap.Tier1LimitMicros > 0 && ledgerSnap.Tier1RemainingMicros >= estimateMicros)
		if !tier1Configured || !tier1HasBalance {
			out.Allowed = false
			out.EffectiveTier = string(ports.BillingTier1Metered)
			out.BlockedReason = "budget_exceeded"
			out.SpilloverDecision = "blocked_tier1_budget_exceeded"
			return out, nil
		}

		out.Allowed = true
		out.EffectiveTier = string(ports.BillingTier1Metered)
		out.SpilloverTriggered = true
		out.SpilloverDecision = "spilled_over_to_tier1"
	}

	return out, nil
}
