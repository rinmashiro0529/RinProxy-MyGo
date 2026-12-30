package telemetry

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
	_ "modernc.org/sqlite"
)

func mustOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestT09TelemetryWriterLockBackpressureAndConservation(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	baseNow := time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC)

	store, err := Open(ctx, root, StoreOptions{
		Now: func() time.Time { return baseNow },
	})
	mustOK(t, err)
	defer store.Close()

	writer := NewGroupCommitWriter(store, WriterOptions{
		BatchSize:      256,
		FlushInterval:  500 * time.Millisecond,
		LedgerCapacity: 4096,
		ObsCapacity:    128,
	})
	defer func() { _ = writer.Close(context.Background()) }()

	// 1. Pre-admit 64 in-flight SSE streams before freezing telemetry.db's writer lock.
	const inFlightCount = 64
	inFlightSlots := make([]*LedgerSlot, inFlightCount)
	for i := 0; i < inFlightCount; i++ {
		slot, e := writer.AcquireLedgerSlot()
		mustOK(t, e)
		inFlightSlots[i] = slot
		if i%2 == 0 {
			mustOK(t, slot.RecordReserved(ReservationRecord{
				ReservationID:  fmt.Sprintf("res-inflight-%d", i),
				RequestID:      fmt.Sprintf("req-inflight-%d", i),
				VirtualKeyID:   "vk-metered",
				BillingTier:    ports.BillingTier1Metered,
				ReservedMicros: 5000,
				Currency:       "USD",
				CreatedAtMs:    baseNow.UnixMilli(),
			}))
		}
	}

	// 2. Acquire and hold the real SQLite WAL writer lock on telemetry.db via an external connection.
	lockerDB, err := sql.Open("sqlite", filepath.Join(root, "telemetry.db"))
	mustOK(t, err)
	defer lockerDB.Close()
	lockConn, err := lockerDB.Conn(ctx)
	mustOK(t, err)
	defer lockConn.Close()
	_, err = lockConn.ExecContext(ctx, "BEGIN IMMEDIATE")
	mustOK(t, err)
	locked := true
	defer func() {
		if locked {
			_, _ = lockConn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()

	// 3. Overflow the droppable observability queue while disk writer is locked:
	// must never block and must increment TelemetryDropped().
	obsStart := time.Now()
	for i := 0; i < 600; i++ {
		writer.EnqueueTrace(TraceRecord{
			RequestID:      fmt.Sprintf("obs-trace-%d", i),
			VirtualKeyID:   "vk-metered",
			Protocol:       ports.ProtocolOpenAIChat,
			RequestedModel: "gpt-5",
			BillingTier:    ports.BillingTier1Metered,
			StartedAtMs:    baseNow.UnixMilli(),
		})
		writer.EnqueueAttempt(AttemptRecord{
			RequestID:   fmt.Sprintf("obs-trace-%d", i),
			AttemptNo:   1,
			ProviderID:  "openai",
			StartedAtMs: baseNow.UnixMilli(),
		})
	}
	if elapsed := time.Since(obsStart); elapsed > 500*time.Millisecond {
		t.Fatalf("EnqueueTrace/Attempt blocked on locked DB for %v", elapsed)
	}
	if writer.TelemetryDropped() == 0 {
		t.Fatal("expected TelemetryDropped() > 0 after flooding obsCh while writer is locked")
	}

	// 4. Advance all 64 already-in-flight streams concurrently to completion while telemetry.db
	// writer lock remains held: must complete with 0 disk blocking!
	var wantSettledCount int64
	var wantReleasedCount int64
	var wantSettledMicros int64
	var wantLedgerMicros int64
	var wantInputTokens int64
	var wantOutputTokens int64

	streamStart := time.Now()
	var wg sync.WaitGroup
	streamErrs := make(chan error, inFlightCount)
	for i := 0; i < inFlightCount; i++ {
		idx := i
		cost := int64(100 + idx)
		inTok := int64(50 + idx)
		outTok := int64(25 + idx)
		wantSettledCount++
		wantSettledMicros += cost
		wantLedgerMicros += cost
		wantInputTokens += inTok
		wantOutputTokens += outTok

		wg.Add(1)
		go func() {
			defer wg.Done()
			resID := fmt.Sprintf("res-inflight-%d", idx)
			reqID := fmt.Sprintf("req-inflight-%d", idx)
			e := inFlightSlots[idx].Settle(
				ReservationRecord{
					ReservationID:       resID,
					RequestID:           reqID,
					VirtualKeyID:        "vk-metered",
					BillingTier:         ports.BillingTier1Metered,
					ReservedMicros:      5000,
					SettledActualMicros: cost,
					Currency:            "USD",
					CreatedAtMs:         baseNow.UnixMilli(),
					UpdatedAtMs:         baseNow.UnixMilli() + 10,
				},
				LedgerRecord{
					RequestID:           reqID,
					AttemptNo:           1,
					ReservationID:       resID,
					VirtualKeyID:        "vk-metered",
					ProviderID:          "openai",
					Model:               "gpt-5",
					BillingTier:         ports.BillingTier1Metered,
					CacheClass:          ports.CacheClassUpstreamPrompt,
					InputUncachedTokens: inTok,
					OutputTokens:        outTok,
					CostTotalMicros:     cost,
					Currency:            "USD",
					RecordedAtMs:        baseNow.UnixMilli() + 10,
				},
			)
			if e != nil {
				streamErrs <- e
			}
		}()
	}
	wg.Wait()
	close(streamErrs)
	for e := range streamErrs {
		t.Fatalf("in-flight stream Settle failed: %v", e)
	}
	if elapsed := time.Since(streamStart); elapsed > 1*time.Second {
		t.Fatalf("64 in-flight streams blocked on writer lock for %v", elapsed)
	}

	// 5. Fill the remaining 4096 - 64 = 4032 bounded ledger slots while writer lock is still held.
	for i := inFlightCount; i < DefaultLedgerCapacity; i++ {
		slot, e := writer.AcquireLedgerSlot()
		if e != nil {
			t.Fatalf("slot %d failed prematurely: %v", i, e)
		}
		resID := fmt.Sprintf("res-fill-%d", i)
		reqID := fmt.Sprintf("req-fill-%d", i)
		if i%10 == 0 {
			// Exercise clean release path (0 micros charged).
			wantReleasedCount++
			mustOK(t, slot.Release(ReservationRecord{
				ReservationID:  resID,
				RequestID:      reqID,
				VirtualKeyID:   "vk-metered",
				BillingTier:    ports.BillingTier1Metered,
				ReservedMicros: 2000,
				Currency:       "USD",
				CreatedAtMs:    baseNow.UnixMilli(),
				UpdatedAtMs:    baseNow.UnixMilli() + 5,
			}))
			continue
		}
		// Multi-attempt settlement: attempt 1 failed ($0.000010), attempt 2 succeeded ($0.000090).
		const att1Cost = int64(10)
		const att2Cost = int64(90)
		const totalCost = att1Cost + att2Cost
		wantSettledCount++
		wantSettledMicros += totalCost
		wantLedgerMicros += totalCost
		wantInputTokens += 30
		wantOutputTokens += 20

		mustOK(t, slot.Settle(
			ReservationRecord{
				ReservationID:       resID,
				RequestID:           reqID,
				VirtualKeyID:        "vk-metered",
				BillingTier:         ports.BillingTier1Metered,
				ReservedMicros:      2000,
				SettledActualMicros: totalCost,
				Currency:            "USD",
				CreatedAtMs:         baseNow.UnixMilli(),
				UpdatedAtMs:         baseNow.UnixMilli() + 15,
			},
			LedgerRecord{
				RequestID:           reqID,
				AttemptNo:           1,
				ReservationID:       resID,
				VirtualKeyID:        "vk-metered",
				BillingTier:         ports.BillingTier1Metered,
				CacheClass:          ports.CacheClassNone,
				InputUncachedTokens: 10,
				OutputTokens:        0,
				CostTotalMicros:     att1Cost,
				Currency:            "USD",
				RecordedAtMs:        baseNow.UnixMilli() + 12,
			},
			LedgerRecord{
				RequestID:           reqID,
				AttemptNo:           2,
				ReservationID:       resID,
				VirtualKeyID:        "vk-metered",
				BillingTier:         ports.BillingTier1Metered,
				CacheClass:          ports.CacheClassNone,
				InputUncachedTokens: 20,
				OutputTokens:        20,
				CostTotalMicros:     att2Cost,
				Currency:            "USD",
				RecordedAtMs:        baseNow.UnixMilli() + 15,
			},
		))
	}

	if gotSlots := writer.InFlightLedgerSlots(); gotSlots != DefaultLedgerCapacity {
		t.Fatalf("expected all %d ledger slots occupied while DB locked, got %d", DefaultLedgerCapacity, gotSlots)
	}

	// 6. The 4097th newly arriving metered request MUST immediately receive ErrTelemetryBackpressure!
	rejectStart := time.Now()
	extraSlot, err := writer.AcquireLedgerSlot()
	if !errors.Is(err, ErrTelemetryBackpressure) || extraSlot != nil {
		t.Fatalf("4097th AcquireLedgerSlot expected ErrTelemetryBackpressure, got slot=%v err=%v", extraSlot, err)
	}
	if elapsed := time.Since(rejectStart); elapsed > 100*time.Millisecond {
		t.Fatalf("4097th backpressure rejection took %v", elapsed)
	}

	// 7. Release telemetry.db writer lock and flush GroupCommitWriter.
	_, err = lockConn.ExecContext(ctx, "ROLLBACK")
	mustOK(t, err)
	locked = false

	flushCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	mustOK(t, writer.Flush(flushCtx))

	if gotSlots := writer.InFlightLedgerSlots(); gotSlots != 0 {
		t.Fatalf("expected 0 in-flight slots after unlock + Flush, got %d", gotSlots)
	}

	// Verify new metered admissions immediately succeed again once flushed.
	postSlot, err := writer.AcquireLedgerSlot()
	mustOK(t, err)
	if !postSlot.CancelUnused() {
		t.Fatal("CancelUnused failed on fresh slot")
	}

	// 8. Replay duplicate Settle & Release against already-finalized reservations to verify
	// single-winner state machine and (request_id, attempt_no) primary-key idempotency.
	wonDupSettle, err := store.Settle(ctx, ReservationRecord{
		ReservationID:       "res-inflight-0",
		RequestID:           "req-inflight-0",
		VirtualKeyID:        "vk-metered",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      5000,
		SettledActualMicros: 999999,
	}, LedgerRecord{
		RequestID:       "req-inflight-0",
		AttemptNo:       1,
		ReservationID:   "res-inflight-0",
		VirtualKeyID:    "vk-metered",
		BillingTier:     ports.BillingTier1Metered,
		CacheClass:      ports.CacheClassNone,
		CostTotalMicros: 999999,
	})
	mustOK(t, err)
	if wonDupSettle {
		t.Fatal("duplicate Settle won a second time")
	}

	wonLateSettleOnReleased, err := store.Settle(ctx, ReservationRecord{
		ReservationID:       "res-fill-70", // 70 % 10 == 0 -> already released!
		RequestID:           "req-fill-70",
		VirtualKeyID:        "vk-metered",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      2000,
		SettledActualMicros: 888888,
	}, LedgerRecord{
		RequestID:       "req-fill-70",
		AttemptNo:       1,
		ReservationID:   "res-fill-70",
		VirtualKeyID:    "vk-metered",
		BillingTier:     ports.BillingTier1Metered,
		CacheClass:      ports.CacheClassNone,
		CostTotalMicros: 888888,
	})
	mustOK(t, err)
	if wonLateSettleOnReleased {
		t.Fatal("Settle overwrote an already-released reservation")
	}

	// 9. Verify 100% exact conservation of counts, micro-dollars, and token totals!
	usage, err := store.QueryVirtualKeyUsage(ctx, "vk-metered", 0, 0)
	mustOK(t, err)
	if usage.SettledCount != wantSettledCount ||
		usage.ReleasedCount != wantReleasedCount ||
		usage.SettledActualMicros != wantSettledMicros ||
		usage.LedgerCostTotalMicros != wantLedgerMicros ||
		usage.InputUncachedTokens != wantInputTokens ||
		usage.OutputTokens != wantOutputTokens {
		t.Fatalf("ledger conservation mismatch:\ngot:  %+v\nwant: settled=%d released=%d settledMicros=%d ledgerMicros=%d inTok=%d outTok=%d",
			usage, wantSettledCount, wantReleasedCount, wantSettledMicros, wantLedgerMicros, wantInputTokens, wantOutputTokens)
	}
}

func TestTelemetryCheckConstraintsStartupRecoveryAndSentinelAlarm(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	now := time.Date(2026, 12, 29, 17, 0, 0, 0, time.UTC)

	s, err := Open(ctx, root, StoreOptions{Now: func() time.Time { return now }})
	mustOK(t, err)

	// 1. CHECK constraint: tier0_subscription must reject non-zero reserved/settled/cost micros.
	if err := s.Reserve(ctx, ReservationRecord{
		ReservationID:  "bad-tier0-res",
		RequestID:      "bad-tier0-req",
		VirtualKeyID:   "vk-sub",
		BillingTier:    ports.BillingTier0Subscription,
		ReservedMicros: 1,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for non-zero tier0 reserved_micros, got %v", err)
	}

	if _, err := s.Settle(ctx, ReservationRecord{
		ReservationID:       "tier0-res",
		RequestID:           "tier0-req",
		VirtualKeyID:        "vk-sub",
		BillingTier:         ports.BillingTier0Subscription,
		ReservedMicros:      0,
		SettledActualMicros: 0,
	}, LedgerRecord{
		RequestID:       "tier0-req",
		AttemptNo:       1,
		ReservationID:   "tier0-res",
		VirtualKeyID:    "vk-sub",
		BillingTier:     ports.BillingTier0Subscription,
		CacheClass:      ports.CacheClassNone,
		CostTotalMicros: 50,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for non-zero tier0 cost_total_micros, got %v", err)
	}

	// 2. CHECK constraint: gateway_cache_hit = true must reject non-zero cost_total_micros.
	if _, err := s.Settle(ctx, ReservationRecord{
		ReservationID:       "cache-res",
		RequestID:           "cache-req",
		VirtualKeyID:        "vk-metered",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      100,
		SettledActualMicros: 0,
	}, LedgerRecord{
		RequestID:       "cache-req",
		AttemptNo:       1,
		ReservationID:   "cache-res",
		VirtualKeyID:    "vk-metered",
		BillingTier:     ports.BillingTier1Metered,
		CacheClass:      ports.CacheClassUpstreamPrompt,
		GatewayCacheHit: true,
		CostTotalMicros: 10,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for gateway_cache_hit=1 with non-zero cost, got %v", err)
	}

	// 3. Persist 2 lingering 'reserved' rows + 1 'settled' row, simulate crash restart:
	// lingering 'reserved' rows must transition to 'interrupted_unsettled' without freezing budget!
	for i := 0; i < 2; i++ {
		mustOK(t, s.Reserve(ctx, ReservationRecord{
			ReservationID:  fmt.Sprintf("lingering-%d", i),
			RequestID:      fmt.Sprintf("lingering-req-%d", i),
			VirtualKeyID:   "vk-metered",
			BillingTier:    ports.BillingTier1Metered,
			ReservedMicros: 25_000,
		}))
	}
	_, err = s.Settle(ctx, ReservationRecord{
		ReservationID:       "settled-1",
		RequestID:           "settled-req-1",
		VirtualKeyID:        "vk-metered",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      5_000,
		SettledActualMicros: 1_200,
	}, LedgerRecord{
		RequestID:       "settled-req-1",
		AttemptNo:       1,
		ReservationID:   "settled-1",
		VirtualKeyID:    "vk-metered",
		BillingTier:     ports.BillingTier1Metered,
		CacheClass:      ports.CacheClassNone,
		CostTotalMicros: 1_200,
	})
	mustOK(t, err)
	mustOK(t, s.Close())

	// Reopen: verify recovery audit and non-frozen budget.
	s2, err := Open(ctx, root, StoreOptions{Now: func() time.Time { return now.Add(time.Minute) }})
	mustOK(t, err)
	audit := s2.StartupAudit()
	if audit.LedgerCorruptOrMissing || audit.RecoveredInterruptedCount != 2 || audit.UncleanRecoveriesTotal != 1 {
		t.Fatalf("unexpected startup recovery audit: %+v", audit)
	}
	usage, err := s2.QueryVirtualKeyUsage(ctx, "vk-metered", 0, 0)
	mustOK(t, err)
	if usage.InterruptedUnsettledCount != 2 || usage.SettledActualMicros != 1_200 {
		t.Fatalf("interrupted_unsettled froze or distorted spent budget: %+v", usage)
	}
	mustOK(t, s2.Close())

	// 4. Delete telemetry.db (and WAL/SHM) while leaving sentinel intact:
	// Open must detect missing ledger and enter LedgerCorruptOrMissing Fail-Closed diagnostic state!
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(root, "telemetry.db"+suffix))
	}
	degradedMissing, err := Open(ctx, root, StoreOptions{})
	mustOK(t, err)
	defer degradedMissing.Close()
	if !degradedMissing.LedgerCorruptOrMissing() || !errors.Is(degradedMissing.CheckMeteredAdmission(), ErrLedgerCorruptOrMissing) {
		t.Fatalf("missing previously-initialized telemetry.db did not trigger Fail-Closed alarm: %+v", degradedMissing.StartupAudit())
	}
	wMissing := NewGroupCommitWriter(degradedMissing, WriterOptions{})
	defer func() { _ = wMissing.Close(context.Background()) }()
	if _, err := wMissing.AcquireLedgerSlot(); !errors.Is(err, ErrLedgerCorruptOrMissing) {
		t.Fatalf("expected ErrLedgerCorruptOrMissing on AcquireLedgerSlot, got %v", err)
	}

	// 5. Corrupt telemetry.db bytes on disk: Open must enter LedgerCorruptOrMissing without overwriting forensic bytes!
	corruptRoot := t.TempDir()
	sc, err := Open(ctx, corruptRoot, StoreOptions{})
	mustOK(t, err)
	mustOK(t, sc.Close())
	garbage := []byte("corrupted-sqlite-header-bytes-do-not-overwrite")
	mustOK(t, os.WriteFile(filepath.Join(corruptRoot, "telemetry.db"), garbage, 0600))

	degradedCorrupt, err := Open(ctx, corruptRoot, StoreOptions{})
	mustOK(t, err)
	defer degradedCorrupt.Close()
	if !degradedCorrupt.LedgerCorruptOrMissing() || !errors.Is(degradedCorrupt.CheckMeteredAdmission(), ErrLedgerCorruptOrMissing) {
		t.Fatal("corrupted telemetry.db did not enter LedgerCorruptOrMissing state")
	}
	diskAfter, err := os.ReadFile(filepath.Join(corruptRoot, "telemetry.db"))
	mustOK(t, err)
	if !bytes.Equal(diskAfter, garbage) {
		t.Fatal("Open overwrote corrupted telemetry.db bytes")
	}
}

func TestFlightRecorderShredAndTrimPreserveCoResidentLedger(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	nowMs := int64(1_700_000_000_000)

	s, err := Open(ctx, root, StoreOptions{
		Now: func() time.Time { return time.UnixMilli(nowMs).UTC() },
	})
	mustOK(t, err)
	defer s.Close()

	// Seed co-resident authoritative ledger entry.
	_, err = s.Settle(ctx, ReservationRecord{
		ReservationID:       "res-keep",
		RequestID:           "req-keep",
		VirtualKeyID:        "vk-1",
		BillingTier:         ports.BillingTier1Metered,
		ReservedMicros:      1000,
		SettledActualMicros: 777,
	}, LedgerRecord{
		RequestID:       "req-keep",
		AttemptNo:       1,
		ReservationID:   "res-keep",
		VirtualKeyID:    "vk-1",
		BillingTier:     ports.BillingTier1Metered,
		CacheClass:      ports.CacheClassNone,
		CostTotalMicros: 777,
	})
	mustOK(t, err)

	// Insert flight records across DEK generations 1, 2, and 3.
	for gen := uint64(1); gen <= 3; gen++ {
		payload := bytes.Repeat([]byte{byte('A' + gen)}, 1024)
		mustOK(t, s.PutFlightRecord(ctx, FlightRecord{
			RequestID:       fmt.Sprintf("fr-gen-%d", gen),
			VirtualKeyID:    "vk-1",
			DEKGeneration:   gen,
			Ciphertext:      payload,
			CiphertextBytes: int64(len(payload)),
			CreatedAtMs:     nowMs + int64(gen)*100,
			ExpiresAtMs:     nowMs + 86_400_000,
		}, DefaultFlightRecorderMaxBytes, nowMs))
	}

	mustOK(t, s.SetFlightRecorderStatus(ctx, FlightStatusShredding, 2, 2, nowMs+500))
	deleted, err := s.DeleteFlightRecordsUpToGen(ctx, 2)
	mustOK(t, err)
	if deleted != 2 {
		t.Fatalf("expected 2 flight records shredded for gen<=2, got %d", deleted)
	}
	mustOK(t, s.SetFlightRecorderStatus(ctx, FlightStatusActiveClean, 3, 0, nowMs+600))

	if _, err := s.GetFlightRecord(ctx, "fr-gen-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gen 1 survived DeleteFlightRecordsUpToGen: %v", err)
	}
	if _, err := s.GetFlightRecord(ctx, "fr-gen-2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gen 2 survived DeleteFlightRecordsUpToGen: %v", err)
	}
	gen3, err := s.GetFlightRecord(ctx, "fr-gen-3")
	mustOK(t, err)
	if gen3.DEKGeneration != 3 || len(gen3.Ciphertext) != 1024 {
		t.Fatalf("gen 3 damaged: %+v", gen3)
	}

	// Insert two more gen 3 records (1024B each -> total 3072B) and trim budget to 1500B:
	// oldest 2 must be evicted leaving only the newest 1024B record.
	for i := 1; i <= 2; i++ {
		payload := bytes.Repeat([]byte{'Z'}, 1024)
		mustOK(t, s.PutFlightRecord(ctx, FlightRecord{
			RequestID:       fmt.Sprintf("fr-gen-3-extra-%d", i),
			VirtualKeyID:    "vk-1",
			DEKGeneration:   3,
			Ciphertext:      payload,
			CiphertextBytes: int64(len(payload)),
			CreatedAtMs:     nowMs + 1000 + int64(i)*100,
			ExpiresAtMs:     nowMs + 86_400_000,
		}, 0, nowMs))
	}
	trimmed, err := s.TrimFlightRecordsBudget(ctx, 1500, nowMs)
	mustOK(t, err)
	if trimmed != 2 {
		t.Fatalf("expected 2 oldest flight records trimmed to fit 1500B budget, got %d", trimmed)
	}
	remaining, err := s.ListFlightRecords(ctx, 10)
	mustOK(t, err)
	if len(remaining) != 1 || remaining[0].RequestID != "fr-gen-3-extra-2" {
		t.Fatalf("unexpected remaining flight records after budget trim: %+v", remaining)
	}

	meta, err := s.ReadFlightRecorderMeta(ctx)
	mustOK(t, err)
	if meta.Status != FlightStatusActiveClean || meta.ActiveDEKGen != 3 {
		t.Fatalf("unexpected flight_recorder_meta: %+v", meta)
	}

	// Co-resident telemetry_ledger row and reservation unique constraint must remain 100% intact!
	usage, err := s.QueryVirtualKeyUsage(ctx, "vk-1", 0, 0)
	mustOK(t, err)
	if usage.SettledCount != 1 || usage.SettledActualMicros != 777 || usage.LedgerCostTotalMicros != 777 {
		t.Fatalf("co-resident telemetry_ledger damaged by flight-recorder delete/trim: %+v", usage)
	}
}
