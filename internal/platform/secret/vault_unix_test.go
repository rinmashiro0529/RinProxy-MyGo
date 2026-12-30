//go:build darwin || linux

package secret

import (
	"bytes"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"cpa-quota-mygo/internal/core/ports"
)

const testMissingEntitlementStatus = int32(-34018)

func randomKeyBytes(t *testing.T, n int) []byte {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("rand.Read(%d): %v", n, err)
	}
	return buf
}

func TestUnixVaultLockedKEKZeroesOnRelease(t *testing.T) {
	raw := randomKeyBytes(t, 32)
	kek, err := newLockedKEK(raw)
	if err != nil {
		t.Fatalf("newLockedKEK failed: %v", err)
	}
	if !bytes.Equal(kek.buf, raw) {
		t.Fatal("lockedKEK buffer content mismatch")
	}
	bufAlias := kek.buf
	kek.Release()
	if !bytes.Equal(bufAlias, make([]byte, 32)) {
		t.Fatalf("expected lockedKEK buffer cleared to all zeros on Release, got %x", bufAlias)
	}
}

func TestUnixVaultArgon2idRoundTripWrongPassphraseAndSymlinkGates(t *testing.T) {
	t.Setenv("CPA_VAULT_KEY_FILE", "")
	t.Setenv("CPA_VAULT_PASSPHRASE", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	vaultDir := filepath.Join(t.TempDir(), "argon-vault")

	// On darwin, force -34018 so Argon2id fallback path is deterministically exercised
	// whether the test binary is signed or unsigned.
	hookMissingEntitlement := func(string) ([]byte, int32, error) {
		return nil, testMissingEntitlementStatus, ErrStorageUnavailable
	}

	// 1) Zero KEK sources -> strictly Fail-Closed ErrStorageUnavailable (zero files created).
	noKEKStore := Store{
		Dir:           vaultDir,
		nativeKEKHook: hookMissingEntitlement,
	}
	if err := noKEKStore.Put(ports.Management, "srv-1", []byte("top-secret")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable with zero KEK sources, got %v", err)
	}
	if _, err := noKEKStore.Get(ports.Management, "srv-1"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected Get ErrStorageUnavailable with zero KEK sources, got %v", err)
	}
	if _, err := os.Lstat(vaultDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed store open should not create unprotected vault dir, lstat err=%v", err)
	}

	// 2) Valid Argon2id passphrase round-trip across all 7 namespaces + 0600 kek.salt check.
	rightPass := []byte("correct-argon2id-master-passphrase-2026")
	storeRight := Store{
		Dir: vaultDir,
		PassphraseProvider: func() ([]byte, error) {
			// Return shared backing slice to verify Store never mutates caller buffer.
			return rightPass, nil
		},
		nativeKEKHook: hookMissingEntitlement,
	}

	allNamespaces := []ports.Namespace{
		ports.Management,
		ports.Inference,
		ports.Search,
		ports.FlightDEK,
		ports.NodeSecret,
		ports.SubAuth,
		ports.MCPAuth,
	}
	for _, ns := range allNamespaces {
		payload := []byte("secret-for-" + string(ns))
		if err := storeRight.Put(ns, "id-alpha", payload); err != nil {
			t.Fatalf("Put(%s) failed: %v", ns, err)
		}
		got, err := storeRight.Get(ns, "id-alpha")
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("Get(%s) mismatch: got=%q err=%v", ns, got, err)
		}
	}

	// Verify vault dir is 0700 and kek.salt is 16 bytes with 0600 mode.
	dirInfo, err := os.Lstat(vaultDir)
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 vault dir, got mode=%v err=%v", dirInfo.Mode(), err)
	}
	saltPath := filepath.Join(vaultDir, kekSaltFileName)
	saltInfo, err := os.Lstat(saltPath)
	if err != nil || saltInfo.Mode().Perm() != 0o600 || saltInfo.Size() != kekSaltBytes {
		t.Fatalf("expected 16B 0600 kek.salt, got size=%d mode=%v err=%v", saltInfo.Size(), saltInfo.Mode(), err)
	}

	// 3) Wrong Argon2id passphrase -> strictly ErrDecryptFailed.
	storeWrong := Store{
		Dir: vaultDir,
		PassphraseProvider: func() ([]byte, error) {
			return []byte("wrong-master-passphrase"), nil
		},
		nativeKEKHook: hookMissingEntitlement,
	}
	if _, err := storeWrong.Get(ports.Management, "id-alpha"); !errors.Is(err, ports.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed with wrong passphrase, got %v", err)
	}

	// 4) Cross-namespace ciphertext transplant (AAD(ns, id) binding) -> ErrDecryptFailed.
	srcPath, _, err := recordLocation(vaultDir, ports.Management, "id-alpha")
	if err != nil {
		t.Fatal(err)
	}
	dstPath, _, err := recordLocation(vaultDir, ports.MCPAuth, "id-transplanted")
	if err != nil {
		t.Fatal(err)
	}
	rawCipher, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawCipher, []byte("secret-for-")) {
		t.Fatal("ciphertext leaked plaintext on disk")
	}
	if err := os.WriteFile(dstPath, rawCipher, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := storeRight.Get(ports.MCPAuth, "id-transplanted"); !errors.Is(err, ports.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed on cross-namespace AAD mismatch, got %v", err)
	}

	// 5) Record file permission widened to 0644 -> ErrStorageUnavailable.
	if err := os.Chmod(dstPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := storeRight.Get(ports.MCPAuth, "id-transplanted"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on 0644 record file, got %v", err)
	}
	_ = os.Remove(dstPath)

	// 6) Symlink secret record (both live target and dangling target) -> ErrStorageUnavailable.
	symRecPath, _, err := recordLocation(vaultDir, ports.SubAuth, "symlink-target")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srcPath, symRecPath); err != nil {
		t.Fatalf("os.Symlink record: %v", err)
	}
	if _, err := storeRight.Get(ports.SubAuth, "symlink-target"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on symlink secret record Get, got %v", err)
	}
	if err := storeRight.Put(ports.SubAuth, "symlink-target", []byte("blocked")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on symlink secret record Put, got %v", err)
	}
	if err := storeRight.Delete(ports.SubAuth, "symlink-target"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on symlink secret record Delete, got %v", err)
	}
	_ = os.Remove(symRecPath)

	danglingRecPath, _, err := recordLocation(vaultDir, ports.SubAuth, "dangling-symlink")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(vaultDir, "does-not-exist.bin"), danglingRecPath); err != nil {
		t.Fatal(err)
	}
	if _, err := storeRight.Get(ports.SubAuth, "dangling-symlink"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on dangling symlink record, got %v", err)
	}
	_ = os.Remove(danglingRecPath)

	// 7) Symlink vault directory & 0755 unsafe pre-existing vault directory -> ErrStorageUnavailable.
	symVaultDir := filepath.Join(t.TempDir(), "symlink-vault-dir")
	if err := os.Symlink(vaultDir, symVaultDir); err != nil {
		t.Fatal(err)
	}
	symDirStore := Store{
		Dir:                symVaultDir,
		PassphraseProvider: storeRight.PassphraseProvider,
		nativeKEKHook:      hookMissingEntitlement,
	}
	if _, err := symDirStore.Get(ports.Management, "id-alpha"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on symlink vault dir, got %v", err)
	}

	wideVaultDir := filepath.Join(t.TempDir(), "wide-0755-vault")
	if err := os.Mkdir(wideVaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wideVaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wideDirStore := Store{
		Dir:                wideVaultDir,
		PassphraseProvider: storeRight.PassphraseProvider,
		nativeKEKHook:      hookMissingEntitlement,
	}
	if err := wideDirStore.Put(ports.Management, "id-alpha", []byte("no")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on 0755 pre-existing vault dir, got %v", err)
	}
}

func TestUnixVaultNativeKEKAndPlatformSecurityGates(t *testing.T) {
	t.Setenv("CPA_VAULT_KEY_FILE", "")
	t.Setenv("CPA_VAULT_PASSPHRASE", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")

	// Native OS credential store hook (Keychain on darwin, libsecret on linux) round-trip.
	nativeKEK := randomKeyBytes(t, 32)
	nativeVaultDir := filepath.Join(t.TempDir(), "native-vault")
	nativeStore := Store{
		Dir: nativeVaultDir,
		nativeKEKHook: func(string) ([]byte, int32, error) {
			return append([]byte(nil), nativeKEK...), 0, nil
		},
	}
	if err := nativeStore.Put(ports.MCPAuth, "mcp-github", []byte("ghp_mock_token_value")); err != nil {
		t.Fatalf("nativeStore.Put failed: %v", err)
	}
	got, err := nativeStore.Get(ports.MCPAuth, "mcp-github")
	if err != nil || string(got) != "ghp_mock_token_value" {
		t.Fatalf("nativeStore.Get mismatch: got=%q err=%v", got, err)
	}
	if err := nativeStore.Delete(ports.MCPAuth, "mcp-github"); err != nil {
		t.Fatalf("nativeStore.Delete failed: %v", err)
	}
	if _, err := nativeStore.Get(ports.MCPAuth, "mcp-github"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after Delete, got %v", err)
	}

	if runtime.GOOS == "darwin" {
		// On macOS: non -34018 Keychain error MUST NOT fall back to Argon2id even if passphrase is set.
		nonEntitlementStore := Store{
			Dir: filepath.Join(t.TempDir(), "darwin-strict"),
			PassphraseProvider: func() ([]byte, error) {
				return []byte("passphrase-should-not-bypass-locked-keychain"), nil
			},
			nativeKEKHook: func(string) ([]byte, int32, error) {
				return nil, -25308, ErrStorageUnavailable // errSecInteractionNotAllowed
			},
		}
		if err := nonEntitlementStore.Put(ports.Management, "k1", []byte("v1")); !errors.Is(err, ports.ErrStorageUnavailable) {
			t.Fatalf("expected ErrStorageUnavailable on non-34018 Keychain error, got %v", err)
		}
		return
	}

	// Linux-specific CPA_VAULT_KEY_FILE priority & Fail-Closed security gates.
	tmp := t.TempDir()
	validKeyPath := filepath.Join(tmp, "valid-0600.key")
	validKey := randomKeyBytes(t, 32)
	if err := os.WriteFile(validKeyPath, validKey, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(validKeyPath, 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) Valid 0600 keyfile takes strict priority over Argon2id & libsecret, and 0400 also works.
	keyFileVault := filepath.Join(tmp, "linux-keyfile-vault")
	t.Setenv("CPA_VAULT_KEY_FILE", validKeyPath)
	t.Setenv("CPA_VAULT_PASSPHRASE", "ignored-when-valid-keyfile-configured")

	linuxStore := Store{
		Dir: keyFileVault,
		nativeKEKHook: func(string) ([]byte, int32, error) {
			t.Fatal("Priority 3 libsecret must not be called when Priority 1 CPA_VAULT_KEY_FILE is set")
			return nil, -1, ErrStorageUnavailable
		},
	}
	if err := linuxStore.Put(ports.NodeSecret, "node-eu-1", []byte("edge-secret-payload")); err != nil {
		t.Fatalf("0600 keyfile Put failed: %v", err)
	}
	if err := os.Chmod(validKeyPath, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(validKeyPath, 0o600) })

	// Change passphrase to verify keyfile (not passphrase) encrypted the record.
	t.Setenv("CPA_VAULT_PASSPHRASE", "different-passphrase")
	gotNode, err := linuxStore.Get(ports.NodeSecret, "node-eu-1")
	if err != nil || string(gotNode) != "edge-secret-payload" {
		t.Fatalf("0400 keyfile Get mismatch: got=%q err=%v", gotNode, err)
	}

	// Real AEADEnvelope integration on top of keyfile-backed Linux SecretStore.
	env := NewAEADEnvelope(linuxStore)
	if !env.Available() {
		t.Fatal("expected AEADEnvelope available on valid 0400 keyfile store")
	}
	aad := ports.AEADRecordAAD{RequestID: "req-1", VirtualKeyID: "vk-1", DEKGeneration: 1, ExpiresAtMs: 9999999}
	gen, ct, err := env.Seal(aad, []byte("flight-frame"))
	if err != nil {
		t.Fatalf("AEADEnvelope.Seal: %v", err)
	}
	opened, err := env.Open(gen, aad, ct)
	if err != nil || string(opened) != "flight-frame" {
		t.Fatalf("AEADEnvelope.Open: got=%q err=%v", opened, err)
	}

	// 2) 0644 keyfile -> MUST 100% reject with ErrStorageUnavailable (never fall through to passphrase or libsecret!).
	bad0644Path := filepath.Join(tmp, "bad-0644.key")
	if err := os.WriteFile(bad0644Path, validKey, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bad0644Path, 0o644); err != nil {
		t.Fatal(err)
	}
	fallbackStoreWithAllFallbacks := Store{
		Dir: keyFileVault,
		PassphraseProvider: func() ([]byte, error) {
			return []byte("fallback-passphrase-must-not-be-used"), nil
		},
		nativeKEKHook: func(string) ([]byte, int32, error) {
			return append([]byte(nil), validKey...), 0, nil
		},
	}

	t.Setenv("CPA_VAULT_KEY_FILE", bad0644Path)
	if _, err := fallbackStoreWithAllFallbacks.Get(ports.NodeSecret, "node-eu-1"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on 0644 keyfile, got %v", err)
	}
	if err := fallbackStoreWithAllFallbacks.Put(ports.NodeSecret, "node-eu-2", []byte("no")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected Put ErrStorageUnavailable on 0644 keyfile, got %v", err)
	}

	// 3) 0660 group-readable/writable keyfile -> ErrStorageUnavailable.
	bad0660Path := filepath.Join(tmp, "bad-0660.key")
	if err := os.WriteFile(bad0660Path, validKey, 0o660); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bad0660Path, 0o660); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPA_VAULT_KEY_FILE", bad0660Path)
	if _, err := fallbackStoreWithAllFallbacks.Get(ports.NodeSecret, "node-eu-1"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on 0660 keyfile, got %v", err)
	}

	// 4) Symlink keyfile (pointing to a valid 0400 keyfile!) -> ErrStorageUnavailable.
	symKeyPath := filepath.Join(tmp, "symlink.key")
	if err := os.Symlink(validKeyPath, symKeyPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPA_VAULT_KEY_FILE", symKeyPath)
	if _, err := fallbackStoreWithAllFallbacks.Get(ports.NodeSecret, "node-eu-1"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on symlink keyfile, got %v", err)
	}

	// 5) Short (<32B) and low-entropy (32 zero bytes) keyfiles -> ErrStorageUnavailable.
	shortKeyPath := filepath.Join(tmp, "short.key")
	if err := os.WriteFile(shortKeyPath, randomKeyBytes(t, 31), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPA_VAULT_KEY_FILE", shortKeyPath)
	if _, err := linuxStore.Get(ports.NodeSecret, "node-eu-1"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on 31B keyfile, got %v", err)
	}

	lowEntropyPath := filepath.Join(tmp, "zeros.key")
	if err := os.WriteFile(lowEntropyPath, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CPA_VAULT_KEY_FILE", lowEntropyPath)
	if _, err := linuxStore.Get(ports.NodeSecret, "node-eu-1"); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on all-zero low-entropy keyfile, got %v", err)
	}

	// 6) Wrong UID (Uid != os.Getuid()) -> ErrStorageUnavailable.
	t.Setenv("CPA_VAULT_KEY_FILE", validKeyPath)
	origUIDFn := currentUID
	currentUID = func() int { return origUIDFn() + 1 }
	defer func() { currentUID = origUIDFn }()

	freshDir := filepath.Join(tmp, "uid-mismatch-vault")
	uidStore := Store{Dir: freshDir}
	if err := uidStore.Put(ports.NodeSecret, "node-eu-1", []byte("blocked")); !errors.Is(err, ports.ErrStorageUnavailable) {
		t.Fatalf("expected ErrStorageUnavailable on wrong keyfile UID, got %v", err)
	}
}
