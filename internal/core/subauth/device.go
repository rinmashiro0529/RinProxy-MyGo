package subauth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultDeviceInterval     = 5 * time.Second
	defaultDeviceSlowDownStep = 5 * time.Second
	defaultDeviceExpiresIn    = 10 * time.Minute
)

// DeviceAuthRequest configures an OAuth 2.0 Device Authorization Flow (RFC 8628).
type DeviceAuthRequest struct {
	Provider      ProviderID
	DeviceAuthURL string
	TokenURL      string
	UserInfoURL   string
	ClientID      string
	Scopes        []string
	ExtraParams   map[string]string
	SkipUserInfo  bool
	// SlowDownStep overrides the RFC 8628 slow_down backoff increment (default 5s).
	SlowDownStep time.Duration
}

// DevicePrompt contains the user-facing verification code and URI returned by
// the provider's device authorization endpoint.
type DevicePrompt struct {
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresAt               time.Time
	Interval                time.Duration
}

// DeviceSession tracks an in-progress device authorization flow until token polling completes.
type DeviceSession struct {
	Provider ProviderID
	Prompt   DevicePrompt

	engine       *Engine
	deviceCode   []byte
	tokenURL     string
	userInfoURL  string
	clientID     string
	skipUserInfo bool
	slowDownStep time.Duration
}

// StartDeviceAuth requests a device_code, user_code, and verification_uri from
// the provider's device authorization endpoint.
func (e *Engine) StartDeviceAuth(ctx context.Context, req DeviceAuthRequest) (*DeviceSession, error) {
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
	if !spec.SupportsFlow(FlowDeviceCode) {
		return nil, ErrUnsupportedFlow
	}

	deviceAuthURL := firstNonEmpty(req.DeviceAuthURL, spec.DeviceAuthURL)
	tokenURL := firstNonEmpty(req.TokenURL, spec.TokenURL)
	userInfoURL := firstNonEmpty(req.UserInfoURL, spec.UserInfoURL)
	clientID := firstNonEmpty(req.ClientID, spec.ClientID)
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = spec.Scopes
	}
	if deviceAuthURL == "" || tokenURL == "" || clientID == "" {
		return nil, ErrUnsupportedFlow
	}

	form := url.Values{}
	form.Set("client_id", clientID)
	if len(scopes) > 0 {
		form.Set("scope", strings.Join(scopes, " "))
	}
	for k, v := range req.ExtraParams {
		if strings.TrimSpace(k) != "" {
			form.Set(k, v)
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, deviceAuthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("Accept", "application/json")

	status, body, _, err := e.doBounded(httpReq)
	if err != nil {
		return nil, err
	}
	defer clear(body)

	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("%w: device auth status %d", ErrTokenExchangeFailed, status)
	}

	var payload struct {
		DeviceCode              string  `json:"device_code"`
		UserCode                string  `json:"user_code"`
		VerificationURI         string  `json:"verification_uri"`
		VerificationURL         string  `json:"verification_url"`
		VerificationURIComplete string  `json:"verification_uri_complete"`
		ExpiresIn               float64 `json:"expires_in"`
		Interval                float64 `json:"interval"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("%w: invalid device auth response", ErrTokenExchangeFailed)
	}

	deviceCode := strings.TrimSpace(payload.DeviceCode)
	userCode := strings.TrimSpace(payload.UserCode)
	verifyURI := firstNonEmpty(strings.TrimSpace(payload.VerificationURI), strings.TrimSpace(payload.VerificationURL))
	if deviceCode == "" || userCode == "" || verifyURI == "" {
		return nil, fmt.Errorf("%w: incomplete device auth response", ErrTokenExchangeFailed)
	}

	now := e.clock.NowUTC()
	expiresIn := defaultDeviceExpiresIn
	if payload.ExpiresIn > 0 {
		expiresIn = time.Duration(payload.ExpiresIn * float64(time.Second))
	}
	interval := defaultDeviceInterval
	if payload.Interval > 0 {
		interval = time.Duration(payload.Interval * float64(time.Second))
	}
	step := req.SlowDownStep
	if step <= 0 {
		step = defaultDeviceSlowDownStep
	}

	return &DeviceSession{
		Provider: spec.ID,
		Prompt: DevicePrompt{
			UserCode:                userCode,
			VerificationURI:         verifyURI,
			VerificationURIComplete: strings.TrimSpace(payload.VerificationURIComplete),
			ExpiresAt:               now.Add(expiresIn),
			Interval:                interval,
		},
		engine:       e,
		deviceCode:   []byte(deviceCode),
		tokenURL:     tokenURL,
		userInfoURL:  userInfoURL,
		clientID:     clientID,
		skipUserInfo: req.SkipUserInfo,
		slowDownStep: step,
	}, nil
}

// PollDeviceToken polls the provider's token endpoint honoring interval and
// slow_down backoff within ctx and the device code expiration deadline.
func (s *DeviceSession) PollDeviceToken(ctx context.Context) (AuthResult, error) {
	if s == nil || s.engine == nil || len(s.deviceCode) == 0 {
		return AuthResult{}, ErrTokenExchangeFailed
	}
	defer func() {
		clear(s.deviceCode)
		s.deviceCode = nil
	}()

	interval := s.Prompt.Interval
	if interval <= 0 {
		interval = defaultDeviceInterval
	}
	step := s.slowDownStep
	if step <= 0 {
		step = defaultDeviceSlowDownStep
	}

	for {
		if err := ctx.Err(); err != nil {
			return AuthResult{}, err
		}
		now := s.engine.clock.NowUTC()
		if !now.Before(s.Prompt.ExpiresAt) {
			return AuthResult{}, ErrDeviceExpired
		}

		waitDur := interval
		if remaining := s.Prompt.ExpiresAt.Sub(now); waitDur > remaining {
			waitDur = remaining
		}
		timer := s.engine.clock.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return AuthResult{}, ctx.Err()
		case <-timer.C():
		}

		if !s.engine.clock.NowUTC().Before(s.Prompt.ExpiresAt) {
			return AuthResult{}, ErrDeviceExpired
		}

		form := url.Values{}
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		form.Set("device_code", string(s.deviceCode))
		form.Set("client_id", s.clientID)

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			return AuthResult{}, err
		}
		httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		httpReq.Header.Set("Accept", "application/json")

		status, body, _, err := s.engine.doBounded(httpReq)
		if err != nil {
			return AuthResult{}, err
		}

		var errResp struct {
			Error       string  `json:"error"`
			Description string  `json:"error_description"`
			Interval    float64 `json:"interval"`
		}
		_ = json.Unmarshal(body, &errResp)
		errCode := strings.ToLower(strings.TrimSpace(errResp.Error))

		switch errCode {
		case "authorization_pending":
			clear(body)
			continue
		case "slow_down":
			clear(body)
			interval += step
			if errResp.Interval > 0 {
				serverInterval := time.Duration(errResp.Interval * float64(time.Second))
				if serverInterval > interval {
					interval = serverInterval
				}
			}
			continue
		case "expired_token":
			clear(body)
			return AuthResult{}, ErrDeviceExpired
		case "access_denied":
			clear(body)
			return AuthResult{}, ErrDeviceAccessDenied
		}

		if status < 200 || status >= 300 || errCode != "" {
			clear(body)
			if errCode != "" {
				return AuthResult{}, fmt.Errorf("%w: %s", ErrTokenExchangeFailed, errCode)
			}
			return AuthResult{}, fmt.Errorf("%w: token poll status %d", ErrTokenExchangeFailed, status)
		}

		result, err := s.engine.finishOAuthTokenBody(ctx, oauthTokenExchangeParams{
			Provider:     s.Provider,
			Flow:         FlowDeviceCode,
			TokenURL:     s.tokenURL,
			UserInfoURL:  s.userInfoURL,
			SkipUserInfo: s.skipUserInfo,
		}, body)
		clear(body)
		return result, err
	}
}
