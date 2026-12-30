package subauth

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/ports"
)

// SlotMetadataStore persists non-secret AccountSlot records (never secret tokens).
type SlotMetadataStore interface {
	GetSlot(slotKey string) (AccountSlot, bool, error)
	PutSlot(slot AccountSlot) error
	DeleteSlot(slotKey string) error
	ListSlots() ([]AccountSlot, error)
}

// MemorySlotMetadataStore is a concurrency-safe in-memory SlotMetadataStore.
type MemorySlotMetadataStore struct {
	mu    sync.RWMutex
	slots map[string]AccountSlot
}

// NewMemorySlotMetadataStore creates an empty in-memory slot metadata store.
func NewMemorySlotMetadataStore() *MemorySlotMetadataStore {
	return &MemorySlotMetadataStore{
		slots: make(map[string]AccountSlot),
	}
}

func (m *MemorySlotMetadataStore) GetSlot(slotKey string) (AccountSlot, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	slot, ok := m.slots[slotKey]
	return cloneSlot(slot), ok, nil
}

func (m *MemorySlotMetadataStore) PutSlot(slot AccountSlot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.slots[slot.SlotKey] = cloneSlot(slot)
	return nil
}

func (m *MemorySlotMetadataStore) DeleteSlot(slotKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.slots, slotKey)
	return nil
}

func (m *MemorySlotMetadataStore) ListSlots() ([]AccountSlot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	keys := make([]string, 0, len(m.slots))
	for k := range m.slots {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]AccountSlot, 0, len(keys))
	for _, k := range keys {
		out = append(out, cloneSlot(m.slots[k]))
	}
	return out, nil
}

func cloneSlot(s AccountSlot) AccountSlot {
	if s.ExpiresAt != nil {
		t := *s.ExpiresAt
		s.ExpiresAt = &t
	}
	return s
}

// SameAccountStore enforces CanonicalSubjectID consistency before any secret
// or slot metadata write, preventing an alternate-account re-login from
// overwriting a primary subscription slot in VaultStore.
type SameAccountStore struct {
	mu    sync.Mutex
	vault VaultStore
	meta  SlotMetadataStore
	clock ports.Clock
}

// NewSameAccountStore builds a SameAccountStore backed by vault and optional metadata store.
func NewSameAccountStore(vault VaultStore, meta SlotMetadataStore, clock ports.Clock) *SameAccountStore {
	if meta == nil {
		meta = NewMemorySlotMetadataStore()
	}
	if clock == nil {
		clock = ports.SystemClock{}
	}
	return &SameAccountStore{
		vault: vault,
		meta:  meta,
		clock: clock,
	}
}

// VerifySameAccount checks whether incoming matches existing when existing is non-empty.
func VerifySameAccount(slotKey string, existing, incoming CanonicalSubjectID) error {
	if !incoming.Valid() {
		return ErrMissingSubjectIdentity
	}
	if existing == "" {
		return nil
	}
	if !existing.Valid() || existing != incoming {
		return &SubjectMismatchError{
			SlotKey:  slotKey,
			Expected: existing,
			Actual:   incoming,
		}
	}
	return nil
}

// SaveAuthResult validates canonical subject identity against both any existing slot
// record and expectedSubjectID BEFORE writing to VaultStore or metadata.
// When an existing slot is bound to a different CanonicalSubjectID, SaveAuthResult
// returns ErrAccountSubjectMismatch with zero Vault writes and zero metadata changes.
func (s *SameAccountStore) SaveAuthResult(slotKey string, expectedSubjectID CanonicalSubjectID, result AuthResult) (AccountSlot, error) {
	if s == nil || s.vault == nil {
		return AccountSlot{}, ErrVaultUnavailable
	}
	slotKey = strings.TrimSpace(slotKey)
	if slotKey == "" || hasControlChars(slotKey) {
		return AccountSlot{}, ErrInvalidSlotKey
	}
	normProv, ok := NormalizeProviderID(string(result.Provider))
	if !ok {
		return AccountSlot{}, ErrUnsupportedProvider
	}
	if !result.CanonicalSubjectID.Valid() {
		return AccountSlot{}, ErrMissingSubjectIdentity
	}
	if result.CanonicalSubjectID.Provider() != normProv {
		return AccountSlot{}, &SubjectMismatchError{
			SlotKey:  slotKey,
			Expected: expectedSubjectID,
			Actual:   result.CanonicalSubjectID,
		}
	}
	if !result.Secret.HasCredential() {
		return AccountSlot{}, ErrInvalidCredential
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, found, err := s.meta.GetSlot(slotKey)
	if err != nil {
		return AccountSlot{}, err
	}

	// Strictly check existing slot subject identity BEFORE touching VaultStore.
	if found && existing.CanonicalSubjectID != "" {
		if expectedSubjectID != "" && expectedSubjectID != existing.CanonicalSubjectID {
			return AccountSlot{}, &SubjectMismatchError{
				SlotKey:  slotKey,
				Expected: existing.CanonicalSubjectID,
				Actual:   result.CanonicalSubjectID,
			}
		}
		if err := VerifySameAccount(slotKey, existing.CanonicalSubjectID, result.CanonicalSubjectID); err != nil {
			return AccountSlot{}, err
		}
		if existing.Provider != "" && existing.Provider != normProv {
			return AccountSlot{}, &SubjectMismatchError{
				SlotKey:  slotKey,
				Expected: existing.CanonicalSubjectID,
				Actual:   result.CanonicalSubjectID,
			}
		}
	} else if expectedSubjectID != "" {
		if err := VerifySameAccount(slotKey, expectedSubjectID, result.CanonicalSubjectID); err != nil {
			return AccountSlot{}, err
		}
	}

	secretBytes, err := json.Marshal(result.Secret)
	if err != nil {
		return AccountSlot{}, err
	}
	defer clear(secretBytes)

	if err := s.vault.PutSecret(slotKey, secretBytes); err != nil {
		return AccountSlot{}, err
	}

	slot := AccountSlot{
		SlotKey:            slotKey,
		Provider:           normProv,
		CanonicalSubjectID: result.CanonicalSubjectID,
		Email:              strings.TrimSpace(result.Email),
		DisplayName:        strings.TrimSpace(result.DisplayName),
		Flow:               result.Flow,
		UpdatedAt:          s.clock.NowUTC(),
	}
	if result.Secret.ExpiresAt != nil {
		t := result.Secret.ExpiresAt.UTC()
		slot.ExpiresAt = &t
	}
	if err := s.meta.PutSlot(slot); err != nil {
		if !found {
			_ = s.vault.DeleteSecret(slotKey)
		}
		return AccountSlot{}, err
	}
	return cloneSlot(slot), nil
}

// GetSlot returns the non-secret metadata for slotKey.
func (s *SameAccountStore) GetSlot(slotKey string) (AccountSlot, bool, error) {
	if s == nil || s.meta == nil {
		return AccountSlot{}, false, ErrVaultUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.GetSlot(strings.TrimSpace(slotKey))
}

// ListSlots returns all stored subscription slot metadata sorted by SlotKey.
func (s *SameAccountStore) ListSlots() ([]AccountSlot, error) {
	if s == nil || s.meta == nil {
		return nil, ErrVaultUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.ListSlots()
}

// LoadSecret reads and decodes the secret payload for slotKey from VaultStore,
// zeroing the intermediate serialized bytes before returning.
func (s *SameAccountStore) LoadSecret(slotKey string) (TokenSecret, error) {
	if s == nil || s.vault == nil {
		return TokenSecret{}, ErrVaultUnavailable
	}
	slotKey = strings.TrimSpace(slotKey)
	if slotKey == "" {
		return TokenSecret{}, ErrInvalidSlotKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.vault.GetSecret(slotKey)
	if err != nil {
		return TokenSecret{}, err
	}
	defer clear(raw)

	var secret TokenSecret
	if err := json.Unmarshal(raw, &secret); err != nil {
		return TokenSecret{}, ErrInvalidCredential
	}
	return secret, nil
}

// DeleteSlot deletes both the Vault secret and slot metadata for slotKey.
func (s *SameAccountStore) DeleteSlot(slotKey string) error {
	if s == nil || s.vault == nil {
		return ErrVaultUnavailable
	}
	slotKey = strings.TrimSpace(slotKey)
	if slotKey == "" {
		return ErrInvalidSlotKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.vault.DeleteSecret(slotKey); err != nil {
		return err
	}
	return s.meta.DeleteSlot(slotKey)
}
