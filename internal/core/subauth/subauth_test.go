package subauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

// spyVault records every Put/Get/Delete operation and keeps isolated copies of secrets.
type spyVault struct {
	mu          sync.Mutex
	secrets     map[string][]byte
	putCount    int
	deleteCount int
}

func newSpyVault() *spyVault {
	return &spyVault{secrets: make(map[string][]byte)}
}

func (v *spyVault) PutSecret(slotKey string, secret []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.putCount++
	cp := make([]byte, len(secret))
	copy(cp, secret)
	v.secrets[slotKey] = cp
	return nil
}

func (v *spyVault) GetSecret(slotKey string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	raw, ok := v.secrets[slotKey]
	if !ok {
		return nil, ports.ErrNotFound
	}
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}

func (v *spyVault) DeleteSecret(slotKey string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.deleteCount++
	delete(v.secrets, slotKey)
	return nil
}

func (v *spyVault) PutCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.putCount
}

func (v *spyVault) RawCopy(slotKey string) []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	raw := v.secrets[slotKey]
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp
}

// fakeClock drives deterministic timer waits and records every requested timer duration.
type fakeClock struct {
	mu        sync.Mutex
	now       time.Time
	durations []time.Duration
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start.UTC()}
}

func (c *fakeClock) NowUTC() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTimer(d time.Duration) ports.Timer {
	c.mu.Lock()
	c.durations = append(c.durations, d)
	c.now = c.now.Add(d)
	t := c.now
	c.mu.Unlock()

	ch := make(chan time.Time, 1)
	ch <- t
	return fakeTimer{ch: ch}
}

func (c *fakeClock) Durations() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.durations))
	copy(out, c.durations)
	return out
}

type fakeTimer struct {
	ch chan time.Time
}

func (t fakeTimer) C() <-chan time.Time { return t.ch }
func (t fakeTimer) Stop() bool          { return true }

type memoryPortSecretStore struct {
	mu   sync.Mutex
	data map[ports.Namespace]map[string][]byte
}

func newMemoryPortSecretStore() *memoryPortSecretStore {
	return &memoryPortSecretStore{data: make(map[ports.Namespace]map[string][]byte)}
}

func (m *memoryPortSecretStore) Get(ns ports.Namespace, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if nsMap := m.data[ns]; nsMap != nil {
		if raw, ok := nsMap[key]; ok {
			cp := make([]byte, len(raw))
			copy(cp, raw)
			return cp, nil
		}
	}
	return nil, ports.ErrNotFound
}

func (m *memoryPortSecretStore) Put(ns ports.Namespace, key string, val []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data[ns] == nil {
		m.data[ns] = make(map[string][]byte)
	}
	cp := make([]byte, len(val))
	copy(cp, val)
	m.data[ns][key] = cp
	return nil
}

func (m *memoryPortSecretStore) Delete(ns ports.Namespace, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data[ns] != nil {
		delete(m.data[ns], key)
	}
	return nil
}

func TestCatalogCoversAllTenProviders(t *testing.T) {
	want := []ProviderID{
		ProviderCodex,
		ProviderClaude,
		ProviderGemini,
		ProviderGrok,
		ProviderKimi,
		ProviderDevin,
		ProviderCopilot,
		ProviderMeta,
		ProviderOpenCodeGo,
		ProviderCommandCode,
	}
	got := AllProviders()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllProviders() = %v, want %v", got, want)
	}
	specs := Catalog()
	if len(specs) != 10 {
		t.Fatalf("Catalog() len = %d, want 10", len(specs))
	}
	for _, spec := range specs {
		if spec.DisplayName == "" || spec.DefaultFlow == "" || len(spec.SupportedFlows) == 0 {
			t.Fatalf("provider %q has incomplete catalog spec: %+v", spec.ID, spec)
		}
		if !spec.SupportsFlow(spec.DefaultFlow) {
			t.Fatalf("provider %q DefaultFlow %q not in SupportedFlows %v", spec.ID, spec.DefaultFlow, spec.SupportedFlows)
		}
	}
}

func TestCanonicalSubjectIDNormalizationAndValidation(t *testing.T) {
	id, err := BuildCanonicalSubjectID(ProviderCodex, "  Primary.User@Example.COM ")
	if err != nil {
		t.Fatalf("BuildCanonicalSubjectID error: %v", err)
	}
	if id != "codex:primary.user@example.com" {
		t.Fatalf("got %q, want %q", id, "codex:primary.user@example.com")
	}
	if !id.Valid() || id.Provider() != ProviderCodex || id.Subject() != "primary.user@example.com" {
		t.Fatalf("unexpected parsed components: valid=%v prov=%q subj=%q", id.Valid(), id.Provider(), id.Subject())
	}

	invalidCases := []struct {
		provider ProviderID
		subject  string
	}{
		{"unknown", "acct_1"},
		{ProviderCodex, ""},
		{ProviderCodex, "   "},
		{ProviderCodex, "acct\n1"},
		{ProviderCodex, string([]byte{0xff, 0xfe})},
	}
	for _, tc := range invalidCases {
		if _, err := BuildCanonicalSubjectID(tc.provider, tc.subject); err == nil {
			t.Errorf("expected error for provider=%q subject=%q", tc.provider, tc.subject)
		}
	}
}

// TestT13_SameAccountStoreProtection verifies T13 item 4:
// - Brand-new slot succeeds when expectedSubjectID == "".
// - Matching CanonicalSubjectID updates the existing primary slot in Vault.
// - Alt/secondary account with mismatched CanonicalSubjectID is rejected with
//   ErrAccountSubjectMismatch, triggering 0 Vault writes and leaving primary secret 100% intact.
func TestT13_SameAccountStoreProtection(t *testing.T) {
	vault := newSpyVault()
	clock := newFakeClock(time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC))
	store := NewSameAccountStore(vault, nil, clock)

	const slotKey = "slot-codex-primary"
	primarySub, err := BuildCanonicalSubjectID(ProviderCodex, "acct_primary_001")
	if err != nil {
		t.Fatal(err)
	}
	altSub, err := BuildCanonicalSubjectID(ProviderCodex, "acct_alt_999")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Brand-new slot creation with expectedSubjectID == "" succeeds.
	slot1, err := store.SaveAuthResult(slotKey, "", AuthResult{
		Provider:           ProviderCodex,
		Flow:               FlowLoopbackPKCE,
		CanonicalSubjectID: primarySub,
		Email:              "primary@example.com",
		Secret: TokenSecret{
			AccessToken:  "primary-access-v1",
			RefreshToken: "primary-refresh-v1",
			TokenType:    "Bearer",
		},
	})
	if err != nil {
		t.Fatalf("brand-new slot SaveAuthResult failed: %v", err)
	}
	if slot1.CanonicalSubjectID != primarySub {
		t.Fatalf("slot1 subject = %q, want %q", slot1.CanonicalSubjectID, primarySub)
	}
	if vault.PutCount() != 1 {
		t.Fatalf("vault PutCount = %d, want 1", vault.PutCount())
	}

	// 2. Re-login on existing primary slot with MATCHING CanonicalSubjectID updates Vault.
	slot2, err := store.SaveAuthResult(slotKey, primarySub, AuthResult{
		Provider:           ProviderCodex,
		Flow:               FlowLoopbackPKCE,
		CanonicalSubjectID: primarySub,
		Email:              "primary@example.com",
		Secret: TokenSecret{
			AccessToken:  "primary-access-v2",
			RefreshToken: "primary-refresh-v2",
			TokenType:    "Bearer",
		},
	})
	if err != nil {
		t.Fatalf("matching re-login failed: %v", err)
	}
	if slot2.CanonicalSubjectID != primarySub {
		t.Fatalf("slot2 subject = %q, want %q", slot2.CanonicalSubjectID, primarySub)
	}
	if vault.PutCount() != 2 {
		t.Fatalf("vault PutCount = %d, want 2", vault.PutCount())
	}
	rawBeforeAlt := vault.RawCopy(slotKey)

	// 3. Re-login with ALT account (even when caller omits expectedSubjectID!) MUST fail
	//    with ErrAccountSubjectMismatch and execute 0 Vault writes.
	_, err = store.SaveAuthResult(slotKey, "", AuthResult{
		Provider:           ProviderCodex,
		Flow:               FlowLoopbackPKCE,
		CanonicalSubjectID: altSub,
		Email:              "alt@example.com",
		Secret: TokenSecret{
			AccessToken:  "alt-access-evil",
			RefreshToken: "alt-refresh-evil",
			TokenType:    "Bearer",
		},
	})
	if !errors.Is(err, ErrAccountSubjectMismatch) {
		t.Fatalf("alt-account overwrite err = %v, want ErrAccountSubjectMismatch", err)
	}
	var mismatch *SubjectMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("expected *SubjectMismatchError, got %T", err)
	}
	if mismatch.Expected != primarySub || mismatch.Actual != altSub {
		t.Fatalf("mismatch details = (%q, %q), want (%q, %q)", mismatch.Expected, mismatch.Actual, primarySub, altSub)
	}
	if strings.Contains(err.Error(), "alt-access-evil") || strings.Contains(err.Error(), "primary-access-v2") {
		t.Fatalf("error message leaked secret token: %q", err.Error())
	}

	// Verify ZERO writes to Vault and primary secret is 100% untouched.
	if vault.PutCount() != 2 {
		t.Fatalf("vault PutCount changed after alt-account rejection: got %d, want 2 (0 overwrites)", vault.PutCount())
	}
	rawAfterAlt := vault.RawCopy(slotKey)
	if !bytes.Equal(rawBeforeAlt, rawAfterAlt) {
		t.Fatalf("primary vault bytes modified after alt-account rejection")
	}

	loaded, err := store.LoadSecret(slotKey)
	if err != nil {
		t.Fatalf("LoadSecret failed: %v", err)
	}
	if loaded.AccessToken != "primary-access-v2" || loaded.RefreshToken != "primary-refresh-v2" {
		t.Fatalf("primary secret corrupted: %+v", loaded)
	}

	gotSlot, found, err := store.GetSlot(slotKey)
	if err != nil || !found {
		t.Fatalf("GetSlot failed: found=%v err=%v", found, err)
	}
	if gotSlot.CanonicalSubjectID != primarySub || gotSlot.Email != "primary@example.com" {
		t.Fatalf("primary metadata mutated after alt rejection: %+v", gotSlot)
	}
}

func TestSecretStoreVaultAdapterUsesSubAuthNamespace(t *testing.T) {
	ps := newMemoryPortSecretStore()
	vault := NewSecretStoreVault(ps)
	store := NewSameAccountStore(vault, nil, nil)

	sub, err := BuildCanonicalSubjectID(ProviderClaude, "org_primary_42")
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.SaveAuthResult("claude-main", "", AuthResult{
		Provider:           ProviderClaude,
		Flow:               FlowAPIKey,
		CanonicalSubjectID: sub,
		Secret:             TokenSecret{APIKey: "sk-ant-test-key"},
	})
	if err != nil {
		t.Fatalf("SaveAuthResult failed: %v", err)
	}

	raw, err := ps.Get(ports.SubAuth, "claude-main")
	if err != nil {
		t.Fatalf("expected secret stored under ports.SubAuth namespace: %v", err)
	}
	if !strings.Contains(string(raw), "sk-ant-test-key") {
		t.Fatalf("stored secret missing expected key")
	}
}

func TestPKCELoopbackS256AndImmediateListenerShutdown(t *testing.T) {
	var receivedVerifier atomic.Value
	var receivedRedirect atomic.Value
	var tokenExchangeCalls atomic.Int32

	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenExchangeCalls.Add(1)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "auth-code-123" {
				http.Error(w, "bad grant/code", http.StatusBadRequest)
				return
			}
			receivedVerifier.Store(r.Form.Get("code_verifier"))
			receivedRedirect.Store(r.Form.Get("redirect_uri"))

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "pkce-access-token",
				"refresh_token": "pkce-refresh-token",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer pkce-access-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":   "user_pkce_01",
				"email": "pkce@example.com",
				"name":  "PKCE User",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer oauthSrv.Close()

	vault := newSpyVault()
	store := NewSameAccountStore(vault, nil, newFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)))
	engine := NewEngine(oauthSrv.Client(), store, newFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var secondReqErr error
	var secondDialErr error
	var challengeFromAuthURL string
	var stateFromAuthURL string
	cbDone := make(chan struct{})

	slot, err := engine.AuthenticatePKCE(ctx, "codex-slot-1", "", PKCERequest{
		Provider:    ProviderCodex,
		AuthURL:     oauthSrv.URL + "/authorize",
		TokenURL:    oauthSrv.URL + "/token",
		UserInfoURL: oauthSrv.URL + "/userinfo",
	}, func(authorizeURL string) error {
		parsed, err := url.Parse(authorizeURL)
		if err != nil {
			return err
		}
		q := parsed.Query()
		if q.Get("code_challenge_method") != "S256" {
			t.Errorf("code_challenge_method = %q, want S256", q.Get("code_challenge_method"))
		}
		stateFromAuthURL = q.Get("state")
		challengeFromAuthURL = q.Get("code_challenge")
		redirectURI := q.Get("redirect_uri")

		// Verify 32-byte CSPRNG entropy (43 base64url chars without padding).
		rawState, err := base64.RawURLEncoding.DecodeString(stateFromAuthURL)
		if err != nil || len(rawState) != 32 {
			t.Errorf("state decoded length = %d (err=%v), want 32 bytes", len(rawState), err)
		}

		// Verify ephemeral 127.0.0.1 loopback redirect URI.
		parsedRedirect, err := url.Parse(redirectURI)
		if err != nil {
			return err
		}
		if parsedRedirect.Hostname() != "127.0.0.1" {
			t.Errorf("redirect host = %q, want 127.0.0.1", parsedRedirect.Hostname())
		}

		callbackURL := redirectURI + "?code=auth-code-123&state=" + url.QueryEscape(stateFromAuthURL)
		callbackHost := parsedRedirect.Host

		go func() {
			defer close(cbDone)
			cbClient := &http.Client{Timeout: 3 * time.Second}
			resp, err := cbClient.Get(callbackURL)
			if err == nil {
				_ = resp.Body.Close()
			}

			// Immediately attempt a second HTTP request & TCP dial to the callback port:
			// listener MUST already be closed after the first callback packet!
			resp2, err2 := cbClient.Get(callbackURL)
			if err2 == nil {
				_ = resp2.Body.Close()
			}
			secondReqErr = err2

			conn, dialErr := net.DialTimeout("tcp4", callbackHost, 500*time.Millisecond)
			if dialErr == nil {
				_ = conn.Close()
			}
			secondDialErr = dialErr
		}()
		return nil
	})
	if err != nil {
		t.Fatalf("AuthenticatePKCE failed: %v", err)
	}
	<-cbDone

	if slot.CanonicalSubjectID != "codex:user_pkce_01" {
		t.Fatalf("slot CanonicalSubjectID = %q, want codex:user_pkce_01", slot.CanonicalSubjectID)
	}
	if tokenExchangeCalls.Load() != 1 {
		t.Fatalf("token exchange calls = %d, want 1", tokenExchangeCalls.Load())
	}

	// Verify S256 challenge matches SHA256(code_verifier) sent to token endpoint.
	verifier, _ := receivedVerifier.Load().(string)
	rawVerifier, err := base64.RawURLEncoding.DecodeString(verifier)
	if err != nil || len(rawVerifier) != 32 {
		t.Fatalf("code_verifier decoded length = %d (err=%v), want 32 bytes", len(rawVerifier), err)
	}
	expectedHash := sha256.Sum256([]byte(verifier))
	expectedChallenge := base64.RawURLEncoding.EncodeToString(expectedHash[:])
	if challengeFromAuthURL != expectedChallenge {
		t.Fatalf("code_challenge = %q, want SHA256(verifier) = %q", challengeFromAuthURL, expectedChallenge)
	}

	if secondReqErr == nil {
		t.Fatalf("second HTTP request to callback port unexpectedly succeeded; listener must close on first packet")
	}
	if secondDialErr == nil {
		t.Fatalf("second TCP dial to callback port unexpectedly succeeded; listener must close on first packet")
	}
}

func TestPKCEStateMismatchRejectedAndClosesListener(t *testing.T) {
	var tokenExchangeCalls atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenExchangeCalls.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer oauthSrv.Close()

	store := NewSameAccountStore(newSpyVault(), nil, nil)
	engine := NewEngine(oauthSrv.Client(), store, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	session, err := engine.StartPKCE(ctx, PKCERequest{
		Provider:    ProviderClaude,
		AuthURL:     oauthSrv.URL + "/authorize",
		TokenURL:    oauthSrv.URL + "/token",
		UserInfoURL: oauthSrv.URL + "/userinfo",
	})
	if err != nil {
		t.Fatalf("StartPKCE failed: %v", err)
	}
	defer session.Close()

	parsedRedirect, err := url.Parse(session.RedirectURI)
	if err != nil {
		t.Fatal(err)
	}

	cbClient := &http.Client{Timeout: 3 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		_, err := session.WaitAndExchange(ctx)
		errCh <- err
	}()

	// Send forged state on first callback packet.
	badURL := session.RedirectURI + "?code=forged-code&state=wrong-state-value"
	resp, err := cbClient.Get(badURL)
	if err != nil {
		t.Fatalf("first callback request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("forged state HTTP status = %d, want 400", resp.StatusCode)
	}

	if err := <-errCh; !errors.Is(err, ErrStateMismatch) {
		t.Fatalf("WaitAndExchange err = %v, want ErrStateMismatch", err)
	}
	if tokenExchangeCalls.Load() != 0 {
		t.Fatalf("token endpoint called %d times after state mismatch, want 0", tokenExchangeCalls.Load())
	}

	// Second request (even with the REAL state!) must fail to connect because the
	// listener closed immediately on the first callback packet.
	goodURL := session.RedirectURI + "?code=late-code&state=" + url.QueryEscape(session.State)
	if resp2, err2 := cbClient.Get(goodURL); err2 == nil {
		_ = resp2.Body.Close()
		t.Fatalf("second request after state mismatch unexpectedly succeeded")
	}
	if conn, dialErr := net.DialTimeout("tcp4", parsedRedirect.Host, 500*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("listener port still open after first callback packet")
	}
}

func TestDeviceFlowPendingSlowDownAndSuccess(t *testing.T) {
	var pollAttempt atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/device/code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "dev-code-secret-1",
				"user_code":                 "ABCD-1234",
				"verification_uri":          "https://github.com/login/device",
				"verification_uri_complete": "https://github.com/login/device?user_code=ABCD-1234",
				"expires_in":                600,
				"interval":                  5,
			})
		case "/token":
			n := pollAttempt.Add(1)
			switch n {
			case 1:
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
			case 2:
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "slow_down"})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "device-access-token",
					"token_type":   "Bearer",
					"expires_in":   7200,
				})
			}
		case "/user":
			if r.Header.Get("Authorization") != "Bearer device-access-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    424242,
				"login": "copilot-primary",
				"email": "copilot@example.com",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer oauthSrv.Close()

	clock := newFakeClock(time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC))
	vault := newSpyVault()
	store := NewSameAccountStore(vault, nil, clock)
	engine := NewEngine(oauthSrv.Client(), store, clock)

	var seenPrompt DevicePrompt
	slot, err := engine.AuthenticateDevice(context.Background(), "copilot-main", "", DeviceAuthRequest{
		Provider:      ProviderCopilot,
		DeviceAuthURL: oauthSrv.URL + "/device/code",
		TokenURL:      oauthSrv.URL + "/token",
		UserInfoURL:   oauthSrv.URL + "/user",
	}, func(p DevicePrompt) error {
		seenPrompt = p
		return nil
	})
	if err != nil {
		t.Fatalf("AuthenticateDevice failed: %v", err)
	}

	if seenPrompt.UserCode != "ABCD-1234" || seenPrompt.VerificationURI != "https://github.com/login/device" {
		t.Fatalf("unexpected DevicePrompt: %+v", seenPrompt)
	}
	if slot.CanonicalSubjectID != "copilot:424242" {
		t.Fatalf("slot subject = %q, want copilot:424242", slot.CanonicalSubjectID)
	}
	if pollAttempt.Load() != 3 {
		t.Fatalf("poll attempts = %d, want 3", pollAttempt.Load())
	}

	// Verify RFC 8628 interval & slow_down backoff: 5s (attempt 1) -> 5s (attempt 2 after pending) -> 10s (attempt 3 after slow_down).
	wantDurations := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}
	if got := clock.Durations(); !reflect.DeepEqual(got, wantDurations) {
		t.Fatalf("poll timer durations = %v, want %v", got, wantDurations)
	}

	secret, err := store.LoadSecret("copilot-main")
	if err != nil || secret.AccessToken != "device-access-token" {
		t.Fatalf("loaded device secret = %+v, err=%v", secret, err)
	}
}

func TestDeviceFlowExpiredAndAccessDenied(t *testing.T) {
	cases := []struct {
		name      string
		errCode   string
		wantError error
	}{
		{name: "expired_token", errCode: "expired_token", wantError: ErrDeviceExpired},
		{name: "access_denied", errCode: "access_denied", wantError: ErrDeviceAccessDenied},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/device/code" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"device_code":      "dev-1",
						"user_code":        "WXYZ-9876",
						"verification_uri": "https://example.com/device",
						"expires_in":       300,
						"interval":         5,
					})
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": tc.errCode})
			}))
			defer srv.Close()

			clock := newFakeClock(time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC))
			engine := NewEngine(srv.Client(), NewSameAccountStore(newSpyVault(), nil, clock), clock)

			_, err := engine.AuthenticateDevice(context.Background(), "slot-"+tc.name, "", DeviceAuthRequest{
				Provider:      ProviderOpenCodeGo,
				DeviceAuthURL: srv.URL + "/device/code",
				TokenURL:      srv.URL + "/token",
				UserInfoURL:   srv.URL + "/me",
			}, nil)
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("err = %v, want %v", err, tc.wantError)
			}
		})
	}
}

func TestAPIKeyValidationAndVerificationWithSameAccountGuard(t *testing.T) {
	badKeys := []string{
		"",
		"   ",
		" leading-space",
		"trailing-space ",
		"key-with\nnewline",
		"key-with\rcarriage",
		"key-with\x00null",
		"key-with\x1besc",
		"key-with\x7fdel",
		string([]byte{0xff, 0xfe, 'a'}),
	}
	for _, key := range badKeys {
		if err := ValidateCredentialFormat(key); !errors.Is(err, ErrInvalidCredential) {
			t.Errorf("ValidateCredentialFormat(%q) = %v, want ErrInvalidCredential", key, err)
		}
	}

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/api-key":
			switch r.Header.Get("Authorization") {
			case "Bearer xai-primary-v1", "Bearer xai-primary-v2":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"account_id": "xai_acct_primary",
					"email":      "grok-primary@example.com",
				})
			case "Bearer xai-alt-key":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"account_id": "xai_acct_alt",
					"email":      "grok-alt@example.com",
				})
			default:
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			}
		case "/v1/models":
			if r.Header.Get("x-api-key") == "" {
				http.Error(w, "missing key", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "claude-sonnet-4"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()

	vault := newSpyVault()
	store := NewSameAccountStore(vault, nil, nil)
	engine := NewEngine(apiSrv.Client(), store, nil)

	// Initial Grok API key auth creates primary slot.
	slot, err := engine.AuthenticateAPIKey(context.Background(), "grok-primary", "", APIKeyRequest{
		Provider:    ProviderGrok,
		Credential:  "xai-primary-v1",
		UserInfoURL: apiSrv.URL + "/v1/api-key",
	})
	if err != nil {
		t.Fatalf("AuthenticateAPIKey primary failed: %v", err)
	}
	if slot.CanonicalSubjectID != "grok:xai_acct_primary" {
		t.Fatalf("slot subject = %q, want grok:xai_acct_primary", slot.CanonicalSubjectID)
	}

	// Same account rotated key updates Vault cleanly.
	_, err = engine.AuthenticateAPIKey(context.Background(), "grok-primary", slot.CanonicalSubjectID, APIKeyRequest{
		Provider:    ProviderGrok,
		Credential:  "xai-primary-v2",
		UserInfoURL: apiSrv.URL + "/v1/api-key",
	})
	if err != nil {
		t.Fatalf("same-account key rotation failed: %v", err)
	}
	putsBeforeAlt := vault.PutCount()

	// Alt account key on primary slot MUST be blocked with ErrAccountSubjectMismatch & 0 Vault writes.
	_, err = engine.AuthenticateAPIKey(context.Background(), "grok-primary", "", APIKeyRequest{
		Provider:    ProviderGrok,
		Credential:  "xai-alt-key",
		UserInfoURL: apiSrv.URL + "/v1/api-key",
	})
	if !errors.Is(err, ErrAccountSubjectMismatch) {
		t.Fatalf("alt API key err = %v, want ErrAccountSubjectMismatch", err)
	}
	if vault.PutCount() != putsBeforeAlt {
		t.Fatalf("vault writes increased on alt API key: got %d, want %d", vault.PutCount(), putsBeforeAlt)
	}

	// Unauthorized key rejected with ErrInvalidCredential.
	_, err = engine.AuthenticateAPIKey(context.Background(), "grok-invalid", "", APIKeyRequest{
		Provider:    ProviderGrok,
		Credential:  "xai-revoked-key",
		UserInfoURL: apiSrv.URL + "/v1/api-key",
	})
	if !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("revoked key err = %v, want ErrInvalidCredential", err)
	}

	// Models-only verification produces deterministic fingerprint CanonicalSubjectID without leaking raw key.
	modelsSlot, err := engine.AuthenticateAPIKey(context.Background(), "claude-key-slot", "", APIKeyRequest{
		Provider:   ProviderClaude,
		Credential: "sk-ant-models-secret",
		ModelsURL:  apiSrv.URL + "/v1/models",
		UseModels:  true,
	})
	if err != nil {
		t.Fatalf("models endpoint API key verification failed: %v", err)
	}
	if !strings.HasPrefix(string(modelsSlot.CanonicalSubjectID), "claude:keyfp:") {
		t.Fatalf("unexpected models CanonicalSubjectID = %q", modelsSlot.CanonicalSubjectID)
	}
	if strings.Contains(string(modelsSlot.CanonicalSubjectID), "sk-ant-models-secret") {
		t.Fatalf("CanonicalSubjectID leaked raw API key")
	}
}

func TestT13_SameAccountStoreConcurrentSafety(t *testing.T) {
	vault := newSpyVault()
	store := NewSameAccountStore(vault, nil, nil)

	const slotKey = "slot-concurrent-primary"
	primarySub, err := BuildCanonicalSubjectID(ProviderCodex, "acct_concurrent_primary")
	if err != nil {
		t.Fatal(err)
	}
	altSub, err := BuildCanonicalSubjectID(ProviderCodex, "acct_concurrent_alt")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.SaveAuthResult(slotKey, "", AuthResult{
		Provider:           ProviderCodex,
		Flow:               FlowLoopbackPKCE,
		CanonicalSubjectID: primarySub,
		Secret:             TokenSecret{AccessToken: "primary-initial"},
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var altRejected atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := store.SaveAuthResult(slotKey, primarySub, AuthResult{
				Provider:           ProviderCodex,
				Flow:               FlowLoopbackPKCE,
				CanonicalSubjectID: primarySub,
				Secret:             TokenSecret{AccessToken: "primary-refreshed"},
			})
			if err != nil {
				t.Errorf("matching concurrent refresh failed: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			_, err := store.SaveAuthResult(slotKey, "", AuthResult{
				Provider:           ProviderCodex,
				Flow:               FlowLoopbackPKCE,
				CanonicalSubjectID: altSub,
				Secret:             TokenSecret{AccessToken: "alt-forbidden"},
			})
			if errors.Is(err, ErrAccountSubjectMismatch) {
				altRejected.Add(1)
			} else {
				t.Errorf("expected ErrAccountSubjectMismatch, got %v", err)
			}
		}()
	}
	wg.Wait()

	if altRejected.Load() != 8 {
		t.Fatalf("altRejected = %d, want 8", altRejected.Load())
	}
	sec, err := store.LoadSecret(slotKey)
	if err != nil {
		t.Fatalf("LoadSecret failed: %v", err)
	}
	if sec.AccessToken == "alt-forbidden" {
		t.Fatalf("alt secret overwrote primary slot under concurrency")
	}
}
