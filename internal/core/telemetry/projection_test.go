package telemetry

import (
	"slices"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

func TestU13aMultiSourceCoverageNoOverlapNeverZeroAndHeterogeneousRejection(t *testing.T) {
	wStart := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	wEnd := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	beforeStart := wStart.Add(-6 * time.Hour)
	exactStart := wStart
	midWindow := wStart.Add(18 * time.Hour)
	exactEnd := wEnd
	afterEnd := wEnd.Add(2 * time.Hour)

	// 1. Exact ComputeWindowCoverage boundary truth table.
	for _, tc := range []struct {
		name     string
		retained *time.Time
		want     WindowCoverage
	}{
		{"retained_before_start", &beforeStart, CoverageCovered},
		{"retained_at_exact_start", &exactStart, CoverageCovered},
		{"retained_inside_window", &midWindow, CoveragePartial},
		{"retained_at_exact_end", &exactEnd, CoverageNoOverlap},
		{"retained_after_end", &afterEnd, CoverageNoOverlap},
		{"retained_nil", nil, CoverageRetentionUnknown},
		{"retained_zero_time", &time.Time{}, CoverageRetentionUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeWindowCoverage(wStart, wEnd, tc.retained); got != tc.want {
				t.Fatalf("ComputeWindowCoverage(%s) = %s, want %s", tc.name, got, tc.want)
			}
		})
	}

	// 2. CRITICAL: noOverlap MUST NEVER turn into 0 — even if caller supplies
	// empty Entries{} or AggregateSummary with 0 cost/tokens!
	noOverlapProj := ProjectMultiSource([]ProjectionSourceInput{
		{
			SourceID:      "local",
			WindowStart:   wStart,
			WindowEnd:     wEnd,
			RetainedSince: &beforeStart,
			Currency:      "USD",
			Entries:       []CascadeUsageEntry{}, // Covered with 0 requests -> genuine $0.00!
		},
		{
			SourceID:      "remote-evicted-entries",
			WindowStart:   wStart,
			WindowEnd:     wEnd,
			RetainedSince: &exactEnd,
			Currency:      "USD",
			Entries:       []CascadeUsageEntry{}, // noOverlap -> Metrics MUST be nil, NEVER 0!
		},
		{
			SourceID:      "remote-evicted-cap",
			WindowStart:   wStart,
			WindowEnd:     wEnd,
			RetainedSince: &afterEnd,
			Currency:      "USD",
			AggregateSummary: &ProjectedMetrics{
				RequestCount:    0,
				CostTotalMicros: 0,
				Currency:        "USD",
			},
		},
	})
	if noOverlapProj.AggregateTotal != nil || noOverlapProj.AggregateUnavailableReason != ReasonNoOverlap {
		t.Fatalf("expected nil AggregateTotal with ReasonNoOverlap, got total=%+v reason=%s",
			noOverlapProj.AggregateTotal, noOverlapProj.AggregateUnavailableReason)
	}
	// Source 0 ("covered" with 0 events) IS a genuine 0.
	if noOverlapProj.Sources[0].Coverage != CoverageCovered || noOverlapProj.Sources[0].Metrics == nil || noOverlapProj.Sources[0].Metrics.CostTotalMicros != 0 {
		t.Fatalf("covered empty source should project non-nil 0 metrics, got %+v", noOverlapProj.Sources[0])
	}
	// Sources 1 and 2 ("noOverlap") MUST have Metrics == nil (strictly never 0!).
	for _, idx := range []int{1, 2} {
		sp := noOverlapProj.Sources[idx]
		if sp.Coverage != CoverageNoOverlap || sp.Metrics != nil {
			t.Fatalf("noOverlap source %s fabricated non-nil metrics: %+v (metrics=%+v)", sp.SourceID, sp, sp.Metrics)
		}
	}

	// 3. Partial or retentionUnknown sources must NEVER fabricate an AggregateTotal sum.
	for _, tc := range []struct {
		name     string
		retained *time.Time
		wantCov  WindowCoverage
	}{
		{"partial_6h_in_24h", &midWindow, CoveragePartial},
		{"unknown_retention", nil, CoverageRetentionUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ProjectMultiSource([]ProjectionSourceInput{
				{
					SourceID:         "node-a",
					WindowStart:      wStart,
					WindowEnd:        wEnd,
					RetainedSince:    &beforeStart,
					Currency:         "USD",
					AggregateSummary: &ProjectedMetrics{RequestCount: 10, CostTotalMicros: 5000, Currency: "USD"},
				},
				{
					SourceID:         "node-b",
					WindowStart:      wStart,
					WindowEnd:        wEnd,
					RetainedSince:    tc.retained,
					Currency:         "USD",
					AggregateSummary: &ProjectedMetrics{RequestCount: 4, CostTotalMicros: 2000, Currency: "USD"},
				},
			})
			if p.Sources[1].Coverage != tc.wantCov {
				t.Fatalf("expected coverage %s, got %s", tc.wantCov, p.Sources[1].Coverage)
			}
			if p.AggregateTotal != nil || p.AggregateUnavailableReason != ReasonIncompleteCoverage {
				t.Fatalf("expected nil AggregateTotal with ReasonIncompleteCoverage, got %+v (%s)", p.AggregateTotal, p.AggregateUnavailableReason)
			}
		})
	}

	// 4. Heterogeneous time windows (24h vs 6h) must NEVER produce an AggregateTotal.
	shortStart := wEnd.Add(-6 * time.Hour)
	hetWinProj := ProjectMultiSource([]ProjectionSourceInput{
		{
			SourceID:         "node-24h",
			WindowStart:      wStart,
			WindowEnd:        wEnd,
			RetainedSince:    &beforeStart,
			Currency:         "USD",
			AggregateSummary: &ProjectedMetrics{RequestCount: 10, CostTotalMicros: 5000, Currency: "USD"},
		},
		{
			SourceID:         "node-6h",
			WindowStart:      shortStart,
			WindowEnd:        wEnd,
			RetainedSince:    &beforeStart,
			Currency:         "USD",
			AggregateSummary: &ProjectedMetrics{RequestCount: 3, CostTotalMicros: 1500, Currency: "USD"},
		},
	})
	if hetWinProj.AggregateTotal != nil || hetWinProj.AggregateUnavailableReason != ReasonHeterogeneousWindow {
		t.Fatalf("heterogeneous windows produced fake total: %+v (%s)", hetWinProj.AggregateTotal, hetWinProj.AggregateUnavailableReason)
	}

	// 5. Heterogeneous currencies (USD vs CNY) must NEVER produce an AggregateTotal.
	hetCurProj := ProjectMultiSource([]ProjectionSourceInput{
		{
			SourceID:         "node-usd",
			WindowStart:      wStart,
			WindowEnd:        wEnd,
			RetainedSince:    &beforeStart,
			Currency:         "USD",
			AggregateSummary: &ProjectedMetrics{RequestCount: 5, CostTotalMicros: 4000, Currency: "USD"},
		},
		{
			SourceID:         "node-cny",
			WindowStart:      wStart,
			WindowEnd:        wEnd,
			RetainedSince:    &beforeStart,
			Currency:         "CNY",
			AggregateSummary: &ProjectedMetrics{RequestCount: 5, CostTotalMicros: 28000, Currency: "CNY"},
		},
	})
	if hetCurProj.AggregateTotal != nil || hetCurProj.AggregateUnavailableReason != ReasonHeterogeneousCurrency {
		t.Fatalf("heterogeneous currencies produced fake total: %+v (%s)", hetCurProj.AggregateTotal, hetCurProj.AggregateUnavailableReason)
	}

	// 6. Aggregate-only CAP source with unresolved cascade overlap from Local :8317 must refuse double-counted sum.
	overlapCapProj := ProjectMultiSource([]ProjectionSourceInput{
		{
			SourceID:      "local",
			WindowStart:   wStart,
			WindowEnd:     wEnd,
			RetainedSince: &beforeStart,
			Currency:      "USD",
			Entries: []CascadeUsageEntry{
				{SourceID: "local", RequestID: "req-1", Authoritative: true, CostTotalMicros: 1200, Currency: "USD"},
			},
		},
		{
			SourceID:                 "remote-cap",
			WindowStart:              wStart,
			WindowEnd:                wEnd,
			RetainedSince:            &beforeStart,
			Currency:                 "USD",
			AggregateSummary:         &ProjectedMetrics{RequestCount: 1, CostTotalMicros: 1200, Currency: "USD"},
			UnresolvedCascadeOverlap: true,
		},
	})
	if overlapCapProj.AggregateTotal != nil || overlapCapProj.AggregateUnavailableReason != ReasonUnresolvedCascadeOverlap {
		t.Fatalf("unresolved aggregate cascade overlap fabricated double-counted total: %+v (%s)",
			overlapCapProj.AggregateTotal, overlapCapProj.AggregateUnavailableReason)
	}
}

func TestU13aCascadeRequestIDDeduplicationAndStoreIntegration(t *testing.T) {
	ctx := t.Context()
	wStart := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	wEnd := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	dbCreated := wStart.Add(-1 * time.Hour)

	s, err := Open(ctx, t.TempDir(), StoreOptions{
		Now: func() time.Time { return dbCreated },
	})
	mustOK(t, err)
	defer s.Close()

	// Seed local telemetry.db with:
	// - req-root-A ($0.001500, 100 in, 50 out): forwarded to remote-1 where it spawns req-hop-A1 -> req-hop-A2
	// - req-direct-local ($0.000800, 40 in, 20 out): executed directly by local edge
	recTimeMs := wStart.Add(30 * time.Minute).UnixMilli()
	_, err = s.Settle(ctx, ReservationRecord{
		ReservationID:       "res-A",
		RequestID:           "req-root-A",
		VirtualKeyID:        "vk-1",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      2000,
		SettledActualMicros: 1500,
		CreatedAtMs:         recTimeMs,
	}, LedgerRecord{
		RequestID:           "req-root-A",
		AttemptNo:           1,
		ReservationID:       "res-A",
		VirtualKeyID:        "vk-1",
		BillingTier:         ports.BillingTier1Metered,
		CacheClass:          ports.CacheClassUpstreamPrompt,
		InputUncachedTokens: 100,
		OutputTokens:        50,
		CostTotalMicros:     1500,
		Currency:            "USD",
		RecordedAtMs:        recTimeMs,
	})
	mustOK(t, err)

	_, err = s.Settle(ctx, ReservationRecord{
		ReservationID:       "res-B",
		RequestID:           "req-direct-local",
		VirtualKeyID:        "vk-1",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      1000,
		SettledActualMicros: 800,
		CreatedAtMs:         recTimeMs + 1000,
	}, LedgerRecord{
		RequestID:           "req-direct-local",
		AttemptNo:           1,
		ReservationID:       "res-B",
		VirtualKeyID:        "vk-1",
		BillingTier:         ports.BillingTier1Metered,
		CacheClass:          ports.CacheClassNone,
		InputUncachedTokens: 40,
		OutputTokens:        20,
		CostTotalMicros:     800,
		Currency:            "USD",
		RecordedAtMs:        recTimeMs + 1000,
	})
	mustOK(t, err)

	localSource, err := s.QueryWindowSourceInput(ctx, "local", wStart, wEnd, "USD")
	mustOK(t, err)

	// Remote node reports:
	// 1) Duplicate same RequestID "req-root-A" (forwarded X-Request-ID) -> MUST be suppressed!
	// 2) Child hop "req-hop-A1" (ParentRequestID="req-root-A") -> MUST be suppressed!
	// 3) Grandchild hop "req-hop-A2" (ParentRequestID="req-hop-A1", RootRequestID="req-root-A") -> MUST be suppressed!
	// 4) Independent remote-direct sibling requests "req-rem-1" and "req-rem-2" sharing an unrecorded
	//    UI session parent "ui-turn-99" -> NEITHER has a recorded ancestor, so BOTH MUST be kept!
	remoteSource := ProjectionSourceInput{
		SourceID:      "remote-tokyo",
		WindowStart:   wStart,
		WindowEnd:     wEnd,
		RetainedSince: &dbCreated,
		Currency:      "USD",
		Entries: []CascadeUsageEntry{
			{
				SourceID:            "remote-tokyo",
				RequestID:           "req-root-A",
				InputUncachedTokens: 100,
				OutputTokens:        50,
				CostTotalMicros:     1500,
				Currency:            "USD",
			},
			{
				SourceID:            "remote-tokyo",
				RequestID:           "req-hop-A1",
				ParentRequestID:     "req-root-A",
				RootRequestID:       "req-root-A",
				InputUncachedTokens: 100,
				OutputTokens:        50,
				CostTotalMicros:     1500,
				Currency:            "USD",
			},
			{
				SourceID:            "remote-tokyo",
				RequestID:           "req-hop-A2",
				ParentRequestID:     "req-hop-A1",
				RootRequestID:       "req-root-A",
				InputUncachedTokens: 100,
				OutputTokens:        50,
				CostTotalMicros:     1500,
				Currency:            "USD",
			},
			{
				SourceID:            "remote-tokyo",
				RequestID:           "req-rem-1",
				ParentRequestID:     "ui-turn-99",
				InputUncachedTokens: 60,
				OutputTokens:        30,
				CostTotalMicros:     900,
				Currency:            "USD",
			},
			{
				SourceID:            "remote-tokyo",
				RequestID:           "req-rem-2",
				ParentRequestID:     "ui-turn-99",
				InputUncachedTokens: 70,
				OutputTokens:        35,
				CostTotalMicros:     1100,
				Currency:            "USD",
			},
		},
	}

	proj := ProjectMultiSource([]ProjectionSourceInput{localSource, remoteSource})
	if proj.AggregateUnavailableReason != ReasonNone || proj.AggregateTotal == nil {
		t.Fatalf("expected valid deduplicated AggregateTotal, got reason=%s total=%+v",
			proj.AggregateUnavailableReason, proj.AggregateTotal)
	}

	// Expected unique root requests counted:
	// req-root-A (1500) + req-direct-local (800) + req-rem-1 (900) + req-rem-2 (1100) = 4 requests, 4300 micros!
	got := *proj.AggregateTotal
	want := ProjectedMetrics{
		RequestCount:        4,
		InputUncachedTokens: 100 + 40 + 60 + 70,
		OutputTokens:        50 + 20 + 30 + 35,
		CostTotalMicros:     1500 + 800 + 900 + 1100,
		Currency:            "USD",
	}
	if got != want {
		t.Fatalf("cascade deduplicated total mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
	for _, wantSuppressed := range []string{"req-root-A", "req-hop-A1", "req-hop-A2"} {
		if !slices.Contains(proj.DeduplicatedRequestIDs, wantSuppressed) {
			t.Fatalf("expected %s in DeduplicatedRequestIDs, got %v", wantSuppressed, proj.DeduplicatedRequestIDs)
		}
	}

	// Verify malformed cyclic parent pointers terminate deterministically without hanging or double-counting.
	keptCycle, suppressedCycle := DeduplicateCascadeEntries([]CascadeUsageEntry{
		{RequestID: "cyc-b", ParentRequestID: "cyc-a", CostTotalMicros: 500, Currency: "USD"},
		{RequestID: "cyc-a", ParentRequestID: "cyc-b", CostTotalMicros: 500, Currency: "USD"},
	})
	if len(keptCycle) != 1 || keptCycle[0].RequestID != "cyc-a" || !slices.Equal(suppressedCycle, []string{"cyc-b"}) {
		t.Fatalf("unexpected cycle deduplication result: kept=%+v suppressed=%v", keptCycle, suppressedCycle)
	}
}
