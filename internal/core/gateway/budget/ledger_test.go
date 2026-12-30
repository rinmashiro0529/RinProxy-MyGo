package budget

import (
	"errors"
	"math/rand/v2"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"

	"cpa-quota-mygo/internal/core/ports"
)

func TestT06_SameShard32ConcurrencyBarrierAnd10kMixedSettleRelease(t *testing.T) {
	if sz := unsafe.Sizeof(budgetShard{}); sz < 128 {
		t.Fatalf("expected cache-line padded budgetShard >= 128 bytes, got %d", sz)
	}

	ledger := NewLedger()
	const vk = "vk-same-shard-50k"
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverFailClosed,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 50_000, // $0.05
	}); err != nil {
		t.Fatal(err)
	}

	// Phase 1: 32 concurrent goroutines hit a release barrier competing for 50,000 micros (10,000 micros each).
	const workers = 32
	var (
		readyWG sync.WaitGroup
		doneWG  sync.WaitGroup
		startCh = make(chan struct{})
		winMu   sync.Mutex
		winners []*Reservation
		err402  atomic.Int32
		otherErr atomic.Int32
	)

	readyWG.Add(workers)
	doneWG.Add(workers)
	for i := range workers {
		go func(id int) {
			defer doneWG.Done()
			readyWG.Done()
			<-startCh
			res, err := ledger.Reserve(ReserveRequest{
				RequestID:    "req-barrier",
				VirtualKeyID: vk,
				Tier:         ports.BillingTier1Metered,
				AmountMicros: 10_000,
			})
			if err == nil {
				winMu.Lock()
				winners = append(winners, res)
				winMu.Unlock()
				return
			}
			if errors.Is(err, ErrBudgetExceeded) && HTTPStatus(err) == http.StatusPaymentRequired {
				err402.Add(1)
			} else {
				otherErr.Add(1)
			}
		}(i)
	}

	readyWG.Wait()
	close(startCh)
	doneWG.Wait()

	if otherErr.Load() != 0 {
		t.Fatalf("unexpected non-402 errors: %d", otherErr.Load())
	}
	if len(winners) != 5 {
		t.Fatalf("expected exactly 5 winners for 50,000 micros @ 10,000 each, got %d", len(winners))
	}
	if err402.Load() != workers-5 {
		t.Fatalf("expected %d HTTP 402 rejections (6th+ rejected), got %d", workers-5, err402.Load())
	}

	// Explicit 6th attempt while all 5 are still held must also be rejected with 402.
	if _, err := ledger.Reserve(ReserveRequest{
		RequestID:    "req-sixth",
		VirtualKeyID: vk,
		Tier:         ports.BillingTier1Metered,
		AmountMicros: 10_000,
	}); !errors.Is(err, ErrBudgetExceeded) || HTTPStatus(err) != http.StatusPaymentRequired {
		t.Fatalf("expected 6th reservation to fail with 402 ErrBudgetExceeded, got %v", err)
	}

	snap, ok := ledger.Snapshot(vk)
	if !ok || snap.Tier1RemainingMicros != 0 || snap.Tier1ReservedMicros != 50_000 || snap.Tier1SpentMicros != 0 {
		t.Fatalf("unexpected snapshot while 5 winners frozen: %+v", snap)
	}

	// Verify idempotent single-winner finalization on each of the 5 frozen reservations.
	for _, w := range winners {
		if err := w.Release(); err != nil {
			t.Fatalf("Release failed: %v", err)
		}
		if err := w.Release(); !errors.Is(err, ErrReservationFinalized) {
			t.Fatalf("second Release should fail with ErrReservationFinalized, got %v", err)
		}
		if err := w.Settle(5_000); !errors.Is(err, ErrReservationFinalized) {
			t.Fatalf("Settle after Release should fail with ErrReservationFinalized, got %v", err)
		}
	}

	snap, _ = ledger.Snapshot(vk)
	if snap.Tier1RemainingMicros != 50_000 || snap.Tier1ReservedMicros != 0 || snap.Tier1SpentMicros != 0 {
		t.Fatalf("balance not restored to 50,000 after release: %+v", snap)
	}

	// Phase 2: 10,000+ rounds of mixed concurrent Reserve / Settle / Release on the same shard.
	const limitMicros = int64(250_000)
	const vkStress = "vk-stress-10k"
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vkStress,
		Spillover:         ports.SpilloverFailClosed,
		Tier1Enabled:      true,
		Tier1BudgetMicros: limitMicros,
	}); err != nil {
		t.Fatal(err)
	}

	const totalRounds = 12_800 // 400 rounds * 32 concurrent workers = 12,800 (>= 10,000)
	const perWorker = totalRounds / workers
	var (
		stressWG     sync.WaitGroup
		totalSettled atomic.Int64
		violation    atomic.Bool
	)
	stressWG.Add(workers)
	for w := range workers {
		go func(workerID int) {
			defer stressWG.Done()
			rng := rand.New(rand.NewPCG(uint64(workerID)+1, 0xC0FFEE))
			for r := range perWorker {
				reserveAmt := int64(1_000 + rng.IntN(9_001)) // 1,000..10,000
				res, err := ledger.Reserve(ReserveRequest{
					RequestID:    "stress",
					VirtualKeyID: vkStress,
					Tier:         ports.BillingTier1Metered,
					AmountMicros: reserveAmt,
				})
				if err != nil {
					if !errors.Is(err, ErrBudgetExceeded) {
						violation.Store(true)
					}
					continue
				}

				// Observe mid-flight invariants: never negative remaining, never negative reserved, never overspent.
				if r%16 == 0 {
					s, _ := ledger.Snapshot(vkStress)
					if s.Tier1RemainingMicros < 0 || s.Tier1ReservedMicros < 0 || s.Tier1SpentMicros > limitMicros {
						violation.Store(true)
					}
				}

				switch rng.IntN(4) {
				case 0, 1:
					// Release full reservation so budget keeps cycling across all 10k+ rounds.
					if err := res.Release(); err != nil {
						violation.Store(true)
					}
				case 2:
					// Settle small actual cost (1..25 micros) to exercise partial refund path across thousands of commits.
					actual := int64(1 + rng.IntN(25))
					if err := res.Settle(actual); err != nil {
						violation.Store(true)
					} else {
						totalSettled.Add(actual)
					}
				default:
					// Settle 0 actual cost (full refund on settle path).
					if err := res.Settle(0); err != nil {
						violation.Store(true)
					}
				}
			}
		}(w)
	}
	stressWG.Wait()

	if violation.Load() {
		t.Fatal("detected budget invariant violation under concurrent stress")
	}

	finalSnap, _ := ledger.Snapshot(vkStress)
	if finalSnap.Tier1RemainingMicros < 0 {
		t.Fatalf("negative remaining balance: %d", finalSnap.Tier1RemainingMicros)
	}
	if finalSnap.Tier1ReservedMicros != 0 {
		t.Fatalf("expected 0 reserved at quiescence, got %d", finalSnap.Tier1ReservedMicros)
	}
	if finalSnap.Tier1SpentMicros > limitMicros {
		t.Fatalf("overspend detected: spent=%d > limit=%d", finalSnap.Tier1SpentMicros, limitMicros)
	}
	if finalSnap.Tier1SpentMicros != totalSettled.Load() {
		t.Fatalf("spent mismatch: ledger=%d vs sum=%d", finalSnap.Tier1SpentMicros, totalSettled.Load())
	}
	if finalSnap.Tier1SpentMicros+finalSnap.Tier1ReservedMicros+finalSnap.Tier1RemainingMicros != limitMicros {
		t.Fatalf("conservation violated: spent(%d)+reserved(%d)+rem(%d) != limit(%d)",
			finalSnap.Tier1SpentMicros, finalSnap.Tier1ReservedMicros, finalSnap.Tier1RemainingMicros, limitMicros)
	}
}

func TestT07_Tier0Tier1FailClosedBidirectionalFirewall(t *testing.T) {
	ledger := NewLedger()

	// Direction A: Tier 0 exhausted with default FAIL_CLOSED -> Tier 1 hits MUST equal 0 and Tier 1 balance untouched.
	const vkA = "vk-tier0-to-tier1-firewall"
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vkA,
		// Omit Spillover to also verify default == ports.SpilloverFailClosed!
		Tier0Enabled:      true,
		Tier0LimitUnits:   3,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 100_000,
	}); err != nil {
		t.Fatal(err)
	}

	for i := range 3 {
		res, err := ledger.Reserve(ReserveRequest{
			RequestID:    "t0-ok",
			VirtualKeyID: vkA,
			Tier:         ports.BillingTier0Subscription,
			AmountMicros: 5_000, // Even if caller passes a Tier 1 estimate, Tier 0 must reserve 0 microdollars!
		})
		if err != nil {
			t.Fatalf("expected Tier 0 admission #%d, got %v", i+1, err)
		}
		if res.EffectiveTier() != ports.BillingTier0Subscription || res.ReservedMicros() != 0 {
			t.Fatalf("Tier 0 reservation must have 0 microdollars: tier=%s micros=%d", res.EffectiveTier(), res.ReservedMicros())
		}
		// Tier 0 strictly forbids settling non-zero microdollars.
		if err := res.Settle(100); !errors.Is(err, ErrInvalidAmount) {
			t.Fatalf("expected ErrInvalidAmount when settling non-zero microdollars on Tier 0, got %v", err)
		}
		if err := res.Settle(0); err != nil {
			t.Fatalf("expected Settle(0) on Tier 0 to succeed, got %v", err)
		}
	}

	// Now Tier 0 has 0 remaining units. Blast 50 more Tier 0 requests.
	for range 50 {
		res, err := ledger.Reserve(ReserveRequest{
			RequestID:    "t0-exhausted",
			VirtualKeyID: vkA,
			Tier:         ports.BillingTier0Subscription,
			AmountMicros: 5_000,
		})
		if res != nil || !errors.Is(err, ErrSpilloverBlocked) || !errors.Is(err, ErrTier0Exhausted) {
			t.Fatalf("expected FAIL_CLOSED firewall rejection, got res=%v err=%v", res, err)
		}
		if HTTPStatus(err) != http.StatusPaymentRequired {
			t.Fatalf("expected status 402, got %d", HTTPStatus(err))
		}
	}

	snapA, _ := ledger.Snapshot(vkA)
	if snapA.Spillover != ports.SpilloverFailClosed {
		t.Fatalf("expected default SpilloverFailClosed, got %s", snapA.Spillover)
	}
	if snapA.Tier1Attempts != 0 || snapA.Tier1Admitted != 0 || snapA.Tier1RemainingMicros != 100_000 {
		t.Fatalf("FIREWALL BREACH (Tier0->Tier1): Tier 1 touched! attempts=%d admitted=%d remaining=%d",
			snapA.Tier1Attempts, snapA.Tier1Admitted, snapA.Tier1RemainingMicros)
	}

	// Direction B: Tier 1 exhausted -> NEVER touches Tier 0 (both under FAIL_CLOSED and even under SpilloverAllow!).
	for _, policy := range []ports.SpilloverPolicy{ports.SpilloverFailClosed, ports.SpilloverAllow} {
		vkB := "vk-tier1-to-tier0-" + string(policy)
		if err := ledger.ConfigureKey(KeyBudgetConfig{
			VirtualKeyID:      vkB,
			Spillover:         policy,
			Tier0Enabled:      true,
			Tier0LimitUnits:   10,
			Tier1Enabled:      true,
			Tier1BudgetMicros: 20_000,
		}); err != nil {
			t.Fatal(err)
		}

		for range 2 {
			res, err := ledger.Reserve(ReserveRequest{
				RequestID:    "t1-ok",
				VirtualKeyID: vkB,
				Tier:         ports.BillingTier1Metered,
				AmountMicros: 10_000,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := res.Settle(10_000); err != nil {
				t.Fatal(err)
			}
		}

		// Tier 1 is now at 0 microdollars; blast 50 more Tier 1 requests.
		for range 50 {
			res, err := ledger.Reserve(ReserveRequest{
				RequestID:    "t1-exhausted",
				VirtualKeyID: vkB,
				Tier:         ports.BillingTier1Metered,
				AmountMicros: 10_000,
			})
			if res != nil || !errors.Is(err, ErrBudgetExceeded) || HTTPStatus(err) != http.StatusPaymentRequired {
				t.Fatalf("policy=%s: expected ErrBudgetExceeded (402), got res=%v err=%v", policy, res, err)
			}
		}

		snapB, _ := ledger.Snapshot(vkB)
		if snapB.Tier0Attempts != 0 || snapB.Tier0Admitted != 0 || snapB.Tier0RemainingUnits != 10 {
			t.Fatalf("FIREWALL BREACH (Tier1->Tier0, policy=%s): Tier 0 touched! attempts=%d admitted=%d remaining=%d",
				policy, snapB.Tier0Attempts, snapB.Tier0Admitted, snapB.Tier0RemainingUnits)
		}
	}
}

func TestConfigureKeyPreservesConsumedBudget(t *testing.T) {
	ledger := NewLedger()
	const vk = "vk-preserve-consumed-budget"

	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverFailClosed,
		Tier0Enabled:      true,
		Tier0LimitUnits:   10,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 100_000,
	}); err != nil {
		t.Fatal(err)
	}

	// Consume 35,000 micros on Tier 1 (reserve 40,000, settle 35,000 -> refund 5,000) and 3 units on Tier 0.
	res1, err := ledger.Reserve(ReserveRequest{
		RequestID:    "req-t1-1",
		VirtualKeyID: vk,
		Tier:         ports.BillingTier1Metered,
		AmountMicros: 40_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := res1.Settle(35_000); err != nil {
		t.Fatal(err)
	}
	res0, err := ledger.Reserve(ReserveRequest{
		RequestID:    "req-t0-1",
		VirtualKeyID: vk,
		Tier:         ports.BillingTier0Subscription,
		Tier0Units:   3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := res0.Settle(0); err != nil {
		t.Fatal(err)
	}

	// 1. Metadata/policy update with unchanged limits must NOT reset remaining back to full limit.
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverAllow,
		Tier0Enabled:      true,
		Tier0LimitUnits:   10,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 100_000,
	}); err != nil {
		t.Fatal(err)
	}
	snap, ok := ledger.Snapshot(vk)
	if !ok {
		t.Fatal("expected snapshot after metadata reconfigure")
	}
	if snap.Tier1LimitMicros != 100_000 || snap.Tier1RemainingMicros != 65_000 || snap.Tier1SpentMicros != 35_000 {
		t.Fatalf("expected Tier1 limit=100000 remaining=65000 spent=35000, got %+v", snap)
	}
	if snap.Tier0LimitUnits != 10 || snap.Tier0RemainingUnits != 7 || snap.Tier0SpentUnits != 3 {
		t.Fatalf("expected Tier0 limit=10 remaining=7 spent=3, got %+v", snap)
	}

	// 2. Raising limits preserves already-consumed delta.
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverAllow,
		Tier0Enabled:      true,
		Tier0LimitUnits:   20,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 150_000,
	}); err != nil {
		t.Fatal(err)
	}
	snap, _ = ledger.Snapshot(vk)
	if snap.Tier1LimitMicros != 150_000 || snap.Tier1RemainingMicros != 115_000 {
		t.Fatalf("expected Tier1 limit=150000 remaining=115000 after raise, got %+v", snap)
	}
	if snap.Tier0LimitUnits != 20 || snap.Tier0RemainingUnits != 17 {
		t.Fatalf("expected Tier0 limit=20 remaining=17 after raise, got %+v", snap)
	}

	// 3. Active unsettled reservation (15,000 micros) plus prior spent (35,000 micros) = 50,000 consumed delta.
	if _, err := ledger.Reserve(ReserveRequest{
		RequestID:    "req-t1-inflight",
		VirtualKeyID: vk,
		Tier:         ports.BillingTier1Metered,
		AmountMicros: 15_000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverAllow,
		Tier0Enabled:      true,
		Tier0LimitUnits:   20,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 80_000,
	}); err != nil {
		t.Fatal(err)
	}
	snap, _ = ledger.Snapshot(vk)
	if snap.Tier1LimitMicros != 80_000 || snap.Tier1RemainingMicros != 30_000 {
		t.Fatalf("expected Tier1 limit=80000 remaining=30000 after lower with inflight hold, got %+v", snap)
	}

	// 4. Lowering limit below already consumed amount clamps remaining at 0 and blocks further reservations.
	if err := ledger.ConfigureKey(KeyBudgetConfig{
		VirtualKeyID:      vk,
		Spillover:         ports.SpilloverAllow,
		Tier0Enabled:      true,
		Tier0LimitUnits:   2,
		Tier1Enabled:      true,
		Tier1BudgetMicros: 20_000,
	}); err != nil {
		t.Fatal(err)
	}
	snap, _ = ledger.Snapshot(vk)
	if snap.Tier1RemainingMicros != 0 || snap.Tier0RemainingUnits != 0 {
		t.Fatalf("expected remaining clamped at 0 when new limit < spent, got %+v", snap)
	}
	if _, err := ledger.Reserve(ReserveRequest{
		RequestID:    "req-t1-after-clamp",
		VirtualKeyID: vk,
		Tier:         ports.BillingTier1Metered,
		AmountMicros: 1,
	}); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded after limit lowered below spent, got %v", err)
	}
}
