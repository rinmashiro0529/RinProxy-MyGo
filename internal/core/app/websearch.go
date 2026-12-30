package app

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
)

type WebSearchProviderDTO struct {
	ID              string   `json:"id"`
	DisplayName     string   `json:"displayName"`
	Capabilities    []string `json:"capabilities"`
	NeedsKey        bool     `json:"needsKey"`
	SupportsRecency bool     `json:"supportsRecency"`
	LegacyV1        bool     `json:"legacyV1"`
	Status          string   `json:"status"`
	Hint            string   `json:"hint"`
	CooldownUntil   int64    `json:"cooldownUntil"`
}

type WebSearchTestResultDTO struct {
	Provider    string `json:"provider"`
	Reason      string `json:"reason"`
	SourceCount int    `json:"sourceCount"`
	ElapsedMs   int64  `json:"elapsedMs"`
	CostMicros  *int64 `json:"costMicros,omitempty"`
}

type WebSearchConfigDTO struct {
	Revision    string   `json:"revision"`
	Mode        string   `json:"mode"`
	MaxRounds   int      `json:"maxRounds"`
	SearchChain []string `json:"searchChain"`
	FetchChain  []string `json:"fetchChain"`
	Configured  bool     `json:"configured"`
}

type SaveWebSearchConfigRequest struct {
	ExpectedRevision string   `json:"expectedRevision"`
	Mode             string   `json:"mode"`
	MaxRounds        int      `json:"maxRounds"`
	SearchChain      []string `json:"searchChain"`
	FetchChain       []string `json:"fetchChain"`
}

type WebSearchConfigStore interface {
	ReadWebSearchConfig(context.Context) (storage.WebSearchConfig, bool, error)
	SaveWebSearchConfig(context.Context, storage.WebSearchConfig, int64) (storage.WebSearchConfig, error)
}

var (
	ErrInvalidWebSearchProvider = errors.New("invalidWebSearchProvider")
	ErrInvalidWebSearchKey      = errors.New("invalidWebSearchKey")
	ErrWebSearchUnavailable     = errors.New("webSearchUnavailable")
	ErrInvalidWebSearchConfig   = errors.New("invalidWebSearchConfig")
	ErrWebSearchConfigConflict  = errors.New("webSearchConfigConflict")
)

type WebSearchWorkspace struct {
	vault ports.SecretStore
	input ports.NativeSecretInput
	wire  http.RoundTripper
	now   func() time.Time

	hooksMu      sync.RWMutex
	cooldownOf   func(string) time.Time
	onKeyChanged func(string)
	configMu     sync.RWMutex
	configStore  WebSearchConfigStore
}

func NewWebSearchWorkspace(vault ports.SecretStore, input ports.NativeSecretInput, wire http.RoundTripper, now func() time.Time) *WebSearchWorkspace {
	if now == nil {
		now = time.Now
	}
	return &WebSearchWorkspace{vault: vault, input: input, wire: wire, now: now}
}

func (w *WebSearchWorkspace) SetHooks(cooldownOf func(string) time.Time, onKeyChanged func(string)) {
	w.hooksMu.Lock()
	w.cooldownOf = cooldownOf
	w.onKeyChanged = onKeyChanged
	w.hooksMu.Unlock()
}

func (w *WebSearchWorkspace) hooks() (func(string) time.Time, func(string)) {
	w.hooksMu.RLock()
	defer w.hooksMu.RUnlock()
	return w.cooldownOf, w.onKeyChanged
}

func (w *WebSearchWorkspace) SetConfigStore(store WebSearchConfigStore) {
	w.configMu.Lock()
	w.configStore = store
	w.configMu.Unlock()
}

func (w *WebSearchWorkspace) config() WebSearchConfigStore {
	w.configMu.RLock()
	defer w.configMu.RUnlock()
	return w.configStore
}

func webSearchTarget(desc websearch.Descriptor) string {
	return desc.DisplayName + " (" + desc.Endpoint + ")"
}

func (w *WebSearchWorkspace) project(desc websearch.Descriptor, at time.Time) WebSearchProviderDTO {
	capabilities := make([]string, 0, len(desc.Capabilities))
	for _, capability := range desc.Capabilities {
		capabilities = append(capabilities, string(capability))
	}
	out := WebSearchProviderDTO{
		ID:              desc.ID,
		DisplayName:     desc.DisplayName,
		Capabilities:    capabilities,
		NeedsKey:        desc.NeedsKey,
		SupportsRecency: desc.Supports.Recency,
		LegacyV1:        desc.LegacyV1,
		Status:          "notConfigured",
	}
	if !desc.NeedsKey {
		out.Status = "configured"
		return out
	}
	if w.vault == nil {
		out.Status = "vaultUnavailable"
		return out
	}
	raw, err := w.vault.Get(ports.Search, desc.ID)
	defer clear(raw)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return out
	case err != nil:
		out.Status = "vaultUnavailable"
		return out
	}
	key, reason := websearch.ValidateKey(raw)
	switch reason {
	case websearch.ReasonNotConfigured:
		return out
	case websearch.ReasonCompleted:
		out.Status = "configured"
	default:
		out.Status = "vaultUnavailable"
		return out
	}
	runes := []rune(key)
	out.Hint = "••••"
	if len(runes) >= 12 {
		out.Hint += string(runes[len(runes)-4:])
	}
	cooldownOf, _ := w.hooks()
	if cooldownOf != nil {
		if until := cooldownOf(desc.ID); until.After(at) {
			out.Status = "cooldown"
			out.CooldownUntil = until.UnixMilli()
		}
	}
	return out
}

func (w *WebSearchWorkspace) ListProviders() []WebSearchProviderDTO {
	descriptors := websearch.DefaultRegistry().RouteProviders()
	out := make([]WebSearchProviderDTO, 0, len(descriptors))
	at := w.now()
	for _, desc := range descriptors {
		out = append(out, w.project(desc, at))
	}
	return out
}

func copyWebSearchChain(chain []string) []string {
	out := slices.Clone(chain)
	if out == nil {
		out = []string{}
	}
	return out
}

func webSearchConfigProjection(cfg storage.WebSearchConfig, configured bool) WebSearchConfigDTO {
	return WebSearchConfigDTO{
		Revision:    strconv.FormatInt(cfg.Revision, 10),
		Mode:        cfg.Mode,
		MaxRounds:   cfg.MaxRounds,
		SearchChain: copyWebSearchChain(cfg.SearchChain),
		FetchChain:  copyWebSearchChain(cfg.FetchChain),
		Configured:  configured,
	}
}

func validWebSearchChain(chain []string, capability websearch.Capability) bool {
	providers := websearch.DefaultRegistry().RouteProviders()
	for _, id := range chain {
		valid := false
		for _, desc := range providers {
			if desc.ID == id {
				valid = slices.Contains(desc.Capabilities, capability)
				break
			}
		}
		if !valid {
			return false
		}
	}
	return true
}

func parseWebSearchRevision(text string) (int64, bool) {
	if text == "" {
		return 0, false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil
}

func (w *WebSearchWorkspace) GetConfig(ctx context.Context) (WebSearchConfigDTO, error) {
	store := w.config()
	if store == nil {
		return WebSearchConfigDTO{}, ErrWebSearchUnavailable
	}
	cfg, found, err := store.ReadWebSearchConfig(ctx)
	if err != nil {
		return WebSearchConfigDTO{}, err
	}
	if !found {
		return WebSearchConfigDTO{Revision: "0", Mode: storage.DefaultWebSearchMode, MaxRounds: storage.DefaultWebSearchMaxRounds, SearchChain: []string{}, FetchChain: []string{}, Configured: false}, nil
	}
	return webSearchConfigProjection(cfg, true), nil
}

func (w *WebSearchWorkspace) SaveConfig(ctx context.Context, req SaveWebSearchConfigRequest) (WebSearchConfigDTO, error) {
	store := w.config()
	if store == nil {
		return WebSearchConfigDTO{}, ErrWebSearchUnavailable
	}
	if (req.Mode != "quick" && req.Mode != "agent") || req.MaxRounds < 1 || req.MaxRounds > 10 ||
		!validWebSearchChain(req.SearchChain, websearch.CapSearch) || !validWebSearchChain(req.FetchChain, websearch.CapFetch) {
		return WebSearchConfigDTO{}, ErrInvalidWebSearchConfig
	}
	expected, ok := parseWebSearchRevision(req.ExpectedRevision)
	if !ok {
		return WebSearchConfigDTO{}, ErrInvalidWebSearchConfig
	}
	saved, err := store.SaveWebSearchConfig(ctx, storage.WebSearchConfig{
		Mode:        req.Mode,
		MaxRounds:   req.MaxRounds,
		SearchChain: copyWebSearchChain(req.SearchChain),
		FetchChain:  copyWebSearchChain(req.FetchChain),
	}, expected)
	if errors.Is(err, storage.ErrConflict) {
		return WebSearchConfigDTO{}, ErrWebSearchConfigConflict
	}
	if errors.Is(err, storage.ErrInvalid) {
		return WebSearchConfigDTO{}, ErrInvalidWebSearchConfig
	}
	if err != nil {
		return WebSearchConfigDTO{}, err
	}
	return webSearchConfigProjection(saved, true), nil
}

func (w *WebSearchWorkspace) PromptKey(ctx context.Context, owner uintptr, providerID string) (ports.SecretInputResult, error) {
	desc, ok := websearch.Lookup(providerID)
	if !ok {
		return ports.SecretInputResult{}, ErrInvalidWebSearchProvider
	}
	if w.input == nil {
		return ports.SecretInputResult{}, ErrWebSearchUnavailable
	}
	result, err := w.input.Prompt(ctx, owner, webSearchTarget(desc))
	if err != nil {
		return ports.SecretInputResult{}, ErrWebSearchUnavailable
	}
	return result, nil
}

func (w *WebSearchWorkspace) SaveKey(owner uintptr, providerID, handleID string) (WebSearchProviderDTO, error) {
	desc, ok := websearch.Lookup(providerID)
	if !ok {
		return WebSearchProviderDTO{}, ErrInvalidWebSearchProvider
	}
	if w.input == nil || w.vault == nil {
		return WebSearchProviderDTO{}, ErrWebSearchUnavailable
	}
	raw, err := w.input.Consume(owner, webSearchTarget(desc), handleID)
	defer clear(raw)
	if err != nil {
		return WebSearchProviderDTO{}, ErrWebSearchUnavailable
	}
	key, reason := websearch.ValidateKey(raw)
	if reason != websearch.ReasonCompleted {
		return WebSearchProviderDTO{}, ErrInvalidWebSearchKey
	}
	keyBytes := []byte(key)
	defer clear(keyBytes)
	if err := w.vault.Put(ports.Search, providerID, keyBytes); err != nil {
		return WebSearchProviderDTO{}, ErrWebSearchUnavailable
	}
	_, onKeyChanged := w.hooks()
	if onKeyChanged != nil {
		onKeyChanged(providerID)
	}
	return w.project(desc, w.now()), nil
}

func (w *WebSearchWorkspace) ClearKey(providerID string) (WebSearchProviderDTO, error) {
	desc, ok := websearch.Lookup(providerID)
	if !ok {
		return WebSearchProviderDTO{}, ErrInvalidWebSearchProvider
	}
	if w.vault == nil {
		return WebSearchProviderDTO{}, ErrWebSearchUnavailable
	}
	if err := w.vault.Delete(ports.Search, providerID); err != nil && !errors.Is(err, ports.ErrNotFound) {
		return WebSearchProviderDTO{}, ErrWebSearchUnavailable
	}
	_, onKeyChanged := w.hooks()
	if onKeyChanged != nil {
		onKeyChanged(providerID)
	}
	return w.project(desc, w.now()), nil
}

func (w *WebSearchWorkspace) TestProvider(ctx context.Context, providerID string) (WebSearchTestResultDTO, error) {
	if _, ok := websearch.Lookup(providerID); !ok {
		return WebSearchTestResultDTO{}, ErrInvalidWebSearchProvider
	}
	outcome := websearch.SearchOnce(ctx, providerID, websearch.SearchQuery{Text: "OpenAI", Max: websearch.DefaultMaxResults}, w.vault, w.wire)
	var cost *int64
	if outcome.CostMicros != nil {
		value := *outcome.CostMicros
		cost = &value
	}
	return WebSearchTestResultDTO{
		Provider:    outcome.Provider,
		Reason:      string(outcome.Reason),
		SourceCount: len(outcome.Sources),
		ElapsedMs:   outcome.Elapsed.Milliseconds(),
		CostMicros:  cost,
	}, nil
}
