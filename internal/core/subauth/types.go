// Package subauth implements local subscription authentication flows
// (OAuth 2.0 Loopback PKCE S256, OAuth 2.0 Device Authorization, and API Key /
// Session credential verification) with Vault-only secret storage and
// same-account CanonicalSubjectID overwrite protection.
package subauth

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/ports"
)

// ProviderID identifies one of the supported subscription ecosystems.
type ProviderID string

const (
	ProviderCodex       ProviderID = "codex"
	ProviderClaude      ProviderID = "claude"
	ProviderGemini      ProviderID = "gemini"
	ProviderGrok        ProviderID = "grok"
	ProviderKimi        ProviderID = "kimi"
	ProviderDevin       ProviderID = "devin"
	ProviderCopilot     ProviderID = "copilot"
	ProviderMeta        ProviderID = "meta"
	ProviderOpenCodeGo  ProviderID = "opencode-go"
	ProviderCommandCode ProviderID = "commandcode"
)

// AuthFlowKind enumerates the local authentication mechanisms supported by subauth.
type AuthFlowKind string

const (
	FlowLoopbackPKCE AuthFlowKind = "loopback_pkce"
	FlowDeviceCode   AuthFlowKind = "device_code"
	FlowAPIKey       AuthFlowKind = "api_key"
)

// Sentinel errors returned by the local subscription auth engine and store.
var (
	ErrAccountSubjectMismatch = errors.New("subauth: account subject mismatch")
	ErrUnsupportedProvider    = errors.New("subauth: unsupported provider")
	ErrUnsupportedFlow        = errors.New("subauth: unsupported auth flow")
	ErrInvalidSlotKey         = errors.New("subauth: invalid slot key")
	ErrInvalidCredential      = errors.New("subauth: invalid credential")
	ErrStateMismatch          = errors.New("subauth: oauth state mismatch")
	ErrCallbackFailed         = errors.New("subauth: oauth callback failed")
	ErrTokenExchangeFailed    = errors.New("subauth: oauth token exchange failed")
	ErrDeviceExpired          = errors.New("subauth: device authorization expired")
	ErrDeviceAccessDenied     = errors.New("subauth: device authorization denied")
	ErrVaultUnavailable       = errors.New("subauth: vault store unavailable")
	ErrHTTPClientUnavailable  = errors.New("subauth: http client unavailable")
	ErrMissingSubjectIdentity = errors.New("subauth: canonical subject identity missing")
	ErrResponseTooLarge       = errors.New("subauth: response body too large")
)

// SubjectMismatchError provides structured diagnostics when a re-authentication
// attempt resolves to a different account than the one bound to an existing slot.
// It never contains secret token material.
type SubjectMismatchError struct {
	SlotKey  string
	Expected CanonicalSubjectID
	Actual   CanonicalSubjectID
}

func (e *SubjectMismatchError) Error() string {
	if e == nil {
		return ErrAccountSubjectMismatch.Error()
	}
	return fmt.Sprintf("%s: slot=%q expected=%q actual=%q", ErrAccountSubjectMismatch.Error(), e.SlotKey, e.Expected, e.Actual)
}

func (e *SubjectMismatchError) Unwrap() error {
	return ErrAccountSubjectMismatch
}

func (e *SubjectMismatchError) Is(target error) bool {
	return target == ErrAccountSubjectMismatch
}

// CanonicalSubjectID uniquely identifies a provider account in the normalized
// form "<provider>:<canonical_subject>".
type CanonicalSubjectID string

// BuildCanonicalSubjectID normalizes and validates a provider-scoped subject identifier.
func BuildCanonicalSubjectID(provider ProviderID, rawSubject string) (CanonicalSubjectID, error) {
	normProv, ok := NormalizeProviderID(string(provider))
	if !ok {
		return "", ErrUnsupportedProvider
	}
	subj := strings.TrimSpace(rawSubject)
	if subj == "" || !utf8.ValidString(subj) || hasControlChars(subj) {
		return "", ErrMissingSubjectIdentity
	}
	subj = strings.ToLower(subj)
	return CanonicalSubjectID(string(normProv) + ":" + subj), nil
}

// Valid reports whether id is a well-formed "<provider>:<canonical_subject>" identifier.
func (id CanonicalSubjectID) Valid() bool {
	s := string(id)
	idx := strings.IndexByte(s, ':')
	if idx <= 0 || idx >= len(s)-1 {
		return false
	}
	provPart := s[:idx]
	subjPart := s[idx+1:]
	normProv, ok := NormalizeProviderID(provPart)
	if !ok || string(normProv) != provPart {
		return false
	}
	trimmed := strings.TrimSpace(subjPart)
	if trimmed == "" || trimmed != subjPart || !utf8.ValidString(subjPart) || hasControlChars(subjPart) {
		return false
	}
	return strings.ToLower(subjPart) == subjPart
}

// Provider returns the provider segment of a valid CanonicalSubjectID.
func (id CanonicalSubjectID) Provider() ProviderID {
	s := string(id)
	idx := strings.IndexByte(s, ':')
	if idx <= 0 {
		return ""
	}
	return ProviderID(s[:idx])
}

// Subject returns the normalized subject segment of a valid CanonicalSubjectID.
func (id CanonicalSubjectID) Subject() string {
	s := string(id)
	idx := strings.IndexByte(s, ':')
	if idx <= 0 || idx >= len(s)-1 {
		return ""
	}
	return s[idx+1:]
}

func (id CanonicalSubjectID) String() string {
	return string(id)
}

// HTTPDoer abstracts outbound HTTP requests so authentication flows can run
// deterministically against injected transports or httptest servers.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// VaultStore persists subscription secret material exclusively in an encrypted
// vault backend with zero plaintext disk fallback.
type VaultStore interface {
	PutSecret(slotKey string, secret []byte) error
	GetSecret(slotKey string) ([]byte, error)
	DeleteSecret(slotKey string) error
}

// NewSecretStoreVault adapts a Core ports.SecretStore to VaultStore under the
// ports.SubAuth namespace.
func NewSecretStoreVault(store ports.SecretStore) VaultStore {
	if store == nil {
		return nil
	}
	return secretStoreVault{store: store}
}

type secretStoreVault struct {
	store ports.SecretStore
}

func (v secretStoreVault) PutSecret(slotKey string, secret []byte) error {
	return v.store.Put(ports.SubAuth, slotKey, secret)
}

func (v secretStoreVault) GetSecret(slotKey string) ([]byte, error) {
	return v.store.Get(ports.SubAuth, slotKey)
}

func (v secretStoreVault) DeleteSecret(slotKey string) error {
	return v.store.Delete(ports.SubAuth, slotKey)
}

// TokenSecret represents secret authentication material persisted solely inside VaultStore.
type TokenSecret struct {
	AccessToken  string     `json:"access_token,omitempty"`
	RefreshToken string     `json:"refresh_token,omitempty"`
	IDToken      string     `json:"id_token,omitempty"`
	APIKey       string     `json:"api_key,omitempty"`
	TokenType    string     `json:"token_type,omitempty"`
	Scope        string     `json:"scope,omitempty"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
}

// HasCredential reports whether the secret contains at least one usable token or API key.
func (s TokenSecret) HasCredential() bool {
	return strings.TrimSpace(s.AccessToken) != "" || strings.TrimSpace(s.APIKey) != ""
}

// AccountSlot stores non-secret metadata binding a logical slot to a verified CanonicalSubjectID.
type AccountSlot struct {
	SlotKey            string             `json:"slot_key"`
	Provider           ProviderID         `json:"provider"`
	CanonicalSubjectID CanonicalSubjectID `json:"canonical_subject_id"`
	Email              string             `json:"email,omitempty"`
	DisplayName        string             `json:"display_name,omitempty"`
	Flow               AuthFlowKind       `json:"flow"`
	ExpiresAt          *time.Time         `json:"expires_at,omitempty"`
	UpdatedAt          time.Time          `json:"updated_at"`
}

// AuthResult is the verified output of an authentication flow prior to slot persistence.
type AuthResult struct {
	Provider           ProviderID
	Flow               AuthFlowKind
	CanonicalSubjectID CanonicalSubjectID
	Email              string
	DisplayName        string
	Secret             TokenSecret
}

// ProviderSpec defines the default endpoints and capabilities for a subscription ecosystem.
type ProviderSpec struct {
	ID               ProviderID
	DisplayName      string
	DefaultFlow      AuthFlowKind
	SupportedFlows   []AuthFlowKind
	AuthURL          string
	TokenURL         string
	DeviceAuthURL    string
	UserInfoURL      string
	ModelsURL        string
	ClientID         string
	Scopes           []string
	CallbackPath     string
	APIKeyHeader     string
	APIKeyPrefix     string
	ExtraAPIKeyAttrs map[string]string
}

// SupportsFlow reports whether the provider catalog permits the given flow kind.
func (p ProviderSpec) SupportsFlow(flow AuthFlowKind) bool {
	for _, f := range p.SupportedFlows {
		if f == flow {
			return true
		}
	}
	return false
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}
