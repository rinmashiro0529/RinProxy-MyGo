package passthrough

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/ports"
)

func TestRewriteModelSpanZeroCopyAndVerbatimPrefixSuffix(t *testing.T) {
	prefix := "{\n  \"extra_nested\": {\"arr\": [1, 2, {\"unicode\": \"你好\\n世界\", \"float\": 1.0000}]},\n  \"model\" :   "
	origModel := `"gpt-4o-mini"`
	suffix := " ,\n  \"messages\": [{\"role\": \"user\", \"content\": \"keep exact whitespace   \"}],\n  \"unknown_ext\": {\"flag\": true}\n}"
	raw := []byte(prefix + origModel + suffix)

	start := int64(len(prefix))
	end := start + int64(len(origModel))

	target := "gpt-4.1-2025-04-14"
	r, n, err := RewriteModelSpan(raw, start, end, target)
	if err != nil {
		t.Fatalf("RewriteModelSpan failed: %v", err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if int64(len(got)) != n {
		t.Fatalf("length mismatch: reported=%d actual=%d", n, len(got))
	}

	quoted := strconv.Quote(target)
	if sha256.Sum256(got[:start]) != sha256.Sum256(raw[:start]) {
		t.Fatalf("prefix bytes diverged from original")
	}
	if string(got[start:start+int64(len(quoted))]) != quoted {
		t.Fatalf("rewritten model mismatch: got=%q want=%q", string(got[start:start+int64(len(quoted))]), quoted)
	}
	if sha256.Sum256(got[start+int64(len(quoted)):]) != sha256.Sum256(raw[end:]) {
		t.Fatalf("suffix bytes diverged from original")
	}

	// ReaderAt variant must produce byte-for-byte identical output.
	ra, rn, err := RewriteModelSpanReaderAt(bytes.NewReader(raw), int64(len(raw)), start, end, target)
	if err != nil {
		t.Fatalf("RewriteModelSpanReaderAt failed: %v", err)
	}
	gotRA, err := io.ReadAll(ra)
	if err != nil {
		t.Fatalf("ReadAll(ReaderAt) failed: %v", err)
	}
	if rn != n || !bytes.Equal(gotRA, got) {
		t.Fatalf("ReaderAt output mismatch: len=%d vs %d", rn, n)
	}
}

func TestRewriteModelSpanNoOpWhenEqualOrEmpty(t *testing.T) {
	raw := []byte(`{"model":"claude-sonnet-4-6","max_tokens":100}`)
	start := int64(strings.Index(string(raw), `"claude-sonnet-4-6"`))
	end := start + int64(len(`"claude-sonnet-4-6"`))

	for _, target := range []string{"", "claude-sonnet-4-6"} {
		r, n, err := RewriteModelSpan(raw, start, end, target)
		if err != nil {
			t.Fatalf("target=%q unexpected error: %v", target, err)
		}
		got, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("ReadAll failed: %v", err)
		}
		if n != int64(len(raw)) || !bytes.Equal(got, raw) {
			t.Fatalf("target=%q altered bytes", target)
		}
	}

	if _, _, err := RewriteModelSpan(raw, -1, end, "other"); !errors.Is(err, ErrInvalidModelSpan) {
		t.Fatalf("expected ErrInvalidModelSpan for negative start, got %v", err)
	}
	if _, _, err := RewriteModelSpan(raw, start, int64(len(raw)+1), "other"); !errors.Is(err, ErrInvalidModelSpan) {
		t.Fatalf("expected ErrInvalidModelSpan for out-of-range end, got %v", err)
	}
}

type failingReader struct {
	chunks [][]byte
	idx    int
	err    error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.idx < len(f.chunks) {
		n := copy(p, f.chunks[f.idx])
		f.idx++
		return n, nil
	}
	return 0, f.err
}

func (f *failingReader) Close() error { return nil }

type barrierAssertingWriter struct {
	*httptest.ResponseRecorder
	t       *testing.T
	barrier *ports.PublishBarrier
	budget  *ports.RetryBudget
	checked bool
}

func (w *barrierAssertingWriter) assertPublished(stage string) {
	if !w.barrier.Published() {
		w.t.Errorf("%s called before PublishBarrier was marked published", stage)
	}
	if w.budget.Remaining() != 0 {
		w.t.Errorf("%s saw RetryBudget.Remaining()=%d, want 0", stage, w.budget.Remaining())
	}
	w.checked = true
}

func (w *barrierAssertingWriter) Header() http.Header {
	w.assertPublished("Header")
	return w.ResponseRecorder.Header()
}

func (w *barrierAssertingWriter) WriteHeader(statusCode int) {
	w.assertPublished("WriteHeader")
	w.ResponseRecorder.WriteHeader(statusCode)
}

func (w *barrierAssertingWriter) Write(p []byte) (int, error) {
	w.assertPublished("Write")
	return w.ResponseRecorder.Write(p)
}

func TestWriteDownstreamResponseMarksBarrierBeforeFirstHeaderAndReportsInterrupted(t *testing.T) {
	budget := ports.NewRetryBudget(4)
	if _, ok := budget.TryAcquireAttempt(); !ok {
		t.Fatalf("first attempt should succeed")
	}
	barrier := ports.NewPublishBarrier(budget)

	rec := &barrierAssertingWriter{
		ResponseRecorder: httptest.NewRecorder(),
		t:                t,
		barrier:          barrier,
		budget:           budget,
	}

	upstreamErr := errors.New("upstream TCP RST")
	body := &failingReader{
		chunks: [][]byte{[]byte("data: {\"delta\":\"hello\"}\n\n")},
		err:    upstreamErr,
	}
	headers := http.Header{
		"Content-Type": {"text/event-stream"},
		"Connection":   {"keep-alive"},
		"X-Trace-Id":   {"trace-123"},
	}

	written, err := WriteDownstreamResponse(rec, http.StatusOK, headers, body, barrier)
	if !rec.checked {
		t.Fatalf("response writer assertions were never triggered")
	}
	if written == 0 {
		t.Fatalf("expected non-zero written bytes before interruption")
	}
	if !IsInterrupted(err) || !strings.Contains(err.Error(), StatusInterrupted) {
		t.Fatalf("expected INTERRUPTED error, got %v", err)
	}
	if !errors.Is(err, upstreamErr) {
		t.Fatalf("expected wrapped upstream cause, got %v", err)
	}
	if !barrier.Published() {
		t.Fatalf("barrier must remain published")
	}
	if budget.Remaining() != 0 {
		t.Fatalf("RetryBudget must remain exhausted, got %d", budget.Remaining())
	}
	if _, ok := budget.TryAcquireAttempt(); ok {
		t.Fatalf("TryAcquireAttempt must refuse retries after publish")
	}
	if rec.ResponseRecorder.Header().Get("Connection") != "" {
		t.Fatalf("hop-by-hop Connection header should not be copied downstream")
	}
	if rec.ResponseRecorder.Header().Get("X-Trace-Id") != "trace-123" {
		t.Fatalf("expected X-Trace-Id preserved")
	}
}

func TestWrapResponseStreamLinearizationAndOnFinish(t *testing.T) {
	budget := ports.NewRetryBudget(4)
	barrier := ports.NewPublishBarrier(budget)

	var finishedBytes int64
	var finishedErr error
	finishCalls := 0

	upstreamErr := errors.New("eof reset")
	wrapped := WrapResponseStream(
		&failingReader{chunks: [][]byte{[]byte("chunk1")}, err: upstreamErr},
		barrier,
		func(bytesRead int64, streamErr error) {
			finishCalls++
			finishedBytes = bytesRead
			finishedErr = streamErr
		},
	)

	buf := make([]byte, 32)
	n, err := wrapped.Read(buf)
	if err != nil || string(buf[:n]) != "chunk1" {
		t.Fatalf("first read = (%q, %v), want (chunk1, nil)", string(buf[:n]), err)
	}
	if !barrier.Published() || budget.Remaining() != 0 {
		t.Fatalf("expected barrier published and budget exhausted after first chunk")
	}

	_, err = wrapped.Read(buf)
	if !IsInterrupted(err) {
		t.Fatalf("second read expected INTERRUPTED error, got %v", err)
	}
	_ = wrapped.Close()

	if finishCalls != 1 {
		t.Fatalf("onFinish called %d times, want 1", finishCalls)
	}
	if finishedBytes != int64(len("chunk1")) {
		t.Fatalf("finishedBytes=%d, want %d", finishedBytes, len("chunk1"))
	}
	if !IsInterrupted(finishedErr) {
		t.Fatalf("finishedErr=%v, want INTERRUPTED", finishedErr)
	}
}
