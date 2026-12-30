package connection

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"

	_ "modernc.org/sqlite"
)

type recordingSecretVault struct {
	mu              sync.Mutex
	records         map[string][]byte
	putCalls        int
	deleteCalls     int
	nodeSecretPuts  int
	corruptReadback map[string]bool
}

func newRecordingSecretVault() *recordingSecretVault {
	return &recordingSecretVault{
		records:         make(map[string][]byte),
		corruptReadback: make(map[string]bool),
	}
}

func vaultSlotKey(ns ports.Namespace, id string) string {
	return string(ns) + "\x00" + id
}

func (v *recordingSecretVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	raw, ok := v.records[vaultSlotKey(ns, id)]
	if !ok {
		return nil, ports.ErrNotFound
	}
	out := append([]byte(nil), raw...)
	if v.corruptReadback[vaultSlotKey(ns, id)] && len(out) > 0 {
		out[0] ^= 0xff
	}
	return out, nil
}

func (v *recordingSecretVault) Put(ns ports.Namespace, id string, plain []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.putCalls++
	if ns == ports.NodeSecret {
		v.nodeSecretPuts++
	}
	v.records[vaultSlotKey(ns, id)] = append([]byte(nil), plain...)
	return nil
}

func (v *recordingSecretVault) Delete(ns ports.Namespace, id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.deleteCalls++
	k := vaultSlotKey(ns, id)
	if _, ok := v.records[k]; !ok {
		return ports.ErrNotFound
	}
	delete(v.records, k)
	return nil
}

func (v *recordingSecretVault) resetCounters() {
	v.mu.Lock()
	v.putCalls = 0
	v.deleteCalls = 0
	v.nodeSecretPuts = 0
	v.mu.Unlock()
}

func writeLegacyPrefsJSON(t *testing.T, path string, p ports.ConnectionPreferences) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestT11_JournalFirstIdempotentMigration_CrashAfterDBCommitPreservesRotatedSecret(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	cfgDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Mix IDN punycode host + non-ASCII path + legacy /v0/management suffix.
	const rawLegacyURL = "https://xn--r8jz45g.cpa-edge.example:8443/网关/节点A/v0/management"
	srv, err := domain.NewCPAServer(rawLegacyURL)
	if err != nil {
		t.Fatal(err)
	}
	expectedNodeID := DeriveNodeID(srv)
	if expectedNodeID == "" || expectedNodeID == LocalNodeID {
		t.Fatalf("expected deterministic remote-* nodeID, got %q", expectedNodeID)
	}

	vault := newRecordingSecretVault()
	// Case 1: Management secret present, Inference secret absent (ports.ErrNotFound).
	origMgmt := []byte("synthetic-mgmt-secret-v1")
	if err := vault.Put(ports.Management, srv.Identifier(), origMgmt); err != nil {
		t.Fatal(err)
	}
	vault.resetCounters()

	connFile := filepath.Join(cfgDir, "CPAQuota.connection.json")
	rawJSON := writeLegacyPrefsJSON(t, connFile, ports.ConnectionPreferences{
		Saved: rawLegacyURL,
	})

	errSimulatedCrash := errors.New("simulated_crash_after_db_commit_before_rename")
	_, migErr := MigrateLegacyConnectionFileWithOptions(ctx, connFile, store, vault, MigrateOptions{
		Fault: func(fp MigrateFaultPoint) error {
			if fp == FaultAfterJournalCommit {
				return errSimulatedCrash
			}
			return nil
		},
	})
	if !errors.Is(migErr, errSimulatedCrash) {
		t.Fatalf("expected simulated crash error, got %v", migErr)
	}

	// File must still exist (rename has not happened yet).
	if _, statErr := os.Stat(connFile); statErr != nil {
		t.Fatalf("expected %s still present after pre-rename crash: %v", connFile, statErr)
	}
	if _, statErr := os.Stat(connFile + ".migrated"); !os.IsNotExist(statErr) {
		t.Fatalf("expected .migrated absent before recovery, got err=%v", statErr)
	}

	// Verify DB committed both ControlNode (ReadOnlyLock=true) and ControlMigrationJournal (Phase=committed).
	node, err := store.GetControlNode(ctx, expectedNodeID)
	if err != nil {
		t.Fatalf("expected migrated ControlNode committed: %v", err)
	}
	if !node.ReadOnlyLock || node.Kind != NodeKindRemote || !node.Enabled {
		t.Fatalf("unexpected remote ControlNode flags: %+v", node)
	}
	if node.ManagementSecretRef != NodeManagementSecretRef(expectedNodeID) || node.InferenceSecretRef != "" {
		t.Fatalf("unexpected secret refs: mgmt=%q infer=%q", node.ManagementSecretRef, node.InferenceSecretRef)
	}

	canonicalBytes, err := canonicalLegacyPreferencesBytes(ports.ConnectionPreferences{Saved: rawLegacyURL})
	if err != nil {
		t.Fatal(err)
	}
	wantImportID := ComputeMigrationImportID(canonicalBytes)
	journal, err := store.GetControlMigrationJournal(ctx, wantImportID)
	if err != nil {
		t.Fatalf("expected committed migration journal for %s: %v", wantImportID, err)
	}
	if journal.Phase != MigrationPhaseCommitted || journal.TargetNodeID != expectedNodeID || journal.SourceDigest != sha256Hex(rawJSON) {
		t.Fatalf("unexpected journal entry: %+v", journal)
	}

	// Legacy ports.Management slot must remain untouched for 1-release rollback safety.
	legacyMgmt, err := vault.Get(ports.Management, srv.Identifier())
	if err != nil || !bytes.Equal(legacyMgmt, origMgmt) {
		t.Fatalf("legacy Management slot altered: err=%v", err)
	}

	// Simulate user rotating the migrated node's secret in ports.NodeSecret before restart.
	rotatedSecret := []byte("synthetic-user-rotated-mgmt-v2")
	if err := vault.Put(ports.NodeSecret, NodeManagementSecretRef(expectedNodeID), rotatedSecret); err != nil {
		t.Fatal(err)
	}
	vault.resetCounters()

	// Re-run migrator on restart: journal-first check must detect Phase=="committed",
	// perform ZERO vault.Put / vault.Delete calls, preserve rotated secret, and archive .migrated.
	res, err := MigrateLegacyConnectionFile(ctx, connFile, store, vault)
	if err != nil {
		t.Fatalf("recovery migration failed: %v", err)
	}
	if !res.AlreadyCommitted || res.ImportID != wantImportID || res.TargetNodeID != expectedNodeID {
		t.Fatalf("unexpected recovery result: %+v", res)
	}
	if vault.putCalls != 0 || vault.nodeSecretPuts != 0 || vault.deleteCalls != 0 {
		t.Fatalf("expected 0 Vault writes on committed journal recovery, got puts=%d nodePuts=%d deletes=%d",
			vault.putCalls, vault.nodeSecretPuts, vault.deleteCalls)
	}

	gotSecret, err := vault.Get(ports.NodeSecret, NodeManagementSecretRef(expectedNodeID))
	if err != nil || !bytes.Equal(gotSecret, rotatedSecret) {
		t.Fatalf("rotated secret was overwritten or lost! err=%v", err)
	}

	// At most 1 migrated remote node created (built-in "local" + 1 remote node = 2 total).
	allNodes, err := store.ListControlNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	remoteCount := 0
	for _, n := range allNodes {
		if n.Kind == NodeKindRemote {
			remoteCount++
		}
	}
	if remoteCount != 1 {
		t.Fatalf("expected exactly 1 migrated remote node, got %d (%+v)", remoteCount, allNodes)
	}

	if _, err := os.Stat(connFile); !os.IsNotExist(err) {
		t.Fatalf("expected original %s archived away, err=%v", connFile, err)
	}
	archivedBytes, err := os.ReadFile(connFile + ".migrated")
	if err != nil || !bytes.Equal(archivedBytes, rawJSON) {
		t.Fatalf("expected .migrated archive to match source bytes: err=%v", err)
	}
}

func TestT11_BothSecretsPresent_ByteVerificationAndPreCommitRollback(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	cfgDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const rawLegacyURL = "https://dual.cpa-cluster.example/路径/v8/management"
	srv, err := domain.NewCPAServer(rawLegacyURL)
	if err != nil {
		t.Fatal(err)
	}
	nodeID := DeriveNodeID(srv)

	vault := newRecordingSecretVault()
	mgmtSecret := []byte("synthetic-dual-mgmt-key")
	inferSecret := []byte("synthetic-dual-infer-key")
	_ = vault.Put(ports.Management, srv.Identifier(), mgmtSecret)
	_ = vault.Put(ports.Inference, srv.Identifier(), inferSecret)

	connFile := filepath.Join(cfgDir, "CPAQuota.connection.json")
	writeLegacyPrefsJSON(t, connFile, ports.ConnectionPreferences{Saved: address(srv)})

	// 1) Inject readback mismatch on inference NodeSecret -> must fail closed and leave DB/file untouched.
	vault.corruptReadback[vaultSlotKey(ports.NodeSecret, NodeInferenceSecretRef(nodeID))] = true
	if _, err := MigrateLegacyConnectionFile(ctx, connFile, store, vault); err == nil {
		t.Fatal("expected byte-for-byte readback mismatch to fail migration")
	}
	if _, err := store.GetControlNode(ctx, nodeID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("expected no ControlNode persisted on readback verification failure, got %v", err)
	}
	if _, err := os.Stat(connFile); err != nil {
		t.Fatalf("expected legacy JSON untouched on failure: %v", err)
	}
	if _, err := vault.Get(ports.NodeSecret, NodeManagementSecretRef(nodeID)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected pre-commit NodeSecret write rolled back, got %v", err)
	}

	// 2) Clear corruption and run clean migration with both secrets present.
	delete(vault.corruptReadback, vaultSlotKey(ports.NodeSecret, NodeInferenceSecretRef(nodeID)))
	res, err := MigrateLegacyConnectionFile(ctx, connFile, store, vault)
	if err != nil {
		t.Fatalf("expected clean dual-secret migration, got %v", err)
	}
	if res.TargetNodeID != nodeID || res.AlreadyCommitted || res.Skipped {
		t.Fatalf("unexpected migration result: %+v", res)
	}

	node, err := store.GetControlNode(ctx, nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.ManagementSecretRef != NodeManagementSecretRef(nodeID) || node.InferenceSecretRef != NodeInferenceSecretRef(nodeID) || !node.ReadOnlyLock {
		t.Fatalf("unexpected migrated node: %+v", node)
	}
	gotMgmt, err := vault.Get(ports.NodeSecret, node.ManagementSecretRef)
	if err != nil || !bytes.Equal(gotMgmt, mgmtSecret) {
		t.Fatalf("mgmt NodeSecret mismatch: err=%v", err)
	}
	gotInfer, err := vault.Get(ports.NodeSecret, node.InferenceSecretRef)
	if err != nil || !bytes.Equal(gotInfer, inferSecret) {
		t.Fatalf("infer NodeSecret mismatch: err=%v", err)
	}
	// Original legacy Vault slots remain intact for 1-release safe rollback.
	if legacyInfer, err := vault.Get(ports.Inference, srv.Identifier()); err != nil || !bytes.Equal(legacyInfer, inferSecret) {
		t.Fatalf("expected legacy Inference slot preserved for rollback: err=%v", err)
	}
}

func TestT11_InterruptedErase_DoesNotResurrectPendingNodes(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	cfgDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	srvA, err := domain.NewCPAServer("https://pending-a.cpa.example/v0/management")
	if err != nil {
		t.Fatal(err)
	}
	srvB, err := domain.NewCPAServer("https://pending-b.cpa.example")
	if err != nil {
		t.Fatal(err)
	}

	vault := newRecordingSecretVault()
	_ = vault.Put(ports.Management, srvA.Identifier(), []byte("leftover-mgmt-a"))
	_ = vault.Put(ports.Inference, srvA.Identifier(), []byte("leftover-infer-a"))
	_ = vault.Put(ports.Management, srvB.Identifier(), []byte("leftover-mgmt-b"))
	vault.resetCounters()

	connFile := filepath.Join(cfgDir, "CPAQuota.connection.json")
	writeLegacyPrefsJSON(t, connFile, ports.ConnectionPreferences{
		Saved:   "",
		Pending: []string{address(srvA), address(srvB)},
	})

	res, err := MigrateLegacyConnectionFile(ctx, connFile, store, vault)
	if err != nil {
		t.Fatalf("interrupted erase migration failed: %v", err)
	}
	if !res.InterruptedErase || res.TargetNodeID != "" {
		t.Fatalf("unexpected interrupted-erase result: %+v", res)
	}
	if vault.nodeSecretPuts != 0 {
		t.Fatalf("expected 0 NodeSecret writes on interrupted erase, got %d", vault.nodeSecretPuts)
	}

	// Verify zero pending nodes were resurrected into control_nodes.
	nodes, err := store.ListControlNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != LocalNodeID {
		t.Fatalf("interrupted erase resurrected a node! nodes=%+v", nodes)
	}

	// Verify leftover legacy Vault slots for Pending servers were cleaned.
	for _, srv := range []domain.CPAServer{srvA, srvB} {
		for _, ns := range []ports.Namespace{ports.Management, ports.Inference} {
			if _, getErr := vault.Get(ns, srv.Identifier()); !errors.Is(getErr, ports.ErrNotFound) {
				t.Fatalf("expected legacy %s slot for %s cleaned, got %v", ns, srv.Identifier(), getErr)
			}
		}
	}

	journal, err := store.GetControlMigrationJournal(ctx, res.ImportID)
	if err != nil || journal.Phase != MigrationPhaseCommitted || journal.TargetNodeID != "" {
		t.Fatalf("expected committed empty-target journal, got %+v (err=%v)", journal, err)
	}
	if _, err := os.Stat(connFile + ".migrated"); err != nil {
		t.Fatalf("expected .migrated archived after interrupted-erase cleanup: %v", err)
	}
}
