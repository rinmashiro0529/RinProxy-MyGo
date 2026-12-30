package app

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"cpa-quota-mygo/internal/core/cap"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
)

type CAPQueryRequest struct {
	Range         string `json:"range"`
	IncludeSample bool   `json:"includeSample"`
}
type CAPPageRequest struct {
	Offset string `json:"offset"`
	Limit  string `json:"limit"`
}
type CAPWindowDTO struct {
	Range string `json:"range"`
	Start string `json:"start"`
	End   string `json:"end"`
}
type CAPQueryDTO struct {
	Window     CAPWindowDTO `json:"window"`
	AccessMode string       `json:"accessMode"`
	Offset     *string      `json:"offset"`
	Limit      *string      `json:"limit"`
}
type CAPRowDTO struct {
	Provider              *string  `json:"provider,omitzero"`
	Model                 *string  `json:"model,omitzero"`
	Hour                  *string  `json:"hour,omitzero"`
	Time                  *string  `json:"time,omitzero"`
	Result                *string  `json:"result,omitzero"`
	ExecutorType          *string  `json:"executorType,omitzero"`
	Alias                 *string  `json:"alias,omitzero"`
	Source                *string  `json:"source,omitzero"`
	AuthType              *string  `json:"authType,omitzero"`
	ServiceTier           *string  `json:"serviceTier,omitzero"`
	ReasoningEffort       *string  `json:"reasoningEffort,omitzero"`
	Stream                *bool    `json:"stream,omitempty"`
	Failed                *bool    `json:"failed,omitempty"`
	CacheHit              *bool    `json:"cacheHit,omitempty"`
	FailureStatus         *string  `json:"failureStatus,omitempty"`
	Sequence              *string  `json:"sequence,omitempty"`
	Requests              *string  `json:"requests,omitempty"`
	FailedRequests        *string  `json:"failedRequests,omitempty"`
	InputTokens           *string  `json:"inputTokens,omitempty"`
	OutputTokens          *string  `json:"outputTokens,omitempty"`
	ReasoningTokens       *string  `json:"reasoningTokens,omitempty"`
	CachedTokens          *string  `json:"cachedTokens,omitempty"`
	CacheReadTokens       *string  `json:"cacheReadTokens,omitempty"`
	CacheCreationTokens   *string  `json:"cacheCreationTokens,omitempty"`
	TotalTokens           *string  `json:"totalTokens,omitempty"`
	TotalLatencyNs        *string  `json:"totalLatencyNs,omitempty"`
	TotalTtftNs           *string  `json:"totalTtftNs,omitempty"`
	LatencySamples        *string  `json:"latencySamples,omitempty"`
	TtftSamples           *string  `json:"ttftSamples,omitempty"`
	AverageLatencyNs      *string  `json:"averageLatencyNs,omitempty"`
	AverageTtftNs         *string  `json:"averageTtftNs,omitempty"`
	LatencyNs             *string  `json:"latencyNs,omitempty"`
	TtftNs                *string  `json:"ttftNs,omitempty"`
	GenerationNs          *string  `json:"generationNs,omitempty"`
	Tps                   *float64 `json:"tps,omitempty"`
	EndToEndTps           *float64 `json:"endToEndTps,omitempty"`
	GenerationTps         *float64 `json:"generationTps,omitempty"`
	EndToEndSampleCount   *string  `json:"endToEndSampleCount,omitempty"`
	GenerationSampleCount *string  `json:"generationSampleCount,omitempty"`
	PricedRequests        *string  `json:"pricedRequests,omitempty"`
	UnpricedRequests      *string  `json:"unpricedRequests,omitempty"`
	InputUSD              *float64 `json:"inputUsd,omitempty"`
	OutputUSD             *float64 `json:"outputUsd,omitempty"`
	CacheReadUSD          *float64 `json:"cacheReadUsd,omitempty"`
	CacheCreationUSD      *float64 `json:"cacheCreationUsd,omitempty"`
	TotalUSD              *float64 `json:"totalUsd,omitempty"`
}
type CAPSnapshotDTO struct {
	Window            CAPWindowDTO `json:"window"`
	Query             CAPQueryDTO  `json:"query"`
	SchemaVersion     *string      `json:"schemaVersion"`
	GeneratedAt       *string      `json:"generatedAt"`
	Range             *string      `json:"range"`
	LastUsed          *string      `json:"lastUsed"`
	RetainedSince     *string      `json:"retainedSince"`
	Coverage          string       `json:"coverage"`
	BucketSeconds     *string      `json:"bucketSeconds"`
	Currency          *string      `json:"currency"`
	EstimateBasis     *string      `json:"estimateBasis"`
	PriceBookRevision *string      `json:"priceBookRevision"`
	Total             *string      `json:"total"`
	Offset            *string      `json:"offset"`
	Limit             *string      `json:"limit"`
	Summary           *CAPRowDTO   `json:"summary"`
	Models            []CAPRowDTO  `json:"models"`
	MonthlyModels     []CAPRowDTO  `json:"monthlyModels"`
	Series            []CAPRowDTO  `json:"series"`
	ModelSeries       []CAPRowDTO  `json:"modelSeries"`
	Items             []CAPRowDTO  `json:"items"`
	MissingPrices     []CAPRowDTO  `json:"missingPrices"`
	Sources           []string     `json:"sources"`
	Completeness      string       `json:"completeness"`
	TruncatedReason   string       `json:"truncatedReason"`
}
type CAPRegionDTO struct {
	Status         string          `json:"status"`
	OperationID    string          `json:"operationId"`
	Snapshot       *CAPSnapshotDTO `json:"snapshot"`
	RequestedQuery *CAPQueryDTO    `json:"requestedQuery"`
	Error          *ErrorDTO       `json:"error"`
}
type CAPWorkspaceSnapshot struct {
	Epoch           string       `json:"epoch"`
	Seq             string       `json:"seq"`
	AccessMode      string       `json:"accessMode"`
	SelectedRange   string       `json:"selectedRange"`
	MonthlyOverview bool         `json:"monthlyOverview"`
	Initial         CAPRegionDTO `json:"initial"`
	Trends          CAPRegionDTO `json:"trends"`
	Groups          CAPRegionDTO `json:"groups"`
	Costs           CAPRegionDTO `json:"costs"`
	RequestsPage    CAPRegionDTO `json:"requestsPage"`
	SampleSummary   CAPRegionDTO `json:"sampleSummary"`
}

func ptr[T any](m map[string]T, k string) *T {
	if v, ok := m[k]; ok {
		return &v
	}
	return nil
}
func decimal(n uint64) *string { v := strconv.FormatUint(n, 10); return &v }
func (w *Workspace) CAPWatch() (CAPWorkspaceSnapshot, <-chan struct{}, <-chan struct{}) {
	ep, store, session := w.Sessions.CAP()
	v := cap.State{AccessMode: cap.Anonymous, Window: cap.Window{Range: "86400"}}
	var changed <-chan struct{}
	if store != nil {
		v, changed = store.Watch()
	}
	return CAPWorkspaceSnapshot{ep, strconv.FormatUint(v.Seq, 10), v.AccessMode, string(v.Window.Range), v.Window.Range.Monthly(),
		capRegion(v.Regions[cap.Initial]), capRegion(v.Regions[cap.Trends]), capRegion(v.Regions[cap.Groups]), capRegion(v.Regions[cap.Costs]), capRegion(v.Regions[cap.Requests]), capRegion(v.Regions[cap.Sample])}, session, changed
}
func capQuery(q cap.Query) CAPQueryDTO {
	v := CAPQueryDTO{Window: CAPWindowDTO{string(q.Window.Range), q.Window.Start.UTC().Format(time.RFC3339), q.Window.End.UTC().Format(time.RFC3339)}, AccessMode: q.AccessMode}
	if q.Limit != 0 {
		v.Offset = decimal(q.Offset)
		v.Limit = decimal(q.Limit)
	}
	return v
}
func count(r cap.Row, k string) *string {
	if n, ok := r.Counts[k]; ok {
		return decimal(n)
	}
	return nil
}
func capRow(r cap.Row) CAPRowDTO {
	v := CAPRowDTO{Provider: ptr(r.Text, "provider"), Model: ptr(r.Text, "model"), Hour: ptr(r.Text, "hour"), Time: ptr(r.Text, "time"), Result: ptr(r.Text, "result"),
		ExecutorType: ptr(r.Text, "executor_type"), Alias: ptr(r.Text, "alias"), Source: ptr(r.Text, "source"), AuthType: ptr(r.Text, "auth_type"), ServiceTier: ptr(r.Text, "service_tier"), ReasoningEffort: ptr(r.Text, "reasoning_effort"),
		Stream: ptr(r.Flags, "stream"), Failed: ptr(r.Flags, "failed"), CacheHit: ptr(r.Flags, "cache_hit"), Sequence: count(r, "sequence"),
		Requests: count(r, "requests"), FailedRequests: count(r, "failed_requests"), InputTokens: count(r, "input_tokens"), OutputTokens: count(r, "output_tokens"),
		ReasoningTokens: count(r, "reasoning_tokens"), CachedTokens: count(r, "cached_tokens"), CacheReadTokens: count(r, "cache_read_tokens"), CacheCreationTokens: count(r, "cache_creation_tokens"), TotalTokens: count(r, "total_tokens"),
		TotalLatencyNs: count(r, "total_latency_ns"), TotalTtftNs: count(r, "total_ttft_ns"), LatencySamples: count(r, "latency_samples"), TtftSamples: count(r, "ttft_samples"),
		AverageLatencyNs: count(r, "average_latency_ns"), AverageTtftNs: count(r, "average_ttft_ns"), LatencyNs: count(r, "latency_ns"), TtftNs: count(r, "ttft_ns"), GenerationNs: count(r, "generation_ns"),
		Tps: ptr(r.Numbers, "tps"), EndToEndTps: ptr(r.Numbers, "end_to_end_tps"), GenerationTps: ptr(r.Numbers, "generationTps"),
		EndToEndSampleCount: count(r, "endToEndSampleCount"), GenerationSampleCount: count(r, "generationSampleCount"),
		PricedRequests: count(r, "priced_requests"), UnpricedRequests: count(r, "unpriced_requests"), InputUSD: ptr(r.Numbers, "input_usd"), OutputUSD: ptr(r.Numbers, "output_usd"),
		CacheReadUSD: ptr(r.Numbers, "cache_read_usd"), CacheCreationUSD: ptr(r.Numbers, "cache_creation_usd"), TotalUSD: ptr(r.Numbers, "total_usd")}
	if rate := ptr(r.Numbers, "endToEndTps"); rate != nil {
		v.EndToEndTps = rate
	}
	if r.FailureStatus != nil {
		s := strconv.FormatInt(*r.FailureStatus, 10)
		v.FailureStatus = &s
	}
	return v
}
func capRegion(region cap.Region) CAPRegionDTO {
	v := CAPRegionDTO{Status: region.Status, OperationID: region.OperationID}
	if v.Status == "" {
		v.Status = "idle"
	}
	if region.RequestedQuery != nil {
		q := capQuery(*region.RequestedQuery)
		v.RequestedQuery = &q
	}
	if region.Err != nil {
		var ce *domain.CPAError
		switch {
		case errors.As(region.Err, &ce):
			v.Error = failure(ce)
		case errors.Is(region.Err, cap.ErrPluginUnavailable):
			v.Error = &ErrorDTO{Code: "pluginUnavailable", Scope: string(domain.CAPResource), Status: 404}
		default:
			v.Error = &ErrorDTO{Code: "invalidResponse", Scope: string(domain.CAPResource)}
		}
	}
	s := region.Snapshot
	if s == nil {
		return v
	}
	r := s.Value
	m := r.Meta
	q := capQuery(s.Query)
	rows := func(key string) []CAPRowDTO {
		out := make([]CAPRowDTO, 0, len(r.Rows[key]))
		for _, row := range r.Rows[key] {
			out = append(out, capRow(row))
		}
		return out
	}
	out := &CAPSnapshotDTO{Window: q.Window, Query: q, SchemaVersion: count(m, "schema_version"), GeneratedAt: ptr(m.Text, "generated_at"), Range: ptr(m.Text, "range"),
		LastUsed: ptr(m.Text, "last_used"), RetainedSince: ptr(m.Text, "retained_since"), Coverage: s.Coverage, BucketSeconds: count(m, "bucket_seconds"),
		Currency: ptr(m.Text, "currency"), EstimateBasis: ptr(m.Text, "estimate_basis"), PriceBookRevision: count(m, "price_book_revision"), Total: count(m, "total"), Offset: count(m, "offset"), Limit: count(m, "limit"),
		Models: rows("models"), MonthlyModels: rows("monthly_models"), Series: rows("series"), ModelSeries: rows("model_series"), Items: rows("items"), MissingPrices: rows("missing_prices"),
		Sources: slices.Clone(r.Sources), Completeness: r.Completeness, TruncatedReason: r.TruncatedReason}
	if out.Sources == nil {
		out.Sources = []string{}
	}
	if r.Summary != nil {
		summary := capRow(*r.Summary)
		out.Summary = &summary
	}
	v.Snapshot = out
	return v
}
func (w *Workspace) CAPAccess(mode string) (CAPWorkspaceSnapshot, error) {
	_, s, _ := w.Sessions.CAP()
	if s == nil {
		return CAPWorkspaceSnapshot{}, connection.ErrNotConnected
	}
	if err := s.SetAccessMode(mode); err != nil {
		return CAPWorkspaceSnapshot{}, err
	}
	v, _, _ := w.CAPWatch()
	return v, nil
}
func (w *Workspace) capCommand(fn func(*cap.Store) (string, error)) (Receipt, error) {
	ep, s, _ := w.Sessions.CAP()
	if s == nil {
		return Receipt{}, connection.ErrNotConnected
	}
	id, err := fn(s)
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{ep, id}, nil
}
func (w *Workspace) CAPOverview(req CAPQueryRequest) (Receipt, error) {
	return w.capCommand(func(s *cap.Store) (string, error) { return s.Overview(req.Range, req.IncludeSample) })
}
func (w *Workspace) CAPPage(resource cap.Resource, req CAPPageRequest) (Receipt, error) {
	offset, err := strconv.ParseUint(req.Offset, 10, 64)
	if err != nil || strconv.FormatUint(offset, 10) != req.Offset {
		return Receipt{}, cap.ErrQuery
	}
	limit, err := strconv.ParseUint(req.Limit, 10, 64)
	if err != nil || strconv.FormatUint(limit, 10) != req.Limit {
		return Receipt{}, cap.ErrQuery
	}
	return w.capCommand(func(s *cap.Store) (string, error) { return s.Page(resource, offset, limit) })
}
func (w *Workspace) CAPRetry(resource string) (Receipt, error) {
	return w.capCommand(func(s *cap.Store) (string, error) { return s.Retry(cap.Resource(resource)) })
}
func (w *Workspace) CAPCancel(epoch, id string) {
	ep, s, _ := w.Sessions.CAP()
	if s != nil && ep == epoch {
		s.Cancel(id)
	}
}
