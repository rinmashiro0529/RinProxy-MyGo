package chat

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/storage"
)

type manualTicker struct {
	mu    sync.Mutex
	chans []chan time.Time
}

func (m *manualTicker) factory(time.Duration) (<-chan time.Time, func()) {
	ch := make(chan time.Time, 8)
	m.mu.Lock()
	m.chans = append(m.chans, ch)
	m.mu.Unlock()
	return ch, func() {}
}

func (m *manualTicker) tick() {
	m.mu.Lock()
	list := append([]chan time.Time(nil), m.chans...)
	m.mu.Unlock()
	now := time.Now()
	for _, ch := range list {
		select {
		case ch <- now:
		default:
		}
	}
}

func TestT14SlowSubscriberZeroBackpressureMultiNodeWatermarksAndLinearAlloc(t *testing.T) {
	// 1. Slow subscriber cap=256 overflow -> immediate resyncRequired & <5ms fast subscriber latency.
	hub := NewDeltaHub()
	streamKey := FormatChatStreamKey("conv-t14", "gen-t14")
	slowSub := hub.Subscribe(streamKey)
	defer slowSub.Close()
	fastSub := hub.Subscribe(streamKey)
	defer fastSub.Close()

	buf := newActiveStreamBuffer(activeStreamMeta{
		TopologyEpoch:      "1",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "7",
		CredentialRevision: "3",
		ConversationID:     "conv-t14",
		MessageID:          "msg-t14",
		OperationID:        "gen-t14",
		InitialVersion:     1,
	})

	const totalFrames = DeltaSubscriberCap + 64 // 320 frames > 256 cap
	fastReceived := make([]ChatDeltaFrame, 0, totalFrames)
	fastStarted := make(chan struct{})
	fastDone := make(chan time.Duration, 1)
	go func() {
		close(fastStarted)
		var maxReadWait time.Duration
		last := time.Now()
		for len(fastReceived) < totalFrames {
			f, ok := <-fastSub.Frames()
			if !ok {
				break
			}
			now := time.Now()
			if d := now.Sub(last); d > maxReadWait {
				maxReadWait = d
			}
			last = now
			fastReceived = append(fastReceived, f)
		}
		fastDone <- maxReadWait
	}()
	<-fastStarted

	var maxPublishLatency time.Duration
	for i := 1; i <= totalFrames; i++ {
		buf.AppendChunk(DeltaChunk{TextDelta: "x"})
		frame := buf.FlushDelta()
		if frame == nil {
			t.Fatalf("missing frame at %d", i)
		}
		start := time.Now()
		hub.Publish(*frame)
		if elapsed := time.Since(start); elapsed > maxPublishLatency {
			maxPublishLatency = elapsed
		}
		// Keep fastSub scheduled like a real 16ms consumer under heavy -race CPU load,
		// while slowSub remains 100% un-drained so frame 257 overflows slowSub non-blockingly.
		for len(fastSub.Frames()) > DeltaSubscriberCap/2 {
			runtime.Gosched()
		}
		if i == DeltaSubscriberCap && slowSub.ResyncRequired() {
			t.Fatal("slow subscriber tripped before cap=256 was exceeded")
		}
		if i == DeltaSubscriberCap+1 {
			if !slowSub.Disconnected() || !slowSub.ResyncRequired() {
				t.Fatal("slow subscriber did not immediately transition to disconnected/resyncRequired on frame 257")
			}
		}
	}

	if maxPublishLatency >= 5*time.Millisecond {
		t.Fatalf("producer experienced backpressure >= 5ms: %v", maxPublishLatency)
	}
	select {
	case rf := <-slowSub.ResyncSignal():
		if rf.Kind != "resyncRequired" || !rf.ResyncRequired || rf.Watermark.StreamKey != streamKey {
			t.Fatalf("unexpected resync signal frame: %+v", rf)
		}
	default:
		t.Fatal("missing immediate resyncRequired signal on slow subscriber")
	}

	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("fast subscriber timed out")
	}
	if len(fastReceived) != totalFrames || fastSub.ResyncRequired() || fastSub.Disconnected() {
		t.Fatalf("fast subscriber disturbed: got %d/%d frames, resync=%v", len(fastReceived), totalFrames, fastSub.ResyncRequired())
	}
	if fastReceived[totalFrames-1].Watermark.Seq != fmt.Sprintf("%d", totalFrames) {
		t.Fatalf("unexpected terminal seq %s", fastReceived[totalFrames-1].Watermark.Seq)
	}

	// 2. Multi-node >2^53 BigInt decimal watermark isolation (out-of-order, duplicate, gap, epoch jump).
	tracker := NewStreamWatermarkTracker()
	const bigBase uint64 = (1 << 53) + 41 // exceeds IEEE-754 float64 exact integer precision
	bigSnap := LiveStreamSnapshot{
		Watermark: StreamWatermarkEnvelope{
			TopologyEpoch:      "1",
			NodeID:             "local",
			StreamKey:          streamKey,
			NodeEpoch:          "9007199254740993",
			CredentialRevision: "1",
			Seq:                fmt.Sprintf("%d", bigBase),
		},
		SnapshotHighWaterSeq: fmt.Sprintf("%d", bigBase),
	}
	if !tracker.ApplyAuthoritativeResync(bigSnap) {
		t.Fatal("failed to seed >2^53 baseline")
	}
	// Quota stream seq=99999999999999999 on the SAME node must NOT overwrite chat stream watermark.
	if dec := tracker.ApplyReplaceableSnapshot(StreamWatermarkEnvelope{
		TopologyEpoch:      "1",
		NodeID:             "local",
		StreamKey:          "quota",
		NodeEpoch:          "9007199254740993",
		CredentialRevision: "1",
		Seq:                "99999999999999999",
	}); dec != WatermarkAccept {
		t.Fatalf("quota snapshot rejected: %v", dec)
	}
	// Duplicate / stale delta (<= bigBase) is dropped.
	if dec := tracker.ApplyStrictDelta(StreamWatermarkEnvelope{
		TopologyEpoch:      "1",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "9007199254740993",
		CredentialRevision: "1",
		Seq:                fmt.Sprintf("%d", bigBase),
	}); dec != WatermarkDropDuplicateOrStale {
		t.Fatalf("expected duplicate drop, got %v", dec)
	}
	// Exact next seq (bigBase + 1) is accepted.
	if dec := tracker.ApplyStrictDelta(StreamWatermarkEnvelope{
		TopologyEpoch:      "1",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "9007199254740993",
		CredentialRevision: "1",
		Seq:                fmt.Sprintf("%d", bigBase+1),
	}); dec != WatermarkAccept {
		t.Fatalf("expected strict delta accept at >2^53+1, got %v", dec)
	}
	// Remote node epoch transition must NOT disturb local node stream.
	_ = tracker.ApplyReplaceableSnapshot(StreamWatermarkEnvelope{
		TopologyEpoch:      "1",
		NodeID:             "remote-tokyo",
		StreamKey:          "quota",
		NodeEpoch:          "100",
		CredentialRevision: "1",
		Seq:                "5",
	})
	_ = tracker.ApplyReplaceableSnapshot(StreamWatermarkEnvelope{
		TopologyEpoch:      "2",
		NodeID:             "remote-tokyo",
		StreamKey:          "quota",
		NodeEpoch:          "202",
		CredentialRevision: "2",
		Seq:                "1",
	})
	if dec := tracker.ApplyStrictDelta(StreamWatermarkEnvelope{
		TopologyEpoch:      "2",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "9007199254740993",
		CredentialRevision: "1",
		Seq:                fmt.Sprintf("%d", bigBase+2),
	}); dec != WatermarkAccept {
		t.Fatalf("remote node epoch transition disturbed local stream: %v", dec)
	}
	// Gap (bigBase + 5 instead of bigBase + 3) triggers resyncRequired and rejects stale snapshots < bigBase+5.
	if dec := tracker.ApplyStrictDelta(StreamWatermarkEnvelope{
		TopologyEpoch:      "2",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "9007199254740993",
		CredentialRevision: "1",
		Seq:                fmt.Sprintf("%d", bigBase+5),
	}); dec != WatermarkGapResyncRequired {
		t.Fatalf("expected gap resyncRequired, got %v", dec)
	}
	staleSnap := bigSnap
	staleSnap.SnapshotHighWaterSeq = fmt.Sprintf("%d", bigBase+4)
	staleSnap.Watermark.Seq = staleSnap.SnapshotHighWaterSeq
	if tracker.ApplyAuthoritativeResync(staleSnap) {
		t.Fatal("stale snapshot below gapToSeq was wrongly accepted")
	}
	freshSnap := bigSnap
	freshSnap.SnapshotHighWaterSeq = fmt.Sprintf("%d", bigBase+5)
	freshSnap.Watermark.Seq = freshSnap.SnapshotHighWaterSeq
	if !tracker.ApplyAuthoritativeResync(freshSnap) {
		t.Fatal("authoritative snapshot >= gapToSeq rejected")
	}
	if dec := tracker.ApplyStrictDelta(StreamWatermarkEnvelope{
		TopologyEpoch:      "2",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "9007199254740993",
		CredentialRevision: "1",
		Seq:                fmt.Sprintf("%d", bigBase+6),
	}); dec != WatermarkAccept {
		t.Fatalf("expected seamless continuation at snapshotHighWaterSeq+1, got %v", dec)
	}

	// 3. Linear O(N) memory allocation proof (eliminating O(N^2) per-token full transcript copies).
	measureAlloc := func(tokens int) uint64 {
		b := newActiveStreamBuffer(activeStreamMeta{
			TopologyEpoch:      "1",
			NodeID:             "local",
			StreamKey:          "chat:alloc:1",
			NodeEpoch:          "1",
			CredentialRevision: "1",
			ConversationID:     "alloc",
			MessageID:          "m1",
			OperationID:        "g1",
			InitialVersion:     1,
		})
		h := NewDeltaHub()
		sub := h.Subscribe("chat:alloc:1")
		defer sub.Close()
		doneDrain := make(chan struct{})
		go func() {
			defer close(doneDrain)
			for range sub.Frames() {
			}
		}()

		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < tokens; i++ {
			b.AppendChunk(DeltaChunk{TextDelta: "token123"})
			if (i+1)%32 == 0 {
				if f := b.FlushDelta(); f != nil {
					h.Publish(*f)
				}
			}
		}
		if f := b.FlushDelta(); f != nil {
			h.Publish(*f)
		}
		runtime.ReadMemStats(&after)
		sub.Close()
		<-doneDrain
		return after.TotalAlloc - before.TotalAlloc
	}
	alloc1k := measureAlloc(1000)
	alloc4k := measureAlloc(4000)
	// O(N^2) would scale ~16x for 4x tokens; O(N) scales ~4x. Allow <= 6.5x margin for GC/builder doubling.
	if alloc1k > 0 && float64(alloc4k)/float64(alloc1k) > 6.5 {
		t.Fatalf("non-linear memory growth detected: 1k=%d bytes, 4k=%d bytes (ratio %.2fx)",
			alloc1k, alloc4k, float64(alloc4k)/float64(alloc1k))
	}
}

func TestAuthoritativeInMemoryGetLiveSnapshotNeverReadsStaleSQLite(t *testing.T) {
	store, err := storage.Open(t.Context(), t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	pr, pw := io.Pipe()
	reqEntered := make(chan struct{})
	eng := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			return response(200, `{"data":[{"id":"gpt-4o"}]}`), nil
		}
		close(reqEntered)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       pr,
		}, nil
	}))

	checkpointTicks := make(chan time.Time) // NEVER ticked during active stream: SQLite stays empty!
	deltaTicks := &manualTicker{}
	o := NewOrchestrator(store, nil, eng, nil, nil, func(time.Duration) (<-chan time.Time, func()) {
		return checkpointTicks, func() {}
	})
	o.SetDeltaTicker(deltaTicks.factory)
	defer o.Close()

	srv, _ := domain.NewCPAServer("https://node.invalid")
	key, _ := domain.NewCPAClientAPIKey("synthetic-live-snap-key")
	life, cancelLife := context.WithCancel(context.Background())
	defer cancelLife()
	o.adopt(connection.InferenceCredentials{Server: srv, Epoch: "5", CredentialRevision: "1", Lifetime: life})
	if err := o.bind(key); err != nil {
		t.Fatal(err)
	}
	o.models = []Model{{ID: "gpt-4o"}}
	o.selected = o.models[0]
	o.effort = Automatic

	ver, err := store.Create(t.Context(), storage.Conversation{ID: "c1", Title: "live", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	sub := o.SubscribeDelta("")
	defer sub.Close()

	dec, err := o.Start(t.Context(), "send", Command{
		Scope: Scope{ConversationID: "c1", Version: fmt.Sprintf("%d", ver)},
		Text:  "stream test",
	})
	if err != nil {
		t.Fatal(err)
	}
	streamKey := FormatChatStreamKey("c1", dec.OperationID)

	select {
	case <-reqEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("inference did not start")
	}

	_, _ = io.WriteString(pw, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"alpha \"}}]}\n\n")
	_, _ = io.WriteString(pw, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"beta\"}}]}\n\n")

	// Confirm SQLite disk row is still 2s-stale (empty DisplayText because checkpointTicks never fired).
	_, diskMsgs, err := store.Read(t.Context(), "c1")
	if err != nil || len(diskMsgs) != 2 || diskMsgs[1].DisplayText != "" {
		t.Fatalf("expected uncheckpointed empty SQLite text, got %+v (err=%v)", diskMsgs, err)
	}

	// GetLiveSnapshot MUST atomically read the in-memory active generation buffer, NOT stale SQLite!
	deadline := time.Now().Add(2 * time.Second)
	var liveSnap LiveStreamSnapshot
	for time.Now().Before(deadline) {
		liveSnap, err = o.GetLiveSnapshot(t.Context(), streamKey)
		if err == nil && liveSnap.Text == "alpha beta" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil || liveSnap.Source != "memory" || !liveSnap.Active || liveSnap.Text != "alpha beta" || liveSnap.SnapshotHighWaterSeq == "0" {
		t.Fatalf("expected authoritative memory snapshot 'alpha beta', got %+v (err=%v)", liveSnap, err)
	}

	// Finish stream and verify post-retirement GetLiveSnapshot transitions cleanly to SQLite with terminal watermark.
	_, _ = io.WriteString(pw, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\" gamma\"},\"finish_reason\":\"stop\"}]}\n\n")
	_, _ = io.WriteString(pw, "data: [DONE]\n\n")
	_ = pw.Close()

	var retiredSnap LiveStreamSnapshot
	for time.Now().Before(time.Now().Add(2 * time.Second)) {
		retiredSnap, err = o.GetLiveSnapshot(t.Context(), streamKey)
		if err == nil && retiredSnap.Source == "sqlite" && !retiredSnap.Active {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil || retiredSnap.Source != "sqlite" || retiredSnap.Active || retiredSnap.State != "completed" || retiredSnap.Text != "alpha beta gamma" {
		t.Fatalf("unexpected post-retirement snapshot: %+v (err=%v)", retiredSnap, err)
	}
}

// Minimal RFC 6455 test server upgrade helper for real loopback WebSocket dual-track verification.
func acceptTestWS(w http.ResponseWriter, r *http.Request) (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("hijack unsupported")
	}
	secKey := r.Header.Get("Sec-WebSocket-Key")
	sum := sha1.Sum([]byte(secKey + wsAcceptGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])

	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
	_ = rw.Flush()
	return conn, rw, nil
}

func readServerWSFrame(r io.Reader) ([]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	masked := (h[1] & 0x80) != 0
	n := int(h[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint64(ext[:]))
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return payload, nil
}

func writeServerWSText(w *bufio.ReadWriter, text string) error {
	raw := []byte(text)
	var hdr []byte
	hdr = append(hdr, 0x81)
	if len(raw) <= 125 {
		hdr = append(hdr, byte(len(raw)))
	} else {
		hdr = append(hdr, 126, byte(len(raw)>>8), byte(len(raw)))
	}
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	return w.Flush()
}

func TestResponsesDualTrackKeepAliveWSAndStrictAntiDoubleChargeFallback(t *testing.T) {
	// Subtest 1: Reusable keep-alive WebSocket across turns carrying previous_response_id.
	t.Run("keepalive_ws_reuse_with_previous_response_id", func(t *testing.T) {
		var wsUpgrades atomic.Int32
		var sseCalls atomic.Int32
		var receivedPayloads []map[string]any
		var payloadMu sync.Mutex

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				wsUpgrades.Add(1)
				conn, rw, err := acceptTestWS(w, r)
				if err != nil {
					return
				}
				defer conn.Close()
				for turn := 1; turn <= 2; turn++ {
					msg, err := readServerWSFrame(rw)
					if err != nil {
						return
					}
					var decoded map[string]any
					_ = json.Unmarshal(msg, &decoded)
					payloadMu.Lock()
					receivedPayloads = append(receivedPayloads, decoded)
					payloadMu.Unlock()

					respID := fmt.Sprintf("resp_ws_%d", turn)
					_ = writeServerWSText(rw, fmt.Sprintf(`{"type":"response.created","response":{"id":%q,"model":"gpt-5"}}`, respID))
					_ = writeServerWSText(rw, `{"type":"response.reasoning_summary_text.delta","delta":"think "}`)
					_ = writeServerWSText(rw, fmt.Sprintf(`{"type":"response.output_text.delta","delta":"turn-%d"}`, turn))
					_ = writeServerWSText(rw, fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`, respID))
				}
				return
			}
			sseCalls.Add(1)
			w.WriteHeader(500)
		}))
		defer ts.Close()

		eng := NewEngine(http.DefaultTransport)
		eng.SetResponsesOptions(ResponsesOptions{Enabled: true, PreferWebSocket: true})
		b := binding(t, eng, ts.URL, 1)
		defer b.Close()

		res1 := b.Send(t.Context(), Request{
			ConversationID: "c-ws",
			Model:          Model{ID: "gpt-5"},
			Effort:         High,
			Prompt:         "hello",
		}, nil, nil)
		if res1.State != "completed" || res1.ResponseID != "resp_ws_1" || res1.Text != "turn-1" || res1.Reasoning != "think " {
			t.Fatalf("turn 1 failed: %+v", res1)
		}

		res2 := b.Send(t.Context(), Request{
			ConversationID:     "c-ws",
			PreviousResponseID: res1.ResponseID,
			Model:              Model{ID: "gpt-5"},
			Effort:             High,
			Prompt:             "follow up",
		}, nil, nil)
		if res2.State != "completed" || res2.ResponseID != "resp_ws_2" || res2.Text != "turn-2" {
			t.Fatalf("turn 2 failed: %+v", res2)
		}
		if wsUpgrades.Load() != 1 || sseCalls.Load() != 0 {
			t.Fatalf("expected 1 reused keep-alive WS connection and 0 SSE calls, got ws=%d sse=%d", wsUpgrades.Load(), sseCalls.Load())
		}
		payloadMu.Lock()
		defer payloadMu.Unlock()
		if len(receivedPayloads) != 2 || receivedPayloads[1]["previous_response_id"] != "resp_ws_1" {
			t.Fatalf("missing previous_response_id on turn 2: %+v", receivedPayloads)
		}
	})

	// Subtest 2: Pre-submission WS handshake failure safely falls back to HTTP SSE /v1/responses within same RetryBudget.
	t.Run("handshake_failure_falls_back_to_http_sse", func(t *testing.T) {
		var wsCalls, sseCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				wsCalls.Add(1)
				w.WriteHeader(http.StatusBadGateway) // fails BEFORE 101 handshake / before request payload submission!
				return
			}
			sseCalls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_sse_fallback\",\"model\":\"o3-mini\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"sse-ok\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_sse_fallback\",\"usage\":{\"input_tokens\":4,\"output_tokens\":2,\"total_tokens\":6}}}\n\n")
		}))
		defer ts.Close()

		eng := NewEngine(http.DefaultTransport)
		eng.SetResponsesOptions(ResponsesOptions{Enabled: true, PreferWebSocket: true})
		b := binding(t, eng, ts.URL, 1)
		defer b.Close()

		res := b.Send(t.Context(), Request{
			ConversationID: "c-fallback",
			Model:          Model{ID: "o3-mini"},
			Prompt:         "fallback check",
		}, nil, nil)
		if res.State != "completed" || res.Text != "sse-ok" || wsCalls.Load() != 1 || sseCalls.Load() != 1 || len(res.Attempts) != 2 {
			t.Fatalf("expected clean WS handshake -> SSE fallback: state=%s text=%q ws=%d sse=%d attempts=%d",
				res.State, res.Text, wsCalls.Load(), sseCalls.Load(), len(res.Attempts))
		}
	})

	// Subtest 3: Strict Anti-Double-Charge — WS drops AFTER request payload transmitted (even with published==false) MUST NEVER fallback!
	t.Run("post_submit_ws_drop_never_resends_or_falls_back", func(t *testing.T) {
		var wsCalls, sseCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
				wsCalls.Add(1)
				conn, rw, err := acceptTestWS(w, r)
				if err != nil {
					return
				}
				// Read the submitted request frame, then abruptly drop TCP connection before any response token!
				_, _ = readServerWSFrame(rw)
				_ = conn.Close()
				return
			}
			sseCalls.Add(1)
			w.WriteHeader(200)
		}))
		defer ts.Close()

		eng := NewEngine(http.DefaultTransport)
		eng.SetResponsesOptions(ResponsesOptions{Enabled: true, PreferWebSocket: true})
		b := binding(t, eng, ts.URL, 1)
		defer b.Close()

		res := b.Send(t.Context(), Request{
			ConversationID: "c-nodoublecharge",
			Model:          Model{ID: "codex-mini"},
			Prompt:         "billable prompt",
		}, nil, nil)
		if res.State == "completed" {
			t.Fatal("expected interrupted/failed result after mid-flight WS drop")
		}
		if wsCalls.Load() != 1 || sseCalls.Load() != 0 {
			t.Fatalf("ANTI-DOUBLE-CHARGE VIOLATION: expected ws=1 sse=0 after request payload was transmitted, got ws=%d sse=%d",
				wsCalls.Load(), sseCalls.Load())
		}
	})
}

func TestConcurrentSiblingConversationArenaCancelIsolation(t *testing.T) {
	store, err := storage.Open(t.Context(), t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	lane0Entered := make(chan struct{})
	lane1Entered := make(chan struct{})
	bothConcurrent := make(chan struct{})
	go func() {
		<-lane0Entered
		<-lane1Entered
		close(bothConcurrent)
	}()

	lane0PR, lane0PW := io.Pipe()
	lane1PR, lane1PW := io.Pipe()

	eng := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch body["model"] {
		case "model-lane-0":
			close(lane0Entered)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: lane0PR}, nil
		case "model-lane-1":
			close(lane1Entered)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: lane1PR}, nil
		default:
			return response(404, `{}`), nil
		}
	}))

	o := NewOrchestrator(store, nil, eng, nil, nil, func(time.Duration) (<-chan time.Time, func()) {
		return make(chan time.Time), func() {}
	})
	defer o.Close()

	o.SetNodeBindingResolver(func(_ context.Context, nodeID string) (ResolvedNodeBinding, error) {
		srv, _ := domain.NewCPAServer("https://" + nodeID + ".invalid")
		key, _ := domain.NewCPAClientAPIKey("synthetic-arena-key-" + nodeID)
		b, bindErr := eng.NewDetachedBinding(srv, key, 1)
		if bindErr != nil {
			return ResolvedNodeBinding{}, bindErr
		}
		return ResolvedNodeBinding{
			NodeID:             nodeID,
			TopologyEpoch:      "1",
			NodeEpoch:          "epoch-" + nodeID,
			CredentialRevision: 1,
			ServerIdentifier:   srv.Identifier(),
			Binding:            b,
			OwnedBinding:       true,
		}, nil
	})

	arenaRes, err := o.StartArena(t.Context(), StartArenaRequest{
		Title:  "Cross-Node Arena",
		Prompt: "Compare implementations",
		Lanes: [2]ArenaLaneSpec{
			{NodeID: "node-alpha", ModelID: "model-lane-0", Effort: "low"},
			{NodeID: "node-beta", ModelID: "model-lane-1", Effort: "high"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if arenaRes.ArenaGroupID == "" ||
		arenaRes.Lanes[0].ConversationID == arenaRes.Lanes[1].ConversationID ||
		arenaRes.Lanes[0].StreamKey == arenaRes.Lanes[1].StreamKey {
		t.Fatalf("expected 2 distinct sibling conversations sharing arenaGroupId: %+v", arenaRes)
	}

	// Prove both sibling conversations are genuinely streaming concurrently.
	select {
	case <-bothConcurrent:
	case <-time.After(2 * time.Second):
		t.Fatal("arena lanes did not launch concurrently")
	}

	// Verify arena_group_id is persisted in chat.db v5 on both sibling conversations.
	for i := 0; i < 2; i++ {
		_, _, dagNodes, dagErr := store.ReadDAG(t.Context(), arenaRes.Lanes[i].ConversationID)
		if dagErr != nil || len(dagNodes) != 2 || dagNodes[0].ArenaGroupID != arenaRes.ArenaGroupID || dagNodes[1].ArenaGroupID != arenaRes.ArenaGroupID {
			t.Fatalf("lane %d missing persisted v5 arena_group_id: %+v (err=%v)", i, dagNodes, dagErr)
		}
	}

	_, _ = io.WriteString(lane0PW, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lane0-partial\"}}]}\n\n")
	_, _ = io.WriteString(lane1PW, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lane1-part1 \"}}]}\n\n")

	// Cancel lane 0 ONLY; lane 1 MUST NOT be cancelled or disturbed!
	o.Stop(arenaRes.Lanes[0].Epoch, arenaRes.Lanes[0].OperationID)
	_ = lane0PW.Close()

	_, _ = io.WriteString(lane1PW, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"lane1-complete\"},\"finish_reason\":\"stop\"}]}\n\n")
	_, _ = io.WriteString(lane1PW, "data: [DONE]\n\n")
	_ = lane1PW.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s0, e0 := o.GetLiveSnapshot(t.Context(), arenaRes.Lanes[0].StreamKey)
		s1, e1 := o.GetLiveSnapshot(t.Context(), arenaRes.Lanes[1].StreamKey)
		if e0 == nil && e1 == nil && !s0.Active && !s1.Active {
			if s0.State != "stopped" {
				t.Fatalf("expected lane 0 state=stopped, got %+v", s0)
			}
			if s1.State != "completed" || s1.Text != "lane1-part1 lane1-complete" {
				t.Fatalf("cancelling lane 0 disturbed lane 1: %+v", s1)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for arena lanes to settle")
}

func TestDeltaHubHasSubscribersAndCoalescerFallbackNotifySuppression(t *testing.T) {
	var nilHub *DeltaHub
	if nilHub.HasSubscribers("chat:c1:g1") {
		t.Fatal("nil DeltaHub must report HasSubscribers == false")
	}

	hub := NewDeltaHub()
	streamKey := FormatChatStreamKey("conv-sub", "gen-sub")
	otherKey := FormatChatStreamKey("conv-other", "gen-other")

	if hub.HasSubscribers("") || hub.HasSubscribers("   ") {
		t.Fatal("empty or whitespace streamKey must report HasSubscribers == false")
	}
	if hub.HasSubscribers(streamKey) {
		t.Fatal("expected HasSubscribers == false before Subscribe")
	}

	sub1 := hub.Subscribe(streamKey)
	if !hub.HasSubscribers(streamKey) {
		t.Fatal("expected HasSubscribers == true after Subscribe")
	}
	if !hub.HasSubscribers("  " + streamKey + "  ") {
		t.Fatal("expected HasSubscribers to trim surrounding whitespace")
	}
	if hub.HasSubscribers(otherKey) {
		t.Fatal("subscription to one streamKey must not match an unrelated streamKey")
	}

	sub2 := hub.Subscribe(streamKey)
	sub1.Close()
	if !hub.HasSubscribers(streamKey) {
		t.Fatal("expected HasSubscribers == true while a second subscriber remains active")
	}
	sub2.Close()
	if hub.HasSubscribers(streamKey) {
		t.Fatal("expected HasSubscribers == false after all subscribers closed")
	}

	// Verify deltaCoalescer suppresses fallback onNotify while DeltaHub has an active subscriber,
	// and automatically resumes fallback onNotify once the subscriber closes.
	buf := newActiveStreamBuffer(activeStreamMeta{
		TopologyEpoch:      "1",
		NodeID:             "local",
		StreamKey:          streamKey,
		NodeEpoch:          "1",
		CredentialRevision: "1",
		ConversationID:     "conv-sub",
		MessageID:          "msg-sub",
		OperationID:        "gen-sub",
		InitialVersion:     1,
	})
	ticks := &manualTicker{}
	var notifyCount atomic.Int32
	onDeltaFlush := func() {
		if !hub.HasSubscribers(streamKey) {
			notifyCount.Add(1)
		}
	}
	coalescer := newDeltaCoalescer(buf, hub, ticks.factory, DefaultDeltaInterval, onDeltaFlush)
	defer coalescer.Stop()

	activeSub := hub.Subscribe(streamKey)
	buf.AppendChunk(DeltaChunk{TextDelta: "hello "})
	if !coalescer.FlushNow() {
		t.Fatal("expected FlushNow to emit a delta frame")
	}
	select {
	case frame := <-activeSub.Frames():
		if frame.TextDelta != "hello " || frame.Watermark.StreamKey != streamKey {
			t.Fatalf("unexpected delta frame: %+v", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for delta frame on active subscriber")
	}
	if got := notifyCount.Load(); got != 0 {
		t.Fatalf("expected fallback onNotify to be suppressed while subscribed, got %d calls", got)
	}

	activeSub.Close()
	if hub.HasSubscribers(streamKey) {
		t.Fatal("expected HasSubscribers == false after activeSub.Close()")
	}

	buf.AppendChunk(DeltaChunk{TextDelta: "world"})
	if !coalescer.FlushNow() {
		t.Fatal("expected FlushNow to emit a second delta frame")
	}
	if got := notifyCount.Load(); got != 1 {
		t.Fatalf("expected fallback onNotify to fire once after subscriber closed, got %d calls", got)
	}
}

func TestResolveLaneBindingInheritsBoundRemoteSessionWhenLocalUnbound(t *testing.T) {
	store, err := storage.Open(t.Context(), t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	eng := NewEngine(trip(func(req *http.Request) (*http.Response, error) {
		return response(200, `{"data":[]}`), nil
	}))
	o := NewOrchestrator(store, nil, eng, nil, nil, nil)
	defer o.Close()

	remoteSrv, err := domain.NewCPAServer("https://remote-cpa.example.test")
	if err != nil {
		t.Fatal(err)
	}
	remoteKey, err := domain.NewCPAClientAPIKey("sk-remote-active-session-key")
	if err != nil {
		t.Fatal(err)
	}
	bound, err := eng.Bind(remoteSrv, remoteKey, 3)
	if err != nil {
		t.Fatal(err)
	}

	o.mu.Lock()
	o.credentials = connection.InferenceCredentials{
		Server:             remoteSrv,
		Epoch:              "9",
		CredentialRevision: "3",
		Lifetime:           t.Context(),
	}
	o.revision = 3
	o.b = bound
	o.mu.Unlock()

	// Simulate production nodeResolver when local :18317 and an unrelated remote node have no vault inference key.
	o.SetNodeBindingResolver(func(_ context.Context, nodeID string) (ResolvedNodeBinding, error) {
		return ResolvedNodeBinding{}, ErrKey
	})

	// 1. Default empty nodeId inherits active Orchestrator binding 1:1 with single-model chat.
	rbEmpty, err := o.resolveLaneBinding(t.Context(), "")
	if err != nil {
		t.Fatalf("expected empty nodeId to inherit active primary binding, got err=%v", err)
	}
	if rbEmpty.Binding != bound || rbEmpty.ServerIdentifier != remoteSrv.Identifier() || rbEmpty.OwnedBinding {
		t.Fatalf("unexpected primary binding resolution for empty nodeId: %+v", rbEmpty)
	}

	// 2. Federated default "local" also inherits active primary binding when local :18317 has no separate key.
	rbLocal, err := o.resolveLaneBinding(t.Context(), "local")
	if err != nil {
		t.Fatalf("expected federated 'local' fallback to active primary binding, got err=%v", err)
	}
	if rbLocal.Binding != bound || rbLocal.ServerIdentifier != remoteSrv.Identifier() || rbLocal.OwnedBinding {
		t.Fatalf("unexpected primary binding fallback for 'local': %+v", rbLocal)
	}

	// 3. Explicit foreign remote node without credentials still fails closed with ErrKey.
	if _, err := o.resolveLaneBinding(t.Context(), "remote-other-unbound"); !errors.Is(err, ErrKey) {
		t.Fatalf("expected explicit unbound remote node to fail with ErrKey, got %v", err)
	}
}
