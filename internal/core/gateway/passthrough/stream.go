package passthrough

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/ports"
)

const (
	// StatusInterrupted marks a stream that failed after downstream response
	// publication had already begun. Replaying or retrying such streams is forbidden.
	StatusInterrupted = "INTERRUPTED"

	streamCopyBufSize = 32 * 1024
)

var (
	// ErrStreamInterrupted indicates a mid-stream failure after PublishBarrier was tripped.
	ErrStreamInterrupted = errors.New("INTERRUPTED: downstream stream interrupted after publish")
	// ErrNilResponseWriter indicates WriteDownstreamResponse received a nil http.ResponseWriter.
	ErrNilResponseWriter = errors.New("nil_response_writer")
)

// StreamInterruptedError records a post-publish stream interruption with byte count and cause.
type StreamInterruptedError struct {
	Status    string
	BytesRead int64
	Cause     error
}

func (e *StreamInterruptedError) Error() string {
	if e == nil {
		return ErrStreamInterrupted.Error()
	}
	if e.Cause == nil {
		return fmt.Sprintf("%s: stream terminated after %d bytes", e.Status, e.BytesRead)
	}
	return fmt.Sprintf("%s: stream terminated after %d bytes: %v", e.Status, e.BytesRead, e.Cause)
}

func (e *StreamInterruptedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func (e *StreamInterruptedError) Is(target error) bool {
	return target == ErrStreamInterrupted
}

// IsInterrupted reports whether err represents a post-publish stream interruption.
func IsInterrupted(err error) bool {
	return errors.Is(err, ErrStreamInterrupted)
}

func wrapInterrupted(err error, bytesRead int64) error {
	var existing *StreamInterruptedError
	if errors.As(err, &existing) {
		return existing
	}
	return &StreamInterruptedError{
		Status:    StatusInterrupted,
		BytesRead: bytesRead,
		Cause:     err,
	}
}

type barrierStream struct {
	body       io.ReadCloser
	barrier    *ports.PublishBarrier
	onFinish   func(bytesRead int64, streamErr error)
	bytesRead  atomic.Int64
	eofReached atomic.Bool
	finishOnce sync.Once
	closeOnce  sync.Once
	closeErr   error
}

// WrapResponseStream wraps an upstream response body with a linearized PublishBarrier.
// Before returning the first payload bytes downstream, barrier.MarkPublished() is
// invoked (atomically exhausting any linked RetryBudget). Any read error after
// barrier.Published() becomes true is reported as StatusInterrupted (ErrStreamInterrupted).
// onFinish is invoked at most once when the stream reaches EOF, errors, or closes.
func WrapResponseStream(body io.ReadCloser, barrier *ports.PublishBarrier, onFinish func(bytesRead int64, streamErr error)) io.ReadCloser {
	return &barrierStream{
		body:     body,
		barrier:  barrier,
		onFinish: onFinish,
	}
}

func (s *barrierStream) finish(err error) {
	s.finishOnce.Do(func() {
		if s.onFinish != nil {
			s.onFinish(s.bytesRead.Load(), err)
		}
	})
}

func (s *barrierStream) Read(p []byte) (int, error) {
	if s.body == nil {
		s.eofReached.Store(true)
		s.finish(nil)
		return 0, io.EOF
	}
	n, err := s.body.Read(p)
	if n > 0 {
		// Linearization point: mark published before exposing the first byte to caller.
		if s.barrier != nil {
			s.barrier.MarkPublished()
		}
		s.bytesRead.Add(int64(n))
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			s.eofReached.Store(true)
			s.finish(nil)
			return n, io.EOF
		}
		if s.barrier != nil && s.barrier.Published() {
			interrupted := wrapInterrupted(err, s.bytesRead.Load())
			s.finish(interrupted)
			return n, interrupted
		}
		s.finish(err)
		return n, err
	}
	return n, nil
}

func (s *barrierStream) Close() error {
	s.closeOnce.Do(func() {
		if s.body != nil {
			s.closeErr = s.body.Close()
		}
		if !s.eofReached.Load() {
			if s.barrier != nil && s.barrier.Published() {
				cause := s.closeErr
				if cause == nil {
					cause = io.ErrUnexpectedEOF
				}
				s.finish(wrapInterrupted(cause, s.bytesRead.Load()))
			} else {
				s.finish(s.closeErr)
			}
		}
	})
	return s.closeErr
}

var hopByHopHeaders = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailers":            {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

func copyDownstreamHeaders(dst, src http.Header) {
	if dst == nil || src == nil {
		return
	}
	connTokens := make(map[string]struct{})
	for _, v := range src.Values("Connection") {
		for _, token := range strings.Split(v, ",") {
			if trimmed := strings.ToLower(strings.TrimSpace(token)); trimmed != "" {
				connTokens[trimmed] = struct{}{}
			}
		}
	}
	for k, vals := range src {
		lower := strings.ToLower(k)
		if _, skip := hopByHopHeaders[lower]; skip {
			continue
		}
		if _, skip := connTokens[lower]; skip {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

// WriteDownstreamResponse linearizes downstream response publication by calling
// barrier.MarkPublished() strictly BEFORE copying any response header, writing
// statusCode, or streaming the first body byte. Once published, any subsequent
// upstream read failure or downstream write failure is returned as ErrStreamInterrupted
// (StatusInterrupted) and must never trigger a retry or replay.
func WriteDownstreamResponse(
	w http.ResponseWriter,
	statusCode int,
	headers http.Header,
	body io.ReadCloser,
	barrier *ports.PublishBarrier,
) (int64, error) {
	if w == nil {
		return 0, ErrNilResponseWriter
	}
	if statusCode <= 0 {
		statusCode = http.StatusOK
	}

	// Hard linearization point: strictly before writing the first header or byte.
	if barrier != nil {
		barrier.MarkPublished()
	}

	copyDownstreamHeaders(w.Header(), headers)
	w.WriteHeader(statusCode)

	flusher, canFlush := w.(http.Flusher)
	if body == nil {
		if canFlush {
			flusher.Flush()
		}
		return 0, nil
	}
	defer body.Close()

	buf := make([]byte, streamCopyBufSize)
	var written int64
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			wn, writeErr := w.Write(buf[:n])
			written += int64(wn)
			if canFlush {
				flusher.Flush()
			}
			if writeErr != nil {
				return written, wrapInterrupted(writeErr, written)
			}
			if wn != n {
				return written, wrapInterrupted(io.ErrShortWrite, written)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return written, nil
			}
			return written, wrapInterrupted(readErr, written)
		}
	}
}
