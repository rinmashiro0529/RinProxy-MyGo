package telemetry

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

type VirtualKeyUsageSummary struct {
	VirtualKeyID               string
	SettledCount               int64
	ReleasedCount              int64
	InterruptedUnsettledCount  int64
	SettledActualMicros        int64
	LedgerCostTotalMicros      int64
	InputUncachedTokens        int64
	UpstreamCacheReadTokens    int64
	UpstreamCacheWrite5mTokens int64
	UpstreamCacheWrite1hTokens int64
	OutputTokens               int64
	ReasoningTokens            int64
}

func collectRows[T any](rows *sql.Rows, scan func(*sql.Rows) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) GetReservation(ctx context.Context, reservationID string) (r ReservationRecord, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var tier, state string
		e := q.QueryRowContext(ctx, `SELECT
			reservation_id,request_id,virtual_key_id,billing_tier,reserved_micros,settled_actual_micros,currency,state,created_at_ms,updated_at_ms
			FROM telemetry_reservations WHERE reservation_id=?`, reservationID).Scan(
			&r.ReservationID, &r.RequestID, &r.VirtualKeyID, &tier,
			&r.ReservedMicros, &r.SettledActualMicros, &r.Currency, &state,
			&r.CreatedAtMs, &r.UpdatedAtMs,
		)
		if e != nil {
			return lookupErr(e)
		}
		r.BillingTier = ports.BillingTier(tier)
		r.State = ReservationState(state)
		return nil
	})
	return
}

func (s *Store) GetTrace(ctx context.Context, requestID string) (trace TraceRecord, attempts []AttemptRecord, ledger []LedgerRecord, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var proto, cont, tier string
		var published int
		e := q.QueryRowContext(ctx, `SELECT
			request_id,root_request_id,parent_request_id,node_id,scope,virtual_key_id,
			protocol,requested_model,continuation,billing_tier,status_code,outcome,
			attempt_count,published,ttft_ms,duration_ms,started_at_ms,completed_at_ms
			FROM telemetry_traces WHERE request_id=?`, requestID).Scan(
			&trace.RequestID, &trace.RootRequestID, &trace.ParentRequestID, &trace.NodeID,
			&trace.Scope, &trace.VirtualKeyID, &proto, &trace.RequestedModel,
			&cont, &tier, &trace.StatusCode, &trace.Outcome,
			&trace.AttemptCount, &published, &trace.TTFTMs, &trace.DurationMs,
			&trace.StartedAtMs, &trace.CompletedAtMs,
		)
		if e != nil {
			return lookupErr(e)
		}
		trace.Protocol = ports.WireProtocol(proto)
		trace.Continuation = ports.ContinuationKind(cont)
		trace.BillingTier = ports.BillingTier(tier)
		trace.Published = published != 0

		aRows, e := q.QueryContext(ctx, `SELECT
			request_id,attempt_no,node_id,provider_id,account_id,upstream_model,protocol,
			status_code,outcome,error_kind,route_generation,ttft_ms,duration_ms,started_at_ms,completed_at_ms
			FROM telemetry_attempts WHERE request_id=? ORDER BY attempt_no ASC`, requestID)
		if e != nil {
			return e
		}
		attempts, e = collectRows(aRows, func(r *sql.Rows) (a AttemptRecord, err error) {
			var p string
			err = r.Scan(
				&a.RequestID, &a.AttemptNo, &a.NodeID, &a.ProviderID, &a.AccountID,
				&a.UpstreamModel, &p, &a.StatusCode, &a.Outcome, &a.ErrorKind,
				&a.RouteGeneration, &a.TTFTMs, &a.DurationMs, &a.StartedAtMs, &a.CompletedAtMs,
			)
			a.Protocol = ports.WireProtocol(p)
			return
		})
		if e != nil {
			return e
		}

		lRows, e := q.QueryContext(ctx, `SELECT
			request_id,attempt_no,reservation_id,root_request_id,parent_request_id,node_id,virtual_key_id,
			provider_id,account_id,model,billing_tier,cache_class,gateway_cache_hit,
			input_uncached_tokens,upstream_cache_read_tokens,upstream_cache_write_5m_tokens,upstream_cache_write_1h_tokens,
			output_tokens,reasoning_tokens,cost_total_micros,currency,recorded_at_ms
			FROM telemetry_ledger WHERE request_id=? ORDER BY attempt_no ASC`, requestID)
		if e != nil {
			return e
		}
		ledger, e = collectRows(lRows, scanLedgerRow)
		return e
	})
	return
}

func scanLedgerRow(r *sql.Rows) (l LedgerRecord, err error) {
	var tier, cc string
	var hit int
	err = r.Scan(
		&l.RequestID, &l.AttemptNo, &l.ReservationID, &l.RootRequestID, &l.ParentRequestID,
		&l.NodeID, &l.VirtualKeyID, &l.ProviderID, &l.AccountID, &l.Model,
		&tier, &cc, &hit,
		&l.InputUncachedTokens, &l.UpstreamCacheReadTokens, &l.UpstreamCacheWrite5mTokens, &l.UpstreamCacheWrite1hTokens,
		&l.OutputTokens, &l.ReasoningTokens, &l.CostTotalMicros, &l.Currency, &l.RecordedAtMs,
	)
	l.BillingTier = ports.BillingTier(tier)
	l.CacheClass = ports.CacheClass(cc)
	l.GatewayCacheHit = hit != 0
	return
}

func (s *Store) ListRecentTraces(ctx context.Context, limit int) (out []TraceRecord, err error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, `SELECT
			request_id,root_request_id,parent_request_id,node_id,scope,virtual_key_id,
			protocol,requested_model,continuation,billing_tier,status_code,outcome,
			attempt_count,published,ttft_ms,duration_ms,started_at_ms,completed_at_ms
			FROM telemetry_traces ORDER BY started_at_ms DESC, request_id DESC LIMIT ?`, limit)
		if e != nil {
			return e
		}
		out, e = collectRows(rows, func(r *sql.Rows) (t TraceRecord, err error) {
			var proto, cont, tier string
			var pub int
			err = r.Scan(
				&t.RequestID, &t.RootRequestID, &t.ParentRequestID, &t.NodeID,
				&t.Scope, &t.VirtualKeyID, &proto, &t.RequestedModel,
				&cont, &tier, &t.StatusCode, &t.Outcome,
				&t.AttemptCount, &pub, &t.TTFTMs, &t.DurationMs,
				&t.StartedAtMs, &t.CompletedAtMs,
			)
			t.Protocol = ports.WireProtocol(proto)
			t.Continuation = ports.ContinuationKind(cont)
			t.BillingTier = ports.BillingTier(tier)
			t.Published = pub != 0
			return
		})
		return e
	})
	return
}

func (s *Store) QueryVirtualKeyUsage(ctx context.Context, virtualKeyID string, sinceMs, untilMs int64) (sum VirtualKeyUsageSummary, err error) {
	sum.VirtualKeyID = virtualKeyID
	err = s.roTx(ctx, func(q sqlQueryer) error {
		e := q.QueryRowContext(ctx, `SELECT
			coalesce(sum(CASE WHEN state='settled' THEN 1 ELSE 0 END), 0),
			coalesce(sum(CASE WHEN state='released' THEN 1 ELSE 0 END), 0),
			coalesce(sum(CASE WHEN state='interrupted_unsettled' THEN 1 ELSE 0 END), 0),
			coalesce(sum(CASE WHEN state='settled' THEN settled_actual_micros ELSE 0 END), 0)
			FROM telemetry_reservations
			WHERE (?1 = '' OR virtual_key_id = ?1)
			  AND created_at_ms >= ?2
			  AND (?3 <= 0 OR created_at_ms < ?3)`,
			virtualKeyID, sinceMs, untilMs,
		).Scan(&sum.SettledCount, &sum.ReleasedCount, &sum.InterruptedUnsettledCount, &sum.SettledActualMicros)
		if e != nil {
			return e
		}
		return q.QueryRowContext(ctx, `SELECT
			coalesce(sum(cost_total_micros), 0),
			coalesce(sum(input_uncached_tokens), 0),
			coalesce(sum(upstream_cache_read_tokens), 0),
			coalesce(sum(upstream_cache_write_5m_tokens), 0),
			coalesce(sum(upstream_cache_write_1h_tokens), 0),
			coalesce(sum(output_tokens), 0),
			coalesce(sum(reasoning_tokens), 0)
			FROM telemetry_ledger
			WHERE (?1 = '' OR virtual_key_id = ?1)
			  AND recorded_at_ms >= ?2
			  AND (?3 <= 0 OR recorded_at_ms < ?3)`,
			virtualKeyID, sinceMs, untilMs,
		).Scan(
			&sum.LedgerCostTotalMicros,
			&sum.InputUncachedTokens, &sum.UpstreamCacheReadTokens,
			&sum.UpstreamCacheWrite5mTokens, &sum.UpstreamCacheWrite1hTokens,
			&sum.OutputTokens, &sum.ReasoningTokens,
		)
	})
	return
}

func (s *Store) GetFlightRecord(ctx context.Context, requestID string) (rec FlightRecord, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var trunc int
		var raw []byte
		e := q.QueryRowContext(ctx, `SELECT
			request_id,virtual_key_id,dek_generation,ciphertext,ciphertext_bytes,payload_truncated,created_at_ms,expires_at_ms
			FROM flight_records WHERE request_id=?`, requestID).Scan(
			&rec.RequestID, &rec.VirtualKeyID, &rec.DEKGeneration, &raw,
			&rec.CiphertextBytes, &trunc, &rec.CreatedAtMs, &rec.ExpiresAtMs,
		)
		if e != nil {
			return lookupErr(e)
		}
		rec.Ciphertext = slices.Clone(raw)
		rec.PayloadTruncated = trunc != 0
		return nil
	})
	return
}

func (s *Store) ListFlightRecords(ctx context.Context, limit int) (out []FlightRecord, err error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	err = s.roTx(ctx, func(q sqlQueryer) error {
		rows, e := q.QueryContext(ctx, `SELECT
			request_id,virtual_key_id,dek_generation,ciphertext,ciphertext_bytes,payload_truncated,created_at_ms,expires_at_ms
			FROM flight_records ORDER BY created_at_ms DESC, request_id DESC LIMIT ?`, limit)
		if e != nil {
			return e
		}
		out, e = collectRows(rows, func(r *sql.Rows) (rec FlightRecord, err error) {
			var trunc int
			var raw []byte
			err = r.Scan(
				&rec.RequestID, &rec.VirtualKeyID, &rec.DEKGeneration, &raw,
				&rec.CiphertextBytes, &trunc, &rec.CreatedAtMs, &rec.ExpiresAtMs,
			)
			rec.Ciphertext = slices.Clone(raw)
			rec.PayloadTruncated = trunc != 0
			return
		})
		return e
	})
	return
}

func (s *Store) ReadFlightRecorderMeta(ctx context.Context) (meta FlightRecorderMeta, err error) {
	err = s.roTx(ctx, func(q sqlQueryer) error {
		var st string
		e := q.QueryRowContext(ctx, `SELECT status,active_dek_gen,target_dek_gen,updated_at_ms FROM flight_recorder_meta WHERE id=1`).Scan(
			&st, &meta.ActiveDEKGen, &meta.TargetDEKGen, &meta.UpdatedAtMs,
		)
		if e != nil {
			return lookupErr(e)
		}
		meta.Status = FlightRecorderStatus(st)
		return nil
	})
	return
}

// QueryWindowSourceInput reads the local telemetry.db retention horizon and
// per-request aggregated ledger entries within [windowStart, windowEnd) from a
// single consistent WAL read snapshot for ProjectMultiSource.
func (s *Store) QueryWindowSourceInput(ctx context.Context, sourceID string, windowStart, windowEnd time.Time, currency string) (ProjectionSourceInput, error) {
	if sourceID == "" {
		sourceID = "local"
	}
	cur := normalizeCurrency(currency)
	out := ProjectionSourceInput{
		SourceID:    sourceID,
		WindowStart: windowStart.UTC(),
		WindowEnd:   windowEnd.UTC(),
		Currency:    cur,
		Entries:     []CascadeUsageEntry{},
	}
	err := s.roTx(ctx, func(q sqlQueryer) error {
		var retainedMs int64
		if err := q.QueryRowContext(ctx, "SELECT retained_since_ms FROM telemetry_meta WHERE id=1").Scan(&retainedMs); err != nil {
			return err
		}
		retTime := time.UnixMilli(retainedMs).UTC()
		out.RetainedSince = &retTime

		rows, err := q.QueryContext(ctx, `SELECT
			request_id,
			max(parent_request_id),
			max(root_request_id),
			currency,
			coalesce(sum(input_uncached_tokens), 0),
			coalesce(sum(upstream_cache_read_tokens), 0),
			coalesce(sum(upstream_cache_write_5m_tokens), 0),
			coalesce(sum(upstream_cache_write_1h_tokens), 0),
			coalesce(sum(output_tokens), 0),
			coalesce(sum(reasoning_tokens), 0),
			coalesce(sum(cost_total_micros), 0)
			FROM telemetry_ledger
			WHERE recorded_at_ms >= ?1 AND recorded_at_ms < ?2 AND currency = ?3
			GROUP BY request_id, currency
			ORDER BY min(recorded_at_ms) ASC, request_id ASC`,
			windowStart.UTC().UnixMilli(), windowEnd.UTC().UnixMilli(), cur,
		)
		if err != nil {
			return err
		}
		entries, err := collectRows(rows, func(r *sql.Rows) (e CascadeUsageEntry, scanErr error) {
			e.SourceID = sourceID
			e.Authoritative = sourceID == "local"
			scanErr = r.Scan(
				&e.RequestID,
				&e.ParentRequestID,
				&e.RootRequestID,
				&e.Currency,
				&e.InputUncachedTokens,
				&e.UpstreamCacheReadTokens,
				&e.UpstreamCacheWrite5mTokens,
				&e.UpstreamCacheWrite1hTokens,
				&e.OutputTokens,
				&e.ReasoningTokens,
				&e.CostTotalMicros,
			)
			return
		})
		if err != nil {
			return err
		}
		out.Entries = entries
		return nil
	})
	return out, err
}
