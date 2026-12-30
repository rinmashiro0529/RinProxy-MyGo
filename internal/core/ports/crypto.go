package ports

import (
	"encoding/binary"
	"errors"
)

const (
	FlightDEK  Namespace = "flight_dek"
	NodeSecret Namespace = "node"
	SubAuth    Namespace = "sub_auth"
	MCPAuth    Namespace = "mcp_auth"
)

var (
	ErrAEADUnavailable   = errors.New("aead_cipher_unavailable")
	ErrAEADInvalidAAD    = errors.New("aead_invalid_aad")
	ErrAEADKeyShredded   = errors.New("aead_key_generation_shredded")
	ErrShredIncomplete   = errors.New("aead_shred_incomplete")
)

// AEADRecordAAD binds every encrypted flight-recorder frame to its owning
// request, virtual sub-key, DEK generation, and TTL expiration timestamp.
type AEADRecordAAD struct {
	RequestID     string
	VirtualKeyID  string
	DEKGeneration uint64
	ExpiresAtMs   int64
}

func (a AEADRecordAAD) Valid() bool {
	return a.RequestID != "" && a.DEKGeneration > 0 && a.ExpiresAtMs > 0
}

// CanonicalBytes encodes the AAD deterministically with length prefixes so
// field boundaries can never collide.
func (a AEADRecordAAD) CanonicalBytes() ([]byte, error) {
	if !a.Valid() {
		return nil, ErrAEADInvalidAAD
	}
	const tag = "cpa-flight-recorder-v1"
	out := make([]byte, 0, len(tag)+4+len(a.RequestID)+4+len(a.VirtualKeyID)+16)
	out = append(out, tag...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(a.RequestID)))
	out = append(out, a.RequestID...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(a.VirtualKeyID)))
	out = append(out, a.VirtualKeyID...)
	out = binary.BigEndian.AppendUint64(out, a.DEKGeneration)
	out = binary.BigEndian.AppendUint64(out, uint64(a.ExpiresAtMs))
	return out, nil
}

// AEADCipher provides Vault-backed XChaCha20-Poly1305 envelope encryption and
// generation-scoped cryptographic shredding without exposing golang.org/x/crypto
// (or transitive golang.org/x/sys) to Core packages.
type AEADCipher interface {
	Available() bool
	CurrentGeneration() (uint64, error)
	Seal(aad AEADRecordAAD, plaintext []byte) (generation uint64, ciphertext []byte, err error)
	Open(generation uint64, aad AEADRecordAAD, ciphertext []byte) ([]byte, error)
	RotateAndDestroyOldKey(upToGeneration uint64) (newGeneration uint64, err error)
}
