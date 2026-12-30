package connection

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
)

// Preference addresses use the domain persistence encoding (including a repeated
// management suffix); vault bindings always use Identifier(), never this encoding.
func address(s domain.CPAServer) string {
	b, _ := s.MarshalJSON()
	var raw string
	json.Unmarshal(b, &raw)
	return raw
}
func bindings(p ports.ConnectionPreferences, s domain.CPAServer) ([]domain.CPAServer, error) {
	out := []domain.CPAServer{}
	seen := map[string]bool{}
	for _, raw := range append(append(slices.Clone(p.Pending), p.Saved), address(s)) {
		if raw == "" {
			continue
		}
		v, e := domain.NewCPAServer(raw)
		if e != nil {
			return nil, e
		}
		if !seen[v.Identifier()] {
			seen[v.Identifier()] = true
			out = append(out, v)
		}
	}
	return out, nil
}
func (m *Manager) mark(id string) { m.mu.Lock(); defer m.mu.Unlock(); m.tainted[id] = true; m.signal() }

type record struct {
	ns ports.Namespace
	id string
}

func (m *Manager) del(r record) error {
	e := m.vault.Delete(r.ns, r.id)
	if errors.Is(e, ports.ErrNotFound) {
		return nil
	}
	return e
}

// The lane is held across the transaction, not the session lock. This includes
// compensation: a superseding candidate may validate but cannot interleave writes.
func (m *Manager) commit(c *candidate, a *accepted, raw []byte) (err error) {
	check := func(e error) error {
		if stale := m.check(c); stale != nil {
			return stale
		}
		return e
	}
	if e := check(nil); e != nil {
		return e
	}
	p, e := m.prefs.Load()
	if e = check(e); e != nil {
		return e
	}
	servers, e := bindings(p, a.server)
	if e != nil {
		return e
	}
	baseline := map[record][]byte{}
	defer func() {
		for _, b := range baseline {
			clear(b)
		}
	}()
	target := a.server.Identifier()
	keepIdentity := a.remember && p.Saved == address(a.server) && len(p.Pending) == 0
	var writes []record
	for _, s := range servers {
		id := s.Identifier()
		for _, ns := range []ports.Namespace{ports.Management, ports.Inference} {
			r := record{ns, id}
			// Only the same remembered management identity may keep a client key.
			if ns == ports.Inference && id == target && keepIdentity && bytes.Equal(baseline[record{ports.Management, id}], raw) {
				continue
			}
			b, e := m.vault.Get(ns, id)
			if errors.Is(e, ports.ErrNotFound) {
				e = nil
				b = nil
			}
			if errors.Is(e, ports.ErrStorageUnavailable) && !a.remember && p.Saved == "" && len(p.Pending) == 0 { // Explicit ephemeral mode, no known saved binding to discard.
				m.mark(id)
				e = nil
			}
			baseline[r] = b
			if e = check(e); e != nil {
				return e
			}
			if ns == ports.Management && id == target && a.remember {
				if !bytes.Equal(b, raw) {
					writes = append([]record{r}, writes...)
				}
			} else if b != nil {
				writes = append(writes, r)
			}
		}
	}
	next := ports.ConnectionPreferences{}
	if a.remember {
		next.Saved = address(a.server)
	}
	prefChanged := p.Saved != next.Saved || len(p.Pending) > 0
	var touched []record
	dirty := false
	finalizing := false
	journal := ports.ConnectionPreferences{Saved: p.Saved}
	for _, s := range servers {
		journal.Pending = append(journal.Pending, address(s))
	}
	defer func() {
		if err == nil || !dirty {
			return
		}
		bad := false
		// Final metadata may already have replaced pending. Re-arm the crash
		// barrier before compensating any vault writes.
		if finalizing {
			if e := m.prefs.Save(journal); e != nil {
				for _, s := range servers {
					m.mark(s.Identifier())
				}
				err = ErrPending
				return
			}
		}
		for _, r := range slices.Backward(touched) {
			var e error
			if old := baseline[r]; old != nil {
				e = m.vault.Put(r.ns, r.id, old)
			} else {
				e = m.del(r)
			}
			if e != nil {
				bad = true
				m.mark(r.id)
			}
		}
		if !bad {
			if e := m.prefs.Save(p); e != nil {
				bad = true
				for _, s := range servers {
					m.mark(s.Identifier())
				}
			}
		}
		if bad {
			err = ErrPending
		}
	}()
	if len(writes) > 0 || prefChanged {
		dirty = true
		if e = check(m.prefs.Save(journal)); e != nil {
			return e
		}
		for _, r := range writes {
			if e = check(nil); e != nil {
				return e
			}
			touched = append(touched, r)
			if r.ns == ports.Management && r.id == target && a.remember {
				e = m.vault.Put(r.ns, r.id, raw)
			} else {
				e = m.del(r)
			}
			if e = check(e); e != nil {
				return e
			}
		}
		finalizing = true
		if e = check(m.prefs.Save(next)); e != nil {
			return e
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.candidate != c || c.ctx.Err() != nil {
		return context.Canceled
	}
	for _, s := range servers {
		if a.remember || baseline[record{ports.Management, s.Identifier()}] != nil {
			delete(m.tainted, s.Identifier())
		}
	}
	m.acceptLocked(c, a)
	return nil
}
func (m *Manager) Restore() (ConnectionSnapshot, error) {
	m.mu.Lock()
	if m.candidate != nil || m.accepted != nil || m.forgetting {
		s := m.snapshot()
		m.mu.Unlock()
		return s, ErrBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &candidate{id: rand.Text(), ctx: ctx, cancel: cancel}
	m.candidate = c
	m.signal()
	m.mu.Unlock()
	s, b, e := m.readSaved(c)
	defer clear(b)
	if e == nil && s.Identifier() != "" {
		var key domain.ManagementKey
		key, e = domain.NewManagementKey(string(b))
		if e == nil {
			e = m.validate(c, s, key, b, true)
		}
	}
	m.finish(c, e)
	snap, _ := m.Watch()
	return snap, e
}
func (m *Manager) readSaved(c *candidate) (s domain.CPAServer, b []byte, e error) {
	m.lane <- struct{}{}
	defer func() { <-m.lane }()
	if e = m.check(c); e != nil {
		return
	}
	p, e := m.prefs.Load()
	if e != nil {
		return
	}
	if e = m.check(c); e != nil {
		return
	}
	if len(p.Pending) > 0 {
		for _, raw := range p.Pending {
			v, err := domain.NewCPAServer(raw)
			if err != nil {
				return s, nil, err
			}
			m.mark(v.Identifier())
		}
		return s, nil, ErrPending
	}
	if p.Saved == "" {
		return
	}
	s, e = domain.NewCPAServer(p.Saved)
	if e != nil {
		return
	}
	m.mu.Lock()
	if m.candidate != c {
		m.mu.Unlock()
		return s, nil, context.Canceled
	}
	bad := m.tainted[s.Identifier()]
	c.server = s
	m.signal()
	m.mu.Unlock()
	if bad {
		return s, nil, ErrPending
	}
	b, e = m.vault.Get(ports.Management, s.Identifier())
	if stale := m.check(c); stale != nil {
		e = stale
	}
	return
}

// Forget is not cancellable. First invalidate candidates, then wait for prior
// compensation and remove every known binding, leaving a retryable journal on failure.
func (m *Manager) Forget() (err error) {
	m.mu.Lock()
	if m.forgetting {
		m.mu.Unlock()
		return ErrBusy
	}
	m.forgetting = true
	if m.candidate != nil {
		m.candidate.cancel()
		m.candidate = nil
	}
	var s domain.CPAServer
	if a := m.accepted; a != nil {
		s = a.server
		a.retire()
		a.usage.Close()
		if a.cancel != nil {
			a.cancel()
		}
	}
	m.accepted = nil
	m.epoch++
	m.revision++
	m.last = "forgetting"
	m.signal()
	m.mu.Unlock()
	m.lane <- struct{}{}
	defer func() {
		<-m.lane
		m.mu.Lock()
		defer m.mu.Unlock()
		m.forgetting = false
		m.issue = code(err)
		if err != nil {
			m.last = "failed"
		} else {
			m.last = "forgotten"
		}
		m.signal()
	}()
	p, e := m.prefs.Load()
	if e != nil {
		return e
	}
	servers, e := bindings(p, s)
	if e != nil {
		return e
	}
	j := ports.ConnectionPreferences{}
	for _, v := range servers {
		j.Pending = append(j.Pending, address(v))
	}
	if len(servers) > 0 {
		if e = m.prefs.Save(j); e != nil {
			return e
		}
		for _, v := range servers {
			for _, ns := range []ports.Namespace{ports.Inference, ports.Management} {
				if e = m.del(record{ns, v.Identifier()}); e != nil {
					m.mark(v.Identifier())
					return e
				}
			}
		}
		if e = m.prefs.Save(ports.ConnectionPreferences{}); e != nil {
			return e
		}
	}
	m.mu.Lock()
	clear(m.tainted)
	m.mu.Unlock()
	return nil
}
