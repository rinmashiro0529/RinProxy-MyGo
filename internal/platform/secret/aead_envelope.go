package secret

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"strconv"
	"sync"

	"cpa-quota-mygo/internal/core/ports"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	flightMetaID = "meta"
	dekKeyPrefix = "dek-"

	metaRecordLen       = 17
	metaStatusActive    = byte(1)
	metaStatusShredding = byte(2)
)

// AEADEnvelope implements ports.AEADCipher backed by ports.SecretStore under
// the ports.FlightDEK namespace and XChaCha20-Poly1305 (24-byte random nonce).
type AEADEnvelope struct {
	mu              sync.Mutex
	store           ports.SecretStore
	initialized     bool
	available       bool
	shredIncomplete bool
	curGen          uint64
	shreddedUpTo    uint64
	keys            map[uint64][]byte
}

func NewAEADEnvelope(store ports.SecretStore) *AEADEnvelope {
	return &AEADEnvelope{
		store: store,
		keys:  make(map[uint64][]byte),
	}
}

func dekSlotID(gen uint64) string {
	return dekKeyPrefix + strconv.FormatUint(gen, 10)
}

func encodeMeta(status byte, curGen, shreddedUpTo uint64) []byte {
	buf := make([]byte, metaRecordLen)
	buf[0] = status
	binary.BigEndian.PutUint64(buf[1:9], curGen)
	binary.BigEndian.PutUint64(buf[9:17], shreddedUpTo)
	return buf
}

func decodeMeta(raw []byte) (status byte, curGen, shreddedUpTo uint64, ok bool) {
	if len(raw) != metaRecordLen {
		return 0, 0, 0, false
	}
	status = raw[0]
	if status != metaStatusActive && status != metaStatusShredding {
		return 0, 0, 0, false
	}
	curGen = binary.BigEndian.Uint64(raw[1:9])
	shreddedUpTo = binary.BigEndian.Uint64(raw[9:17])
	if curGen == 0 || shreddedUpTo >= curGen {
		return 0, 0, 0, false
	}
	return status, curGen, shreddedUpTo, true
}

func (e *AEADEnvelope) clearAllKeysLocked() {
	for g, k := range e.keys {
		clear(k)
		delete(e.keys, g)
	}
}

func (e *AEADEnvelope) clearKeysUpToLocked(upTo uint64) {
	for g, k := range e.keys {
		if g <= upTo {
			clear(k)
			delete(e.keys, g)
		}
	}
}

func (e *AEADEnvelope) markUnavailableLocked() {
	e.clearAllKeysLocked()
	e.available = false
}

func (e *AEADEnvelope) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clearAllKeysLocked()
	e.available = false
	e.initialized = false
	return nil
}

func (e *AEADEnvelope) ensureLocked() error {
	if e.store == nil {
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	if e.shredIncomplete {
		return ports.ErrShredIncomplete
	}
	if e.initialized {
		if !e.available {
			return ports.ErrAEADUnavailable
		}
		return nil
	}

	rawMeta, err := e.store.Get(ports.FlightDEK, flightMetaID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return e.bootstrapFirstGenerationLocked()
		}
		e.initialized = true
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	defer clear(rawMeta)

	status, curGen, shreddedUpTo, ok := decodeMeta(rawMeta)
	if !ok {
		e.initialized = true
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	e.curGen = curGen
	e.shreddedUpTo = shreddedUpTo
	e.initialized = true

	if status == metaStatusShredding {
		e.shredIncomplete = true
		e.markUnavailableLocked()
		return ports.ErrShredIncomplete
	}

	key, err := e.loadKeyFromVaultLocked(curGen)
	if err != nil {
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	e.keys[curGen] = key
	e.available = true
	return nil
}

func (e *AEADEnvelope) bootstrapFirstGenerationLocked() error {
	const firstGen = uint64(1)
	dek := make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(dek); err != nil {
		clear(dek)
		e.initialized = true
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	if err := e.store.Put(ports.FlightDEK, dekSlotID(firstGen), dek); err != nil {
		clear(dek)
		e.initialized = true
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	meta := encodeMeta(metaStatusActive, firstGen, 0)
	if err := e.store.Put(ports.FlightDEK, flightMetaID, meta); err != nil {
		clear(dek)
		_ = e.store.Delete(ports.FlightDEK, dekSlotID(firstGen))
		e.initialized = true
		e.markUnavailableLocked()
		return ports.ErrAEADUnavailable
	}
	e.curGen = firstGen
	e.shreddedUpTo = 0
	e.keys[firstGen] = dek
	e.initialized = true
	e.available = true
	e.shredIncomplete = false
	return nil
}

func (e *AEADEnvelope) loadKeyFromVaultLocked(gen uint64) ([]byte, error) {
	if gen == 0 {
		return nil, ports.ErrAEADInvalidAAD
	}
	if gen <= e.shreddedUpTo {
		return nil, ports.ErrAEADKeyShredded
	}
	if k, ok := e.keys[gen]; ok && len(k) == chacha20poly1305.KeySize {
		return k, nil
	}
	raw, err := e.store.Get(ports.FlightDEK, dekSlotID(gen))
	if err != nil {
		if errors.Is(err, ports.ErrStorageUnavailable) {
			e.markUnavailableLocked()
			return nil, ports.ErrAEADUnavailable
		}
		if errors.Is(err, ports.ErrNotFound) {
			if gen <= e.curGen {
				return nil, ports.ErrAEADKeyShredded
			}
			return nil, ports.ErrDecryptFailed
		}
		return nil, ports.ErrDecryptFailed
	}
	if len(raw) != chacha20poly1305.KeySize {
		clear(raw)
		return nil, ports.ErrDecryptFailed
	}
	e.keys[gen] = raw
	return raw, nil
}

func (e *AEADEnvelope) Available() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureLocked(); err != nil {
		return false
	}
	return e.available && !e.shredIncomplete
}

func (e *AEADEnvelope) CurrentGeneration() (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.ensureLocked(); err != nil {
		return 0, err
	}
	return e.curGen, nil
}

func (e *AEADEnvelope) Seal(aad ports.AEADRecordAAD, plaintext []byte) (uint64, []byte, error) {
	aadBytes, err := aad.CanonicalBytes()
	if err != nil {
		return 0, nil, err
	}

	e.mu.Lock()
	if err := e.ensureLocked(); err != nil {
		e.mu.Unlock()
		return 0, nil, err
	}
	gen := e.curGen
	keySrc, err := e.loadKeyFromVaultLocked(gen)
	if err != nil {
		e.mu.Unlock()
		return 0, nil, err
	}
	var keyCopy [chacha20poly1305.KeySize]byte
	copy(keyCopy[:], keySrc)
	e.mu.Unlock()
	defer clear(keyCopy[:])

	aead, err := chacha20poly1305.NewX(keyCopy[:])
	if err != nil {
		return 0, nil, ports.ErrAEADUnavailable
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(plaintext)+chacha20poly1305.Overhead)
	if _, err := rand.Read(nonce); err != nil {
		return 0, nil, ports.ErrAEADUnavailable
	}
	ciphertext := aead.Seal(nonce, nonce, plaintext, aadBytes)
	return gen, ciphertext, nil
}

func (e *AEADEnvelope) Open(generation uint64, aad ports.AEADRecordAAD, ciphertext []byte) ([]byte, error) {
	aadBytes, err := aad.CanonicalBytes()
	if err != nil {
		return nil, err
	}
	if generation == 0 {
		return nil, ports.ErrAEADInvalidAAD
	}
	if len(ciphertext) < chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead {
		return nil, ports.ErrDecryptFailed
	}

	e.mu.Lock()
	if err := e.ensureLocked(); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if generation <= e.shreddedUpTo {
		e.mu.Unlock()
		return nil, ports.ErrAEADKeyShredded
	}
	keySrc, err := e.loadKeyFromVaultLocked(generation)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	var keyCopy [chacha20poly1305.KeySize]byte
	copy(keyCopy[:], keySrc)
	e.mu.Unlock()
	defer clear(keyCopy[:])

	aead, err := chacha20poly1305.NewX(keyCopy[:])
	if err != nil {
		return nil, ports.ErrAEADUnavailable
	}
	nonce := ciphertext[:chacha20poly1305.NonceSizeX]
	enc := ciphertext[chacha20poly1305.NonceSizeX:]
	plain, err := aead.Open(nil, nonce, enc, aadBytes)
	if err != nil {
		return nil, ports.ErrDecryptFailed
	}
	return plain, nil
}

func (e *AEADEnvelope) RotateAndDestroyOldKey(upToGeneration uint64) (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.store == nil {
		e.markUnavailableLocked()
		return 0, ports.ErrAEADUnavailable
	}

	// Load current metadata if not yet read; tolerate previous interrupted shred state.
	if !e.initialized {
		rawMeta, err := e.store.Get(ports.FlightDEK, flightMetaID)
		if err == nil {
			status, curGen, shreddedUpTo, ok := decodeMeta(rawMeta)
			clear(rawMeta)
			if !ok {
				e.initialized = true
				e.markUnavailableLocked()
				return 0, ports.ErrAEADUnavailable
			}
			e.curGen = curGen
			e.shreddedUpTo = shreddedUpTo
			e.shredIncomplete = (status == metaStatusShredding)
			e.initialized = true
		} else if !errors.Is(err, ports.ErrNotFound) {
			e.initialized = true
			e.markUnavailableLocked()
			return 0, ports.ErrAEADUnavailable
		} else {
			e.initialized = true
		}
	}

	// Zero all in-memory cached keys up to upToGeneration immediately.
	e.clearKeysUpToLocked(upToGeneration)

	baseGen := e.curGen
	if upToGeneration > baseGen {
		baseGen = upToGeneration
	}
	newGen := baseGen + 1

	newKey := make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(newKey); err != nil {
		clear(newKey)
		e.shredIncomplete = true
		e.markUnavailableLocked()
		return 0, ports.ErrShredIncomplete
	}

	if err := e.store.Put(ports.FlightDEK, dekSlotID(newGen), newKey); err != nil {
		clear(newKey)
		if errors.Is(err, ports.ErrStorageUnavailable) {
			e.markUnavailableLocked()
			return 0, ports.ErrAEADUnavailable
		}
		e.shredIncomplete = true
		e.markUnavailableLocked()
		return 0, ports.ErrShredIncomplete
	}

	targetShred := e.shreddedUpTo
	if upToGeneration > targetShred {
		targetShred = upToGeneration
	}

	// Persist shredding-in-progress tombstone before destroying old DEK slots.
	shredMeta := encodeMeta(metaStatusShredding, newGen, targetShred)
	if err := e.store.Put(ports.FlightDEK, flightMetaID, shredMeta); err != nil {
		clear(newKey)
		e.shredIncomplete = true
		e.markUnavailableLocked()
		if errors.Is(err, ports.ErrStorageUnavailable) {
			return 0, ports.ErrAEADUnavailable
		}
		return 0, ports.ErrShredIncomplete
	}
	e.curGen = newGen

	shredFailed := false
	for g := uint64(1); g <= upToGeneration; g++ {
		if delErr := e.store.Delete(ports.FlightDEK, dekSlotID(g)); delErr != nil && !errors.Is(delErr, ports.ErrNotFound) {
			shredFailed = true
		}
		got, getErr := e.store.Get(ports.FlightDEK, dekSlotID(g))
		if len(got) > 0 {
			clear(got)
		}
		if !errors.Is(getErr, ports.ErrNotFound) {
			shredFailed = true
		}
	}

	if shredFailed {
		clear(newKey)
		e.shredIncomplete = true
		e.markUnavailableLocked()
		return 0, ports.ErrShredIncomplete
	}

	cleanMeta := encodeMeta(metaStatusActive, newGen, targetShred)
	if err := e.store.Put(ports.FlightDEK, flightMetaID, cleanMeta); err != nil {
		clear(newKey)
		e.shredIncomplete = true
		e.markUnavailableLocked()
		return 0, ports.ErrShredIncomplete
	}

	e.shreddedUpTo = targetShred
	e.shredIncomplete = false
	e.available = true
	e.keys[newGen] = newKey
	return newGen, nil
}

var _ ports.AEADCipher = (*AEADEnvelope)(nil)
