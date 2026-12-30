package cap

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
)

const Anonymous = "anonymous"
const ManagementKey = "managementKey"

var ErrPluginUnavailable = errors.New("pluginUnavailable")

// Built-in v8 management probe route.
const v8ConfigRoute = "config"

// CAP plugin custom read-only routes (allowed ONLY after the node is confirmed v8).
const (
	capPluginResourcePrefix       = "/v0/resource/plugins/cap-token-usage-tracker/"
	capPluginManagementStatsRoute = "plugins/cap-token-usage-tracker/stats"
)

var capPluginResourceRoutes = map[Resource]string{
	Initial:  "stats/initial",
	Trends:   "stats/trends",
	Groups:   "stats/groups",
	Costs:    "costs",
	Requests: "requests",
}

var serverVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)

func sanitizeServerVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 64 || !serverVersionPattern.MatchString(s) {
		return ""
	}
	return s
}

type Query struct {
	Window        Window
	AccessMode    string
	Offset, Limit uint64
}

type probeFlight struct {
	done chan struct{}
	err  error
}

type Client struct {
	server        domain.CPAServer
	key           domain.ManagementKey
	http          ports.HTTPDoer
	coord         *transport.ManagementCoordinator
	anonymous     transport.Scope
	mu            sync.Mutex
	v8Verified    bool
	serverVersion string
	probing       *probeFlight
}

type ClientOption func(*Client)

// WithV8Verified marks the client as targeting a node whose v8 handshake has
// already succeeded.
func WithV8Verified(verified bool) ClientOption {
	return func(c *Client) { c.v8Verified = verified }
}

func NewClient(server domain.CPAServer, key domain.ManagementKey, http ports.HTTPDoer, coord *transport.ManagementCoordinator, opts ...ClientOption) *Client {
	c := &Client{
		server:    server,
		key:       key,
		http:      http,
		coord:     coord,
		anonymous: transport.NewAnonymousCAPScope(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *Client) IsV8Verified() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v8Verified
}

func (c *Client) MarkV8Verified(version string) {
	ver := sanitizeServerVersion(version)
	c.mu.Lock()
	c.v8Verified = true
	if ver != "" {
		c.serverVersion = ver
	}
	c.mu.Unlock()
}

func (c *Client) ServerVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverVersion
}

func normalizeProbeStatus(status int) error {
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
		return &domain.CPAError{Kind: domain.RequestRejected, Layer: domain.Management, StatusCode: status}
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

// ProbeServerV8 verifies the node speaks /v8/management/* before any CAP plugin
// custom read-only route is invoked.
func (c *Client) ProbeServerV8(ctx context.Context) (string, error) {
	v8URL := c.server.V8ManagementEndpoint(v8ConfigRoute)
	if v8URL == "" {
		return "", &domain.CPAError{Kind: domain.InvalidServer, Layer: domain.Local}
	}
	var resp ports.HTTPResponse
	err := c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, v8ConfigRoute, func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, v8URL, nil)
		if e != nil {
			return &domain.CPAError{Kind: domain.InvalidServer, Layer: domain.Local}
		}
		req.Header.Set("Accept", "application/json")
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		resp, e = c.http.Do(req, domain.Management)
		if e != nil {
			return e
		}
		return normalizeProbeStatus(resp.StatusCode)
	})
	if err == nil {
		ver := sanitizeServerVersion(resp.Header.Get("X-Cpa-Version"))
		c.MarkV8Verified(ver)
		return ver, nil
	}
	var ce *domain.CPAError
	if errors.As(err, &ce) && ce != nil && (ce.Kind == domain.ManagementUnauthorized || ce.Kind == domain.ManagementForbidden || ce.StatusCode == http.StatusUnauthorized || ce.StatusCode == http.StatusForbidden) {
		return "", err
	}
	v8Status, fallback := isV8ProbeFallbackStatus(err)
	if !fallback {
		return "", err
	}

	v0URL := c.server.ManagementEndpoint(v8ConfigRoute)
	if v0URL == "" {
		return "", &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: v8Status}
	}
	var (
		v0Status int
		v0Header http.Header
	)
	v0Err := c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, v8ConfigRoute, func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, v0URL, nil)
		if e != nil {
			return &domain.CPAError{Kind: domain.InvalidServer, Layer: domain.Local}
		}
		req.Header.Set("Accept", "application/json")
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		r, e := c.http.Do(req, domain.Management)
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
			ver = sanitizeServerVersion(v0Header.Get("X-Cpa-Version"))
		}
		return "", domain.NewLegacyV0UpgradeRequiredError(ver, v0Status)
	}
	if ctx.Err() != nil {
		return "", &domain.CPAError{Kind: domain.Cancelled, Layer: domain.Local}
	}
	var v0CE *domain.CPAError
	if errors.As(v0Err, &v0CE) && v0CE != nil && v0CE.Kind == domain.Cancelled {
		return "", v0CE
	}
	return "", &domain.CPAError{Kind: domain.EndpointUnavailable, Layer: domain.Management, StatusCode: v8Status}
}

func (c *Client) ensureV8Verified(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return &domain.CPAError{Kind: domain.Cancelled, Layer: domain.Local}
		}
		c.mu.Lock()
		if c.v8Verified {
			c.mu.Unlock()
			return nil
		}
		f := c.probing
		if f == nil {
			f = &probeFlight{done: make(chan struct{})}
			c.probing = f
			c.mu.Unlock()
			_, err := c.ProbeServerV8(ctx)
			c.mu.Lock()
			f.err = err
			c.probing = nil
			close(f.done)
			c.mu.Unlock()
			return err
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return &domain.CPAError{Kind: domain.Cancelled, Layer: domain.Local}
		case <-f.done:
			if f.err == nil {
				return nil
			}
			var ce *domain.CPAError
			if errors.As(f.err, &ce) && ce != nil && ce.Kind == domain.Cancelled {
				continue
			}
			return f.err
		}
	}
}

// resolvePluginRoute maps read-only CAP plugin resources strictly to the
// allowlisted plugin custom routes, distinct from built-in /v8/management/* routes.
func (c *Client) resolvePluginRoute(resource Resource) (target string, managementRoute bool, ok bool) {
	if resource == Stats {
		target = c.server.ManagementEndpoint(capPluginManagementStatsRoute)
		return target, true, target != ""
	}
	subpath, exists := capPluginResourceRoutes[resource]
	if !exists || c.server.Identifier() == "" {
		return "", false, false
	}
	return c.server.Identifier() + capPluginResourcePrefix + subpath, false, true
}

func (c *Client) Fetch(ctx context.Context, resource Resource, q Query) (Result, int, error) {
	if q.AccessMode != Anonymous && q.AccessMode != ManagementKey || !q.Window.End.After(q.Window.Start) {
		return Result{}, 0, ErrQuery
	}
	target, managementRoute, ok := c.resolvePluginRoute(resource)
	if !ok {
		return Result{}, 0, ErrQuery
	}
	params := url.Values{"range": {"custom"}, "start": {q.Window.Start.UTC().Format(time.RFC3339)}, "end": {q.Window.End.UTC().Format(time.RFC3339)}}
	if resource == Groups || resource == Requests {
		if q.Limit < 1 || q.Limit > 500 {
			return Result{}, 0, ErrQuery
		}
		params.Set("offset", strconv.FormatUint(q.Offset, 10))
		params.Set("limit", strconv.FormatUint(q.Limit, 10))
	}
	if err := c.ensureV8Verified(ctx); err != nil {
		return Result{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target+"?"+params.Encode(), nil)
	if err != nil {
		return Result{}, 0, ErrQuery
	}
	req.Header.Set("Accept", "application/json")
	scope, layer := c.anonymous, domain.CAPResource
	if managementRoute || q.AccessMode == ManagementKey {
		scope, layer = transport.Scope{}, domain.Management
		if err = c.key.SetBearer(req.Header); err != nil {
			return Result{}, 0, err
		}
	}
	var out Result
	var size int
	err = c.coord.WithLanePermit(ctx, transport.LaneBulk, scope, "", func() error {
		resp, err := c.http.Do(req, layer)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK || len(resp.Body) > transport.MaxResponseBytes {
			return invalid()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		size = len(resp.Body)
		out, err = Decode(resource, resp.Body)
		if err != nil {
			return err
		}
		if resource == Requests && (out.Meta.Counts["offset"] != q.Offset || out.Meta.Counts["limit"] != q.Limit) {
			return invalid()
		}
		if (resource == Requests || resource == Groups) && uint64(len(out.Rows["items"])) > q.Limit {
			return invalid()
		}
		return nil
	})
	if err != nil {
		var ce *domain.CPAError
		if errors.As(err, &ce) {
			if ce.StatusCode == 404 {
				return Result{}, 0, ErrPluginUnavailable
			}
			if ce.Kind == domain.ResponseTooLarge {
				return Result{}, 0, invalid()
			}
		}
		return Result{}, 0, err
	}
	return out, size, nil
}

// Reflected credentials in otherwise allowlisted metadata must not reach IPC.
type reflectionCheck struct {
	text    string
	matched bool
}

func (r *reflectionCheck) Set(_ string, value string) {
	r.matched = strings.Contains(r.text, strings.TrimPrefix(value, "Bearer "))
}

func (c *Client) reflectsKey(text string) bool {
	r := reflectionCheck{text: text}
	_ = c.key.SetBearer(&r)
	return r.matched
}

type Collection struct {
	Items                         []Row
	Total                         uint64
	Completeness, TruncatedReason string
}

func (s Collection) Summary() Result {
	total := summarize(s.Items, false)
	return Result{Meta: Row{Counts: map[string]uint64{"total": s.Total}}, Summary: &total,
		Rows: map[string][]Row{"models": ByModel(s.Items, false)}, Completeness: s.Completeness, TruncatedReason: s.TruncatedReason}
}

func (c *Client) Sample(ctx context.Context, q Query) (Collection, error) {
	var rows []Row
	seen := make(map[uint64]bool)
	var first uint64
	var used int
	finish := func(mark, reason string) (Collection, error) {
		return Collection{Items: rows, Total: first, Completeness: mark, TruncatedReason: reason}, nil
	}
	q.Limit = 500
	for page := range 10 {
		if err := ctx.Err(); err != nil {
			return Collection{}, err
		}
		if used > transport.MaxResponseBytes {
			return finish("truncated", "byteReserve")
		}
		q.Offset = uint64(page) * q.Limit
		p, size, err := c.Fetch(ctx, Requests, q)
		if err != nil {
			return Collection{}, err
		}
		if size > 2*transport.MaxResponseBytes-used {
			return finish("truncated", "byteReserve")
		}
		used += size
		total := p.Meta.Counts["total"]
		if page == 0 {
			first = total
		}
		items := p.Rows["items"]
		dup := false
		for _, row := range items {
			if seq, ok := row.Counts["sequence"]; ok {
				if seen[seq] {
					dup = true
					continue
				}
				seen[seq] = true
			}
			rows = append(rows, row)
		}
		end := q.Offset + uint64(len(items))
		switch {
		case dup:
			return finish("truncated", "duplicateSequence")
		case total != first:
			return finish("truncated", "totalDrift")
		case end > total:
			return finish("truncated", "exceedsTotal")
		case end == total && page == 0:
			return finish("singlePage", "")
		case end == total:
			return finish("offsetUnverified", "")
		case uint64(len(items)) < q.Limit:
			return finish("truncated", "shortPage")
		}
	}
	return finish("truncated", "pageLimit")
}
