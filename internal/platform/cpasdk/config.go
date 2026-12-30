package cpasdk

import (
	"context"
	"net/http"
	"strings"
)

// OutboundExecutor performs a single outbound HTTP request. *http.Client
// satisfies this interface directly.
type OutboundExecutor interface {
	Do(req *http.Request) (*http.Response, error)
}

// OutboundExecutorFunc adapts a plain function to OutboundExecutor.
type OutboundExecutorFunc func(req *http.Request) (*http.Response, error)

func (f OutboundExecutorFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

// ExecutorWrapper wraps the outbound executor registered with Driver, mirroring
// CLIProxyAPI/v8's cliproxy.ExecutorWrapper hook. Returning nil keeps next.
type ExecutorWrapper func(next OutboundExecutor) OutboundExecutor

// CredentialRecord describes one credential loaded for the driver.
// Secret fields (APIKey) must never be emitted to logs or telemetry.
type CredentialRecord struct {
	ID        string
	Provider  string
	AccountID string
	BaseURL   string
	APIKey    string
	Models    []string
	Disabled  bool
}

// RuntimeConfig configures the CLIProxyAPI/v8 public SDK driver.
// RequestRetry and MaxRetryInterval are unconditionally forced to 0 so no
// hidden inner sleep or retry loop can bypass the shared ports.RetryBudget.
type RuntimeConfig struct {
	Name             string
	UpstreamBaseURL  string
	ProviderID       string
	AccountID        string
	APIKey           string
	AuthDir          string
	Models           []string
	RequestRetry     int
	MaxRetryInterval int
	HTTPClient       *http.Client
	ExecutorWrapper  ExecutorWrapper
	CredentialLoader func(ctx context.Context) ([]CredentialRecord, error)
	ModelLoader      func(ctx context.Context) ([]string, error)
	ExtraHeaders     http.Header
}

// NormalizeConfig returns a copy of cfg with inner retry settings hard-locked
// to zero (RequestRetry = 0, MaxRetryInterval = 0).
func NormalizeConfig(cfg RuntimeConfig) RuntimeConfig {
	out := cfg
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = "cpa-sdk"
	}
	out.UpstreamBaseURL = strings.TrimRight(strings.TrimSpace(out.UpstreamBaseURL), "/")
	out.ProviderID = strings.TrimSpace(out.ProviderID)
	out.AccountID = strings.TrimSpace(out.AccountID)
	out.AuthDir = strings.TrimSpace(out.AuthDir)

	// Hard invariant: zero inner retries and zero inner cooldown sleeps.
	// Outbound attempts are governed exclusively by ports.RetryBudget via
	// BudgetGuardRoundTripper (attached through sdk/httptransport.Decorator).
	out.RequestRetry = 0
	out.MaxRetryInterval = 0

	if len(cfg.Models) > 0 {
		out.Models = append([]string(nil), cfg.Models...)
	}
	if cfg.ExtraHeaders != nil {
		out.ExtraHeaders = cfg.ExtraHeaders.Clone()
	}
	return out
}
