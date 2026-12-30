package connection

import (
	"context"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

// InferenceCredentials is a trusted in-process lease, never a bridge return type.
type InferenceCredentials struct {
	Server                    domain.CPAServer         `json:"-"`
	Keys                      []domain.CPAClientAPIKey `json:"-"`
	Epoch, CredentialRevision string
	Lifetime                  context.Context `json:"-"`
}

// InferenceLease never enumerates keys and only names an accepted session.
func (m *Manager) InferenceLease(epoch string) (InferenceCredentials, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accepted
	if a == nil || dec(m.epoch) != epoch {
		return InferenceCredentials{}, false
	}
	return InferenceCredentials{Server: a.server, Epoch: epoch, CredentialRevision: dec(m.revision), Lifetime: a.inferenceLifetime}, true
}

// Serialize client-key I/O with management commit/compensation and Forget.
func (m *Manager) inferenceRecord(c InferenceCredentials, fn func(string) error) error {
	m.lane <- struct{}{}
	defer func() { <-m.lane }()
	m.mu.Lock()
	a := m.accepted
	if a == nil || a.server != c.Server || c.Lifetime != a.inferenceLifetime || c.Epoch != dec(m.epoch) || c.CredentialRevision != dec(m.revision) {
		m.mu.Unlock()
		return ErrNotConnected
	}
	id := a.server.Identifier()
	tainted := m.tainted[id]
	m.mu.Unlock()
	if !a.remember {
		return nil
	}
	if tainted {
		return ErrPending
	}
	// A switch cannot commit while the lane is held. Forget can retire the
	// lease immediately; its journal will then clear this record on the lane.
	err := fn(id)
	if c.Lifetime.Err() != nil {
		return ErrNotConnected
	}
	return err
}

func (m *Manager) SavedInferenceKey(c InferenceCredentials) (key domain.CPAClientAPIKey, err error) {
	err = m.inferenceRecord(c, func(id string) error {
		b, e := m.vault.Get(ports.Inference, id)
		defer clear(b)
		if e != nil {
			return e
		}
		key, e = domain.NewCPAClientAPIKey(string(b))
		if e != nil {
			return ports.ErrDecryptFailed
		}
		return nil
	})
	if err == nil && key == (domain.CPAClientAPIKey{}) {
		err = ports.ErrNotFound
	}
	return
}

func (m *Manager) SaveInferenceKey(c InferenceCredentials, k domain.CPAClientAPIKey) error {
	return m.inferenceRecord(c, func(string) error {
		return k.StoreFor(c.Server, inferenceWriter{m.vault})
	})
}

type inferenceWriter struct{ store ports.SecretStore }

func (w inferenceWriter) PutInference(s domain.CPAServer, b []byte) error {
	return w.store.Put(ports.Inference, s.Identifier(), b)
}

// InferenceDiscoveryEndpoints returns the ordered v8-only inference discovery
// endpoints (v8 management client keys followed by /v1/models), eliminating any
// legacy /v0 management 404 round-trips.
func InferenceDiscoveryEndpoints(server domain.CPAServer) []string {
	if server.Identifier() == "" {
		return nil
	}
	return []string{
		server.V8ManagementEndpoint("config/access/api-keys"),
		server.V8ManagementEndpoint("config"),
		server.Identifier() + "/v1/models",
	}
}

func (m *Manager) DiscoverClientAPIKeys(ctx context.Context, epoch, revision string) (InferenceCredentials, error) {
	m.mu.Lock()
	a := m.accepted
	if a == nil || dec(m.epoch) != epoch || dec(m.revision) != revision {
		m.mu.Unlock()
		return InferenceCredentials{}, ErrNotConnected
	}
	life := a.inferenceLifetime
	m.mu.Unlock()
	query, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, cancel)
	defer func() { stop(); cancel() }()
	keys, err := a.client.DiscoverClientAPIKeys(query)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.accepted != a || dec(m.revision) != revision {
		clear(keys)
		return InferenceCredentials{}, ErrNotConnected
	}
	if err != nil {
		return InferenceCredentials{}, err
	}
	if err := ctx.Err(); err != nil {
		return InferenceCredentials{}, err
	}
	return InferenceCredentials{a.server, keys, epoch, revision, a.inferenceLifetime}, nil
}
