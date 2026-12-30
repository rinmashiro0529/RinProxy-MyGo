package input

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"crypto/rand"
	"errors"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

var ErrHandle = errors.New("invalid_secret_handle")
var ErrInput = ports.ErrNativeInputUnavailable

type Dialog func(context.Context, uintptr, string) ([]byte, bool, error)

type purpose uint8

const (
	purposeManagement purpose = iota
	purposeSearch
	purposeAdminSecret
)

// Each registry is dedicated to one purpose; handles never cross buckets.
// Only the most recent prompt is eligible, and expiry actively clears its bytes.
type Registry struct {
	mu          sync.Mutex
	dialog      Dialog
	now         func() time.Time
	ttl         time.Duration
	id, target  string
	owner       uintptr
	promptOwner uintptr
	gen         uint64
	raw         []byte
	deadline    time.Time
	timer       *time.Timer
	prompting   bool
	purpose     purpose
}

func New(d Dialog, now func() time.Time, ttl time.Duration) *Registry {
	return &Registry{dialog: d, now: now, ttl: ttl, purpose: purposeManagement}
}
func NewSearch(d Dialog, now func() time.Time, ttl time.Duration) *Registry {
	return &Registry{dialog: d, now: now, ttl: ttl, purpose: purposeSearch}
}
func NewAdminSecret(d Dialog, now func() time.Time, ttl time.Duration) *Registry {
	return &Registry{dialog: d, now: now, ttl: ttl, purpose: purposeAdminSecret}
}

func (r *Registry) drop() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	clear(r.raw)
	r.raw = nil
	r.id = ""
	r.owner = 0
	r.target = ""
}

// InvalidateOwner immediately revokes any unconsumed secret handle (and cancels
// any in-flight prompt) bound to owner, zeroing underlying secret bytes.
func (r *Registry) InvalidateOwner(owner uintptr) {
	if r == nil || owner == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == owner || r.promptOwner == owner {
		r.gen++
		r.drop()
	}
}

// Reset immediately revokes any unconsumed secret handle and zeroes secret bytes.
func (r *Registry) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.drop()
}

func (r *Registry) Prompt(ctx context.Context, owner uintptr, target string) (ports.SecretInputResult, error) {
	var out ports.SecretInputResult
	if owner == 0 || target == "" {
		return out, ErrHandle
	}
	r.mu.Lock()
	if r.prompting {
		r.mu.Unlock()
		return out, ErrInput
	}
	r.prompting = true
	r.promptOwner = owner
	r.drop()
	gen := r.gen
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.prompting = false
		r.promptOwner = 0
		r.mu.Unlock()
	}()
	raw, c, e := r.dialog(ctx, owner, target)
	defer clear(raw)
	if e != nil {
		return out, ErrInput
	}
	if c || ctx.Err() != nil {
		return ports.SecretInputResult{Cancelled: true}, nil
	}
	trimmed := bytes.TrimSpace(raw)
	switch r.purpose {
	case purposeAdminSecret:
		if len(raw) < 1 || len(raw) > 4096 || !utf8.Valid(raw) || bytes.IndexFunc(raw, unicode.IsControl) >= 0 {
			return out, ErrInput
		}
		trimmed = raw
	case purposeSearch:
		if len(trimmed) == 0 || len(trimmed) > 4096 || !utf8.Valid(trimmed) || bytes.IndexFunc(trimmed, unicode.IsControl) >= 0 {
			return out, ErrInput
		}
	default:
		if _, e = domain.NewManagementKey(string(raw)); e != nil {
			return out, e
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen != gen {
		return ports.SecretInputResult{Cancelled: true}, nil
	}
	id := rand.Text()
	r.id = id
	r.owner = owner
	r.target = target
	r.raw = bytes.Clone(trimmed)
	r.deadline = r.now().Add(r.ttl)
	r.timer = time.AfterFunc(r.ttl, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.id == id {
			r.drop()
		}
	})
	return ports.SecretInputResult{HandleID: id, Hint: "••••"}, nil
}

func (r *Registry) Consume(owner uintptr, target, id string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id == "" || id != r.id {
		return nil, ErrHandle
	}
	heldOwner, heldTarget, deadline := r.owner, r.target, r.deadline
	defer r.drop()
	if owner != heldOwner || target != heldTarget || !r.now().Before(deadline) {
		return nil, ErrHandle
	}
	if r.purpose == purposeAdminSecret {
		// The caller owns the copy; drop wipes the registry buffer on return.
		return bytes.Clone(r.raw), nil
	}
	b := r.raw
	r.raw = nil
	return b, nil
}
