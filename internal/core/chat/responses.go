package chat

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

const (
	Responses       Protocol = "openAIResponses"
	wsAcceptGUID             = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsHandshakeWait          = 15 * time.Second
)

// ResponsesCapableRelay may be implemented by a LocalRelay that natively routes /v1/responses.
type ResponsesCapableRelay interface {
	SupportsResponses() bool
}

// ResponsesWSConn abstracts a keep-alive WebSocket connection to /v1/responses.
type ResponsesWSConn interface {
	WriteText(ctx context.Context, payload []byte) error
	ReadText(ctx context.Context) ([]byte, error)
	Healthy() bool
	Close() error
}

// ResponsesWSDialer establishes a WebSocket connection for /v1/responses.
// Returning a non-nil *Failure means handshake/connect failed BEFORE any
// request payload was submitted (zero unknown upstream execution state).
type ResponsesWSDialer interface {
	DialResponsesWS(ctx context.Context, wsURL string, headers http.Header) (ResponsesWSConn, *Failure)
}

type ResponsesWSDialerFunc func(ctx context.Context, wsURL string, headers http.Header) (ResponsesWSConn, *Failure)

func (f ResponsesWSDialerFunc) DialResponsesWS(ctx context.Context, wsURL string, headers http.Header) (ResponsesWSConn, *Failure) {
	return f(ctx, wsURL, headers)
}

// ResponsesOptions configures /v1/responses dual-track (WS + HTTP SSE) on an Engine or Binding.
type ResponsesOptions struct {
	Enabled         bool
	PreferWebSocket bool
	WSDialer        ResponsesWSDialer
}

// IsResponsesEligibleModel reports whether m belongs to the gpt-5* / o3* / o4* / codex*
// model families eligible for OpenAI /v1/responses on nodes supporting it.
func IsResponsesEligibleModel(m Model) bool {
	if protocol(m) == Messages {
		return false
	}
	id := leaf(m.ID)
	return strings.HasPrefix(id, "gpt-5") ||
		strings.HasPrefix(id, "o3") ||
		strings.HasPrefix(id, "o4") ||
		strings.HasPrefix(id, "codex")
}

func (e *Engine) SetResponsesOptions(opts ResponsesOptions) {
	e.mu.Lock()
	e.responsesOpts = opts
	if e.current != nil {
		e.current.SetResponsesOptions(opts)
	}
	e.mu.Unlock()
}

func (b *Binding) SetResponsesOptions(opts ResponsesOptions) {
	b.wsMu.Lock()
	b.responsesOpts = opts
	b.wsMu.Unlock()
}

func (b *Binding) currentResponsesOptions() ResponsesOptions {
	b.wsMu.Lock()
	opts := b.responsesOpts
	b.wsMu.Unlock()
	if !opts.Enabled {
		if relay := b.activeRelay(); relay != nil {
			if rc, ok := relay.(ResponsesCapableRelay); ok && rc.SupportsResponses() {
				opts.Enabled = true
			}
		}
	}
	return opts
}

func (b *Binding) takeIdleWS(endpoint string) ResponsesWSConn {
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	if b.wsIdle == nil {
		return nil
	}
	conn := b.wsIdle[endpoint]
	delete(b.wsIdle, endpoint)
	return conn
}

func (b *Binding) putIdleWS(endpoint string, conn ResponsesWSConn) {
	if conn == nil || !conn.Healthy() || b.life.Err() != nil {
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	b.wsMu.Lock()
	if b.life.Err() != nil {
		b.wsMu.Unlock()
		_ = conn.Close()
		return
	}
	if b.wsIdle == nil {
		b.wsIdle = make(map[string]ResponsesWSConn)
	}
	old := b.wsIdle[endpoint]
	b.wsIdle[endpoint] = conn
	b.wsMu.Unlock()
	if old != nil && old != conn {
		_ = old.Close()
	}
}

func (b *Binding) closeAllIdleWS() {
	b.wsMu.Lock()
	idle := b.wsIdle
	b.wsIdle = nil
	b.wsMu.Unlock()
	for _, c := range idle {
		if c != nil {
			_ = c.Close()
		}
	}
}

func responsesTurnContent(t Turn) any {
	if len(t.Images) == 0 {
		return t.Text
	}
	textType := "input_text"
	if t.Role == "assistant" {
		textType = "output_text"
	}
	parts := make([]any, 0, 1+len(t.Images))
	if t.Text != "" {
		parts = append(parts, map[string]any{"type": textType, "text": t.Text})
	}
	for _, img := range t.Images {
		data := base64.StdEncoding.EncodeToString(img.Data)
		parts = append(parts, map[string]any{
			"type":      "input_image",
			"image_url": "data:" + img.MIME + ";base64," + data,
		})
	}
	return parts
}

func responsesInputItems(r Request, prevRespID string) []any {
	if r.Continuation != nil {
		if prevRespID != "" {
			items := make([]any, 0, len(r.ToolResults))
			for _, tr := range r.ToolResults {
				items = append(items, map[string]any{
					"type":    "function_call_output",
					"call_id": tr.CallID,
					"output":  tr.Content,
				})
			}
			return items
		}
		items := make([]any, 0, len(r.Continuation.messages)+len(r.ToolResults))
		items = append(items, r.Continuation.messages...)
		for _, tr := range r.ToolResults {
			items = append(items, map[string]any{
				"type":    "function_call_output",
				"call_id": tr.CallID,
				"output":  tr.Content,
			})
		}
		return items
	}
	if prevRespID != "" {
		return []any{
			map[string]any{
				"role":    "user",
				"content": responsesTurnContent(Turn{Role: "user", Text: r.Prompt, Images: r.Images}),
			},
		}
	}
	items := make([]any, 0, len(r.History)+1)
	for _, t := range r.History {
		items = append(items, map[string]any{
			"role":    t.Role,
			"content": responsesTurnContent(t),
		})
	}
	items = append(items, map[string]any{
		"role":    "user",
		"content": responsesTurnContent(Turn{Role: "user", Text: r.Prompt, Images: r.Images}),
	})
	return items
}

func responsesPayload(r Request, q Plan, overWebSocket bool) ([]byte, []any) {
	prevID := strings.TrimSpace(r.PreviousResponseID)
	if r.Continuation != nil && r.Continuation.responseID != "" {
		prevID = r.Continuation.responseID
	}
	items := responsesInputItems(r, prevID)
	body := map[string]any{
		"model": r.Model.ID,
		"input": items,
	}
	if overWebSocket {
		body["type"] = "response.create"
	} else {
		body["stream"] = true
	}
	if r.Instructions != "" {
		body["instructions"] = r.Instructions
	}
	if prevID != "" {
		body["previous_response_id"] = prevID
	}
	if q.Wire != "" {
		body["reasoning"] = map[string]any{"effort": q.Wire}
	}
	if len(r.Tools) > 0 {
		tools := make([]any, 0, len(r.Tools))
		for _, spec := range r.Tools {
			tools = append(tools, map[string]any{
				"type":        "function",
				"name":        spec.Name,
				"description": spec.Description,
				"parameters":  spec.Parameters,
			})
		}
		body["tools"] = tools
	}
	raw, _ := json.Marshal(body)
	return raw, items
}

func (b *Binding) responsesEndpointURL(wsScheme bool) (string, http.Header, *Failure) {
	root := b.server.Identifier()
	withoutScheme := strings.TrimPrefix(strings.TrimPrefix(root, "https://"), "http://")
	if !strings.HasSuffix(withoutScheme, "/v1") {
		root += "/v1"
	}
	target := root + "/responses"
	u, err := url.Parse(target)
	if err != nil || !validBindingURL(u) {
		return "", nil, &Failure{"invalidBinding", 0}
	}
	if wsScheme {
		switch u.Scheme {
		case "https":
			u.Scheme = "wss"
		case "http":
			u.Scheme = "ws"
		default:
			return "", nil, &Failure{"invalidBinding", 0}
		}
	}
	hdr := make(http.Header)
	hdr.Set("Cache-Control", "no-store")
	if err := b.key.SetBearer(hdr); err != nil {
		return "", nil, &Failure{"invalidBinding", 0}
	}
	return u.String(), hdr, nil
}

// attemptResponses executes the /v1/responses dual-track (Keep-Alive WebSocket primary
// with strict pre-submission anti-double-charge fallback to HTTP SSE within retryBudget).
func (b *Binding) attemptResponses(
	ctx context.Context,
	relay LocalRelay,
	r Request,
	q Plan,
	retryBudget *ports.RetryBudget,
	barrier *ports.PublishBarrier,
	opts ResponsesOptions,
	s *stream,
) []Attempt {
	if retryBudget == nil {
		retryBudget = ports.NewRetryBudget(ports.DefaultMaxTotalAttempts)
	}
	if barrier == nil {
		barrier = ports.NewPublishBarrier(retryBudget)
	}
	s.barrier = barrier

	var attempts []Attempt

	if opts.PreferWebSocket {
		wsURL, wsHeaders, urlFail := b.responsesEndpointURL(true)
		if urlFail != nil {
			s.failure = urlFail
			return []Attempt{{Plan: q, Failure: urlFail}}
		}
		dialer := opts.WSDialer
		if dialer == nil {
			dialer = defaultResponsesWSDialer{}
		}

		// Reuse pooled keep-alive WS connection if still healthy before submission.
		conn := b.takeIdleWS(wsURL)
		if conn != nil && !conn.Healthy() {
			_ = conn.Close()
			conn = nil
		}

		wsAttempt := Attempt{Plan: q, StartedAt: b.now()}
		requestTransmitted := false
		var wsFail *Failure

		if conn != nil {
			if _, ok := retryBudget.TryAcquireAttempt(); !ok {
				_ = conn.Close()
				wsFail = &Failure{"retryBudgetExhausted", 0}
			}
		} else {
			if _, ok := retryBudget.TryAcquireAttempt(); !ok {
				wsFail = &Failure{"retryBudgetExhausted", 0}
			} else {
				conn, wsFail = dialer.DialResponsesWS(ctx, wsURL, wsHeaders)
			}
		}

		if wsFail == nil && conn != nil {
			wsPayload, _ := responsesPayload(r, q, true)
			// Mark requestTransmitted BEFORE sending bytes onto the socket: any failure
			// at or after WriteText has unknown upstream execution outcome and MUST NOT
			// auto-fallback or resend (anti-double-charge iron law).
			requestTransmitted = true
			if err := conn.WriteText(ctx, wsPayload); err != nil {
				_ = conn.Close()
				retryBudget.Exhaust()
				if cf := b.cancelled(ctx); cf != nil {
					wsFail = cf
				} else {
					wsFail = &Failure{"streamInterrupted", 101}
				}
			} else {
				for {
					if cf := b.cancelled(ctx); cf != nil {
						wsFail = cf
						break
					}
					frameBytes, readErr := conn.ReadText(ctx)
					if readErr != nil {
						if cf := b.cancelled(ctx); cf != nil {
							wsFail = cf
						} else if !s.done && s.failure == nil {
							wsFail = &Failure{"streamInterrupted", 101}
						}
						break
					}
					if s.responsesFrame(q, frameBytes) {
						break
					}
				}
				if wsFail == nil && s.failure != nil {
					wsFail = s.failure
				}
				if wsFail == nil && s.done {
					b.putIdleWS(wsURL, conn)
					wsAttempt.finishTiming(b.now(), s)
					attempts = append(attempts, wsAttempt)
					return attempts
				}
				_ = conn.Close()
				retryBudget.Exhaust()
			}
		}

		wsAttempt.finishTiming(b.now(), s)
		wsAttempt.Failure = wsFail
		wsAttempt.SkippedEvent = s.skipped
		attempts = append(attempts, wsAttempt)

		// Strict Anti-Double-Charge Gate:
		// Fallback to HTTP SSE /v1/responses is permitted ONLY when:
		// 1) requestTransmitted == false (failure occurred during WS dial/handshake before sending payload),
		// 2) s.published == false && !barrier.Published(),
		// 3) context is not cancelled, and
		// 4) shared retryBudget still has remaining attempts.
		if requestTransmitted || s.published || barrier.Published() || b.cancelled(ctx) != nil || retryBudget.Remaining() <= 0 {
			if s.failure == nil {
				s.failure = wsFail
			}
			return attempts
		}
	}

	// HTTP SSE /v1/responses track (primary or safe pre-submission WS handshake fallback).
	sseAttempt := Attempt{Plan: q}
	ssePayload, _ := responsesPayload(r, q, false)
	if relay == nil {
		if _, ok := retryBudget.TryAcquireAttempt(); !ok {
			s.failure = &Failure{"retryBudgetExhausted", 0}
			sseAttempt.Failure = s.failure
			attempts = append(attempts, sseAttempt)
			return attempts
		}
	}
	s.failure = nil
	s.rejection = rejection{}
	b.attemptPath(ctx, "responses", relay, retryBudget, barrier, ssePayload, &sseAttempt, s)
	sseAttempt.Failure = s.failure
	sseAttempt.SkippedEvent = s.skipped
	attempts = append(attempts, sseAttempt)
	return attempts
}

func (s *stream) responsesFrame(q Plan, data []byte) bool {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 {
		return false
	}
	if bytes.Equal(trimmed, []byte("[DONE]")) {
		s.done = true
		if s.callCount > 0 {
			s.finish("tool_calls", "tool_calls")
		}
		return true
	}
	m := unpack(trimmed)
	if m == nil {
		s.skipped = true
		return false
	}

	before := s.usage
	var answer, first string
	var toolOutput bool
	kind := text(m, "type")
	providerError := kind == "error" || kind == "response.failed" || nonNull(m["error"])

	if respObj := unpack(m["response"]); respObj != nil {
		if id := text(respObj, "id"); id != "" {
			s.responseID = id
		}
		if u := unpack(respObj["usage"]); u != nil {
			s.usage.Input = max(s.usage.Input, tokens(u, "input_tokens"))
			s.usage.Output = max(s.usage.Output, tokens(u, "output_tokens"))
			s.usage.Total = max(s.usage.Total, tokens(u, "total_tokens"))
			s.usage.CacheRead = max(s.usage.CacheRead, tokens(unpack(u["input_tokens_details"]), "cached_tokens"))
			s.usage.Reasoning = max(s.usage.Reasoning, tokens(unpack(u["output_tokens_details"]), "reasoning_tokens"))
		}
		if nonNull(respObj["error"]) {
			providerError = true
		}
	}
	if id := text(m, "response_id"); id != "" && s.responseID == "" {
		s.responseID = id
	}

	switch kind {
	case "response.created", "response.in_progress":
	case "response.output_text.delta":
		answer = text(m, "delta")
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning.delta":
		first = text(m, "delta")
		if first != "" {
			s.hasReasoningContent = true
		}
	case "response.output_item.added":
		item := unpack(m["item"])
		if text(item, "type") == "function_call" {
			idx := s.callCount
			var outIdx int
			if json.Unmarshal(m["output_index"], &outIdx) == nil && outIdx >= 0 && outIdx < maxToolCalls {
				idx = outIdx
			}
			b := s.blocks[idx]
			if b == nil {
				b = s.addBlock(idx, "tool_use")
			}
			if b != nil {
				callID := text(item, "call_id")
				if callID == "" {
					callID = text(item, "id")
				}
				if b.id.Len() == 0 && callID != "" {
					b.id.WriteString(callID)
				}
				name := text(item, "name")
				if b.name.Len() == 0 && name != "" {
					b.name.WriteString(name)
					toolOutput = true
				}
				if args := text(item, "arguments"); args != "" {
					s.addArguments(b, args)
					toolOutput = true
				}
			}
		}
	case "response.function_call_arguments.delta":
		s.hasTool, s.published = true, true
		idx := 0
		if json.Unmarshal(m["output_index"], &idx) != nil || idx < 0 {
			callID := text(m, "call_id")
			idx = s.findOrCreateToolBlockByCallID(callID, text(m, "name"))
		} else if s.blocks[idx] == nil {
			b := s.addBlock(idx, "tool_use")
			if b != nil {
				if cid := text(m, "call_id"); cid != "" {
					b.id.WriteString(cid)
				}
				if nm := text(m, "name"); nm != "" {
					b.name.WriteString(nm)
				}
			}
		}
		if idx >= 0 && s.blocks[idx] != nil {
			frag := text(m, "delta")
			s.addArguments(s.blocks[idx], frag)
			toolOutput = frag != ""
		}
	case "response.output_item.done":
		item := unpack(m["item"])
		if text(item, "type") == "function_call" {
			callID := text(item, "call_id")
			if callID == "" {
				callID = text(item, "id")
			}
			idx := s.findOrCreateToolBlockByCallID(callID, text(item, "name"))
			if idx >= 0 && s.blocks[idx] != nil {
				b := s.blocks[idx]
				if b.args.Len() == 0 {
					if args := text(item, "arguments"); args != "" {
						s.addArguments(b, args)
					}
				}
			}
		}
	case "response.completed":
		if !providerError {
			if s.callCount > 0 {
				s.finish("tool_calls", "tool_calls")
			} else {
				s.finish("stop", "tool_calls")
			}
			s.done = true
		}
	}

	if !providerError && (answer != "" || first != "" || toolOutput) {
		s.markFirstToken()
	}
	if answer != "" || first != "" || s.usage != before {
		s.emitProgress(answer, first, "", s.usage != before)
	}
	if providerError {
		s.failure = &Failure{"providerError", 200}
		if !s.published && !s.skipped && !s.badBatch {
			s.rejection = classify(q, trimmed)
		}
		return true
	}
	return s.done
}

func (s *stream) findOrCreateToolBlockByCallID(callID, name string) int {
	for idx, b := range s.blocks {
		if b != nil && b.kind == "tool_use" && callID != "" && b.id.String() == callID {
			if b.name.Len() == 0 && name != "" {
				b.name.WriteString(name)
			}
			return idx
		}
	}
	idx := len(s.blocks)
	b := s.addBlock(idx, "tool_use")
	if b == nil {
		return -1
	}
	if callID != "" {
		b.id.WriteString(callID)
	}
	if name != "" {
		b.name.WriteString(name)
	}
	return idx
}

func (s *stream) responsesToolBatch(specs []ToolSpec) ([]ToolCall, []any, bool) {
	calls, _, ok := s.toolBatch(Plan{Protocol: ChatCompletions, Tools: true}, specs)
	if !ok {
		return nil, nil, false
	}
	items := make([]any, 0, len(calls))
	for _, c := range calls {
		items = append(items, map[string]any{
			"type":      "function_call",
			"call_id":   c.ID,
			"name":      c.Name,
			"arguments": c.Arguments,
		})
	}
	return calls, items, true
}

// ---------------------------------------------------------------------------
// Standard-library RFC 6455 Client WebSocket Implementation (Zero External Deps)
// ---------------------------------------------------------------------------

type defaultResponsesWSDialer struct{}

func (defaultResponsesWSDialer) DialResponsesWS(ctx context.Context, wsURL string, headers http.Header) (ResponsesWSConn, *Failure) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, &Failure{"invalidBinding", 0}
	}
	httpEquiv := *u
	switch u.Scheme {
	case "wss":
		httpEquiv.Scheme = "https"
	case "ws":
		httpEquiv.Scheme = "http"
	default:
		return nil, &Failure{"invalidBinding", 0}
	}
	if !validBindingURL(&httpEquiv) {
		return nil, &Failure{"invalidBinding", 0}
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if strings.EqualFold(host, "localhost") && !domain.IsLoopbackHost(host) {
		return nil, &Failure{"invalidBinding", 0}
	}

	dialCtx, cancel := context.WithTimeout(ctx, wsHandshakeWait)
	defer cancel()

	var rawConn net.Conn
	dialer := &net.Dialer{Timeout: wsHandshakeWait, KeepAlive: 30 * time.Second}
	if u.Scheme == "wss" {
		rawConn, err = tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(host, port), &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
	} else {
		rawConn, err = dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(host, port))
	}
	if err != nil {
		return nil, &Failure{"network", 0}
	}

	stopAbort := context.AfterFunc(dialCtx, func() { _ = rawConn.Close() })
	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	pathWithQuery := u.RequestURI()
	if pathWithQuery == "" {
		pathWithQuery = "/"
	}
	var reqBuf bytes.Buffer
	reqBuf.WriteString("GET " + pathWithQuery + " HTTP/1.1\r\n")
	reqBuf.WriteString("Host: " + u.Host + "\r\n")
	reqBuf.WriteString("Upgrade: websocket\r\n")
	reqBuf.WriteString("Connection: Upgrade\r\n")
	reqBuf.WriteString("Sec-WebSocket-Version: 13\r\n")
	reqBuf.WriteString("Sec-WebSocket-Key: " + secKey + "\r\n")
	for k, vals := range headers {
		switch strings.ToLower(k) {
		case "host", "upgrade", "connection", "sec-websocket-key", "sec-websocket-version":
			continue
		}
		for _, v := range vals {
			if !strings.ContainsAny(k, "\r\n") && !strings.ContainsAny(v, "\r\n") {
				reqBuf.WriteString(k + ": " + v + "\r\n")
			}
		}
	}
	reqBuf.WriteString("\r\n")

	if _, err := rawConn.Write(reqBuf.Bytes()); err != nil {
		stopAbort()
		_ = rawConn.Close()
		return nil, &Failure{"network", 0}
	}

	br := bufio.NewReaderSize(rawConn, 16*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	stopAbort()
	if err != nil {
		_ = rawConn.Close()
		return nil, &Failure{"network", 0}
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		code := resp.StatusCode
		_ = resp.Body.Close()
		_ = rawConn.Close()
		return nil, httpFailure(code)
	}
	sum := sha1.Sum([]byte(secKey + wsAcceptGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") || resp.Header.Get("Sec-WebSocket-Accept") != wantAccept {
		_ = rawConn.Close()
		return nil, &Failure{"invalidEventStream", resp.StatusCode}
	}

	c := &rfc6455ClientConn{
		conn: rawConn,
		br:   br,
	}
	c.healthy.Store(true)
	return c, nil
}

type rfc6455ClientConn struct {
	conn    net.Conn
	br      *bufio.Reader
	writeMu sync.Mutex
	readMu  sync.Mutex
	healthy atomic.Bool
}

func (c *rfc6455ClientConn) Healthy() bool {
	return c != nil && c.healthy.Load()
}

func (c *rfc6455ClientConn) Close() error {
	if c == nil {
		return nil
	}
	c.healthy.Store(false)
	return c.conn.Close()
}

func (c *rfc6455ClientConn) writeMaskedFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !c.healthy.Load() {
		return errors.New("ws_closed")
	}

	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0f)
	n := len(payload)
	hdrLen := 2
	switch {
	case n <= 125:
		hdr[1] = 0x80 | byte(n)
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hdrLen = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hdrLen = 10
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	copy(hdr[hdrLen:hdrLen+4], mask[:])
	hdrLen += 4

	frame := make([]byte, hdrLen+n)
	copy(frame[:hdrLen], hdr[:hdrLen])
	for i := 0; i < n; i++ {
		frame[hdrLen+i] = payload[i] ^ mask[i&3]
	}
	if _, err := c.conn.Write(frame); err != nil {
		c.healthy.Store(false)
		return err
	}
	return nil
}

func (c *rfc6455ClientConn) WriteText(ctx context.Context, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	return c.writeMaskedFrame(0x1, payload)
}

func (c *rfc6455ClientConn) ReadText(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	var assembled bytes.Buffer
	inMessage := false

	for {
		var b01 [2]byte
		if _, err := io.ReadFull(c.br, b01[:]); err != nil {
			c.healthy.Store(false)
			return nil, err
		}
		fin := (b01[0] & 0x80) != 0
		opcode := b01[0] & 0x0f
		masked := (b01[1] & 0x80) != 0
		length := uint64(b01[1] & 0x7f)

		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				c.healthy.Store(false)
				return nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				c.healthy.Store(false)
				return nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}

		if length > sseLimit || uint64(assembled.Len())+length > sseLimit {
			_ = c.Close()
			return nil, errors.New("ws_frame_too_large")
		}

		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
				c.healthy.Store(false)
				return nil, err
			}
		}

		data := make([]byte, int(length))
		if length > 0 {
			if _, err := io.ReadFull(c.br, data); err != nil {
				c.healthy.Store(false)
				return nil, err
			}
			if masked {
				for i := range data {
					data[i] ^= maskKey[i&3]
				}
			}
		}

		switch opcode {
		case 0x8: // Close
			c.healthy.Store(false)
			_ = c.conn.Close()
			return nil, io.EOF
		case 0x9: // Ping -> reply Pong
			_ = c.writeMaskedFrame(0xA, data)
			continue
		case 0xA: // Pong
			continue
		case 0x1, 0x2: // Text / Binary start
			assembled.Reset()
			assembled.Write(data)
			inMessage = true
			if fin {
				return bytes.Clone(assembled.Bytes()), nil
			}
		case 0x0: // Continuation
			if !inMessage {
				_ = c.Close()
				return nil, errors.New("ws_unexpected_continuation")
			}
			assembled.Write(data)
			if fin {
				return bytes.Clone(assembled.Bytes()), nil
			}
		default:
			_ = c.Close()
			return nil, errors.New("ws_unsupported_opcode")
		}
	}
}
