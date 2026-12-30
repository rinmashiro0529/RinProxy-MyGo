package connection

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
)

func TestU07a_PerNodeCredentialRevisionBarrier_ZeroSiblingResetOrInterruption(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vault := newRecordingSecretVault()
	httpMock := fake(func(*http.Request) (string, error) { return `[]`, nil })

	reg, err := NewNodeRegistry(ctx, store, vault, httpMock, ports.SystemClock{}, NodeRegistryOptions{
		LookupNetIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			switch host {
			case "node-a.cpa.example":
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			case "node-b.cpa.example":
				return []netip.Addr{netip.MustParseAddr("93.184.215.14")}, nil
			default:
				return nil, errors.New("unknown host")
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()

	// Verify built-in "local" node is online with WithLocalManaged(true) -> MetadataOnly()==false.
	localSess, ok := reg.Session(LocalNodeID)
	if !ok || localSess == nil {
		t.Fatal("expected built-in local node session online")
	}
	if localSess.Kind() != NodeKindLocal || localSess.MetadataOnly() || localSess.ReadOnlyLock() {
		t.Fatalf("unexpected local session policy: kind=%q metadataOnly=%v roLock=%v",
			localSess.Kind(), localSess.MetadataOnly(), localSess.ReadOnlyLock())
	}

	// Register two remote nodes A and B (default ReadOnlyLock=true, WithMetadataOnly(true)).
	nodeA, err := reg.UpsertRemoteNode(ctx, RemoteNodeSpec{
		Name:    "Remote Node A",
		BaseURL: "https://node-a.cpa.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := reg.UpsertRemoteNode(ctx, RemoteNodeSpec{
		Name:    "Remote Node B",
		BaseURL: "https://node-b.cpa.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !nodeA.ReadOnlyLock || !nodeB.ReadOnlyLock {
		t.Fatalf("expected remote nodes to default ReadOnlyLock=true: A=%v B=%v", nodeA.ReadOnlyLock, nodeB.ReadOnlyLock)
	}

	keyA, _ := domain.NewManagementKey("synthetic-key-node-a")
	keyB, _ := domain.NewManagementKey("synthetic-key-node-b")

	// Bring Node A online at credentialRevision = 7 and Node B online at credentialRevision = 3.
	sessA, err := reg.ConnectNode(ctx, nodeA.NodeID, keyA, WithInitialCredentialRevision(7))
	if err != nil {
		t.Fatal(err)
	}
	sessB, err := reg.ConnectNode(ctx, nodeB.NodeID, keyB, WithInitialCredentialRevision(3))
	if err != nil {
		t.Fatal(err)
	}

	if !sessA.MetadataOnly() || !sessB.MetadataOnly() {
		t.Fatal("expected remote node sessions enforced WithMetadataOnly(true)")
	}
	if sessA.Coordinator() == sessB.Coordinator() || sessA.QuotaStore() == sessB.QuotaStore() || sessA.CAPStore() == sessB.CAPStore() || sessA.AdminClient() == sessB.AdminClient() {
		t.Fatal("Node A and Node B must own strictly isolated coordinators, clients, and stores")
	}
	if sessA.CredentialRevision() != "7" || sessB.CredentialRevision() != "3" {
		t.Fatalf("unexpected initial revisions: A=%s B=%s", sessA.CredentialRevision(), sessB.CredentialRevision())
	}

	const (
		streamQuota = "quota"
		streamChat  = "chat:conv1:gen1"
	)

	// Drive active streams on Node A (rev 7): quota seq 1..2, chat seq 1..3.
	for range 2 {
		wm, emitErr := reg.EmitFrame(nodeA.NodeID, streamQuota)
		if emitErr != nil || wm.CredentialRevision != "7" {
			t.Fatalf("Node A quota emit failed: wm=%+v err=%v", wm, emitErr)
		}
		if err := reg.AcceptNodeFrame(wm); err != nil {
			t.Fatalf("Node A quota accept failed: %v", err)
		}
	}
	for range 3 {
		wm, emitErr := reg.EmitFrame(nodeA.NodeID, streamChat)
		if emitErr != nil || wm.CredentialRevision != "7" {
			t.Fatalf("Node A chat emit failed: wm=%+v err=%v", wm, emitErr)
		}
		if err := reg.AcceptNodeFrame(wm); err != nil {
			t.Fatalf("Node A chat accept failed: %v", err)
		}
	}

	// Mint late in-flight frames on Node A still stamped with credentialRevision = 7.
	lateAQuotaRev7, err := reg.EmitFrame(nodeA.NodeID, streamQuota)
	if err != nil || lateAQuotaRev7.CredentialRevision != "7" || lateAQuotaRev7.Seq != "3" {
		t.Fatalf("unexpected lateAQuotaRev7: %+v err=%v", lateAQuotaRev7, err)
	}
	lateAChatRev7, err := reg.EmitFrame(nodeA.NodeID, streamChat)
	if err != nil || lateAChatRev7.CredentialRevision != "7" || lateAChatRev7.Seq != "4" {
		t.Fatalf("unexpected lateAChatRev7: %+v err=%v", lateAChatRev7, err)
	}

	// Drive active streams on Node B (rev 3): quota seq 1..4, chat seq 1..5.
	for range 4 {
		wm, emitErr := reg.EmitFrame(nodeB.NodeID, streamQuota)
		if emitErr != nil {
			t.Fatal(emitErr)
		}
		if err := reg.AcceptNodeFrame(wm); err != nil {
			t.Fatal(err)
		}
	}
	for range 5 {
		wm, emitErr := reg.EmitFrame(nodeB.NodeID, streamChat)
		if emitErr != nil {
			t.Fatal(emitErr)
		}
		if err := reg.AcceptNodeFrame(wm); err != nil {
			t.Fatal(err)
		}
	}
	// Mint an in-flight frame on Node B BEFORE bumping Node A.
	inFlightBChat, err := reg.EmitFrame(nodeB.NodeID, streamChat)
	if err != nil || inFlightBChat.Seq != "6" || inFlightBChat.CredentialRevision != "3" {
		t.Fatalf("unexpected inFlightBChat: %+v err=%v", inFlightBChat, err)
	}

	topEpochBefore := reg.TopologyEpoch()
	aMgmtLifeBefore := sessA.Lifetime()
	aInferLifeBefore := sessA.InferenceLifetime()

	bMgmtLifeBefore := sessB.Lifetime()
	bInferLifeBefore := sessB.InferenceLifetime()
	bNodeEpochBefore := sessB.NodeEpoch()
	bCredRevBefore := sessB.CredentialRevision()
	bQuotaWMBefore, err := reg.StreamWatermark(nodeB.NodeID, streamQuota)
	if err != nil || bQuotaWMBefore.Seq != "4" {
		t.Fatalf("unexpected B quota watermark before bump: %+v err=%v", bQuotaWMBefore, err)
	}
	bChatWMBefore, err := reg.StreamWatermark(nodeB.NodeID, streamChat)
	if err != nil || bChatWMBefore.Seq != "5" {
		t.Fatalf("unexpected B chat watermark before bump: %+v err=%v", bChatWMBefore, err)
	}

	// === Bump ONLY Node A credentialRevision: 7 -> 8 ===
	newRevA, ok := reg.BumpCredentialRevision(nodeA.NodeID)
	if !ok || newRevA != "8" || sessA.CredentialRevision() != "8" {
		t.Fatalf("expected Node A credentialRevision bumped 7 -> 8, got ok=%v rev=%q", ok, newRevA)
	}

	// 1) Node A's old inferenceLifetime must be cancelled immediately while management lifetime stays alive.
	if aInferLifeBefore.Err() == nil {
		t.Fatal("expected Node A previous inferenceLifetime cancelled on credentialRevision bump")
	}
	if aMgmtLifeBefore.Err() != nil {
		t.Fatalf("Node A management lifetime must NOT cancel on credentialRevision bump: %v", aMgmtLifeBefore.Err())
	}
	if sessA.InferenceLifetime() == aInferLifeBefore || sessA.InferenceLifetime().Err() != nil {
		t.Fatal("expected fresh live inferenceLifetime installed on Node A")
	}

	// 2) Node A's late rev 7 frames must be 100% rejected across all streams.
	syntheticHighSeqRev7 := lateAChatRev7
	syntheticHighSeqRev7.Seq = "999"
	for _, staleFrame := range []NodeWatermark{lateAQuotaRev7, lateAChatRev7, syntheticHighSeqRev7} {
		if vErr := reg.ValidateWatermark(staleFrame); !errors.Is(vErr, ErrStaleCredentialRevision) {
			t.Fatalf("ValidateWatermark accepted or misclassified stale rev 7 frame %+v: err=%v", staleFrame, vErr)
		}
		if aErr := reg.AcceptNodeFrame(staleFrame); !errors.Is(aErr, ErrStaleCredentialRevision) {
			t.Fatalf("AcceptNodeFrame accepted or misclassified stale rev 7 frame %+v: err=%v", staleFrame, aErr)
		}
	}

	// 3) Node A's rev 8 frames must be accepted cleanly and enforce per-stream seq monotonicity.
	for _, sk := range []string{streamQuota, streamChat} {
		rev8Frame1, emitErr := reg.EmitFrame(nodeA.NodeID, sk)
		if emitErr != nil || rev8Frame1.CredentialRevision != "8" || rev8Frame1.Seq != "1" {
			t.Fatalf("expected Node A rev 8 stream %s to emit Seq=1, got %+v err=%v", sk, rev8Frame1, emitErr)
		}
		if err := reg.ValidateWatermark(rev8Frame1); err != nil {
			t.Fatalf("ValidateWatermark rejected valid Node A rev 8 frame: %v", err)
		}
		if err := reg.AcceptNodeFrame(rev8Frame1); err != nil {
			t.Fatalf("AcceptNodeFrame rejected valid Node A rev 8 frame: %v", err)
		}
		// Duplicate seq on rev 8 must be rejected.
		if dupErr := reg.AcceptNodeFrame(rev8Frame1); !errors.Is(dupErr, ErrStaleStreamSeq) {
			t.Fatalf("expected duplicate rev 8 frame rejected with ErrStaleStreamSeq, got %v", dupErr)
		}
	}

	// 4) Node B (and TopologyEpoch + local node) must experience ZERO resets and ZERO interruptions!
	if reg.TopologyEpoch() != topEpochBefore {
		t.Fatalf("TopologyEpoch mutated on single-node credentialRevision bump: got %s want %s", reg.TopologyEpoch(), topEpochBefore)
	}
	if bMgmtLifeBefore.Err() != nil || bInferLifeBefore.Err() != nil || sessB.InferenceLifetime() != bInferLifeBefore {
		t.Fatal("Node B lifetime or inferenceLifetime was interrupted by Node A credentialRevision bump!")
	}
	if localSess.Lifetime().Err() != nil || localSess.InferenceLifetime().Err() != nil {
		t.Fatal("Local node lifetime was interrupted by Node A credentialRevision bump!")
	}
	if sessB.NodeEpoch() != bNodeEpochBefore || sessB.CredentialRevision() != bCredRevBefore {
		t.Fatalf("Node B epoch/revision changed: got (%s, %s) want (%s, %s)",
			sessB.NodeEpoch(), sessB.CredentialRevision(), bNodeEpochBefore, bCredRevBefore)
	}

	bQuotaWMAfter, err := reg.StreamWatermark(nodeB.NodeID, streamQuota)
	if err != nil || bQuotaWMAfter != bQuotaWMBefore {
		t.Fatalf("Node B quota watermark reset or mutated: got %+v want %+v (err=%v)", bQuotaWMAfter, bQuotaWMBefore, err)
	}
	bChatWMAfter, err := reg.StreamWatermark(nodeB.NodeID, streamChat)
	if err != nil || bChatWMAfter != bChatWMBefore {
		t.Fatalf("Node B chat watermark reset or mutated: got %+v want %+v (err=%v)", bChatWMAfter, bChatWMBefore, err)
	}

	// Node B's pre-bump in-flight chat frame (Seq="6") must be accepted seamlessly!
	if err := reg.AcceptNodeFrame(inFlightBChat); err != nil {
		t.Fatalf("Node B pre-bump in-flight frame rejected: %v", err)
	}
	// Continuing Node B's quota stream must emit Seq="5" (not reset to "1"!) and reject stale Seq="4".
	nextBQuota, err := reg.EmitFrame(nodeB.NodeID, streamQuota)
	if err != nil || nextBQuota.Seq != "5" || nextBQuota.CredentialRevision != "3" {
		t.Fatalf("Node B quota emit sequence was reset! got %+v err=%v", nextBQuota, err)
	}
	staleBQuota := nextBQuota
	staleBQuota.Seq = "4"
	if err := reg.AcceptNodeFrame(staleBQuota); !errors.Is(err, ErrStaleStreamSeq) {
		t.Fatalf("expected Node B stale seq=4 rejected with ErrStaleStreamSeq, got %v", err)
	}
	if err := reg.AcceptNodeFrame(nextBQuota); err != nil {
		t.Fatalf("expected Node B seq=5 accepted, got %v", err)
	}
}

func TestExcludedNodesAndKnownIPsPersistenceAcrossRestart(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	dnsOffline := false
	lookup := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if dnsOffline {
			return nil, errors.New("dns offline")
		}
		if host == "cpa-remote.example.org" {
			return []netip.Addr{
				netip.MustParseAddr("203.0.113.50"),
				netip.MustParseAddr("::ffff:198.51.100.25"),
			}, nil
		}
		return nil, errors.New("nxdomain")
	}

	reg, err := NewNodeRegistry(ctx, store, newRecordingSecretVault(), nil, ports.SystemClock{}, NodeRegistryOptions{
		LookupNetIP: lookup,
	})
	if err != nil {
		t.Fatal(err)
	}

	remoteCfg, err := reg.UpsertRemoteNode(ctx, RemoteNodeSpec{
		Name:    "Primary Remote",
		BaseURL: "https://CPA-REMOTE.example.org:8443/v8/management",
	})
	if err != nil {
		t.Fatal(err)
	}

	ips, err := reg.RefreshNodeKnownIPs(ctx, remoteCfg.NodeID)
	if err != nil || len(ips) != 2 {
		t.Fatalf("RefreshNodeKnownIPs failed: ips=%v err=%v", ips, err)
	}

	// Offline DNS refresh must NOT wipe out last-known CachedIPs.
	dnsOffline = true
	if _, err := reg.RefreshNodeKnownIPs(ctx, remoteCfg.NodeID); err == nil {
		t.Fatal("expected error when DNS is offline")
	}

	excluded := reg.ExcludedNodes()
	if len(excluded) != 1 || excluded[0].Hostname != "cpa-remote.example.org" {
		t.Fatalf("unexpected ExcludedNodes (local node must not appear): %+v", excluded)
	}
	wantAddrs := []netip.Addr{
		netip.MustParseAddr("198.51.100.25"),
		netip.MustParseAddr("203.0.113.50"),
	}
	if !slices.Equal(excluded[0].CachedIPs, wantAddrs) {
		t.Fatalf("CachedIPs = %v, want %v", excluded[0].CachedIPs, wantAddrs)
	}
	reg.Close()

	// Re-open NodeRegistry from SQLite while DNS remains offline -> CachedIPs must survive from DB!
	regRestarted, err := NewNodeRegistry(ctx, store, newRecordingSecretVault(), nil, ports.SystemClock{}, NodeRegistryOptions{
		LookupNetIP: lookup,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer regRestarted.Close()

	excludedAfterRestart := regRestarted.ExcludedNodes()
	if len(excludedAfterRestart) != 1 || excludedAfterRestart[0].Hostname != "cpa-remote.example.org" || !slices.Equal(excludedAfterRestart[0].CachedIPs, wantAddrs) {
		t.Fatalf("ExcludedNodes lost CachedIPs after restart: %+v", excludedAfterRestart)
	}
}

type registryBackedPrefAdapter struct {
	bridge SingleNodePreferencesBridge
}

func (a registryBackedPrefAdapter) Load() (ports.ConnectionPreferences, error) {
	return a.bridge.LegacyPreferencesSnapshot()
}

func (a registryBackedPrefAdapter) Save(p ports.ConnectionPreferences) error {
	return a.bridge.SaveLegacyPreferences(p)
}

func TestSingleNodeManagerCompatibilityBridgeWithMigratedNodeRegistry(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	cfgDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vault := newRecordingSecretVault()
	srv, err := domain.NewCPAServer("https://compat.cpa.example")
	if err != nil {
		t.Fatal(err)
	}
	_ = vault.Put(ports.Management, srv.Identifier(), []byte("synthetic-compat-mgmt"))

	connFile := cfgDir + "/CPAQuota.connection.json"
	writeLegacyPrefsJSON(t, connFile, ports.ConnectionPreferences{Saved: srv.Identifier()})

	migRes, err := MigrateLegacyConnectionFile(ctx, connFile, store, vault)
	if err != nil || migRes.TargetNodeID == "" {
		t.Fatalf("migration failed: res=%+v err=%v", migRes, err)
	}

	httpMock := fake(func(*http.Request) (string, error) { return `[]`, nil })
	reg, err := NewNodeRegistry(ctx, store, vault, httpMock, ports.SystemClock{}, NodeRegistryOptions{
		LookupNetIP: func(_ context.Context, _, _ string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()

	if reg.ActiveNodeID() != migRes.TargetNodeID {
		t.Fatalf("expected ActiveNodeID=%s, got %s", migRes.TargetNodeID, reg.ActiveNodeID())
	}

	m := New(vault, registryBackedPrefAdapter{bridge: reg}, httpMock, ports.SystemClock{})
	m.AttachRegistry(reg)

	snap, err := m.Restore()
	if err != nil || snap.State != "connected" || snap.ServerAddress != srv.Identifier() {
		t.Fatalf("Manager.Restore via NodeRegistry bridge failed: snap=%+v err=%v", snap, err)
	}

	// Verify NodeSession is already online synchronously in NodeRegistry after Manager.Restore
	// and Manager.BumpCredentialRevision propagates cleanly without race.
	sess, ok := reg.Session(migRes.TargetNodeID)
	if !ok || sess == nil {
		t.Fatal("expected NodeSession synchronously online in NodeRegistry after Manager.Restore")
	}
	revBefore := sess.CredentialRevision()
	oldInferLife := sess.InferenceLifetime()

	if !m.BumpCredentialRevision(snap.Epoch) {
		t.Fatal("expected Manager.BumpCredentialRevision to succeed")
	}
	if sess.CredentialRevision() == revBefore || oldInferLife.Err() == nil {
		t.Fatalf("expected Manager.BumpCredentialRevision to advance NodeSession revision (%s -> %s) and retire inferenceLifetime",
			revBefore, sess.CredentialRevision())
	}
}
