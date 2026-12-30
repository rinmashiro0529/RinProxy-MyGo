package chat

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/ports"
)

type relayRequestIDCtxKey struct{}

func withRelayRequestID(ctx context.Context, reqID string) context.Context {
	reqID = strings.TrimSpace(reqID)
	if reqID == "" {
		return ctx
	}
	return context.WithValue(ctx, relayRequestIDCtxKey{}, reqID)
}

// LocalRelay bridges built-in Studio Chat into the in-process Relay Edge data
// plane once Edge has verified storage, scanner, credential, and catalog
// readiness, preserving Binding's original logical server_identifier.
type LocalRelay interface {
	Ready() bool
	HandlesServer(serverIdentifier string) bool
	RoundTripInternal(req *http.Request, retryBudget *ports.RetryBudget, barrier *ports.PublishBarrier) (*http.Response, error)
}

func (e *Engine) SetLocalRelay(relay LocalRelay) {
	e.mu.Lock()
	e.relay = relay
	if e.current != nil {
		e.current.setRelay(relay)
	}
	e.mu.Unlock()
}

func (b *Binding) setRelay(relay LocalRelay) {
	b.relayMu.Lock()
	b.relay = relay
	b.relayMu.Unlock()
}

func (b *Binding) activeRelay() LocalRelay {
	b.relayMu.RLock()
	r := b.relay
	b.relayMu.RUnlock()
	if r == nil || !r.Ready() || !r.HandlesServer(b.server.Identifier()) {
		return nil
	}
	return r
}

func (b *Binding) newRelayRequest(ctx context.Context, path string, body []byte) (*http.Request, *Failure) {
	method, accept := http.MethodGet, "application/json"
	var reader *bytes.Reader
	if body != nil {
		method, accept = http.MethodPost, "text/event-stream"
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:8317/v1/"+path, reader)
	if err != nil {
		return nil, &Failure{"invalidBinding", 0}
	}
	req.Host = "127.0.0.1:8317"
	req.Header.Set("Accept", accept)
	req.Header.Set("Cache-Control", "no-store")
	if reqID, _ := ctx.Value(relayRequestIDCtxKey{}).(string); strings.TrimSpace(reqID) != "" {
		req.Header.Set("X-Request-Id", strings.TrimSpace(reqID))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if path == "messages" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	return req, b.cancelled(ctx)
}

func (b *Binding) roundTripRelay(relay LocalRelay, req *http.Request, retryBudget *ports.RetryBudget, barrier *ports.PublishBarrier) (*http.Response, func(), *Failure) {
	resp, err := relay.RoundTripInternal(req, retryBudget, barrier)
	if err != nil || resp == nil || resp.Body == nil {
		if f := b.cancelled(req.Context()); f != nil {
			return nil, nil, f
		}
		return nil, nil, &Failure{"network", 0}
	}
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	stop := context.AfterFunc(req.Context(), closeBody)
	return resp, func() { stop(); closeBody() }, nil
}
