package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

type CPAAdminSnapshot struct {
	Epoch         string                              `json:"epoch"`
	Seq           string                              `json:"seq"`
	ReadOnlyLock  bool                                `json:"readOnlyLock"`
	LastLoadedAt  string                              `json:"lastLoadedAt"`
	Meta          cpaadmin.ServerMeta                 `json:"meta"`
	Config        *cpaadmin.RuntimeConfigSummary      `json:"config"`
	AuthFiles     []cpaadmin.AuthFileEntry            `json:"authFiles"`
	Providers     map[string][]cpaadmin.ProviderEntry `json:"providers"`
	ModelRoutes   map[string][]cpaadmin.ModelRouteHit `json:"modelRoutes"`
	APIKeys       *cpaadmin.ClientAPIKeySummary       `json:"apiKeys"`
	APIKeyUsage   []cpaadmin.APIKeyUsageEntry         `json:"apiKeyUsage"`
	OAuthRules    *cpaadmin.OAuthRulesSummary         `json:"oauthRules"`
	Plugins       []cpaadmin.PluginEntry              `json:"plugins"`
	PluginStore   []cpaadmin.PluginStoreEntry         `json:"pluginStore"`
	ErrorLogs     []cpaadmin.ErrorLogFile             `json:"errorLogs"`
	SectionErrors map[string]string                   `json:"sectionErrors"`
	RecentOps     []CPAAdminOperation                 `json:"recentOps"`
}

type CPAAdminEvent struct {
	Version int              `json:"version"`
	Epoch   string           `json:"epoch"`
	Seq     string           `json:"seq"`
	Kind    string           `json:"kind"`
	Payload CPAAdminSnapshot `json:"payload"`
}

type WriteOutcome struct {
	Status            string   `json:"status"`
	PersistedVerified bool     `json:"persistedVerified"`
	RuntimeVerified   bool     `json:"runtimeVerified"`
	ReadBackSummary   string   `json:"readBackSummary"`
	AffectedAreas     []string `json:"affectedAreas"`
	ChangeID          string   `json:"changeId,omitempty"`
	PlanHash          string   `json:"planHash,omitempty"`
	RuntimeEvidence   string   `json:"runtimeEvidence,omitempty"`
	PersistedEvidence string   `json:"persistedEvidence,omitempty"`
}

type RefreshAuthResult struct {
	WriteOutcome
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}

type ClearLogsResult struct {
	WriteOutcome
	Removed int `json:"removed"`
}

type DesiredChangeDTO struct {
	ChangeID          string `json:"changeId"`
	NodeID            string `json:"nodeId"`
	PlanHash          string `json:"planHash"`
	IntentKind        string `json:"intentKind"`
	PayloadJSON       string `json:"payloadJson"`
	Phase             string `json:"phase"`
	RuntimeEvidence   string `json:"runtimeEvidence"`
	PersistedEvidence string `json:"persistedEvidence"`
	ErrorCode         string `json:"errorCode"`
	CreatedAt         int64  `json:"createdAt"`
	UpdatedAt         int64  `json:"updatedAt"`
}

type DistributeCredentialRefRequest struct {
	TargetNodeID    string `json:"targetNodeId,omitempty"`
	SourceNamespace string `json:"sourceNamespace"`
	SourceRef       string `json:"sourceRef"`
	CredentialName  string `json:"credentialName"`
	Provider        string `json:"provider,omitempty"`
	AuthIndex       string `json:"authIndex,omitempty"`
	ConfirmHandleID string `json:"confirmHandleId,omitempty"`
}

type DistributeCredentialResult struct {
	WriteOutcome
	TargetNodeID      string `json:"targetNodeId"`
	CredentialName    string `json:"credentialName"`
	ResolvedAuthIndex string `json:"resolvedAuthIndex,omitempty"`
	CooldownReset     bool   `json:"cooldownReset"`
}

type CPAAdminOperation struct {
	ID                string `json:"id"`
	Action            string `json:"action"`
	Target            string `json:"target"`
	RiskLevel         string `json:"riskLevel"`
	Status            string `json:"status"`
	Code              string `json:"code"`
	At                string `json:"at"`
	ChangeID          string `json:"changeId,omitempty"`
	PlanHash          string `json:"planHash,omitempty"`
	RuntimeEvidence   string `json:"runtimeEvidence,omitempty"`
	PersistedEvidence string `json:"persistedEvidence,omitempty"`
}

type PluginConfigView struct {
	ID                 string `json:"id"`
	MaskedJSON         string `json:"maskedJson"`
	RedactedFieldCount int    `json:"redactedFieldCount"`
}

type adminError string

func (e adminError) Error() string { return string(e) }

const (
	ErrInvalidCPAAdminArgument = adminError("invalid_argument")
	errAdminSessionChanged     = adminError("session_changed")
	errAdminRefreshBusy        = adminError("busy")
	errAdminWriteBusy          = adminError("admin_write_busy")
	errAdminReadOnlyLocked     = adminError("admin_read_only_locked")
	errAdminNativeUnavailable  = adminError("native_input_unavailable")
	errAdminConfirmHandle      = adminError("invalid_confirm_handle")
	errAdminSecretHandle       = adminError("invalid_secret_handle")
	errAdminSecretNotFound     = adminError("credential_not_found")
	errAdminSecretDecrypt      = adminError("decrypt_failed")
	errAdminSecretUnavailable  = adminError("secure_storage_unavailable")
	adminHistoryLimit          = 32
)

func safeAdminError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, connection.ErrNotConnected):
		return adminError("not_connected")
	case errors.Is(err, context.Canceled):
		return adminError(domain.Cancelled)
	case errors.Is(err, context.DeadlineExceeded):
		return adminError(domain.Timeout)
	}
	var cpa *domain.CPAError
	if errors.As(err, &cpa) && cpa != nil {
		// CPAError.Error projects only a fixed list of known kinds, never response text.
		return adminError(cpa.Error())
	}
	return adminError("admin_request_failed")
}

type CPAAdminWorkspace struct {
	conn        *connection.Manager
	adminSecret ports.NativeSecretInput
	confirm     ports.NativeConfirmInput
	cancel      context.CancelFunc

	mu           sync.Mutex
	snapshot     CPAAdminSnapshot
	seq          uint64
	changed      chan struct{}
	client       *cpaadmin.Client
	refreshing   bool
	writing      bool
	controlStore *storage.ChatStore
	vault        ports.SecretStore
	nodeID       string
}

func NewCPAAdminWorkspace(conn *connection.Manager, adminSecret ports.NativeSecretInput, confirm ports.NativeConfirmInput) *CPAAdminWorkspace {
	ctx, cancel := context.WithCancel(context.Background())
	w := &CPAAdminWorkspace{conn: conn, adminSecret: adminSecret, confirm: confirm, cancel: cancel, changed: make(chan struct{})}
	go w.watchConnection(ctx)
	return w
}

func (w *CPAAdminWorkspace) SetControlStore(store *storage.ChatStore) {
	w.mu.Lock()
	w.controlStore = store
	w.mu.Unlock()
}

func (w *CPAAdminWorkspace) SetSecretStore(vault ports.SecretStore) {
	w.mu.Lock()
	w.vault = vault
	w.mu.Unlock()
}

func (w *CPAAdminWorkspace) SetNodeID(nodeID string) {
	w.mu.Lock()
	w.nodeID = strings.TrimSpace(nodeID)
	w.mu.Unlock()
}

func (w *CPAAdminWorkspace) Close() { w.cancel() }

func (w *CPAAdminWorkspace) watchConnection(ctx context.Context) {
	for {
		w.mu.Lock()
		changed := w.syncSessionLocked()
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// A pending candidate does not retire the accepted lease. Manager advances the
// epoch when a replacement is accepted or Forget takes the session offline.
func (w *CPAAdminWorkspace) syncSessionLocked() <-chan struct{} {
	state, changed := w.conn.Watch()
	if state.Epoch != w.snapshot.Epoch {
		w.client = nil
		w.refreshing, w.writing = false, false
		w.snapshot = CPAAdminSnapshot{
			Epoch: state.Epoch, ReadOnlyLock: true,
			Meta:      cpaadmin.ServerMeta{Capabilities: map[string]cpaadmin.Capability{}},
			AuthFiles: []cpaadmin.AuthFileEntry{}, Providers: map[string][]cpaadmin.ProviderEntry{},
			ModelRoutes: map[string][]cpaadmin.ModelRouteHit{}, APIKeyUsage: []cpaadmin.APIKeyUsageEntry{},
			Plugins: []cpaadmin.PluginEntry{}, PluginStore: []cpaadmin.PluginStoreEntry{},
			ErrorLogs: []cpaadmin.ErrorLogFile{}, SectionErrors: map[string]string{}, RecentOps: []CPAAdminOperation{},
		}
		w.publishLocked()
	}
	return changed
}

func (w *CPAAdminWorkspace) publishLocked() {
	w.seq++
	w.snapshot.Seq = strconv.FormatUint(w.seq, 10)
	close(w.changed)
	w.changed = make(chan struct{})
}

// Snapshot and Watch return read-only views. Changed maps and slices are
// replaced, never mutated after publication, including during serialization.
func (w *CPAAdminWorkspace) Snapshot() CPAAdminSnapshot {
	event, _ := w.Watch()
	return event.Payload
}

func (w *CPAAdminWorkspace) Watch() (CPAAdminEvent, <-chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.syncSessionLocked()
	v := w.snapshot
	return CPAAdminEvent{Version: 1, Epoch: v.Epoch, Seq: v.Seq, Kind: "snapshot", Payload: v}, w.changed
}

func (w *CPAAdminWorkspace) SetReadOnlyLock(locked bool) CPAAdminSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.syncSessionLocked()
	if w.snapshot.ReadOnlyLock != locked {
		w.snapshot.ReadOnlyLock = locked
		w.publishLocked()
	}
	return w.snapshot
}

type adminRead struct {
	client       *cpaadmin.Client
	epoch        string
	server       string
	nodeID       string
	localManaged bool
	lifetime     context.Context
}

// beginLocked resolves the accepted lease for every use case. Reusing the
// client within that lease preserves observed capabilities across reads.
func (w *CPAAdminWorkspace) beginLocked(ctx context.Context, selectors ...string) (adminRead, error) {
	lease, err := w.conn.AdminSession()
	w.syncSessionLocked()
	if err != nil {
		return adminRead{}, safeAdminError(err)
	}
	if lease.Epoch != w.snapshot.Epoch || lease.Lifetime.Err() != nil {
		return adminRead{}, errAdminSessionChanged
	}
	if err = ctx.Err(); err != nil {
		return adminRead{}, safeAdminError(err)
	}
	// Do not accept the active bearer as an identifier for a URL or detail DTO.
	for _, selector := range selectors {
		if candidate, err := domain.NewManagementKey(selector); err == nil && candidate == lease.Key {
			return adminRead{}, ErrInvalidCPAAdminArgument
		}
	}
	localManaged := lease.Server.TrustZone() == domain.TrustZoneLoopback
	if w.client == nil {
		w.client = cpaadmin.NewClient(lease.Server, lease.Key, lease.HTTP, lease.Coord, lease.Lifetime, cpaadmin.WithLocalManaged(localManaged))
	}
	nodeID := w.nodeID
	if nodeID == "" {
		if localManaged {
			nodeID = "local"
		} else {
			nodeID = lease.Server.Identifier()
		}
	}
	return adminRead{
		client:       w.client,
		epoch:        lease.Epoch,
		server:       lease.Server.Identifier(),
		nodeID:       nodeID,
		localManaged: localManaged,
		lifetime:     lease.Lifetime,
	}, nil
}

func (w *CPAAdminWorkspace) checkLocked(read adminRead) error {
	w.syncSessionLocked()
	if read.epoch != w.snapshot.Epoch || read.lifetime.Err() != nil {
		return errAdminSessionChanged
	}
	return nil
}

// Only fixed action/target names and projected status codes go into history.
// Append to a fresh, bounded slice so previous snapshots remain immutable.
func (w *CPAAdminWorkspace) recordLocked(action, target, risk, status, code string, at time.Time, meta ...string) {
	history := w.snapshot.RecentOps
	keep := min(len(history), adminHistoryLimit-1)
	next := make([]CPAAdminOperation, keep+1)
	copy(next, history[len(history)-keep:])
	op := CPAAdminOperation{
		ID: strconv.FormatUint(w.seq+1, 10), Action: action, Target: target, RiskLevel: risk,
		Status: status, Code: code, At: stamp(&at),
	}
	if len(meta) >= 4 {
		op.ChangeID = meta[0]
		op.PlanHash = meta[1]
		op.RuntimeEvidence = meta[2]
		op.PersistedEvidence = meta[3]
	}
	next[keep] = op
	w.snapshot.RecentOps = next
	w.snapshot.Meta = w.client.Meta()
	w.publishLocked()
}

func ValidCPAAdminSection(section string) bool {
	switch section {
	case "overview", "accounts", "providers", "config", "plugins", "errorLogs":
		return true
	default:
		return false
	}
}

func (w *CPAAdminWorkspace) RefreshOverview(ctx context.Context) (CPAAdminSnapshot, error) {
	return w.RefreshSection(ctx, "overview")
}

func (w *CPAAdminWorkspace) RefreshSection(ctx context.Context, section string) (CPAAdminSnapshot, error) {
	if !ValidCPAAdminSection(section) {
		return CPAAdminSnapshot{}, ErrInvalidCPAAdminArgument
	}
	w.mu.Lock()
	read, err := w.beginLocked(ctx, "")
	if err != nil || w.refreshing || w.writing {
		w.mu.Unlock()
		if err != nil {
			return CPAAdminSnapshot{}, err
		}
		return CPAAdminSnapshot{}, errAdminRefreshBusy
	}
	w.refreshing = true
	draft := w.snapshot
	draft.SectionErrors = maps.Clone(draft.SectionErrors)
	w.mu.Unlock()

	r := adminRefresh{ctx: ctx, errors: draft.SectionErrors}
	refreshAdminSection(&r, read.client, section, &draft)

	w.mu.Lock()
	defer w.mu.Unlock()
	if err = w.checkLocked(read); err != nil {
		return CPAAdminSnapshot{}, err
	}
	w.refreshing = false
	if err = ctx.Err(); err != nil {
		return CPAAdminSnapshot{}, safeAdminError(err)
	}
	status, code := "succeeded", ""
	if r.failed > 0 {
		status, code = "partial", "partial_failure"
		if r.succeeded == 0 {
			status, code = "failed", r.firstError
		}
	}
	now := time.Now().UTC()
	if r.succeeded > 0 {
		draft.LastLoadedAt = stamp(&now)
	}
	// Detail reads and lock changes could have published during the refresh.
	draft.ReadOnlyLock, draft.RecentOps = w.snapshot.ReadOnlyLock, w.snapshot.RecentOps
	w.snapshot = draft
	w.recordLocked("refresh", section, "L1", status, code, now)
	return w.snapshot, nil
}

type adminRefresh struct {
	ctx               context.Context
	errors            map[string]string
	succeeded, failed int
	firstError        string
}

func fetchAdmin[T any](r *adminRefresh, key string, read func(context.Context) (T, error), apply func(T)) {
	if r.ctx.Err() != nil {
		return
	}
	v, err := read(r.ctx)
	if err = safeAdminError(err); err != nil {
		code := err.Error()
		r.errors[key] = code
		r.failed++
		if r.firstError == "" {
			r.firstError = code
		}
		return
	}
	delete(r.errors, key)
	r.succeeded++
	apply(v)
}

func assignAdmin[T any](dst *T) func(T)     { return func(v T) { *dst = v } }
func assignAdminPtr[T any](dst **T) func(T) { return func(v T) { *dst = &v } }

func refreshAdminSection(r *adminRefresh, c *cpaadmin.Client, section string, d *CPAAdminSnapshot) {
	switch section {
	case "overview":
		fetchAdmin(r, "config", c.Config, assignAdminPtr(&d.Config))
		fetchAdmin(r, "accounts", c.AuthFiles, assignAdmin(&d.AuthFiles))
		fetchAdmin(r, "plugins", c.Plugins, assignAdmin(&d.Plugins))
		fetchAdmin(r, "latestVersion", c.LatestVersion, func(cpaadmin.ServerMeta) {})
	case "accounts":
		fetchAdmin(r, "accounts", c.AuthFiles, assignAdmin(&d.AuthFiles))
	case "providers":
		d.Providers = maps.Clone(d.Providers)
		var entries []cpaadmin.ProviderEntry
		for _, pool := range [...]string{"claude", "openai-compatibility", "gemini", "codex", "xai", "meta", "vertex", "interactions"} {
			if _, ok := d.Providers[pool]; !ok {
				d.Providers[pool] = []cpaadmin.ProviderEntry{}
			}
			fetchAdmin(r, pool, func(ctx context.Context) ([]cpaadmin.ProviderEntry, error) {
				return c.Providers(ctx, pool)
			}, func(v []cpaadmin.ProviderEntry) { d.Providers[pool] = v })
			entries = append(entries, d.Providers[pool]...)
		}
		d.ModelRoutes = cpaadmin.BuildModelRouteIndex(entries)
		fetchAdmin(r, "apiKeys", c.APIKeys, assignAdminPtr(&d.APIKeys))
		fetchAdmin(r, "apiKeyUsage", c.APIKeyUsage, assignAdmin(&d.APIKeyUsage))
		fetchAdmin(r, "oauthRules", c.OAuthRules, assignAdminPtr(&d.OAuthRules))
	case "config":
		fetchAdmin(r, "config", c.Config, assignAdminPtr(&d.Config))
	case "plugins":
		fetchAdmin(r, "plugins", c.Plugins, assignAdmin(&d.Plugins))
		fetchAdmin(r, "pluginStore", c.PluginStore, assignAdmin(&d.PluginStore))
	case "errorLogs":
		fetchAdmin(r, "errorLogs", c.ErrorLogs, assignAdmin(&d.ErrorLogs))
	}
}

func loadAdmin[T any](ctx context.Context, w *CPAAdminWorkspace, target, selector string, fn func(*cpaadmin.Client) (T, error)) (T, error) {
	var zero T
	w.mu.Lock()
	read, err := w.beginLocked(ctx, selector)
	w.mu.Unlock()
	if err != nil {
		return zero, err
	}
	v, callErr := fn(read.client)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err = w.checkLocked(read); err != nil {
		return zero, err
	}
	if err = ctx.Err(); err != nil {
		return zero, safeAdminError(err)
	}
	now := time.Now().UTC()
	if err = safeAdminError(callErr); err != nil {
		w.recordLocked("load", target, "L1", "failed", err.Error(), now)
		return zero, err
	}
	w.recordLocked("load", target, "L1", "succeeded", "", now)
	return v, nil
}

func (w *CPAAdminWorkspace) LoadAuthFileModels(ctx context.Context, name string) (cpaadmin.AuthFileModels, error) {
	return loadAdmin(ctx, w, "authFileModels", name, func(c *cpaadmin.Client) (cpaadmin.AuthFileModels, error) {
		return c.AuthFileModels(ctx, name)
	})
}

func (w *CPAAdminWorkspace) LoadPluginConfig(ctx context.Context, id string) (PluginConfigView, error) {
	return loadAdmin(ctx, w, "pluginConfig", id, func(c *cpaadmin.Client) (PluginConfigView, error) {
		masked, count, err := c.PluginConfig(ctx, id)
		return PluginConfigView{ID: id, MaskedJSON: masked, RedactedFieldCount: count}, err
	})
}

func (w *CPAAdminWorkspace) LoadLogs(ctx context.Context, cursor string, after int64, limit int) (cpaadmin.LogsPage, error) {
	return loadAdmin(ctx, w, "logs", cursor, func(c *cpaadmin.Client) (cpaadmin.LogsPage, error) {
		return c.Logs(ctx, cursor, after, limit)
	})
}

func (w *CPAAdminWorkspace) LoadErrorLog(ctx context.Context, name string) (cpaadmin.ErrorLogDiagnosis, error) {
	return loadAdmin(ctx, w, "errorLog", name, func(c *cpaadmin.Client) (cpaadmin.ErrorLogDiagnosis, error) {
		return c.ErrorLog(ctx, name)
	})
}

func (w *CPAAdminWorkspace) LoadRequestLog(ctx context.Context, id string) (cpaadmin.ErrorLogDiagnosis, error) {
	return loadAdmin(ctx, w, "requestLog", id, func(c *cpaadmin.Client) (cpaadmin.ErrorLogDiagnosis, error) {
		return c.RequestLog(ctx, id)
	})
}

// ConfirmRequest carries the same typed arguments as the later mutation.
// The renderer cannot supply display text, risk level or an authoritative hash.
type ConfirmRequest struct {
	Action         string                          `json:"action"`
	Name           string                          `json:"name,omitempty"`
	AuthIndex      string                          `json:"authIndex,omitempty"`
	All            bool                            `json:"all,omitempty"`
	PluginID       string                          `json:"pluginId,omitempty"`
	RuntimeSetting *RuntimeSettingUpdateRequest    `json:"runtimeSetting,omitempty"`
	ProviderPatch  *ProviderPatchRequest           `json:"providerPatch,omitempty"`
	ProviderRef    *cpaadmin.ResourceRef           `json:"providerRef,omitempty"`
	DistributeRef  *DistributeCredentialRefRequest `json:"distributeRef,omitempty"`
	Index          int                             `json:"index,omitempty"`
	SecretHandleID string                          `json:"secretHandleId,omitempty"`
}

type ConfirmPromptResult struct {
	Cancelled bool   `json:"cancelled"`
	HandleID  string `json:"handleId"`
	PlanHash  string `json:"planHash"`
}

type RuntimeSettingUpdateRequest struct {
	Key             string `json:"key"`
	Value           any    `json:"value,omitempty"`
	ClearProxy      bool   `json:"clearProxy,omitempty"`
	SecretHandleID  string `json:"secretHandleId,omitempty"`
	ConfirmHandleID string `json:"confirmHandleId,omitempty"`
}

type ProviderPatchRequest struct {
	Ref                 cpaadmin.ResourceRef   `json:"ref"`
	Patch               cpaadmin.ProviderPatch `json:"patch"`
	NewAPIKeyHandleID   string                 `json:"newApiKeyHandleId,omitempty"`
	NewProxyURLHandleID string                 `json:"newProxyUrlHandleId,omitempty"`
	ConfirmHandleID     string                 `json:"confirmHandleId,omitempty"`
}

const (
	adminRuntimeProxy  = "proxy-url"
	adminProviderKey   = "provider-api-key"
	adminProviderProxy = "provider-proxy-url"
	adminClientKey     = "client-api-key"
)

func safeConfirmText(s string, maxLen int) bool {
	return s != "" && len(s) <= maxLen && utf8.ValidString(s) && s == strings.TrimSpace(s) &&
		strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
		}) < 0
}

func validWriteSegment(s string) bool {
	return safeConfirmText(s, 255) && s != "." && s != ".." && !strings.ContainsAny(s, "/\\%?#:")
}

func normalizeProviderRef(ref *cpaadmin.ResourceRef) bool {
	if ref.Index < 0 {
		return false
	}
	ref.HasAuthIndex = false // Derived read metadata, never a write selector.
	switch ref.Pool {
	case "openai-compatibility":
		return safeConfirmText(ref.MatchName, 255)
	case "claude", "gemini", "codex", "xai", "meta", "vertex", "interactions":
		ref.MatchName = "" // Only the compatibility pool matches a name.
		return true
	default:
		return false
	}
}

func providerTarget(ref cpaadmin.ResourceRef) string {
	target := fmt.Sprintf("%s，索引 %d", ref.Pool, ref.Index)
	if ref.MatchName != "" {
		target += fmt.Sprintf("，名称 %q", ref.MatchName)
	}
	return target
}

func validRuntimeUpdate(req RuntimeSettingUpdateRequest) bool {
	if req.Key == adminRuntimeProxy {
		return req.Value == nil && req.ClearProxy != (req.SecretHandleID != "")
	}
	return !req.ClearProxy && req.SecretHandleID == ""
}

func runtimeNeedsConfirm(req RuntimeSettingUpdateRequest) bool {
	enabled, _ := req.Value.(bool)
	return req.Key == adminRuntimeProxy || req.Key == "request-log" && enabled
}

func providerNeedsConfirm(req ProviderPatchRequest) bool {
	return req.Patch.BaseURL != nil || req.NewAPIKeyHandleID != "" || req.NewProxyURLHandleID != ""
}

func validDistributeCredentialRef(req DistributeCredentialRefRequest) bool {
	switch ports.Namespace(req.SourceNamespace) {
	case ports.SubAuth, ports.NodeSecret:
	default:
		return false
	}
	if !validWriteSegment(req.SourceRef) {
		return false
	}
	if !validWriteSegment(req.CredentialName) || len(req.CredentialName) <= len(".json") || !strings.HasSuffix(strings.ToLower(req.CredentialName), ".json") {
		return false
	}
	if req.Provider != "" && !validWriteSegment(req.Provider) {
		return false
	}
	if req.AuthIndex != "" && !validWriteSegment(req.AuthIndex) {
		return false
	}
	if req.TargetNodeID != "" && !safeConfirmText(req.TargetNodeID, 255) {
		return false
	}
	return true
}

func (req ConfirmRequest) selectors() []string {
	v := []string{req.Name, req.AuthIndex, req.PluginID}
	if req.ProviderRef != nil {
		v = append(v, req.ProviderRef.MatchName)
	}
	if req.ProviderPatch != nil {
		v = append(v, req.ProviderPatch.Ref.MatchName)
	}
	if req.DistributeRef != nil {
		v = append(v, req.DistributeRef.SourceRef, req.DistributeRef.CredentialName, req.DistributeRef.AuthIndex, req.DistributeRef.Provider)
	}
	return v
}

func expectedAdminPlan(read adminRead, req ConfirmRequest) (ports.ConfirmPlan, error) {
	intent := ConfirmRequest{Action: req.Action}
	plan := ports.ConfirmPlan{Target: read.server, RiskLevel: "L3"}
	var summary string
	invalid := ErrInvalidCPAAdminArgument
	switch req.Action {
	case "refreshAuthFile":
		intent.Name, intent.AuthIndex, intent.All = req.Name, req.AuthIndex, req.All
		plan.Action = "刷新认证 Token"
		if req.All {
			if req.Name != "" || req.AuthIndex != "" {
				return plan, invalid
			}
			summary = "刷新服务端所有认证文件。"
		} else {
			if !validWriteSegment(req.Name) || req.AuthIndex != "" && !validWriteSegment(req.AuthIndex) {
				return plan, invalid
			}
			summary = fmt.Sprintf("认证文件 %q", req.Name)
			if req.AuthIndex != "" {
				summary += fmt.Sprintf("，认证索引 %q", req.AuthIndex)
			}
		}
	case "resetQuota":
		if !validWriteSegment(req.AuthIndex) || req.PluginID != "" && !validWriteSegment(req.PluginID) {
			return plan, invalid
		}
		intent.AuthIndex, intent.PluginID = req.AuthIndex, req.PluginID
		plan.Action, plan.Irreversible = "重置配额状态", true
		summary = fmt.Sprintf("认证索引 %q，核心配额", req.AuthIndex)
		if req.PluginID != "" {
			summary = fmt.Sprintf("认证索引 %q，插件 %q 的配额", req.AuthIndex, req.PluginID)
		}
	case "updateRuntimeSetting":
		if req.RuntimeSetting == nil || !validRuntimeUpdate(*req.RuntimeSetting) || !runtimeNeedsConfirm(*req.RuntimeSetting) {
			return plan, invalid
		}
		setting := *req.RuntimeSetting
		setting.ConfirmHandleID = ""
		intent.RuntimeSetting = &setting
		switch {
		case setting.Key == "request-log":
			plan.Action, summary = "开启请求日志", "服务器将开始记录请求日志，可能包含敏感数据。"
		case setting.ClearProxy:
			plan.Action, summary = "清空运行时代理", "删除当前 proxy-url 设置；后续请求不再使用此代理。"
		default:
			plan.Action, summary = "更换运行时代理", "使用本次原生窗口录入的地址替换 proxy-url；后续请求可能经由此代理。"
		}
	case "patchProvider":
		if req.ProviderPatch == nil || !providerNeedsConfirm(*req.ProviderPatch) {
			return plan, invalid
		}
		patch := *req.ProviderPatch
		if !normalizeProviderRef(&patch.Ref) {
			return plan, invalid
		}
		patch.ConfirmHandleID = ""
		intent.ProviderPatch = &patch
		plan.Action = "修改 Provider 安全设置"
		changes := make([]string, 0, 3)
		if patch.Patch.BaseURL != nil {
			base := *patch.Patch.BaseURL
			if base == "" {
				if patch.Ref.Pool == "openai-compatibility" || patch.Ref.Pool == "codex" || patch.Ref.Pool == "xai" {
					return plan, invalid
				}
				changes = append(changes, "重置 base-url")
			} else {
				u, err := url.Parse(base)
				if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !safeConfirmText(u.Host, 255) {
					return plan, invalid
				}
				changes = append(changes, fmt.Sprintf("base-url 改为 %s://%s（路径不显示）", u.Scheme, u.Host))
			}
		}
		if patch.NewAPIKeyHandleID != "" {
			changes = append(changes, "替换 API Key")
		}
		if patch.NewProxyURLHandleID != "" {
			changes = append(changes, "替换代理地址")
		}
		summary = providerTarget(patch.Ref) + "：" + strings.Join(changes, "；") + "。同次提交的其他字段也将更新。"
	case "deleteProvider":
		if req.ProviderRef == nil {
			return plan, invalid
		}
		ref := *req.ProviderRef
		if !normalizeProviderRef(&ref) {
			return plan, invalid
		}
		intent.ProviderRef = &ref
		plan.Action, plan.Irreversible = "删除 Provider", true
		summary = "删除 " + providerTarget(ref)
	case "addClientAPIKey", "replaceClientAPIKey", "deleteClientAPIKey":
		if req.Action != "addClientAPIKey" && req.Index < 0 || req.Action != "deleteClientAPIKey" && req.SecretHandleID == "" {
			return plan, invalid
		}
		switch req.Action {
		case "addClientAPIKey":
			intent.SecretHandleID = req.SecretHandleID
			plan.Action, summary = "新增客户端 API Key", "使用本次原生窗口录入的 Key，新增推理访问凭据。"
		case "replaceClientAPIKey":
			intent.Index, intent.SecretHandleID = req.Index, req.SecretHandleID
			plan.Action, plan.Irreversible = "替换客户端 API Key", true
			summary = fmt.Sprintf("替换索引 %d 的 Key，旧 Key 将失效。", req.Index)
		case "deleteClientAPIKey":
			intent.Index = req.Index
			plan.Action, plan.Irreversible = "删除客户端 API Key", true
			summary = fmt.Sprintf("删除索引 %d 的 Key，使用该 Key 的客户端将无法继续推理。", req.Index)
		}
		summary += "当前推理会话将失效。"
	case "clearLogs":
		plan.Action, plan.Irreversible = "清空主日志", true
		summary = "删除服务器当前的主日志；不删除单独的错误日志档案。"
	case "distributeCredentialByRef":
		if req.DistributeRef == nil || !validDistributeCredentialRef(*req.DistributeRef) {
			return plan, invalid
		}
		dist := *req.DistributeRef
		dist.ConfirmHandleID = ""
		intent.DistributeRef = &dist
		plan.Action = "加密分发认证凭据 (Patch-by-Ref)"
		summary = fmt.Sprintf("从保险箱 %s/%q 加密分发凭据至 %q（成功后自动重置冷却状态）。", dist.SourceNamespace, dist.SourceRef, dist.CredentialName)
	default:
		return plan, invalid
	}
	// Include the complete typed mutation, epoch and specific opaque secret
	// handles in the signature, without showing values or handles in the dialog.
	b, err := json.Marshal(intent)
	if err != nil || len(b) > 256<<10 {
		return plan, invalid
	}
	plan.Summary = fmt.Sprintf("%s 计划指纹：%x", summary, sha256.Sum256(append([]byte(read.epoch+":"), b...)))
	return plan, nil
}

func (w *CPAAdminWorkspace) beginWriteLocked(ctx context.Context, selectors ...string) (adminRead, error) {
	w.syncSessionLocked()
	if w.snapshot.ReadOnlyLock {
		return adminRead{}, errAdminReadOnlyLocked
	}
	if w.writing || w.refreshing {
		return adminRead{}, errAdminWriteBusy
	}
	read, err := w.beginLocked(ctx, selectors...)
	if err == nil && w.snapshot.ReadOnlyLock {
		// beginLocked may have noticed a new accepted session and relocked.
		return adminRead{}, errAdminReadOnlyLocked
	}
	return read, err
}

func withinAdminLease(ctx context.Context, read adminRead) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(read.lifetime, cancel)
	return ctx, func() { stop(); cancel() }
}

func (w *CPAAdminWorkspace) PromptConfirm(ctx context.Context, owner uintptr, req ConfirmRequest) (ConfirmPromptResult, error) {
	w.mu.Lock()
	read, err := w.beginWriteLocked(ctx, req.selectors()...)
	w.mu.Unlock()
	if err != nil {
		return ConfirmPromptResult{}, err
	}
	if owner == 0 || w.confirm == nil {
		return ConfirmPromptResult{}, errAdminNativeUnavailable
	}
	plan, err := expectedAdminPlan(read, req)
	if err != nil {
		return ConfirmPromptResult{}, err
	}
	prompt, done := withinAdminLease(ctx, read)
	defer done()
	r, err := w.confirm.PromptConfirm(prompt, owner, plan)
	w.mu.Lock()
	defer w.mu.Unlock()
	if stale := w.checkLocked(read); stale != nil {
		return ConfirmPromptResult{}, stale
	}
	if w.snapshot.ReadOnlyLock {
		return ConfirmPromptResult{}, errAdminReadOnlyLocked
	}
	if err != nil || !r.Cancelled && r.HandleID == "" {
		return ConfirmPromptResult{}, errAdminNativeUnavailable
	}
	if r.Cancelled || prompt.Err() != nil {
		return ConfirmPromptResult{Cancelled: true}, nil
	}
	return ConfirmPromptResult{HandleID: r.HandleID, PlanHash: plan.Hash()}, nil
}

func adminSecretTarget(read adminRead, purpose string) string {
	return read.server + " · " + purpose + " (epoch " + read.epoch + ")"
}

func (w *CPAAdminWorkspace) PromptAdminSecret(ctx context.Context, owner uintptr, target string) (ports.SecretInputResult, error) {
	w.mu.Lock()
	read, err := w.beginWriteLocked(ctx)
	w.mu.Unlock()
	if err != nil {
		return ports.SecretInputResult{}, err
	}
	if owner == 0 || w.adminSecret == nil {
		return ports.SecretInputResult{}, errAdminNativeUnavailable
	}
	switch target {
	case adminRuntimeProxy, adminProviderKey, adminProviderProxy, adminClientKey:
	default:
		return ports.SecretInputResult{}, ErrInvalidCPAAdminArgument
	}
	prompt, done := withinAdminLease(ctx, read)
	defer done()
	r, err := w.adminSecret.Prompt(prompt, owner, adminSecretTarget(read, target))
	w.mu.Lock()
	defer w.mu.Unlock()
	if stale := w.checkLocked(read); stale != nil {
		return ports.SecretInputResult{}, stale
	}
	if w.snapshot.ReadOnlyLock {
		return ports.SecretInputResult{}, errAdminReadOnlyLocked
	}
	if err != nil || !r.Cancelled && r.HandleID == "" {
		return ports.SecretInputResult{}, errAdminNativeUnavailable
	}
	if r.Cancelled || prompt.Err() != nil {
		return ports.SecretInputResult{Cancelled: true}, nil
	}
	// Only the opaque handle and a fixed mask cross the renderer boundary.
	return ports.SecretInputResult{HandleID: r.HandleID, Hint: "••••"}, nil
}

func (w *CPAAdminWorkspace) consumeAdminSecret(read adminRead, owner uintptr, purpose, handle string) ([]byte, error) {
	if owner == 0 || w.adminSecret == nil {
		return nil, errAdminNativeUnavailable
	}
	if handle == "" {
		return nil, errAdminSecretHandle
	}
	secret, err := w.adminSecret.Consume(owner, adminSecretTarget(read, purpose), handle)
	if err != nil || len(secret) == 0 {
		clear(secret)
		return nil, errAdminSecretHandle
	}
	return secret, nil
}

type adminWrite struct {
	action, section    string
	quota, credentials bool
	confirm            *ConfirmRequest
	owner              uintptr
	confirmHandle      string
	selectors          []string
	redactedPayload    map[string]any
}

func adminWriteError(err error) error {
	var code adminError
	switch {
	case errors.As(err, &code):
		return code
	case errors.Is(err, cpaadmin.ErrWriteBusy):
		return errAdminWriteBusy
	default:
		return safeAdminError(err)
	}
}

func desiredChangePhase(status string, err error) string {
	if err != nil {
		return "failed"
	}
	switch status {
	case "runtime_verified", "persisted_verified":
		return "verified"
	case "persisted_drift":
		return "drifted"
	default:
		return "submitted"
	}
}

func resolveDesiredChangeNodeID(ctx context.Context, store *storage.ChatStore, preferredID, serverURL string) string {
	if store == nil {
		if preferredID != "" {
			return preferredID
		}
		return "local"
	}
	if preferredID != "" {
		if _, err := store.GetControlNode(ctx, preferredID); err == nil {
			return preferredID
		}
	}
	if serverURL != "" {
		if nodes, err := store.ListControlNodes(ctx); err == nil {
			for _, n := range nodes {
				if n.BaseURL == serverURL {
					return n.NodeID
				}
				if srv, sErr := domain.NewCPAServer(n.BaseURL); sErr == nil && srv.Identifier() == serverURL {
					return n.NodeID
				}
			}
		}
	}
	return "local"
}

func newChangeID() string {
	return "chg-" + strings.ToLower(rand.Text()[:16])
}

func computeIntentPlanHash(nodeID, epoch, action, payloadJSON string) string {
	sum := sha256.Sum256([]byte(nodeID + ":" + epoch + ":" + action + ":" + payloadJSON))
	return hex.EncodeToString(sum[:])
}

func encodeRedactedPayload(action string, payload map[string]any) string {
	doc := make(map[string]any, len(payload)+1)
	maps.Copy(doc, payload)
	doc["action"] = action
	raw, err := json.Marshal(doc)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func toAppWriteOutcome(src cpaadmin.ChangePlanOutcome, changeID, planHash string) WriteOutcome {
	areas := slices.Clone(src.AffectedAreas)
	if areas == nil {
		areas = []string{}
	}
	return WriteOutcome{
		Status:            src.Status,
		PersistedVerified: src.PersistedVerified,
		RuntimeVerified:   src.RuntimeVerified,
		ReadBackSummary:   src.ReadBackSummary,
		AffectedAreas:     areas,
		ChangeID:          changeID,
		PlanHash:          planHash,
		RuntimeEvidence:   string(src.RuntimeEvidence),
		PersistedEvidence: string(src.PersistedEvidence),
	}
}

func toDesiredChangeDTO(ch storage.ControlDesiredChange) DesiredChangeDTO {
	return DesiredChangeDTO{
		ChangeID:          ch.ChangeID,
		NodeID:            ch.NodeID,
		PlanHash:          ch.PlanHash,
		IntentKind:        ch.IntentKind,
		PayloadJSON:       ch.PayloadJSON,
		Phase:             ch.Phase,
		RuntimeEvidence:   ch.RuntimeEvidence,
		PersistedEvidence: ch.PersistedEvidence,
		ErrorCode:         ch.ErrorCode,
		CreatedAt:         ch.CreatedAt,
		UpdatedAt:         ch.UpdatedAt,
	}
}

func resolveVaultCredentialJSON(vault ports.SecretStore, req DistributeCredentialRefRequest) ([]byte, error) {
	if !validDistributeCredentialRef(req) {
		return nil, ErrInvalidCPAAdminArgument
	}
	if vault == nil {
		return nil, errAdminSecretUnavailable
	}
	secretBuf, err := vault.Get(ports.Namespace(req.SourceNamespace), req.SourceRef)
	defer clear(secretBuf)
	if err != nil {
		switch {
		case errors.Is(err, ports.ErrNotFound):
			return nil, errAdminSecretNotFound
		case errors.Is(err, ports.ErrDecryptFailed):
			return nil, errAdminSecretDecrypt
		default:
			return nil, errAdminSecretUnavailable
		}
	}
	trimmed := bytes.TrimSpace(secretBuf)
	if len(trimmed) == 0 || len(trimmed) > 256<<10 {
		return nil, ErrInvalidCPAAdminArgument
	}

	if json.Valid(trimmed) {
		var doc map[string]any
		if json.Unmarshal(trimmed, &doc) == nil && doc != nil {
			if len(doc) == 0 {
				return nil, ErrInvalidCPAAdminArgument
			}
			if req.Provider != "" {
				if _, hasType := doc["type"]; !hasType {
					if _, hasProv := doc["provider"]; !hasProv {
						doc["type"] = req.Provider
					}
				}
			}
			payloadBuf, mErr := json.Marshal(doc)
			clear(secretBuf)
			if mErr != nil || len(payloadBuf) > 256<<10 {
				clear(payloadBuf)
				return nil, ErrInvalidCPAAdminArgument
			}
			return payloadBuf, nil
		}
	}

	if len(trimmed) > 4096 || !utf8.Valid(trimmed) || bytes.IndexFunc(trimmed, unicode.IsControl) >= 0 {
		return nil, ErrInvalidCPAAdminArgument
	}
	prov := req.Provider
	if prov == "" {
		prov = "api_key"
	}
	doc := map[string]string{
		"type":    prov,
		"api_key": string(trimmed),
	}
	clear(secretBuf)
	payloadBuf, mErr := json.Marshal(doc)
	if mErr != nil {
		clear(payloadBuf)
		return nil, ErrInvalidCPAAdminArgument
	}
	return payloadBuf, nil
}

func runAdminWrite[T any](ctx context.Context, w *CPAAdminWorkspace, op adminWrite, call func(adminRead, string, string) (T, cpaadmin.ChangePlanOutcome, error)) (T, error) {
	var zero T
	w.mu.Lock()
	read, err := w.beginWriteLocked(ctx, op.selectors...)
	if err != nil {
		w.mu.Unlock()
		return zero, err
	}
	risk := "L2"
	payloadJSON := encodeRedactedPayload(op.action, op.redactedPayload)
	planHash := computeIntentPlanHash(read.nodeID, read.epoch, op.action, payloadJSON)
	if op.confirm != nil {
		risk = "L3"
		plan, err := expectedAdminPlan(read, *op.confirm)
		if err == nil {
			planHash = plan.Hash()
			switch {
			case w.confirm == nil || op.owner == 0:
				err = errAdminNativeUnavailable
			case op.confirmHandle == "" || w.confirm.ConsumeConfirm(op.owner, planHash, op.confirmHandle) != nil:
				err = errAdminConfirmHandle
			}
		}
		if err != nil {
			w.recordLocked(op.action, op.section, risk, "failed", err.Error(), time.Now().UTC())
			w.mu.Unlock()
			return zero, err
		}
	}
	changeID := newChangeID()
	ctrlStore := w.controlStore
	w.writing = true
	draft := w.snapshot
	draft.SectionErrors = maps.Clone(draft.SectionErrors)
	w.mu.Unlock()

	targetControlNodeID := resolveDesiredChangeNodeID(ctx, ctrlStore, read.nodeID, read.server)
	if ctrlStore != nil {
		_ = ctrlStore.UpsertControlDesiredChange(ctx, storage.ControlDesiredChange{
			ChangeID:          changeID,
			NodeID:            targetControlNodeID,
			PlanHash:          planHash,
			IntentKind:        op.action,
			PayloadJSON:       payloadJSON,
			Phase:             "planned",
			RuntimeEvidence:   string(cpaadmin.EvidenceUnverified),
			PersistedEvidence: string(cpaadmin.EvidenceUnverified),
		})
	}

	value, outcome, err := call(read, changeID, planHash)
	err = adminWriteError(err)
	status, code := outcome.Status, ""
	rEv := string(outcome.RuntimeEvidence)
	pEv := string(outcome.PersistedEvidence)
	if err != nil {
		status, code = "failed", err.Error()
		if rEv == "" {
			rEv = string(cpaadmin.EvidenceUnverified)
		}
		if pEv == "" {
			pEv = string(cpaadmin.EvidenceUnverified)
		}
	}
	if ctrlStore != nil {
		_ = ctrlStore.UpdateControlDesiredChangeEvidence(ctx, changeID, desiredChangePhase(status, err), rEv, pEv, code)
	}
	if err == nil {
		// Apply epoch-scoped invalidations even if an acknowledged write's
		// readback was inconclusive. Never update a replacement session.
		if op.credentials {
			w.conn.BumpCredentialRevision(read.epoch)
		}
		if op.quota {
			w.conn.TriggerQuotaRefresh(read.epoch)
		}
		if ValidCPAAdminSection(op.section) {
			r := adminRefresh{ctx: ctx, errors: draft.SectionErrors}
			refreshAdminSection(&r, read.client, op.section, &draft)
			if r.succeeded > 0 {
				now := time.Now().UTC()
				draft.LastLoadedAt = stamp(&now)
			}
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if stale := w.checkLocked(read); stale != nil {
		return zero, stale
	}
	w.writing = false
	if err == nil {
		draft.ReadOnlyLock, draft.RecentOps = w.snapshot.ReadOnlyLock, w.snapshot.RecentOps
		w.snapshot = draft
	}
	w.recordLocked(op.action, op.section, risk, status, code, time.Now().UTC(), changeID, planHash, rEv, pEv)
	return value, err
}

func runAdminOutcome(ctx context.Context, w *CPAAdminWorkspace, op adminWrite, call func(adminRead) (cpaadmin.ChangePlanOutcome, error)) (WriteOutcome, error) {
	return runAdminWrite(ctx, w, op, func(read adminRead, changeID, planHash string) (WriteOutcome, cpaadmin.ChangePlanOutcome, error) {
		out, err := call(read)
		return toAppWriteOutcome(out, changeID, planHash), out, err
	})
}

func confirmedWrite(req ConfirmRequest, owner uintptr, handle, section string) adminWrite {
	return adminWrite{action: req.Action, section: section, confirm: &req, owner: owner, confirmHandle: handle, selectors: req.selectors()}
}

func (w *CPAAdminWorkspace) SetAuthFileStatus(ctx context.Context, name, authIndex string, disabled bool) (WriteOutcome, error) {
	op := adminWrite{
		action:          "setAuthFileStatus",
		section:         "accounts",
		quota:           true,
		selectors:       []string{name, authIndex},
		redactedPayload: map[string]any{"name": name, "authIndex": authIndex, "disabled": disabled},
	}
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		return read.client.SetAuthFileStatusPlan(ctx, name, authIndex, disabled)
	})
}

func (w *CPAAdminWorkspace) PatchAuthFileFields(ctx context.Context, name string, patch cpaadmin.AuthFileFieldsPatch) (WriteOutcome, error) {
	op := adminWrite{
		action:          "patchAuthFileFields",
		section:         "accounts",
		selectors:       []string{name},
		redactedPayload: map[string]any{"name": name, "patch": patch},
	}
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		return read.client.PatchAuthFileFieldsPlan(ctx, name, patch)
	})
}

func (w *CPAAdminWorkspace) RefreshAuthFile(ctx context.Context, owner uintptr, name, authIndex string, all bool, confirmHandleID string) (RefreshAuthResult, error) {
	op := confirmedWrite(ConfirmRequest{Action: "refreshAuthFile", Name: name, AuthIndex: authIndex, All: all}, owner, confirmHandleID, "accounts")
	op.quota = true
	op.redactedPayload = map[string]any{"name": name, "authIndex": authIndex, "all": all}
	return runAdminWrite(ctx, w, op, func(read adminRead, changeID, planHash string) (RefreshAuthResult, cpaadmin.ChangePlanOutcome, error) {
		out, err := read.client.RefreshAuthFilePlan(ctx, name, authIndex, all)
		return RefreshAuthResult{
			WriteOutcome: toAppWriteOutcome(out.ChangePlanOutcome, changeID, planHash),
			Succeeded:    out.Succeeded,
			Failed:       out.Failed,
		}, out.ChangePlanOutcome, err
	})
}

func (w *CPAAdminWorkspace) ResetQuota(ctx context.Context, owner uintptr, authIndex, pluginID, confirmHandleID string) (WriteOutcome, error) {
	op := confirmedWrite(ConfirmRequest{Action: "resetQuota", AuthIndex: authIndex, PluginID: pluginID}, owner, confirmHandleID, "accounts")
	op.quota = true
	op.redactedPayload = map[string]any{"authIndex": authIndex, "pluginId": pluginID}
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		return read.client.ResetQuotaPlan(ctx, authIndex, pluginID)
	})
}

func (w *CPAAdminWorkspace) UpdateRuntimeSetting(ctx context.Context, owner uintptr, req RuntimeSettingUpdateRequest) (WriteOutcome, error) {
	op := adminWrite{action: "updateRuntimeSetting", section: "config"}
	if runtimeNeedsConfirm(req) {
		op = confirmedWrite(ConfirmRequest{Action: op.action, RuntimeSetting: &req}, owner, req.ConfirmHandleID, op.section)
	}
	redacted := map[string]any{
		"key":        req.Key,
		"clearProxy": req.ClearProxy,
		"hasSecret":  req.SecretHandleID != "",
	}
	if req.Key != adminRuntimeProxy && req.SecretHandleID == "" {
		redacted["value"] = req.Value
	}
	op.redactedPayload = redacted
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		if !validRuntimeUpdate(req) {
			return cpaadmin.ChangePlanOutcome{}, ErrInvalidCPAAdminArgument
		}
		var secret []byte
		if req.SecretHandleID != "" {
			var err error
			secret, err = w.consumeAdminSecret(read, owner, adminRuntimeProxy, req.SecretHandleID)
			if err != nil {
				return cpaadmin.ChangePlanOutcome{}, err
			}
			defer clear(secret)
		}
		return read.client.UpdateRuntimeSettingPlan(ctx, req.Key, req.Value, secret)
	})
}

func (w *CPAAdminWorkspace) PatchProvider(ctx context.Context, owner uintptr, req ProviderPatchRequest) (WriteOutcome, error) {
	op := adminWrite{action: "patchProvider", section: "providers", selectors: []string{req.Ref.MatchName}}
	if providerNeedsConfirm(req) {
		op = confirmedWrite(ConfirmRequest{Action: op.action, ProviderPatch: &req}, owner, req.ConfirmHandleID, op.section)
	}
	op.redactedPayload = map[string]any{
		"pool":        req.Ref.Pool,
		"index":       req.Ref.Index,
		"matchName":   req.Ref.MatchName,
		"hasNewKey":   req.NewAPIKeyHandleID != "",
		"hasNewProxy": req.NewProxyURLHandleID != "",
	}
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		ref := req.Ref
		if !normalizeProviderRef(&ref) {
			return cpaadmin.ChangePlanOutcome{}, ErrInvalidCPAAdminArgument
		}
		var key, proxy []byte
		var err error
		if req.NewAPIKeyHandleID != "" {
			key, err = w.consumeAdminSecret(read, owner, adminProviderKey, req.NewAPIKeyHandleID)
			if err != nil {
				return cpaadmin.ChangePlanOutcome{}, err
			}
			defer clear(key)
		}
		if req.NewProxyURLHandleID != "" {
			proxy, err = w.consumeAdminSecret(read, owner, adminProviderProxy, req.NewProxyURLHandleID)
			if err != nil {
				return cpaadmin.ChangePlanOutcome{}, err
			}
			defer clear(proxy)
		}
		return read.client.PatchProviderPlan(ctx, ref, req.Patch, key, proxy)
	})
}

func (w *CPAAdminWorkspace) DeleteProvider(ctx context.Context, owner uintptr, ref cpaadmin.ResourceRef, confirmHandleID string) (WriteOutcome, error) {
	op := confirmedWrite(ConfirmRequest{Action: "deleteProvider", ProviderRef: &ref}, owner, confirmHandleID, "providers")
	op.redactedPayload = map[string]any{"pool": ref.Pool, "index": ref.Index, "matchName": ref.MatchName}
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		normalizeProviderRef(&ref) // The confirmation plan already validated this ref.
		return read.client.DeleteProviderPlan(ctx, ref)
	})
}

func (w *CPAAdminWorkspace) AddClientAPIKey(ctx context.Context, owner uintptr, secretHandleID, confirmHandleID string) (WriteOutcome, error) {
	return w.writeClientKey(ctx, owner, ConfirmRequest{Action: "addClientAPIKey", SecretHandleID: secretHandleID}, confirmHandleID)
}

func (w *CPAAdminWorkspace) ReplaceClientAPIKey(ctx context.Context, owner uintptr, index int, secretHandleID, confirmHandleID string) (WriteOutcome, error) {
	return w.writeClientKey(ctx, owner, ConfirmRequest{Action: "replaceClientAPIKey", Index: index, SecretHandleID: secretHandleID}, confirmHandleID)
}

func (w *CPAAdminWorkspace) DeleteClientAPIKey(ctx context.Context, owner uintptr, index int, confirmHandleID string) (WriteOutcome, error) {
	return w.writeClientKey(ctx, owner, ConfirmRequest{Action: "deleteClientAPIKey", Index: index}, confirmHandleID)
}

func (w *CPAAdminWorkspace) writeClientKey(ctx context.Context, owner uintptr, req ConfirmRequest, confirmHandleID string) (WriteOutcome, error) {
	op := confirmedWrite(req, owner, confirmHandleID, "providers")
	op.credentials = true
	op.redactedPayload = map[string]any{"index": req.Index, "hasSecret": req.SecretHandleID != ""}
	return runAdminOutcome(ctx, w, op, func(read adminRead) (cpaadmin.ChangePlanOutcome, error) {
		if req.Action == "deleteClientAPIKey" {
			return read.client.DeleteClientAPIKeyPlan(ctx, req.Index)
		}
		secret, err := w.consumeAdminSecret(read, owner, adminClientKey, req.SecretHandleID)
		if err != nil {
			return cpaadmin.ChangePlanOutcome{}, err
		}
		defer clear(secret)
		if req.Action == "addClientAPIKey" {
			return read.client.AddClientAPIKeyPlan(ctx, secret)
		}
		return read.client.ReplaceClientAPIKeyPlan(ctx, req.Index, secret)
	})
}

func (w *CPAAdminWorkspace) ClearLogs(ctx context.Context, owner uintptr, confirmHandleID string) (ClearLogsResult, error) {
	op := confirmedWrite(ConfirmRequest{Action: "clearLogs"}, owner, confirmHandleID, "logs")
	op.redactedPayload = map[string]any{}
	return runAdminWrite(ctx, w, op, func(read adminRead, changeID, planHash string) (ClearLogsResult, cpaadmin.ChangePlanOutcome, error) {
		out, err := read.client.ClearLogsPlan(ctx)
		return ClearLogsResult{
			WriteOutcome: toAppWriteOutcome(out.ChangePlanOutcome, changeID, planHash),
			Removed:      out.Removed,
		}, out.ChangePlanOutcome, err
	})
}

// DistributeCredentialByRef resolves an encrypted credential reference directly
// from SecretStore (ports.SubAuth or ports.NodeSecret) after consuming a one-time
// L3 ConfirmHandle, uploads/patches it onto /v8/management/credentials, and
// automatically chains POST /v8/management/routing/cooldown/reset.
func (w *CPAAdminWorkspace) DistributeCredentialByRef(ctx context.Context, owner uintptr, req DistributeCredentialRefRequest) (DistributeCredentialResult, error) {
	op := confirmedWrite(ConfirmRequest{Action: "distributeCredentialByRef", DistributeRef: &req}, owner, req.ConfirmHandleID, "accounts")
	op.quota = true
	op.redactedPayload = map[string]any{
		"sourceNamespace": req.SourceNamespace,
		"sourceRef":       req.SourceRef,
		"credentialName":  req.CredentialName,
		"provider":        req.Provider,
		"authIndex":       req.AuthIndex,
	}
	return runAdminWrite(ctx, w, op, func(read adminRead, changeID, planHash string) (DistributeCredentialResult, cpaadmin.ChangePlanOutcome, error) {
		w.mu.Lock()
		vault := w.vault
		w.mu.Unlock()

		payloadBuf, err := resolveVaultCredentialJSON(vault, req)
		if err != nil {
			return DistributeCredentialResult{}, cpaadmin.ChangePlanOutcome{}, err
		}
		defer clear(payloadBuf)

		out, err := read.client.DistributeCredential(ctx, req.CredentialName, req.AuthIndex, payloadBuf)
		clear(payloadBuf)
		targetID := req.TargetNodeID
		if targetID == "" {
			targetID = read.nodeID
		}
		return DistributeCredentialResult{
			WriteOutcome:      toAppWriteOutcome(out.ChangePlanOutcome, changeID, planHash),
			TargetNodeID:      targetID,
			CredentialName:    out.CredentialName,
			ResolvedAuthIndex: out.ResolvedAuthIndex,
			CooldownReset:     out.CooldownReset,
		}, out.ChangePlanOutcome, err
	})
}

func (w *CPAAdminWorkspace) ListDesiredChanges(ctx context.Context) ([]DesiredChangeDTO, error) {
	w.mu.Lock()
	ctrlStore := w.controlStore
	nodeID := w.nodeID
	w.mu.Unlock()
	if ctrlStore == nil {
		return []DesiredChangeDTO{}, nil
	}
	filterID := ""
	if nodeID != "" {
		if _, err := ctrlStore.GetControlNode(ctx, nodeID); err == nil {
			filterID = nodeID
		}
	}
	rows, err := ctrlStore.ListControlDesiredChanges(ctx, filterID)
	if err != nil {
		return nil, safeAdminError(err)
	}
	out := make([]DesiredChangeDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toDesiredChangeDTO(r))
	}
	return out, nil
}

// ReconcileRuntimeSettingChange re-evaluates a recorded runtime-setting change plan
// against fresh dual-axis read-backs (e.g. detecting external config.yaml drift).
func (w *CPAAdminWorkspace) ReconcileRuntimeSettingChange(ctx context.Context, changeID string) (WriteOutcome, error) {
	if !safeConfirmText(changeID, 128) {
		return WriteOutcome{}, ErrInvalidCPAAdminArgument
	}
	w.mu.Lock()
	ctrlStore := w.controlStore
	read, err := w.beginLocked(ctx)
	w.mu.Unlock()
	if err != nil {
		return WriteOutcome{}, err
	}
	if ctrlStore == nil {
		return WriteOutcome{}, ErrInvalidCPAAdminArgument
	}
	ch, err := ctrlStore.GetControlDesiredChange(ctx, changeID)
	if err != nil {
		return WriteOutcome{}, safeAdminError(err)
	}
	var payload struct {
		Key        string `json:"key"`
		Value      any    `json:"value"`
		ClearProxy bool   `json:"clearProxy"`
		HasSecret  bool   `json:"hasSecret"`
	}
	if json.Unmarshal([]byte(ch.PayloadJSON), &payload) != nil || payload.Key == "" || payload.HasSecret {
		return WriteOutcome{}, ErrInvalidCPAAdminArgument
	}
	previouslyVerified := ch.PersistedEvidence == string(cpaadmin.EvidenceMatched) ||
		ch.Phase == "verified" || ch.Phase == "runtime_verified" || ch.Phase == "persisted_verified"
	rEv, pEv := read.client.InspectRuntimeSettingEvidence(ctx, payload.Key, payload.ClearProxy, payload.Value)
	out := cpaadmin.ReconcileDualEvidence(previouslyVerified, rEv, pEv, "config")
	_ = ctrlStore.UpdateControlDesiredChangeEvidence(ctx, changeID, desiredChangePhase(out.Status, nil), string(out.RuntimeEvidence), string(out.PersistedEvidence), "")
	return toAppWriteOutcome(out, changeID, ch.PlanHash), nil
}
