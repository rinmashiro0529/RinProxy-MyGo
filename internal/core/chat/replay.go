package chat

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/telemetry"
)

var (
	ErrForkUnavailable           = errors.New("forkTraceUnavailable")
	ErrForkModeForbidden         = errors.New("forkModeForbidden")
	ErrCleanTurnBoundaryRequired = errors.New("cleanUserTurnBoundaryRequired")
)

type ForkMode string

const (
	ForkModeExactWire       ForkMode = "ExactWire"
	ForkModeNormalizedArena ForkMode = "NormalizedArena"
	ForkModeBlankPrefill    ForkMode = "BlankPrefill"

	maxReplayDecompressedBytes = 8 * 1024 * 1024
)

// FrozenHistoricalTool projects a replayed historical tool call strictly as a
// read-only record. Replayed tools are NEVER auto-executed during ForkFromTrace.
type FrozenHistoricalTool struct {
	CallID    string `json:"callId"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Output    string `json:"output,omitempty"`
	IsError   bool   `json:"isError,omitempty"`
	Frozen    bool   `json:"frozen"`
	ReadOnly  bool   `json:"readOnly"`
}

type ForkEligibility struct {
	TraceID                       string                 `json:"traceId"`
	SourceNodeID                  string                 `json:"sourceNodeId"`
	Protocol                      string                 `json:"protocol,omitempty"`
	Model                         string                 `json:"model,omitempty"`
	Effort                        string                 `json:"effort,omitempty"`
	AllowedModes                  []ForkMode             `json:"allowedModes"`
	ExactWireAvailable            bool                   `json:"exactWireAvailable"`
	NormalizedArenaAvailable      bool                   `json:"normalizedArenaAvailable"`
	BlankPrefillAvailable         bool                   `json:"blankPrefillAvailable"`
	UnavailableCode               string                 `json:"unavailableCode,omitempty"`
	UnavailableReason             string                 `json:"unavailableReason,omitempty"`
	RemovedFeatures               []string               `json:"removedFeatures"`
	RequiresCleanUserTurnBoundary bool                   `json:"requiresCleanUserTurnBoundary"`
	CleanForkTurnIndex            int                    `json:"cleanForkTurnIndex"`
	HistoricalTools               []FrozenHistoricalTool `json:"historicalTools"`
}

type ForkFromTraceRequest struct {
	TraceID                  string   `json:"traceId"`
	SourceNodeID             string   `json:"sourceNodeId"`
	Mode                     ForkMode `json:"mode"`
	TargetModel              string   `json:"targetModel,omitempty"`
	TargetEffort             string   `json:"targetEffort,omitempty"`
	UseCleanUserTurnBoundary bool     `json:"useCleanUserTurnBoundary,omitempty"`
}

type ForkFromTraceResult struct {
	ConversationID                string                 `json:"conversationId"`
	Version                       string                 `json:"version"`
	Mode                          ForkMode               `json:"mode"`
	ModelID                       string                 `json:"modelId"`
	Effort                        string                 `json:"effort"`
	RemovedFeatures               []string               `json:"removedFeatures"`
	ForkedAtCleanUserTurnBoundary bool                   `json:"forkedAtCleanUserTurnBoundary"`
	FrozenTools                   []FrozenHistoricalTool `json:"frozenTools"`
	AutoExecutedToolCount         int                    `json:"autoExecutedToolCount"`
}

type TraceInspectionRecord struct {
	TraceID          string
	SourceNodeID     string
	MetadataOnly     bool
	HasTraceMeta     bool
	Protocol         ports.WireProtocol
	Model            string
	RecorderDisabled bool
	Shredded         bool
	EvictedOrExpired bool
	PayloadTruncated bool
	HasFullPayload   bool
	RequestBody      string
	ResponseBody     string
}

// TraceReplaySource abstracts local AEAD FlightRecorder + telemetry metadata lookup
// without coupling Orchestrator to host runtime wiring.
type TraceReplaySource interface {
	LoadTraceForReplay(ctx context.Context, traceID, sourceNodeID string) (TraceInspectionRecord, error)
}

type NodeMetadataOnlyChecker func(ctx context.Context, nodeID string) (metadataOnly bool, found bool)

type TelemetryTraceSource struct {
	telemetryStore *telemetry.Store
	cipher         ports.AEADCipher
	clock          ports.Clock
	nodeChecker    NodeMetadataOnlyChecker
}

func NewTelemetryTraceSource(
	telStore *telemetry.Store,
	cipher ports.AEADCipher,
	clock ports.Clock,
	nodeChecker NodeMetadataOnlyChecker,
) *TelemetryTraceSource {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	return &TelemetryTraceSource{
		telemetryStore: telStore,
		cipher:         cipher,
		clock:          clock,
		nodeChecker:    nodeChecker,
	}
}

type replayScrubbedFrame struct {
	RequestID        string             `json:"request_id"`
	VirtualKeyID     string             `json:"virtual_key_id"`
	Protocol         ports.WireProtocol `json:"protocol,omitempty"`
	Model            string             `json:"model,omitempty"`
	RequestBody      string             `json:"request_body,omitempty"`
	ResponseBody     string             `json:"response_body,omitempty"`
	PayloadTruncated bool               `json:"payload_truncated"`
}

func (s *TelemetryTraceSource) LoadTraceForReplay(ctx context.Context, traceID, sourceNodeID string) (TraceInspectionRecord, error) {
	traceID = strings.TrimSpace(traceID)
	if traceID == "" {
		return TraceInspectionRecord{}, ErrInput
	}
	nodeID := strings.TrimSpace(sourceNodeID)
	if nodeID == "" {
		nodeID = "local"
	}
	out := TraceInspectionRecord{
		TraceID:      traceID,
		SourceNodeID: nodeID,
	}

	// Remote Metadata-Only privacy iron law: NEVER fetch or decrypt flight-recorder
	// request/response bodies when sourceNodeID != "local" or node is metadataOnly.
	if nodeID != "local" {
		out.MetadataOnly = true
	} else if s.nodeChecker != nil {
		if metaOnly, ok := s.nodeChecker(ctx, nodeID); ok && metaOnly {
			out.MetadataOnly = true
		}
	}
	if out.MetadataOnly {
		if s.telemetryStore != nil {
			if tr, _, _, err := s.telemetryStore.GetTrace(ctx, traceID); err == nil {
				out.HasTraceMeta = true
				out.Model = tr.RequestedModel
				out.Protocol = tr.Protocol
			}
		}
		return out, nil
	}

	if s.telemetryStore == nil {
		return TraceInspectionRecord{}, ErrForkUnavailable
	}

	var traceMeta telemetry.TraceRecord
	if tr, _, _, err := s.telemetryStore.GetTrace(ctx, traceID); err == nil {
		traceMeta = tr
		out.HasTraceMeta = true
		out.Model = tr.RequestedModel
		out.Protocol = tr.Protocol
		if tr.NodeID != "" && tr.NodeID != "local" {
			out.SourceNodeID = tr.NodeID
			out.MetadataOnly = true
			return out, nil
		}
	}

	frMeta, metaErr := s.telemetryStore.ReadFlightRecorderMeta(ctx)
	rec, recErr := s.telemetryStore.GetFlightRecord(ctx, traceID)
	nowMs := s.clock.NowUTC().UnixMilli()

	if recErr != nil {
		if errors.Is(recErr, telemetry.ErrNotFound) {
			if !out.HasTraceMeta {
				if metaErr == nil && (frMeta.Status == telemetry.FlightStatusShredding || frMeta.Status == telemetry.FlightStatusShredIncomplete || frMeta.TargetDEKGen > 0 || frMeta.ActiveDEKGen > 1) {
					out.Shredded = true
					return out, nil
				}
				return TraceInspectionRecord{}, storage.ErrNotFound
			}
			// Distinguish CryptoShred deletion from 24h/64 MiB ring eviction or disabled recorder.
			if metaErr == nil {
				switch {
				case frMeta.Status == telemetry.FlightStatusShredding || frMeta.Status == telemetry.FlightStatusShredIncomplete:
					out.Shredded = true
				case (frMeta.TargetDEKGen > 0 || frMeta.ActiveDEKGen > 1) && (traceMeta.StartedAtMs == 0 || traceMeta.StartedAtMs <= frMeta.UpdatedAtMs):
					out.Shredded = true
				case frMeta.Status == telemetry.FlightStatusDisabled:
					out.RecorderDisabled = true
				default:
					out.EvictedOrExpired = true
				}
			} else {
				out.EvictedOrExpired = true
			}
			return out, nil
		}
		return TraceInspectionRecord{}, recErr
	}

	if metaErr == nil && (frMeta.Status == telemetry.FlightStatusShredding || (frMeta.TargetDEKGen > 0 && rec.DEKGeneration <= frMeta.TargetDEKGen)) {
		out.Shredded = true
		return out, nil
	}

	if rec.ExpiresAtMs > 0 && nowMs >= rec.ExpiresAtMs {
		out.EvictedOrExpired = true
		return out, nil
	}

	if s.cipher == nil || !s.cipher.Available() {
		out.UnavailableCipher()
		return out, nil
	}

	aad := ports.AEADRecordAAD{
		RequestID:     rec.RequestID,
		VirtualKeyID:  rec.VirtualKeyID,
		DEKGeneration: rec.DEKGeneration,
		ExpiresAtMs:   rec.ExpiresAtMs,
	}
	compressed, openErr := s.cipher.Open(rec.DEKGeneration, aad, rec.Ciphertext)
	if openErr != nil {
		if errors.Is(openErr, ports.ErrAEADKeyShredded) {
			out.Shredded = true
			return out, nil
		}
		out.EvictedOrExpired = true
		return out, nil
	}
	defer clear(compressed)

	zr := flate.NewReader(bytes.NewReader(compressed))
	jsonBytes, readErr := io.ReadAll(io.LimitReader(zr, maxReplayDecompressedBytes+1))
	closeErr := zr.Close()
	if readErr != nil || closeErr != nil || len(jsonBytes) > maxReplayDecompressedBytes {
		clear(jsonBytes)
		out.PayloadTruncated = true
		return out, nil
	}
	var frame replayScrubbedFrame
	unmarshalErr := json.Unmarshal(jsonBytes, &frame)
	clear(jsonBytes)
	if unmarshalErr != nil {
		out.PayloadTruncated = true
		return out, nil
	}

	if frame.Model != "" && out.Model == "" {
		out.Model = frame.Model
	}
	if frame.Protocol != "" && out.Protocol == "" {
		out.Protocol = frame.Protocol
	}
	if rec.PayloadTruncated || frame.PayloadTruncated {
		out.PayloadTruncated = true
		return out, nil
	}
	if strings.TrimSpace(frame.RequestBody) == "" {
		out.EvictedOrExpired = true
		return out, nil
	}

	out.HasFullPayload = true
	out.RequestBody = frame.RequestBody
	out.ResponseBody = frame.ResponseBody
	return out, nil
}

func (r *TraceInspectionRecord) UnavailableCipher() {
	r.RecorderDisabled = true
}

type parsedReplayTurn struct {
	Role        string
	Text        string
	Reasoning   string
	CleanUser   bool
	FrozenTools []FrozenHistoricalTool
}

type parsedReplayTranscript struct {
	Model                         string
	Effort                        string
	SystemPrompt                  string
	Protocol                      string
	RemovedFeatures               []string
	RequiresCleanUserTurnBoundary bool
	CleanForkTurnIndex            int
	Turns                         []parsedReplayTurn
	AllFrozenTools                []FrozenHistoricalTool
}

func (o *Orchestrator) SetTraceReplaySource(src TraceReplaySource) {
	o.mu.Lock()
	o.traceSource = src
	o.mu.Unlock()
}

func (o *Orchestrator) InspectForkEligibility(ctx context.Context, traceID, sourceNodeID string) (ForkEligibility, error) {
	o.mu.Lock()
	src := o.traceSource
	o.mu.Unlock()
	if src == nil {
		return ForkEligibility{}, ErrForkUnavailable
	}
	rec, err := src.LoadTraceForReplay(ctx, traceID, sourceNodeID)
	if err != nil {
		return ForkEligibility{}, err
	}
	elig, _ := buildForkEligibility(rec)
	return elig, nil
}

func (o *Orchestrator) ForkFromTrace(ctx context.Context, req ForkFromTraceRequest) (ForkFromTraceResult, error) {
	o.mu.Lock()
	src := o.traceSource
	store := o.store
	o.mu.Unlock()
	if src == nil || store == nil {
		return ForkFromTraceResult{}, ErrForkUnavailable
	}
	rec, err := src.LoadTraceForReplay(ctx, req.TraceID, req.SourceNodeID)
	if err != nil {
		return ForkFromTraceResult{}, err
	}
	elig, parsed := buildForkEligibility(rec)

	mode := req.Mode
	if mode == "" {
		if elig.ExactWireAvailable {
			mode = ForkModeExactWire
		} else {
			mode = ForkModeBlankPrefill
		}
	}
	if !slices.Contains(elig.AllowedModes, mode) {
		return ForkFromTraceResult{}, ErrForkModeForbidden
	}

	modelID := strings.TrimSpace(req.TargetModel)
	if modelID == "" {
		modelID = elig.Model
	}
	effort := strings.TrimSpace(req.TargetEffort)
	if effort == "" {
		effort = elig.Effort
	}
	if effort == "" {
		effort = string(Automatic)
	}

	nowMs := time.Now().UnixMilli()
	convID := rand.Text()
	title := "Trace Fork"
	if elig.TraceID != "" {
		short := elig.TraceID
		if len(short) > 12 {
			short = short[:12]
		}
		title = "Fork · " + short
	}

	if mode == ForkModeBlankPrefill {
		c := storage.Conversation{
			ID:                 convID,
			Title:              title,
			IsPlaceholderTitle: true,
			ModelID:            modelID,
			ReasoningEffort:    effort,
			CreatedAt:          nowMs,
			UpdatedAt:          nowMs,
		}
		ver, createErr := store.Create(ctx, c)
		if createErr != nil {
			return ForkFromTraceResult{}, createErr
		}
		o.Notify()
		return ForkFromTraceResult{
			ConversationID:        convID,
			Version:               strconv.FormatInt(ver, 10),
			Mode:                  ForkModeBlankPrefill,
			ModelID:               modelID,
			Effort:                effort,
			RemovedFeatures:       []string{},
			FrozenTools:           []FrozenHistoricalTool{},
			AutoExecutedToolCount: 0,
		}, nil
	}

	turns := slices.Clone(parsed.Turns)
	forkedClean := false
	removed := []string{}
	if mode == ForkModeNormalizedArena {
		removed = slices.Clone(elig.RemovedFeatures)
		if elig.RequiresCleanUserTurnBoundary {
			if !req.UseCleanUserTurnBoundary || elig.CleanForkTurnIndex < 0 || elig.CleanForkTurnIndex >= len(turns) {
				return ForkFromTraceResult{}, ErrCleanTurnBoundaryRequired
			}
			turns = slices.Clone(turns[:elig.CleanForkTurnIndex+1])
			forkedClean = true
		}
	}

	// Build persisted read-only conversation entries.
	// Iron Law: Historical tool calls are strictly frozen as read-only FrozenHistoricalTool
	// projections and storage.ToolStep metadata; ZERO automatic tool executions ever occur!
	entries := make([]storage.Entry, 0, len(turns))
	frozenOut := []FrozenHistoricalTool{}
	var lastUserID string
	for i, t := range turns {
		msgID := rand.Text()
		ts := nowMs + int64(i)
		if t.Role == "user" {
			text := t.Text
			if text == "" {
				text = "[replayed user turn]"
			}
			lastUserID = msgID
			entries = append(entries, storage.Entry{
				Message: storage.Message{
					ID:        msgID,
					Role:      "user",
					CreatedAt: ts,
					UpdatedAt: ts,
					Progress: storage.Progress{
						State:       "completed",
						DisplayText: text,
					},
				},
			})
			continue
		}

		var steps []storage.ToolStep
		for idx, ft := range t.FrozenTools {
			ft.Frozen = true
			ft.ReadOnly = true
			frozenOut = append(frozenOut, ft)
			target := ft.Name
			if target == "" {
				target = "frozen_tool"
			}
			steps = append(steps, storage.ToolStep{
				ID:       "frozen-" + strconv.Itoa(idx) + "-" + ft.CallID,
				Kind:     "frozen_tool",
				Target:   sanitizeFrozenToolTarget(target),
				Provider: "replay_frozen",
				Reason:   "completed",
				Chars:    len(ft.Output),
			})
		}
		reasoning := t.Reasoning
		if mode == ForkModeNormalizedArena && slices.Contains(removed, "redacted_thinking") {
			// Stripped non-portable redacted/encrypted reasoning artifacts in NormalizedArena.
			reasoning = strings.TrimSpace(reasoning)
		}
		entries = append(entries, storage.Entry{
			Message: storage.Message{
				ID:               msgID,
				Role:             "assistant",
				ModelID:          modelID,
				ReplyToMessageID: lastUserID,
				CreatedAt:        ts,
				UpdatedAt:        ts,
				Progress: storage.Progress{
					State:       "completed",
					DisplayText: t.Text,
					Reasoning:   reasoning,
					ToolSteps:   steps,
				},
			},
		})
	}

	c := storage.Conversation{
		ID:                 convID,
		Title:              title,
		IsPlaceholderTitle: false,
		SystemPrompt:       parsed.SystemPrompt,
		ModelID:            modelID,
		ReasoningEffort:    effort,
		CreatedAt:          nowMs,
		UpdatedAt:          nowMs,
	}
	ver, createErr := store.Create(ctx, c, entries...)
	if createErr != nil {
		return ForkFromTraceResult{}, createErr
	}
	for _, entry := range entries {
		_ = store.SetMessageLineageMetadata(ctx, convID, entry.Message.ID, "", elig.TraceID, elig.SourceNodeID)
	}
	o.Notify()

	return ForkFromTraceResult{
		ConversationID:                convID,
		Version:                       strconv.FormatInt(ver, 10),
		Mode:                          mode,
		ModelID:                       modelID,
		Effort:                        effort,
		RemovedFeatures:               removed,
		ForkedAtCleanUserTurnBoundary: forkedClean,
		FrozenTools:                   frozenOut,
		AutoExecutedToolCount:         0,
	}, nil
}

func sanitizeFrozenToolTarget(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch r {
		case '/', '?', '#', '@', '\\', ' ', '\t', '\r', '\n':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "frozen_tool"
	}
	return b.String()
}

func buildForkEligibility(rec TraceInspectionRecord) (ForkEligibility, parsedReplayTranscript) {
	nodeID := rec.SourceNodeID
	if nodeID == "" {
		nodeID = "local"
	}
	elig := ForkEligibility{
		TraceID:               rec.TraceID,
		SourceNodeID:          nodeID,
		Protocol:              string(rec.Protocol),
		Model:                 rec.Model,
		Effort:                string(Automatic),
		AllowedModes:          []ForkMode{ForkModeBlankPrefill},
		BlankPrefillAvailable: true,
		RemovedFeatures:       []string{},
		CleanForkTurnIndex:    -1,
		HistoricalTools:       []FrozenHistoricalTool{},
	}

	switch {
	case rec.MetadataOnly || nodeID != "local":
		elig.UnavailableCode = "remote_metadata_only"
		elig.UnavailableReason = "远端节点遵循 Metadata-Only 隐私边界，未录制请求正文"
		return elig, parsedReplayTranscript{}
	case rec.Shredded:
		elig.UnavailableCode = "crypto_shredded"
		elig.UnavailableReason = "本机飞行记录已被 CryptoShred 密码学粉碎，无法还原原始载荷"
		return elig, parsedReplayTranscript{}
	case rec.PayloadTruncated:
		elig.UnavailableCode = "payload_truncated"
		elig.UnavailableReason = "载荷超出 2 MiB 单条录制上限已截断，禁止不完整上下文重放"
		return elig, parsedReplayTranscript{}
	case rec.RecorderDisabled:
		elig.UnavailableCode = "recorder_disabled"
		elig.UnavailableReason = "飞行记录仪未启用或密钥不可用，未保存正文载荷"
		return elig, parsedReplayTranscript{}
	case rec.EvictedOrExpired || !rec.HasFullPayload:
		elig.UnavailableCode = "record_evicted"
		elig.UnavailableReason = "录制记录已超出 24h/64 MiB 环形窗口被淘汰"
		return elig, parsedReplayTranscript{}
	}

	parsed, err := parseRecordedPayload(rec.Protocol, rec.RequestBody, rec.ResponseBody)
	if err != nil {
		elig.UnavailableCode = "corrupt_payload"
		elig.UnavailableReason = "录制载荷结构损坏，仅支持空白对照会话预填"
		return elig, parsedReplayTranscript{}
	}

	if parsed.Model != "" {
		elig.Model = parsed.Model
	}
	if parsed.Effort != "" {
		elig.Effort = parsed.Effort
	}
	if parsed.Protocol != "" {
		elig.Protocol = parsed.Protocol
	}
	elig.ExactWireAvailable = true
	elig.NormalizedArenaAvailable = !parsed.RequiresCleanUserTurnBoundary || parsed.CleanForkTurnIndex >= 0
	if elig.NormalizedArenaAvailable {
		elig.AllowedModes = []ForkMode{ForkModeExactWire, ForkModeNormalizedArena, ForkModeBlankPrefill}
	} else {
		elig.AllowedModes = []ForkMode{ForkModeExactWire, ForkModeBlankPrefill}
	}
	elig.RemovedFeatures = slices.Clone(parsed.RemovedFeatures)
	elig.RequiresCleanUserTurnBoundary = parsed.RequiresCleanUserTurnBoundary
	elig.CleanForkTurnIndex = parsed.CleanForkTurnIndex
	elig.HistoricalTools = slices.Clone(parsed.AllFrozenTools)
	return elig, parsed
}

func parseRecordedPayload(protoHint ports.WireProtocol, reqBody, respBody string) (parsedReplayTranscript, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(reqBody), &root); err != nil || root == nil {
		return parsedReplayTranscript{}, errors.New("invalid_request_json")
	}

	var out parsedReplayTranscript
	_ = json.Unmarshal(root["model"], &out.Model)

	removedSet := make(map[string]bool)
	addRemoved := func(feat string) {
		if !removedSet[feat] {
			removedSet[feat] = true
			out.RemovedFeatures = append(out.RemovedFeatures, feat)
		}
	}

	var prevRespID string
	if json.Unmarshal(root["previous_response_id"], &prevRespID) == nil && strings.TrimSpace(prevRespID) != "" {
		addRemoved("previous_response_id")
	}

	// Detect protocol from fields + hint.
	proto := protoHint
	switch {
	case root["input"] != nil || prevRespID != "" && root["messages"] == nil:
		proto = ports.ProtocolOpenAIResponses
	case root["system"] != nil || protoHint == ports.ProtocolAnthropic:
		if root["messages"] != nil {
			proto = ports.ProtocolAnthropic
		}
	case root["messages"] != nil && proto == "":
		proto = ports.ProtocolOpenAIChat
	}
	out.Protocol = string(proto)

	// Extract effort & system instructions.
	var reffort string
	if json.Unmarshal(root["reasoning_effort"], &reffort) == nil && reffort != "" {
		out.Effort = reffort
	}
	if rObj := unpack(root["reasoning"]); rObj != nil {
		if eff := text(rObj, "effort"); eff != "" {
			out.Effort = eff
		}
	}
	if outCfg := unpack(root["output_config"]); outCfg != nil {
		if eff := text(outCfg, "effort"); eff != "" {
			out.Effort = eff
		}
	}
	if sysStr := text(root, "instructions"); sysStr != "" {
		out.SystemPrompt = sysStr
	} else if sysRaw := root["system"]; len(sysRaw) > 0 {
		var s string
		if json.Unmarshal(sysRaw, &s) == nil {
			out.SystemPrompt = s
		} else {
			var sysBlocks []map[string]any
			if json.Unmarshal(sysRaw, &sysBlocks) == nil {
				var parts []string
				for _, b := range sysBlocks {
					if txt, _ := b["text"].(string); txt != "" {
						parts = append(parts, txt)
					}
				}
				out.SystemPrompt = strings.Join(parts, "\n")
			}
		}
	}

	toolIndex := make(map[string]*FrozenHistoricalTool)
	registerTool := func(callID, name, args string) FrozenHistoricalTool {
		ft := FrozenHistoricalTool{
			CallID:    callID,
			Name:      name,
			Arguments: args,
			Frozen:    true,
			ReadOnly:  true,
		}
		out.AllFrozenTools = append(out.AllFrozenTools, ft)
		if callID != "" {
			toolIndex[callID] = &out.AllFrozenTools[len(out.AllFrozenTools)-1]
		}
		return ft
	}
	attachToolOutput := func(callID, output string, isErr bool) {
		if ft, ok := toolIndex[callID]; ok {
			ft.Output = output
			ft.IsError = isErr
			for i := range out.Turns {
				for j := range out.Turns[i].FrozenTools {
					if out.Turns[i].FrozenTools[j].CallID == callID {
						out.Turns[i].FrozenTools[j].Output = output
						out.Turns[i].FrozenTools[j].IsError = isErr
					}
				}
			}
		} else {
			out.AllFrozenTools = append(out.AllFrozenTools, FrozenHistoricalTool{
				CallID:   callID,
				Name:     "tool_output",
				Output:   output,
				IsError:  isErr,
				Frozen:   true,
				ReadOnly: true,
			})
		}
	}

	lastItemWasToolContinuation := false

	if rawMsgs := root["messages"]; len(rawMsgs) > 0 {
		var msgs []map[string]json.RawMessage
		if err := json.Unmarshal(rawMsgs, &msgs); err != nil {
			return parsedReplayTranscript{}, err
		}
		for _, m := range msgs {
			var role string
			_ = json.Unmarshal(m["role"], &role)
			var enc string
			if json.Unmarshal(m["encrypted_content"], &enc) == nil && enc != "" {
				addRemoved("encrypted_reasoning")
			}

			if role == "system" || role == "developer" {
				if txt := extractContentText(m["content"]); txt != "" {
					if out.SystemPrompt != "" {
						out.SystemPrompt += "\n" + txt
					} else {
						out.SystemPrompt = txt
					}
				}
				continue
			}

			if role == "tool" {
				var callID string
				_ = json.Unmarshal(m["tool_call_id"], &callID)
				attachToolOutput(callID, extractContentText(m["content"]), false)
				lastItemWasToolContinuation = true
				continue
			}

			turn := parsedReplayTurn{Role: role}
			var reasoning string
			if json.Unmarshal(m["reasoning_content"], &reasoning) == nil && reasoning != "" {
				turn.Reasoning = reasoning
			}

			// Parse content (string or structured content blocks).
			hasToolResultBlock := false
			hasCleanTextBlock := false
			if rawContent := m["content"]; len(rawContent) > 0 {
				var plain string
				if json.Unmarshal(rawContent, &plain) == nil {
					turn.Text = plain
					if strings.TrimSpace(plain) != "" {
						hasCleanTextBlock = true
					}
				} else {
					var blocks []map[string]json.RawMessage
					if json.Unmarshal(rawContent, &blocks) == nil {
						var textParts, reasonParts []string
						for _, b := range blocks {
							var bType string
							_ = json.Unmarshal(b["type"], &bType)
							var bEnc string
							if json.Unmarshal(b["encrypted_content"], &bEnc) == nil && bEnc != "" {
								addRemoved("encrypted_reasoning")
							}
							switch bType {
							case "text", "input_text", "output_text":
								var t string
								_ = json.Unmarshal(b["text"], &t)
								if t != "" {
									textParts = append(textParts, t)
									hasCleanTextBlock = true
								}
							case "thinking":
								var th, sig string
								_ = json.Unmarshal(b["thinking"], &th)
								_ = json.Unmarshal(b["signature"], &sig)
								if th != "" {
									reasonParts = append(reasonParts, th)
								}
								if sig != "" {
									addRemoved("thinking_signature")
								}
							case "redacted_thinking":
								addRemoved("redacted_thinking")
							case "tool_use":
								var id, name string
								_ = json.Unmarshal(b["id"], &id)
								_ = json.Unmarshal(b["name"], &name)
								args := strings.TrimSpace(string(b["input"]))
								if args == "" {
									args = "{}"
								}
								ft := registerTool(id, name, args)
								turn.FrozenTools = append(turn.FrozenTools, ft)
							case "tool_result":
								hasToolResultBlock = true
								var id string
								var isErr bool
								_ = json.Unmarshal(b["tool_use_id"], &id)
								_ = json.Unmarshal(b["is_error"], &isErr)
								attachToolOutput(id, extractContentText(b["content"]), isErr)
							}
						}
						turn.Text = strings.Join(textParts, "\n")
						if len(reasonParts) > 0 {
							turn.Reasoning = strings.Join(reasonParts, "\n")
						}
					}
				}
			}

			// Parse OpenAI assistant tool_calls.
			if rawCalls := m["tool_calls"]; len(rawCalls) > 0 {
				var calls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				}
				if json.Unmarshal(rawCalls, &calls) == nil {
					for _, c := range calls {
						ft := registerTool(c.ID, c.Function.Name, c.Function.Arguments)
						turn.FrozenTools = append(turn.FrozenTools, ft)
					}
				}
			}

			if role == "user" && hasToolResultBlock && !hasCleanTextBlock {
				lastItemWasToolContinuation = true
				continue
			}

			turn.CleanUser = role == "user" && !hasToolResultBlock
			lastItemWasToolContinuation = role == "assistant" && len(turn.FrozenTools) > 0
			out.Turns = append(out.Turns, turn)
		}
	} else if rawInput := root["input"]; len(rawInput) > 0 {
		var plainInput string
		if json.Unmarshal(rawInput, &plainInput) == nil {
			out.Turns = append(out.Turns, parsedReplayTurn{
				Role:      "user",
				Text:      plainInput,
				CleanUser: strings.TrimSpace(plainInput) != "",
			})
		} else {
			var items []map[string]json.RawMessage
			if err := json.Unmarshal(rawInput, &items); err != nil {
				return parsedReplayTranscript{}, err
			}
			var pendingAssistant *parsedReplayTurn
			flushAssistant := func() {
				if pendingAssistant != nil {
					out.Turns = append(out.Turns, *pendingAssistant)
					pendingAssistant = nil
				}
			}
			for _, item := range items {
				var iType, role, enc string
				_ = json.Unmarshal(item["type"], &iType)
				_ = json.Unmarshal(item["role"], &role)
				if json.Unmarshal(item["encrypted_content"], &enc) == nil && enc != "" {
					addRemoved("encrypted_reasoning")
				}
				switch iType {
				case "reasoning":
					if pendingAssistant == nil {
						pendingAssistant = &parsedReplayTurn{Role: "assistant"}
					}
					lastItemWasToolContinuation = false
				case "function_call":
					if pendingAssistant == nil {
						pendingAssistant = &parsedReplayTurn{Role: "assistant"}
					}
					var cid, name, args string
					_ = json.Unmarshal(item["call_id"], &cid)
					_ = json.Unmarshal(item["name"], &name)
					_ = json.Unmarshal(item["arguments"], &args)
					ft := registerTool(cid, name, args)
					pendingAssistant.FrozenTools = append(pendingAssistant.FrozenTools, ft)
					lastItemWasToolContinuation = true
				case "function_call_output":
					flushAssistant()
					var cid, output string
					_ = json.Unmarshal(item["call_id"], &cid)
					_ = json.Unmarshal(item["output"], &output)
					attachToolOutput(cid, output, false)
					lastItemWasToolContinuation = true
				default:
					flushAssistant()
					if role == "" {
						role = "user"
					}
					txt := extractContentText(item["content"])
					out.Turns = append(out.Turns, parsedReplayTurn{
						Role:      role,
						Text:      txt,
						CleanUser: role == "user" && strings.TrimSpace(txt) != "",
					})
					lastItemWasToolContinuation = false
				}
			}
			flushAssistant()
		}
	}

	// Parse recorded assistant response body (non-streaming JSON or SSE frames) if present
	// and not locked mid-tool-continuation request inspection.
	if strings.TrimSpace(respBody) != "" {
		respTurn, respRemoved := parseRecordedResponse(respBody)
		for _, feat := range respRemoved {
			addRemoved(feat)
		}
		if respTurn.Text != "" || respTurn.Reasoning != "" || len(respTurn.FrozenTools) > 0 {
			for _, ft := range respTurn.FrozenTools {
				out.AllFrozenTools = append(out.AllFrozenTools, ft)
			}
			if !lastItemWasToolContinuation {
				out.Turns = append(out.Turns, respTurn)
			}
		}
	}

	out.CleanForkTurnIndex = -1
	for i := len(out.Turns) - 1; i >= 0; i-- {
		if out.Turns[i].CleanUser {
			out.CleanForkTurnIndex = i
			break
		}
	}
	if lastItemWasToolContinuation || (prevRespID != "" && out.CleanForkTurnIndex < 0) {
		out.RequiresCleanUserTurnBoundary = true
	}

	return out, nil
}

func extractContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			var t string
			if json.Unmarshal(b["text"], &t) == nil && t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func parseRecordedResponse(respBody string) (parsedReplayTurn, []string) {
	turn := parsedReplayTurn{Role: "assistant"}
	var removed []string
	addRemoved := func(f string) {
		if !slices.Contains(removed, f) {
			removed = append(removed, f)
		}
	}

	trimmed := strings.TrimSpace(respBody)
	if strings.HasPrefix(trimmed, "{") {
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(trimmed), &m) == nil {
			var choices []struct {
				Message struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					EncryptedContent string `json:"encrypted_content"`
					ToolCalls        []struct {
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			}
			if json.Unmarshal(m["choices"], &choices) == nil && len(choices) > 0 {
				turn.Text = choices[0].Message.Content
				turn.Reasoning = choices[0].Message.ReasoningContent
				if choices[0].Message.EncryptedContent != "" {
					addRemoved("encrypted_reasoning")
				}
				for _, tc := range choices[0].Message.ToolCalls {
					turn.FrozenTools = append(turn.FrozenTools, FrozenHistoricalTool{
						CallID:    tc.ID,
						Name:      tc.Function.Name,
						Arguments: tc.Function.Arguments,
						Frozen:    true,
						ReadOnly:  true,
					})
				}
				return turn, removed
			}
			var contentBlocks []map[string]json.RawMessage
			if json.Unmarshal(m["content"], &contentBlocks) == nil {
				var texts, reasons []string
				for _, b := range contentBlocks {
					var bt string
					_ = json.Unmarshal(b["type"], &bt)
					switch bt {
					case "text":
						var t string
						_ = json.Unmarshal(b["text"], &t)
						if t != "" {
							texts = append(texts, t)
						}
					case "thinking":
						var th, sig string
						_ = json.Unmarshal(b["thinking"], &th)
						_ = json.Unmarshal(b["signature"], &sig)
						if th != "" {
							reasons = append(reasons, th)
						}
						if sig != "" {
							addRemoved("thinking_signature")
						}
					case "redacted_thinking":
						addRemoved("redacted_thinking")
					case "tool_use":
						var id, name string
						_ = json.Unmarshal(b["id"], &id)
						_ = json.Unmarshal(b["name"], &name)
						turn.FrozenTools = append(turn.FrozenTools, FrozenHistoricalTool{
							CallID:    id,
							Name:      name,
							Arguments: string(b["input"]),
							Frozen:    true,
							ReadOnly:  true,
						})
					}
				}
				turn.Text = strings.Join(texts, "\n")
				turn.Reasoning = strings.Join(reasons, "\n")
				return turn, removed
			}
		}
	}

	// Best-effort SSE response extraction.
	var textBuf, reasonBuf strings.Builder
	_ = scanSSE(strings.NewReader(respBody), func(data []byte) bool {
		if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
			return true
		}
		m := unpack(data)
		if m == nil {
			return false
		}
		if d := unpack(m["delta"]); d != nil {
			if text(d, "type") == "signature_delta" && text(d, "signature") != "" {
				addRemoved("thinking_signature")
			}
			if t := text(d, "text"); t != "" {
				textBuf.WriteString(t)
			}
			if th := text(d, "thinking"); th != "" {
				reasonBuf.WriteString(th)
			}
		}
		if cb := unpack(m["content_block"]); cb != nil && text(cb, "type") == "redacted_thinking" {
			addRemoved("redacted_thinking")
		}
		if text(m, "type") == "response.output_text.delta" {
			textBuf.WriteString(text(m, "delta"))
		}
		var choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"delta"`
		}
		if json.Unmarshal(m["choices"], &choices) == nil && len(choices) > 0 {
			textBuf.WriteString(choices[0].Delta.Content)
			reasonBuf.WriteString(choices[0].Delta.ReasoningContent)
		}
		return false
	}, func() {})
	turn.Text = textBuf.String()
	turn.Reasoning = reasonBuf.String()
	return turn, removed
}
