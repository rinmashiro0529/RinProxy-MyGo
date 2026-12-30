// Package chat owns single-hop inference requests. It does not use the
// management transport, credentials, coordinator, or an HTTP cookie jar.
package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

var (
	ErrUserStop          = errors.New("userStop")
	ErrConnectionChanged = errors.New("connectionChanged")
)

// Failure contains only local classifications, never provider text or headers.
type Failure struct {
	Kind   string
	Status int
}

func (f *Failure) Error() string { return f.Kind + ":" + strconv.Itoa(f.Status) }

type Model struct {
	ContextWindow int    `json:"contextWindow"`
	ID            string `json:"id"`
	Owner         string `json:"owned_by"`
	MaxTokens     int    `json:"max_output_tokens,omitempty"`
}

type Engine struct {
	mu            sync.Mutex
	wire          http.RoundTripper
	now           func() time.Time
	current       *Binding
	relay         LocalRelay
	responsesOpts ResponsesOptions
}

func NewEngine(wire http.RoundTripper) *Engine {
	if wire == nil || wire == http.DefaultTransport {
		wire = newSafeInferenceTransport()
	}
	return &Engine{wire: wire, now: time.Now}
}

func newSafeInferenceTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	tr := base.Clone()
	origDial := tr.DialContext
	if origDial == nil {
		origDial = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || host == "" || port == "" || strings.Contains(host, "%") {
			return nil, errors.New("invalid inference address")
		}
		lower := strings.ToLower(host)
		if strings.HasSuffix(lower, ".") || strings.HasSuffix(lower, ".localhost") {
			return nil, errors.New("forbidden inference host")
		}
		if ip, ipErr := netip.ParseAddr(host); ipErr == nil && (ip.Zone() != "" || ip.Unmap().IsUnspecified()) {
			return nil, errors.New("forbidden inference address")
		}
		if strings.EqualFold(host, "localhost") {
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("localhost resolution failed")
			}
			for _, ip := range ips {
				if !ip.IsValid() || ip.Zone() != "" || !ip.Unmap().IsLoopback() {
					return nil, errors.New("non-loopback localhost address")
				}
			}
			return origDial(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
		}
		return origDial(ctx, network, addr)
	}
	tr.RegisterProtocol("http", loopbackInferenceGate{})
	return tr
}

type loopbackInferenceGate struct{}

func (loopbackInferenceGate) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || !validBindingURL(req.URL) || req.URL.Scheme != "http" {
		if req != nil && req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errors.New("non-loopback plaintext HTTP rejected")
	}
	return nil, http.ErrSkipAltProtocol
}

func validBindingURL(u *url.URL) bool {
	if u == nil || u.Host == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, "%") {
		return false
	}
	lower := strings.ToLower(host)
	if strings.HasSuffix(lower, ".") || strings.HasSuffix(lower, ".localhost") {
		return false
	}
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || !strings.HasPrefix(u.Host, "[") || ip.Zone() != "" || ip.Unmap().IsUnspecified() {
			return false
		}
	} else if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.Unmap().IsUnspecified() {
			return false
		}
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return domain.IsLoopbackHost(host)
	default:
		return false
	}
}

func (e *Engine) newBindingLocked(server domain.CPAServer, key domain.CPAClientAPIKey, revision uint64) *Binding {
	life, cancel := context.WithCancelCause(context.Background())
	now := e.now
	if now == nil {
		now = time.Now
	}
	b := &Binding{
		server:        server,
		key:           key,
		revision:      revision,
		wire:          e.wire,
		now:           now,
		life:          life,
		cancel:        cancel,
		relay:         e.relay,
		responsesOpts: e.responsesOpts,
		profiles:      make(map[string]profile),
	}
	context.AfterFunc(life, b.closeAllIdleWS)
	return b
}

// Bind retires the previous handle even for a rebind to the same server.
func (e *Engine) Bind(server domain.CPAServer, key domain.CPAClientAPIKey, revision uint64) (*Binding, error) {
	if server.Identifier() == "" || key == (domain.CPAClientAPIKey{}) ||
		(server.Scheme() != "https" && (server.Scheme() != "http" || server.TrustZone() != domain.TrustZoneLoopback)) {
		return nil, &Failure{"invalidBinding", 0}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.current != nil {
		e.current.cancel(ErrConnectionChanged)
	}
	e.current = e.newBindingLocked(server, key, revision)
	return e.current, nil
}

// NewDetachedBinding creates an isolated node binding (e.g. for cross-node Arena lanes)
// without cancelling or replacing the primary bound session on Engine.
func (e *Engine) NewDetachedBinding(server domain.CPAServer, key domain.CPAClientAPIKey, revision uint64) (*Binding, error) {
	if server.Identifier() == "" || key == (domain.CPAClientAPIKey{}) ||
		(server.Scheme() != "https" && (server.Scheme() != "http" || server.TrustZone() != domain.TrustZoneLoopback)) {
		return nil, &Failure{"invalidBinding", 0}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.newBindingLocked(server, key, revision), nil
}

func (e *Engine) Unbind() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.current != nil {
		e.current.cancel(ErrConnectionChanged)
		e.current = nil
	}
}

type Binding struct {
	server   domain.CPAServer
	key      domain.CPAClientAPIKey
	revision uint64
	wire     http.RoundTripper
	now      func() time.Time
	life     context.Context
	cancel   context.CancelCauseFunc

	relayMu sync.RWMutex
	relay   LocalRelay

	wsMu          sync.Mutex
	responsesOpts ResponsesOptions
	wsIdle        map[string]ResponsesWSConn

	mu         sync.Mutex
	catalogID  uint64
	generation uint64
	profiles   map[string]profile
}

func (b *Binding) Close() {
	if b != nil {
		b.cancel(ErrConnectionChanged)
		b.closeAllIdleWS()
	}
}

// profileFor snapshots both capability sets and their refresh generation under
// one lock. In-flight sends can update only the generation they observed.
func (b *Binding) profileFor(model string) (profile, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.profiles[model], b.generation
}

func (*Binding) String() string     { return "<inference binding>" }
func (b *Binding) GoString() string { return b.String() }

func (b *Binding) operation(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(b.life, func() { cancel(ErrConnectionChanged) })
	if b.life.Err() != nil {
		cancel(ErrConnectionChanged)
	}
	return ctx, func() { stop(); cancel(nil) }
}

func (b *Binding) cancelled(ctx context.Context) *Failure {
	switch {
	case b.life.Err() != nil || errors.Is(context.Cause(ctx), ErrConnectionChanged):
		return &Failure{"connectionChanged", 0}
	case errors.Is(context.Cause(ctx), ErrUserStop):
		return &Failure{"userStop", 0}
	case ctx.Err() != nil:
		return &Failure{"externalCancellation", 0}
	}
	return nil
}

// Map the typed key straight into the final Anthropic header. No plaintext
// getter, externally selectable header name, or intermediate Bearer request.
type anthropicAuth http.Header

func (h anthropicAuth) Set(_ string, bearer string) {
	http.Header(h).Set("x-api-key", strings.TrimPrefix(bearer, "Bearer "))
}

func (b *Binding) newRequest(ctx context.Context, path string, body []byte) (*http.Request, *Failure) {
	method, accept := http.MethodGet, "application/json"
	if body != nil {
		method, accept = http.MethodPost, "text/event-stream"
	}
	root := b.server.Identifier()
	withoutScheme := strings.TrimPrefix(strings.TrimPrefix(root, "https://"), "http://")
	if !strings.HasSuffix(withoutScheme, "/v1") {
		root += "/v1"
	}
	req, err := http.NewRequestWithContext(ctx, method, root+"/"+path, bytes.NewReader(body))
	if err != nil || !validBindingURL(req.URL) {
		return nil, &Failure{"invalidBinding", 0}
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("Cache-Control", "no-store")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var auth domain.HeaderSetter = req.Header
	if path == "messages" {
		auth = anthropicAuth(req.Header)
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if err = b.key.SetBearer(auth); err != nil {
		return nil, &Failure{"invalidBinding", 0}
	}
	return req, b.cancelled(ctx)
}

func (b *Binding) roundTrip(req *http.Request) (*http.Response, func(), *Failure) {
	resp, err := b.wire.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return nil, nil, &Failure{"network", 0}
	}
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	stop := context.AfterFunc(req.Context(), closeBody)
	return resp, func() { stop(); closeBody() }, nil
}

func httpFailure(status int) *Failure {
	kind := "requestRejected"
	switch {
	case status >= 300 && status < 400:
		kind = "redirectRefused"
	case status == 429:
		kind = "rateLimited"
	case status == 404 || status == 405 || status == 501:
		kind = "endpointUnavailable"
	}
	return &Failure{kind, status}
}

// Models supersedes earlier catalog reads. Only an accepted success starts
// a new capability generation; an in-flight stream cannot repopulate it.
func (b *Binding) Models(parent context.Context) ([]Model, error) {
	ctx, end := b.operation(parent)
	defer end()
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	b.mu.Lock()
	b.catalogID++
	id := b.catalogID
	b.mu.Unlock()
	models, f := b.readModels(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	if stopped := b.cancelled(ctx); stopped != nil {
		return nil, stopped
	}
	if b.catalogID != id {
		return nil, &Failure{"superseded", 0}
	}
	if f != nil {
		return nil, f
	}
	b.generation++
	clear(b.profiles)
	return models, nil
}

func (b *Binding) readModels(ctx context.Context) ([]Model, *Failure) {
	var (
		req       *http.Request
		resp      *http.Response
		closeBody func()
		f         *Failure
	)
	if relay := b.activeRelay(); relay != nil {
		req, f = b.newRelayRequest(ctx, "models", nil)
		if f != nil {
			return nil, f
		}
		resp, closeBody, f = b.roundTripRelay(relay, req, nil, nil)
	} else {
		req, f = b.newRequest(ctx, "models", nil)
		if f != nil {
			return nil, f
		}
		resp, closeBody, f = b.roundTrip(req)
	}
	if f != nil {
		return nil, f
	}
	defer closeBody()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, httpFailure(resp.StatusCode)
	}
	const limit = 4 << 20
	invalid := &Failure{"invalidCatalog", resp.StatusCode}
	if resp.ContentLength > limit {
		return nil, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var root struct{ Data []json.RawMessage }
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &root) != nil || root.Data == nil {
		return nil, invalid
	}
	out := make([]Model, 0, len(root.Data))
	seen := make(map[string]bool)
	for _, row := range root.Data {
		var m Model
		if json.Unmarshal(row, &m) != nil {
			continue
		}
		var limits struct {
			Length int `json:"context_length"`
			Window int `json:"context_window"`
			Max    int `json:"max_context_length"`
		}
		_ = json.Unmarshal(row, &limits)
		m.ContextWindow = 0
		for _, n := range []int{limits.Length, limits.Window, limits.Max} {
			if n > 0 {
				m.ContextWindow = n
				break
			}
		}
		m.ID = strings.TrimSpace(m.ID)
		if m.ID != "" && !seen[m.ID] {
			out = append(out, m)
			seen[m.ID] = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
