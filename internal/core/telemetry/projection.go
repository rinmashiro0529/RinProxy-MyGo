package telemetry

import (
	"slices"
	"strings"
	"time"
)

type WindowCoverage string

const (
	CoverageCovered          WindowCoverage = "covered"
	CoveragePartial          WindowCoverage = "partial"
	CoverageNoOverlap        WindowCoverage = "noOverlap"
	CoverageRetentionUnknown WindowCoverage = "retentionUnknown"
)

type AggregateUnavailableReason string

const (
	ReasonNone                     AggregateUnavailableReason = ""
	ReasonEmptySources             AggregateUnavailableReason = "empty_sources"
	ReasonNoOverlap                AggregateUnavailableReason = "no_overlap"
	ReasonIncompleteCoverage       AggregateUnavailableReason = "incomplete_coverage"
	ReasonHeterogeneousWindow      AggregateUnavailableReason = "heterogeneous_window"
	ReasonHeterogeneousCurrency    AggregateUnavailableReason = "heterogeneous_currency"
	ReasonUnresolvedCascadeOverlap AggregateUnavailableReason = "unresolved_cascade_overlap"
)

type CascadeUsageEntry struct {
	SourceID                   string
	RequestID                  string
	ParentRequestID            string
	RootRequestID              string
	Authoritative              bool
	InputUncachedTokens        int64
	UpstreamCacheReadTokens    int64
	UpstreamCacheWrite5mTokens int64
	UpstreamCacheWrite1hTokens int64
	OutputTokens               int64
	ReasoningTokens            int64
	CostTotalMicros            int64
	Currency                   string
}

type ProjectedMetrics struct {
	RequestCount               int64
	InputUncachedTokens        int64
	UpstreamCacheReadTokens    int64
	UpstreamCacheWrite5mTokens int64
	UpstreamCacheWrite1hTokens int64
	OutputTokens               int64
	ReasoningTokens            int64
	CostTotalMicros            int64
	Currency                   string
}

type ProjectionSourceInput struct {
	SourceID                 string
	WindowStart              time.Time
	WindowEnd                time.Time
	RetainedSince            *time.Time
	Currency                 string
	Entries                  []CascadeUsageEntry
	AggregateSummary         *ProjectedMetrics
	UnresolvedCascadeOverlap bool
}

type SourceProjection struct {
	SourceID          string
	WindowStart       time.Time
	WindowEnd         time.Time
	Coverage          WindowCoverage
	Currency          string
	Metrics           *ProjectedMetrics
	DeduplicatedCount int
}

type MultiSourceProjection struct {
	Sources                    []SourceProjection
	AggregateTotal             *ProjectedMetrics
	AggregateUnavailableReason AggregateUnavailableReason
	DeduplicatedRequestIDs     []string
}

// ComputeWindowCoverage classifies how a source's retention horizon overlaps
// [windowStart, windowEnd).
func ComputeWindowCoverage(windowStart, windowEnd time.Time, retainedSince *time.Time) WindowCoverage {
	start := windowStart.UTC()
	end := windowEnd.UTC()
	if !end.After(start) {
		return CoverageNoOverlap
	}
	if retainedSince == nil || retainedSince.IsZero() {
		return CoverageRetentionUnknown
	}
	ret := retainedSince.UTC()
	switch {
	case !ret.Before(end):
		return CoverageNoOverlap
	case ret.After(start):
		return CoveragePartial
	default:
		return CoverageCovered
	}
}

func prefersEntry(candidate, incumbent CascadeUsageEntry) bool {
	if candidate.Authoritative != incumbent.Authoritative {
		return candidate.Authoritative
	}
	candIsRoot := candidate.ParentRequestID == ""
	incIsRoot := incumbent.ParentRequestID == ""
	if candIsRoot != incIsRoot {
		return candIsRoot
	}
	if candidate.SourceID != incumbent.SourceID {
		return candidate.SourceID < incumbent.SourceID
	}
	return false
}

// DeduplicateCascadeEntries eliminates duplicate RequestIDs across sources and
// suppresses child/grandchild hops whose ancestor RequestID (via ParentRequestID
// chain or RootRequestID) is already present in the entry set.
func DeduplicateCascadeEntries(entries []CascadeUsageEntry) ([]CascadeUsageEntry, []string) {
	if len(entries) == 0 {
		return nil, nil
	}

	byID := make(map[string]CascadeUsageEntry, len(entries))
	order := make([]string, 0, len(entries))
	var suppressed []string

	for _, e := range entries {
		if e.RequestID == "" {
			continue
		}
		existing, exists := byID[e.RequestID]
		if !exists {
			byID[e.RequestID] = e
			order = append(order, e.RequestID)
			continue
		}
		suppressed = append(suppressed, e.RequestID)
		if prefersEntry(e, existing) {
			byID[e.RequestID] = e
		}
	}

	hasRecordedAncestor := func(e CascadeUsageEntry) bool {
		if e.RootRequestID != "" && e.RootRequestID != e.RequestID {
			if rootEntry, ok := byID[e.RootRequestID]; ok {
				// Guard against symmetric 2-node root cycles by breaking ties deterministically.
				if rootEntry.RootRequestID != e.RequestID && rootEntry.ParentRequestID != e.RequestID {
					return true
				}
				if rootEntry.RequestID < e.RequestID {
					return true
				}
			}
		}

		visited := map[string]bool{e.RequestID: true}
		cur := e.ParentRequestID
		for cur != "" {
			if visited[cur] {
				break
			}
			visited[cur] = true
			anc, ok := byID[cur]
			if ok {
				// Check whether anc cycles back to e.RequestID; if it does, keep only
				// the lexicographically smallest RequestID in the malformed cycle.
				cyclesBack := false
				probeVisited := map[string]bool{anc.RequestID: true}
				p := anc.ParentRequestID
				for p != "" {
					if p == e.RequestID {
						cyclesBack = true
						break
					}
					if probeVisited[p] {
						break
					}
					probeVisited[p] = true
					nextAnc, exists := byID[p]
					if !exists {
						break
					}
					p = nextAnc.ParentRequestID
				}
				if !cyclesBack || anc.RequestID < e.RequestID {
					return true
				}
			} else {
				break
			}
			cur = anc.ParentRequestID
		}
		return false
	}

	kept := make([]CascadeUsageEntry, 0, len(order))
	for _, id := range order {
		e := byID[id]
		if hasRecordedAncestor(e) {
			suppressed = append(suppressed, id)
			continue
		}
		kept = append(kept, e)
	}
	return kept, suppressed
}

func sumEntries(entries []CascadeUsageEntry, currency string) ProjectedMetrics {
	out := ProjectedMetrics{
		RequestCount: int64(len(entries)),
		Currency:     currency,
	}
	for _, e := range entries {
		out.InputUncachedTokens += e.InputUncachedTokens
		out.UpstreamCacheReadTokens += e.UpstreamCacheReadTokens
		out.UpstreamCacheWrite5mTokens += e.UpstreamCacheWrite5mTokens
		out.UpstreamCacheWrite1hTokens += e.UpstreamCacheWrite1hTokens
		out.OutputTokens += e.OutputTokens
		out.ReasoningTokens += e.ReasoningTokens
		out.CostTotalMicros += e.CostTotalMicros
	}
	return out
}

func addMetrics(dst *ProjectedMetrics, src ProjectedMetrics) {
	dst.RequestCount += src.RequestCount
	dst.InputUncachedTokens += src.InputUncachedTokens
	dst.UpstreamCacheReadTokens += src.UpstreamCacheReadTokens
	dst.UpstreamCacheWrite5mTokens += src.UpstreamCacheWrite5mTokens
	dst.UpstreamCacheWrite1hTokens += src.UpstreamCacheWrite1hTokens
	dst.OutputTokens += src.OutputTokens
	dst.ReasoningTokens += src.ReasoningTokens
	dst.CostTotalMicros += src.CostTotalMicros
}

func resolveSourceCurrency(src ProjectionSourceInput) (string, bool) {
	cur := strings.TrimSpace(src.Currency)
	if src.AggregateSummary != nil && strings.TrimSpace(src.AggregateSummary.Currency) != "" {
		aggCur := strings.TrimSpace(src.AggregateSummary.Currency)
		if cur != "" && cur != aggCur {
			return "", false
		}
		cur = aggCur
	}
	for _, e := range src.Entries {
		ec := strings.TrimSpace(e.Currency)
		if ec == "" {
			continue
		}
		if cur == "" {
			cur = ec
		} else if cur != ec {
			return "", false
		}
	}
	if cur == "" {
		return "", false
	}
	return cur, true
}

// ProjectMultiSource projects per-source window metrics and computes a cross-source
// aggregate ONLY when all sources share an identical valid window, identical non-empty
// currency, full "covered" retention, and resolvable cascade deduplication.
// A source with "noOverlap" strictly projects Metrics == nil (never fabricated 0).
func ProjectMultiSource(inputs []ProjectionSourceInput) MultiSourceProjection {
	if len(inputs) == 0 {
		return MultiSourceProjection{
			AggregateUnavailableReason: ReasonEmptySources,
		}
	}

	sources := make([]SourceProjection, len(inputs))
	currencies := make([]string, len(inputs))
	currencyValid := make([]bool, len(inputs))

	for i, in := range inputs {
		cov := ComputeWindowCoverage(in.WindowStart, in.WindowEnd, in.RetainedSince)
		cur, ok := resolveSourceCurrency(in)
		currencies[i] = cur
		currencyValid[i] = ok

		sp := SourceProjection{
			SourceID:    in.SourceID,
			WindowStart: in.WindowStart.UTC(),
			WindowEnd:   in.WindowEnd.UTC(),
			Coverage:    cov,
			Currency:    cur,
		}

		// STRICT INVARIANT: noOverlap must NEVER be converted into 0 metrics.
		if cov != CoverageNoOverlap && (ok || len(in.Entries) > 0 || in.AggregateSummary != nil) {
			switch {
			case len(in.Entries) > 0 || in.Entries != nil:
				deduped, suppressed := DeduplicateCascadeEntries(in.Entries)
				sp.DeduplicatedCount = len(suppressed)
				if ok {
					m := sumEntries(deduped, cur)
					sp.Metrics = &m
				}
			case in.AggregateSummary != nil:
				cp := *in.AggregateSummary
				if cur != "" {
					cp.Currency = cur
				}
				sp.Metrics = &cp
			}
		}
		sources[i] = sp
	}

	baseStart := inputs[0].WindowStart.UTC()
	baseEnd := inputs[0].WindowEnd.UTC()
	if !baseEnd.After(baseStart) {
		return MultiSourceProjection{
			Sources:                    sources,
			AggregateUnavailableReason: ReasonNoOverlap,
		}
	}
	for i := 1; i < len(inputs); i++ {
		if !inputs[i].WindowStart.UTC().Equal(baseStart) || !inputs[i].WindowEnd.UTC().Equal(baseEnd) || !inputs[i].WindowEnd.UTC().After(inputs[i].WindowStart.UTC()) {
			return MultiSourceProjection{
				Sources:                    sources,
				AggregateUnavailableReason: ReasonHeterogeneousWindow,
			}
		}
	}

	commonCurrency := currencies[0]
	for i := range inputs {
		if !currencyValid[i] || currencies[i] == "" || currencies[i] != commonCurrency {
			return MultiSourceProjection{
				Sources:                    sources,
				AggregateUnavailableReason: ReasonHeterogeneousCurrency,
			}
		}
	}

	for _, sp := range sources {
		if sp.Coverage == CoverageNoOverlap {
			return MultiSourceProjection{
				Sources:                    sources,
				AggregateUnavailableReason: ReasonNoOverlap,
			}
		}
	}
	for _, sp := range sources {
		if sp.Coverage != CoverageCovered || sp.Metrics == nil {
			return MultiSourceProjection{
				Sources:                    sources,
				AggregateUnavailableReason: ReasonIncompleteCoverage,
			}
		}
	}

	if len(inputs) > 1 {
		for _, in := range inputs {
			if in.UnresolvedCascadeOverlap {
				return MultiSourceProjection{
					Sources:                    sources,
					AggregateUnavailableReason: ReasonUnresolvedCascadeOverlap,
				}
			}
		}
	}

	var allEntries []CascadeUsageEntry
	total := ProjectedMetrics{Currency: commonCurrency}
	for _, in := range inputs {
		if len(in.Entries) > 0 || in.Entries != nil {
			for _, e := range in.Entries {
				if e.SourceID == "" {
					e.SourceID = in.SourceID
				}
				allEntries = append(allEntries, e)
			}
		} else if in.AggregateSummary != nil {
			addMetrics(&total, *in.AggregateSummary)
		}
	}

	var dedupIDs []string
	if len(allEntries) > 0 {
		kept, suppressed := DeduplicateCascadeEntries(allEntries)
		dedupIDs = slices.Clone(suppressed)
		addMetrics(&total, sumEntries(kept, commonCurrency))
	}

	return MultiSourceProjection{
		Sources:                sources,
		AggregateTotal:         &total,
		DeduplicatedRequestIDs: dedupIDs,
	}
}
