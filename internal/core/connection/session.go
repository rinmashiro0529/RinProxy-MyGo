// Package connection owns the candidate and accepted sessions. Only credentials
// and preferences share the serial lane; inventory requests can supersede one another.
package connection

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/core/cap"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/quota"
	"cpa-quota-mygo/internal/core/transport"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"strconv"
	"sync"
)

var ErrBusy = errors.New("busy")
var ErrNotConnected = errors.New("not_connected")
var ErrPending = errors.New("credential_state_uncertain")

type Receipt struct {
	Epoch       string `json:"epoch"`
	OperationID string `json:"operationId"`
}
type ConnectionSnapshot struct {
	State               string `json:"state"`
	Epoch               string `json:"epoch"`
	CredentialRevision  string `json:"credentialRevision"`
	Seq                 string `json:"seq"`
	ServerAddress       string `json:"serverAddress"`
	CandidateAddress    string `json:"candidateAddress"`
	IntentID            string `json:"intentId"`
	IsRememberedInVault bool   `json:"isRememberedInVault"`
	LastAttempt         string `json:"lastAttempt"`
	LastError           string `json:"lastError"`
	Tainted             bool   `json:"tainted"`
}
type candidate struct {
	id     string
	server domain.CPAServer
	ctx    context.Context
	cancel context.CancelFunc
}
type accepted struct {
	lifetime                     context.Context
	retire                       context.CancelFunc
	inferenceLifetime            context.Context
	retireInference              context.CancelFunc
	server                       domain.CPAServer
	key                          domain.ManagementKey
	remember                     bool
	coord                        *transport.ManagementCoordinator
	client                       *quota.CPAClient
	store                        *quota.QuotaStore
	usage                        *cap.Store
	quotaRefreshPending          bool
	operationID, previousStoreID string
	cancel                       context.CancelFunc
}
type Manager struct {
	mu                   sync.Mutex
	lane                 chan struct{}
	vault                ports.SecretStore
	prefs                ports.PreferencesStore
	http                 ports.HTTPDoer
	clock                ports.Clock
	candidate            *candidate
	accepted             *accepted
	epoch, revision, seq uint64
	last, issue          string
	tainted              map[string]bool
	forgetting           bool
	changed              chan struct{}
	registry             *NodeRegistry
}

func New(v ports.SecretStore, p ports.PreferencesStore, h ports.HTTPDoer, c ports.Clock) *Manager {
	var nonce [8]byte
	rand.Read(nonce[:])
	return &Manager{vault: v, prefs: p, http: h, clock: c, epoch: binary.BigEndian.Uint64(nonce[:]) >> 1, lane: make(chan struct{}, 1), changed: make(chan struct{}), tainted: map[string]bool{}}
}

func (m *Manager) AttachRegistry(r *NodeRegistry) {
	m.mu.Lock()
	m.registry = r
	m.mu.Unlock()
}

func (m *Manager) Registry() *NodeRegistry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.registry
}
func (m *Manager) signal() { m.seq++; close(m.changed); m.changed = make(chan struct{}) }
func dec(n uint64) string  { return strconv.FormatUint(n, 10) }
func (m *Manager) snapshot() ConnectionSnapshot {
	s := ConnectionSnapshot{State: "unconfigured", Epoch: dec(m.epoch), CredentialRevision: dec(m.revision), Seq: dec(m.seq), LastAttempt: m.last, LastError: m.issue, Tainted: len(m.tainted) > 0}
	if a := m.accepted; a != nil {
		s.State = "connected"
		s.ServerAddress = a.server.Identifier()
		s.IsRememberedInVault = a.remember && !m.tainted[s.ServerAddress]
	}
	if c := m.candidate; c != nil {
		s.State = "connecting"
		s.IntentID = c.id
		s.CandidateAddress = c.server.Identifier()
	}
	return s
}
func (m *Manager) Watch() (ConnectionSnapshot, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshot(), m.changed
}
func (m *Manager) begin(server domain.CPAServer) (*candidate, Receipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.forgetting {
		return nil, Receipt{}, ErrBusy
	}
	if m.candidate != nil {
		m.candidate.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &candidate{rand.Text(), server, ctx, cancel}
	m.candidate = c
	m.issue = ""
	m.last = "validating"
	m.signal()
	return c, Receipt{dec(m.epoch), c.id}, nil
}
func (m *Manager) Connect(s domain.CPAServer, raw []byte, remember bool) (Receipt, error) {
	key, e := domain.NewManagementKey(string(raw))
	if e != nil {
		clear(raw)
		return Receipt{}, e
	}
	c, r, e := m.begin(s)
	if e != nil {
		clear(raw)
		return r, e
	}
	go func() { defer clear(raw); e := m.validate(c, s, key, bytes.TrimSpace(raw), remember); m.finish(c, e) }()
	return r, nil
}
func (m *Manager) check(c *candidate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c != m.candidate || c.ctx.Err() != nil {
		return context.Canceled
	}
	return nil
}
func (m *Manager) finish(c *candidate, e error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.cancel()
	if m.candidate != c {
		return
	}
	m.candidate = nil
	m.issue = code(e)
	if e != nil {
		m.last = "failed"
	} else {
		m.last = "none"
	}
	m.signal()
}
func code(e error) string {
	if e == nil {
		return ""
	}
	var ce *domain.CPAError
	if errors.As(e, &ce) {
		return ce.Error()
	}
	switch {
	case errors.Is(e, context.Canceled):
		return "cancelled"
	case errors.Is(e, ports.ErrDecryptFailed):
		return "decrypt_failed"
	case errors.Is(e, ports.ErrNotFound):
		return "credential_not_found"
	case errors.Is(e, ErrPending):
		return "credential_state_uncertain"
	default:
		return "storage_unavailable"
	}
}
func (m *Manager) Cancel(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.candidate; c != nil && c.id == id {
		c.cancel()
		m.candidate = nil
		m.issue = ""
		m.last = "cancelled"
		m.signal()
	}
}
func (m *Manager) validate(c *candidate, s domain.CPAServer, k domain.ManagementKey, raw []byte, remember bool) error {
	if e := m.check(c); e != nil {
		return e
	}
	coord := transport.NewManagementCoordinator(m.clock)
	client := quota.NewCPAClient(s, k, m.http, coord, m.clock)
	a := &accepted{server: s, key: k, remember: remember, coord: coord, client: client, store: quota.NewQuotaStore(client)}
	if e := a.store.LoadInventory(c.ctx); e != nil {
		return e
	}
	a.usage = cap.NewStore(cap.NewClient(s, k, m.http, coord), m.clock)
	select {
	case m.lane <- struct{}{}:
		defer func() { <-m.lane }()
	case <-c.ctx.Done():
		return context.Canceled
	}
	return m.commit(c, a, raw)
}
func (m *Manager) acceptLocked(c *candidate, a *accepted) {
	old := m.accepted
	a.lifetime, a.retire = context.WithCancel(context.Background())
	a.inferenceLifetime, a.retireInference = context.WithCancel(a.lifetime)
	a.client.WithNodeLifetime(a.lifetime)
	m.accepted = a
	m.epoch++
	m.revision++
	m.candidate = nil
	m.last = "accepted"
	m.issue = ""
	c.cancel()
	if old != nil {
		old.retire()
		old.usage.Close()
	}
	if old != nil && old.cancel != nil {
		old.cancel()
	}
	m.refreshLocked(a, nil, false)
	m.signal()
	if reg := m.registry; reg != nil {
		reg.syncManagerAccepted(a.server, a.key, a.remember)
	}
}
func (m *Manager) refreshLocked(a *accepted, id *string, force bool) Receipt {
	reload := a.quotaRefreshPending
	a.quotaRefreshPending = false
	ctx, cancel := context.WithCancel(context.Background())
	op := rand.Text()
	a.operationID = op
	a.previousStoreID = a.store.Snapshot().Operation.ID
	a.cancel = cancel
	m.signal()
	go func() {
		defer cancel()
		// For an admin invalidation, do not probe stale accounts if the
		// inventory reload failed. LoadInventory publishes its own error.
		if !reload || a.store.LoadInventory(ctx) == nil {
			if id == nil {
				a.store.RefreshAll(ctx, force)
			} else {
				a.store.RefreshAccount(ctx, *id, force)
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.accepted == a && a.operationID == op {
			a.cancel = nil
			if a.quotaRefreshPending {
				m.refreshLocked(a, nil, true)
				return
			}
			m.signal()
		}
	}()
	return Receipt{dec(m.epoch), op}
}
func (m *Manager) Refresh(epoch string, id *string, force bool) (Receipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accepted
	if a == nil || epoch != dec(m.epoch) {
		return Receipt{}, ErrNotConnected
	}
	if a.cancel != nil {
		return Receipt{}, ErrBusy
	}
	return m.refreshLocked(a, id, force), nil
}
func (m *Manager) CancelRefresh(epoch, id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.accepted; a != nil && epoch == dec(m.epoch) && a.operationID == id && a.cancel != nil {
		a.cancel()
	}
}
func (m *Manager) Quota() (epoch, op string, state quota.State, sessionChanged, storeChanged <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	epoch = dec(m.epoch)
	sessionChanged = m.changed
	if a := m.accepted; a != nil {
		op = a.operationID
		state, storeChanged = a.store.Watch()
		if a.cancel != nil && state.Operation.ID == a.previousStoreID {
			state.Operation = domain.QuotaOperation{Phase: domain.Loading}
			state.Busy = true
		}
	}
	return
}

// BumpCredentialRevision preserves the management lifetime while invalidating
// inference leases. Serialize with vault writes, then recheck the epoch.
func (m *Manager) BumpCredentialRevision(epoch string) bool {
	m.lane <- struct{}{}
	defer func() { <-m.lane }()
	m.mu.Lock()
	a := m.accepted
	if m.forgetting || a == nil || epoch != dec(m.epoch) {
		m.mu.Unlock()
		return false
	}
	m.revision++
	a.retireInference()
	a.inferenceLifetime, a.retireInference = context.WithCancel(a.lifetime)
	reg := m.registry
	nodeID := DeriveNodeID(a.server)
	m.signal()
	m.mu.Unlock()
	if reg != nil && nodeID != "" {
		reg.BumpCredentialRevision(nodeID)
	}
	return true
}

// Coalesce invalidations during refresh into one forced follow-up on this session.
func (m *Manager) TriggerQuotaRefresh(epoch string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accepted
	if m.forgetting || a == nil || epoch != dec(m.epoch) {
		return false
	}
	a.quotaRefreshPending = true
	if a.cancel == nil {
		m.refreshLocked(a, nil, true)
	}
	return true
}

// AdminLease is for trusted core consumers only, not for IPC. Lifetime is
// cancelled when the accepted session retires, including on Forget.
type AdminLease struct {
	Epoch    string                           `json:"-"`
	Server   domain.CPAServer                 `json:"-"`
	Key      domain.ManagementKey             `json:"-"`
	Coord    *transport.ManagementCoordinator `json:"-"`
	HTTP     ports.HTTPDoer                   `json:"-"`
	Lifetime context.Context                  `json:"-"`
}

func (m *Manager) AdminSession() (AdminLease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.accepted
	if a == nil || m.forgetting {
		return AdminLease{}, ErrNotConnected
	}
	return AdminLease{dec(m.epoch), a.server, a.key, a.coord, m.http, a.lifetime}, nil
}

// CAP exposes fixed read operations only, never a credential or general-purpose signer.
func (m *Manager) CAP() (string, *cap.Store, <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.accepted == nil {
		return dec(m.epoch), nil, m.changed
	}
	return dec(m.epoch), m.accepted.usage, m.changed
}
