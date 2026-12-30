package subauth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

// APIKeyRequest configures API key or session credential format validation and
// remote identity verification via the provider's userinfo or models endpoint.
type APIKeyRequest struct {
	Provider     ProviderID
	Credential   string
	UserInfoURL  string
	ModelsURL    string
	UseModels    bool
	HeaderName   string
	HeaderPrefix string
	ExtraHeaders map[string]string
}

// ValidateCredentialFormat ensures a key or session credential is non-empty,
// valid UTF-8, and free of control characters or surrounding/blank whitespace.
func ValidateCredentialFormat(credential string) error {
	if credential == "" || strings.TrimSpace(credential) == "" {
		return ErrInvalidCredential
	}
	if !utf8.ValidString(credential) || hasControlChars(credential) {
		return ErrInvalidCredential
	}
	if strings.TrimSpace(credential) != credential {
		return ErrInvalidCredential
	}
	return nil
}

// VerifyAPIKey validates key format locally and verifies identity against the
// provider's userinfo or models endpoint via the injected HTTPDoer.
func (e *Engine) VerifyAPIKey(ctx context.Context, req APIKeyRequest) (AuthResult, error) {
	if e == nil || e.http == nil {
		return AuthResult{}, ErrHTTPClientUnavailable
	}
	if err := ctx.Err(); err != nil {
		return AuthResult{}, err
	}
	spec, ok := LookupProvider(req.Provider)
	if !ok {
		return AuthResult{}, ErrUnsupportedProvider
	}
	if !spec.SupportsFlow(FlowAPIKey) {
		return AuthResult{}, ErrUnsupportedFlow
	}
	if err := ValidateCredentialFormat(req.Credential); err != nil {
		return AuthResult{}, err
	}

	useModels := req.UseModels
	verifyURL := firstNonEmpty(req.UserInfoURL, spec.UserInfoURL)
	if useModels || (req.UserInfoURL == "" && req.ModelsURL != "") {
		useModels = true
		verifyURL = firstNonEmpty(req.ModelsURL, spec.ModelsURL)
	}
	if verifyURL == "" {
		return AuthResult{}, ErrUnsupportedFlow
	}

	headerName := firstNonEmpty(req.HeaderName, spec.APIKeyHeader, "Authorization")
	headerPrefix := spec.APIKeyPrefix
	if req.HeaderName != "" || req.HeaderPrefix != "" {
		headerPrefix = req.HeaderPrefix
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, verifyURL, nil)
	if err != nil {
		return AuthResult{}, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set(headerName, headerPrefix+req.Credential)
	for k, v := range spec.ExtraAPIKeyAttrs {
		httpReq.Header.Set(k, v)
	}
	for k, v := range req.ExtraHeaders {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}

	status, body, respHeader, err := e.doBounded(httpReq)
	if err != nil {
		return AuthResult{}, err
	}
	defer clear(body)

	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return AuthResult{}, fmt.Errorf("%w: status %d", ErrInvalidCredential, status)
	}
	if status < 200 || status >= 300 {
		return AuthResult{}, fmt.Errorf("%w: verify status %d", ErrInvalidCredential, status)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return AuthResult{}, fmt.Errorf("%w: invalid json response", ErrInvalidCredential)
	}

	rawSub, email, displayName := extractIdentityFromObject(obj)
	if rawSub == "" {
		rawSub = extractSubjectFromHeaders(respHeader)
	}
	if rawSub == "" && useModels && isModelsPayload(obj) {
		rawSub = fingerprintCredential(spec.ID, req.Credential)
	}
	if rawSub == "" {
		return AuthResult{}, ErrMissingSubjectIdentity
	}

	canonicalID, err := BuildCanonicalSubjectID(spec.ID, rawSub)
	if err != nil {
		return AuthResult{}, err
	}

	return AuthResult{
		Provider:           spec.ID,
		Flow:               FlowAPIKey,
		CanonicalSubjectID: canonicalID,
		Email:              email,
		DisplayName:        displayName,
		Secret: TokenSecret{
			APIKey:    req.Credential,
			TokenType: "api_key",
		},
	}, nil
}

func isModelsPayload(obj map[string]json.RawMessage) bool {
	if obj == nil {
		return false
	}
	for _, key := range []string{"data", "models"} {
		if raw, ok := obj[key]; ok {
			var list []json.RawMessage
			if json.Unmarshal(raw, &list) == nil {
				return true
			}
		}
	}
	return false
}

func fingerprintCredential(provider ProviderID, credential string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(string(provider)))
	_, _ = h.Write([]byte{0})
	credBytes := []byte(credential)
	defer clear(credBytes)
	_, _ = h.Write(credBytes)
	sum := h.Sum(nil)
	defer clear(sum)
	return "keyfp:" + hex.EncodeToString(sum[:16])
}
