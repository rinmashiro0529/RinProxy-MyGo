package flight_recorder

import (
	"context"
	"errors"
	"slices"

	"cpa-quota-mygo/internal/core/telemetry"
)

// TelemetryPersistence adapts *telemetry.Store to RecordPersistence so
// FlightRecorder shares telemetry.db's serialized writer gate and reader pool
// without opening competing SQLite handles or truncating shared WAL files.
type TelemetryPersistence struct {
	store *telemetry.Store
}

func NewTelemetryPersistence(store *telemetry.Store) *TelemetryPersistence {
	if store == nil {
		return nil
	}
	return &TelemetryPersistence{store: store}
}

func (p *TelemetryPersistence) LoadMeta(ctx context.Context) (RecorderMeta, error) {
	if p == nil || p.store == nil || p.store.LedgerCorruptOrMissing() {
		return RecorderMeta{Status: MetaStatusDisabled}, nil
	}
	m, err := p.store.ReadFlightRecorderMeta(ctx)
	if err != nil {
		if errors.Is(err, telemetry.ErrNotFound) {
			return RecorderMeta{Status: MetaStatusActiveClean}, nil
		}
		if errors.Is(err, telemetry.ErrLedgerCorruptOrMissing) {
			return RecorderMeta{Status: MetaStatusDisabled}, nil
		}
		return RecorderMeta{}, err
	}
	var st MetaStatus
	switch m.Status {
	case telemetry.FlightStatusShredding:
		st = MetaStatusShredding
	case telemetry.FlightStatusDisabled, telemetry.FlightStatusVaultUnavailable, telemetry.FlightStatusShredIncomplete:
		st = MetaStatusDisabled
	default:
		st = MetaStatusActiveClean
	}
	return RecorderMeta{
		Status:       st,
		TargetDEKGen: m.TargetDEKGen,
		UpdatedAtMs:  m.UpdatedAtMs,
	}, nil
}

func (p *TelemetryPersistence) SaveMeta(ctx context.Context, meta RecorderMeta) error {
	if p == nil || p.store == nil || p.store.LedgerCorruptOrMissing() {
		return nil
	}
	var st telemetry.FlightRecorderStatus
	switch meta.Status {
	case MetaStatusShredding:
		st = telemetry.FlightStatusShredding
	case MetaStatusDisabled:
		st = telemetry.FlightStatusDisabled
	default:
		st = telemetry.FlightStatusActiveClean
	}
	return p.store.SetFlightRecorderStatus(ctx, st, meta.TargetDEKGen, meta.TargetDEKGen, meta.UpdatedAtMs)
}

func (p *TelemetryPersistence) AppendAndPrune(ctx context.Context, recs []StoredRecord, nowMs int64, maxCiphertextBytes int64) error {
	if p == nil || p.store == nil || p.store.LedgerCorruptOrMissing() {
		return telemetry.ErrLedgerCorruptOrMissing
	}
	for _, r := range recs {
		err := p.store.PutFlightRecord(ctx, telemetry.FlightRecord{
			RequestID:        r.RequestID,
			VirtualKeyID:     r.VirtualKeyID,
			DEKGeneration:    r.DEKGeneration,
			Ciphertext:       r.Ciphertext,
			CiphertextBytes:  int64(len(r.Ciphertext)),
			PayloadTruncated: r.PayloadTruncated,
			CreatedAtMs:      r.CreatedAtMs,
			ExpiresAtMs:      r.ExpiresAtMs,
		}, maxCiphertextBytes, nowMs)
		if err != nil {
			return err
		}
	}
	if len(recs) == 0 && maxCiphertextBytes >= 0 {
		_, err := p.store.TrimFlightRecordsBudget(ctx, maxCiphertextBytes, nowMs)
		return err
	}
	return nil
}

func (p *TelemetryPersistence) ListRecords(ctx context.Context, limit int) ([]StoredRecord, error) {
	if p == nil || p.store == nil || p.store.LedgerCorruptOrMissing() {
		return nil, telemetry.ErrLedgerCorruptOrMissing
	}
	rows, err := p.store.ListFlightRecords(ctx, limit)
	if err != nil {
		return nil, err
	}
	// telemetry.Store.ListFlightRecords orders DESC; reverse to chronological ASC.
	slices.Reverse(rows)
	out := make([]StoredRecord, 0, len(rows))
	for i, r := range rows {
		out = append(out, StoredRecord{
			Seq:              int64(i + 1),
			RequestID:        r.RequestID,
			VirtualKeyID:     r.VirtualKeyID,
			DEKGeneration:    r.DEKGeneration,
			CreatedAtMs:      r.CreatedAtMs,
			ExpiresAtMs:      r.ExpiresAtMs,
			PayloadTruncated: r.PayloadTruncated,
			CiphertextBytes:  r.CiphertextBytes,
			Ciphertext:       r.Ciphertext,
		})
	}
	return out, nil
}

func (p *TelemetryPersistence) CompleteShredTx(ctx context.Context, upToGen uint64, nowMs int64) (int64, error) {
	if p == nil || p.store == nil {
		return 0, telemetry.ErrInvalid
	}
	deleted, err := p.store.DeleteFlightRecordsUpToGen(ctx, upToGen)
	if err != nil {
		return deleted, err
	}
	if err := p.store.SetFlightRecorderStatus(ctx, telemetry.FlightStatusActiveClean, upToGen+1, upToGen, nowMs); err != nil {
		return deleted, err
	}
	return deleted, nil
}

var _ RecordPersistence = (*TelemetryPersistence)(nil)
