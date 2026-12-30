package cap

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"strings"
	"sync"
	"unicode"

	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/quota"
)

var ErrClosed = errors.New("session_closed")
var ErrRetry = errors.New("resource_not_failed")

type Snapshot struct {
	Query    Query
	Value    Result
	Coverage string
}
type Region struct {
	Status         string
	OperationID    string
	RequestedQuery *Query
	Snapshot       *Snapshot
	Err            error
}
type State struct {
	Seq        uint64
	AccessMode string
	Window     Window
	Regions    map[Resource]Region
}
type flight struct {
	id     string
	cancel context.CancelFunc
}

// Store belongs to exactly one accepted connection. Each resource has its own
// replacement token, including when several resources share one user receipt.
type Store struct {
	mu      sync.Mutex
	client  *Client
	clock   ports.Clock
	state   State
	active  map[Resource]*flight
	changed chan struct{}
	closed  bool
}

func NewStore(c *Client, clock ports.Clock) *Store {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	w, _ := NewWindow("86400", clock.NowUTC())
	return &Store{client: c, clock: clock, state: State{AccessMode: Anonymous, Window: w, Regions: map[Resource]Region{}}, active: map[Resource]*flight{}, changed: make(chan struct{})}
}
func (s *Store) signal() { s.state.Seq++; close(s.changed); s.changed = make(chan struct{}) }

// Published payloads and queries are immutable; callers build their own IPC projections.
func (s *Store) Watch() (State, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.state
	v.Regions = maps.Clone(v.Regions)
	return v, s.changed
}
func (s *Store) stop(r Resource) {
	f := s.active[r]
	if f == nil {
		return
	}
	f.cancel()
	delete(s.active, r)
	v := s.state.Regions[r]
	v.OperationID = ""
	v.Err = nil
	v.Status = "idle"
	v.RequestedQuery = nil
	if v.Snapshot != nil {
		v.Status = "ready"
		v.RequestedQuery = &v.Snapshot.Query
	}
	s.state.Regions[r] = v
}
func (s *Store) clear() {
	for r := range s.active {
		s.stop(r)
	}
	clear(s.state.Regions)
}
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		s.clear()
		s.signal()
	}
}
func (s *Store) SetAccessMode(mode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if mode != Anonymous && mode != ManagementKey {
		return ErrQuery
	}
	if mode != s.state.AccessMode {
		s.clear()
		s.state.AccessMode = mode
		s.signal()
	}
	return nil
}
func (s *Store) Cancel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for r, f := range s.active {
		if f.id == id {
			s.stop(r)
			changed = true
		}
	}
	if changed {
		s.signal()
	}
}
func (s *Store) Overview(choice string, sample bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrClosed
	}
	w, err := NewWindow(choice, s.clock.NowUTC())
	if err != nil {
		return "", err
	}
	for r := range s.active {
		s.stop(r)
	}
	s.state.Window = w
	id := rand.Text()
	q := Query{Window: w, AccessMode: s.state.AccessMode}
	s.start(id, Initial, q)
	if !w.Range.Monthly() {
		s.start(id, Trends, q)
		s.start(id, Costs, q)
		q.Limit = 50
		s.start(id, Groups, q)
		if sample {
			q.Limit = 500
			s.start(id, Sample, q)
		}
	}
	s.signal()
	return id, nil
}
func (s *Store) Page(resource Resource, offset, limit uint64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrClosed
	}
	if resource != Groups && resource != Requests || limit < 1 || limit > 500 {
		return "", ErrQuery
	}
	// Until an overview is selected use a fresh default window, not session acceptance time.
	w := s.state.Window
	if len(s.state.Regions) == 0 {
		w, _ = NewWindow(string(w.Range), s.clock.NowUTC())
		s.state.Window = w
	}
	id := rand.Text()
	s.start(id, resource, Query{w, s.state.AccessMode, offset, limit})
	s.signal()
	return id, nil
}
func (s *Store) Retry(resource Resource) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrClosed
	}
	v := s.state.Regions[resource]
	if v.Status != "failed" || v.RequestedQuery == nil || resource == Sample && s.state.Window.Range.Monthly() {
		return "", ErrRetry
	}
	id := rand.Text()
	s.start(id, resource, *v.RequestedQuery)
	s.signal()
	return id, nil
}
func (s *Store) start(id string, r Resource, q Query) {
	s.stop(r)
	ctx, cancel := context.WithCancel(context.Background())
	f := &flight{id, cancel}
	s.active[r] = f
	v := s.state.Regions[r]
	v.Status = "loading"
	v.Err = nil
	v.RequestedQuery = &q
	v.OperationID = id
	s.state.Regions[r] = v
	go func() {
		defer cancel()
		var res Result
		var err error
		if r == Sample {
			var sample Collection
			sample, err = s.client.Sample(ctx, q)
			if err == nil && ctx.Err() == nil {
				res = sample.Summary()
			}
		} else {
			res, _, err = s.client.Fetch(ctx, r, q)
		}
		var snap *Snapshot
		if err == nil && ctx.Err() == nil {
			coverage := q.Window.Coverage(res.Meta.Text["retained_since"])
			if r == Initial && coverage == "noOverlap" {
				res.Summary = nil
				res.Rows = nil
			} else if r == Initial && q.Window.Range.Monthly() {
				res.Rows["monthly_models"] = ByModel(res.Rows["models"], true)
			}
			s.redact(&res)
			snap = &Snapshot{q, res, coverage}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active[r] != f || ctx.Err() != nil {
			return
		}
		delete(s.active, r)
		v := s.state.Regions[r]
		v.OperationID = ""
		v.Err = err
		if err == nil {
			v.Status = "ready"
			v.Snapshot = snap
		} else {
			v.Status = "failed"
		}
		s.state.Regions[r] = v
		s.signal()
	}()
}
func (s *Store) redact(res *Result) {
	mask := func(key, value string) string {
		if value == "" {
			return ""
		}
		lower := strings.ToLower(value)
		if key == "source" || key == "alias" || s.client.reflectsKey(value) || strings.Contains(lower, "bearer ") || strings.Contains(lower, "sk-") || strings.Contains(lower, "://") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "[redacted]"
		}
		return quota.MaskIdentifiers(value)
	}
	row := func(r Row) {
		for k, v := range r.Text {
			r.Text[k] = mask(k, v)
		}
	}
	row(res.Meta)
	if res.Summary != nil {
		row(*res.Summary)
	}
	for _, rows := range res.Rows {
		for _, r := range rows {
			row(r)
		}
	}
	for i, v := range res.Sources {
		res.Sources[i] = mask("source", v)
	}
}
