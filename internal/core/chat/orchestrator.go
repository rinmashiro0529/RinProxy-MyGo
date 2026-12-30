package chat

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
)

var (
	ErrBusy         = errors.New("chatBusy")
	ErrConfirmation = errors.New("invalidConfirmation")
	ErrKey          = errors.New("inferenceKeyRequired")
	ErrModel        = errors.New("modelRequired")
	ErrVaultWrite   = errors.New("inferenceVaultWriteFailed")
	ErrInput        = errors.New("invalidChatInput")
)

type KeyOption struct {
	OptionID string `json:"optionId"`
	Hint     string `json:"hint"`
}
type KeyChoices struct {
	Selected bool        `json:"selected"`
	Options  []KeyOption `json:"options"`
}
type Scope struct {
	ConversationID string `json:"conversationId"`
	Version        string `json:"version"`
}
type Command struct {
	Attachments []string `json:"attachments,omitempty"`
	Scope       Scope    `json:"scope"`
	MessageID   string   `json:"messageId"`
	Text        string   `json:"text"`
}
type Decision struct {
	Epoch          string `json:"epoch"`
	OperationID    string `json:"operationId"`
	ConfirmationID string `json:"confirmationId"`
	PreviousServer string `json:"previousServer"`
	CurrentServer  string `json:"currentServer"`
	Messages       int    `json:"messages"`
	Images         int    `json:"images"`
	Truncate       int    `json:"truncate"`
}
type draft struct {
	cmd         Command
	mode, token string
	b           *Binding
	change      *ServerChange
}

type responseAnchor struct {
	server        string
	revision      uint64
	leafMessageID string
	responseID    string
}

type TickerFactory func(time.Duration) (<-chan time.Time, func())
type Orchestrator struct {
	mu                       sync.Mutex
	store                    *storage.ChatStore
	engine                   *Engine
	sessions                 *connection.Manager
	vault                    ports.SecretStore
	wire                     http.RoundTripper
	webRouter                *websearch.Router
	ticker                   TickerFactory
	deltaTicker              TickerFactory
	deltaHub                 *DeltaHub
	traceSource              TraceReplaySource
	nodeResolver             NodeBindingResolver
	credentials              connection.InferenceCredentials
	unwatch                  func() bool
	keys                     map[string]domain.CPAClientAPIKey
	b                        *Binding
	models                   []Model
	selected                 Model
	effort                   Effort
	preferred                storage.ModelPreference
	inferenceStatus          string
	inferenceVersion         uint64
	cancelRecovery           context.CancelFunc
	reading                  *catalogRead
	revision, discovery, seq uint64
	pending                  map[string]draft
	active                   map[string]*generation
	activeByStream           map[string]*generation
	retiredStreams           map[string]retiredStreamMeta
	retiredOrder             []string
	respAnchors              map[string]responseAnchor
	arenaGroups              map[string]string
	titles                   map[string]*titleJob
	streamID                 string
	changed                  chan struct{}
	closed                   bool
	wg                       sync.WaitGroup
}
type titleJob struct {
	cancel  context.CancelFunc
	version int64
}

func NewOrchestrator(s *storage.ChatStore, m *connection.Manager, e *Engine, v ports.SecretStore, w http.RoundTripper, t TickerFactory) *Orchestrator {
	if t == nil {
		t = func(d time.Duration) (<-chan time.Time, func()) { tick := time.NewTicker(d); return tick.C, tick.Stop }
	}
	o := &Orchestrator{
		store:          s,
		sessions:       m,
		engine:         e,
		vault:          v,
		wire:           w,
		ticker:         t,
		deltaHub:       NewDeltaHub(),
		pending:        map[string]draft{},
		active:         map[string]*generation{},
		activeByStream: map[string]*generation{},
		retiredStreams: map[string]retiredStreamMeta{},
		respAnchors:    map[string]responseAnchor{},
		arenaGroups:    map[string]string{},
		titles:         map[string]*titleJob{},
		seq:            1,
		streamID:       rand.Text(),
		changed:        make(chan struct{}),
	}
	if m != nil {
		ctx, cancel := context.WithCancel(context.Background())
		o.cancelRecovery = cancel
		o.wg.Add(1)
		go o.watchRemembered(ctx)
	}
	return o
}

func (o *Orchestrator) SetWebSearchRouter(r *websearch.Router) {
	o.mu.Lock()
	o.webRouter = r
	o.mu.Unlock()
}

func (o *Orchestrator) SetDeltaTicker(t TickerFactory) {
	o.mu.Lock()
	o.deltaTicker = t
	o.mu.Unlock()
}

func (o *Orchestrator) SubscribeDelta(streamKey string) *DeltaSubscription {
	return o.deltaHub.Subscribe(streamKey)
}

func (o *Orchestrator) currentNodeIDLocked() string {
	if o.sessions != nil {
		if reg := o.sessions.Registry(); reg != nil {
			if id := reg.ActiveNodeID(); id != "" {
				return id
			}
		}
	}
	return "local"
}

func (o *Orchestrator) currentTopologyEpochLocked() string {
	if o.sessions != nil {
		if reg := o.sessions.Registry(); reg != nil {
			if ep := reg.TopologyEpoch(); ep != "" {
				return ep
			}
		}
	}
	return "1"
}

func (o *Orchestrator) recordRetiredStreamLocked(meta retiredStreamMeta) {
	key := meta.Watermark.StreamKey
	if key == "" {
		return
	}
	if _, exists := o.retiredStreams[key]; !exists {
		o.retiredOrder = append(o.retiredOrder, key)
		if len(o.retiredOrder) > maxRetiredStreams {
			evict := o.retiredOrder[0]
			o.retiredOrder = o.retiredOrder[1:]
			delete(o.retiredStreams, evict)
		}
	}
	o.retiredStreams[key] = meta
}

// GetLiveSnapshot atomically reads the authoritative in-memory active generation
// buffer and its current snapshotHighWaterSeq while the stream is active, falling
// back to SQLite ONLY after terminal completion and active buffer retirement.
func (o *Orchestrator) GetLiveSnapshot(ctx context.Context, streamKey string) (LiveStreamSnapshot, error) {
	o.mu.Lock()
	g := o.activeByStream[streamKey]
	if g == nil {
		if convID, genID, ok := ParseChatStreamKey(streamKey); ok {
			if cand := o.active[convID]; cand != nil && cand.id == genID {
				g = cand
			}
		} else if cand := o.active[streamKey]; cand != nil {
			g = cand
		}
	}
	if g != nil && g.streamBuf != nil {
		buf := g.streamBuf
		hub := o.deltaHub
		o.mu.Unlock()
		snap, flushed := buf.SnapshotAndFlush()
		if flushed != nil {
			if hub != nil {
				hub.Publish(*flushed)
			}
			o.Notify()
		}
		return snap, nil
	}
	ret, hasRetired := o.retiredStreams[streamKey]
	store := o.store
	topEpoch := o.currentTopologyEpochLocked()
	nodeID := o.currentNodeIDLocked()
	var nodeEpoch string
	if o.sessions != nil {
		s, _ := o.sessions.Watch()
		nodeEpoch = s.Epoch
	}
	if nodeEpoch == "" {
		nodeEpoch = "1"
	}
	credRev := strconv.FormatUint(o.revision, 10)
	arenaGroup := ""
	convID, genID, parsedOK := ParseChatStreamKey(streamKey)
	if hasRetired {
		convID = ret.ConversationID
		genID = ret.OperationID
		arenaGroup = ret.ArenaGroupID
	} else if !parsedOK {
		o.mu.Unlock()
		return LiveStreamSnapshot{}, ErrInput
	} else {
		arenaGroup = o.arenaGroups[convID]
	}
	o.mu.Unlock()

	if store == nil {
		return LiveStreamSnapshot{}, storage.ErrNotFound
	}
	c, msgs, err := store.Read(ctx, convID)
	if err != nil {
		return LiveStreamSnapshot{}, err
	}
	if arenaGroup == "" {
		arenaGroup = o.ArenaGroupID(ctx, convID)
	}

	var target *storage.Message
	if hasRetired && ret.MessageID != "" {
		for i := range msgs {
			if msgs[i].ID == ret.MessageID {
				target = &msgs[i]
				break
			}
		}
	}
	if target == nil {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" {
				target = &msgs[i]
				break
			}
		}
	}
	if target == nil {
		return LiveStreamSnapshot{}, storage.ErrNotFound
	}

	wm := StreamWatermarkEnvelope{
		TopologyEpoch:      topEpoch,
		NodeID:             nodeID,
		StreamKey:          streamKey,
		NodeEpoch:          nodeEpoch,
		CredentialRevision: credRev,
		Seq:                "1",
	}
	if hasRetired {
		wm = ret.Watermark
	}
	steps := make([]LiveToolStep, 0, len(target.ToolSteps))
	for _, st := range target.ToolSteps {
		steps = append(steps, liveStep(st))
	}
	return LiveStreamSnapshot{
		Watermark:            wm,
		SnapshotHighWaterSeq: wm.Seq,
		ConversationID:       convID,
		MessageID:            target.ID,
		OperationID:          genID,
		Version:              strconv.FormatInt(c.Version, 10),
		Source:               "sqlite",
		Active:               false,
		State:                target.State,
		Failure:              target.FailureKind,
		Text:                 target.DisplayText,
		Reasoning:            target.Reasoning,
		Usage:                Counts(target.Attempts, storage.Usage{}),
		Steps:                steps,
		LastInputTokens:      target.LastInputTokens,
		ArenaGroupID:         arenaGroup,
	}, nil
}

func (o *Orchestrator) signal()           { o.seq++; close(o.changed); o.changed = make(chan struct{}) }
func (o *Orchestrator) inferenceChanged() { o.inferenceVersion++; o.signal() }
func (o *Orchestrator) retire() {
	o.engine.Unbind()
	o.b = nil
	o.models = nil
	o.selected = Model{}
	o.effort = Automatic
	o.inferenceStatus = ""
	clear(o.pending)
	clear(o.respAnchors)
	for _, g := range o.active {
		if !g.independentBinding || o.closed {
			g.cancel(ErrConnectionChanged)
		}
	}
	for _, j := range o.titles {
		j.cancel()
	}
	o.inferenceChanged()
}
func (o *Orchestrator) Close() {
	o.mu.Lock()
	o.closed = true
	if o.cancelRecovery != nil {
		o.cancelRecovery()
	}
	if o.unwatch != nil {
		o.unwatch()
	}
	o.retire()
	clear(o.keys)
	o.credentials = connection.InferenceCredentials{}
	o.mu.Unlock()
	o.wg.Wait()
}

// ReadArtifact reads only the active message row, scoped to the conversation.
func (o *Orchestrator) ReadArtifact(conversationID, messageID string, blockIndex int) (ArtifactBlock, error) {
	if conversationID == "" || messageID == "" || blockIndex < 0 {
		return ArtifactBlock{}, ErrArtifact
	}
	_, messages, err := o.store.Read(context.Background(), conversationID)
	if err != nil {
		return ArtifactBlock{}, err
	}
	for _, m := range messages {
		if m.ID == messageID {
			return artifactAt(m.DisplayText, blockIndex)
		}
	}
	return ArtifactBlock{}, ErrArtifact
}

func (o *Orchestrator) current() bool {
	return !o.closed && o.credentials.Lifetime != nil && o.credentials.Lifetime.Err() == nil
}
func (o *Orchestrator) Discover(ctx context.Context) (KeyChoices, error) {
	o.mu.Lock()
	o.discovery++
	n := o.discovery
	o.mu.Unlock()
	s, _ := o.sessions.Watch()
	c, err := o.sessions.DiscoverClientAPIKeys(ctx, s.Epoch, s.CredentialRevision)
	if err != nil {
		return KeyChoices{}, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed || c.Lifetime.Err() != nil || n != o.discovery {
		return KeyChoices{}, ErrConnectionChanged
	}
	keys := c.Keys
	c.Keys = nil
	o.adopt(c)
	if len(keys) == 1 {
		err = o.selectKey(keys[0])
		return KeyChoices{Selected: err == nil, Options: []KeyOption{}}, err
	}
	out := KeyChoices{Options: []KeyOption{}}
	for _, k := range keys {
		id := rand.Text()
		o.keys[id] = k
		out.Options = append(out.Options, KeyOption{id, k.Hint()})
	}
	return out, nil
}

func (o *Orchestrator) adopt(c connection.InferenceCredentials) {
	o.retire()
	if o.credentials.Lifetime != c.Lifetime {
		o.preferred = storage.ModelPreference{}
	}
	o.credentials = c
	o.keys = map[string]domain.CPAClientAPIKey{}
	if o.unwatch != nil {
		o.unwatch()
	}
	life := c.Lifetime
	o.unwatch = context.AfterFunc(life, func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.credentials.Lifetime == life && !o.current() && !o.closed {
			o.retire()
			clear(o.keys)
			o.credentials = connection.InferenceCredentials{}
		}
	})
}

func (o *Orchestrator) selectKey(k domain.CPAClientAPIKey) error {
	if err := o.sessions.SaveInferenceKey(o.credentials, k); err != nil {
		if errors.Is(err, connection.ErrNotConnected) {
			return ErrConnectionChanged
		}
		o.inferenceStatus = "vaultWriteFailed"
		o.inferenceChanged()
		return ErrVaultWrite
	}
	return o.bind(k)
}
func (o *Orchestrator) bind(k domain.CPAClientAPIKey) error {
	o.retire()
	o.revision++
	b, err := o.engine.Bind(o.credentials.Server, k, o.revision)
	o.b = b
	return err
}
func (o *Orchestrator) SelectKey(id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	k, ok := o.keys[id]
	if !o.current() || !ok {
		return ErrKey
	}
	return o.selectKey(k)
}

type catalogRead struct {
	b      *Binding
	done   chan struct{}
	models []Model
	err    error
}

func (o *Orchestrator) Models(ctx context.Context) ([]Model, error) {
	o.mu.Lock()
	b := o.b
	if !o.current() || b == nil {
		o.mu.Unlock()
		return nil, ErrKey
	}
	if f := o.reading; f != nil && f.b == b {
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return slices.Clone(f.models), f.err
		}
	}
	f := o.beginCatalog(b)
	o.mu.Unlock()
	return o.readCatalog(ctx, f)
}

func (o *Orchestrator) beginCatalog(b *Binding) *catalogRead {
	f := &catalogRead{b: b, done: make(chan struct{})}
	o.reading = f
	return f
}

func (o *Orchestrator) readCatalog(ctx context.Context, f *catalogRead) ([]Model, error) {
	ms, err := f.b.Models(ctx)
	o.mu.Lock()
	defer o.mu.Unlock()
	f.models, f.err = o.finishCatalog(ctx, f.b, ms, err)
	if o.reading == f {
		o.reading = nil
	}
	close(f.done)
	return slices.Clone(f.models), f.err
}

func (o *Orchestrator) finishCatalog(ctx context.Context, b *Binding, ms []Model, err error) ([]Model, error) {
	if !o.current() || o.b != b {
		return nil, ErrConnectionChanged
	}
	if err != nil {
		var failure *Failure
		if errors.As(err, &failure) && (failure.Status == 401 || failure.Status == 403) {
			o.retire()
			clear(o.keys)
			o.inferenceStatus = "keyRejected"
			o.inferenceChanged()
			return nil, &Failure{"inferenceKeyRejected", failure.Status}
		}
		o.inferenceStatus = "catalogFailed"
		o.inferenceChanged()
		return nil, err
	}
	session, _ := o.sessions.Watch()
	if o.preferred.ModelID == "" && session.IsRememberedInVault && session.Epoch == o.credentials.Epoch {
		prefs, e := o.store.Preferences(ctx)
		if e != nil {
			o.inferenceStatus = "catalogFailed"
			o.inferenceChanged()
			return nil, e
		}
		for _, p := range prefs {
			if p.ServerIdentifier == o.credentials.Server.Identifier() {
				o.preferred = p
				break
			}
		}
	}
	o.models = slices.Clone(ms)
	effort := Effort(o.preferred.ReasoningEffort)
	if !validEffort(effort) {
		effort = Automatic
	}
	i := slices.IndexFunc(ms, func(m Model) bool { return m.ID == o.preferred.ModelID })
	if i < 0 {
		i = 0
		effort = Automatic
	}
	o.effort = effort
	if len(ms) > 0 {
		o.selected = ms[i]
	} else {
		o.selected = Model{}
	}
	clear(o.pending)
	o.inferenceStatus = "ready"
	o.inferenceChanged()
	return ms, nil
}
func (o *Orchestrator) SelectModel(id string, effort Effort) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.current() || o.b == nil {
		return ErrKey
	}
	for _, m := range o.models {
		if m.ID == id && validEffort(effort) {
			session, _ := o.sessions.Watch()
			if session.Epoch != o.credentials.Epoch {
				return ErrConnectionChanged
			}
			p := storage.ModelPreference{ServerIdentifier: o.credentials.Server.Identifier(), ModelID: id, ReasoningEffort: string(effort)}
			if session.IsRememberedInVault {
				if err := o.store.SavePreference(context.Background(), p); err != nil {
					return err
				}
			}
			o.selected = m
			o.preferred = p
			o.effort = effort
			clear(o.pending)
			o.inferenceChanged()
			return nil
		}
	}
	return ErrModel
}
func validEffort(e Effort) bool {
	return e == Automatic || e == Off || slices.Contains(levels[:5], string(e))
}

type InferenceState struct {
	Status             string      `json:"status,omitempty"`
	StateVersion       string      `json:"stateVersion,omitempty"`
	Epoch              string      `json:"epoch"`
	CredentialRevision string      `json:"credentialRevision"`
	Bound              bool        `json:"bound"`
	Options            []KeyOption `json:"options"`
	Models             []Model     `json:"models"`
	ModelID            string      `json:"modelId"`
	Effort             string      `json:"effort"`
}

// Reconnecting a renderer does not repeat discovery, catalog or generation.
func (o *Orchestrator) InferenceState() InferenceState {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, _ := o.sessions.Watch()
	v := InferenceState{Epoch: s.Epoch, CredentialRevision: strconv.FormatUint(o.revision, 10), StateVersion: strconv.FormatUint(o.inferenceVersion, 10), Status: "needsKey", Options: []KeyOption{}, Models: []Model{}}
	if !o.current() || s.Epoch != o.credentials.Epoch {
		if s.IsRememberedInVault {
			v.Status = "restoring"
		}
		return v
	}
	if o.inferenceStatus != "" {
		v.Status = o.inferenceStatus
	} else if o.b != nil {
		v.Status = "bound"
	}
	v.Bound = o.b != nil
	v.Models = append(v.Models, o.models...)
	v.ModelID = o.selected.ID
	v.Effort = string(o.effort)
	for id, k := range o.keys {
		v.Options = append(v.Options, KeyOption{id, k.Hint()})
	}
	sort.Slice(v.Options, func(i, j int) bool { return v.Options[i].OptionID < v.Options[j].OptionID })
	return v
}
func (o *Orchestrator) Stop(epoch, id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, g := range o.active {
		if g.epoch == epoch && g.id == id {
			g.cancel(ErrUserStop)
			return
		}
	}
}
func (o *Orchestrator) Delete(ctx context.Context, id string, v int64) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	err := o.store.Delete(ctx, id, v)
	var cleanup *storage.CleanupError
	if err == nil || errors.As(err, &cleanup) {
		delete(o.pending, id)
		delete(o.respAnchors, id)
		delete(o.arenaGroups, id)
		if g := o.active[id]; g != nil {
			g.cancel(context.Canceled)
			delete(o.active, id)
			delete(o.activeByStream, g.streamKey)
		}
		if j := o.titles[id]; j != nil {
			j.cancel()
			delete(o.titles, id)
		}
		o.signal()
	}
	return err
}
func (o *Orchestrator) Rename(ctx context.Context, id string, v int64, title string) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.active[id] != nil {
		return 0, ErrBusy
	}
	n, err := o.store.Rename(ctx, id, v, title)
	if err == nil {
		delete(o.pending, id)
		o.signal()
	}
	return n, err
}

// Settings apply to the next request only. A running generation keeps the
// prompt and search choice it started with; just its CAS base moves forward.
func (o *Orchestrator) UpdateSettings(ctx context.Context, id string, v int64, systemPrompt string, webSearch bool) (int64, error) {
	return o.changeConversation(id, v, false, func() (int64, error) { return o.store.UpdateSettings(ctx, id, v, systemPrompt, webSearch) })
}
func (o *Orchestrator) SetWebSearch(ctx context.Context, id string, v int64, on bool) (int64, error) {
	return o.changeConversation(id, v, false, func() (int64, error) { return o.store.SetWebSearch(ctx, id, v, on) })
}
func (o *Orchestrator) SetPinned(ctx context.Context, id string, v int64, on bool) (int64, error) {
	return o.changeConversation(id, v, false, func() (int64, error) { return o.store.SetPinned(ctx, id, v, on) })
}
func (o *Orchestrator) MoveToFolder(ctx context.Context, id string, v int64, folder string) (int64, error) {
	return o.changeConversation(id, v, false, func() (int64, error) { return o.store.MoveToFolder(ctx, id, v, folder) })
}
func (o *Orchestrator) SelectReplyVersion(ctx context.Context, id string, v int64, versionID string) (int64, error) {
	return o.changeConversation(id, v, true, func() (int64, error) { return o.store.SelectReplyVersion(ctx, id, v, versionID) })
}
func (o *Orchestrator) DeleteFolder(ctx context.Context, id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	changes, err := o.store.DeleteFolderRevisions(ctx, id)
	if err != nil {
		return err
	}
	for _, c := range changes {
		o.rebase(c.ID, c.Before, c.After)
	}
	o.signal()
	return nil
}
func (o *Orchestrator) changeConversation(id string, v int64, idleOnly bool, change func() (int64, error)) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if idleOnly && o.active[id] != nil {
		return 0, ErrBusy
	}
	n, err := change()
	if err != nil {
		return 0, err
	}
	o.rebase(id, v, n)
	o.signal()
	return n, nil
}
func (o *Orchestrator) rebase(id string, v, n int64) {
	// Rebase only a task that was the latest writer, so an earlier foreign
	// change still fails its next checkpoint exactly as before.
	if g := o.active[id]; g != nil && g.version == v {
		g.version = n
		if g.streamBuf != nil {
			g.streamBuf.SetVersion(n)
		}
	}
	if j := o.titles[id]; j != nil && j.version == v {
		j.version = n
	}
	delete(o.pending, id)
}

type Live struct {
	ConversationID  string         `json:"conversationId"`
	MessageID       string         `json:"messageId"`
	OperationID     string         `json:"operationId"`
	Epoch           string         `json:"epoch"`
	Version         string         `json:"version"`
	Text            string         `json:"text"`
	Reasoning       string         `json:"reasoning"`
	Usage           TokenCounts    `json:"usage"`
	Steps           []LiveToolStep `json:"steps"`
	LastInputTokens string         `json:"lastInputTokens,omitempty"`
}
type LiveToolStep struct {
	ID                 string `json:"id"`
	Kind               string `json:"kind"`
	HostOrQuerySummary string `json:"hostOrQuerySummary"`
	Provider           string `json:"provider"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	SourceCount        int    `json:"sourceCount"`
	Chars              int    `json:"chars"`
	ElapsedMs          int64  `json:"elapsedMs"`
	CostMicros         *int64 `json:"costMicros"`
}
type ChatEvent struct {
	InferenceVersion string `json:"inferenceVersion,omitempty"`
	Version          string `json:"version"`
	Epoch            string `json:"epoch"`
	OperationID      string `json:"operationId"`
	Seq              string `json:"seq"`
	Kind             string `json:"kind"`
	Payload          []Live `json:"payload"`
}

func (o *Orchestrator) Watch() (ChatEvent, <-chan struct{}, <-chan struct{}) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ch := o.sessions.Watch()
	event := ChatEvent{strconv.FormatUint(o.inferenceVersion, 10), "1", s.Epoch, o.streamID, strconv.FormatUint(o.seq, 10), "snapshot", []Live{}}
	for _, g := range o.active {
		if g.epoch == s.Epoch || g.independentBinding {
			event.Payload = append(event.Payload, g.live())
		}
	}
	sort.Slice(event.Payload, func(i, j int) bool { return event.Payload[i].ConversationID < event.Payload[j].ConversationID })
	return event, o.changed, ch
}
func (o *Orchestrator) Notify() { o.mu.Lock(); defer o.mu.Unlock(); o.signal() }
