package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
)

const singleflightTimeout = 30 * time.Second

var serverVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

func sanitizeServerVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 64 || !serverVersionPattern.MatchString(s) {
		return ""
	}
	return s
}

func safePluginSegment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && utf8.ValidString(s) && s != "." && s != ".." && !strings.ContainsAny(s, "/\\%?#:\x00\r\n")
}

type CPAClient struct {
	server          domain.CPAServer
	key             domain.ManagementKey
	http            ports.HTTPDoer
	coord           *transport.ManagementCoordinator
	clock           ports.Clock
	mu              sync.Mutex
	nodeLifetime    context.Context
	v8Verified      bool
	serverVersion   string
	accountPlugins  map[string]string
	providerPlugins map[string]string
	cache           map[string]cacheEntry
	flights         map[string]*flight
}

type cacheEntry struct {
	identity domain.AccountIdentity
	reader   string
	snapshot *domain.QuotaSnapshot
	blocked  bool
}

type flight struct {
	identity  domain.AccountIdentity
	reader    string
	done      chan struct{}
	cancel    context.CancelFunc
	waiters   int
	completed bool
	aborted   bool
	snapshot  *domain.QuotaSnapshot
	err       error
}

// Supply the same coordinator to every management/CAP client for this connection.
func NewCPAClient(server domain.CPAServer, key domain.ManagementKey, httpClient ports.HTTPDoer, coord *transport.ManagementCoordinator, clock ports.Clock) *CPAClient {
	if clock == nil {
		clock = ports.SystemClock{}
	}
	return &CPAClient{
		server:          server,
		key:             key,
		http:            httpClient,
		coord:           coord,
		clock:           clock,
		nodeLifetime:    context.Background(),
		accountPlugins:  map[string]string{},
		providerPlugins: map[string]string{},
		cache:           map[string]cacheEntry{},
		flights:         map[string]*flight{},
	}
}

// WithNodeLifetime binds the client's shared singleflight requests to the node's
// connection lifetime so disconnect or removal immediately aborts in-flight HTTP.
func (c *CPAClient) WithNodeLifetime(ctx context.Context) *CPAClient {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	c.nodeLifetime = ctx
	c.mu.Unlock()
	return c
}

func (c *CPAClient) lifetimeLocked() context.Context {
	if c.nodeLifetime == nil {
		return context.Background()
	}
	return c.nodeLifetime
}

func (c *CPAClient) bindLifetime(ctx context.Context) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	life := c.lifetimeLocked()
	c.mu.Unlock()
	bound, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, cancel)
	if life.Err() != nil {
		cancel()
	}
	return bound, func() {
		stop()
		cancel()
	}
}

func (c *CPAClient) IsV8Verified() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v8Verified
}

func (c *CPAClient) MarkV8Verified(version string) {
	ver := sanitizeServerVersion(version)
	c.mu.Lock()
	c.v8Verified = true
	if ver != "" {
		c.serverVersion = ver
	}
	c.mu.Unlock()
}

func (c *CPAClient) ServerVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverVersion
}

func normalizeHTTPStatus(resp ports.HTTPResponse) error {
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == 401:
		return &domain.CPAError{Kind: domain.ManagementUnauthorized, Layer: domain.Management, StatusCode: 401}
	case resp.StatusCode == 403:
		return &domain.CPAError{Kind: domain.ManagementForbidden, Layer: domain.Management, StatusCode: 403}
	case resp.StatusCode == 404 || resp.StatusCode == 501:
		return &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: resp.StatusCode}
	case resp.StatusCode == 405:
		return &domain.CPAError{Kind: domain.RequestRejected, Layer: domain.Management, StatusCode: 405}
	case resp.StatusCode == 429:
		return &domain.CPAError{Kind: domain.RateLimited, Layer: domain.Management, StatusCode: 429}
	default:
		return &domain.CPAError{Kind: domain.RequestRejected, Layer: domain.Management, StatusCode: resp.StatusCode}
	}
}

func isV8ProbeFallbackStatus(err error) (int, bool) {
	var ce *domain.CPAError
	if !errors.As(err, &ce) || ce == nil {
		return 0, false
	}
	switch ce.StatusCode {
	case 404, 405, 501:
		return ce.StatusCode, true
	}
	if ce.Kind == domain.EndpointUnavailable && ce.StatusCode == 0 {
		return 404, true
	}
	return 0, false
}

func (c *CPAClient) request(ctx context.Context, scope transport.Scope, routeKey, targetURL string, payload any) (ports.HTTPResponse, error) {
	if targetURL == "" {
		return ports.HTTPResponse{}, local(domain.InvalidServer)
	}
	var resp ports.HTTPResponse
	e := c.coord.WithLanePermit(ctx, transport.LaneInteractive, scope, routeKey, func() error {
		var req *http.Request
		var e error
		if payload == nil {
			req, e = http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		} else {
			b, err := json.Marshal(payload)
			if err != nil {
				return invalid()
			}
			req, e = http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(b))
		}
		if e != nil {
			return local(domain.InvalidServer)
		}
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		resp, e = c.http.Do(req, domain.Management)
		if e != nil {
			return e
		}
		return normalizeHTTPStatus(resp)
	})
	if e != nil {
		return ports.HTTPResponse{}, e
	}
	return resp, nil
}

// probeLegacyV0 executes at most one read-only GET /v0/management/config check
// when /v8/management/* returned 404/405/501, distinguishing legacy v6/v7 CPA
// servers from non-CPA endpoints with zero write calls.
func (c *CPAClient) probeLegacyV0(ctx context.Context, v8Status int) error {
	targetURL := c.server.ManagementEndpoint("config")
	if targetURL == "" {
		return local(domain.InvalidServer)
	}
	var (
		v0Status int
		v0Header http.Header
	)
	err := c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, "config", func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if e != nil {
			return local(domain.InvalidServer)
		}
		req.Header.Set("Accept", "application/json")
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		resp, e := c.http.Do(req, domain.Management)
		if e == nil {
			v0Status = resp.StatusCode
			v0Header = resp.Header
			return nil
		}
		var ce *domain.CPAError
		if errors.As(e, &ce) && ce != nil {
			v0Status = ce.StatusCode
			if v0Status == 0 {
				switch ce.Kind {
				case domain.ManagementUnauthorized:
					v0Status = http.StatusUnauthorized
				case domain.ManagementForbidden:
					v0Status = http.StatusForbidden
				}
			}
		}
		return e
	})
	if v0Status == http.StatusOK || v0Status == http.StatusUnauthorized || v0Status == http.StatusForbidden {
		ver := ""
		if v0Header != nil {
			ver = sanitizeServerVersion(v0Header.Get("X-Cpa-Version"))
		}
		return domain.NewLegacyV0UpgradeRequiredError(ver, v0Status)
	}
	if ctx.Err() != nil || (err != nil && failure(err).Kind == domain.Cancelled) {
		return local(domain.Cancelled)
	}
	return &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: v8Status}
}

// ProbeServerV8 verifies that the target server speaks /v8/management/*.
// 1) GET /v8/management/config -> 200 OK: marks node v8-verified and returns sanitized X-Cpa-Version.
// 2) GET /v8/management/config -> 401/403: immediately returns auth error (never probes /v0).
// 3) ONLY on 404/405/501: issues at most one read-only GET /v0/management/config; if 200/401/403,
//    returns ErrLegacyV0UpgradeRequired with zero writes; otherwise returns EndpointUnavailable.
func (c *CPAClient) ProbeServerV8(ctx context.Context) (string, error) {
	ctx, cancel := c.bindLifetime(ctx)
	defer cancel()
	r, e := c.request(ctx, transport.Scope{}, "config", c.server.V8ManagementEndpoint("config"), nil)
	if e == nil {
		ver := sanitizeServerVersion(r.Header.Get("X-Cpa-Version"))
		c.MarkV8Verified(ver)
		return ver, nil
	}
	if ce := failure(e); ce != nil && (ce.Kind == domain.ManagementUnauthorized || ce.Kind == domain.ManagementForbidden || ce.StatusCode == 401 || ce.StatusCode == 403) {
		return "", e
	}
	if status, ok := isV8ProbeFallbackStatus(e); ok {
		return "", c.probeLegacyV0(ctx, status)
	}
	return "", e
}

func (c *CPAClient) LoadInventory(ctx context.Context) (Inventory, error) {
	ctx, cancel := c.bindLifetime(ctx)
	defer cancel()
	r, e := c.request(ctx, transport.Scope{}, "credentials", c.server.V8ManagementEndpoint("credentials"), nil)
	if e != nil {
		if status, ok := isV8ProbeFallbackStatus(e); ok && !c.IsV8Verified() {
			return Inventory{}, c.probeLegacyV0(ctx, status)
		}
		return Inventory{}, e
	}
	inv, accountPlugins, providerPlugins, e := decodeInventoryWithPlugins(r.Body, c.server.Identifier(), c.clock.NowUTC())
	if e != nil {
		return Inventory{}, e
	}
	ver := sanitizeServerVersion(r.Header.Get("X-Cpa-Version"))
	inv.ServerVersion = ver
	c.mu.Lock()
	c.v8Verified = true
	if ver != "" {
		c.serverVersion = ver
	}
	c.accountPlugins = accountPlugins
	maps.Copy(c.providerPlugins, providerPlugins)
	keep := make(map[string]cacheEntry, len(inv.Accounts))
	for _, a := range inv.Accounts {
		if old, ok := c.cache[a.Identity.ID]; ok && old.identity == a.Identity && newer(old.snapshot, a.Snapshot) == old.snapshot {
			keep[a.Identity.ID] = old
		}
	}
	c.cache = keep
	c.mu.Unlock()
	return inv, nil
}

func managementBlock(e *domain.CPAError) bool {
	return e != nil && e.Layer == domain.Management && (e.Kind == domain.ManagementForbidden || e.Kind == domain.ManagementUnauthorized || e.Kind == domain.RateLimited)
}

func failure(e error) *domain.CPAError {
	if e == nil {
		return nil
	}
	var ce *domain.CPAError
	if errors.As(e, &ce) && ce != nil {
		return ce
	}
	return local(domain.InvalidResponse)
}

func (c *CPAClient) DiscoverProviders(ctx context.Context) (providers map[string]bool, capabilityWarning *domain.CPAError, err error) {
	ctx, cancel := c.bindLifetime(ctx)
	defer cancel()
	providers = map[string]bool{}
	if !c.IsV8Verified() {
		if _, e := c.ProbeServerV8(ctx); e != nil {
			return providers, nil, e
		}
	}
	add := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			providers[s] = true
		}
		return s
	}

	var v8Warning *domain.CPAError
	if r, e := c.request(ctx, transport.Scope{}, "plugins", c.server.V8ManagementEndpoint("plugins"), nil); e != nil {
		ce := failure(e)
		switch {
		case ce.Kind == domain.EndpointUnavailable:
		case managementBlock(ce) || ctx.Err() != nil || ce.Kind == domain.Cancelled:
			return providers, nil, e
		default:
			v8Warning = ce
		}
	} else {
		list := array(r.Body)
		if list == nil {
			list = array(obj(r.Body)["plugins"])
		}
		if list != nil {
			discoveredIDs := map[string]string{}
			for _, item := range list {
				m := obj(item)
				if m == nil {
					continue
				}
				supports := boolean(m["supports_quota"])
				if supports == nil || !*supports {
					continue
				}
				if eff := boolean(m["effective_enabled"]); eff != nil && !*eff {
					continue
				} else if eff == nil {
					if en := boolean(m["enabled"]); en != nil && !*en {
						continue
					}
				}
				pid := strings.TrimSpace(m.str("id"))
				if prov := add(m.str("quota_provider", "provider")); prov != "" && safePluginSegment(pid) {
					discoveredIDs[prov] = pid
				}
				for _, p := range array(m["supported_providers"]) {
					if prov := add(text(p)); prov != "" && safePluginSegment(pid) {
						discoveredIDs[prov] = pid
					}
				}
			}
			if len(discoveredIDs) > 0 {
				c.mu.Lock()
				maps.Copy(c.providerPlugins, discoveredIDs)
				c.mu.Unlock()
			}
		}
	}
	if len(providers) > 0 {
		return providers, nil, nil
	}

	// Controlled read-only Plus plugin quota allowlist for confirmed v8 nodes.
	r, e := c.request(ctx, transport.Scope{}, "quota/providers", c.server.ManagementEndpoint("quota/providers"), nil)
	if e != nil {
		ce := failure(e)
		switch {
		case ce.Kind == domain.EndpointUnavailable:
			return providers, v8Warning, nil
		case managementBlock(ce) || ctx.Err() != nil || ce.Kind == domain.Cancelled:
			return providers, nil, e
		default:
			return providers, ce, nil
		}
	}
	a := array(r.Body)
	if a == nil {
		a = array(obj(r.Body)["providers"])
	}
	if a == nil {
		return providers, local(domain.InvalidResponse), nil
	}
	for _, v := range a {
		add(text(v))
		m := obj(v)
		add(m.str("provider"))
		for _, p := range array(m["supported_providers"]) {
			add(text(p))
		}
	}
	return providers, nil, nil
}

func decodeClientKeyList(rawList []raw) []domain.CPAClientAPIKey {
	var out []domain.CPAClientAPIKey
	seen := map[domain.CPAClientAPIKey]bool{}
	for _, v := range rawList {
		k, e := domain.NewCPAClientAPIKey(text(v))
		if e == nil && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func (c *CPAClient) DiscoverClientAPIKeys(ctx context.Context) ([]domain.CPAClientAPIKey, error) {
	ctx, cancel := c.bindLifetime(ctx)
	defer cancel()

	// Primary v8 client API keys subpath.
	r, e := c.request(ctx, transport.Scope{}, "config/access/api-keys", c.server.V8ManagementEndpoint("config/access/api-keys"), nil)
	if e == nil {
		c.MarkV8Verified(r.Header.Get("X-Cpa-Version"))
		if missing(r.Body) {
			return nil, nil
		}
		if a := array(r.Body); a != nil {
			return decodeClientKeyList(a), nil
		}
		o := obj(r.Body)
		v, ok := o["api-keys"]
		if !ok {
			return nil, invalid()
		}
		if missing(v) {
			return nil, nil
		}
		a := array(v)
		if a == nil {
			return nil, invalid()
		}
		return decodeClientKeyList(a), nil
	}
	if _, fallback := isV8ProbeFallbackStatus(e); !fallback {
		return nil, e
	}

	// Fallback to full v8 config document when access.api-keys is omitted.
	r, e = c.request(ctx, transport.Scope{}, "config", c.server.V8ManagementEndpoint("config"), nil)
	if e != nil {
		if status, fallback := isV8ProbeFallbackStatus(e); fallback && !c.IsV8Verified() {
			return nil, c.probeLegacyV0(ctx, status)
		}
		return nil, e
	}
	c.MarkV8Verified(r.Header.Get("X-Cpa-Version"))
	root := obj(r.Body)
	if root == nil {
		return nil, invalid()
	}
	if access := obj(root["access"]); access != nil {
		v, ok := access["api-keys"]
		if !ok || missing(v) {
			return nil, nil
		}
		a := array(v)
		if a == nil {
			return nil, invalid()
		}
		return decodeClientKeyList(a), nil
	}
	return nil, nil
}

func reader(a domain.QuotaAccountRecord, p map[string]bool) string {
	provider := strings.ToLower(a.Identity.Provider)
	if a.SupportsPluginQuota || p[provider] {
		return "plugin"
	}
	return ""
}

func liveCache(s *domain.QuotaSnapshot, now time.Time, force, blocked bool) bool {
	if force || blocked || s == nil || s.Source != domain.Live || s.FetchedAt == nil {
		return false
	}
	age := now.Sub(*s.FetchedAt)
	return age >= 0 && age < time.Minute
}

func (c *CPAClient) FetchAccountQuota(ctx context.Context, a domain.QuotaAccountRecord, p map[string]bool, force bool) (*domain.QuotaSnapshot, error) {
	id := a.Identity.ID
	if a.Disabled {
		return nil, local(domain.AccountDisabled)
	}
	if id == "" || a.Identity.AuthIndex == "" || a.Identity.ServerIdentifier != "" && a.Identity.ServerIdentifier != c.server.Identifier() {
		return nil, local(domain.AccountNotFound)
	}
	route := reader(a, p)
	if route == "" {
		return nil, local(domain.UnsupportedProvider)
	}
	for {
		if ctx.Err() != nil {
			return nil, local(domain.Cancelled)
		}
		c.mu.Lock()
		life := c.lifetimeLocked()
		if life.Err() != nil {
			c.mu.Unlock()
			return nil, local(domain.Cancelled)
		}
		if e := c.coord.Check(transport.AccountScope(id)); e != nil {
			if managementBlock(failure(e)) {
				old := c.cache[id]
				old.blocked = true
				c.cache[id] = old
			}
			c.mu.Unlock()
			return nil, e
		}
		f := c.flights[id]
		// A reloaded record can reuse an ID with a different upstream binding or reader.
		// Serialize against the old request, but never share its result or cancel it.
		if f != nil && (f.identity != a.Identity || f.reader != route) {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, local(domain.Cancelled)
			case <-life.Done():
				return nil, local(domain.Cancelled)
			case <-f.done:
				continue
			}
		}
		if f == nil {
			old := c.cache[id]
			if old.identity == a.Identity && old.reader == route && liveCache(old.snapshot, c.clock.NowUTC(), force, old.blocked || managementBlock(a.LastError)) {
				c.mu.Unlock()
				return copySnapshot(old.snapshot), nil
			}
			// Derive directly from nodeLifetime (never WithoutCancel) so node disconnect
			// immediately cancels upstream HTTP while decoupling from individual caller ctx.
			shared, cancel := context.WithTimeout(life, singleflightTimeout)
			f = &flight{
				identity: a.Identity,
				reader:   route,
				done:     make(chan struct{}),
				cancel:   cancel,
				waiters:  1,
			}
			c.flights[id] = f
			go c.runFlight(shared, a, route, f)
		} else {
			f.waiters++
		}
		c.mu.Unlock()

		select {
		case <-ctx.Done():
			var cancelUpstream context.CancelFunc
			c.mu.Lock()
			f.waiters--
			if f.waiters == 0 && !f.completed {
				f.aborted = true
				if c.flights[id] == f {
					delete(c.flights, id)
				}
				cancelUpstream = f.cancel
			}
			c.mu.Unlock()
			if cancelUpstream != nil {
				cancelUpstream()
			}
			return nil, local(domain.Cancelled)
		case <-f.done:
			c.mu.Lock()
			f.waiters--
			snap := f.snapshot
			err := f.err
			c.mu.Unlock()
			if ctx.Err() != nil {
				return nil, local(domain.Cancelled)
			}
			return copySnapshot(snap), copyFailure(err)
		}
	}
}

func (c *CPAClient) runFlight(ctx context.Context, a domain.QuotaAccountRecord, route string, f *flight) {
	defer f.cancel()
	s, e := c.fetch(ctx, a.Identity, route)
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil {
		s = nil
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			e = local(domain.Timeout)
		} else {
			e = local(domain.Cancelled)
		}
	}
	id := a.Identity.ID
	if !f.aborted {
		if e == nil {
			c.cache[id] = cacheEntry{identity: a.Identity, reader: route, snapshot: s}
		} else if managementBlock(failure(e)) {
			old := c.cache[id]
			old.blocked = true
			c.cache[id] = old
		}
	}
	f.snapshot = s
	f.err = e
	f.completed = true
	if c.flights[id] == f {
		delete(c.flights, id)
	}
	close(f.done)
}

func (c *CPAClient) pluginIDFor(id domain.AccountIdentity) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if pid := c.accountPlugins[id.ID]; safePluginSegment(pid) {
		return pid
	}
	if pid := c.providerPlugins[strings.ToLower(strings.TrimSpace(id.Provider))]; safePluginSegment(pid) {
		return pid
	}
	return ""
}

func (c *CPAClient) fetch(ctx context.Context, id domain.AccountIdentity, route string) (*domain.QuotaSnapshot, error) {
	if route != "plugin" {
		return nil, local(domain.UnsupportedProvider)
	}
	if !c.IsV8Verified() {
		if _, err := c.ProbeServerV8(ctx); err != nil {
			return nil, err
		}
	}

	var (
		r ports.HTTPResponse
		e error
	)
	if pluginID := c.pluginIDFor(id); pluginID != "" {
		routeKey := "plugins/" + url.PathEscape(pluginID) + "/quota"
		base := c.server.V8ManagementEndpoint(routeKey)
		if base == "" {
			return nil, local(domain.InvalidServer)
		}
		targetURL := base + "?auth_index=" + url.QueryEscape(id.AuthIndex)
		r, e = c.request(ctx, transport.AccountScope(id.ID), routeKey, targetURL, nil)
	} else {
		// Controlled read-only Plus plugin fallback for confirmed v8 nodes.
		payload := map[string]any{"auth_index": id.AuthIndex}
		r, e = c.request(ctx, transport.AccountScope(id.ID), "quota/fetch", c.server.ManagementEndpoint("quota/fetch"), payload)
	}
	if e != nil {
		ce := failure(e)
		if ce.Kind == domain.EndpointUnavailable && ce.StatusCode == 501 {
			return nil, local(domain.UnsupportedProvider)
		}
		return nil, e
	}
	return ParsePlugin(r.Body, c.clock.NowUTC())
}
