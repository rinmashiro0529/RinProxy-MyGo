package cooldown

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"strconv"
	"strings"
	"sync"
)

const (
	DefaultLoopThreshold = 5
	defaultMaxLoopScopes = 4096
)

var ErrLoopDetected = errors.New("loop_detected")

type scopeStreak struct {
	lastToolHash string
	toolStreak   int
	lastErrSig   string
	errStreak    int
}

// LoopBreaker detects runaway agent tool-call loops and repeated identical error
// streaks (>= 5 consecutive occurrences) scoped to a conversation or virtual key.
type LoopBreaker struct {
	mu        sync.Mutex
	threshold int
	maxScopes int
	order     []string
	scopes    map[string]*scopeStreak
}

func NewLoopBreaker(threshold int) *LoopBreaker {
	if threshold <= 0 {
		threshold = DefaultLoopThreshold
	}
	return &LoopBreaker{
		threshold: threshold,
		maxScopes: defaultMaxLoopScopes,
		scopes:    make(map[string]*scopeStreak),
	}
}

func ScopeKey(virtualKeyID, sessionID string) string {
	if sessionID == "" {
		return virtualKeyID
	}
	return virtualKeyID + "\x00" + sessionID
}

// HashToolCall computes a canonical SHA-256 digest over toolName and RFC 8785
// canonicalized JSON arguments so whitespace/key-order permutations match identically.
func HashToolCall(toolName string, rawArgs []byte) string {
	trimmed := bytes.TrimSpace(rawArgs)
	if len(trimmed) > 0 {
		val := jsontext.Value(append([]byte(nil), trimmed...))
		if val.Canonicalize() == nil {
			trimmed = []byte(val)
		}
	}
	h := sha256.New()
	h.Write([]byte("tool:"))
	h.Write([]byte(strings.TrimSpace(toolName)))
	h.Write([]byte{0})
	h.Write(trimmed)
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)
}

// HashErrorSignature computes a stable SHA-256 signature for an execution error tuple.
func HashErrorSignature(statusCode int, code, message string) string {
	h := sha256.New()
	h.Write([]byte("err:"))
	h.Write([]byte(strconv.Itoa(statusCode)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(code)))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(message)))
	sum := h.Sum(nil)
	return hex.EncodeToString(sum)
}

func (b *LoopBreaker) getOrCreateLocked(scopeKey string) *scopeStreak {
	if st, ok := b.scopes[scopeKey]; ok {
		return st
	}
	if len(b.scopes) >= b.maxScopes && len(b.order) > 0 {
		oldest := b.order[0]
		b.order = b.order[1:]
		delete(b.scopes, oldest)
	}
	st := &scopeStreak{}
	b.scopes[scopeKey] = st
	b.order = append(b.order, scopeKey)
	return st
}

// RecordToolCall records an incoming/outgoing tool call digest and trips with
// ErrLoopDetected (HTTP 429 loop_detected) on the 5th+ consecutive match.
func (b *LoopBreaker) RecordToolCall(scopeKey, toolCallHash string) (int, error) {
	if scopeKey == "" || toolCallHash == "" {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	st := b.getOrCreateLocked(scopeKey)
	if st.lastToolHash == toolCallHash {
		st.toolStreak++
	} else {
		st.lastToolHash = toolCallHash
		st.toolStreak = 1
	}
	if st.toolStreak >= b.threshold {
		return st.toolStreak, ErrLoopDetected
	}
	return st.toolStreak, nil
}

// RecordError records an execution/upstream error signature and trips with
// ErrLoopDetected (HTTP 429 loop_detected) on the 5th+ consecutive match.
func (b *LoopBreaker) RecordError(scopeKey, errSignature string) (int, error) {
	if scopeKey == "" || errSignature == "" {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	st := b.getOrCreateLocked(scopeKey)
	if st.lastErrSig == errSignature {
		st.errStreak++
	} else {
		st.lastErrSig = errSignature
		st.errStreak = 1
	}
	if st.errStreak >= b.threshold {
		return st.errStreak, ErrLoopDetected
	}
	return st.errStreak, nil
}

// ResetErrors clears consecutive error streak upon a clean non-error turn.
func (b *LoopBreaker) ResetErrors(scopeKey string) {
	if scopeKey == "" {
		return
	}
	b.mu.Lock()
	if st, ok := b.scopes[scopeKey]; ok {
		st.lastErrSig = ""
		st.errStreak = 0
	}
	b.mu.Unlock()
}

// Reset clears both tool-call and error streaks for scopeKey.
func (b *LoopBreaker) Reset(scopeKey string) {
	if scopeKey == "" {
		return
	}
	b.mu.Lock()
	delete(b.scopes, scopeKey)
	b.mu.Unlock()
}
