package connection

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

type LookupNetIPFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

type NodeRegistryOptions struct {
	LookupNetIP       LookupNetIPFunc
	OnExcludedChanged func([]netguard.ExcludedNode)
}

type RemoteNodeSpec struct {
	NodeID              string
	Name                string
	BaseURL             string
	ManagementSecretRef string
	InferenceSecretRef  string
	KnownIPs            []string
	ServerVersion       string
	Enabled             *bool
	ReadOnlyLock        *bool
	SortOrder           int64
}

type ConnectNodeOption func(*connectNodeConfig)

type connectNodeConfig struct {
	initialCredentialRevision uint64
	verifyInventory           bool
	skipKnownIPRefresh        bool
}

// WithInitialCredentialRevision seeds the starting credentialRevision for the
// newly established NodeSession (when > current baseline).
func WithInitialCredentialRevision(rev uint64) ConnectNodeOption {
	return func(c *connectNodeConfig) {
		c.initialCredentialRevision = rev
	}
}

// WithVerifyInventory requires GET /v8/management/credentials to succeed before
// installing the NodeSession.
func WithVerifyInventory(verify bool) ConnectNodeOption {
	return func(c *connectNodeConfig) {
		c.verifyInventory = verify
	}
}

// SingleNodePreferencesBridge allows legacy single-node PreferencesStore callers
// to read/persist active connection state via NodeRegistry without resurrecting
// CPAQuota.connection.json on disk.
type SingleNodePreferencesBridge interface {
	LegacyPreferencesSnapshot() (ports.ConnectionPreferences, error)
	SaveLegacyPreferences(ports.ConnectionPreferences) error
}

type managedNodeEntry struct {
	config        storage.ControlNode
	session       *NodeSession
	lastNodeEpoch uint64
	lastCredRev   uint64
}

// NodeRegistry manages 1 built-in "local" node + N "remote-*" nodes with
// isolated per-node sessions, coordinators, stores, and credentialRevision barriers.
type NodeRegistry struct {
	mu                sync.Mutex
	store             *storage.ChatStore
	vault             ports.SecretStore
	http              ports.HTTPDoer
	clock             ports.Clock
	lookup            LookupNetIPFunc
	onExcludedChanged func([]netguard.ExcludedNode)
	topologyEpoch     uint64
	nodes             map[string]*managedNodeEntry
	activeNodeID      string
	legacySaved       string
	legacyPending     []string
	changed           chan struct{}
	closed            bool
}

func NewNodeRegistry(
	ctx context.Context,
	store *storage.ChatStore,
	vault ports.SecretStore,
	httpClient ports.HTTPDoer,
	clock ports.Clock,
	opts ...NodeRegistryOptions,
) (*NodeRegistry, error) {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	var cfg NodeRegistryOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	lookup := cfg.LookupNetIP
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}

	r := &NodeRegistry{
		store:             store,
		vault:             vault,
		http:              httpClient,
		clock:             clock,
		lookup:            lookup,
		onExcludedChanged: cfg.OnExcludedChanged,
		topologyEpoch:     1,
		nodes:             make(map[string]*managedNodeEntry),
		activeNodeID:      LocalNodeID,
		changed:           make(chan struct{}),
	}

	localCfg := storage.ControlNode{
		NodeID:        LocalNodeID,
		Name:          DefaultLocalNodeName,
		Kind:          NodeKindLocal,
		BaseURL:       DefaultLocalBaseURL,
		ServerVersion: "builtin",
		Enabled:       true,
		ReadOnlyLock:  false,
		SortOrder:     0,
	}

	var storedNodes []storage.ControlNode
	if store != nil {
		rows, err := store.ListControlNodes(ctx)
		if err != nil {
			return nil, err
		}
		storedNodes = rows
	}

	hasStoredLocal := false
	for _, n := range storedNodes {
		if n.NodeID == LocalNodeID {
			hasStoredLocal = true
			if strings.TrimSpace(n.BaseURL) == "" {
				n.BaseURL = DefaultLocalBaseURL
			}
			if strings.TrimSpace(n.Name) == "" {
				n.Name = DefaultLocalNodeName
			}
			n.Kind = NodeKindLocal
			localCfg = n
			continue
		}
		n.Kind = NodeKindRemote
		r.nodes[n.NodeID] = &managedNodeEntry{
			config: n,
		}
	}

	if store != nil && !hasStoredLocal {
		_ = store.UpsertControlNode(ctx, localCfg)
	}

	localServer, err := domain.NewCPAServer(localCfg.BaseURL)
	if err != nil {
		localServer, _ = domain.NewCPAServer(DefaultLocalBaseURL)
		localCfg.BaseURL = DefaultLocalBaseURL
	}
	localKey := r.loadNodeManagementKey(localCfg, localServer)
	localSession := newNodeSession(
		LocalNodeID,
		NodeKindLocal,
		localServer,
		localKey,
		localCfg.ReadOnlyLock,
		1,
		1,
		httpClient,
		clock,
	)
	r.nodes[LocalNodeID] = &managedNodeEntry{
		config:        localCfg,
		session:       localSession,
		lastNodeEpoch: 1,
		lastCredRev:   1,
	}

	// Select primary enabled remote node as default active compatibility projection if present.
	for _, id := range r.sortedNodeIDsLocked() {
		if id == LocalNodeID {
			continue
		}
		entry := r.nodes[id]
		if entry != nil && entry.config.Enabled && strings.TrimSpace(entry.config.BaseURL) != "" {
			r.activeNodeID = id
			if srv, parseErr := domain.NewCPAServer(entry.config.BaseURL); parseErr == nil {
				r.legacySaved = address(srv)
			}
			break
		}
	}
	if r.activeNodeID == LocalNodeID && localCfg.ManagementSecretRef != "" {
		r.legacySaved = address(localServer)
	}

	r.notifyExcludedChanged()
	return r, nil
}

func (r *NodeRegistry) loadNodeManagementKey(cfg storage.ControlNode, srv domain.CPAServer) domain.ManagementKey {
	if r.vault == nil {
		return domain.ManagementKey{}
	}
	if strings.TrimSpace(cfg.ManagementSecretRef) != "" {
		if raw, err := r.vault.Get(ports.NodeSecret, cfg.ManagementSecretRef); err == nil {
			k, kErr := domain.NewManagementKey(string(raw))
			clear(raw)
			if kErr == nil {
				return k
			}
		}
	}
	if srv.Identifier() != "" {
		if raw, err := r.vault.Get(ports.Management, srv.Identifier()); err == nil {
			k, kErr := domain.NewManagementKey(string(raw))
			clear(raw)
			if kErr == nil {
				return k
			}
		}
	}
	return domain.ManagementKey{}
}

func (r *NodeRegistry) signalLocked() {
	close(r.changed)
	r.changed = make(chan struct{})
}

func (r *NodeRegistry) sortedNodeIDsLocked() []string {
	ids := make([]string, 0, len(r.nodes))
	for id := range r.nodes {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		if a == LocalNodeID && b != LocalNodeID {
			return -1
		}
		if b == LocalNodeID && a != LocalNodeID {
			return 1
		}
		ea, eb := r.nodes[a], r.nodes[b]
		if ea != nil && eb != nil && ea.config.SortOrder != eb.config.SortOrder {
			if ea.config.SortOrder < eb.config.SortOrder {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return ids
}

func (r *NodeRegistry) TopologyEpoch() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return dec(r.topologyEpoch)
}

func (r *NodeRegistry) ActiveNodeID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeNodeID
}

func (r *NodeRegistry) SetActiveNodeID(nodeID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		return ErrNodeNotFound
	}
	r.activeNodeID = nodeID
	if srv, err := domain.NewCPAServer(entry.config.BaseURL); err == nil {
		if nodeID != LocalNodeID || entry.config.ManagementSecretRef != "" {
			r.legacySaved = address(srv)
		} else {
			r.legacySaved = ""
		}
	}
	r.signalLocked()
	return nil
}

func (r *NodeRegistry) Session(nodeID string) (*NodeSession, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil || entry.session == nil {
		return nil, false
	}
	return entry.session, true
}

func (r *NodeRegistry) ActiveSession() (*NodeSession, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.nodes[r.activeNodeID]
	if !ok || entry == nil || entry.session == nil {
		return nil, false
	}
	return entry.session, true
}

func (r *NodeRegistry) NodeConfig(nodeID string) (storage.ControlNode, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		return storage.ControlNode{}, false
	}
	out := entry.config
	out.KnownIPs = slices.Clone(out.KnownIPs)
	return out, true
}

func (r *NodeRegistry) snapshotsLocked() []NodeSessionSnapshot {
	ids := r.sortedNodeIDsLocked()
	out := make([]NodeSessionSnapshot, 0, len(ids))
	topEpoch := dec(r.topologyEpoch)
	for _, id := range ids {
		entry := r.nodes[id]
		if entry == nil {
			continue
		}
		cfg := entry.config
		snap := NodeSessionSnapshot{
			NodeID:        cfg.NodeID,
			Name:          cfg.Name,
			Kind:          cfg.Kind,
			BaseURL:       cfg.BaseURL,
			Enabled:       cfg.Enabled,
			ReadOnlyLock:  cfg.ReadOnlyLock,
			MetadataOnly:  cfg.Kind != NodeKindLocal,
			TopologyEpoch: topEpoch,
			KnownIPs:      slices.Clone(cfg.KnownIPs),
			ServerVersion: cfg.ServerVersion,
		}
		if sess := entry.session; sess != nil {
			snap.Online = true
			snap.ReadOnlyLock = sess.ReadOnlyLock()
			snap.MetadataOnly = sess.MetadataOnly()
			snap.NodeEpoch = sess.NodeEpoch()
			snap.CredentialRevision = sess.CredentialRevision()
			if ver := sess.QuotaClient().ServerVersion(); ver != "" {
				snap.ServerVersion = ver
			}
		} else {
			snap.NodeEpoch = dec(entry.lastNodeEpoch)
			snap.CredentialRevision = dec(entry.lastCredRev)
		}
		out = append(out, snap)
	}
	return out
}

func (r *NodeRegistry) Snapshots() []NodeSessionSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotsLocked()
}

func (r *NodeRegistry) Watch() ([]NodeSessionSnapshot, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotsLocked(), r.changed
}

// UpsertRemoteNode registers or updates a remote CPA node (defaulting ReadOnlyLock
// and Enabled to true when omitted).
func (r *NodeRegistry) UpsertRemoteNode(ctx context.Context, spec RemoteNodeSpec) (storage.ControlNode, error) {
	srv, err := domain.NewCPAServer(spec.BaseURL)
	if err != nil {
		return storage.ControlNode{}, err
	}
	nodeID := strings.TrimSpace(spec.NodeID)
	if nodeID == "" {
		nodeID = DeriveNodeID(srv)
	}
	if nodeID == "" || nodeID == LocalNodeID || !strings.HasPrefix(nodeID, "remote-") {
		return storage.ControlNode{}, ErrInvalidNodeSpec
	}

	name := strings.TrimSpace(spec.Name)
	if name == "" {
		name = deriveNodeDisplayName(srv)
	}
	enabled := true
	if spec.Enabled != nil {
		enabled = *spec.Enabled
	}
	readOnlyLock := true
	if spec.ReadOnlyLock != nil {
		readOnlyLock = *spec.ReadOnlyLock
	}

	r.mu.Lock()
	var existing storage.ControlNode
	hasExisting := false
	if cur, ok := r.nodes[nodeID]; ok && cur != nil {
		existing = cur.config
		hasExisting = true
	}
	r.mu.Unlock()

	knownIPs := slices.Clone(spec.KnownIPs)
	if len(knownIPs) == 0 && hasExisting {
		knownIPs = slices.Clone(existing.KnownIPs)
	}
	mgmtRef := spec.ManagementSecretRef
	if mgmtRef == "" && hasExisting {
		mgmtRef = existing.ManagementSecretRef
	}
	inferRef := spec.InferenceSecretRef
	if inferRef == "" && hasExisting {
		inferRef = existing.InferenceSecretRef
	}
	serverVer := spec.ServerVersion
	if serverVer == "" && hasExisting {
		serverVer = existing.ServerVersion
	}
	sortOrder := spec.SortOrder
	if sortOrder == 0 {
		if hasExisting && existing.SortOrder != 0 {
			sortOrder = existing.SortOrder
		} else {
			sortOrder = 1
		}
	}

	cfg := storage.ControlNode{
		NodeID:              nodeID,
		Name:                name,
		Kind:                NodeKindRemote,
		BaseURL:             srv.Identifier(),
		ManagementSecretRef: mgmtRef,
		InferenceSecretRef:  inferRef,
		KnownIPs:            knownIPs,
		ServerVersion:       serverVer,
		Enabled:             enabled,
		ReadOnlyLock:        readOnlyLock,
		SortOrder:           sortOrder,
		CreatedAt:           existing.CreatedAt,
	}

	if r.store != nil {
		if err := r.store.UpsertControlNode(ctx, cfg); err != nil {
			return storage.ControlNode{}, err
		}
		if persisted, getErr := r.store.GetControlNode(ctx, nodeID); getErr == nil {
			cfg = persisted
		}
	}

	var oldSession *NodeSession
	r.mu.Lock()
	entry, exists := r.nodes[nodeID]
	topologyChanged := !exists || entry == nil || entry.config.BaseURL != cfg.BaseURL || entry.config.Enabled != cfg.Enabled
	if !exists || entry == nil {
		entry = &managedNodeEntry{config: cfg}
		r.nodes[nodeID] = entry
	} else {
		if entry.config.BaseURL != cfg.BaseURL || !cfg.Enabled {
			oldSession = entry.session
			entry.session = nil
		} else if entry.session != nil {
			entry.session.SetReadOnlyLock(cfg.ReadOnlyLock)
		}
		entry.config = cfg
	}
	if topologyChanged {
		r.topologyEpoch++
	}
	if r.activeNodeID == LocalNodeID && cfg.Enabled {
		r.activeNodeID = nodeID
		r.legacySaved = address(srv)
	}
	r.signalLocked()
	r.mu.Unlock()

	if oldSession != nil {
		oldSession.Close()
	}
	r.notifyExcludedChanged()
	return cfg, nil
}

func (r *NodeRegistry) RemoveRemoteNode(ctx context.Context, nodeID string) error {
	if nodeID == "" || nodeID == LocalNodeID {
		return ErrInvalidNodeSpec
	}
	if r.store != nil {
		if err := r.store.DeleteControlNode(ctx, nodeID); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	var oldSession *NodeSession
	r.mu.Lock()
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return ErrNodeNotFound
	}
	oldSession = entry.session
	delete(r.nodes, nodeID)
	r.topologyEpoch++
	if r.activeNodeID == nodeID {
		r.activeNodeID = LocalNodeID
		r.legacySaved = ""
		for _, id := range r.sortedNodeIDsLocked() {
			if id == LocalNodeID {
				continue
			}
			if next := r.nodes[id]; next != nil && next.config.Enabled {
				r.activeNodeID = id
				if srv, err := domain.NewCPAServer(next.config.BaseURL); err == nil {
					r.legacySaved = address(srv)
				}
				break
			}
		}
	}
	r.signalLocked()
	r.mu.Unlock()

	if oldSession != nil {
		oldSession.Close()
	}
	r.notifyExcludedChanged()
	return nil
}

// ConnectNode establishes or replaces the online NodeSession for nodeID without
// perturbing any other online node's lifetimes, epochs, or watermarks.
func (r *NodeRegistry) ConnectNode(
	ctx context.Context,
	nodeID string,
	key domain.ManagementKey,
	opts ...ConnectNodeOption,
) (*NodeSession, error) {
	var optCfg connectNodeConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&optCfg)
		}
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrNodeOffline
	}
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return nil, ErrNodeNotFound
	}
	nodeCfg := entry.config
	nextEpoch := entry.lastNodeEpoch + 1
	nextRev := entry.lastCredRev + 1
	if optCfg.initialCredentialRevision > nextRev {
		nextRev = optCfg.initialCredentialRevision
	}
	r.mu.Unlock()

	srv, err := domain.NewCPAServer(nodeCfg.BaseURL)
	if err != nil {
		return nil, err
	}

	sess := newNodeSession(
		nodeID,
		nodeCfg.Kind,
		srv,
		key,
		nodeCfg.ReadOnlyLock,
		nextEpoch,
		nextRev,
		r.http,
		r.clock,
	)

	if optCfg.verifyInventory {
		if err := sess.QuotaStore().LoadInventory(ctx); err != nil {
			sess.Close()
			return nil, err
		}
	}

	var prevSession *NodeSession
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		sess.Close()
		return nil, ErrNodeOffline
	}
	cur, stillThere := r.nodes[nodeID]
	if !stillThere || cur == nil {
		r.mu.Unlock()
		sess.Close()
		return nil, ErrNodeNotFound
	}
	prevSession = cur.session
	cur.session = sess
	cur.lastNodeEpoch = nextEpoch
	cur.lastCredRev = nextRev
	r.signalLocked()
	r.mu.Unlock()

	if prevSession != nil {
		prevSession.Close()
	}

	if nodeCfg.Kind == NodeKindRemote && !optCfg.skipKnownIPRefresh {
		_, _ = r.RefreshNodeKnownIPs(ctx, nodeID)
	}
	return sess, nil
}

func (r *NodeRegistry) ConnectNodeFromVault(
	ctx context.Context,
	nodeID string,
	opts ...ConnectNodeOption,
) (*NodeSession, error) {
	cfg, ok := r.NodeConfig(nodeID)
	if !ok {
		return nil, ErrNodeNotFound
	}
	srv, err := domain.NewCPAServer(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if r.vault == nil {
		return nil, ports.ErrStorageUnavailable
	}
	var raw []byte
	if strings.TrimSpace(cfg.ManagementSecretRef) != "" {
		raw, err = r.vault.Get(ports.NodeSecret, cfg.ManagementSecretRef)
	} else {
		raw, err = r.vault.Get(ports.Management, srv.Identifier())
	}
	if err != nil {
		clear(raw)
		return nil, err
	}
	key, keyErr := domain.NewManagementKey(string(raw))
	clear(raw)
	if keyErr != nil {
		return nil, keyErr
	}
	return r.ConnectNode(ctx, nodeID, key, opts...)
}

func (r *NodeRegistry) DisconnectNode(nodeID string) error {
	r.mu.Lock()
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return ErrNodeNotFound
	}
	old := entry.session
	entry.session = nil
	r.signalLocked()
	r.mu.Unlock()

	if old != nil {
		old.Close()
	}
	return nil
}

// BumpCredentialRevision increments ONLY nodeID's credentialRevision, retires
// ONLY nodeID's inferenceLifetime, and resets ONLY nodeID's stream seq baseline.
// Every other online node's lifetimes, nodeEpoch, credentialRevision, and seq
// watermarks experience zero resets and zero interruptions.
func (r *NodeRegistry) BumpCredentialRevision(nodeID string) (string, bool) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return "", false
	}
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil || entry.session == nil {
		r.mu.Unlock()
		return "", false
	}
	sess := entry.session
	newRev := sess.bumpCredentialRevision()
	entry.lastCredRev = newRev
	r.signalLocked()
	r.mu.Unlock()
	return dec(newRev), true
}

func (r *NodeRegistry) EmitFrame(nodeID, streamKey string) (NodeWatermark, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return NodeWatermark{}, ErrNodeOffline
	}
	topEpoch := r.topologyEpoch
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return NodeWatermark{}, ErrNodeNotFound
	}
	sess := entry.session
	r.mu.Unlock()
	if sess == nil {
		return NodeWatermark{}, ErrNodeOffline
	}
	return sess.EmitFrame(topEpoch, streamKey)
}

func (r *NodeRegistry) StreamWatermark(nodeID, streamKey string) (NodeWatermark, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return NodeWatermark{}, ErrNodeOffline
	}
	topEpoch := r.topologyEpoch
	entry, ok := r.nodes[nodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return NodeWatermark{}, ErrNodeNotFound
	}
	sess := entry.session
	r.mu.Unlock()
	if sess == nil {
		return NodeWatermark{}, ErrNodeOffline
	}
	return sess.StreamWatermark(topEpoch, streamKey)
}

func (r *NodeRegistry) ValidateWatermark(wm NodeWatermark) error {
	if wm.NodeID == "" {
		return ErrInvalidWatermark
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrNodeOffline
	}
	topEpoch := r.topologyEpoch
	entry, ok := r.nodes[wm.NodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return ErrNodeNotFound
	}
	sess := entry.session
	r.mu.Unlock()
	if sess == nil {
		return ErrNodeOffline
	}
	return sess.ValidateWatermark(topEpoch, wm)
}

func (r *NodeRegistry) AcceptNodeFrame(wm NodeWatermark) error {
	if wm.NodeID == "" {
		return ErrInvalidWatermark
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrNodeOffline
	}
	topEpoch := r.topologyEpoch
	entry, ok := r.nodes[wm.NodeID]
	if !ok || entry == nil {
		r.mu.Unlock()
		return ErrNodeNotFound
	}
	sess := entry.session
	r.mu.Unlock()
	if sess == nil {
		return ErrNodeOffline
	}
	return sess.AcceptFrame(topEpoch, wm)
}

func (r *NodeRegistry) AcceptFrame(wm NodeWatermark) error {
	return r.AcceptNodeFrame(wm)
}

func parseNodeHostAndIPs(cfg storage.ControlNode) (string, []netip.Addr) {
	var hostname string
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		hostname = strings.ToLower(strings.TrimSpace(u.Hostname()))
		hostname = strings.TrimSuffix(hostname, ".")
	}
	var cached []netip.Addr
	seen := make(map[netip.Addr]bool, len(cfg.KnownIPs))
	for _, raw := range cfg.KnownIPs {
		ip, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !ip.IsValid() {
			continue
		}
		ip = ip.Unmap()
		if !seen[ip] {
			seen[ip] = true
			cached = append(cached, ip)
		}
	}
	return hostname, cached
}

// ExcludedNodes returns all configured remote nodes' Hostname and parsed CachedIPs
// for netguard SSRF / DNS-rebinding defense.
func (r *NodeRegistry) ExcludedNodes() []netguard.ExcludedNode {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.excludedNodesLocked()
}

func (r *NodeRegistry) excludedNodesLocked() []netguard.ExcludedNode {
	ids := r.sortedNodeIDsLocked()
	var out []netguard.ExcludedNode
	for _, id := range ids {
		entry := r.nodes[id]
		if entry == nil || entry.config.Kind != NodeKindRemote {
			continue
		}
		host, cachedIPs := parseNodeHostAndIPs(entry.config)
		if host == "" && len(cachedIPs) == 0 {
			continue
		}
		out = append(out, netguard.ExcludedNode{
			Hostname:  host,
			CachedIPs: cachedIPs,
		})
	}
	return out
}

func (r *NodeRegistry) notifyExcludedChanged() {
	if r.onExcludedChanged == nil {
		return
	}
	r.onExcludedChanged(r.ExcludedNodes())
}

// RefreshNodeKnownIPs resolves the current DNS addresses for nodeID and persists
// KnownIPs via chatStore.UpdateControlNodeKnownIPs. On transient DNS error it
// leaves existing KnownIPs intact.
func (r *NodeRegistry) RefreshNodeKnownIPs(ctx context.Context, nodeID string) ([]netip.Addr, error) {
	cfg, ok := r.NodeConfig(nodeID)
	if !ok {
		return nil, ErrNodeNotFound
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || strings.TrimSpace(u.Hostname()) == "" {
		return nil, ErrInvalidNodeSpec
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))

	var resolved []netip.Addr
	if ip, ipErr := netip.ParseAddr(host); ipErr == nil && ip.IsValid() {
		resolved = []netip.Addr{ip.Unmap()}
	} else {
		lookupCtx, cancel := context.WithTimeout(ctx, netguard.ExcludedLookupTimeout)
		ips, lookupErr := r.lookup(lookupCtx, "ip", host)
		cancel()
		if lookupErr != nil || len(ips) == 0 {
			if lookupErr != nil {
				return nil, lookupErr
			}
			return nil, netguard.ErrDenied
		}
		resolved = ips
	}

	seen := make(map[netip.Addr]bool, len(resolved))
	var addrs []netip.Addr
	var ipStrings []string
	for _, ip := range resolved {
		if !ip.IsValid() {
			continue
		}
		uip := ip.Unmap()
		if !seen[uip] {
			seen[uip] = true
			addrs = append(addrs, uip)
			ipStrings = append(ipStrings, uip.String())
		}
	}
	if len(ipStrings) == 0 {
		return nil, netguard.ErrDenied
	}
	slices.Sort(ipStrings)

	if r.store != nil {
		if err := r.store.UpdateControlNodeKnownIPs(ctx, nodeID, ipStrings); err != nil && !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
	}

	r.mu.Lock()
	if entry, exists := r.nodes[nodeID]; exists && entry != nil {
		entry.config.KnownIPs = slices.Clone(ipStrings)
		r.signalLocked()
	}
	r.mu.Unlock()

	r.notifyExcludedChanged()
	return addrs, nil
}

// LegacyPreferencesSnapshot projects the active single-node compatibility view.
func (r *NodeRegistry) LegacyPreferencesSnapshot() (ports.ConnectionPreferences, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ports.ConnectionPreferences{
		Saved:   r.legacySaved,
		Pending: slices.Clone(r.legacyPending),
	}, nil
}

// SaveLegacyPreferences handles single-node Manager preference updates without
// writing CPAQuota.connection.json back to disk.
func (r *NodeRegistry) SaveLegacyPreferences(p ports.ConnectionPreferences) error {
	saved := strings.TrimSpace(p.Saved)
	pending := slices.Clone(p.Pending)

	if len(pending) > 0 {
		r.mu.Lock()
		r.legacySaved = saved
		r.legacyPending = pending
		r.mu.Unlock()
		return nil
	}

	if saved == "" {
		r.mu.Lock()
		prevActive := r.activeNodeID
		r.legacySaved = ""
		r.legacyPending = nil
		var entryCfg storage.ControlNode
		var hasEntry bool
		if prevActive != "" && prevActive != LocalNodeID {
			if e := r.nodes[prevActive]; e != nil {
				entryCfg = e.config
				hasEntry = true
			}
		}
		r.mu.Unlock()

		if hasEntry {
			if r.vault != nil {
				if entryCfg.ManagementSecretRef != "" {
					_ = r.vault.Delete(ports.NodeSecret, entryCfg.ManagementSecretRef)
				}
				if entryCfg.InferenceSecretRef != "" {
					_ = r.vault.Delete(ports.NodeSecret, entryCfg.InferenceSecretRef)
				}
			}
			_ = r.RemoveRemoteNode(context.Background(), prevActive)
		}
		return nil
	}

	srv, err := domain.NewCPAServer(saved)
	if err != nil {
		return err
	}
	nodeID := DeriveNodeID(srv)

	var mgmtRef, inferRef string
	if r.vault != nil {
		if b, getErr := r.vault.Get(ports.Management, srv.Identifier()); getErr == nil && len(b) > 0 {
			ref := NodeManagementSecretRef(nodeID)
			if putErr := r.vault.Put(ports.NodeSecret, ref, b); putErr == nil {
				verify, vErr := r.vault.Get(ports.NodeSecret, ref)
				if vErr == nil && bytes.Equal(verify, b) {
					mgmtRef = ref
				}
				clear(verify)
			}
			clear(b)
		}
		if b, getErr := r.vault.Get(ports.Inference, srv.Identifier()); getErr == nil && len(b) > 0 {
			ref := NodeInferenceSecretRef(nodeID)
			if putErr := r.vault.Put(ports.NodeSecret, ref, b); putErr == nil {
				verify, vErr := r.vault.Get(ports.NodeSecret, ref)
				if vErr == nil && bytes.Equal(verify, b) {
					inferRef = ref
				}
				clear(verify)
			}
			clear(b)
		}
	}

	if nodeID != LocalNodeID {
		enabled := true
		roLock := true
		if existing, ok := r.NodeConfig(nodeID); ok {
			roLock = existing.ReadOnlyLock
		}
		if _, err := r.UpsertRemoteNode(context.Background(), RemoteNodeSpec{
			NodeID:              nodeID,
			BaseURL:             srv.Identifier(),
			ManagementSecretRef: mgmtRef,
			InferenceSecretRef:  inferRef,
			Enabled:             &enabled,
			ReadOnlyLock:        &roLock,
		}); err != nil {
			return err
		}
	}

	r.mu.Lock()
	r.activeNodeID = nodeID
	r.legacySaved = address(srv)
	r.legacyPending = nil
	r.signalLocked()
	r.mu.Unlock()
	return nil
}

func (r *NodeRegistry) syncManagerAccepted(server domain.CPAServer, key domain.ManagementKey, remember bool) {
	nodeID := DeriveNodeID(server)
	if nodeID == "" {
		return
	}

	var (
		prevSession   *NodeSession
		persistCfg    storage.ControlNode
		needPersistDB bool
		isRemote      bool
	)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	entry, exists := r.nodes[nodeID]
	if !exists || entry == nil {
		if nodeID == LocalNodeID {
			entry = &managedNodeEntry{
				config: storage.ControlNode{
					NodeID:        LocalNodeID,
					Name:          DefaultLocalNodeName,
					Kind:          NodeKindLocal,
					BaseURL:       server.Identifier(),
					ServerVersion: "builtin",
					Enabled:       true,
					ReadOnlyLock:  false,
				},
			}
		} else {
			entry = &managedNodeEntry{
				config: storage.ControlNode{
					NodeID:       nodeID,
					Name:         deriveNodeDisplayName(server),
					Kind:         NodeKindRemote,
					BaseURL:      server.Identifier(),
					Enabled:      true,
					ReadOnlyLock: true,
					SortOrder:    1,
				},
			}
			r.topologyEpoch++
			needPersistDB = remember && r.store != nil
			persistCfg = entry.config
		}
		r.nodes[nodeID] = entry
	}
	isRemote = entry.config.Kind == NodeKindRemote
	nextEpoch := entry.lastNodeEpoch + 1
	nextRev := entry.lastCredRev + 1
	sess := newNodeSession(
		nodeID,
		entry.config.Kind,
		server,
		key,
		entry.config.ReadOnlyLock,
		nextEpoch,
		nextRev,
		r.http,
		r.clock,
	)
	prevSession = entry.session
	entry.session = sess
	entry.lastNodeEpoch = nextEpoch
	entry.lastCredRev = nextRev
	r.activeNodeID = nodeID
	if remember {
		r.legacySaved = address(server)
	}
	r.signalLocked()
	r.mu.Unlock()

	if prevSession != nil {
		prevSession.Close()
	}

	if needPersistDB || isRemote {
		life := sess.Lifetime()
		go func() {
			if life.Err() != nil {
				return
			}
			if needPersistDB {
				_ = r.store.UpsertControlNode(life, persistCfg)
			}
			if isRemote {
				_, _ = r.RefreshNodeKnownIPs(life, nodeID)
			}
			r.notifyExcludedChanged()
		}()
	}
}

func (r *NodeRegistry) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	var sessions []*NodeSession
	for _, entry := range r.nodes {
		if entry != nil && entry.session != nil {
			sessions = append(sessions, entry.session)
			entry.session = nil
		}
	}
	r.signalLocked()
	r.mu.Unlock()

	for _, sess := range sessions {
		sess.Close()
	}
}
