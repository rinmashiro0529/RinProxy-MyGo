package secret

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"cpa-quota-mygo/internal/core/ports"
)

type memVaultStore struct {
	mu           sync.Mutex
	unavailable  bool
	failDeleteID string
	ghostReadID  string
	records      map[string][]byte
}

func newMemVaultStore() *memVaultStore {
	return &memVaultStore{records: make(map[string][]byte)}
}

func (m *memVaultStore) key(ns ports.Namespace, id string) string {
	return string(ns) + "\x00" + id
}

func (m *memVaultStore) Get(ns ports.Namespace, id string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return nil, ports.ErrStorageUnavailable
	}
	if m.ghostReadID != "" && id == m.ghostReadID {
		return make([]byte, 32), nil
	}
	v, ok := m.records[m.key(ns, id)]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memVaultStore) Put(ns ports.Namespace, id string, plain []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable || len(plain) == 0 {
		return ports.ErrStorageUnavailable
	}
	m.records[m.key(ns, id)] = append([]byte(nil), plain...)
	return nil
}

func (m *memVaultStore) Delete(ns ports.Namespace, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unavailable {
		return ports.ErrStorageUnavailable
	}
	if m.failDeleteID != "" && id == m.failDeleteID {
		return errors.New("simulated delete io error")
	}
	k := m.key(ns, id)
	if _, ok := m.records[k]; !ok {
		return ports.ErrNotFound
	}
	delete(m.records, k)
	return nil
}

func TestAEADEnvelopeSealOpenAndAADValidation(t *testing.T) {
	store := newMemVaultStore()
	env := NewAEADEnvelope(store)
	if !env.Available() {
		t.Fatal("expected AEADEnvelope to be available")
	}
	gen, err := env.CurrentGeneration()
	if err != nil || gen != 1 {
		t.Fatalf("expected initial generation 1, got %d (%v)", gen, err)
	}

	// Reject invalid structured AAD on Seal and Open.
	badAADs := []ports.AEADRecordAAD{
		{},
		{RequestID: "", VirtualKeyID: "vk-1", DEKGeneration: 1, ExpiresAtMs: 1000},
		{RequestID: "req-1", VirtualKeyID: "vk-1", DEKGeneration: 0, ExpiresAtMs: 1000},
		{RequestID: "req-1", VirtualKeyID: "vk-1", DEKGeneration: 1, ExpiresAtMs: 0},
		{RequestID: "req-1", VirtualKeyID: "vk-1", DEKGeneration: 1, ExpiresAtMs: -5},
	}
	for i, bad := range badAADs {
		if _, _, err := env.Seal(bad, []byte("secret")); !errors.Is(err, ports.ErrAEADInvalidAAD) {
			t.Fatalf("case %d: expected ErrAEADInvalidAAD on Seal, got %v", i, err)
		}
		if _, err := env.Open(1, bad, make([]byte, 64)); !errors.Is(err, ports.ErrAEADInvalidAAD) {
			t.Fatalf("case %d: expected ErrAEADInvalidAAD on Open, got %v", i, err)
		}
	}

	aad := ports.AEADRecordAAD{
		RequestID:     "req-alpha",
		VirtualKeyID:  "vk-local",
		DEKGeneration: gen,
		ExpiresAtMs:   1900000000000,
	}
	plain := []byte("sensitive flight payload with structured json")
	g1, ct1, err := env.Seal(aad, plain)
	if err != nil || g1 != 1 {
		t.Fatalf("Seal failed: gen=%d err=%v", g1, err)
	}
	_, ct2, err := env.Seal(aad, plain)
	if err != nil {
		t.Fatalf("second Seal failed: %v", err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("24B random nonce failed: two ciphertexts are identical")
	}
	if bytes.Contains(ct1, plain) {
		t.Fatal("ciphertext leaked plaintext")
	}

	got, err := env.Open(g1, aad, ct1)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open mismatch: got=%q err=%v", got, err)
	}

	// Tampered AAD must fail authentication.
	tamperedAAD := aad
	tamperedAAD.VirtualKeyID = "vk-other"
	if _, err := env.Open(g1, tamperedAAD, ct1); !errors.Is(err, ports.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed on tampered AAD, got %v", err)
	}

	// Tampered ciphertext byte must fail authentication.
	corrupt := append([]byte(nil), ct1...)
	corrupt[len(corrupt)-1] ^= 0xff
	if _, err := env.Open(g1, aad, corrupt); !errors.Is(err, ports.ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed on tampered tag, got %v", err)
	}
}

func TestAEADEnvelopeFailClosedWhenVaultUnavailable(t *testing.T) {
	store := newMemVaultStore()
	store.unavailable = true

	env := NewAEADEnvelope(store)
	if env.Available() {
		t.Fatal("expected Available()==false when Vault returns ErrStorageUnavailable")
	}
	aad := ports.AEADRecordAAD{
		RequestID:     "req-1",
		VirtualKeyID:  "vk-1",
		DEKGeneration: 1,
		ExpiresAtMs:   1000,
	}
	if _, ct, err := env.Seal(aad, []byte("never-plaintext")); !errors.Is(err, ports.ErrAEADUnavailable) || ct != nil {
		t.Fatalf("expected ErrAEADUnavailable and nil ciphertext, got ct=%x err=%v", ct, err)
	}

	if nilEnv := NewAEADEnvelope(nil); nilEnv.Available() {
		t.Fatal("expected nil SecretStore to be unavailable")
	}
}

func TestAEADEnvelopeRotateAndDestroyOldKeyMemoryClearAndFaults(t *testing.T) {
	store := newMemVaultStore()
	env := NewAEADEnvelope(store)

	aad1 := ports.AEADRecordAAD{RequestID: "r1", VirtualKeyID: "vk", DEKGeneration: 1, ExpiresAtMs: 5000}
	gen1, ct1, err := env.Seal(aad1, []byte("gen1-data"))
	if err != nil || gen1 != 1 {
		t.Fatalf("gen1 seal failed: %v", err)
	}

	// Hold a reference to the cached in-memory key slice for generation 1 to verify clear().
	env.mu.Lock()
	oldKeyRef := env.keys[1]
	env.mu.Unlock()
	if len(oldKeyRef) != 32 || bytes.Equal(oldKeyRef, make([]byte, 32)) {
		t.Fatal("expected non-zero 32B cached DEK for gen 1")
	}

	// Rotate past gen 3 (upToGen = 3 -> newGen = max(1, 3) + 1 = 4).
	newGen, err := env.RotateAndDestroyOldKey(3)
	if err != nil || newGen != 4 {
		t.Fatalf("expected newGen=4, got %d (%v)", newGen, err)
	}

	// Verify old in-memory key slice was cleared to all zeros.
	if !bytes.Equal(oldKeyRef, make([]byte, 32)) {
		t.Fatalf("in-memory old DEK slice was not cleared: %x", oldKeyRef)
	}

	// Verify Vault slots 1..3 return ErrNotFound.
	for g := uint64(1); g <= 3; g++ {
		if _, err := store.Get(ports.FlightDEK, dekSlotID(g)); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected slot %d deleted from Vault, got %v", g, err)
		}
	}

	// Old ciphertext is permanently undecryptable both in-process and after restart.
	if _, err := env.Open(1, aad1, ct1); !errors.Is(err, ports.ErrAEADKeyShredded) {
		t.Fatalf("expected ErrAEADKeyShredded, got %v", err)
	}
	restarted := NewAEADEnvelope(store)
	if !restarted.Available() {
		t.Fatal("expected restarted envelope to be available")
	}
	if g, err := restarted.CurrentGeneration(); err != nil || g != 4 {
		t.Fatalf("expected generation 4 after restart, got %d (%v)", g, err)
	}
	if _, err := restarted.Open(1, aad1, ct1); !errors.Is(err, ports.ErrAEADKeyShredded) {
		t.Fatalf("expected ErrAEADKeyShredded after restart, got %v", err)
	}

	// New generation 4 works cleanly.
	aad4 := ports.AEADRecordAAD{RequestID: "r4", VirtualKeyID: "vk", DEKGeneration: 4, ExpiresAtMs: 5000}
	g4, ct4, err := restarted.Seal(aad4, []byte("gen4-data"))
	if err != nil || g4 != 4 {
		t.Fatalf("gen4 seal failed: %v", err)
	}
	got4, err := restarted.Open(g4, aad4, ct4)
	if err != nil || string(got4) != "gen4-data" {
		t.Fatalf("gen4 open failed: %q (%v)", got4, err)
	}

	// Fault injection 1: delete failure must return ErrShredIncomplete and lock Available()==false.
	store.failDeleteID = dekSlotID(4)
	if _, err := restarted.RotateAndDestroyOldKey(4); !errors.Is(err, ports.ErrShredIncomplete) {
		t.Fatalf("expected ErrShredIncomplete on delete error, got %v", err)
	}
	if restarted.Available() {
		t.Fatal("expected Available()==false when shred is incomplete")
	}
	if _, _, err := restarted.Seal(aad4, []byte("blocked")); !errors.Is(err, ports.ErrShredIncomplete) {
		t.Fatalf("expected Seal blocked by ErrShredIncomplete, got %v", err)
	}

	// Fault injection 2: delete succeeds but read-back still finds ghost record.
	store.failDeleteID = ""
	store.ghostReadID = dekSlotID(4)
	if _, err := restarted.RotateAndDestroyOldKey(4); !errors.Is(err, ports.ErrShredIncomplete) {
		t.Fatalf("expected ErrShredIncomplete on ghost read-back, got %v", err)
	}
	if restarted.Available() {
		t.Fatal("expected Available()==false when read-back finds ghost key")
	}

	// Clear fault and retry shred idempotently -> recovers cleanly to new generation!
	store.ghostReadID = ""
	recoveredGen, err := restarted.RotateAndDestroyOldKey(5)
	if err != nil || recoveredGen < 6 || !restarted.Available() {
		t.Fatalf("expected idempotent shred recovery, got gen=%d avail=%v err=%v", recoveredGen, restarted.Available(), err)
	}
}
