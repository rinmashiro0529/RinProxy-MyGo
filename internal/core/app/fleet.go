package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/transport"
)

const (
	errFleetNodeNotFound = adminError("node_not_found")
	errFleetNodeDisabled = adminError("node_disabled")
)

// FleetNodeLease captures the resolved session and transport credentials for a
// managed control-plane node without coupling FleetWorkspace to connection internals.
type FleetNodeLease struct {
	NodeID       string
	Epoch        string
	Server       domain.CPAServer
	Key          domain.ManagementKey
	Coord        *transport.ManagementCoordinator
	HTTP         ports.HTTPDoer
	Lifetime     context.Context
	LocalManaged bool
	ReadOnlyLock bool
}

// FleetNodeResolver resolves a logical nodeID into an active FleetNodeLease.
// Orchestrator can bind NodeRegistry in cmd/app/main.go in 3 lines via FleetNodeResolverFunc.
type FleetNodeResolver interface {
	ResolveAdminNode(ctx context.Context, nodeID string) (FleetNodeLease, error)
}

type FleetNodeResolverFunc func(ctx context.Context, nodeID string) (FleetNodeLease, error)

func (f FleetNodeResolverFunc) ResolveAdminNode(ctx context.Context, nodeID string) (FleetNodeLease, error) {
	return f(ctx, nodeID)
}

type FleetNodeDTO struct {
	NodeID              string   `json:"nodeId"`
	Name                string   `json:"name"`
	Kind                string   `json:"kind"`
	BaseURL             string   `json:"baseUrl"`
	TrustZone           string   `json:"trustZone"`
	MetadataOnly        bool     `json:"metadataOnly"`
	HasManagementSecret bool     `json:"hasManagementSecret"`
	HasInferenceSecret  bool     `json:"hasInferenceSecret"`
	KnownIPs            []string `json:"knownIps"`
	ServerVersion       string   `json:"serverVersion"`
	Enabled             bool     `json:"enabled"`
	ReadOnlyLock        bool     `json:"readOnlyLock"`
	SortOrder           int64    `json:"sortOrder"`
	CreatedAt           int64    `json:"createdAt"`
	UpdatedAt           int64    `json:"updatedAt"`
}

func toFleetNodeDTO(n storage.ControlNode) FleetNodeDTO {
	ips := slices.Clone(n.KnownIPs)
	if ips == nil {
		ips = []string{}
	}
	trustZone := string(domain.TrustZoneRemoteTLS)
	localManaged := n.Kind == "local"
	if srv, err := domain.NewCPAServer(n.BaseURL); err == nil {
		if tz := srv.TrustZone(); tz != "" {
			trustZone = string(tz)
		}
		if srv.TrustZone() == domain.TrustZoneLoopback {
			localManaged = true
		}
	}
	return FleetNodeDTO{
		NodeID:              n.NodeID,
		Name:                n.Name,
		Kind:                n.Kind,
		BaseURL:             n.BaseURL,
		TrustZone:           trustZone,
		MetadataOnly:        !localManaged,
		HasManagementSecret: strings.TrimSpace(n.ManagementSecretRef) != "",
		HasInferenceSecret:  strings.TrimSpace(n.InferenceSecretRef) != "",
		KnownIPs:            ips,
		ServerVersion:       n.ServerVersion,
		Enabled:             n.Enabled,
		ReadOnlyLock:        n.ReadOnlyLock,
		SortOrder:           n.SortOrder,
		CreatedAt:           n.CreatedAt,
		UpdatedAt:           n.UpdatedAt,
	}
}

// FleetWorkspace coordinates multi-node control-plane projections, ChangePlan
// ledger inspection, and Patch-by-Ref L3 cross-node encrypted credential distribution.
type FleetWorkspace struct {
	mu           sync.Mutex
	controlStore *storage.ChatStore
	vault        ports.SecretStore
	confirm      ports.NativeConfirmInput
	resolver     FleetNodeResolver
	httpDoer     ports.HTTPDoer
	coords       map[string]*transport.ManagementCoordinator
}

func NewFleetWorkspace(
	controlStore *storage.ChatStore,
	vault ports.SecretStore,
	confirm ports.NativeConfirmInput,
	resolver FleetNodeResolver,
) *FleetWorkspace {
	return &FleetWorkspace{
		controlStore: controlStore,
		vault:        vault,
		confirm:      confirm,
		resolver:     resolver,
		coords:       make(map[string]*transport.ManagementCoordinator),
	}
}

func (w *FleetWorkspace) SetNodeResolver(resolver FleetNodeResolver) {
	w.mu.Lock()
	w.resolver = resolver
	w.mu.Unlock()
}

func (w *FleetWorkspace) SetHTTPDoer(h ports.HTTPDoer) {
	w.mu.Lock()
	w.httpDoer = h
	w.mu.Unlock()
}

func (w *FleetWorkspace) ListNodes(ctx context.Context) ([]FleetNodeDTO, error) {
	w.mu.Lock()
	store := w.controlStore
	w.mu.Unlock()
	if store == nil {
		return []FleetNodeDTO{}, nil
	}
	rows, err := store.ListControlNodes(ctx)
	if err != nil {
		return nil, safeAdminError(err)
	}
	out := make([]FleetNodeDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toFleetNodeDTO(r))
	}
	return out, nil
}

func (w *FleetWorkspace) ListDesiredChanges(ctx context.Context, nodeID string) ([]DesiredChangeDTO, error) {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID != "" && !safeConfirmText(nodeID, 255) {
		return nil, ErrInvalidCPAAdminArgument
	}
	w.mu.Lock()
	store := w.controlStore
	w.mu.Unlock()
	if store == nil {
		return []DesiredChangeDTO{}, nil
	}
	rows, err := store.ListControlDesiredChanges(ctx, nodeID)
	if err != nil {
		return nil, safeAdminError(err)
	}
	out := make([]DesiredChangeDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toDesiredChangeDTO(r))
	}
	return out, nil
}

func (w *FleetWorkspace) coordinatorForLocked(nodeID string) *transport.ManagementCoordinator {
	if c, ok := w.coords[nodeID]; ok && c != nil {
		return c
	}
	c := transport.NewManagementCoordinator(ports.SystemClock{})
	w.coords[nodeID] = c
	return c
}

func (w *FleetWorkspace) resolveNode(ctx context.Context, nodeID string) (FleetNodeLease, error) {
	nodeID = strings.TrimSpace(nodeID)
	if !safeConfirmText(nodeID, 255) {
		return FleetNodeLease{}, ErrInvalidCPAAdminArgument
	}

	w.mu.Lock()
	resolver := w.resolver
	store := w.controlStore
	vault := w.vault
	httpDoer := w.httpDoer
	w.mu.Unlock()

	if resolver != nil {
		lease, err := resolver.ResolveAdminNode(ctx, nodeID)
		if err != nil {
			var ae adminError
			if errors.As(err, &ae) {
				return FleetNodeLease{}, ae
			}
			return FleetNodeLease{}, safeAdminError(err)
		}
		if lease.NodeID == "" {
			lease.NodeID = nodeID
		}
		if lease.Lifetime == nil {
			lease.Lifetime = ctx
		}
		if lease.Coord == nil {
			w.mu.Lock()
			lease.Coord = w.coordinatorForLocked(lease.NodeID)
			w.mu.Unlock()
		}
		return lease, nil
	}

	if store == nil || vault == nil || httpDoer == nil {
		return FleetNodeLease{}, adminError("not_connected")
	}
	node, err := store.GetControlNode(ctx, nodeID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return FleetNodeLease{}, errFleetNodeNotFound
		}
		return FleetNodeLease{}, safeAdminError(err)
	}
	if !node.Enabled {
		return FleetNodeLease{}, errFleetNodeDisabled
	}
	srv, err := domain.NewCPAServer(node.BaseURL)
	if err != nil {
		return FleetNodeLease{}, safeAdminError(err)
	}

	var mgmtBytes []byte
	ref := strings.TrimSpace(node.ManagementSecretRef)
	if ref != "" {
		ns := ports.NodeSecret
		key := ref
		if prefix, tail, ok := strings.Cut(ref, ":"); ok && (prefix == string(ports.NodeSecret) || prefix == string(ports.Management)) && tail != "" {
			ns = ports.Namespace(prefix)
			key = tail
		}
		mgmtBytes, err = vault.Get(ns, key)
	}
	if len(mgmtBytes) == 0 {
		if b, e := vault.Get(ports.NodeSecret, "mgmt:"+node.NodeID); e == nil && len(b) > 0 {
			mgmtBytes, err = b, nil
		} else if b, e := vault.Get(ports.Management, srv.Identifier()); e == nil && len(b) > 0 {
			mgmtBytes, err = b, nil
		}
	}
	defer clear(mgmtBytes)
	if err != nil || len(mgmtBytes) == 0 {
		return FleetNodeLease{}, errAdminSecretNotFound
	}
	mgmtKey, err := domain.NewManagementKey(string(mgmtBytes))
	clear(mgmtBytes)
	if err != nil {
		return FleetNodeLease{}, safeAdminError(err)
	}

	w.mu.Lock()
	coord := w.coordinatorForLocked(node.NodeID)
	w.mu.Unlock()

	epoch := strconv.FormatInt(node.UpdatedAt, 10)
	if epoch == "0" {
		epoch = "1"
	}
	localManaged := node.Kind == "local" || srv.TrustZone() == domain.TrustZoneLoopback
	return FleetNodeLease{
		NodeID:       node.NodeID,
		Epoch:        epoch,
		Server:       srv,
		Key:          mgmtKey,
		Coord:        coord,
		HTTP:         httpDoer,
		Lifetime:     ctx,
		LocalManaged: localManaged,
		ReadOnlyLock: node.ReadOnlyLock,
	}, nil
}

func expectedFleetDistributePlan(lease FleetNodeLease, req DistributeCredentialRefRequest) (ports.ConfirmPlan, error) {
	if strings.TrimSpace(req.TargetNodeID) == "" || !validDistributeCredentialRef(req) {
		return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
	}
	for _, sel := range []string{req.SourceRef, req.CredentialName, req.AuthIndex, req.Provider} {
		if sel == "" {
			continue
		}
		if cand, err := domain.NewManagementKey(sel); err == nil && cand == lease.Key {
			return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
		}
	}
	canonical := req
	canonical.TargetNodeID = lease.NodeID
	canonical.ConfirmHandleID = ""
	rawIntent, err := json.Marshal(canonical)
	if err != nil || len(rawIntent) > 256<<10 {
		return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
	}
	targetLabel := lease.Server.Identifier()
	if targetLabel == "" {
		targetLabel = lease.NodeID
	}
	digest := sha256.Sum256(append([]byte(lease.NodeID+":"+lease.Epoch+":"), rawIntent...))
	summary := fmt.Sprintf(
		"节点 %q：从保险箱 %s/%q 加密分发凭据至 %q（成功后自动联动 routing/cooldown/reset）。 计划指纹：%x",
		lease.NodeID,
		canonical.SourceNamespace,
		canonical.SourceRef,
		canonical.CredentialName,
		digest,
	)
	return ports.ConfirmPlan{
		Action:      "跨节点加密凭据分发 (Patch-by-Ref)",
		Target:      targetLabel,
		Summary:     summary,
		RiskLevel:   "L3",
		TargetEpoch: lease.Epoch,
		BlastRadius: lease.NodeID,
	}, nil
}

func withinNodeLease(ctx context.Context, lifetime context.Context) (context.Context, func()) {
	if lifetime == nil {
		ctx, cancel := context.WithCancel(ctx)
		return ctx, cancel
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lifetime, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (w *FleetWorkspace) PromptConfirmDistribute(ctx context.Context, owner uintptr, req DistributeCredentialRefRequest) (ConfirmPromptResult, error) {
	if strings.TrimSpace(req.TargetNodeID) == "" {
		return ConfirmPromptResult{}, ErrInvalidCPAAdminArgument
	}
	lease, err := w.resolveNode(ctx, req.TargetNodeID)
	if err != nil {
		return ConfirmPromptResult{}, err
	}
	if lease.ReadOnlyLock {
		return ConfirmPromptResult{}, errAdminReadOnlyLocked
	}
	if lease.Lifetime != nil && lease.Lifetime.Err() != nil {
		return ConfirmPromptResult{}, errAdminSessionChanged
	}

	w.mu.Lock()
	confirm := w.confirm
	w.mu.Unlock()
	if owner == 0 || confirm == nil {
		return ConfirmPromptResult{}, errAdminNativeUnavailable
	}

	plan, err := expectedFleetDistributePlan(lease, req)
	if err != nil {
		return ConfirmPromptResult{}, err
	}
	promptCtx, done := withinNodeLease(ctx, lease.Lifetime)
	defer done()

	res, err := confirm.PromptConfirm(promptCtx, owner, plan)
	if lease.Lifetime != nil && lease.Lifetime.Err() != nil {
		return ConfirmPromptResult{}, errAdminSessionChanged
	}
	if err != nil || (!res.Cancelled && res.HandleID == "") {
		return ConfirmPromptResult{}, errAdminNativeUnavailable
	}
	if res.Cancelled || promptCtx.Err() != nil {
		return ConfirmPromptResult{Cancelled: true}, nil
	}
	return ConfirmPromptResult{
		HandleID: res.HandleID,
		PlanHash: plan.Hash(),
	}, nil
}

// DistributeCredentialByRef consumes a one-time L3 ConfirmHandle bound to owner
// and the exact target/ref digest, reads the credential directly inside Go from
// SecretStore (0 plaintext bytes ever cross WebView/JS), uploads to the target
// /v8/management/credentials node, and automatically resets routing cooldowns.
func (w *FleetWorkspace) DistributeCredentialByRef(ctx context.Context, owner uintptr, req DistributeCredentialRefRequest) (DistributeCredentialResult, error) {
	if strings.TrimSpace(req.TargetNodeID) == "" {
		return DistributeCredentialResult{}, ErrInvalidCPAAdminArgument
	}
	lease, err := w.resolveNode(ctx, req.TargetNodeID)
	if err != nil {
		return DistributeCredentialResult{}, err
	}
	if lease.ReadOnlyLock {
		return DistributeCredentialResult{}, errAdminReadOnlyLocked
	}
	if lease.Lifetime != nil && lease.Lifetime.Err() != nil {
		return DistributeCredentialResult{}, errAdminSessionChanged
	}

	plan, err := expectedFleetDistributePlan(lease, req)
	if err != nil {
		return DistributeCredentialResult{}, err
	}
	planHash := plan.Hash()

	w.mu.Lock()
	confirm := w.confirm
	vault := w.vault
	store := w.controlStore
	w.mu.Unlock()

	if owner == 0 || confirm == nil {
		return DistributeCredentialResult{}, errAdminNativeUnavailable
	}
	if req.ConfirmHandleID == "" || confirm.ConsumeConfirm(owner, planHash, req.ConfirmHandleID) != nil {
		return DistributeCredentialResult{}, errAdminConfirmHandle
	}

	payloadBuf, err := resolveVaultCredentialJSON(vault, req)
	if err != nil {
		return DistributeCredentialResult{}, err
	}
	defer clear(payloadBuf)

	changeID := newChangeID()
	payloadJSON := encodeRedactedPayload("distributeCredentialByRef", map[string]any{
		"targetNodeId":    lease.NodeID,
		"sourceNamespace": req.SourceNamespace,
		"sourceRef":       req.SourceRef,
		"credentialName":  req.CredentialName,
		"provider":        req.Provider,
		"authIndex":       req.AuthIndex,
	})
	targetControlNodeID := resolveDesiredChangeNodeID(ctx, store, lease.NodeID, lease.Server.Identifier())
	if store != nil {
		_ = store.UpsertControlDesiredChange(ctx, storage.ControlDesiredChange{
			ChangeID:          changeID,
			NodeID:            targetControlNodeID,
			PlanHash:          planHash,
			IntentKind:        "distributeCredentialByRef",
			PayloadJSON:       payloadJSON,
			Phase:             "planned",
			RuntimeEvidence:   string(cpaadmin.EvidenceUnverified),
			PersistedEvidence: string(cpaadmin.EvidenceUnverified),
		})
	}

	execCtx, done := withinNodeLease(ctx, lease.Lifetime)
	defer done()
	client := cpaadmin.NewClient(
		lease.Server,
		lease.Key,
		lease.HTTP,
		lease.Coord,
		lease.Lifetime,
		cpaadmin.WithLocalManaged(lease.LocalManaged),
	)
	out, callErr := client.DistributeCredential(execCtx, req.CredentialName, req.AuthIndex, payloadBuf)
	clear(payloadBuf)

	callErr = adminWriteError(callErr)
	status, code := out.Status, ""
	rEv := string(out.RuntimeEvidence)
	pEv := string(out.PersistedEvidence)
	if callErr != nil {
		status, code = "failed", callErr.Error()
		if rEv == "" {
			rEv = string(cpaadmin.EvidenceUnverified)
		}
		if pEv == "" {
			pEv = string(cpaadmin.EvidenceUnverified)
		}
	}
	if store != nil {
		_ = store.UpdateControlDesiredChangeEvidence(ctx, changeID, desiredChangePhase(status, callErr), rEv, pEv, code)
	}
	if callErr != nil {
		return DistributeCredentialResult{}, callErr
	}

	return DistributeCredentialResult{
		WriteOutcome:      toAppWriteOutcome(out.ChangePlanOutcome, changeID, planHash),
		TargetNodeID:      lease.NodeID,
		CredentialName:    out.CredentialName,
		ResolvedAuthIndex: out.ResolvedAuthIndex,
		CooldownReset:     out.CooldownReset,
	}, nil
}
