package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/storage"
)

type ArenaLaneSpec struct {
	NodeID       string `json:"nodeId"`
	ModelID      string `json:"modelId"`
	Effort       string `json:"effort"`
	SystemPrompt string `json:"systemPrompt,omitempty"`
}

type StartArenaRequest struct {
	Title        string           `json:"title,omitempty"`
	Prompt       string           `json:"prompt"`
	SystemPrompt string           `json:"systemPrompt,omitempty"`
	WebSearch    bool             `json:"webSearch,omitempty"`
	Attachments  []string         `json:"attachments,omitempty"`
	DraftScope   string           `json:"draftScope,omitempty"`
	Lanes        [2]ArenaLaneSpec `json:"lanes"`
}

type ArenaLaneHandle struct {
	Lane           int                     `json:"lane"`
	ArenaGroupID   string                  `json:"arenaGroupId"`
	ConversationID string                  `json:"conversationId"`
	Version        string                  `json:"version"`
	MessageID      string                  `json:"messageId"`
	OperationID    string                  `json:"operationId"`
	Epoch          string                  `json:"epoch"`
	NodeID         string                  `json:"nodeId"`
	ModelID        string                  `json:"modelId"`
	Effort         string                  `json:"effort"`
	StreamKey      string                  `json:"streamKey"`
	Watermark      StreamWatermarkEnvelope `json:"watermark"`
}

type StartArenaResult struct {
	ArenaGroupID string             `json:"arenaGroupId"`
	Lanes        [2]ArenaLaneHandle `json:"lanes"`
}

type ResolvedNodeBinding struct {
	NodeID             string
	TopologyEpoch      string
	NodeEpoch          string
	CredentialRevision uint64
	ServerIdentifier   string
	Binding            *Binding
	OwnedBinding       bool
}

type NodeBindingResolver func(ctx context.Context, nodeID string) (ResolvedNodeBinding, error)

func (o *Orchestrator) SetNodeBindingResolver(resolver NodeBindingResolver) {
	o.mu.Lock()
	o.nodeResolver = resolver
	o.mu.Unlock()
}

func (o *Orchestrator) ArenaGroupID(ctx context.Context, convID string) string {
	if convID == "" {
		return ""
	}
	o.mu.Lock()
	if gid, ok := o.arenaGroups[convID]; ok {
		o.mu.Unlock()
		return gid
	}
	store := o.store
	o.mu.Unlock()
	if store == nil {
		return ""
	}
	_, _, nodes, err := store.ReadDAG(ctx, convID)
	if err != nil {
		return ""
	}
	var gid string
	for _, n := range nodes {
		if n.ArenaGroupID != "" {
			gid = n.ArenaGroupID
			break
		}
	}
	o.mu.Lock()
	o.arenaGroups[convID] = gid
	o.mu.Unlock()
	return gid
}

func (o *Orchestrator) resolveLaneBinding(ctx context.Context, requestedNodeID string) (ResolvedNodeBinding, error) {
	nodeID := strings.TrimSpace(requestedNodeID)
	o.mu.Lock()
	resolver := o.nodeResolver
	activeNode := o.currentNodeIDLocked()
	topEpoch := o.currentTopologyEpochLocked()
	curBound := o.current() && o.b != nil
	var primary ResolvedNodeBinding
	if curBound {
		primary = ResolvedNodeBinding{
			NodeID:             activeNode,
			TopologyEpoch:      topEpoch,
			NodeEpoch:          o.credentials.Epoch,
			CredentialRevision: o.revision,
			ServerIdentifier:   o.credentials.Server.Identifier(),
			Binding:            o.b,
			OwnedBinding:       false,
		}
	}
	o.mu.Unlock()

	if (nodeID == "" || nodeID == activeNode) && curBound {
		if nodeID != "" {
			primary.NodeID = nodeID
		}
		return primary, nil
	}
	if resolver != nil {
		target := nodeID
		if target == "" {
			target = activeNode
			if target == "" {
				target = "local"
			}
		}
		resolved, err := resolver(ctx, target)
		if err == nil && resolved.Binding != nil {
			if resolved.NodeID == "" {
				resolved.NodeID = target
			}
			if resolved.TopologyEpoch == "" {
				resolved.TopologyEpoch = topEpoch
			}
			if resolved.NodeEpoch == "" {
				resolved.NodeEpoch = "1"
			}
			if resolved.ServerIdentifier == "" {
				resolved.ServerIdentifier = resolved.Binding.server.Identifier()
			}
			return resolved, nil
		}
		// In federated_local mode the renderer's default observed nodeId may be
		// "" or "local" while the primary Chat session is actively bound to a
		// remote CPA server (and local :18317 has no separate inference key).
		// Inherit the active Chat binding so Arena matches single-model chat 1:1.
		if (nodeID == "" || nodeID == "local") && curBound && (err == nil || errors.Is(err, ErrKey)) {
			return primary, nil
		}
		if err != nil {
			return ResolvedNodeBinding{}, err
		}
		return ResolvedNodeBinding{}, ErrKey
	}
	if curBound {
		if nodeID != "" {
			primary.NodeID = nodeID
		}
		return primary, nil
	}
	return ResolvedNodeBinding{}, ErrKey
}

// StartArena creates 2 independent sibling conversations (lane 0 and lane 1) sharing
// a single arena_group_id in chat.db v5 and launches both inference streams genuinely
// concurrently, with isolated streamKeys, cancel handles, error states, and snapshots.
func (o *Orchestrator) StartArena(ctx context.Context, req StartArenaRequest) (StartArenaResult, error) {
	promptText := req.Prompt
	ids := req.Attachments
	if strings.TrimSpace(promptText) == "" && len(ids) == 0 {
		return StartArenaResult{}, ErrInput
	}
	if len(ids) > MaxImages {
		return StartArenaResult{}, ErrInput
	}

	var resolvedLanes [2]ResolvedNodeBinding
	var laneModels [2]Model
	var laneEfforts [2]Effort
	cleanupBindings := func() {
		for _, rl := range resolvedLanes {
			if rl.OwnedBinding && rl.Binding != nil {
				rl.Binding.Close()
			}
		}
	}

	for i := 0; i < 2; i++ {
		spec := req.Lanes[i]
		modelID := strings.TrimSpace(spec.ModelID)
		if modelID == "" {
			cleanupBindings()
			return StartArenaResult{}, ErrModel
		}
		eff := Effort(strings.TrimSpace(spec.Effort))
		if eff == "" {
			eff = Automatic
		}
		if !validEffort(eff) {
			cleanupBindings()
			return StartArenaResult{}, ErrInput
		}
		rb, err := o.resolveLaneBinding(ctx, spec.NodeID)
		if err != nil {
			cleanupBindings()
			return StartArenaResult{}, err
		}
		resolvedLanes[i] = rb
		laneModels[i] = o.lookupKnownModel(modelID)
		laneEfforts[i] = eff
	}

	use, _ := ctx.Value(imageUseKey{}).(ImageUse)
	draftScope := req.DraftScope
	if draftScope == "new" {
		draftScope = ""
	}
	var primaryEpoch string
	o.mu.Lock()
	if o.credentials.Epoch != "" {
		primaryEpoch = o.credentials.Epoch
	} else {
		primaryEpoch = resolvedLanes[0].NodeEpoch
	}
	store := o.store
	lib, libErr := store.ReadLibrary(ctx)
	o.mu.Unlock()
	if libErr != nil {
		cleanupBindings()
		return StartArenaResult{}, libErr
	}
	if len(ids) > 0 {
		if use == nil {
			cleanupBindings()
			return StartArenaResult{}, ErrInput
		}
		if err := use(draftScope, primaryEpoch, ids, nil); err != nil {
			cleanupBindings()
			return StartArenaResult{}, err
		}
	}

	arenaGroupID := "arena-" + rand.Text()
	nowMs := time.Now().UnixMilli()
	baseTitle := strings.TrimSpace(req.Title)
	isPlaceholder := baseTitle == ""
	if isPlaceholder {
		baseTitle = "Arena 对照"
	}

	var gens [2]*generation
	var out StartArenaResult
	out.ArenaGroupID = arenaGroupID

	commitBothLanes := func(images [][]byte) error {
		for i := 0; i < 2; i++ {
			spec := req.Lanes[i]
			rb := resolvedLanes[i]
			sysRules := req.SystemPrompt
			if strings.TrimSpace(spec.SystemPrompt) != "" {
				sysRules = spec.SystemPrompt
			}
			skills, settings, provider, err := promptLibrary(lib, sysRules)
			if err != nil {
				return err
			}
			expanded := skills.Expand(promptText)

			convID := rand.Text()
			userID := rand.Text()
			replyID := rand.Text()
			opID := rand.Text()
			streamKey := FormatChatStreamKey(convID, opID)

			c := storage.Conversation{
				ID:                 convID,
				Title:              baseTitle + " · #" + strconv.Itoa(i+1),
				IsPlaceholderTitle: isPlaceholder,
				ServerIdentifier:   rb.ServerIdentifier,
				SystemPrompt:       sysRules,
				ModelID:            laneModels[i].ID,
				ReasoningEffort:    string(laneEfforts[i]),
				WebSearchEnabled:   req.WebSearch,
				CreatedAt:          nowMs + int64(i),
				UpdatedAt:          nowMs + int64(i),
			}

			userEntry := storage.Entry{
				Message: storage.Message{
					ID:             userID,
					Role:           "user",
					ExpandedPrompt: expanded.Prompt,
					CreatedAt:      c.CreatedAt,
					UpdatedAt:      c.UpdatedAt,
					Progress: storage.Progress{
						State:       "completed",
						DisplayText: promptText,
					},
				},
			}
			reqImages := make([]Image, 0, len(images))
			for _, jpeg := range images {
				cloned := bytes.Clone(jpeg)
				userEntry.Files = append(userEntry.Files, storage.Blob{
					MIMEType: "image/jpeg",
					Data:     bytes.NewReader(cloned),
				})
				reqImages = append(reqImages, Image{MIME: "image/jpeg", Data: cloned})
			}

			replyMsg := storage.Message{
				ID:               replyID,
				Seq:              1,
				Role:             "assistant",
				ModelID:          laneModels[i].ID,
				ReplyToMessageID: userID,
				State:            "streaming",
				CreatedAt:        c.CreatedAt,
				UpdatedAt:        c.UpdatedAt,
			}
			if c.WebSearchEnabled {
				replyMsg.SearchQuery = expanded.SearchQuery
			}

			fullReq := Request{
				ConversationID: convID,
				PreviousServer: rb.ServerIdentifier,
				Model:          laneModels[i],
				Effort:         laneEfforts[i],
				Images:         reqImages,
			}

			credRevStr := strconv.FormatUint(rb.CredentialRevision, 10)
			streamBuf := newActiveStreamBuffer(activeStreamMeta{
				TopologyEpoch:      rb.TopologyEpoch,
				NodeID:             rb.NodeID,
				StreamKey:          streamKey,
				NodeEpoch:          rb.NodeEpoch,
				CredentialRevision: credRevStr,
				ConversationID:     convID,
				MessageID:          replyID,
				OperationID:        opID,
				ArenaGroupID:       arenaGroupID,
				InitialVersion:     1,
			})

			g := &generation{
				id:                 opID,
				epoch:              rb.NodeEpoch,
				nodeID:             rb.NodeID,
				topologyEpoch:      rb.TopologyEpoch,
				credRev:            rb.CredentialRevision,
				streamKey:          streamKey,
				arenaGroupID:       arenaGroupID,
				independentBinding: true,
				ownedBinding:       rb.OwnedBinding,
				c:                  c,
				b:                  rb.Binding,
				req:                fullReq,
				input:              expanded,
				settings:           settings,
				provider:           provider,
				reply:              replyMsg,
				streamBuf:          streamBuf,
				attemptID:          rand.Text(),
				started:            time.Now().UnixMilli(),
				autoTitle:          false,
			}
			replyMsg.Progress = g.progress("streaming", nil)
			ver, err := store.Create(ctx, c, userEntry, storage.Entry{Message: replyMsg})
			var cleanup *storage.CleanupError
			if err != nil && !errors.As(err, &cleanup) {
				return err
			}
			g.version = ver
			streamBuf.SetVersion(ver)
			_ = store.SetMessageLineageMetadata(ctx, convID, userID, arenaGroupID, "", rb.NodeID)
			_ = store.SetMessageLineageMetadata(ctx, convID, replyID, arenaGroupID, "", rb.NodeID)

			gens[i] = g
			out.Lanes[i] = ArenaLaneHandle{
				Lane:           i,
				ArenaGroupID:   arenaGroupID,
				ConversationID: convID,
				Version:        strconv.FormatInt(ver, 10),
				MessageID:      replyID,
				OperationID:    opID,
				Epoch:          rb.NodeEpoch,
				NodeID:         rb.NodeID,
				ModelID:        laneModels[i].ID,
				Effort:         string(laneEfforts[i]),
				StreamKey:      streamKey,
				Watermark: StreamWatermarkEnvelope{
					TopologyEpoch:      rb.TopologyEpoch,
					NodeID:             rb.NodeID,
					StreamKey:          streamKey,
					NodeEpoch:          rb.NodeEpoch,
					CredentialRevision: credRevStr,
					Seq:                "0",
				},
			}
		}
		return nil
	}

	var commitErr error
	if len(ids) > 0 {
		commitErr = use(draftScope, primaryEpoch, ids, commitBothLanes)
	} else {
		commitErr = commitBothLanes(nil)
	}
	var cleanup *storage.CleanupError
	if commitErr != nil && !errors.As(commitErr, &cleanup) {
		cleanupBindings()
		return StartArenaResult{}, commitErr
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		cleanupBindings()
		return StartArenaResult{}, ErrConnectionChanged
	}
	for i := 0; i < 2; i++ {
		g := gens[i]
		g.ctx, g.cancel = context.WithCancelCause(context.Background())
		streamKey := g.streamKey
		onDeltaFlush := func() {
			if o.deltaHub == nil || !o.deltaHub.HasSubscribers(streamKey) {
				o.Notify()
			}
		}
		g.coalescer = newDeltaCoalescer(g.streamBuf, o.deltaHub, o.deltaTicker, DefaultDeltaInterval, onDeltaFlush)
		o.active[g.c.ID] = g
		o.activeByStream[g.streamKey] = g
		o.arenaGroups[g.c.ID] = arenaGroupID
	}
	o.signal()
	o.wg.Add(2)
	o.mu.Unlock()

	for i := 0; i < 2; i++ {
		laneGen := gens[i]
		go func() {
			defer o.wg.Done()
			o.run(laneGen)
		}()
	}
	return out, nil
}

func (o *Orchestrator) lookupKnownModel(modelID string) Model {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, m := range o.models {
		if m.ID == modelID {
			return m
		}
	}
	return Model{ID: modelID}
}
