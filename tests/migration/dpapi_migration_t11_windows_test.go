//go:build windows

package migration_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/platform/secret"

	_ "modernc.org/sqlite"
)

func TestT11_Win32DPAPI_CrashAfterDBCommitPreservesRotatedSecret(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	cfgDir := t.TempDir()

	store, err := storage.Open(ctx, dataDir, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	vault := secret.Store{Dir: filepath.Join(cfgDir, "CPAQuota.vault")}

	const rawLegacyURL = "https://xn--r8jz45g.cpa-dpapi.example:8443/网关/节点DPAPI/v0/management"
	srv, err := domain.NewCPAServer(rawLegacyURL)
	if err != nil {
		t.Fatal(err)
	}
	nodeID := connection.DeriveNodeID(srv)

	origMgmt := []byte("dpapi-legacy-mgmt-v1")
	if err := vault.Put(ports.Management, srv.Identifier(), origMgmt); err != nil {
		t.Fatalf("Win32 DPAPI Put Management failed: %v", err)
	}

	connFile := filepath.Join(cfgDir, "CPAQuota.connection.json")
	rawJSON, err := json.MarshalIndent(ports.ConnectionPreferences{Saved: rawLegacyURL}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(connFile, rawJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	errCrash := errors.New("simulated_win32_crash_after_journal_commit")
	_, migErr := connection.MigrateLegacyConnectionFileWithOptions(ctx, connFile, store, vault, connection.MigrateOptions{
		Fault: func(fp connection.MigrateFaultPoint) error {
			if fp == connection.FaultAfterJournalCommit {
				return errCrash
			}
			return nil
		},
	})
	if !errors.Is(migErr, errCrash) {
		t.Fatalf("expected simulated crash error, got %v", migErr)
	}

	// Simulate user rotating the node management key in real Win32 DPAPI Vault before restart.
	rotatedMgmt := []byte("dpapi-user-rotated-mgmt-v2-must-not-rollback")
	mgmtRef := connection.NodeManagementSecretRef(nodeID)
	if err := vault.Put(ports.NodeSecret, mgmtRef, rotatedMgmt); err != nil {
		t.Fatalf("Win32 DPAPI Put rotated NodeSecret failed: %v", err)
	}

	// Restart recovery: journal already 'committed', must NOT overwrite rotated Win32 DPAPI secret.
	res, err := connection.MigrateLegacyConnectionFile(ctx, connFile, store, vault)
	if err != nil {
		t.Fatalf("restart recovery migration failed: %v", err)
	}
	if !res.AlreadyCommitted {
		t.Fatalf("expected AlreadyCommitted=true on restart recovery, got %+v", res)
	}

	gotSecret, err := vault.Get(ports.NodeSecret, mgmtRef)
	if err != nil {
		t.Fatalf("Win32 DPAPI Get NodeSecret failed: %v", err)
	}
	if !bytes.Equal(gotSecret, rotatedMgmt) {
		t.Fatalf("Win32 DPAPI secret rolled back! got %q, want %q", string(gotSecret), string(rotatedMgmt))
	}

	// Legacy DPAPI slot remains intact for 1-cycle rollback safety.
	gotLegacy, err := vault.Get(ports.Management, srv.Identifier())
	if err != nil || !bytes.Equal(gotLegacy, origMgmt) {
		t.Fatalf("expected legacy DPAPI slot preserved, got %q (err=%v)", string(gotLegacy), err)
	}

	if _, err := os.Stat(connFile + ".migrated"); err != nil {
		t.Fatalf("expected .migrated file archived: %v", err)
	}
	if _, err := os.Stat(connFile); !os.IsNotExist(err) {
		t.Fatalf("expected original connection file archived away, stat err=%v", err)
	}

	nodes, err := store.ListControlNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	remoteCount := 0
	for _, n := range nodes {
		if n.Kind == "remote" {
			remoteCount++
		}
	}
	if remoteCount != 1 {
		t.Fatalf("expected exactly 1 migrated remote node, got %d", remoteCount)
	}
}
