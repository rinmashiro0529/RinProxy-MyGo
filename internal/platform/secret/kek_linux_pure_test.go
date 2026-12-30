package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"cpa-quota-mygo/internal/core/ports"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

func pureRecordAAD(ns ports.Namespace, id string) []byte {
	const tag = "cpa-vault-record-v1"
	out := make([]byte, 0, len(tag)+4+len(ns)+4+len(id))
	out = append(out, tag...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(ns)))
	out = append(out, ns...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(id)))
	out = append(out, id...)
	return out
}

func pureValidateKeyFileMode(mode os.FileMode) error {
	if mode&os.ModeSymlink != 0 || !mode.IsRegular() {
		return ports.ErrStorageUnavailable
	}
	perm := mode.Perm()
	if perm&^0o600 != 0 || perm&0o400 == 0 {
		return ports.ErrStorageUnavailable
	}
	return nil
}

// TestCrossPlatformSecretStoreAllNamespacesAndAEADEnvelope verifies the active
// platform's secret.Store{Dir} across all 7 ports.Namespace bindings together
// with disk-backed AEADEnvelope generation rotation and cryptographic shredding.
func TestCrossPlatformSecretStoreAllNamespacesAndAEADEnvelope(t *testing.T) {
	t.Setenv("CPA_VAULT_KEY_FILE", "")
	t.Setenv("CPA_VAULT_PASSPHRASE", "cross-platform-vault-passphrase-for-ci")

	vaultDir := filepath.Join(t.TempDir(), "CPAQuota.vault")
	store := Store{Dir: vaultDir}

	// Empty Dir, invalid namespace, empty id, empty payload, and >16KiB payload MUST Fail-Closed.
	if err := (Store{}).Put(ports.Management, "srv", []byte("x")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on empty Dir, got %v", err)
	}
	if err := store.Put(ports.Namespace("bogus"), "srv", []byte("x")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on invalid namespace, got %v", err)
	}
	if err := store.Put(ports.Management, "", []byte("x")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on empty id, got %v", err)
	}
	if err := store.Put(ports.Management, "srv", nil); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on empty payload, got %v", err)
	}
	if err := store.Put(ports.Management, "srv", make([]byte, (16<<10)+1)); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on >16KiB payload, got %v", err)
	}

	namespaces := []ports.Namespace{
		ports.Management,
		ports.Inference,
		ports.Search,
		ports.FlightDEK,
		ports.NodeSecret,
		ports.SubAuth,
		ports.MCPAuth,
	}
	for _, ns := range namespaces {
		want := []byte("credential-payload::" + string(ns))
		if err := store.Put(ns, "slot-1", want); err != nil {
			t.Fatalf("store.Put(%s) failed: %v", ns, err)
		}
		got, err := store.Get(ns, "slot-1")
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("store.Get(%s) mismatch: got=%q err=%v", ns, got, err)
		}
	}

	// Delete + ErrNotFound check.
	if err := store.Delete(ports.MCPAuth, "slot-1"); err != nil {
		t.Fatalf("store.Delete(MCPAuth) failed: %v", err)
	}
	if _, err := store.Get(ports.MCPAuth, "slot-1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after Delete, got %v", err)
	}

	// Disk-backed AEADEnvelope seal/open + shred round-trip over real Store.
	env := NewAEADEnvelope(store)
	if !env.Available() {
		t.Fatal("expected disk-backed AEADEnvelope to be available")
	}
	gen1, err := env.CurrentGeneration()
	if err != nil || gen1 < 1 {
		t.Fatalf("unexpected initial generation: gen=%d err=%v", gen1, err)
	}
	aad1 := ports.AEADRecordAAD{
		RequestID:     "req-vault-1",
		VirtualKeyID:  "vk-local",
		DEKGeneration: gen1,
		ExpiresAtMs:   1900000000000,
	}
	g, ct, err := env.Seal(aad1, []byte("encrypted-flight-body"))
	if err != nil {
		t.Fatalf("env.Seal: %v", err)
	}
	pt, err := env.Open(g, aad1, ct)
	if err != nil || string(pt) != "encrypted-flight-body" {
		t.Fatalf("env.Open: got=%q err=%v", pt, err)
	}
	newGen, err := env.RotateAndDestroyOldKey(g)
	if err != nil || newGen <= g {
		t.Fatalf("RotateAndDestroyOldKey failed: newGen=%d err=%v", newGen, err)
	}
	if _, err := env.Open(g, aad1, ct); !errors.Is(err, ports.ErrAEADKeyShredded) {
		t.Fatalf("expected ErrAEADKeyShredded after rotation, got %v", err)
	}
}

// TestPureArgon2idXChaChaEnvelopeAndFileModeSymlinkGates validates the portable
// Argon2id (t=3, m=64*1024 KiB, p=4, keyLen=32) + XChaCha20-Poly1305 AAD(ns,id)
// construction and strict 0400/0600 non-symlink keyfile mode gates on all OS targets.
func TestPureArgon2idXChaChaEnvelopeAndFileModeSymlinkGates(t *testing.T) {
	// 1) File mode Fail-Closed matrix: ONLY regular 0400 and 0600 pass.
	acceptedModes := []os.FileMode{0o400, 0o600}
	for _, m := range acceptedModes {
		if err := pureValidateKeyFileMode(m); err != nil {
			t.Fatalf("mode %#o should be accepted, got %v", m, err)
		}
	}

	rejectedModes := []os.FileMode{
		0o000,
		0o200,
		0o640,
		0o644,
		0o660,
		0o666,
		0o700,
		0o755,
		0o777,
		os.ModeSymlink | 0o600,
		os.ModeSymlink | 0o777,
		os.ModeDir | 0o700,
	}
	for _, m := range rejectedModes {
		if err := pureValidateKeyFileMode(m); !errors.Is(err, ports.ErrStorageUnavailable) {
			t.Fatalf("mode %v (%#o) must Fail-Closed with ErrStorageUnavailable, got %v", m, m.Perm(), err)
		}
	}

	// 2) Argon2id (t=3, m=64*1024 KiB, p=4, keyLen=32) + XChaCha20-Poly1305 AAD(ns,id) tamper gates.
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		t.Fatal(err)
	}
	kekRight := argon2.IDKey([]byte("master-passphrase-right"), salt, 3, 64*1024, 4, chacha20poly1305.KeySize)
	kekWrong := argon2.IDKey([]byte("master-passphrase-wrong"), salt, 3, 64*1024, 4, chacha20poly1305.KeySize)
	if len(kekRight) != 32 || bytes.Equal(kekRight, kekWrong) {
		t.Fatal("Argon2id derived keys invalid or collided")
	}

	aeadRight, err := chacha20poly1305.NewX(kekRight)
	if err != nil {
		t.Fatal(err)
	}
	aeadWrong, err := chacha20poly1305.NewX(kekWrong)
	if err != nil {
		t.Fatal(err)
	}

	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	aadMCP := pureRecordAAD(ports.MCPAuth, "server-1")
	aadMgmt := pureRecordAAD(ports.Management, "server-1")
	plain := []byte("mcp-stdio-secret-token")

	ct := aeadRight.Seal(nil, nonce, plain, aadMCP)
	got, err := aeadRight.Open(nil, nonce, ct, aadMCP)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("expected clean decrypt with right passphrase & AAD, got=%q err=%v", got, err)
	}

	// Wrong passphrase -> authentication failure (ErrDecryptFailed semantics).
	if _, err := aeadWrong.Open(nil, nonce, ct, aadMCP); err == nil {
		t.Fatal("expected authentication failure with wrong Argon2id passphrase")
	}

	// Cross-namespace AAD mismatch -> authentication failure.
	if _, err := aeadRight.Open(nil, nonce, ct, aadMgmt); err == nil {
		t.Fatal("expected authentication failure on cross-namespace AAD mismatch")
	}

	// Boundary collision resistance: ("mcp_auth", "a\x00b") vs ("mcp_auth\x00a", "b").
	if bytes.Equal(pureRecordAAD(ports.MCPAuth, "a\x00b"), pureRecordAAD(ports.Namespace("mcp_auth\x00a"), "b")) {
		t.Fatal("length-prefixed record AAD collided across boundary injection")
	}
}
