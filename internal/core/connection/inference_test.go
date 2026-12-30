package connection

import (
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDiscoveryBoundToAcceptedSession(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	m, _, _ := fixture(func(r *http.Request) (string, error) {
		if strings.HasPrefix(r.URL.Path, "/v0/") {
			t.Errorf("unexpected legacy /v0 route %s", r.URL.Path)
		}
		if r.URL.Path == "/v8/management/config/access/api-keys" {
			close(started)
			<-release
			return `["synthetic-only"]`, nil
		}
		return `[]`, nil
	})
	start(t, m, "a")
	s := connected(t, m, "a")
	if _, e := m.DiscoverClientAPIKeys(t.Context(), s.Epoch, "stale"); !errors.Is(e, ErrNotConnected) {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() {
		v, e := m.DiscoverClientAPIKeys(t.Context(), s.Epoch, s.CredentialRevision)
		if len(v.Keys) != 0 {
			e = errors.New("retired discovery returned keys")
		}
		done <- e
	}()
	<-started
	start(t, m, "b")
	connected(t, m, "b")
	close(release)
	if e := <-done; !errors.Is(e, ErrNotConnected) {
		t.Fatal(e)
	}
}

func TestCredentialRevisionRetiresOnlyInference(t *testing.T) {
	queries := make(chan *http.Request, 1)
	release := make(chan struct{})
	defer close(release)
	var block atomic.Bool
	m, _, _ := fixture(func(r *http.Request) (string, error) {
		if strings.HasPrefix(r.URL.Path, "/v0/") {
			t.Errorf("unexpected legacy /v0 route %s", r.URL.Path)
		}
		if r.URL.Path == "/v8/management/config/access/api-keys" {
			if block.Load() {
				queries <- r
				<-release // Reply succeeds even after request cancellation.
			}
			return `["synthetic-only"]`, nil
		}
		return `[]`, nil
	})
	start(t, m, "a")
	state := connected(t, m, "a")
	management, err := m.AdminSession()
	if err != nil {
		t.Fatal(err)
	}
	old, ok := m.InferenceLease(state.Epoch)
	if !ok || old.Lifetime == management.Lifetime {
		t.Fatal("inference must have its own lifetime")
	}
	block.Store(true)
	type result struct {
		lease InferenceCredentials
		err   error
	}
	done := make(chan result, 1)
	go func() {
		lease, err := m.DiscoverClientAPIKeys(t.Context(), state.Epoch, state.CredentialRevision)
		done <- result{lease, err}
	}()
	var request *http.Request
	select {
	case request = <-queries:
	case <-time.After(3 * time.Second):
		t.Fatal("discovery did not enter transport")
	}
	if m.BumpCredentialRevision("stale") || old.Lifetime.Err() != nil || !m.BumpCredentialRevision(state.Epoch) {
		t.Fatal("revision bump was not scoped to the accepted epoch")
	}
	if old.Lifetime.Err() == nil || management.Lifetime.Err() != nil {
		t.Fatal("bump did not synchronously retire only inference")
	}
	select {
	case <-request.Context().Done():
	case <-time.After(3 * time.Second):
		t.Fatal("retirement did not cancel the in-flight HTTP context")
	}
	block.Store(false)
	release <- struct{}{}
	select {
	case r := <-done:
		if len(r.lease.Keys) != 0 || !errors.Is(r.err, ErrNotConnected) {
			t.Fatal("stale discovery returned credentials", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stale discovery did not finish")
	}
	current, ok := m.InferenceLease(state.Epoch)
	admin, err := m.AdminSession()
	if err != nil || !ok || current.CredentialRevision == old.CredentialRevision || current.Lifetime.Err() != nil || admin.Lifetime != management.Lifetime || admin.Coord != management.Coord || admin.Epoch != management.Epoch {
		t.Fatal("management changed or replacement inference lease not installed", err)
	}
	fresh, err := m.DiscoverClientAPIKeys(t.Context(), current.Epoch, current.CredentialRevision)
	if err != nil || len(fresh.Keys) != 1 || fresh.Lifetime != current.Lifetime {
		t.Fatal("discovery did not use the new inference lease", err)
	}
	_, err = m.SavedInferenceKey(old)
	if !errors.Is(err, ErrNotConnected) {
		t.Fatal("retired inference lease reached the vault", err)
	}
}

func TestRememberedInferenceSharesConnectionTransaction(t *testing.T) {
	m, v, p := fixture(func(*http.Request) (string, error) { return `[]`, nil })
	start(t, m, "a")
	old := connected(t, m, "a")
	lease, _ := m.InferenceLease(old.Epoch)
	key, _ := domain.NewCPAClientAPIKey("synthetic-client")
	if err := m.SaveInferenceKey(lease, key); err != nil {
		t.Fatal(err)
	}
	infID := string(ports.Inference) + ":" + old.ServerAddress
	v.after = func(op, id string) error {
		if op == "delete" && id == infID {
			return ports.ErrStorageUnavailable
		}
		return nil
	}
	start(t, m, "b")
	wait(t, m, func(s ConnectionSnapshot) bool { return s.LastAttempt == "failed" })
	if len(p.v.Pending) != 0 || p.v.Saved != old.ServerAddress || v.records[infID] != "synthetic-client" || len(v.records) != 2 {
		t.Fatal("switch failure did not restore both namespaces")
	}
	// Forget must fail closed and leave a journal that another process can retry.
	if err := m.Forget(); err == nil || len(p.v.Pending) == 0 {
		t.Fatal("forget failure not journaled")
	}
	if err := m.SaveInferenceKey(lease, key); !errors.Is(err, ErrNotConnected) {
		t.Fatal("retired lease can write")
	}
	v.after = nil
	restart := New(v, p, nil, ports.SystemClock{})
	if _, err := restart.Restore(); !errors.Is(err, ErrPending) {
		t.Fatal("pending forget restored a key")
	}
	if err := restart.Forget(); err != nil || len(v.records) != 0 || len(p.v.Pending) != 0 {
		t.Fatal("forget retry did not clean both records")
	}
}

func TestInferenceCannotFollowChangedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, host, management string
		remember               bool
	}{
		{"switch", "b", "other", true}, {"rotate", "a", "other", true}, {"temporary", "a", "synthetic-a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, v, _ := fixture(func(*http.Request) (string, error) { return `[]`, nil })
			start(t, m, "a")
			old := connected(t, m, "a")
			lease, _ := m.InferenceLease(old.Epoch)
			key, _ := domain.NewCPAClientAPIKey("fixture-selected")
			if e := m.SaveInferenceKey(lease, key); e != nil {
				t.Fatal(e)
			}
			b, _ := domain.NewCPAServer("https://" + tc.host + ".invalid")
			if _, e := m.Connect(b, []byte(tc.management), tc.remember); e != nil {
				t.Fatal(e)
			}
			wait(t, m, func(s ConnectionSnapshot) bool { return s.State == "connected" && s.Epoch != old.Epoch })
			if e := m.SaveInferenceKey(lease, key); !errors.Is(e, ErrNotConnected) {
				t.Fatal("late selection accepted")
			}
			if _, e := v.Get(ports.Inference, old.ServerAddress); !errors.Is(e, ports.ErrNotFound) {
				t.Fatal("previous binding retained")
			}
			if _, e := v.Get(ports.Inference, b.Identifier()); !errors.Is(e, ports.ErrNotFound) {
				t.Fatal("key leaked to new identity")
			}
		})
	}
}

func TestInferenceDiscoveryV8OnlyNoV0RoundTrips(t *testing.T) {
	srv, err := domain.NewCPAServer("https://a.invalid")
	if err != nil {
		t.Fatal(err)
	}
	wantEndpoints := []string{
		"https://a.invalid/v8/management/config/access/api-keys",
		"https://a.invalid/v8/management/config",
		"https://a.invalid/v1/models",
	}
	if got := InferenceDiscoveryEndpoints(srv); !slices.Equal(got, wantEndpoints) {
		t.Fatalf("InferenceDiscoveryEndpoints = %v, want %v", got, wantEndpoints)
	}

	var mu sync.Mutex
	var discoveryPaths []string
	m, _, _ := fixture(func(r *http.Request) (string, error) {
		if strings.HasPrefix(r.URL.Path, "/v0/") {
			t.Errorf("discovery hit legacy /v0 path %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/v8/management/credentials":
			return `[]`, nil
		case "/v8/management/config/access/api-keys":
			mu.Lock()
			discoveryPaths = append(discoveryPaths, r.URL.Path)
			mu.Unlock()
			return "", &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: http.StatusNotFound}
		case "/v8/management/config":
			mu.Lock()
			discoveryPaths = append(discoveryPaths, r.URL.Path)
			mu.Unlock()
			return `{"access":{"api-keys":["k-from-v8-config"]}}`, nil
		default:
			return `[]`, nil
		}
	})
	start(t, m, "a")
	s := connected(t, m, "a")
	creds, err := m.DiscoverClientAPIKeys(t.Context(), s.Epoch, s.CredentialRevision)
	if err != nil || len(creds.Keys) != 1 {
		t.Fatalf("DiscoverClientAPIKeys fallback failed: keys=%d err=%v", len(creds.Keys), err)
	}
	mu.Lock()
	gotPaths := slices.Clone(discoveryPaths)
	mu.Unlock()
	if !slices.Equal(gotPaths, []string{"/v8/management/config/access/api-keys", "/v8/management/config"}) {
		t.Fatalf("unexpected discovery order: %v", gotPaths)
	}
}
