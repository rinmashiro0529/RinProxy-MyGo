package cpaadmin

import (
	"context"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

type Client struct {
	server       domain.CPAServer
	key          domain.ManagementKey
	http         ports.HTTPDoer
	coord        *transport.ManagementCoordinator
	life         context.Context
	mu           sync.Mutex
	metadataOnly bool
	v8Verified   bool
	meta         ServerMeta
	observed     map[string]Capability
}

// ClientOption configures optional Client behavior while keeping NewClient
// backwards-compatible with existing 5-argument callers.
type ClientOption func(*Client)

// WithMetadataOnly explicitly enables or disables the 3B Metadata-Only redline.
// Defaults to true for remote/unmanaged nodes so detail log payload endpoints
// are never called.
func WithMetadataOnly(enabled bool) ClientOption {
	return func(c *Client) { c.metadataOnly = enabled }
}

// WithLocalManaged marks a client as targeting the local managed gateway node,
// permitting bounded diagnostic log reads when true.
func WithLocalManaged(local bool) ClientOption {
	return func(c *Client) { c.metadataOnly = !local }
}

func NewClient(server domain.CPAServer, key domain.ManagementKey, h ports.HTTPDoer, coord *transport.ManagementCoordinator, lifetime context.Context, opts ...ClientOption) *Client {
	c := &Client{
		server:       server,
		key:          key,
		http:         h,
		coord:        coord,
		life:         lifetime,
		metadataOnly: true,
		observed:     map[string]Capability{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *Client) MetadataOnly() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.metadataOnly
}

func (c *Client) SetMetadataOnly(enabled bool) {
	c.mu.Lock()
	c.metadataOnly = enabled
	c.mu.Unlock()
}

func (c *Client) IsV8Verified() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v8Verified
}

func (c *Client) Meta() ServerMeta {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.meta
	m.Capabilities = matrix(c.v8Verified, c.observed)
	return m
}

type boundedHTTP interface {
	ReadManagement(*http.Request, int, bool) (ports.HTTPResponse, error)
}

func normalizeStatusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized:
		return &domain.CPAError{Kind: domain.ManagementUnauthorized, Layer: domain.Management, StatusCode: status}
	case status == http.StatusForbidden:
		return &domain.CPAError{Kind: domain.ManagementForbidden, Layer: domain.Management, StatusCode: status}
	case status == http.StatusNotFound || status == http.StatusNotImplemented:
		return &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: status}
	case status == http.StatusMethodNotAllowed:
		return &domain.CPAError{Kind: domain.RequestRejected, Layer: domain.Management, StatusCode: status}
	case status == http.StatusTooManyRequests:
		return &domain.CPAError{Kind: domain.RateLimited, Layer: domain.Management, StatusCode: status}
	default:
		return errInvalid
	}
}

func isV8ProbeFallbackStatus(err error) (int, bool) {
	var ce *domain.CPAError
	if !errors.As(err, &ce) || ce == nil {
		return 0, false
	}
	switch ce.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return ce.StatusCode, true
	}
	if ce.Kind == domain.EndpointUnavailable && ce.StatusCode == 0 {
		return http.StatusNotFound, true
	}
	return 0, false
}

// ProbeServerV8 verifies that the target server speaks /v8/management/*:
// 1) GET /v8/management/config -> 200 OK: extract sanitized X-Cpa-Version and mark verified v8.
// 2) GET /v8/management/config -> 401/403: immediately return ManagementUnauthorized/Forbidden (never probe /v0).
// 3) ONLY on 404/405/501: issue at most one read-only GET /v0/management/config; if 200/401/403,
//    abort and return ErrLegacyV0UpgradeRequired with zero writes; otherwise return EndpointUnavailable.
func (c *Client) ProbeServerV8(ctx context.Context) (ServerMeta, error) {
	if c.coord == nil || c.http == nil || c.life == nil {
		return c.Meta(), errArgument
	}
	v8URL := c.server.V8ManagementEndpoint("config")
	if v8URL == "" {
		return c.Meta(), errArgument
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.life, cancel)
	defer stop()
	if c.life.Err() != nil {
		cancel()
	}

	var resp ports.HTTPResponse
	err := c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, "config", func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, v8URL, nil)
		if e != nil {
			return errArgument
		}
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		if h, ok := c.http.(boundedHTTP); ok {
			resp, e = h.ReadManagement(req, transport.MaxResponseBytes, false)
		} else {
			resp, e = c.http.Do(req, domain.Management)
		}
		if e != nil {
			return e
		}
		return normalizeStatusError(resp.StatusCode)
	})
	if err == nil {
		c.mu.Lock()
		c.applyHeaderMetaLocked(resp.Header)
		c.v8Verified = true
		c.observed["config"] = Supported
		c.mu.Unlock()
		return c.Meta(), nil
	}

	var ce *domain.CPAError
	if errors.As(err, &ce) && ce != nil && (ce.Kind == domain.ManagementUnauthorized || ce.Kind == domain.ManagementForbidden || ce.StatusCode == http.StatusUnauthorized || ce.StatusCode == http.StatusForbidden) {
		return c.Meta(), err
	}

	v8Status, fallback := isV8ProbeFallbackStatus(err)
	if !fallback {
		return c.Meta(), err
	}

	v0URL := c.server.ManagementEndpoint("config")
	if v0URL == "" {
		return c.Meta(), &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: v8Status}
	}
	var (
		v0Status int
		v0Header http.Header
	)
	v0Err := c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, "config", func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, v0URL, nil)
		if e != nil {
			return errArgument
		}
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		var r ports.HTTPResponse
		if h, ok := c.http.(boundedHTTP); ok {
			r, e = h.ReadManagement(req, transport.MaxResponseBytes, false)
		} else {
			r, e = c.http.Do(req, domain.Management)
		}
		if e == nil {
			v0Status = r.StatusCode
			v0Header = r.Header
			return nil
		}
		var errCPA *domain.CPAError
		if errors.As(e, &errCPA) && errCPA != nil {
			v0Status = errCPA.StatusCode
			if v0Status == 0 {
				switch errCPA.Kind {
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
			ver = sanitizeVersion(v0Header.Get("X-Cpa-Version"))
		}
		return c.Meta(), domain.NewLegacyV0UpgradeRequiredError(ver, v0Status)
	}
	if ctx.Err() != nil {
		return c.Meta(), &domain.CPAError{Kind: domain.Cancelled, Layer: domain.Local}
	}
	var v0CE *domain.CPAError
	if errors.As(v0Err, &v0CE) && v0CE != nil && v0CE.Kind == domain.Cancelled {
		return c.Meta(), v0CE
	}
	return c.Meta(), &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: v8Status}
}

func (c *Client) applyHeaderMetaLocked(h http.Header) {
	m := headerMeta(h)
	if m.Version != "" {
		c.meta.Version = m.Version
	}
	if m.Commit != "" {
		c.meta.Commit = m.Commit
	}
	if m.BuildDate != "" {
		c.meta.BuildDate = m.BuildDate
	}
}

func (c *Client) read(ctx context.Context, route, arg string, q url.Values, limit int, prefix bool) ([]byte, error) {
	if isDetailBodyRoute(route) && c.MetadataOnly() {
		return nil, ErrMetadataOnly
	}
	if !allowedRead(route) || c.coord == nil || c.http == nil || c.life == nil {
		return nil, errArgument
	}
	path := route
	if strings.Contains(path, ":") {
		if !safeSegment(arg) {
			return nil, errArgument
		}
		p := strings.Split(path, "/")
		for i, s := range p {
			if strings.HasPrefix(s, ":") {
				p[i] = url.PathEscape(arg)
			}
		}
		path = strings.Join(p, "/")
	} else if arg != "" {
		return nil, errArgument
	}
	u := c.server.V8ManagementEndpoint(path)
	if u == "" {
		return nil, errArgument
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.life, cancel)
	defer stop()
	if c.life.Err() != nil {
		cancel()
	}
	var resp ports.HTTPResponse
	e := c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, path, func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if e != nil {
			return errArgument
		}
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		if h, ok := c.http.(boundedHTTP); ok {
			resp, e = h.ReadManagement(req, limit, prefix)
		} else {
			resp, e = c.http.Do(req, domain.Management)
		}
		if e != nil {
			return e
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return normalizeStatusError(resp.StatusCode)
		}
		if len(resp.Body) > limit {
			if !prefix {
				return &domain.CPAError{Kind: domain.ResponseTooLarge, Layer: domain.Management}
			}
			resp.Body = resp.Body[:limit+1]
		}
		return nil
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	if e != nil {
		var ce *domain.CPAError
		if errors.As(e, &ce) && ce.Kind == domain.EndpointUnavailable && (ce.StatusCode == 501 || !strings.Contains(route, ":")) {
			c.observed[route] = Unsupported
		}
		return nil, e
	}
	c.applyHeaderMetaLocked(resp.Header)
	c.v8Verified = true
	c.observed[route] = Supported
	return resp.Body, nil
}

type document struct {
	root map[string]any
	b    broker
}

func (c *Client) value(ctx context.Context, route, arg string, q url.Values) (any, broker, error) {
	body, e := c.read(ctx, route, arg, q, transport.MaxResponseBytes, false)
	if e != nil {
		return nil, broker{}, e
	}
	v, e := decode(body)
	if e != nil {
		return nil, broker{}, errInvalid
	}
	// Include the request credential in echo detection, even if it has no
	// recognizable prefix and the response contains no credential field.
	h := http.Header{}
	if e = c.key.SetBearer(h); e != nil {
		return nil, broker{}, e
	}
	b, e := newBroker(v, strings.TrimPrefix(h.Get("Authorization"), "Bearer "))
	return v, b, e
}

func (c *Client) document(ctx context.Context, route, arg string, q url.Values) (document, error) {
	v, b, e := c.value(ctx, route, arg, q)
	if e != nil {
		return document{}, e
	}
	if obj(v) == nil {
		return document{}, errInvalid
	}
	return document{obj(v), b}, nil
}

func (r document) list(k string) ([]map[string]any, error) {
	v, ok := r.root[k]
	if !ok || v != nil && arr(v) == nil {
		return nil, errInvalid
	}
	out := make([]map[string]any, 0, len(arr(v)))
	for _, row := range arr(v) {
		if obj(row) == nil {
			return nil, errInvalid
		}
		out = append(out, obj(row))
	}
	return out, nil
}

func (c *Client) LatestVersion(ctx context.Context) (ServerMeta, error) {
	r, e := c.document(ctx, "server/latest-version", "", nil)
	if e != nil {
		return c.Meta(), e
	}
	s := str(r.root["latest-version"])
	if s == "" {
		return c.Meta(), errInvalid
	}
	c.mu.Lock()
	c.meta.LatestVersion = r.b.text(s)
	c.mu.Unlock()
	return c.Meta(), nil
}

func (c *Client) ServerID(ctx context.Context) (string, error) {
	r, e := c.document(ctx, "server/server-id", "", nil)
	if e != nil {
		return "", e
	}
	s := str(r.root["server-id"])
	if s == "" {
		return "", errInvalid
	}
	return r.b.identifier(s), nil
}

func nested(m map[string]any, path ...string) (any, bool) {
	cur := m
	for i, key := range path {
		if cur == nil {
			return nil, false
		}
		v, ok := cur[key]
		if !ok {
			return nil, false
		}
		if i == len(path)-1 {
			return v, true
		}
		cur = obj(v)
	}
	return nil, false
}

// v8ConfigScalarPaths maps canonical RuntimeConfigSummary setting keys to their
// authentic v8 hierarchical YAML-tree paths.
var v8ConfigScalarPaths = map[string][]string{
	"debug":                               {"observability", "logs", "debug"},
	"logging-to-file":                     {"observability", "logs", "logging-to-file"},
	"logs-max-total-size-mb":              {"observability", "logs", "logs-max-total-size-mb"},
	"error-logs-max-files":                {"observability", "logs", "error-logs-max-files"},
	"request-log":                         {"observability", "logs", "request-log"},
	"usage-statistics-enabled":            {"observability", "usage", "usage-statistics-enabled"},
	"redis-usage-queue-retention-seconds": {"observability", "usage", "redis-usage-queue-retention-seconds"},
	"commercial-mode":                     {"server", "commercial-mode"},
	"disable-cooling":                     {"routing", "cooldown", "disable-cooling"},
	"save-cooldown-status":                {"routing", "cooldown", "save-cooldown-status"},
	"transient-error-cooldown-seconds":    {"routing", "cooldown", "transient-error-cooldown-seconds"},
	"request-retry":                       {"routing", "retry", "request-retry"},
	"max-retry-credentials":               {"routing", "retry", "max-retry-credentials"},
	"max-retry-interval":                  {"routing", "retry", "max-retry-interval"},
	"force-model-prefix":                  {"routing", "force-model-prefix"},
	"auth-auto-refresh-workers":           {"oauth", "auth-auto-refresh-workers"},
	"ws-auth":                             {"oauth", "providers", "aistudio", "ws-auth"},
	"antigravity-signature-cache-enabled": {"oauth", "providers", "antigravity", "signature-cache-enabled"},
	"antigravity-signature-bypass-strict": {"oauth", "providers", "antigravity", "signature-bypass-strict"},
	"disable-claude-cloak-mode":           {"upstream", "claude", "disable-claude-cloak-mode"},
	"disable-image-generation":            {"multimedia", "disable-image-generation"},
	"gpt-image-2-base-model":              {"multimedia", "gpt-image-2-base-model"},
	"video-result-auth-cache-ttl":         {"multimedia", "video-result-auth-cache-ttl"},
	"passthrough-headers":                 {"requests", "passthrough-headers"},
	"nonstream-keepalive-interval":        {"requests", "nonstream-keepalive-interval"},
}

var v8ConfigGroupPaths = map[string][]string{
	"plugins":                {"plugins"},
	"pprof":                  {"observability", "pprof"},
	"discovery":              {"server", "discovery"},
	"tls":                    {"server", "tls"},
	"streaming":              {"requests", "streaming"},
	"credential-concurrency": {"credentials", "concurrency"},
	"credential-in-flight":   {"credentials", "in-flight"},
	"xai":                    {"upstream", "xai"},
	"codex":                  {"upstream", "codex"},
	"claude":                 {"upstream", "claude"},
	"antigravity":            {"oauth", "providers", "antigravity"},
}

func (c *Client) Config(ctx context.Context) (RuntimeConfigSummary, error) {
	r, e := c.document(ctx, "config", "", nil)
	if e != nil {
		return RuntimeConfigSummary{}, e
	}
	m := r.root
	rawProxy := str(m["proxy-url"])
	if v, ok := nested(m, "requests", "proxy-url"); ok {
		rawProxy = str(v)
	}
	clientKeyCount := 0
	if v, ok := nested(m, "access", "api-keys"); ok {
		clientKeyCount = len(arr(v))
	} else if a := arr(m["api-keys"]); a != nil {
		clientKeyCount = len(a)
	}
	d := RuntimeConfigSummary{
		Settings:        map[string]any{},
		PoolCounts:      map[string]int{},
		ProxyHostMasked: r.b.text(proxyHost(rawProxy)),
		ClientKeyCount:  clientKeyCount,
	}
	v8Pools := obj(m["api-keys"])
	for pool, p := range pools {
		if v8Pools != nil {
			d.PoolCounts[pool] = len(arr(v8Pools[pool]))
		} else {
			d.PoolCounts[pool] = len(arr(m[p.legacyKey]))
		}
	}
	d.Routing = r.b.fields(obj(m["routing"]), "strategy", "session-affinity", "session-affinity-ttl", "session-affinity-subagents")
	d.QuotaExceeded = r.b.fields(obj(m["quota-exceeded"]), "switch-project", "switch-preview-model", "antigravity-credits")
	if _, ok := d.QuotaExceeded["antigravity-credits"]; !ok {
		if v, ok := nested(m, "oauth", "providers", "antigravity", "antigravity-credits"); ok {
			n := 0
			d.QuotaExceeded["antigravity-credits"] = r.b.scrub(v, "antigravity-credits", &n, false)
		}
	}
	for _, k := range strings.Fields("debug commercial-mode logging-to-file logs-max-total-size-mb error-logs-max-files usage-statistics-enabled redis-usage-queue-retention-seconds disable-cooling save-cooldown-status transient-error-cooldown-seconds auth-auto-refresh-workers request-retry max-retry-credentials max-retry-interval ws-auth antigravity-signature-cache-enabled antigravity-signature-bypass-strict kiro-preferred-endpoint kiro-system-prompt-inject-enable kiro-truncation-detector-enable kiro-extract-thinking-tag-enable disable-claude-cloak-mode incognito-browser disable-image-generation gpt-image-2-base-model enable-gemini-cli-endpoint video-result-auth-cache-ttl force-model-prefix request-log passthrough-headers nonstream-keepalive-interval") {
		if path, hasV8 := v8ConfigScalarPaths[k]; hasV8 {
			if v, ok := nested(m, path...); ok {
				n := 0
				d.Settings[k] = r.b.scrub(v, k, &n, false)
				continue
			}
		}
		if v, ok := m[k]; ok {
			n := 0
			d.Settings[k] = r.b.scrub(v, k, &n, false)
		}
	}
	for k, fields := range configGroups {
		var row map[string]any
		if path, hasV8 := v8ConfigGroupPaths[k]; hasV8 {
			if v, ok := nested(m, path...); ok {
				row = obj(v)
			}
		}
		if row == nil {
			row = obj(m[k])
		}
		if row != nil {
			d.Settings[k] = r.b.fields(row, strings.Fields(fields)...)
		}
	}
	return d, nil
}

var configGroups = map[string]string{
	"plugins": "enabled", "pprof": "enable addr", "discovery": "enabled service-name service-type subtypes interfaces auth-required advertise-management", "tls": "enable",
	"streaming":              "keepalive-seconds bootstrap-retries stream-connect-timeout-seconds stream-first-chunk-timeout-seconds",
	"credential-concurrency": "lifecycle-config-revision observation-barrier-revision cpa-heartbeat-timeout cpa-cancel-bound reclaim-grace cleanup-interval release-flush-interval release-max-backoff busy-retry-min busy-retry-max max-limit",
	"credential-in-flight":   "snapshot-interval stale-after max-part-bytes max-part-count max-revision-bytes max-aggregate-groups max-details max-string-bytes staging-retention",
	"xai":                    "inject-x-search", "codex": "identity-confuse disable-codex-cloaking stream-bootstrap-buffering stream-bootstrap-timeout optimize-multi-agent-v2 orphan-delegation-compatibility model-level-cooling live-media-relay response-steering", "claude": "model-level-cooling",
	"kiro-rate-limit":  "enabled min-token-interval max-token-interval daily-max-requests jitter-percent backoff-base backoff-max backoff-multiplier suspend-cooldown",
	"kiro-fingerprint": "oidc-sdk-version runtime-sdk-version streaming-sdk-version os-type os-version node-version kiro-version kiro-hash", "antigravity": "connection-pool", "claude-code": "disable-cloaking-model-list", "qoder": "vpc-endpoint",
}

func (c *Client) AuthFiles(ctx context.Context) ([]AuthFileEntry, error) {
	r, e := c.document(ctx, "credentials", "", nil)
	if e != nil {
		return nil, e
	}
	rows, e := r.list("files")
	if e != nil {
		return nil, e
	}
	out := make([]AuthFileEntry, 0, len(rows))
	for _, row := range rows {
		var d AuthFileEntry
		simple := r.b.fields(row, strings.Fields("id auth_index name type provider label status status_message disabled unavailable runtime_only source size success failed recent_requests supports_quota quota_provider email project_id account_type created_at modtime updated_at last_refresh next_retry_after priority note weight websockets request_retry cooldowns")...)
		if e := project(folded(simple), &d); e != nil {
			return nil, e
		}
		d.Quota = r.b.quota(obj(row["quota"]))
		d.ModelQuotas = map[string]any{}
		for k, v := range obj(row["model_quotas"]) {
			d.ModelQuotas[r.b.identifier(k)] = r.b.quota(obj(v))
		}
		if account := str(row["account"]); account != "" {
			d.AccountMasked = keyHint(account)
			if publicAccount(row) {
				d.AccountMasked = r.b.text(account)
			}
		}
		if claims := obj(row["id_token"]); claims != nil {
			d.IDTokenSummary = &IDTokenSummary{r.b.text(str(claims["plan_type"])), r.b.text(str(claims["chatgpt_account_id"])), r.b.text(str(claims["chatgpt_subscription_active_start"])), r.b.text(str(claims["chatgpt_subscription_active_until"]))}
		}
		d.MaskedRawJSON, d.RedactedFieldCount, e = r.b.raw(row, false)
		if e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, nil
}

func (b broker) quota(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := b.fields(m, "observed_at")
	signals := map[string]string{}
	for k, v := range obj(m["signals"]) {
		if !sensitive(norm(k)) && b.identifier(k) != mask {
			signals[k] = b.text(str(v))
		}
	}
	out["signals"] = signals
	return out
}

func (c *Client) AuthFileModels(ctx context.Context, name string) (AuthFileModels, error) {
	if !safeSegment(name) {
		return AuthFileModels{}, errArgument
	}
	r, e := c.document(ctx, "credentials/models", "", url.Values{"name": {name}})
	if e != nil {
		return AuthFileModels{}, e
	}
	rows, e := r.list("models")
	if e != nil {
		return AuthFileModels{}, e
	}
	d := AuthFileModels{Name: r.b.text(name), Models: []AuthModel{}}
	for _, m := range rows {
		var a AuthModel
		if e := project(folded(r.b.fields(m, "id", "display_name", "type", "owned_by")), &a); e != nil {
			return AuthFileModels{}, e
		}
		d.Models = append(d.Models, a)
	}
	return d, nil
}

func (c *Client) Plugins(ctx context.Context) ([]PluginEntry, error) {
	r, e := c.document(ctx, "plugins", "", nil)
	if e != nil {
		return nil, e
	}
	rows, e := r.list("plugins")
	if e != nil {
		return nil, e
	}
	out := make([]PluginEntry, 0, len(rows))
	for _, m := range rows {
		var d PluginEntry
		if e := project(folded(r.b.fields(m, strings.Fields("id path configured registered enabled effective_enabled supports_oauth oauth_provider supports_quota quota_provider metadata config_fields menus")...)), &d); e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, nil
}

func (c *Client) PluginConfig(ctx context.Context, id string) (string, int, error) {
	r, e := c.document(ctx, "config/plugins/configs/:id", id, nil)
	if e != nil {
		return "", 0, e
	}
	return r.b.raw(r.root, true)
}

func (c *Client) PluginStore(ctx context.Context) ([]PluginStoreEntry, error) {
	r, e := c.document(ctx, "plugins/store", "", nil)
	if e != nil {
		return nil, e
	}
	rows, e := r.list("plugins")
	if e != nil {
		return nil, e
	}
	out := make([]PluginStoreEntry, 0, len(rows))
	for _, m := range rows {
		var d PluginStoreEntry
		if e := project(folded(r.b.fields(m, strings.Fields("id name description author version repository installed installed_version enabled update_available")...)), &d); e != nil {
			return nil, e
		}
		d.MaskedRawJSON, _, e = r.b.raw(m, false)
		if e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, nil
}

func (c *Client) InFlightRequests(ctx context.Context) (string, int, error) {
	r, e := c.document(ctx, "observability/requests/in-flight", "", nil)
	if e != nil {
		return "", 0, e
	}
	return r.b.raw(r.root, false)
}
