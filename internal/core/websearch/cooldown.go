package websearch

import (
	"sync"
	"time"
)

type cooldown struct {
	revision    uint64
	until       time.Time
	reason      Reason
	unavailable int
}

// PermanentCooldownUntil identifies a rejected key; only rotation releases it.
func PermanentCooldownUntil() time.Time { return time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC) }

type CooldownTracker struct {
	mu        sync.Mutex
	providers map[string]cooldown
	now       func() time.Time
}

func NewCooldownTracker(now func() time.Time) *CooldownTracker {
	if now == nil {
		now = time.Now
	}
	return &CooldownTracker{providers: map[string]cooldown{}, now: now}
}
func (t *CooldownTracker) NotifyKeyChanged(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.providers[id] = cooldown{revision: t.providers[id].revision + 1}
}
func (t *CooldownTracker) snapshot(id string) cooldown {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.providers[id]
	if !c.until.After(t.now()) {
		c.until = time.Time{}
		c.reason = ""
	}
	return c
}
func (t *CooldownTracker) KeyRevision(id string) uint64      { return t.snapshot(id).revision }
func (t *CooldownTracker) CooldownUntil(id string) time.Time { return t.snapshot(id).until }
func (t *CooldownTracker) IsCoolingDown(id string) bool      { return !t.CooldownUntil(id).IsZero() }

func (t *CooldownTracker) Record(id string, observedRevision uint64, reason Reason, retryAfter time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.providers[id]
	if observedRevision != c.revision {
		return
	}
	at := t.now()
	var until time.Time
	switch reason {
	case ReasonCompleted:
		c.unavailable = 0
	case ReasonRateLimited:
		if retryAfter <= 0 {
			retryAfter = 30 * time.Second
		}
		until = at.Add(retryAfter)
	case ReasonUnavailable:
		delay := min(10*time.Second<<c.unavailable, 60*time.Second)
		c.unavailable = min(c.unavailable+1, 3)
		until = at.Add(delay)
	case ReasonOutOfCredits:
		until = at.Add(time.Hour)
	case ReasonKeyRejected:
		until = PermanentCooldownUntil()
	default:
		return
	}
	if until.After(c.until) {
		c.until = until
		c.reason = reason
	}
	t.providers[id] = c
}
