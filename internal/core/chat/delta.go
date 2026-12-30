package chat

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/storage"
)

const (
	DeltaSubscriberCap   = 256
	DefaultDeltaInterval = 16 * time.Millisecond
	maxRetiredStreams    = 256
)

// StreamWatermarkEnvelope carries per-stream 64-bit decimal watermarks so
// distinct streams on the same node never overwrite each other's high-water seq.
type StreamWatermarkEnvelope struct {
	TopologyEpoch      string `json:"topologyEpoch"`
	NodeID             string `json:"nodeId"`
	StreamKey          string `json:"streamKey"`
	NodeEpoch          string `json:"nodeEpoch"`
	CredentialRevision string `json:"credentialRevision"`
	Seq                string `json:"seq"`
}

func FormatChatStreamKey(conversationID, generationID string) string {
	return "chat:" + conversationID + ":" + generationID
}

func ParseChatStreamKey(streamKey string) (conversationID, generationID string, ok bool) {
	rest, hasPrefix := strings.CutPrefix(streamKey, "chat:")
	if !hasPrefix {
		return "", "", false
	}
	idx := strings.LastIndexByte(rest, ':')
	if idx <= 0 || idx == len(rest)-1 {
		return "", "", false
	}
	return rest[:idx], rest[idx+1:], true
}

// DeltaChunk carries incremental token and usage updates from an active wire stream
// without allocating cumulative full-transcript string copies on every token.
type DeltaChunk struct {
	TextDelta      string
	PrimaryDelta   string
	SecondaryDelta string
	Usage          Usage
	UsageChanged   bool
}

type ChatDeltaFrame struct {
	Watermark       StreamWatermarkEnvelope `json:"watermark"`
	ConversationID  string                  `json:"conversationId"`
	MessageID       string                  `json:"messageId"`
	OperationID     string                  `json:"operationId"`
	Version         string                  `json:"version"`
	Kind            string                  `json:"kind"` // "delta" | "terminal" | "resyncRequired"
	State           string                  `json:"state,omitempty"`
	Failure         string                  `json:"failure,omitempty"`
	TextDelta       string                  `json:"textDelta,omitempty"`
	ReasoningDelta  string                  `json:"reasoningDelta,omitempty"`
	Usage           TokenCounts             `json:"usage"`
	Steps           []LiveToolStep          `json:"steps,omitempty"`
	LastInputTokens string                  `json:"lastInputTokens,omitempty"`
	ArenaGroupID    string                  `json:"arenaGroupId,omitempty"`
	ResyncRequired  bool                    `json:"resyncRequired,omitempty"`
}

type LiveStreamSnapshot struct {
	Watermark            StreamWatermarkEnvelope `json:"watermark"`
	SnapshotHighWaterSeq string                  `json:"snapshotHighWaterSeq"`
	ConversationID       string                  `json:"conversationId"`
	MessageID            string                  `json:"messageId"`
	OperationID          string                  `json:"operationId"`
	Version              string                  `json:"version"`
	Source               string                  `json:"source"` // "memory" | "sqlite"
	Active               bool                    `json:"active"`
	State                string                  `json:"state"`
	Failure              string                  `json:"failure,omitempty"`
	Text                 string                  `json:"text"`
	Reasoning            string                  `json:"reasoning"`
	Usage                TokenCounts             `json:"usage"`
	Steps                []LiveToolStep          `json:"steps"`
	LastInputTokens      string                  `json:"lastInputTokens,omitempty"`
	ArenaGroupID         string                  `json:"arenaGroupId,omitempty"`
}

type activeStreamMeta struct {
	TopologyEpoch      string
	NodeID             string
	StreamKey          string
	NodeEpoch          string
	CredentialRevision string
	ConversationID     string
	MessageID          string
	OperationID        string
	ArenaGroupID       string
	InitialVersion     int64
	BaseText           string
	BaseReasoning      string
	PriorAttempts      []storage.Attempt
	PriorLastInput     string
	InitialSteps       []LiveToolStep
	Continuing         bool
	Boundary           replayBoundary
}

type activeStreamBuffer struct {
	mu   sync.Mutex
	meta activeStreamMeta

	seq     uint64
	version int64
	state   string
	failure string

	flushedText      strings.Builder
	flushedReasoning strings.Builder
	pendingText      strings.Builder
	pendingReasoning strings.Builder

	hasPrimary      bool
	secondaryBuffer strings.Builder

	continuing    bool
	boundary      replayBoundary
	contRawPrefix strings.Builder

	latestUsage  Usage
	steps        []LiveToolStep
	dirtyMeta    bool
	terminalSent bool
}

func newActiveStreamBuffer(meta activeStreamMeta) *activeStreamBuffer {
	if meta.TopologyEpoch == "" {
		meta.TopologyEpoch = "1"
	}
	if meta.NodeID == "" {
		meta.NodeID = "local"
	}
	if meta.NodeEpoch == "" {
		meta.NodeEpoch = "1"
	}
	if meta.CredentialRevision == "" {
		meta.CredentialRevision = "0"
	}
	b := &activeStreamBuffer{
		meta:       meta,
		version:    meta.InitialVersion,
		state:      "streaming",
		continuing: meta.Continuing,
		boundary:   meta.Boundary,
		steps:      slices.Clone(meta.InitialSteps),
	}
	if meta.BaseText != "" {
		b.flushedText.WriteString(meta.BaseText)
	}
	if meta.BaseReasoning != "" {
		b.flushedReasoning.WriteString(meta.BaseReasoning)
	}
	return b
}

func (b *activeStreamBuffer) ResetRound() {
	b.mu.Lock()
	b.hasPrimary = false
	b.secondaryBuffer.Reset()
	b.latestUsage = Usage{}
	b.mu.Unlock()
}

func (b *activeStreamBuffer) CommitRoundHistory(attempts []storage.Attempt, lastInput string) {
	b.mu.Lock()
	b.meta.PriorAttempts = slices.Clone(attempts)
	if lastInput != "" {
		b.meta.PriorLastInput = lastInput
	}
	b.latestUsage = Usage{}
	b.dirtyMeta = true
	b.mu.Unlock()
}

func (b *activeStreamBuffer) SetVersion(v int64) {
	b.mu.Lock()
	if b.version != v {
		b.version = v
		b.dirtyMeta = true
	}
	b.mu.Unlock()
}

func (b *activeStreamBuffer) SetSteps(steps []LiveToolStep) {
	b.mu.Lock()
	b.steps = slices.Clone(steps)
	b.dirtyMeta = true
	b.mu.Unlock()
}

func (b *activeStreamBuffer) AppendChunk(chunk DeltaChunk) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.terminalSent {
		return
	}
	if chunk.TextDelta != "" {
		if b.continuing && b.boundary.skip < 0 {
			b.contRawPrefix.WriteString(chunk.TextDelta)
			resolved := b.boundary.suffix(b.contRawPrefix.String(), false)
			if b.boundary.skip >= 0 {
				b.contRawPrefix.Reset()
				if resolved != "" {
					b.pendingText.WriteString(resolved)
				}
			}
		} else {
			b.pendingText.WriteString(chunk.TextDelta)
		}
	}
	if chunk.PrimaryDelta != "" {
		b.hasPrimary = true
		b.pendingReasoning.WriteString(chunk.PrimaryDelta)
	} else if chunk.SecondaryDelta != "" && !b.hasPrimary {
		b.secondaryBuffer.WriteString(chunk.SecondaryDelta)
		b.pendingReasoning.WriteString(chunk.SecondaryDelta)
	}
	if chunk.UsageChanged && chunk.Usage != b.latestUsage {
		b.latestUsage = chunk.Usage
		b.dirtyMeta = true
	}
}

func (b *activeStreamBuffer) lastInputLocked() string {
	if b.latestUsage.Input != 0 {
		return strconv.FormatUint(b.latestUsage.Input, 10)
	}
	return b.meta.PriorLastInput
}

func (b *activeStreamBuffer) countsLocked() TokenCounts {
	return Counts(b.meta.PriorAttempts, storage.Usage(b.latestUsage))
}

func (b *activeStreamBuffer) watermarkLocked() StreamWatermarkEnvelope {
	return StreamWatermarkEnvelope{
		TopologyEpoch:      b.meta.TopologyEpoch,
		NodeID:             b.meta.NodeID,
		StreamKey:          b.meta.StreamKey,
		NodeEpoch:          b.meta.NodeEpoch,
		CredentialRevision: b.meta.CredentialRevision,
		Seq:                strconv.FormatUint(b.seq, 10),
	}
}

func (b *activeStreamBuffer) flushLocked(force bool, kind, state, failure string) *ChatDeltaFrame {
	if b.terminalSent {
		return nil
	}
	hasDelta := b.pendingText.Len() > 0 || b.pendingReasoning.Len() > 0 || b.dirtyMeta
	if !force && !hasDelta {
		return nil
	}
	textDelta := b.pendingText.String()
	reasonDelta := b.pendingReasoning.String()
	if textDelta != "" {
		b.flushedText.WriteString(textDelta)
		b.pendingText.Reset()
	}
	if reasonDelta != "" {
		b.flushedReasoning.WriteString(reasonDelta)
		b.pendingReasoning.Reset()
	}
	b.dirtyMeta = false
	b.seq++
	if state != "" {
		b.state = state
	}
	if failure != "" {
		b.failure = failure
	}
	if kind == "terminal" {
		b.terminalSent = true
	}
	var steps []LiveToolStep
	if len(b.steps) > 0 {
		steps = slices.Clone(b.steps)
	}
	return &ChatDeltaFrame{
		Watermark:       b.watermarkLocked(),
		ConversationID:  b.meta.ConversationID,
		MessageID:       b.meta.MessageID,
		OperationID:     b.meta.OperationID,
		Version:         strconv.FormatInt(b.version, 10),
		Kind:            kind,
		State:           b.state,
		Failure:         b.failure,
		TextDelta:       textDelta,
		ReasoningDelta:  reasonDelta,
		Usage:           b.countsLocked(),
		Steps:           steps,
		LastInputTokens: b.lastInputLocked(),
		ArenaGroupID:    b.meta.ArenaGroupID,
	}
}

func (b *activeStreamBuffer) FlushDelta() *ChatDeltaFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.flushLocked(false, "delta", "", "")
}

func (b *activeStreamBuffer) FinalizeContinuationBoundary() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.continuing && b.boundary.skip < 0 && b.contRawPrefix.Len() > 0 {
		resolved := b.boundary.suffix(b.contRawPrefix.String(), true)
		b.contRawPrefix.Reset()
		if resolved != "" {
			b.pendingText.WriteString(resolved)
		}
	}
	totalText := b.flushedText.String() + b.pendingText.String()
	return strings.TrimPrefix(totalText, b.meta.BaseText)
}

func (b *activeStreamBuffer) CurrentProgressValues() (displayText, reasoning string, latestUsage Usage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	displayText = b.flushedText.String()
	if b.pendingText.Len() > 0 {
		displayText += b.pendingText.String()
	}
	reasoning = b.flushedReasoning.String()
	if b.pendingReasoning.Len() > 0 {
		reasoning += b.pendingReasoning.String()
	}
	return displayText, reasoning, b.latestUsage
}

func (b *activeStreamBuffer) SyncRoundResult(baseText, baseReasoning string, snap Snapshot, continuing bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.latestUsage = snap.Usage
	if !continuing {
		wantText := baseText + snap.Text
		curText := b.flushedText.String() + b.pendingText.String()
		if strings.HasPrefix(wantText, curText) && len(wantText) > len(curText) {
			b.pendingText.WriteString(wantText[len(curText):])
		}
	}
	wantReason := baseReasoning + snap.Reasoning
	curReason := b.flushedReasoning.String() + b.pendingReasoning.String()
	if strings.HasPrefix(wantReason, curReason) && len(wantReason) > len(curReason) {
		b.pendingReasoning.WriteString(wantReason[len(curReason):])
	}
}

func (b *activeStreamBuffer) DiscardUncommitted() {
	b.mu.Lock()
	b.pendingText.Reset()
	b.pendingReasoning.Reset()
	b.contRawPrefix.Reset()
	b.flushedText.Reset()
	b.flushedReasoning.Reset()
	if b.meta.BaseText != "" {
		b.flushedText.WriteString(b.meta.BaseText)
	}
	if b.meta.BaseReasoning != "" {
		b.flushedReasoning.WriteString(b.meta.BaseReasoning)
	}
	b.latestUsage = Usage{}
	b.dirtyMeta = false
	b.mu.Unlock()
}

func (b *activeStreamBuffer) SealTerminal(state, failure string, steps []LiveToolStep, version int64) ChatDeltaFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	if steps != nil {
		b.steps = slices.Clone(steps)
	}
	if version > 0 {
		b.version = version
	}
	if f := b.flushLocked(true, "terminal", state, failure); f != nil {
		return *f
	}
	return ChatDeltaFrame{
		Watermark:       b.watermarkLocked(),
		ConversationID:  b.meta.ConversationID,
		MessageID:       b.meta.MessageID,
		OperationID:     b.meta.OperationID,
		Version:         strconv.FormatInt(b.version, 10),
		Kind:            "terminal",
		State:           b.state,
		Failure:         b.failure,
		Usage:           b.countsLocked(),
		Steps:           slices.Clone(b.steps),
		LastInputTokens: b.lastInputLocked(),
		ArenaGroupID:    b.meta.ArenaGroupID,
	}
}

// SnapshotAndFlush atomically flushes any pending delta bytes into the committed
// watermark sequence and returns the authoritative in-memory snapshot paired
// with that exact highWaterSeq.
func (b *activeStreamBuffer) SnapshotAndFlush() (LiveStreamSnapshot, *ChatDeltaFrame) {
	b.mu.Lock()
	defer b.mu.Unlock()
	flushed := b.flushLocked(false, "delta", "", "")
	wm := b.watermarkLocked()
	steps := slices.Clone(b.steps)
	if steps == nil {
		steps = []LiveToolStep{}
	}
	snap := LiveStreamSnapshot{
		Watermark:            wm,
		SnapshotHighWaterSeq: wm.Seq,
		ConversationID:       b.meta.ConversationID,
		MessageID:            b.meta.MessageID,
		OperationID:          b.meta.OperationID,
		Version:              strconv.FormatInt(b.version, 10),
		Source:               "memory",
		Active:               !b.terminalSent,
		State:                b.state,
		Failure:              b.failure,
		Text:                 b.flushedText.String(),
		Reasoning:            b.flushedReasoning.String(),
		Usage:                b.countsLocked(),
		Steps:                steps,
		LastInputTokens:      b.lastInputLocked(),
		ArenaGroupID:         b.meta.ArenaGroupID,
	}
	return snap, flushed
}

func (b *activeStreamBuffer) LiveProjection() Live {
	b.mu.Lock()
	defer b.mu.Unlock()
	steps := slices.Clone(b.steps)
	if steps == nil {
		steps = []LiveToolStep{}
	}
	text := b.flushedText.String()
	if b.pendingText.Len() > 0 {
		text += b.pendingText.String()
	}
	reason := b.flushedReasoning.String()
	if b.pendingReasoning.Len() > 0 {
		reason += b.pendingReasoning.String()
	}
	return Live{
		ConversationID:  b.meta.ConversationID,
		MessageID:       b.meta.MessageID,
		OperationID:     b.meta.OperationID,
		Epoch:           b.meta.NodeEpoch,
		Version:         strconv.FormatInt(b.version, 10),
		Text:            text,
		Reasoning:       reason,
		Usage:           b.countsLocked(),
		Steps:           steps,
		LastInputTokens: b.lastInputLocked(),
	}
}

type deltaCoalescer struct {
	buf      *activeStreamBuffer
	hub      *DeltaHub
	ticker   TickerFactory
	interval time.Duration
	onFlush  func()

	stopOnce sync.Once
	stopCh   chan struct{}
	doneCh   chan struct{}
}

func newDeltaCoalescer(buf *activeStreamBuffer, hub *DeltaHub, ticker TickerFactory, interval time.Duration, onFlush func()) *deltaCoalescer {
	if interval <= 0 {
		interval = DefaultDeltaInterval
	}
	if ticker == nil {
		ticker = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	c := &deltaCoalescer{
		buf:      buf,
		hub:      hub,
		ticker:   ticker,
		interval: interval,
		onFlush:  onFlush,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	ticks, stopTicker := ticker(interval)
	go func() {
		defer close(c.doneCh)
		defer stopTicker()
		for {
			select {
			case <-c.stopCh:
				return
			case <-ticks:
				c.FlushNow()
			}
		}
	}()
	return c
}

func (c *deltaCoalescer) FlushNow() bool {
	if c == nil || c.buf == nil {
		return false
	}
	frame := c.buf.FlushDelta()
	if frame == nil {
		return false
	}
	if c.hub != nil {
		c.hub.Publish(*frame)
	}
	if c.onFlush != nil {
		c.onFlush()
	}
	return true
}

func (c *deltaCoalescer) Stop() {
	if c == nil {
		return
	}
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	<-c.doneCh
}

// DeltaSubscription owns an isolated bounded 256-frame channel for one subscriber.
// If the subscriber falls behind by 256 frames, the producer immediately disconnects
// it and signals resyncRequired in 0 microseconds without blocking inference.
type DeltaSubscription struct {
	id             uint64
	streamKey      string
	ch             chan ChatDeltaFrame
	resyncSig      chan ChatDeltaFrame
	disconnected   atomic.Bool
	resyncRequired atomic.Bool
	resyncFrame    atomic.Pointer[ChatDeltaFrame]
	closed         bool
	unsubscribe    func()
}

func (s *DeltaSubscription) Frames() <-chan ChatDeltaFrame       { return s.ch }
func (s *DeltaSubscription) ResyncSignal() <-chan ChatDeltaFrame { return s.resyncSig }
func (s *DeltaSubscription) Disconnected() bool                  { return s.disconnected.Load() }
func (s *DeltaSubscription) ResyncRequired() bool                { return s.resyncRequired.Load() }
func (s *DeltaSubscription) ResyncFrame() (ChatDeltaFrame, bool) {
	p := s.resyncFrame.Load()
	if p == nil {
		return ChatDeltaFrame{}, false
	}
	return *p, true
}
func (s *DeltaSubscription) Close() {
	if s != nil && s.unsubscribe != nil {
		s.unsubscribe()
	}
}

type DeltaHub struct {
	mu     sync.Mutex
	nextID uint64
	subs   map[uint64]*DeltaSubscription
}

func NewDeltaHub() *DeltaHub {
	return &DeltaHub{subs: make(map[uint64]*DeltaSubscription)}
}

func (h *DeltaHub) Subscribe(streamKey string) *DeltaSubscription {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	sub := &DeltaSubscription{
		id:        id,
		streamKey: streamKey,
		ch:        make(chan ChatDeltaFrame, DeltaSubscriberCap),
		resyncSig: make(chan ChatDeltaFrame, 1),
	}
	sub.unsubscribe = func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if !sub.closed {
			sub.closed = true
			sub.disconnected.Store(true)
			close(sub.ch)
			delete(h.subs, id)
		}
	}
	h.subs[id] = sub
	return sub
}

func (h *DeltaHub) HasSubscribers(streamKey string) bool {
	if h == nil {
		return false
	}
	streamKey = strings.TrimSpace(streamKey)
	if streamKey == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, sub := range h.subs {
		if sub == nil || sub.closed {
			continue
		}
		if sub.streamKey == "" || sub.streamKey == streamKey {
			return true
		}
	}
	return false
}

func (h *DeltaHub) Publish(frame ChatDeltaFrame) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, sub := range h.subs {
		if sub.closed {
			delete(h.subs, id)
			continue
		}
		if sub.streamKey != "" && sub.streamKey != frame.Watermark.StreamKey {
			continue
		}
		select {
		case sub.ch <- frame:
		default:
			// Slow subscriber cap=256 full: immediately trip resyncRequired & disconnect
			// without blocking producer or any healthy subscriber.
			sub.closed = true
			sub.resyncRequired.Store(true)
			sub.disconnected.Store(true)
			rf := ChatDeltaFrame{
				Watermark:      frame.Watermark,
				ConversationID: frame.ConversationID,
				MessageID:      frame.MessageID,
				OperationID:    frame.OperationID,
				Version:        frame.Version,
				Kind:           "resyncRequired",
				ArenaGroupID:   frame.ArenaGroupID,
				ResyncRequired: true,
			}
			sub.resyncFrame.Store(&rf)
			select {
			case sub.resyncSig <- rf:
			default:
			}
			close(sub.ch)
			delete(h.subs, id)
		}
	}
}

type retiredStreamMeta struct {
	Watermark      StreamWatermarkEnvelope
	ConversationID string
	MessageID      string
	OperationID    string
	ArenaGroupID   string
}

// WatermarkDecision classifies incoming stream watermark frames per (nodeId, streamKey).
type WatermarkDecision int

const (
	WatermarkAccept WatermarkDecision = iota
	WatermarkDropDuplicateOrStale
	WatermarkGapResyncRequired
	WatermarkInvalid
)

type streamWatermarkSlot struct {
	nodeEpoch          string
	credentialRevision string
	highWaterSeq       uint64
	initialized        bool
	resyncPending      bool
	gapToSeq           uint64
}

// StreamWatermarkTracker enforces 64-bit (> 2^53 safe) partitioned watermarks
// across independent (nodeId, streamKey) pairs without cross-stream interference.
type StreamWatermarkTracker struct {
	mu    sync.Mutex
	slots map[string]*streamWatermarkSlot
}

func NewStreamWatermarkTracker() *StreamWatermarkTracker {
	return &StreamWatermarkTracker{slots: make(map[string]*streamWatermarkSlot)}
}

func watermarkSlotKey(nodeID, streamKey string) string {
	return nodeID + "\x00" + streamKey
}

func parseDecimalUint64(raw string) (uint64, bool) {
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func (t *StreamWatermarkTracker) ApplyStrictDelta(env StreamWatermarkEnvelope) WatermarkDecision {
	if env.NodeID == "" || env.StreamKey == "" {
		return WatermarkInvalid
	}
	if _, ok := parseDecimalUint64(env.TopologyEpoch); !ok {
		return WatermarkInvalid
	}
	if _, ok := parseDecimalUint64(env.NodeEpoch); !ok {
		return WatermarkInvalid
	}
	if _, ok := parseDecimalUint64(env.CredentialRevision); !ok {
		return WatermarkInvalid
	}
	seq, ok := parseDecimalUint64(env.Seq)
	if !ok || seq == 0 {
		return WatermarkInvalid
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	key := watermarkSlotKey(env.NodeID, env.StreamKey)
	slot := t.slots[key]
	if slot == nil {
		slot = &streamWatermarkSlot{}
		t.slots[key] = slot
	}
	if slot.initialized && (slot.nodeEpoch != env.NodeEpoch || slot.credentialRevision != env.CredentialRevision) {
		// Node epoch or credential revision transition on this (nodeId, streamKey)
		// requires an authoritative snapshot baseline without disturbing other nodes/streams.
		slot.nodeEpoch = env.NodeEpoch
		slot.credentialRevision = env.CredentialRevision
		slot.highWaterSeq = 0
		slot.resyncPending = seq != 1
		if seq == 1 {
			slot.highWaterSeq = 1
			return WatermarkAccept
		}
		slot.gapToSeq = seq
		return WatermarkGapResyncRequired
	}
	if !slot.initialized {
		slot.initialized = true
		slot.nodeEpoch = env.NodeEpoch
		slot.credentialRevision = env.CredentialRevision
		if seq != 1 {
			slot.resyncPending = true
			slot.gapToSeq = seq
			return WatermarkGapResyncRequired
		}
		slot.highWaterSeq = 1
		return WatermarkAccept
	}
	if slot.resyncPending {
		if seq > slot.gapToSeq {
			slot.gapToSeq = seq
		}
		return WatermarkGapResyncRequired
	}
	if seq <= slot.highWaterSeq {
		return WatermarkDropDuplicateOrStale
	}
	if seq != slot.highWaterSeq+1 {
		slot.resyncPending = true
		slot.gapToSeq = seq
		return WatermarkGapResyncRequired
	}
	slot.highWaterSeq = seq
	return WatermarkAccept
}

func (t *StreamWatermarkTracker) ApplyReplaceableSnapshot(env StreamWatermarkEnvelope) WatermarkDecision {
	if env.NodeID == "" || env.StreamKey == "" {
		return WatermarkInvalid
	}
	if _, ok := parseDecimalUint64(env.TopologyEpoch); !ok {
		return WatermarkInvalid
	}
	if _, ok := parseDecimalUint64(env.NodeEpoch); !ok {
		return WatermarkInvalid
	}
	if _, ok := parseDecimalUint64(env.CredentialRevision); !ok {
		return WatermarkInvalid
	}
	seq, ok := parseDecimalUint64(env.Seq)
	if !ok {
		return WatermarkInvalid
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	key := watermarkSlotKey(env.NodeID, env.StreamKey)
	slot := t.slots[key]
	if slot == nil {
		t.slots[key] = &streamWatermarkSlot{
			nodeEpoch:          env.NodeEpoch,
			credentialRevision: env.CredentialRevision,
			highWaterSeq:       seq,
			initialized:        true,
		}
		return WatermarkAccept
	}
	if slot.nodeEpoch != env.NodeEpoch || slot.credentialRevision != env.CredentialRevision {
		slot.nodeEpoch = env.NodeEpoch
		slot.credentialRevision = env.CredentialRevision
		slot.highWaterSeq = seq
		slot.resyncPending = false
		slot.gapToSeq = 0
		slot.initialized = true
		return WatermarkAccept
	}
	if seq <= slot.highWaterSeq && !slot.resyncPending {
		return WatermarkDropDuplicateOrStale
	}
	if slot.resyncPending && seq < slot.gapToSeq {
		return WatermarkDropDuplicateOrStale
	}
	slot.highWaterSeq = seq
	slot.resyncPending = false
	slot.gapToSeq = 0
	return WatermarkAccept
}

func (t *StreamWatermarkTracker) ApplyAuthoritativeResync(snap LiveStreamSnapshot) bool {
	seq, ok := parseDecimalUint64(snap.SnapshotHighWaterSeq)
	if !ok || snap.Watermark.NodeID == "" || snap.Watermark.StreamKey == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	key := watermarkSlotKey(snap.Watermark.NodeID, snap.Watermark.StreamKey)
	slot := t.slots[key]
	if slot == nil {
		t.slots[key] = &streamWatermarkSlot{
			nodeEpoch:          snap.Watermark.NodeEpoch,
			credentialRevision: snap.Watermark.CredentialRevision,
			highWaterSeq:       seq,
			initialized:        true,
		}
		return true
	}
	if slot.nodeEpoch == snap.Watermark.NodeEpoch && slot.credentialRevision == snap.Watermark.CredentialRevision {
		if seq < slot.highWaterSeq || (slot.resyncPending && seq < slot.gapToSeq) {
			return false
		}
	}
	slot.nodeEpoch = snap.Watermark.NodeEpoch
	slot.credentialRevision = snap.Watermark.CredentialRevision
	slot.highWaterSeq = seq
	slot.resyncPending = false
	slot.gapToSeq = 0
	slot.initialized = true
	return true
}
