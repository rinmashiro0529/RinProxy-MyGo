package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/mcp"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

const (
	ErrMCPUnavailable           = adminError("mcp_unavailable")
	ErrMCPSubKeyNotFound        = adminError("mcp_subkey_not_found")
	ErrMCPNoWriteToolsAvailable = adminError("mcp_no_write_tools_available")
	ErrMCPGrantCancelled        = adminError("mcp_grant_cancelled")
)

type MCPToolDTO struct {
	ServerID     string              `json:"serverId"`
	Name         string              `json:"name"`
	UpstreamName string              `json:"upstreamName,omitempty"`
	Description  string              `json:"description"`
	Safety       ports.MCPToolSafety `json:"safety"`
}

type MCPServerDTO struct {
	ServerID        string                         `json:"serverId"`
	Name            string                         `json:"name"`
	Kind            ports.MCPServerKind            `json:"kind"`
	Enabled         bool                           `json:"enabled"`
	Connected       bool                           `json:"connected"`
	LastError       string                         `json:"lastError,omitempty"`
	Command         string                         `json:"command,omitempty"`
	Args            []string                       `json:"args"`
	WorkDir         string                         `json:"workDir,omitempty"`
	SecretEnvMap    map[string]string              `json:"secretEnvMap"`
	URL             string                         `json:"url,omitempty"`
	SecretHeaderMap map[string]string              `json:"secretHeaderMap"`
	ToolSafety      map[string]ports.MCPToolSafety `json:"toolSafety"`
	Tools           []MCPToolDTO                   `json:"tools"`
	CreatedAt       int64                          `json:"createdAt"`
	UpdatedAt       int64                          `json:"updatedAt"`
}

type UpsertStdioServerRequest struct {
	ServerID        string                         `json:"serverId"`
	Name            string                         `json:"name"`
	Enabled         bool                           `json:"enabled"`
	Command         string                         `json:"command"`
	Args            []string                       `json:"args"`
	WorkDir         string                         `json:"workDir,omitempty"`
	SecretEnvMap    map[string]string              `json:"secretEnvMap,omitempty"`
	ToolSafety      map[string]ports.MCPToolSafety `json:"toolSafety,omitempty"`
	ConfirmHandleID string                         `json:"confirmHandleId,omitempty"`
}

type UpsertHTTPServerRequest struct {
	ServerID        string                         `json:"serverId"`
	Name            string                         `json:"name"`
	Enabled         bool                           `json:"enabled"`
	URL             string                         `json:"url"`
	SecretHeaderMap map[string]string              `json:"secretHeaderMap,omitempty"`
	ToolSafety      map[string]ports.MCPToolSafety `json:"toolSafety,omitempty"`
}

type MCPPendingApprovalDTO struct {
	ApprovalID        string                         `json:"approvalId"`
	WinGen            uint64                         `json:"winGen"`
	ConversationID    string                         `json:"conversationId"`
	ServerID          string                         `json:"serverId"`
	ToolName          string                         `json:"toolName"`
	ArgumentsPreview  string                         `json:"argumentsPreview"`
	CanonicalArgsHash string                         `json:"canonicalArgsHash"`
	PolicyRev         uint64                         `json:"policyRev"`
	State             ports.MCPApprovalTerminalState `json:"state"`
	CreatedAtMs       int64                          `json:"createdAtMs"`
	ExpiresAtMs       int64                          `json:"expiresAtMs"`
}

type ResolveMCPApprovalRequest struct {
	ApprovalID        string                  `json:"approvalId"`
	Action            ports.MCPApprovalAction `json:"action"`
	ConversationID    string                  `json:"conversationId,omitempty"`
	CanonicalArgsHash string                  `json:"canonicalArgsHash,omitempty"`
}

type MCPLeaseDTO struct {
	LeaseID       string   `json:"leaseId"`
	SubjectKind   string   `json:"subjectKind"`
	SubjectID     string   `json:"subjectId"`
	AllowedTools  []string `json:"allowedTools"`
	PolicyRev     uint64   `json:"policyRev"`
	IssuedAtMs    int64    `json:"issuedAtMs"`
	ExpiresAtMs   int64    `json:"expiresAtMs"`
	MaxCalls      int64    `json:"maxCalls"`
	Remaining     int64    `json:"remainingCalls"`
	CallerPID     int      `json:"callerPid,omitempty"`
	CallerSummary string   `json:"callerSummary,omitempty"`
}

type MCPRevokeLeasesResult struct {
	PolicyRev    uint64 `json:"policyRev"`
	RevokedCount int    `json:"revokedCount"`
}

type GrantSubKeyLeaseRequest struct {
	SubKeyID      string   `json:"subKeyId"`
	TTLSeconds    int64    `json:"ttlSeconds,omitempty"`
	Tools         []string `json:"tools,omitempty"`
	MaxCalls      int64    `json:"maxCalls,omitempty"`
	CallerPID     int      `json:"callerPid,omitempty"`
	CallerSummary string   `json:"callerSummary,omitempty"`
}

// MCPWorkspace coordinates MCP server management (with L3 native confirmation for stdio),
// Vault[MCPAuth] secret intake, Studio 330s interactive approval feeds, and host-owned
// SubKey write capability leases.
type MCPWorkspace struct {
	mu      sync.Mutex
	hub     *mcp.Hub
	store   *storage.ChatStore
	vault   ports.SecretStore
	confirm ports.NativeConfirmInput
	secrets ports.NativeSecretInput
}

func NewMCPWorkspace(
	hub *mcp.Hub,
	store *storage.ChatStore,
	vault ports.SecretStore,
	confirm ports.NativeConfirmInput,
	secrets ports.NativeSecretInput,
) *MCPWorkspace {
	return &MCPWorkspace{
		hub:     hub,
		store:   store,
		vault:   vault,
		confirm: confirm,
		secrets: secrets,
	}
}

func (w *MCPWorkspace) Hub() *mcp.Hub {
	if w == nil {
		return nil
	}
	return w.hub
}

func toMCPServerDTO(st mcp.ServerRuntimeStatus) MCPServerDTO {
	cfg := st.Config
	args := slices.Clone(cfg.Args)
	if args == nil {
		args = []string{}
	}
	envMap := maps.Clone(cfg.SecretEnvMap)
	if envMap == nil {
		envMap = map[string]string{}
	}
	hdrMap := maps.Clone(cfg.SecretHeaderMap)
	if hdrMap == nil {
		hdrMap = map[string]string{}
	}
	safetyMap := maps.Clone(cfg.ToolSafety)
	if safetyMap == nil {
		safetyMap = map[string]ports.MCPToolSafety{}
	}
	tools := make([]MCPToolDTO, 0, len(st.Tools))
	for _, t := range st.Tools {
		tools = append(tools, MCPToolDTO{
			ServerID:     t.ServerID,
			Name:         t.Name,
			UpstreamName: t.UpstreamName,
			Description:  t.Description,
			Safety:       t.Safety,
		})
	}
	return MCPServerDTO{
		ServerID:        cfg.ServerID,
		Name:            cfg.Name,
		Kind:            cfg.Kind,
		Enabled:         cfg.Enabled,
		Connected:       st.Connected,
		LastError:       st.LastError,
		Command:         cfg.Command,
		Args:            args,
		WorkDir:         cfg.WorkDir,
		SecretEnvMap:    envMap,
		URL:             cfg.URL,
		SecretHeaderMap: hdrMap,
		ToolSafety:      safetyMap,
		Tools:           tools,
		CreatedAt:       cfg.CreatedAt,
		UpdatedAt:       cfg.UpdatedAt,
	}
}

func toMCPPendingApprovalDTO(p mcp.PendingApproval) MCPPendingApprovalDTO {
	return MCPPendingApprovalDTO{
		ApprovalID:        p.ApprovalID,
		WinGen:            p.WinGen,
		ConversationID:    p.ConversationID,
		ServerID:          p.ServerID,
		ToolName:          p.ToolName,
		ArgumentsPreview:  p.ArgumentsPreview,
		CanonicalArgsHash: p.CanonicalArgsHash,
		PolicyRev:         p.PolicyRev,
		State:             p.State,
		CreatedAtMs:       p.CreatedAtMs,
		ExpiresAtMs:       p.ExpiresAtMs,
	}
}

func toMCPLeaseDTO(l mcp.WriteLeaseSnapshot) MCPLeaseDTO {
	tools := slices.Clone(l.AllowedTools)
	if tools == nil {
		tools = []string{}
	}
	return MCPLeaseDTO{
		LeaseID:       l.LeaseID,
		SubjectKind:   l.SubjectKind,
		SubjectID:     l.SubjectID,
		AllowedTools:  tools,
		PolicyRev:     l.PolicyRev,
		IssuedAtMs:    l.IssuedAtMs,
		ExpiresAtMs:   l.ExpiresAtMs,
		MaxCalls:      l.MaxCalls,
		Remaining:     l.Remaining,
		CallerPID:     l.CallerPID,
		CallerSummary: l.CallerSummary,
	}
}

func (w *MCPWorkspace) ListServers(ctx context.Context) ([]MCPServerDTO, error) {
	if err := ctx.Err(); err != nil {
		return nil, safeAdminError(err)
	}
	if w == nil || w.hub == nil {
		return nil, ErrMCPUnavailable
	}
	raw := w.hub.ListServers()
	out := make([]MCPServerDTO, 0, len(raw))
	for _, s := range raw {
		out = append(out, toMCPServerDTO(s))
	}
	return out, nil
}

func stdioConfigFromRequest(req UpsertStdioServerRequest) (ports.MCPServerConfig, error) {
	cfg := ports.MCPServerConfig{
		ServerID:     strings.TrimSpace(req.ServerID),
		Name:         strings.TrimSpace(req.Name),
		Kind:         ports.MCPServerKindStdio,
		Enabled:      req.Enabled,
		Command:      strings.TrimSpace(req.Command),
		Args:         slices.Clone(req.Args),
		WorkDir:      strings.TrimSpace(req.WorkDir),
		SecretEnvMap: maps.Clone(req.SecretEnvMap),
		ToolSafety:   maps.Clone(req.ToolSafety),
	}
	if err := mcp.ValidateServerConfig(cfg); err != nil {
		return ports.MCPServerConfig{}, ErrInvalidCPAAdminArgument
	}
	if !safeConfirmText(cfg.Name, 128) || !safeConfirmText(cfg.Command, 512) {
		return ports.MCPServerConfig{}, ErrInvalidCPAAdminArgument
	}
	if cfg.WorkDir != "" && !safeConfirmText(cfg.WorkDir, 512) {
		return ports.MCPServerConfig{}, ErrInvalidCPAAdminArgument
	}
	for _, arg := range cfg.Args {
		if arg != "" && !safeConfirmText(arg, 1024) {
			return ports.MCPServerConfig{}, ErrInvalidCPAAdminArgument
		}
	}
	return cfg, nil
}

func formatSecretEnvRefs(m map[string]string) string {
	if len(m) == 0 {
		return "(无)"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+" -> mcp_auth/"+m[k])
	}
	return strings.Join(parts, ", ")
}

func expectedStdioServerPlan(existing *ports.MCPServerConfig, cfg ports.MCPServerConfig) (ports.ConfirmPlan, error) {
	canonical := cfg
	canonical.CreatedAt = 0
	canonical.UpdatedAt = 0
	rawIntent, err := json.Marshal(canonical)
	if err != nil || len(rawIntent) > 128<<10 {
		return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
	}
	digest := sha256.Sum256(rawIntent)

	actionTitle := "新增本地 stdio MCP 子进程服务"
	beforeCmd := ""
	beforeArgs := ""
	beforeDir := ""
	beforeEnv := "(无)"
	if existing != nil {
		actionTitle = "编辑本地 stdio MCP 子进程服务"
		beforeCmd = existing.Command
		beforeArgs = strings.Join(existing.Args, " ")
		beforeDir = existing.WorkDir
		beforeEnv = formatSecretEnvRefs(existing.SecretEnvMap)
	}
	afterArgs := strings.Join(cfg.Args, " ")
	afterEnv := formatSecretEnvRefs(cfg.SecretEnvMap)

	summary := fmt.Sprintf(
		"允许宿主通过受控进程树启动本地 stdio MCP 服务 %q (%s)。计划指纹：%x",
		cfg.Name,
		cfg.ServerID,
		digest,
	)
	return ports.ConfirmPlan{
		Action:      actionTitle,
		Target:      "mcp.stdio/" + cfg.ServerID,
		Summary:     summary,
		RiskLevel:   "L3",
		BlastRadius: "本机用户态子进程执行与 Vault[mcp_auth] 内存环境变量注入",
		PolicyScope: "mcp.stdio",
		DiffItems: []ports.ConfirmDiffItem{
			{Field: "command", Before: beforeCmd, After: cfg.Command},
			{Field: "args", Before: beforeArgs, After: afterArgs},
			{Field: "workDir", Before: beforeDir, After: cfg.WorkDir},
			{Field: "secretEnvRefs", Before: beforeEnv, After: afterEnv},
		},
	}, nil
}

func (w *MCPWorkspace) PromptConfirmStdioServer(ctx context.Context, owner uintptr, req UpsertStdioServerRequest) (ConfirmPromptResult, error) {
	if w == nil || w.hub == nil {
		return ConfirmPromptResult{}, ErrMCPUnavailable
	}
	if owner == 0 || w.confirm == nil {
		return ConfirmPromptResult{}, errAdminNativeUnavailable
	}
	cfg, err := stdioConfigFromRequest(req)
	if err != nil {
		return ConfirmPromptResult{}, err
	}
	var existingPtr *ports.MCPServerConfig
	if prev, ok := w.hub.GetServerConfig(cfg.ServerID); ok {
		existingPtr = &prev
	}
	plan, err := expectedStdioServerPlan(existingPtr, cfg)
	if err != nil {
		return ConfirmPromptResult{}, err
	}
	res, err := w.confirm.PromptConfirm(ctx, owner, plan)
	if err != nil || (!res.Cancelled && res.HandleID == "") {
		return ConfirmPromptResult{}, errAdminNativeUnavailable
	}
	if res.Cancelled || ctx.Err() != nil {
		return ConfirmPromptResult{Cancelled: true}, nil
	}
	return ConfirmPromptResult{
		HandleID: res.HandleID,
		PlanHash: plan.Hash(),
	}, nil
}

// UpsertStdioServer strictly requires consuming a one-time host native L3 ConfirmHandle
// bound to owner and the exact stdio command/args/env-ref plan digest.
func (w *MCPWorkspace) UpsertStdioServer(ctx context.Context, owner uintptr, req UpsertStdioServerRequest) (MCPServerDTO, error) {
	if w == nil || w.hub == nil {
		return MCPServerDTO{}, ErrMCPUnavailable
	}
	if owner == 0 || w.confirm == nil {
		return MCPServerDTO{}, errAdminNativeUnavailable
	}
	cfg, err := stdioConfigFromRequest(req)
	if err != nil {
		return MCPServerDTO{}, err
	}
	var existingPtr *ports.MCPServerConfig
	if prev, ok := w.hub.GetServerConfig(cfg.ServerID); ok {
		existingPtr = &prev
	}
	plan, err := expectedStdioServerPlan(existingPtr, cfg)
	if err != nil {
		return MCPServerDTO{}, err
	}
	if strings.TrimSpace(req.ConfirmHandleID) == "" || w.confirm.ConsumeConfirm(owner, plan.Hash(), req.ConfirmHandleID) != nil {
		return MCPServerDTO{}, errAdminConfirmHandle
	}
	st, err := w.hub.UpsertServer(ctx, cfg)
	if err != nil {
		return MCPServerDTO{}, err
	}
	return toMCPServerDTO(st), nil
}

func (w *MCPWorkspace) UpsertHTTPServer(ctx context.Context, req UpsertHTTPServerRequest) (MCPServerDTO, error) {
	if w == nil || w.hub == nil {
		return MCPServerDTO{}, ErrMCPUnavailable
	}
	serverID := strings.TrimSpace(req.ServerID)
	if serverID == "" {
		serverID = "http-" + strings.ToLower(rand.Text()[:10])
	}
	cfg := ports.MCPServerConfig{
		ServerID:        serverID,
		Name:            strings.TrimSpace(req.Name),
		Kind:            ports.MCPServerKindStreamableHTTP,
		Enabled:         req.Enabled,
		URL:             strings.TrimSpace(req.URL),
		SecretHeaderMap: maps.Clone(req.SecretHeaderMap),
		ToolSafety:      maps.Clone(req.ToolSafety),
	}
	if err := mcp.ValidateServerConfig(cfg); err != nil {
		return MCPServerDTO{}, ErrInvalidCPAAdminArgument
	}
	st, err := w.hub.UpsertServer(ctx, cfg)
	if err != nil {
		return MCPServerDTO{}, err
	}
	return toMCPServerDTO(st), nil
}

func (w *MCPWorkspace) DeleteServer(ctx context.Context, serverID string) error {
	if w == nil || w.hub == nil {
		return ErrMCPUnavailable
	}
	if err := w.hub.DeleteServer(ctx, serverID); err != nil {
		if errors.Is(err, ports.ErrMCPServerNotFound) {
			return err
		}
		return ErrInvalidCPAAdminArgument
	}
	return nil
}

func mcpSecretTarget(secretRef string) string {
	return "MCP Vault (" + secretRef + ")"
}

func (w *MCPWorkspace) PromptMCPSecret(ctx context.Context, owner uintptr, secretRef string) (ports.SecretInputResult, error) {
	secretRef = strings.TrimSpace(secretRef)
	if !mcp.SafeIdentifier(secretRef, 128) || mcp.ContainsSecretMaterial(secretRef) {
		return ports.SecretInputResult{}, ErrInvalidCPAAdminArgument
	}
	if owner == 0 || w == nil || w.secrets == nil {
		return ports.SecretInputResult{}, errAdminNativeUnavailable
	}
	res, err := w.secrets.Prompt(ctx, owner, mcpSecretTarget(secretRef))
	if err != nil {
		return ports.SecretInputResult{}, errAdminNativeUnavailable
	}
	return res, nil
}

func (w *MCPWorkspace) SaveMCPSecret(owner uintptr, secretRef, handleID string) error {
	secretRef = strings.TrimSpace(secretRef)
	if !mcp.SafeIdentifier(secretRef, 128) || mcp.ContainsSecretMaterial(secretRef) || strings.TrimSpace(handleID) == "" {
		return ErrInvalidCPAAdminArgument
	}
	if owner == 0 || w == nil || w.secrets == nil || w.vault == nil {
		return errAdminNativeUnavailable
	}
	raw, err := w.secrets.Consume(owner, mcpSecretTarget(secretRef), handleID)
	defer clear(raw)
	if err != nil {
		return errAdminSecretHandle
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ErrInvalidCPAAdminArgument
	}
	cleanBytes := []byte(trimmed)
	defer clear(cleanBytes)
	if err := w.vault.Put(ports.MCPAuth, secretRef, cleanBytes); err != nil {
		return errAdminSecretUnavailable
	}
	return nil
}

func (w *MCPWorkspace) DeleteMCPSecret(secretRef string) error {
	secretRef = strings.TrimSpace(secretRef)
	if !mcp.SafeIdentifier(secretRef, 128) {
		return ErrInvalidCPAAdminArgument
	}
	if w == nil || w.vault == nil {
		return errAdminSecretUnavailable
	}
	if err := w.vault.Delete(ports.MCPAuth, secretRef); err != nil && !errors.Is(err, ports.ErrNotFound) {
		return errAdminSecretUnavailable
	}
	return nil
}

func (w *MCPWorkspace) ListPendingApprovals() ([]MCPPendingApprovalDTO, error) {
	if w == nil || w.hub == nil {
		return nil, ErrMCPUnavailable
	}
	list := w.hub.Approvals().ListPending()
	out := make([]MCPPendingApprovalDTO, 0, len(list))
	for _, item := range list {
		out = append(out, toMCPPendingApprovalDTO(item))
	}
	return out, nil
}

func (w *MCPWorkspace) WatchPendingApprovals() ([]MCPPendingApprovalDTO, <-chan struct{}, error) {
	if w == nil || w.hub == nil {
		return nil, nil, ErrMCPUnavailable
	}
	list, ch := w.hub.Approvals().Watch()
	out := make([]MCPPendingApprovalDTO, 0, len(list))
	for _, item := range list {
		out = append(out, toMCPPendingApprovalDTO(item))
	}
	return out, ch, nil
}

func (w *MCPWorkspace) ResolveApproval(req ResolveMCPApprovalRequest) (MCPPendingApprovalDTO, error) {
	if w == nil || w.hub == nil {
		return MCPPendingApprovalDTO{}, ErrMCPUnavailable
	}
	resolved, err := w.hub.ResolveApproval(mcp.ResolveOptions{
		ApprovalID:                strings.TrimSpace(req.ApprovalID),
		Action:                    req.Action,
		ExpectedConversationID:    strings.TrimSpace(req.ConversationID),
		ExpectedCanonicalArgsHash: strings.TrimSpace(req.CanonicalArgsHash),
	})
	if err != nil {
		return toMCPPendingApprovalDTO(resolved), err
	}
	return toMCPPendingApprovalDTO(resolved), nil
}

func (w *MCPWorkspace) ListActiveLeases() ([]MCPLeaseDTO, error) {
	if w == nil || w.hub == nil {
		return nil, ErrMCPUnavailable
	}
	raw := w.hub.Gate().ListActiveLeases()
	out := make([]MCPLeaseDTO, 0, len(raw))
	for _, l := range raw {
		out = append(out, toMCPLeaseDTO(l))
	}
	return out, nil
}

func (w *MCPWorkspace) RevokeAllLeases() (MCPRevokeLeasesResult, error) {
	if w == nil || w.hub == nil {
		return MCPRevokeLeasesResult{}, ErrMCPUnavailable
	}
	rev, count := w.hub.RevokeAllLeases()
	return MCPRevokeLeasesResult{
		PolicyRev:    rev,
		RevokedCount: count,
	}, nil
}

// BuildSubKeyGrantConfirmPlan constructs the host-owned L3 ConfirmPlan displaying
// caller PID, target sub-key, exact write-tool set, and bounded TTL.
func BuildSubKeyGrantConfirmPlan(
	subKeyID string,
	subKeyName string,
	exactWriteTools []string,
	ttl time.Duration,
	policyRev uint64,
	callerPID int,
	callerSummary string,
	intentNonce string,
) (ports.ConfirmPlan, error) {
	if !mcp.SafeIdentifier(subKeyID, 128) || mcp.ContainsSecretMaterial(subKeyID) {
		return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
	}
	if len(exactWriteTools) == 0 || ttl <= 0 || ttl > ports.MaxMCPWriteLeaseTTL {
		return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
	}
	sortedTools := slices.Clone(exactWriteTools)
	slices.Sort(sortedTools)
	for _, t := range sortedTools {
		if t == "" || t == "*" || !mcp.SafeIdentifier(t, 128) {
			return ports.ConfirmPlan{}, ErrInvalidCPAAdminArgument
		}
	}

	callerDesc := "Desktop Host UI"
	if callerPID > 0 {
		cleanSummary := strings.TrimSpace(callerSummary)
		if cleanSummary == "" || !safeConfirmText(cleanSummary, 256) {
			cleanSummary = "local-process"
		}
		callerDesc = fmt.Sprintf("PID %d (%s)", callerPID, cleanSummary)
	}
	targetLabel := subKeyID
	if trimmedName := strings.TrimSpace(subKeyName); trimmedName != "" && safeConfirmText(trimmedName, 128) {
		targetLabel = fmt.Sprintf("%s (%s)", subKeyID, trimmedName)
	}

	ttlSec := int64(ttl / time.Second)
	if ttlSec <= 0 {
		ttlSec = 1
	}

	sigPayload, _ := json.Marshal(struct {
		Nonce     string   `json:"nonce"`
		SubKeyID  string   `json:"subKeyId"`
		Tools     []string `json:"tools"`
		TTLSec    int64    `json:"ttlSec"`
		PolicyRev uint64   `json:"policyRev"`
		CallerPID int      `json:"callerPid"`
	}{
		Nonce:     intentNonce,
		SubKeyID:  subKeyID,
		Tools:     sortedTools,
		TTLSec:    ttlSec,
		PolicyRev: policyRev,
		CallerPID: callerPID,
	})
	digest := sha256.Sum256(sigPayload)

	toolsJoined := strings.Join(sortedTools, ", ")
	summary := fmt.Sprintf(
		"调用方 %s 请求为虚拟子密钥 %s 开通 %d 秒（≤ 15m）临时 MCP 写工具租约。计划指纹：%x",
		callerDesc,
		targetLabel,
		ttlSec,
		digest,
	)

	return ports.ConfirmPlan{
		Action:          "授予 MCP 写工具临时租约",
		Target:          fmt.Sprintf("SubKey %s · 调用方 %s", subKeyID, callerDesc),
		Summary:         summary,
		RiskLevel:       "L3",
		BlastRadius:     fmt.Sprintf("仅限子密钥 %s 在 %d 秒内调用已列明写工具", subKeyID, ttlSec),
		TargetEpoch:     fmt.Sprintf("policy-rev-%d", policyRev),
		PolicyScope:     "mcp.write_lease:" + subKeyID,
		LeaseTTLSeconds: ttlSec,
		DiffItems: []ports.ConfirmDiffItem{
			{
				Field:  "caller_process",
				Before: "(无写权限 / 静态快拒)",
				After:  callerDesc,
			},
			{
				Field:  "target_subkey",
				Before: subKeyID + " [read_only]",
				After:  fmt.Sprintf("%s [write_lease %ds]", targetLabel, ttlSec),
			},
			{
				Field:  "authorized_write_tools",
				Before: "(全部隐藏)",
				After:  toolsJoined,
			},
		},
	}, nil
}

// PromptAndGrantSubKeyLease runs entirely inside the host process: validates target sub-key,
// exact write-tool scope, and <= 15m TTL; invokes ports.NativeConfirmInput (L3 dialog with
// default focus locked on Cancel); consumes the single-use L3 handle once; and activates
// the bounded lease in SubKeyMCPGate.
func (w *MCPWorkspace) PromptAndGrantSubKeyLease(ctx context.Context, owner uintptr, req GrantSubKeyLeaseRequest) (MCPLeaseDTO, error) {
	if w == nil || w.hub == nil {
		return MCPLeaseDTO{}, ErrMCPUnavailable
	}
	if owner == 0 || w.confirm == nil {
		return MCPLeaseDTO{}, errAdminNativeUnavailable
	}

	subKeyID := strings.TrimSpace(req.SubKeyID)
	if !mcp.SafeIdentifier(subKeyID, 128) || mcp.ContainsSecretMaterial(subKeyID) {
		return MCPLeaseDTO{}, ErrInvalidCPAAdminArgument
	}

	var subKeyName string
	if w.store != nil {
		vk, err := w.store.GetControlVirtualKey(ctx, subKeyID)
		if err != nil || !vk.Enabled {
			return MCPLeaseDTO{}, ErrMCPSubKeyNotFound
		}
		subKeyName = vk.Name
	}

	ttlSec := req.TTLSeconds
	if ttlSec == 0 {
		ttlSec = int64(ports.MaxMCPWriteLeaseTTL / time.Second)
	}
	if ttlSec < 0 || time.Duration(ttlSec)*time.Second > ports.MaxMCPWriteLeaseTTL {
		return MCPLeaseDTO{}, ErrInvalidCPAAdminArgument
	}
	ttl := time.Duration(ttlSec) * time.Second

	availableWriteTools := w.hub.WriteToolNames()
	var exactTools []string
	if len(req.Tools) == 0 {
		exactTools = availableWriteTools
	} else {
		seen := make(map[string]bool, len(req.Tools))
		for _, raw := range req.Tools {
			t := strings.TrimSpace(raw)
			if t == "" || t == "*" || !w.hub.HasWriteTool(t) {
				return MCPLeaseDTO{}, ErrInvalidCPAAdminArgument
			}
			if !seen[t] {
				seen[t] = true
				exactTools = append(exactTools, t)
			}
		}
		slices.Sort(exactTools)
	}
	if len(exactTools) == 0 {
		return MCPLeaseDTO{}, ErrMCPNoWriteToolsAvailable
	}

	policyRev := w.hub.Gate().CurrentPolicyRev()
	nonce := rand.Text()
	plan, err := BuildSubKeyGrantConfirmPlan(
		subKeyID,
		subKeyName,
		exactTools,
		ttl,
		policyRev,
		req.CallerPID,
		req.CallerSummary,
		nonce,
	)
	if err != nil {
		return MCPLeaseDTO{}, err
	}

	res, err := w.confirm.PromptConfirm(ctx, owner, plan)
	if err != nil || (!res.Cancelled && res.HandleID == "") {
		return MCPLeaseDTO{}, errAdminNativeUnavailable
	}
	if res.Cancelled || ctx.Err() != nil {
		return MCPLeaseDTO{}, ErrMCPGrantCancelled
	}

	// Re-verify policy revision, sub-key liveness, and write-tool scope before consuming L3 handle.
	if w.hub.Gate().CurrentPolicyRev() != policyRev {
		return MCPLeaseDTO{}, errAdminSessionChanged
	}
	for _, t := range exactTools {
		if !w.hub.HasWriteTool(t) {
			return MCPLeaseDTO{}, errAdminSessionChanged
		}
	}
	if w.store != nil {
		if vk, vkErr := w.store.GetControlVirtualKey(ctx, subKeyID); vkErr != nil || !vk.Enabled {
			return MCPLeaseDTO{}, ErrMCPSubKeyNotFound
		}
	}

	if err := w.confirm.ConsumeConfirm(owner, plan.Hash(), res.HandleID); err != nil {
		return MCPLeaseDTO{}, errAdminConfirmHandle
	}

	lease, err := w.hub.Gate().GrantSubKeyLease(
		subKeyID,
		exactTools,
		ttl,
		req.MaxCalls,
		req.CallerPID,
		strings.TrimSpace(req.CallerSummary),
	)
	if err != nil {
		return MCPLeaseDTO{}, ErrInvalidCPAAdminArgument
	}
	return toMCPLeaseDTO(lease), nil
}
