package cpasdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/ports"
)

var _ ports.CPASDKDriver = (*Driver)(nil)

// Driver implements ports.CPASDKDriver using only public CLIProxyAPI/v8/sdk
// packages (sdk/httptransport) and enforces zero inner sleeping retries with
// strict per-outbound-HTTP RetryBudget and PublishBarrier accounting.
type Driver struct {
	mu          sync.RWMutex
	cfg         RuntimeConfig
	baseClient  *http.Client
	credentials []CredentialRecord
	models      []string
	ready       bool
	closed      bool
}

// NewDriver constructs a Driver with RequestRetry and MaxRetryInterval locked to 0.
func NewDriver(cfg RuntimeConfig) (*Driver, error) {
	norm := NormalizeConfig(cfg)
	if norm.UpstreamBaseURL != "" {
		u, err := url.Parse(norm.UpstreamBaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("cpasdk: invalid upstream base URL %q", norm.UpstreamBaseURL)
		}
	}

	client := norm.HTTPClient
	if client == nil {
		client = &http.Client{Transport: http.DefaultTransport}
	}

	d := &Driver{
		cfg:        norm,
		baseClient: client,
		models:     dedupeSortedStrings(norm.Models),
	}
	d.recomputeReadyLocked()
	return d, nil
}

func (d *Driver) recomputeReadyLocked() {
	if d.closed {
		d.ready = false
		return
	}
	if d.cfg.RequestRetry != 0 || d.cfg.MaxRetryInterval != 0 {
		d.ready = false
		return
	}
	hasEndpoint := d.cfg.UpstreamBaseURL != "" || d.cfg.ExecutorWrapper != nil
	if !hasEndpoint {
		for _, c := range d.credentials {
			if !c.Disabled && strings.TrimSpace(c.BaseURL) != "" {
				hasEndpoint = true
				break
			}
		}
	}
	d.ready = hasEndpoint
}

func (d *Driver) Name() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.cfg.Name
}

func (d *Driver) Ready() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.ready && !d.closed
}

// EffectiveRetryPolicy exposes the locked inner retry settings (always 0, 0).
func (d *Driver) EffectiveRetryPolicy() (requestRetry int, maxRetryInterval int) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.cfg.RequestRetry, d.cfg.MaxRetryInterval
}

func (d *Driver) Models(ctx context.Context) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if !d.ready || d.closed {
		d.mu.RUnlock()
		return nil, ports.ErrDriverNotReady
	}
	loader := d.cfg.ModelLoader
	cached := append([]string(nil), d.models...)
	upstream := d.cfg.UpstreamBaseURL
	apiKey := d.cfg.APIKey
	client := d.baseClient
	d.mu.RUnlock()

	if loader != nil {
		loaded, err := loader(ctx)
		if err != nil {
			return nil, err
		}
		return dedupeSortedStrings(loaded), nil
	}
	if len(cached) > 0 || upstream == "" {
		return cached, nil
	}
	return fetchModelsFromUpstream(ctx, client, upstream, apiKey)
}

func (d *Driver) ReloadCredentials(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return ports.ErrDriverNotReady
	}
	loader := d.cfg.CredentialLoader
	authDir := d.cfg.AuthDir
	staticModels := append([]string(nil), d.cfg.Models...)
	d.mu.RUnlock()

	var loaded []CredentialRecord
	var err error
	if loader != nil {
		loaded, err = loader(ctx)
		if err != nil {
			return err
		}
	} else if authDir != "" {
		loaded, err = scanAuthDirMetadata(authDir)
		if err != nil {
			return err
		}
	}

	mergedModels := append([]string(nil), staticModels...)
	for _, rec := range loaded {
		if !rec.Disabled {
			mergedModels = append(mergedModels, rec.Models...)
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ports.ErrDriverNotReady
	}
	d.credentials = loaded
	d.models = dedupeSortedStrings(mergedModels)
	d.recomputeReadyLocked()
	return nil
}

func (d *Driver) Execute(
	ctx context.Context,
	req ports.GatewayExecuteRequest,
	budget *ports.RetryBudget,
	barrier *ports.PublishBarrier,
) (ports.GatewayExecuteResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.mu.RLock()
	if !d.ready || d.closed {
		d.mu.RUnlock()
		return ports.GatewayExecuteResponse{}, ports.ErrDriverNotReady
	}
	baseURL, apiKey, providerID, accountID := d.resolveTargetLocked(req.Model)
	baseClient := d.baseClient
	wrapper := d.cfg.ExecutorWrapper
	extraHeaders := d.cfg.ExtraHeaders.Clone()
	d.mu.RUnlock()

	// Pre-flight fast-fail before constructing outbound HTTP request.
	// Actual atomic slot consumption happens strictly inside BudgetGuardRoundTripper.
	if barrier != nil && barrier.Published() {
		return ports.GatewayExecuteResponse{}, ports.ErrReplayAfterPublish
	}
	if budget != nil && budget.Remaining() <= 0 {
		return ports.GatewayExecuteResponse{}, ports.ErrRetryBudgetExhausted
	}

	targetURL, err := buildOutboundURL(baseURL, req.Path, req.RawQuery)
	if err != nil {
		return ports.GatewayExecuteResponse{}, err
	}
	method := strings.TrimSpace(req.Method)
	if method == "" {
		method = http.MethodPost
	}

	execCtx, tracker := AttachBudgetGuard(ctx, budget, barrier)
	httpReq, err := http.NewRequestWithContext(execCtx, method, targetURL, req.Body)
	if err != nil {
		return ports.GatewayExecuteResponse{}, err
	}
	if req.ContentLength > 0 {
		httpReq.ContentLength = req.ContentLength
	}

	copyRequestHeaders(httpReq.Header, req.Headers)
	for k, vals := range extraHeaders {
		if httpReq.Header.Get(k) == "" {
			for _, v := range vals {
				httpReq.Header.Add(k, v)
			}
		}
	}
	applyUpstreamAuthHeader(httpReq.Header, req.Protocol, apiKey)
	if req.RequestID != "" && httpReq.Header.Get("X-Request-Id") == "" {
		httpReq.Header.Set("X-Request-Id", req.RequestID)
	}

	decoratedClient := DecorateClient(execCtx, baseClient)
	var exec OutboundExecutor = decoratedClient
	if wrapper != nil {
		if wrapped := wrapper(exec); wrapped != nil {
			exec = wrapped
		}
	}

	resp, err := exec.Do(httpReq)
	if err != nil {
		if errors.Is(err, ports.ErrReplayAfterPublish) {
			return ports.GatewayExecuteResponse{}, ports.ErrReplayAfterPublish
		}
		if errors.Is(err, ports.ErrRetryBudgetExhausted) {
			return ports.GatewayExecuteResponse{}, ports.ErrRetryBudgetExhausted
		}
		return ports.GatewayExecuteResponse{}, err
	}

	billingTier := req.BillingTier
	if billingTier == "" {
		billingTier = ports.BillingTier0Subscription
	}
	upstreamModel := req.Model

	return ports.GatewayExecuteResponse{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header.Clone(),
		Body:       resp.Body,
		AttemptNo:  tracker.LastAttempt(),
		ProviderID: providerID,
		AccountID:  accountID,
		Usage: func() ports.GatewayUsageMetrics {
			return ports.GatewayUsageMetrics{
				CacheClass:    ports.CacheClassNone,
				BillingTier:   billingTier,
				ProviderID:    providerID,
				AccountID:     accountID,
				UpstreamModel: upstreamModel,
			}
		},
	}, nil
}

func (d *Driver) Close() error {
	d.mu.Lock()
	d.closed = true
	d.ready = false
	client := d.baseClient
	d.mu.Unlock()

	if client != nil {
		client.CloseIdleConnections()
	}
	return nil
}

func (d *Driver) resolveTargetLocked(model string) (baseURL, apiKey, providerID, accountID string) {
	baseURL = d.cfg.UpstreamBaseURL
	apiKey = d.cfg.APIKey
	providerID = d.cfg.ProviderID
	accountID = d.cfg.AccountID
	for _, c := range d.credentials {
		if c.Disabled {
			continue
		}
		if len(c.Models) > 0 && model != "" && !containsString(c.Models, model) {
			continue
		}
		if c.BaseURL != "" {
			baseURL = strings.TrimRight(c.BaseURL, "/")
		}
		if c.APIKey != "" {
			apiKey = c.APIKey
		}
		if c.Provider != "" {
			providerID = c.Provider
		}
		if c.AccountID != "" {
			accountID = c.AccountID
		} else if c.ID != "" {
			accountID = c.ID
		}
		break
	}
	if providerID == "" {
		providerID = d.cfg.Name
	}
	return baseURL, apiKey, providerID, accountID
}

func buildOutboundURL(baseURL, reqPath, rawQuery string) (string, error) {
	if baseURL == "" {
		if reqPath == "" {
			reqPath = "/"
		}
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		if rawQuery != "" {
			return "http://127.0.0.1" + reqPath + "?" + rawQuery, nil
		}
		return "http://127.0.0.1" + reqPath, nil
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("cpasdk: parse base URL: %w", err)
	}
	if reqPath != "" {
		basePath := strings.TrimRight(u.Path, "/")
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		u.Path = basePath + reqPath
	}
	if rawQuery != "" {
		u.RawQuery = rawQuery
	}
	return u.String(), nil
}

func copyRequestHeaders(dst, src http.Header) {
	if dst == nil || src == nil {
		return
	}
	for k, vals := range src {
		switch strings.ToLower(k) {
		case "host", "content-length", "connection", "transfer-encoding", "proxy-authorization", "proxy-authenticate":
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func applyUpstreamAuthHeader(h http.Header, protocol ports.WireProtocol, apiKey string) {
	if apiKey == "" {
		return
	}
	switch protocol {
	case ports.ProtocolAnthropic:
		if h.Get("x-api-key") == "" && h.Get("Authorization") == "" {
			h.Set("x-api-key", apiKey)
		}
	case ports.ProtocolGemini:
		if h.Get("x-goog-api-key") == "" && h.Get("Authorization") == "" {
			h.Set("x-goog-api-key", apiKey)
		}
	default:
		if h.Get("Authorization") == "" {
			h.Set("Authorization", "Bearer "+apiKey)
		}
	}
}

func fetchModelsFromUpstream(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]string, error) {
	targetURL, err := buildOutboundURL(baseURL, "/v1/models", "")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("cpasdk: fetch models status %d", resp.StatusCode)
	}
	limited := io.LimitReader(resp.Body, 4*1024*1024)
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(limited).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if item.ID != "" {
			out = append(out, item.ID)
		}
	}
	return dedupeSortedStrings(out), nil
}

func scanAuthDirMetadata(dir string) ([]CredentialRecord, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var records []CredentialRecord
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var meta struct {
			ID        string   `json:"id"`
			Provider  string   `json:"provider"`
			AccountID string   `json:"account_id"`
			BaseURL   string   `json:"base_url"`
			APIKey    string   `json:"api_key"`
			Models    []string `json:"models"`
			Disabled  bool     `json:"disabled"`
		}
		if err := json.Unmarshal(raw, &meta); err != nil {
			continue
		}
		if meta.ID == "" {
			meta.ID = strings.TrimSuffix(e.Name(), ext)
		}
		records = append(records, CredentialRecord{
			ID:        meta.ID,
			Provider:  meta.Provider,
			AccountID: meta.AccountID,
			BaseURL:   meta.BaseURL,
			APIKey:    meta.APIKey,
			Models:    meta.Models,
			Disabled:  meta.Disabled,
		})
	}
	return records, nil
}

func dedupeSortedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	sort.Strings(out)
	return out
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
