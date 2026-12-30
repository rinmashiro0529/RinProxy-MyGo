package subauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	pkceEntropyBytes = 32
	pkceMethodS256   = "S256"
)

// PKCERequest configures an OAuth 2.0 Loopback PKCE (S256) authentication session.
type PKCERequest struct {
	Provider     ProviderID
	AuthURL      string
	TokenURL     string
	UserInfoURL  string
	ClientID     string
	Scopes       []string
	CallbackPath string
	ExtraParams  map[string]string
	SkipUserInfo bool
}

type pkceCallbackResult struct {
	code string
	err  error
}

// PKCESession represents an active ephemeral loopback PKCE authorization session.
// The bound 127.0.0.1 listener closes immediately on the very first callback packet
// or when Close/cancellation occurs.
type PKCESession struct {
	Provider            ProviderID
	AuthorizeURL        string
	RedirectURI         string
	State               string
	CodeChallenge       string
	CodeChallengeMethod string

	engine       *Engine
	tokenURL     string
	userInfoURL  string
	clientID     string
	skipUserInfo bool

	verifierMu sync.Mutex
	verifier   []byte

	listener   *onceListener
	server     *http.Server
	callbackCh chan pkceCallbackResult
	serveDone  chan struct{}
	closeOnce  sync.Once
}

// GeneratePKCEVerifier creates a 32-byte CSPRNG RFC 7636 code_verifier encoded as
// base64url without padding, returning the raw ASCII bytes so callers can clear them.
func GeneratePKCEVerifier() ([]byte, error) {
	raw := make([]byte, pkceEntropyBytes)
	defer clear(raw)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	encoded := make([]byte, base64.RawURLEncoding.EncodedLen(len(raw)))
	base64.RawURLEncoding.Encode(encoded, raw)
	return encoded, nil
}

// ComputePKCES256Challenge computes the RFC 7636 S256 code_challenge for verifier.
func ComputePKCES256Challenge(verifier []byte) string {
	sum := sha256.Sum256(verifier)
	defer clear(sum[:])
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// GenerateOAuthState creates a 32-byte CSPRNG OAuth state token encoded as base64url.
func GenerateOAuthState() (string, error) {
	raw := make([]byte, pkceEntropyBytes)
	defer clear(raw)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// onceListener wraps a net.Listener and closes the underlying listening socket
// immediately upon accepting the very first connection, preventing port lingering
// or callback replay.
type onceListener struct {
	net.Listener
	accepted atomic.Bool
	closed   atomic.Bool
}

func newOnceListener(ln net.Listener) *onceListener {
	return &onceListener{Listener: ln}
}

func (l *onceListener) Accept() (net.Conn, error) {
	if !l.accepted.CompareAndSwap(false, true) {
		_ = l.Close()
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	// Close the listening socket immediately after accepting the first connection
	// so any second dial/callback attempt fails to connect.
	_ = l.Close()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (l *onceListener) Close() error {
	if l.closed.CompareAndSwap(false, true) {
		return l.Listener.Close()
	}
	return nil
}

// StartPKCE binds an ephemeral 127.0.0.1:0 loopback callback listener, generates
// CSPRNG PKCE S256 verifier/challenge and state, and returns a PKCESession.
func (e *Engine) StartPKCE(ctx context.Context, req PKCERequest) (*PKCESession, error) {
	if e == nil || e.http == nil {
		return nil, ErrHTTPClientUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	spec, ok := LookupProvider(req.Provider)
	if !ok {
		return nil, ErrUnsupportedProvider
	}
	if !spec.SupportsFlow(FlowLoopbackPKCE) {
		return nil, ErrUnsupportedFlow
	}

	authURL := firstNonEmpty(req.AuthURL, spec.AuthURL)
	tokenURL := firstNonEmpty(req.TokenURL, spec.TokenURL)
	userInfoURL := firstNonEmpty(req.UserInfoURL, spec.UserInfoURL)
	clientID := firstNonEmpty(req.ClientID, spec.ClientID)
	callbackPath := firstNonEmpty(req.CallbackPath, spec.CallbackPath, "/callback")
	if !strings.HasPrefix(callbackPath, "/") {
		callbackPath = "/" + callbackPath
	}
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = spec.Scopes
	}
	if authURL == "" || tokenURL == "" || clientID == "" {
		return nil, ErrUnsupportedFlow
	}

	verifier, err := GeneratePKCEVerifier()
	if err != nil {
		return nil, err
	}
	challenge := ComputePKCES256Challenge(verifier)
	state, err := GenerateOAuthState()
	if err != nil {
		clear(verifier)
		return nil, err
	}

	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		clear(verifier)
		return nil, err
	}
	tcpAddr, ok := rawLn.Addr().(*net.TCPAddr)
	if !ok || !tcpAddr.IP.IsLoopback() {
		_ = rawLn.Close()
		clear(verifier)
		return nil, ErrCallbackFailed
	}

	onceLn := newOnceListener(rawLn)
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", tcpAddr.Port, callbackPath)

	parsedAuth, err := url.Parse(authURL)
	if err != nil || parsedAuth.Scheme == "" || parsedAuth.Host == "" {
		_ = onceLn.Close()
		clear(verifier)
		return nil, ErrCallbackFailed
	}
	q := parsedAuth.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", pkceMethodS256)
	for k, v := range req.ExtraParams {
		if strings.TrimSpace(k) != "" {
			q.Set(k, v)
		}
	}
	parsedAuth.RawQuery = q.Encode()

	callbackCh := make(chan pkceCallbackResult, 1)
	var handled atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Ensure listener is closed on the very first HTTP packet received.
		_ = onceLn.Close()
		w.Header().Set("Connection", "close")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")

		if !handled.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte("callback already consumed"))
			return
		}

		res := handlePKCECallback(r, callbackPath, state)
		if res.err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("authentication failed"))
		} else {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("authentication complete"))
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case callbackCh <- res:
		default:
		}
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	srv.SetKeepAlivesEnabled(false)

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(onceLn)
	}()

	return &PKCESession{
		Provider:            spec.ID,
		AuthorizeURL:        parsedAuth.String(),
		RedirectURI:         redirectURI,
		State:               state,
		CodeChallenge:       challenge,
		CodeChallengeMethod: pkceMethodS256,
		engine:              e,
		tokenURL:            tokenURL,
		userInfoURL:         userInfoURL,
		clientID:            clientID,
		skipUserInfo:        req.SkipUserInfo,
		verifier:            verifier,
		listener:            onceLn,
		server:              srv,
		callbackCh:          callbackCh,
		serveDone:           serveDone,
	}, nil
}

func handlePKCECallback(r *http.Request, expectedPath, expectedState string) pkceCallbackResult {
	if r.Method != http.MethodGet {
		return pkceCallbackResult{err: fmt.Errorf("%w: unexpected method %s", ErrCallbackFailed, r.Method)}
	}
	if r.URL.Path != expectedPath {
		return pkceCallbackResult{err: fmt.Errorf("%w: unexpected callback path %q", ErrCallbackFailed, r.URL.Path)}
	}
	gotState := r.URL.Query().Get("state")
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(expectedState)) != 1 {
		return pkceCallbackResult{err: ErrStateMismatch}
	}
	if errCode := strings.TrimSpace(r.URL.Query().Get("error")); errCode != "" {
		return pkceCallbackResult{err: fmt.Errorf("%w: %s", ErrCallbackFailed, errCode)}
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" || hasControlChars(code) {
		return pkceCallbackResult{err: fmt.Errorf("%w: missing authorization code", ErrCallbackFailed)}
	}
	return pkceCallbackResult{code: code}
}

// WaitAndExchange waits for the single loopback callback packet, closes the
// loopback server, exchanges the authorization code with PKCE code_verifier via
// the injected HTTPDoer, and resolves the provider's CanonicalSubjectID.
func (s *PKCESession) WaitAndExchange(ctx context.Context) (AuthResult, error) {
	if s == nil || s.engine == nil {
		return AuthResult{}, ErrCallbackFailed
	}
	defer s.clearVerifier()

	var cb pkceCallbackResult
	select {
	case <-ctx.Done():
		s.Close()
		return AuthResult{}, ctx.Err()
	case cb = <-s.callbackCh:
		// Listener is already closed by onceListener; wait briefly for the single
		// callback response write to flush before releasing server resources.
		s.shutdownGracefully()
	}
	if cb.err != nil {
		return AuthResult{}, cb.err
	}

	verifier := s.takeVerifier()
	defer clear(verifier)
	if len(verifier) == 0 {
		return AuthResult{}, ErrCallbackFailed
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", cb.code)
	form.Set("redirect_uri", s.RedirectURI)
	form.Set("client_id", s.clientID)
	form.Set("code_verifier", string(verifier))

	return s.engine.exchangeOAuthToken(ctx, oauthTokenExchangeParams{
		Provider:     s.Provider,
		Flow:         FlowLoopbackPKCE,
		TokenURL:     s.tokenURL,
		UserInfoURL:  s.userInfoURL,
		SkipUserInfo: s.skipUserInfo,
		Form:         form,
	})
}

// Close immediately stops the loopback listener and HTTP server and zeroes
// the PKCE code_verifier buffer.
func (s *PKCESession) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		if s.listener != nil {
			_ = s.listener.Close()
		}
		if s.server != nil {
			_ = s.server.Close()
		}
		if s.serveDone != nil {
			<-s.serveDone
		}
	})
	s.clearVerifier()
}

func (s *PKCESession) shutdownGracefully() {
	s.closeOnce.Do(func() {
		if s.listener != nil {
			_ = s.listener.Close()
		}
		if s.server != nil {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.server.Shutdown(shutdownCtx)
		}
		if s.serveDone != nil {
			<-s.serveDone
		}
	})
}

func (s *PKCESession) takeVerifier() []byte {
	s.verifierMu.Lock()
	defer s.verifierMu.Unlock()
	v := s.verifier
	s.verifier = nil
	return v
}

func (s *PKCESession) clearVerifier() {
	s.verifierMu.Lock()
	defer s.verifierMu.Unlock()
	clear(s.verifier)
	s.verifier = nil
}
