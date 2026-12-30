package flight_recorder

import "context"

type MetaStatus string

const (
	MetaStatusActiveClean MetaStatus = "active_clean"
	MetaStatusShredding   MetaStatus = "shredding"
	MetaStatusDisabled    MetaStatus = "disabled"
)

type RecorderMeta struct {
	Status       MetaStatus
	TargetDEKGen uint64
	UpdatedAtMs  int64
}

type StoredRecord struct {
	Seq              int64
	RequestID        string
	VirtualKeyID     string
	DEKGeneration    uint64
	CreatedAtMs      int64
	ExpiresAtMs      int64
	PayloadTruncated bool
	CiphertextBytes  int64
	Ciphertext       []byte
}

// RecordPersistence defines the narrow persistence port for encrypted flight
// records so FlightRecorder remains decoupled from concrete telemetry stores
// and Core packages never import native OS/driver adapters.
type RecordPersistence interface {
	LoadMeta(ctx context.Context) (RecorderMeta, error)
	SaveMeta(ctx context.Context, meta RecorderMeta) error
	AppendAndPrune(ctx context.Context, recs []StoredRecord, nowMs int64, maxCiphertextBytes int64) error
	ListRecords(ctx context.Context, limit int) ([]StoredRecord, error)
	CompleteShredTx(ctx context.Context, upToGen uint64, nowMs int64) (deletedRows int64, err error)
}
