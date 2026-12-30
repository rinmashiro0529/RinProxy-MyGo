package connection

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/cap"
	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/quota"
	"cpa-quota-mygo/internal/core/transport"
)

var (
	ErrNodeNotFound            = errors.New("node_not_found")
	ErrNodeOffline             = errors.New("node_offline")
	ErrInvalidNodeSpec         = errors.New("invalid_node_spec")
	ErrInvalidWatermark        = errors.New("invalid_watermark")
	ErrStaleTopologyEpoch      = errors.New("stale_topology_epoch")
	ErrStaleNodeEpoch          = errors.New("stale_node_epoch")
	ErrStaleCredentialRevision = errors.New("stale_credential_revision")
	ErrStaleStreamSeq          = errors.New("stale_stream_seq")
)

// NodeWatermark represents the stream-partitioned causal barrier tuple:
// (TopologyEpoch, NodeID, StreamKey, NodeEpoch, CredentialRevision, Seq).
// Numeric epochs, revisions, and sequences are canonical decimal UInt64Strings.
type NodeWatermark struct {
	TopologyEpoch      string `json:"topologyEpoch"`
	NodeID             string `json:"nodeId"`
	StreamKey          string `json:"streamKey"`
	NodeEpoch          string `json:"nodeEpoch"`
	CredentialRevision string `json:"credentialRevision"`
	Seq                string `json:"seq"`
}

func parseCanonicalUint64(raw string) (uint64, bool) {
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || strconv.FormatUint(v, 10) != raw {
		return 0, false
	}
	return v, true
}

type NodeSessionSnapshot struct {
	NodeID             string   `json:"nodeId"`
	Name               string   `json:"name"`
	Kind               string   `json:"kind"`
	BaseURL            string   `json:"baseUrl"`
	Online             bool     `json:"online"`
	Enabled            bool     `json:"enabled"`
	ReadOnlyLock       bool     `json:"readOnlyLock"`
	MetadataOnly       bool     `json:"metadataOnly"`
	TopologyEpoch      string   `json:"topologyEpoch"`
	NodeEpoch          string   `json:"nodeEpoch"`
	CredentialRevision string   `json:"credentialRevision"`
	KnownIPs           []string `json:"knownIps"`
	ServerVersion      string   `json:"serverVersion"`
}

// NodeSession owns the isolated runtime lifetimes, coordinator, clients, stores,
// and stream-partitioned seq watermarks for a single online node.
type NodeSession struct {
	mu                 sync.Mutex
	nodeID             string
	kind               string
	server             domain.CPAServer
	key                domain.ManagementKey
	readOnlyLock       bool
	lifetime           context.Context
	retire             context.CancelFunc
	inferenceLifetime  context.Context
	retireInference    context.CancelFunc
	coord              *transport.ManagementCoordinator
	quotaClient        *quota.CPAClient
	quotaStore         *quota.QuotaStore
	capClient          *cap.Client
	capStore           *cap.Store
	adminClient        *cpaadmin.Client
	nodeEpoch          uint64
	credentialRevision uint64
	streamEmitSeq      map[string]uint64
	streamAcceptedSeq  map[string]uint64
	closed             bool
}

func newNodeSession(
	nodeID string,
	kind string,
	server domain.CPAServer,
	key domain.ManagementKey,
	readOnlyLock bool,
	nodeEpoch uint64,
	credentialRevision uint64,
	httpClient ports.HTTPDoer,
	clock ports.Clock,
) *NodeSession {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	if nodeEpoch == 0 {
		nodeEpoch = 1
	}
	if credentialRevision == 0 {
		credentialRevision = 1
	}

	lifetime, retire := context.WithCancel(context.Background())
	inferenceLifetime, retireInference := context.WithCancel(lifetime)

	coord := transport.NewManagementCoordinator(clock)
	quotaClient := quota.NewCPAClient(server, key, httpClient, coord, clock).WithNodeLifetime(lifetime)
	quotaStore := quota.NewQuotaStore(quotaClient)
	capClient := cap.NewClient(server, key, httpClient, coord)
	capStore := cap.NewStore(capClient, clock)

	var adminOpt cpaadmin.ClientOption
	if kind == NodeKindLocal {
		adminOpt = cpaadmin.WithLocalManaged(true)
	} else {
		adminOpt = cpaadmin.WithMetadataOnly(true)
	}
	adminClient := cpaadmin.NewClient(server, key, httpClient, coord, lifetime, adminOpt)

	return &NodeSession{
		nodeID:             nodeID,
		kind:               kind,
		server:             server,
		key:                key,
		readOnlyLock:       readOnlyLock,
		lifetime:           lifetime,
		retire:             retire,
		inferenceLifetime:  inferenceLifetime,
		retireInference:    retireInference,
		coord:              coord,
		quotaClient:        quotaClient,
		quotaStore:         quotaStore,
		capClient:          capClient,
		capStore:           capStore,
		adminClient:        adminClient,
		nodeEpoch:          nodeEpoch,
		credentialRevision: credentialRevision,
		streamEmitSeq:      make(map[string]uint64),
		streamAcceptedSeq:  make(map[string]uint64),
	}
}

func (s *NodeSession) NodeID() string                                { return s.nodeID }
func (s *NodeSession) Kind() string                                  { return s.kind }
func (s *NodeSession) Server() domain.CPAServer                      { return s.server }
func (s *NodeSession) Key() domain.ManagementKey                     { return s.key }
func (s *NodeSession) Lifetime() context.Context                     { return s.lifetime }
func (s *NodeSession) Coordinator() *transport.ManagementCoordinator { return s.coord }
func (s *NodeSession) QuotaClient() *quota.CPAClient                 { return s.quotaClient }
func (s *NodeSession) QuotaStore() *quota.QuotaStore                 { return s.quotaStore }
func (s *NodeSession) CAPStore() *cap.Store                          { return s.capStore }
func (s *NodeSession) AdminClient() *cpaadmin.Client                 { return s.adminClient }
func (s *NodeSession) MetadataOnly() bool                            { return s.adminClient.MetadataOnly() }

func (s *NodeSession) ReadOnlyLock() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readOnlyLock
}

func (s *NodeSession) SetReadOnlyLock(locked bool) {
	s.mu.Lock()
	s.readOnlyLock = locked
	s.mu.Unlock()
}

func (s *NodeSession) InferenceLifetime() context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inferenceLifetime
}

func (s *NodeSession) NodeEpoch() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return dec(s.nodeEpoch)
}

func (s *NodeSession) CredentialRevision() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return dec(s.credentialRevision)
}

func (s *NodeSession) bumpCredentialRevision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.credentialRevision
	}
	s.credentialRevision++
	if s.retireInference != nil {
		s.retireInference()
	}
	s.inferenceLifetime, s.retireInference = context.WithCancel(s.lifetime)
	clear(s.streamEmitSeq)
	clear(s.streamAcceptedSeq)
	return s.credentialRevision
}

func (s *NodeSession) StreamWatermark(topologyEpoch uint64, streamKey string) (NodeWatermark, error) {
	streamKey = strings.TrimSpace(streamKey)
	if streamKey == "" {
		return NodeWatermark{}, ErrInvalidWatermark
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.lifetime.Err() != nil {
		return NodeWatermark{}, ErrNodeOffline
	}
	return NodeWatermark{
		TopologyEpoch:      dec(topologyEpoch),
		NodeID:             s.nodeID,
		StreamKey:          streamKey,
		NodeEpoch:          dec(s.nodeEpoch),
		CredentialRevision: dec(s.credentialRevision),
		Seq:                dec(s.streamAcceptedSeq[streamKey]),
	}, nil
}

func (s *NodeSession) EmitFrame(topologyEpoch uint64, streamKey string) (NodeWatermark, error) {
	streamKey = strings.TrimSpace(streamKey)
	if streamKey == "" {
		return NodeWatermark{}, ErrInvalidWatermark
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.lifetime.Err() != nil {
		return NodeWatermark{}, ErrNodeOffline
	}
	s.streamEmitSeq[streamKey]++
	seq := s.streamEmitSeq[streamKey]
	return NodeWatermark{
		TopologyEpoch:      dec(topologyEpoch),
		NodeID:             s.nodeID,
		StreamKey:          streamKey,
		NodeEpoch:          dec(s.nodeEpoch),
		CredentialRevision: dec(s.credentialRevision),
		Seq:                dec(seq),
	}, nil
}

func (s *NodeSession) validateLocked(topologyEpoch uint64, wm NodeWatermark) (uint64, error) {
	if s.closed || s.lifetime.Err() != nil {
		return 0, ErrNodeOffline
	}
	if wm.NodeID == "" || strings.TrimSpace(wm.StreamKey) == "" || wm.StreamKey != strings.TrimSpace(wm.StreamKey) || wm.NodeID != s.nodeID {
		return 0, ErrInvalidWatermark
	}
	topEpoch, okTop := parseCanonicalUint64(wm.TopologyEpoch)
	nEpoch, okNode := parseCanonicalUint64(wm.NodeEpoch)
	cRev, okRev := parseCanonicalUint64(wm.CredentialRevision)
	seq, okSeq := parseCanonicalUint64(wm.Seq)
	if !okTop || !okNode || !okRev || !okSeq || seq == 0 {
		return 0, ErrInvalidWatermark
	}
	if topEpoch != topologyEpoch {
		return 0, ErrStaleTopologyEpoch
	}
	if nEpoch != s.nodeEpoch {
		return 0, ErrStaleNodeEpoch
	}
	if cRev != s.credentialRevision {
		return 0, ErrStaleCredentialRevision
	}
	if seq <= s.streamAcceptedSeq[wm.StreamKey] {
		return 0, ErrStaleStreamSeq
	}
	return seq, nil
}

func (s *NodeSession) ValidateWatermark(topologyEpoch uint64, wm NodeWatermark) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.validateLocked(topologyEpoch, wm)
	return err
}

func (s *NodeSession) AcceptFrame(topologyEpoch uint64, wm NodeWatermark) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	seq, err := s.validateLocked(topologyEpoch, wm)
	if err != nil {
		return err
	}
	s.streamAcceptedSeq[wm.StreamKey] = seq
	return nil
}

func (s *NodeSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	retire := s.retire
	capStore := s.capStore
	s.mu.Unlock()
	if retire != nil {
		retire()
	}
	if capStore != nil {
		capStore.Close()
	}
}
