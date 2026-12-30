package flight_recorder

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const (
	MaxRecordPlaintextBytes   = 2 * 1024 * 1024
	DefaultMaxCiphertextBytes = 64 * 1024 * 1024
	DefaultRetention          = 24 * time.Hour
	DefaultQueueSize          = 256
	maxDecompressedFrameBytes = 8 * 1024 * 1024
)

type ShredFaultStep string

const (
	FaultAfterTombstone  ShredFaultStep = "after_tombstone"
	FaultAfterKeyDestroy ShredFaultStep = "after_key_destroy"
)

type Config struct {
	Persistence        RecordPersistence
	Cipher             ports.AEADCipher
	Scrubber           *Scrubber
	Clock              ports.Clock
	QueueSize          int
	MaxPlaintextBytes  int
	MaxCiphertextBytes int64
	Retention          time.Duration
	FaultHook          func(ShredFaultStep) error
}

type CaptureEvent struct {
	RequestID        string
	VirtualKeyID     string
	Protocol         ports.WireProtocol
	Model            string
	StatusCode       int
	RequestHeaders   http.Header
	ResponseHeaders  http.Header
	RequestBody      []byte
	ResponseBody     []byte
	UpstreamEcho     []byte
	ErrorMessage     string
	PayloadTruncated bool
}

type EnqueueResult struct {
	Accepted         bool
	QueueFull        bool
	PayloadTruncated bool
}

type scrubbedFrame struct {
	RequestID        string              `json:"request_id"`
	VirtualKeyID     string              `json:"virtual_key_id"`
	Protocol         ports.WireProtocol  `json:"protocol,omitempty"`
	Model            string              `json:"model,omitempty"`
	StatusCode       int                 `json:"status_code,omitempty"`
	RequestHeaders   map[string][]string `json:"request_headers,omitempty"`
	ResponseHeaders  map[string][]string `json:"response_headers,omitempty"`
	RequestBody      string              `json:"request_body,omitempty"`
	ResponseBody     string              `json:"response_body,omitempty"`
	UpstreamEcho     string              `json:"upstream_echo,omitempty"`
	ErrorMessage     string              `json:"error_message,omitempty"`
	PayloadTruncated bool                `json:"payload_truncated"`
}

type DecryptedRecord struct {
	Seq              int64
	DEKGeneration    uint64
	CreatedAtMs      int64
	ExpiresAtMs      int64
	RequestID        string
	VirtualKeyID     string
	Protocol         ports.WireProtocol
	Model            string
	StatusCode       int
	RequestHeaders   map[string][]string
	ResponseHeaders  map[string][]string
	RequestBody      string
	ResponseBody     string
	UpstreamEcho     string
	ErrorMessage     string
	PayloadTruncated bool
}

type ReadStats struct {
	Decrypted       int
	SkippedCorrupt  int
	SkippedShredded int
}

type RecorderStatus struct {
	Enabled          bool
	Shredding        bool
	DisabledReason   string
	DEKGeneration    uint64
	Enqueued         int64
	Persisted        int64
	DroppedQueueFull int64
	SealFailures     int64
}

type rawWorkEvent struct {
	requestID        string
	virtualKeyID     string
	protocol         ports.WireProtocol
	model            string
	statusCode       int
	reqHeaders       map[string][]string
	respHeaders      map[string][]string
	reqBody          []byte
	respBody         []byte
	upstreamEcho     []byte
	errMsg           []byte
	payloadTruncated bool
}

func (e *rawWorkEvent) zeroize() {
	if e == nil {
		return
	}
	clear(e.reqBody)
	clear(e.respBody)
	clear(e.upstreamEcho)
	clear(e.errMsg)
}

type workItem struct {
	event     *rawWorkEvent
	flushDone chan error
}

// Recorder implements the lock-free async flight recorder with double-pass
// secret scrubbing, flate compression, Vault-backed XChaCha20-Poly1305 AEAD,
// 64 MiB / 24h ring pruning, and shared-SQLite-safe generation CryptoShred.
type Recorder struct {
	store              RecordPersistence
	cipher             ports.AEADCipher
	scrubber           *Scrubber
	clock              ports.Clock
	maxPlaintextBytes  int
	maxCiphertextBytes int64
	retention          time.Duration
	faultHook          func(ShredFaultStep) error

	enabled        atomic.Bool
	shredding      atomic.Bool
	closed         atomic.Bool
	disabledReason atomic.Value // string

	shredMu  sync.Mutex
	queue    chan workItem
	stopCh   chan struct{}
	workerWG sync.WaitGroup

	enqueued         atomic.Int64
	persisted        atomic.Int64
	droppedQueueFull atomic.Int64
	sealFailures     atomic.Int64
}

func New(ctx context.Context, cfg Config) (*Recorder, error) {
	if cfg.Persistence == nil {
		return nil, errors.New("missing_record_persistence")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.SystemClock{}
	}
	scrubber := cfg.Scrubber
	if scrubber == nil {
		scrubber = NewScrubber()
	}
	qSize := cfg.QueueSize
	if qSize <= 0 {
		qSize = DefaultQueueSize
	}
	maxPlain := cfg.MaxPlaintextBytes
	if maxPlain <= 0 {
		maxPlain = MaxRecordPlaintextBytes
	}
	maxCipher := cfg.MaxCiphertextBytes
	if maxCipher <= 0 {
		maxCipher = DefaultMaxCiphertextBytes
	}
	retention := cfg.Retention
	if retention <= 0 {
		retention = DefaultRetention
	}

	r := &Recorder{
		store:              cfg.Persistence,
		cipher:             cfg.Cipher,
		scrubber:           scrubber,
		clock:              clock,
		maxPlaintextBytes:  maxPlain,
		maxCiphertextBytes: maxCipher,
		retention:          retention,
		faultHook:          cfg.FaultHook,
		queue:              make(chan workItem, qSize),
		stopCh:             make(chan struct{}),
	}
	r.disabledReason.Store("")

	// Check persistent tombstone and idempotently complete any interrupted CryptoShred.
	meta, err := r.store.LoadMeta(ctx)
	if err != nil {
		return nil, err
	}
	if meta.Status == MetaStatusShredding && meta.TargetDEKGen > 0 {
		if r.cipher == nil {
			r.enabled.Store(false)
			r.disabledReason.Store("shred_incomplete")
			return nil, ports.ErrShredIncomplete
		}
		if _, err := r.cipher.RotateAndDestroyOldKey(meta.TargetDEKGen); err != nil {
			r.enabled.Store(false)
			r.disabledReason.Store("shred_incomplete")
			return nil, err
		}
		if _, err := r.store.CompleteShredTx(ctx, meta.TargetDEKGen, r.clock.NowUTC().UnixMilli()); err != nil {
			r.enabled.Store(false)
			r.disabledReason.Store("shred_incomplete")
			return nil, err
		}
	}

	if r.cipher == nil || !r.cipher.Available() || meta.Status == MetaStatusDisabled {
		r.enabled.Store(false)
		if meta.Status == MetaStatusDisabled {
			r.disabledReason.Store("disabled_by_operator")
		} else {
			r.disabledReason.Store("vault_unavailable")
		}
	} else {
		r.enabled.Store(true)
	}

	r.workerWG.Add(1)
	go r.workerLoop()
	return r, nil
}

func (r *Recorder) Scrubber() *Scrubber { return r.scrubber }

func (r *Recorder) RegisterVaultSecrets(fragments ...string) {
	r.scrubber.RegisterVaultSecrets(fragments...)
}

func (r *Recorder) Status() RecorderStatus {
	reason, _ := r.disabledReason.Load().(string)
	var gen uint64
	if r.cipher != nil && r.cipher.Available() {
		gen, _ = r.cipher.CurrentGeneration()
	}
	return RecorderStatus{
		Enabled:          r.enabled.Load() && !r.shredding.Load() && !r.closed.Load(),
		Shredding:        r.shredding.Load(),
		DisabledReason:   reason,
		DEKGeneration:    gen,
		Enqueued:         r.enqueued.Load(),
		Persisted:        r.persisted.Load(),
		DroppedQueueFull: r.droppedQueueFull.Load(),
		SealFailures:     r.sealFailures.Load(),
	}
}

func (r *Recorder) SetEnabled(ctx context.Context, enabled bool) error {
	r.shredMu.Lock()
	defer r.shredMu.Unlock()
	if !enabled {
		r.enabled.Store(false)
		r.disabledReason.Store("disabled_by_operator")
		return r.store.SaveMeta(ctx, RecorderMeta{
			Status:      MetaStatusDisabled,
			UpdatedAtMs: r.clock.NowUTC().UnixMilli(),
		})
	}
	if r.cipher == nil || !r.cipher.Available() {
		r.enabled.Store(false)
		r.disabledReason.Store("vault_unavailable")
		return ports.ErrAEADUnavailable
	}
	r.disabledReason.Store("")
	r.enabled.Store(true)
	return r.store.SaveMeta(ctx, RecorderMeta{
		Status:      MetaStatusActiveClean,
		UpdatedAtMs: r.clock.NowUTC().UnixMilli(),
	})
}

func copyCappedSlice(src []byte, budget *int, truncated *bool) []byte {
	if len(src) == 0 {
		return nil
	}
	if *budget <= 0 {
		*truncated = true
		return nil
	}
	take := len(src)
	if take > *budget {
		take = *budget
		*truncated = true
	}
	*budget -= take
	dst := make([]byte, take)
	copy(dst, src[:take])
	return dst
}

// Enqueue copies up to 2 MiB of capture bytes and submits to the async worker
// without blocking the SSE streaming hot path (0 mutexes, 0 disk I/O).
func (r *Recorder) Enqueue(ev CaptureEvent) EnqueueResult {
	if r == nil || !r.enabled.Load() || r.shredding.Load() || r.closed.Load() {
		return EnqueueResult{Accepted: false, PayloadTruncated: ev.PayloadTruncated}
	}
	if ev.RequestID == "" {
		return EnqueueResult{Accepted: false}
	}

	remBudget := r.maxPlaintextBytes
	truncated := ev.PayloadTruncated

	raw := &rawWorkEvent{
		requestID:    ev.RequestID,
		virtualKeyID: ev.VirtualKeyID,
		protocol:     ev.Protocol,
		model:        ev.Model,
		statusCode:   ev.StatusCode,
		// Strip non-allowlisted headers immediately before queuing in RAM.
		reqHeaders:   FilterAllowlistedHeaders(ev.RequestHeaders),
		respHeaders:  FilterAllowlistedHeaders(ev.ResponseHeaders),
		reqBody:      copyCappedSlice(ev.RequestBody, &remBudget, &truncated),
		respBody:     copyCappedSlice(ev.ResponseBody, &remBudget, &truncated),
		upstreamEcho: copyCappedSlice(ev.UpstreamEcho, &remBudget, &truncated),
		errMsg:       copyCappedSlice([]byte(ev.ErrorMessage), &remBudget, &truncated),
	}
	raw.payloadTruncated = truncated

	if !r.enabled.Load() || r.shredding.Load() || r.closed.Load() {
		raw.zeroize()
		return EnqueueResult{Accepted: false, PayloadTruncated: truncated}
	}

	select {
	case r.queue <- workItem{event: raw}:
		r.enqueued.Add(1)
		return EnqueueResult{Accepted: true, PayloadTruncated: truncated}
	default:
		raw.zeroize()
		r.droppedQueueFull.Add(1)
		return EnqueueResult{Accepted: false, QueueFull: true, PayloadTruncated: true}
	}
}

func (r *Recorder) Flush(ctx context.Context) error {
	if r == nil || r.closed.Load() {
		return nil
	}
	done := make(chan error, 1)
	select {
	case r.queue <- workItem{flushDone: done}:
	case <-r.stopCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-done:
		return err
	case <-r.stopCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Recorder) Close() error {
	if r == nil || !r.closed.CompareAndSwap(false, true) {
		return nil
	}
	r.enabled.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = r.Flush(ctx)
	cancel()
	close(r.stopCh)
	r.workerWG.Wait()
	return nil
}

func (r *Recorder) workerLoop() {
	defer r.workerWG.Done()
	bgCtx := context.Background()

	for {
		select {
		case <-r.stopCh:
			// Drain any residual flush barriers so callers never hang on shutdown.
			for {
				select {
				case item := <-r.queue:
					if item.event != nil {
						item.event.zeroize()
					}
					if item.flushDone != nil {
						item.flushDone <- nil
					}
				default:
					return
				}
			}
		case item := <-r.queue:
			if item.flushDone != nil {
				item.flushDone <- nil
				continue
			}
			if item.event != nil {
				r.persistOne(bgCtx, item.event)
			}
		}
	}
}

func (r *Recorder) persistOne(ctx context.Context, ev *rawWorkEvent) {
	defer ev.zeroize()

	if r.cipher == nil || !r.cipher.Available() {
		r.enabled.Store(false)
		r.disabledReason.Store("vault_unavailable")
		return
	}

	// Scrub remaining allowlisted header values through Pass 1B + Pass 2.
	for k, vals := range ev.reqHeaders {
		for i, v := range vals {
			vals[i] = r.scrubber.ScrubString(v)
		}
		ev.reqHeaders[k] = vals
	}
	for k, vals := range ev.respHeaders {
		for i, v := range vals {
			vals[i] = r.scrubber.ScrubString(v)
		}
		ev.respHeaders[k] = vals
	}

	frame := scrubbedFrame{
		RequestID:        ev.requestID,
		VirtualKeyID:     ev.virtualKeyID,
		Protocol:         ev.protocol,
		Model:            ev.model,
		StatusCode:       ev.statusCode,
		RequestHeaders:   ev.reqHeaders,
		ResponseHeaders:  ev.respHeaders,
		RequestBody:      r.scrubber.ScrubString(string(ev.reqBody)),
		ResponseBody:     r.scrubber.ScrubString(string(ev.respBody)),
		UpstreamEcho:     r.scrubber.ScrubString(string(ev.upstreamEcho)),
		ErrorMessage:     r.scrubber.ScrubString(string(ev.errMsg)),
		PayloadTruncated: ev.payloadTruncated,
	}
	// Clear unscrubbed input slices immediately before compression & disk I/O.
	ev.zeroize()

	jsonBytes, err := json.Marshal(frame)
	if err != nil {
		return
	}
	defer clear(jsonBytes)

	var compBuf bytes.Buffer
	zw, err := flate.NewWriter(&compBuf, flate.DefaultCompression)
	if err != nil {
		return
	}
	if _, err := zw.Write(jsonBytes); err != nil {
		_ = zw.Close()
		return
	}
	if err := zw.Close(); err != nil {
		return
	}
	compressed := compBuf.Bytes()
	defer clear(compressed)

	nowMs := r.clock.NowUTC().UnixMilli()
	expiresAtMs := nowMs + r.retention.Milliseconds()

	gen, err := r.cipher.CurrentGeneration()
	if err != nil {
		r.sealFailures.Add(1)
		if !r.cipher.Available() {
			r.enabled.Store(false)
			r.disabledReason.Store("vault_unavailable")
		}
		return
	}

	aad := ports.AEADRecordAAD{
		RequestID:     ev.requestID,
		VirtualKeyID:  ev.virtualKeyID,
		DEKGeneration: gen,
		ExpiresAtMs:   expiresAtMs,
	}
	sealedGen, ct, err := r.cipher.Seal(aad, compressed)
	if err == nil && sealedGen != aad.DEKGeneration {
		aad.DEKGeneration = sealedGen
		sealedGen, ct, err = r.cipher.Seal(aad, compressed)
	}
	if err != nil {
		r.sealFailures.Add(1)
		if !r.cipher.Available() {
			r.enabled.Store(false)
			r.disabledReason.Store("vault_unavailable")
		}
		return
	}

	rec := StoredRecord{
		RequestID:        ev.requestID,
		VirtualKeyID:     ev.virtualKeyID,
		DEKGeneration:    sealedGen,
		CreatedAtMs:      nowMs,
		ExpiresAtMs:      expiresAtMs,
		PayloadTruncated: ev.payloadTruncated,
		CiphertextBytes:  int64(len(ct)),
		Ciphertext:       ct,
	}
	if err := r.store.AppendAndPrune(ctx, []StoredRecord{rec}, nowMs, r.maxCiphertextBytes); err == nil {
		r.persisted.Add(1)
	}
}

// CryptoShred executes the shared-DB-safe 3-step generation shred protocol:
// 1. Stop recording, drain in-flight writers, and persist status='shredding', target_dek_gen=G tombstone;
// 2. Rotate to a fresh Vault DEK and destroy + verify-delete all Vault DEK slots 1..G;
// 3. Execute standard SQL DELETE FROM flight_records WHERE dek_generation <= G + status='active_clean'.
func (r *Recorder) CryptoShred(ctx context.Context) error {
	r.shredMu.Lock()
	defer r.shredMu.Unlock()

	if r.cipher == nil {
		r.enabled.Store(false)
		r.disabledReason.Store("vault_unavailable")
		return ports.ErrAEADUnavailable
	}

	// Step 1a: Pause recording and drain all queued/in-flight async writes.
	r.shredding.Store(true)
	if err := r.Flush(ctx); err != nil {
		return err
	}

	meta, err := r.store.LoadMeta(ctx)
	if err != nil {
		return err
	}
	targetGen := meta.TargetDEKGen
	if curGen, genErr := r.cipher.CurrentGeneration(); genErr == nil && curGen > targetGen {
		targetGen = curGen
	}
	if targetGen == 0 {
		targetGen = 1
	}

	// Step 1b: Write crash-recoverable 'shredding' tombstone with target_dek_gen = G.
	if err := r.store.SaveMeta(ctx, RecorderMeta{
		Status:       MetaStatusShredding,
		TargetDEKGen: targetGen,
		UpdatedAtMs:  r.clock.NowUTC().UnixMilli(),
	}); err != nil {
		return err
	}
	if r.faultHook != nil {
		if err := r.faultHook(FaultAfterTombstone); err != nil {
			r.enabled.Store(false)
			r.disabledReason.Store("shred_incomplete")
			return err
		}
	}

	// Step 2: Cryptographically destroy Vault DEKs 1..G and rotate to G+1.
	if _, err := r.cipher.RotateAndDestroyOldKey(targetGen); err != nil {
		r.enabled.Store(false)
		r.disabledReason.Store("shred_incomplete")
		return err
	}
	if r.faultHook != nil {
		if err := r.faultHook(FaultAfterKeyDestroy); err != nil {
			r.enabled.Store(false)
			r.disabledReason.Store("shred_incomplete")
			return err
		}
	}

	// Step 3: Delete flight_records rows <= G in a standard SQLite transaction and mark active_clean.
	if _, err := r.store.CompleteShredTx(ctx, targetGen, r.clock.NowUTC().UnixMilli()); err != nil {
		r.enabled.Store(false)
		r.disabledReason.Store("shred_incomplete")
		return err
	}

	if r.cipher.Available() && !r.closed.Load() {
		r.disabledReason.Store("")
		r.shredding.Store(false)
		r.enabled.Store(true)
	}
	return nil
}

// ReadRecords decrypts and decompresses valid flight records, automatically
// skipping torn/corrupted AEAD ciphertexts or shredded DEK generations without crashing.
func (r *Recorder) ReadRecords(ctx context.Context, limit int) ([]DecryptedRecord, ReadStats, error) {
	if r.cipher == nil || !r.cipher.Available() {
		return nil, ReadStats{}, ports.ErrAEADUnavailable
	}
	stored, err := r.store.ListRecords(ctx, limit)
	if err != nil {
		return nil, ReadStats{}, err
	}

	var (
		out   []DecryptedRecord
		stats ReadStats
	)
	for _, sr := range stored {
		aad := ports.AEADRecordAAD{
			RequestID:     sr.RequestID,
			VirtualKeyID:  sr.VirtualKeyID,
			DEKGeneration: sr.DEKGeneration,
			ExpiresAtMs:   sr.ExpiresAtMs,
		}
		compressed, err := r.cipher.Open(sr.DEKGeneration, aad, sr.Ciphertext)
		if err != nil {
			if errors.Is(err, ports.ErrAEADKeyShredded) {
				stats.SkippedShredded++
			} else {
				stats.SkippedCorrupt++
			}
			continue
		}

		zr := flate.NewReader(bytes.NewReader(compressed))
		jsonBytes, readErr := io.ReadAll(io.LimitReader(zr, maxDecompressedFrameBytes+1))
		closeErr := zr.Close()
		clear(compressed)
		if readErr != nil || closeErr != nil || len(jsonBytes) > maxDecompressedFrameBytes {
			clear(jsonBytes)
			stats.SkippedCorrupt++
			continue
		}

		var frame scrubbedFrame
		unmarshalErr := json.Unmarshal(jsonBytes, &frame)
		clear(jsonBytes)
		if unmarshalErr != nil {
			stats.SkippedCorrupt++
			continue
		}

		stats.Decrypted++
		out = append(out, DecryptedRecord{
			Seq:              sr.Seq,
			DEKGeneration:    sr.DEKGeneration,
			CreatedAtMs:      sr.CreatedAtMs,
			ExpiresAtMs:      sr.ExpiresAtMs,
			RequestID:        frame.RequestID,
			VirtualKeyID:     frame.VirtualKeyID,
			Protocol:         frame.Protocol,
			Model:            frame.Model,
			StatusCode:       frame.StatusCode,
			RequestHeaders:   frame.RequestHeaders,
			ResponseHeaders:  frame.ResponseHeaders,
			RequestBody:      frame.RequestBody,
			ResponseBody:     frame.ResponseBody,
			UpstreamEcho:     frame.UpstreamEcho,
			ErrorMessage:     frame.ErrorMessage,
			PayloadTruncated: sr.PayloadTruncated || frame.PayloadTruncated,
		})
	}
	return out, stats, nil
}
