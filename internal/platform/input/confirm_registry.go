package input

import (
	"context"
	"cpa-quota-mygo/internal/core/ports"
	"crypto/rand"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type ConfirmDialog func(context.Context, uintptr, ports.ConfirmPlan) (bool, error) // true only on explicit acceptance

type ConfirmRegistry struct {
	mu          sync.Mutex
	dialog      ConfirmDialog
	now         func() time.Time
	prompting   bool
	promptOwner uintptr
	gen         uint64
	id, hash    string
	owner       uintptr
	deadline    time.Time
}

func NewConfirm(d ConfirmDialog, now func() time.Time) *ConfirmRegistry {
	return &ConfirmRegistry{dialog: d, now: now}
}

func validConfirmText(s string, allowEmpty bool) bool {
	if s == "" {
		return allowEmpty
	}
	if !allowEmpty && strings.TrimSpace(s) == "" {
		return false
	}
	if len(s) > 2048 || !utf8.ValidString(s) {
		return false
	}
	return strings.IndexFunc(s, func(ch rune) bool {
		return unicode.IsControl(ch) || unicode.Is(unicode.Cf, ch) || ch == '\u2028' || ch == '\u2029'
	}) < 0
}

func validConfirmPlan(p ports.ConfirmPlan) bool {
	for _, s := range []string{p.Action, p.Target, p.Summary, p.RiskLevel} {
		if !validConfirmText(s, false) {
			return false
		}
	}
	for _, s := range []string{p.BlastRadius, p.TargetEpoch, p.PolicyScope} {
		if !validConfirmText(s, true) {
			return false
		}
	}
	if p.LeaseTTLSeconds < 0 || len(p.DiffItems) > 64 {
		return false
	}
	for _, item := range p.DiffItems {
		if !validConfirmText(item.Field, false) || !validConfirmText(item.Before, true) || !validConfirmText(item.After, true) {
			return false
		}
	}
	return true
}

// InvalidateOwner immediately revokes any unconsumed confirmation handle bound to owner.
func (r *ConfirmRegistry) InvalidateOwner(owner uintptr) {
	if r == nil || owner == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == owner || r.promptOwner == owner {
		r.gen++
		r.id = ""
		r.hash = ""
		r.owner = 0
		r.deadline = time.Time{}
	}
}

// Reset immediately revokes any unconsumed confirmation handle.
func (r *ConfirmRegistry) Reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gen++
	r.id = ""
	r.hash = ""
	r.owner = 0
	r.deadline = time.Time{}
}

func (r *ConfirmRegistry) PromptConfirm(ctx context.Context, owner uintptr, p ports.ConfirmPlan) (ports.ConfirmResult, error) {
	var out ports.ConfirmResult
	if owner == 0 || r.dialog == nil || r.now == nil || !validConfirmPlan(p) {
		return out, ErrInput
	}
	r.mu.Lock()
	if r.prompting {
		r.mu.Unlock()
		return out, ErrInput
	}
	r.id = ""
	r.hash = ""
	r.owner = 0
	r.prompting = true
	r.promptOwner = owner
	gen := r.gen
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.prompting = false
		r.promptOwner = 0
		r.mu.Unlock()
	}()
	if ctx.Err() != nil {
		return ports.ConfirmResult{Cancelled: true}, nil
	}
	ok, e := r.dialog(ctx, owner, p)
	if e != nil {
		return out, ErrInput
	}
	if !ok || ctx.Err() != nil {
		return ports.ConfirmResult{Cancelled: true}, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gen != gen {
		return ports.ConfirmResult{Cancelled: true}, nil
	}
	r.owner = owner
	r.hash = p.Hash()
	r.id = rand.Text()
	r.deadline = r.now().Add(2 * time.Minute)
	return ports.ConfirmResult{HandleID: r.id}, nil
}

func (r *ConfirmRegistry) ConsumeConfirm(owner uintptr, planHash, handleID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if handleID == "" || r.id != handleID {
		return ErrHandle
	}
	heldOwner, heldHash, deadline := r.owner, r.hash, r.deadline
	r.id = ""
	r.hash = ""
	r.owner = 0
	if owner != heldOwner || planHash != heldHash || !r.now().Before(deadline) {
		return ErrHandle
	}
	return nil
}

var _ ports.NativeConfirmInput = (*ConfirmRegistry)(nil)
