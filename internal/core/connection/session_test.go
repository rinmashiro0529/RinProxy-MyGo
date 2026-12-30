package connection

import (
	"context"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type vault struct {
	records map[string]string
	after   func(string, string) error
}

func (v *vault) Get(ns ports.Namespace, id string) ([]byte, error) {
	if ns != ports.Management {
		id = string(ns) + ":" + id
	}
	b, ok := v.records[id]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return []byte(b), nil
}
func (v *vault) Put(ns ports.Namespace, id string, b []byte) error {
	if ns != ports.Management {
		id = string(ns) + ":" + id
	}
	v.records[id] = string(b)
	if v.after != nil {
		return v.after("put", id)
	}
	return nil
}
func (v *vault) Delete(ns ports.Namespace, id string) error {
	if ns != ports.Management {
		id = string(ns) + ":" + id
	}
	delete(v.records, id)
	if v.after != nil {
		return v.after("delete", id)
	}
	return nil
}

type pref struct{ v ports.ConnectionPreferences }

func (p *pref) Load() (ports.ConnectionPreferences, error) { return p.v, nil }
func (p *pref) Save(v ports.ConnectionPreferences) error   { p.v = v; return nil }

type fake func(*http.Request) (string, error)

func (f fake) Do(r *http.Request, _ domain.Layer) (ports.HTTPResponse, error) {
	body, e := f(r)
	return ports.HTTPResponse{StatusCode: 200, Body: []byte(body)}, e
}
func start(t *testing.T, m *Manager, host string) Receipt {
	t.Helper()
	s, e := domain.NewCPAServer("https://" + host + ".invalid")
	if e != nil {
		t.Fatal(e)
	}
	r, e := m.Connect(s, []byte("synthetic-"+host), true)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func wait(t *testing.T, m *Manager, fn func(ConnectionSnapshot) bool) ConnectionSnapshot {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		s, ch := m.Watch()
		if fn(s) {
			return s
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatal("state timeout", s)
		}
	}
}
func connected(t *testing.T, m *Manager, host string) ConnectionSnapshot {
	return wait(t, m, func(s ConnectionSnapshot) bool {
		return s.State == "connected" && s.ServerAddress == "https://"+host+".invalid"
	})
}
func fixture(f fake) (*Manager, *vault, *pref) {
	v := &vault{records: map[string]string{}}
	p := &pref{}
	return New(v, p, f, ports.SystemClock{}), v, p
}
func TestCancelDuringRemoval(t *testing.T) {
	for _, taint := range []bool{false, true} {
		t.Run(map[bool]string{false: "rollback", true: "taint"}[taint], func(t *testing.T) {
			m, v, p := fixture(func(*http.Request) (string, error) { return `[]`, nil })
			start(t, m, "a")
			old := connected(t, m, "a")
			entered, release := make(chan struct{}), make(chan struct{})
			v.after = func(action, id string) error {
				if id == old.ServerAddress {
					if action == "delete" {
						close(entered)
						<-release
					} else if taint {
						return ports.ErrStorageUnavailable
					}
				}
				return nil
			}
			r := start(t, m, "b")
			<-entered
			m.Cancel(r.OperationID)
			close(release)
			m.lane <- struct{}{}
			defer func() { <-m.lane }()
			s, _ := m.Watch()
			if s.Epoch != old.Epoch || s.IsRememberedInVault == taint || s.Tainted != taint || len(v.records) != 1 || v.records[old.ServerAddress] != "synthetic-a" || p.v.Saved != old.ServerAddress || (len(p.v.Pending) > 0) != taint {
				t.Fatal("rollback invariant", s)
			}
		})
	}
}
func TestValidationBoundaries(t *testing.T) {
	for _, action := range []string{"failed", "superseded", "forgotten"} {
		t.Run(action, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var mu sync.Mutex
			var routes []string
			m, _, _ := fixture(func(r *http.Request) (string, error) {
				if r.URL.Host == "b.invalid" {
					mu.Lock()
					routes = append(routes, r.URL.Path)
					mu.Unlock()
					close(entered)
					<-release
					if action == "failed" {
						return "", &domain.CPAError{Kind: domain.InvalidResponse, Layer: domain.Management}
					}
				}
				return `[]`, nil
			})
			start(t, m, "a")
			old := connected(t, m, "a")
			start(t, m, "b")
			<-entered
			m.mu.Lock()
			late := m.candidate
			m.mu.Unlock()
			switch action {
			case "superseded":
				start(t, m, "c")
				connected(t, m, "c")
			case "forgotten":
				if e := m.Forget(); e != nil {
					t.Fatal(e)
				}
			}
			close(release)
			<-late.ctx.Done()
			s, _ := m.Watch()
			mu.Lock()
			defer mu.Unlock()
			if len(routes) != 1 || !strings.HasSuffix(routes[0], "/v8/management/credentials") {
				t.Fatal(routes)
			}
			switch action {
			case "failed":
				if s.Epoch != old.Epoch || s.ServerAddress != old.ServerAddress || s.LastError != "invalidResponse" {
					t.Fatal(s)
				}
			case "forgotten":
				if s.State != "unconfigured" {
					t.Fatal(s)
				}
			case "superseded":
				if s.ServerAddress != "https://c.invalid" {
					t.Fatal(s)
				}
			}
		})
	}
}
func TestExactRefreshCancel(t *testing.T) {
	started := make(chan context.Context, 2)
	m, _, _ := fixture(func(r *http.Request) (string, error) {
		if strings.HasSuffix(r.URL.Path, "/v8/management/credentials") {
			return `[{"id":"1","provider":"codex","auth_index":"1"}]`, nil
		}
		if strings.HasSuffix(r.URL.Path, "/v8/management/config") {
			return `{}`, nil
		}
		started <- r.Context()
		<-r.Context().Done()
		return "", context.Canceled
	})
	start(t, m, "a")
	s := connected(t, m, "a")
	ctx := <-started
	ep, id, _, _, _ := m.Quota()
	if ep != s.Epoch || id == "" {
		t.Fatal("missing auto receipt")
	}
	m.CancelRefresh("old", id)
	m.CancelRefresh(ep, "old")
	if ctx.Err() != nil {
		t.Fatal("stale cancel")
	}
	m.CancelRefresh(ep, id)
	<-ctx.Done()
	wait(t, m, func(ConnectionSnapshot) bool { m.mu.Lock(); defer m.mu.Unlock(); return m.accepted.cancel == nil })
	account := "1"
	r, e := m.Refresh(ep, &account, true)
	if e != nil {
		t.Fatal(e)
	}
	ctx = <-started
	m.CancelRefresh(ep, id)
	if ctx.Err() != nil {
		t.Fatal("late auto cancel affected manual refresh")
	}
	m.CancelRefresh(ep, r.OperationID)
	<-ctx.Done()
}
func TestRestoreRefusesPendingAndInvalid(t *testing.T) {
	m, _, p := fixture(func(*http.Request) (string, error) {
		t.Error("unexpected network")
		return "", errors.New("no network")
	})
	p.v.Saved = "https://a.invalid/%2e%2e"
	if _, e := m.Restore(); e == nil {
		t.Fatal("accepted invalid saved address")
	}
	p.v = ports.ConnectionPreferences{Saved: "https://a.invalid", Pending: []string{"https://b.invalid"}}
	s, e := m.Restore()
	if !errors.Is(e, ErrPending) || !s.Tainted {
		t.Fatal(s, e)
	}
}
