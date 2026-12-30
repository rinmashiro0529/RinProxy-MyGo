package subauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const maxAuthResponseBytes = 1 << 20 // 1 MiB

// Engine executes local subscription authentication flows and commits verified
// credentials through SameAccountStore.
type Engine struct {
	http  HTTPDoer
	store *SameAccountStore
	clock ports.Clock
}

// NewEngine constructs a local subscription authentication engine.
func NewEngine(httpClient HTTPDoer, store *SameAccountStore, clock ports.Clock) *Engine {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	return &Engine{
		http:  httpClient,
		store: store,
		clock: clock,
	}
}

// Store returns the SameAccountStore wired to the engine.
func (e *Engine) Store() *SameAccountStore {
	if e == nil {
		return nil
	}
	return e.store
}

// AuthenticatePKCE executes a full Loopback PKCE (S256) flow, invokes onAuthorizeURL
// with the authorization URL, waits for the single callback packet, exchanges the
// code, and commits the token via SameAccountStore.
func (e *Engine) AuthenticatePKCE(ctx context.Context, slotKey string, expectedSubject CanonicalSubjectID, req PKCERequest, onAuthorizeURL func(authorizeURL string) error) (AccountSlot, error) {
	if e == nil || e.store == nil {
		return AccountSlot{}, ErrVaultUnavailable
	}
	session, err := e.StartPKCE(ctx, req)
	if err != nil {
		return AccountSlot{}, err
	}
	defer session.Close()

	if onAuthorizeURL != nil {
		if err := onAuthorizeURL(session.AuthorizeURL); err != nil {
			session.Close()
			return AccountSlot{}, err
		}
	}

	result, err := session.WaitAndExchange(ctx)
	if err != nil {
		return AccountSlot{}, err
	}
	return e.store.SaveAuthResult(slotKey, expectedSubject, result)
}

// AuthenticateDevice executes a full OAuth 2.0 Device Authorization flow, delivers
// the DevicePrompt via onPrompt, polls until token issuance, and commits via SameAccountStore.
func (e *Engine) AuthenticateDevice(ctx context.Context, slotKey string, expectedSubject CanonicalSubjectID, req DeviceAuthRequest, onPrompt func(DevicePrompt) error) (AccountSlot, error) {
	if e == nil || e.store == nil {
		return AccountSlot{}, ErrVaultUnavailable
	}
	session, err := e.StartDeviceAuth(ctx, req)
	if err != nil {
		return AccountSlot{}, err
	}
	if onPrompt != nil {
		if err := onPrompt(session.Prompt); err != nil {
			clear(session.deviceCode)
			session.deviceCode = nil
			return AccountSlot{}, err
		}
	}
	result, err := session.PollDeviceToken(ctx)
	if err != nil {
		return AccountSlot{}, err
	}
	return e.store.SaveAuthResult(slotKey, expectedSubject, result)
}

// AuthenticateAPIKey validates and verifies an API key or session credential and
// commits it via SameAccountStore.
func (e *Engine) AuthenticateAPIKey(ctx context.Context, slotKey string, expectedSubject CanonicalSubjectID, req APIKeyRequest) (AccountSlot, error) {
	if e == nil || e.store == nil {
		return AccountSlot{}, ErrVaultUnavailable
	}
	result, err := e.VerifyAPIKey(ctx, req)
	if err != nil {
		return AccountSlot{}, err
	}
	return e.store.SaveAuthResult(slotKey, expectedSubject, result)
}

type oauthTokenExchangeParams struct {
	Provider     ProviderID
	Flow         AuthFlowKind
	TokenURL     string
	UserInfoURL  string
	SkipUserInfo bool
	Form         url.Values
}

func (e *Engine) exchangeOAuthToken(ctx context.Context, params oauthTokenExchangeParams) (AuthResult, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, params.TokenURL, strings.NewReader(params.Form.Encode()))
	if err != nil {
		return AuthResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")

	status, body, _, err := e.doBounded(httpReq)
	if err != nil {
		return AuthResult{}, err
	}
	defer clear(body)

	if status < 200 || status >= 300 {
		return AuthResult{}, fmt.Errorf("%w: status %d", ErrTokenExchangeFailed, status)
	}
	return e.finishOAuthTokenBody(ctx, params, body)
}

func (e *Engine) finishOAuthTokenBody(ctx context.Context, params oauthTokenExchangeParams, body []byte) (AuthResult, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawMap); err != nil {
		return AuthResult{}, fmt.Errorf("%w: invalid token json", ErrTokenExchangeFailed)
	}

	var tokenResp struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		IDToken      string  `json:"id_token"`
		TokenType    string  `json:"token_type"`
		Scope        string  `json:"scope"`
		ExpiresIn    float64 `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return AuthResult{}, fmt.Errorf("%w: invalid token fields", ErrTokenExchangeFailed)
	}
	accessToken := strings.TrimSpace(tokenResp.AccessToken)
	if accessToken == "" {
		return AuthResult{}, fmt.Errorf("%w: missing access_token", ErrTokenExchangeFailed)
	}

	var expiresAt *time.Time
	if tokenResp.ExpiresIn > 0 {
		t := e.clock.NowUTC().Add(time.Duration(tokenResp.ExpiresIn * float64(time.Second)))
		expiresAt = &t
	}

	var rawSub, email, displayName string
	if !params.SkipUserInfo && strings.TrimSpace(params.UserInfoURL) != "" {
		sub, mail, name, err := e.fetchUserInfoSubject(ctx, params.UserInfoURL, accessToken)
		if err != nil {
			return AuthResult{}, err
		}
		rawSub, email, displayName = sub, mail, name
	}
	if rawSub == "" {
		sub, mail, name := extractIdentityFromObject(rawMap)
		rawSub = sub
		if email == "" {
			email = mail
		}
		if displayName == "" {
			displayName = name
		}
	}
	if rawSub == "" && strings.TrimSpace(tokenResp.IDToken) != "" {
		sub, mail, name := extractIdentityFromJWT(tokenResp.IDToken)
		rawSub = sub
		if email == "" {
			email = mail
		}
		if displayName == "" {
			displayName = name
		}
	}
	if rawSub == "" {
		return AuthResult{}, ErrMissingSubjectIdentity
	}

	canonicalID, err := BuildCanonicalSubjectID(params.Provider, rawSub)
	if err != nil {
		return AuthResult{}, err
	}

	return AuthResult{
		Provider:           params.Provider,
		Flow:               params.Flow,
		CanonicalSubjectID: canonicalID,
		Email:              email,
		DisplayName:        displayName,
		Secret: TokenSecret{
			AccessToken:  accessToken,
			RefreshToken: strings.TrimSpace(tokenResp.RefreshToken),
			IDToken:      strings.TrimSpace(tokenResp.IDToken),
			TokenType:    firstNonEmpty(strings.TrimSpace(tokenResp.TokenType), "Bearer"),
			Scope:        strings.TrimSpace(tokenResp.Scope),
			ExpiresAt:    expiresAt,
		},
	}, nil
}

func (e *Engine) fetchUserInfoSubject(ctx context.Context, userInfoURL, accessToken string) (subject, email, displayName string, err error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return "", "", "", err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+accessToken)

	status, body, respHeader, err := e.doBounded(httpReq)
	if err != nil {
		return "", "", "", err
	}
	defer clear(body)

	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return "", "", "", fmt.Errorf("%w: userinfo status %d", ErrInvalidCredential, status)
	}
	if status < 200 || status >= 300 {
		return "", "", "", fmt.Errorf("%w: userinfo status %d", ErrMissingSubjectIdentity, status)
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return "", "", "", ErrMissingSubjectIdentity
	}
	subject, email, displayName = extractIdentityFromObject(obj)
	if subject == "" {
		subject = extractSubjectFromHeaders(respHeader)
	}
	if subject == "" {
		return "", "", "", ErrMissingSubjectIdentity
	}
	return subject, email, displayName, nil
}

func (e *Engine) doBounded(req *http.Request) (int, []byte, http.Header, error) {
	resp, err := e.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	limited := io.LimitReader(resp.Body, maxAuthResponseBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		clear(body)
		return 0, nil, nil, err
	}
	if len(body) > maxAuthResponseBytes {
		clear(body)
		return 0, nil, nil, ErrResponseTooLarge
	}
	return resp.StatusCode, body, resp.Header, nil
}

func extractIdentityFromObject(obj map[string]json.RawMessage) (subject, email, displayName string) {
	if obj == nil {
		return "", "", ""
	}
	email = rawString(obj["email"])
	displayName = firstNonEmpty(rawString(obj["name"]), rawString(obj["display_name"]), rawString(obj["displayName"]), rawString(obj["login"]))

	subjectKeys := []string{
		"sub",
		"account_id",
		"accountId",
		"chatgpt_account_id",
		"user_id",
		"userId",
		"id",
		"organization_id",
		"organizationId",
		"org_id",
		"orgId",
		"login",
		"username",
		"email",
	}
	for _, key := range subjectKeys {
		if val := rawIdentityToken(obj[key]); val != "" {
			subject = val
			break
		}
	}

	// Check common nested user/account objects if top-level had no subject.
	if subject == "" {
		for _, nestedKey := range []string{"user", "account", "organization", "data"} {
			if raw, ok := obj[nestedKey]; ok {
				var nested map[string]json.RawMessage
				if json.Unmarshal(raw, &nested) == nil {
					s, mail, name := extractIdentityFromObject(nested)
					if email == "" {
						email = mail
					}
					if displayName == "" {
						displayName = name
					}
					if s != "" {
						return s, email, displayName
					}
				}
			}
		}
	}
	return subject, email, displayName
}

func extractIdentityFromJWT(jwt string) (subject, email, displayName string) {
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 {
		return "", "", ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", ""
	}
	defer clear(payload)

	var claims map[string]json.RawMessage
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", "", ""
	}
	return extractIdentityFromObject(claims)
}

func extractSubjectFromHeaders(h http.Header) string {
	if h == nil {
		return ""
	}
	for _, key := range []string{
		"X-Account-Id",
		"X-User-Id",
		"Openai-Organization",
		"Anthropic-Organization-Id",
		"X-Organization-Id",
	} {
		if v := strings.TrimSpace(h.Get(key)); v != "" && !hasControlChars(v) {
			return v
		}
	}
	return ""
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func rawIdentityToken(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if s := rawString(raw); s != "" {
		return s
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil && n != 0 {
		return strconv.FormatInt(n, 10)
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
