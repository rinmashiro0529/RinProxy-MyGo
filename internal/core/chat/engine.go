package chat

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

type Image struct {
	MIME string
	Data []byte
}

type Turn struct {
	Role, Text string
	Images     []Image
}

type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type ToolCall struct{ ID, Name, Arguments string }

type ToolResult struct {
	CallID, Content string
	IsError         bool
}

// RoundContinuation is an in-memory capability. Nothing in its wire transcript
// (including signed/private thinking blocks) is part of the public DTO.
type RoundContinuation struct {
	binding                               *Binding
	generationDone                        <-chan struct{}
	plan                                  Plan
	conversationID, modelID, instructions string
	responseID                            string
	messages                              []any // immutable; ends with the assistant awaiting tool results
	calls                                 []ToolCall
}

func (c *RoundContinuation) accepts(b *Binding, parent context.Context, r Request) bool {
	if c.binding != b || c.generationDone != parent.Done() || c.modelID != r.Model.ID ||
		c.conversationID != r.ConversationID || len(c.calls) != len(r.ToolResults) {
		return false
	}
	pending := make(map[string]bool, len(c.calls))
	for _, call := range c.calls {
		pending[call.ID] = true
	}
	for _, result := range r.ToolResults {
		if !pending[result.CallID] {
			return false
		}
		delete(pending, result.CallID)
	}
	return true
}

// History is the prior transcript; Prompt/Images are the initial user turn.
// A continuation uses the sealed transcript instead of these input fields.
type Request struct {
	ConversationID, PreviousServer string
	PreviousResponseID             string
	Model                          Model
	Effort                         Effort
	Instructions, Prompt           string
	Images                         []Image
	History                        []Turn
	Tools                          []ToolSpec         `json:"-"`
	Continuation                   *RoundContinuation `json:"-"`
	ToolResults                    []ToolResult       `json:"-"`
}

type ServerChange struct {
	ConversationID, PreviousServer, CurrentServer string
	CredentialRevision                            uint64
	Messages, Images                              int
	// A confirmation from an earlier binding cannot be replayed on a rebind,
	// even if the caller reused the same numeric revision.
	lifetime context.Context
}

func (b *Binding) RequiredChange(r Request) *ServerChange {
	if r.Continuation != nil || len(r.History) == 0 || r.PreviousServer == b.server.Identifier() {
		return nil
	}
	c := &ServerChange{ConversationID: r.ConversationID, PreviousServer: r.PreviousServer, CurrentServer: b.server.Identifier(),
		CredentialRevision: b.revision, Messages: len(r.History), lifetime: b.life}
	for _, t := range r.History {
		c.Images += len(t.Images)
	}
	return c
}

func content(t Turn, route Protocol) any {
	if len(t.Images) == 0 {
		return t.Text
	}
	parts := make([]any, 0, 1+len(t.Images))
	if t.Text != "" {
		parts = append(parts, map[string]any{"type": "text", "text": t.Text})
	}
	for _, img := range t.Images {
		data := base64.StdEncoding.EncodeToString(img.Data)
		if route == Messages {
			parts = append(parts, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.MIME, "data": data}})
		} else {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + img.MIME + ";base64," + data}})
		}
	}
	return parts
}

func roundMessages(r Request, route Protocol) []any {
	if r.Continuation == nil {
		var turns []any
		if route == ChatCompletions && r.Instructions != "" {
			turns = append(turns, map[string]string{"role": "system", "content": r.Instructions})
		}
		add := func(t Turn) { turns = append(turns, map[string]any{"role": t.Role, "content": content(t, route)}) }
		for _, t := range r.History {
			add(t)
		}
		add(Turn{"user", r.Prompt, r.Images})
		return turns
	}
	turns := slices.Clone(r.Continuation.messages)
	var blocks []any
	for _, v := range r.ToolResults {
		if route == Messages {
			blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": v.CallID, "content": v.Content, "is_error": v.IsError})
		} else {
			turns = append(turns, map[string]string{"role": "tool", "tool_call_id": v.CallID, "content": v.Content})
		}
	}
	if route == Messages {
		turns = append(turns, map[string]any{"role": "user", "content": blocks})
	}
	return turns
}

func payload(r Request, p Plan) ([]byte, []any) {
	body := map[string]any{"model": r.Model.ID, "stream": true}
	if p.Protocol == Messages {
		body["max_tokens"] = p.MaxTokens
		if r.Instructions != "" {
			body["system"] = r.Instructions
		}
		switch p.Style {
		case "adaptive":
			body["thinking"] = map[string]string{"type": "adaptive"}
			body["output_config"] = map[string]string{"effort": p.Wire}
		case "budget":
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": p.Budget}
		}
	} else {
		body["stream_options"] = map[string]bool{"include_usage": true}
		if p.Wire != "" {
			body["reasoning_effort"] = p.Wire
		}
	}
	turns := roundMessages(r, p.Protocol)
	body["messages"] = turns
	if len(r.Tools) > 0 {
		tools := make([]any, 0, len(r.Tools))
		for _, spec := range r.Tools {
			if p.Protocol == Messages {
				tools = append(tools, map[string]any{"name": spec.Name, "description": spec.Description, "input_schema": spec.Parameters})
			} else {
				tools = append(tools, map[string]any{"type": "function", "function": spec})
			}
		}
		body["tools"] = tools
	}
	raw, _ := json.Marshal(body) // tool schemas and internal wire JSON are validated before encoding
	return raw, turns
}

type Attempt struct {
	Plan                   Plan
	Failure                *Failure
	SkippedEvent           bool
	StartedAt, CompletedAt time.Time
	Duration               time.Duration
	HasDuration            bool
	TTFT                   time.Duration
	HasTTFT                bool
}

func (a *Attempt) finishTiming(end time.Time, s *stream) {
	a.CompletedAt = end
	if d := end.Sub(a.StartedAt); d >= 0 {
		a.Duration, a.HasDuration = d, true
		if s.hasFirstToken {
			if f := s.firstTokenAt.Sub(a.StartedAt); f >= 0 && f <= d {
				a.TTFT, a.HasTTFT = f, true
			}
		}
	}
}

type Result struct {
	Snapshot
	ResponseID       string
	State            string // completed, stopped, interrupted or failed
	Failure          *Failure
	Attempts         []Attempt
	Calls            []ToolCall         `json:"-"`
	StopForTools     bool               `json:"-"`
	ToolsRejected    bool               `json:"-"`
	NextContinuation *RoundContinuation `json:"-"`
}

func (b *Binding) attempt(ctx context.Context, relay LocalRelay, retryBudget *ports.RetryBudget, barrier *ports.PublishBarrier, raw []byte, a *Attempt, s *stream) {
	path := "chat/completions"
	if a.Plan.Protocol == Messages {
		path = "messages"
	} else if a.Plan.Protocol == Responses {
		path = "responses"
	}
	b.attemptPath(ctx, path, relay, retryBudget, barrier, raw, a, s)
}

func (b *Binding) attemptPath(ctx context.Context, path string, relay LocalRelay, retryBudget *ports.RetryBudget, barrier *ports.PublishBarrier, raw []byte, a *Attempt, s *stream) {
	q := a.Plan
	var (
		req       *http.Request
		resp      *http.Response
		closeBody func()
		f         *Failure
	)
	if relay != nil {
		req, f = b.newRelayRequest(ctx, path, raw)
		if f != nil {
			s.failure = f
			return
		}
		a.StartedAt = b.now()
		resp, closeBody, f = b.roundTripRelay(relay, req, retryBudget, barrier)
	} else {
		req, f = b.newRequest(ctx, path, raw)
		if f != nil {
			s.failure = f
			return
		}
		a.StartedAt = b.now()
		resp, closeBody, f = b.roundTrip(req)
	}
	if f != nil {
		a.finishTiming(b.now(), s)
		s.failure = f
		return
	}
	defer closeBody()
	if f := b.cancelled(ctx); f != nil {
		a.finishTiming(b.now(), s)
		s.failure = f
		return
	}
	code := resp.StatusCode
	if code < 200 || code >= 300 {
		a.finishTiming(b.now(), s)
		s.failure = httpFailure(code)
		switch {
		case q.Protocol == Messages && code == 401:
			s.rejection.kind = "probe"
		case q.Protocol == Messages && (code == 404 || code == 405 || code == 501):
			s.rejection.kind = "endpoint"
		case q.Protocol == Responses && (code == 404 || code == 405 || code == 501):
			s.rejection.kind = "responsesEndpoint"
		case (code == 400 || code == 422) && resp.ContentLength <= errorLimit:
			raw, err := io.ReadAll(io.LimitReader(resp.Body, errorLimit))
			// A full budget cannot distinguish EOF from a lying length.
			// Do not probe another byte or classify a truncated prefix.
			if err == nil && len(raw) < errorLimit {
				s.rejection = classify(q, raw)
			}
		}
		return
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "text/event-stream" {
		a.finishTiming(b.now(), s)
		s.failure = &Failure{"invalidEventStream", code}
		return
	}
	err = scanSSE(resp.Body, func(data []byte) bool {
		return b.cancelled(ctx) != nil || s.frame(q, data)
	}, func() { s.skipped = true })
	a.finishTiming(b.now(), s)
	if err != nil || !s.done && s.failure == nil {
		s.failure = &Failure{"streamInterrupted", code}
	}
}

func (b *Binding) record(id string, generation uint64, q Plan, r rejection) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.generation == generation && b.life.Err() == nil {
		p := b.profiles[id]
		p.record(q, r)
		b.profiles[id] = p
	}
}

func terminal(r Result, f *Failure) Result {
	r.Failure = f
	switch {
	case f == nil:
		r.State = "completed"
	case f.Kind == "userStop":
		r.State = "stopped"
	case f.Kind == "connectionChanged" || f.Kind == "externalCancellation" || f.Kind == "streamInterrupted":
		r.State = "interrupted"
	default:
		r.State = "failed"
	}
	return r
}

// Send calls publish synchronously with cumulative immutable snapshots. Its
// return is the sole terminal event. A nil observer uses the very same stream
// and retry barrier (e.g. for one-shot title generation). Use the generation's
// cancellable parent for every round. Only StopForTools authorizes Calls;
// ToolsRejected delegates a first-round quick fallback to the caller.
func (b *Binding) Send(parent context.Context, r Request, confirmation *ServerChange, publish func(Snapshot)) Result {
	return b.send(parent, r, confirmation, publish, nil)
}

func (b *Binding) SendDelta(parent context.Context, r Request, confirmation *ServerChange, publishDelta func(DeltaChunk)) Result {
	return b.send(parent, r, confirmation, nil, publishDelta)
}

func (b *Binding) send(parent context.Context, r Request, confirmation *ServerChange, publish func(Snapshot), publishDelta func(DeltaChunk)) Result {
	ctx, end := b.operation(parent)
	defer end()
	var res Result
	c := r.Continuation
	if f := b.cancelled(ctx); f != nil {
		return terminal(res, f)
	}
	if c != nil {
		if !c.accepts(b, parent, r) {
			return terminal(res, &Failure{"invalidRequest", 0})
		}
		r.Instructions, r.Effort = c.instructions, c.plan.Requested
		r.History = nil // No caller-supplied turn can extend the confirmed transcript.
	} else if len(r.ToolResults) != 0 {
		return terminal(res, &Failure{"invalidRequest", 0})
	}
	for _, spec := range r.Tools {
		if strings.TrimSpace(spec.Name) == "" || !jsonObject(spec.Parameters) {
			return terminal(res, &Failure{"invalidRequest", 0})
		}
	}
	if confirmation != nil && (confirmation.lifetime != b.life || confirmation.CredentialRevision != b.revision ||
		confirmation.CurrentServer != b.server.Identifier() || confirmation.ConversationID != r.ConversationID) {
		return terminal(res, &Failure{"confirmationRequired", 0})
	}
	if c := b.RequiredChange(r); c != nil && (c.ConversationID == "" || confirmation == nil ||
		c.PreviousServer != confirmation.PreviousServer || c.Messages > confirmation.Messages || c.Images > confirmation.Images) {
		return terminal(res, &Failure{"confirmationRequired", 0})
	}
	if r.Effort == "" {
		r.Effort = Automatic
	}
	if strings.TrimSpace(r.Model.ID) == "" || r.Effort != Automatic && r.Effort != Off && !slices.Contains(levels[:5], string(r.Effort)) {
		return terminal(res, &Failure{"invalidRequest", 0})
	}
	for _, t := range r.History {
		if t.Role != "user" && t.Role != "assistant" || t.Role == "assistant" && len(t.Images) != 0 {
			return terminal(res, &Failure{"invalidRequest", 0})
		}
	}
	p, generation := b.profileFor(r.Model.ID)
	respOpts := b.currentResponsesOptions()
	route := protocol(r.Model)
	if route == Messages && p.endpointUnsupported {
		route = ChatCompletions
	} else if route == ChatCompletions && respOpts.Enabled && !p.responsesUnsupported && IsResponsesEligibleModel(r.Model) {
		route = Responses
	}
	relay := b.activeRelay()
	maxRounds := maximumAttempts
	var (
		retryBudget *ports.RetryBudget
		barrier     *ports.PublishBarrier
	)
	if relay != nil {
		// Single retry sovereignty: close outer multi-round fallback loop and
		// delegate a single request-wide RetryBudget(4) + PublishBarrier to Relay Edge.
		maxRounds = 1
		retryBudget = ports.NewRetryBudget(ports.DefaultMaxTotalAttempts)
		barrier = ports.NewPublishBarrier(retryBudget)
	} else if route == Responses {
		retryBudget = ports.NewRetryBudget(ports.DefaultMaxTotalAttempts)
		barrier = ports.NewPublishBarrier(retryBudget)
	}
	var original401 *Failure
	tried := make(map[Plan]bool)
	for n := 1; n <= maxRounds; n++ {
		var q Plan
		if c != nil {
			q = c.plan
		} else {
			q = planFor(r.Model, r.Effort, route, p, n == maximumAttempts)
		}
		q.Tools = len(r.Tools) != 0
		if c == nil && q.Tools && p.toolsUnsupported[q.toolKey()] {
			if original401 != nil {
				return terminal(res, original401)
			}
			res.ToolsRejected = true
			return terminal(res, &Failure{"toolsUnsupported", 0})
		}
		if tried[q] {
			break
		}
		if f := b.cancelled(ctx); f != nil {
			return terminal(res, f)
		}
		tried[q] = true
		s := stream{now: b.now, publish: publish, publishDelta: publishDelta, barrier: barrier}
		var turns []any
		var roundAttempts []Attempt
		if q.Protocol == Responses {
			_, turns = responsesPayload(r, q, false)
			roundAttempts = b.attemptResponses(ctx, relay, r, q, retryBudget, barrier, respOpts, &s)
		} else {
			a := Attempt{Plan: q}
			var raw []byte
			raw, turns = payload(r, q)
			b.attempt(ctx, relay, retryBudget, barrier, raw, &a, &s)
			a.Failure, a.SkippedEvent = s.failure, s.skipped
			roundAttempts = []Attempt{a}
		}
		if f := b.cancelled(ctx); f != nil {
			s.failure, s.rejection = f, rejection{}
			if len(roundAttempts) > 0 {
				roundAttempts[len(roundAttempts)-1].Failure = f
			}
		}
		if s.failure == nil && (s.hasTool || s.toolStop) {
			if q.Protocol == Responses {
				calls, callItems, ok := s.responsesToolBatch(r.Tools)
				if !ok {
					s.failure = &Failure{"invalidToolBatch", 200}
				} else {
					next := &RoundContinuation{
						binding:        b,
						generationDone: parent.Done(),
						plan:           q,
						conversationID: r.ConversationID,
						modelID:        r.Model.ID,
						instructions:   r.Instructions,
						responseID:     s.responseID,
						calls:          slices.Clone(calls),
						messages:       append(slices.Clone(turns), callItems...),
					}
					res.Calls, res.StopForTools, res.NextContinuation = calls, true, next
				}
			} else {
				calls, assistant, ok := s.toolBatch(q, r.Tools)
				if !ok {
					s.failure = &Failure{"invalidToolBatch", 200}
				} else {
					next := &RoundContinuation{binding: b, generationDone: parent.Done(), plan: q, conversationID: r.ConversationID,
						modelID: r.Model.ID, instructions: r.Instructions, calls: slices.Clone(calls), messages: append(turns, assistant)}
					res.Calls, res.StopForTools, res.NextContinuation = calls, true, next
				}
			}
			if s.failure != nil && len(roundAttempts) > 0 {
				roundAttempts[len(roundAttempts)-1].Failure = s.failure
			}
		}
		res.Snapshot = s.snapshot()
		res.ResponseID = s.responseID
		res.Attempts = append(res.Attempts, roundAttempts...)
		if s.failure == nil {
			if original401 != nil {
				b.record(r.Model.ID, generation, q, rejection{kind: "endpoint"})
			}
			return terminal(res, nil)
		}
		res.Failure = s.failure
		if c != nil || s.published || (barrier != nil && barrier.Published()) || b.cancelled(ctx) != nil {
			return terminal(res, s.failure)
		}
		if retryBudget != nil && retryBudget.Remaining() <= 0 {
			return terminal(res, s.failure)
		}
		rej := s.rejection
		if rej.kind == "tools" {
			// A failed 401 endpoint probe does not establish a usable route.
			// In-stream provider errors are not HTTP capability rejections.
			if original401 != nil {
				return terminal(res, original401)
			}
			if s.failure.Status != 400 && s.failure.Status != 422 {
				return terminal(res, s.failure)
			}
			b.record(r.Model.ID, generation, q, rej)
			res.ToolsRejected = true
			return terminal(res, s.failure)
		}
		if s.skipped || rej.kind == "" || n == maximumAttempts {
			break
		}
		switch rej.kind {
		case "probe":
			original401 = s.failure
			route = ChatCompletions
		case "endpoint":
			route = ChatCompletions
		case "responsesEndpoint":
			route = ChatCompletions
		}
		if rej.kind != "probe" {
			p.record(q, rej)
			b.record(r.Model.ID, generation, q, rej)
		}
	}
	if original401 != nil {
		return terminal(res, original401)
	}
	return terminal(res, res.Failure)
}
