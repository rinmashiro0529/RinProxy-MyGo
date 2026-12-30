package cpaadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/transport"
)

// There is one accepted management session in the desktop process. Never queue
// a second intent behind a destructive write (its index may already be stale).
var writeMu sync.Mutex
var ErrWriteBusy = errors.New("admin_write_busy")
var errWriteArgument = errors.New("invalid_admin_write_argument")

// Reject unknown fields at the JSON boundary, even in otherwise valid patches.
func (p *AuthFileFieldsPatch) UnmarshalJSON(data []byte) error {
	type wire AuthFileFieldsPatch
	var v wire
	if err := strictPatch(data, &v); err != nil {
		return err
	}
	*p = AuthFileFieldsPatch(v)
	return nil
}

func (p *ProviderPatch) UnmarshalJSON(data []byte) error {
	type wire ProviderPatch
	var v wire
	if err := strictPatch(data, &v); err != nil {
		return err
	}
	*p = ProviderPatch(v)
	return nil
}

func strictPatch(data []byte, v any) error {
	if len(data) > 256<<10 || !json.Valid(data) {
		return errWriteArgument
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return errWriteArgument
	}
	return nil
}

func patchFields(p any) (map[string]any, error) {
	raw, e := json.Marshal(p)
	if e != nil || len(raw) > 256<<10 {
		return nil, errWriteArgument
	}
	v, e := decode(raw)
	return obj(v), e
}

func nullOption(m map[string]any, flag, key string) bool {
	if m[flag] == true {
		delete(m, flag)
		if _, ok := m[key]; ok {
			return false
		}
		m[key] = nil
	}
	return true
}

func validName(s string) bool {
	return safeSegment(s) && s == strings.TrimSpace(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validSecret(b []byte) bool {
	return len(b) > 0 && len(b) <= 4096 && utf8.Valid(b) && bytes.IndexFunc(b, unicode.IsControl) < 0 && len(bytes.TrimSpace(b)) != 0
}

func validURL(s string, proxy bool) bool {
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	switch u.Scheme {
	case "https", "http":
		return proxy || u.User == nil
	case "socks5", "socks5h", "socks4":
		return proxy
	}
	return false
}

func outcome(verified, runtime bool, areas ...string) WriteOutcome {
	out := WriteOutcome{Status: "persisted_unverified", ReadBackSummary: "readback_unverified", AffectedAreas: areas}
	if verified {
		out.Status = "persisted_verified"
		out.PersistedVerified = true
		out.ReadBackSummary = "readback_matched"
		out.RuntimeVerified = runtime
		if runtime {
			out.Status = "runtime_verified"
		}
	}
	return out
}

// Exactly one bounded exchange. Use an opaque reader, not a rewindable
// bytes.Reader: writes must never acquire net/http's automatic replay body.
func (c *Client) mutate(ctx context.Context, method, route, arg string, q url.Values, body any) ([]byte, error) {
	if !allowedWrite(method, route) || c.life == nil || c.http == nil || c.coord == nil {
		return nil, errWriteArgument
	}
	p := route
	if strings.Contains(route, ":id") {
		if !validName(arg) {
			return nil, errWriteArgument
		}
		p = strings.Replace(route, ":id", url.PathEscape(arg), 1)
	} else if arg != "" {
		return nil, errWriteArgument
	}
	u := c.server.V8ManagementEndpoint(p)
	if u == "" {
		return nil, errWriteArgument
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.life, cancel)
	defer stop()
	if c.life.Err() != nil {
		return nil, context.Canceled
	}
	var raw []byte
	var e error
	if body != nil {
		raw, e = json.Marshal(body)
		if e != nil {
			return nil, errWriteArgument
		}
		defer clear(raw)
		if len(raw) > 256<<10 {
			return nil, errWriteArgument
		}
	}
	var result []byte
	e = c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, p, func() error {
		req, e := http.NewRequestWithContext(ctx, method, u, nil)
		if e != nil {
			return errWriteArgument
		}
		if body != nil {
			req.Body = http.NoBody
			if len(raw) > 0 {
				req.Body = io.NopCloser(bytes.NewReader(raw))
				req.ContentLength = int64(len(raw))
			}
			req.Header.Set("Content-Type", "application/json")
		}
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		resp, e := c.http.Do(req, domain.Management)
		if e != nil {
			return e
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			clear(resp.Body)
			switch resp.StatusCode {
			case 401:
				return &domain.CPAError{Kind: domain.ManagementUnauthorized, Layer: domain.Management, StatusCode: 401}
			case 403:
				return &domain.CPAError{Kind: domain.ManagementForbidden, Layer: domain.Management, StatusCode: 403}
			}
			return errInvalid
		}
		if len(resp.Body) > transport.MaxResponseBytes {
			clear(resp.Body)
			return errInvalid
		}
		result = resp.Body
		return nil
	})
	if e != nil {
		clear(result)
		return nil, e
	}
	return result, nil
}

func (c *Client) apply(ctx context.Context, method, route, arg string, q url.Values, body any, verify func() bool, runtime bool, areas ...string) (WriteOutcome, error) {
	raw, e := c.mutate(ctx, method, route, arg, q, body)
	clear(raw)
	if e != nil {
		return WriteOutcome{}, e
	}
	return outcome(verify(), runtime, areas...), nil
}

// Read raw values only inside the trusted reconciliation step. No response
// document or upstream error string is ever returned as a WriteOutcome.
func (c *Client) readValue(ctx context.Context, route string, q url.Values) (any, error) {
	raw, e := c.read(ctx, route, "", q, transport.MaxResponseBytes, false)
	if e != nil {
		return nil, e
	}
	defer clear(raw)
	return decode(raw)
}

func (c *Client) readObject(ctx context.Context, route string, q url.Values) (map[string]any, error) {
	v, e := c.readValue(ctx, route, q)
	if e != nil || obj(v) == nil {
		if e != nil {
			return nil, e
		}
		return nil, errInvalid
	}
	return obj(v), nil
}

func (c *Client) readList(ctx context.Context, route string, keys ...string) ([]any, error) {
	v, e := c.readValue(ctx, route, nil)
	if e != nil {
		return nil, e
	}
	if v == nil {
		return []any{}, nil
	}
	if a := arr(v); a != nil {
		return a, nil
	}
	m := obj(v)
	if m == nil {
		return nil, errInvalid
	}
	for _, k := range keys {
		if val, ok := m[k]; ok {
			if val == nil {
				return []any{}, nil
			}
			if arr(val) == nil {
				return nil, errInvalid
			}
			return arr(val), nil
		}
	}
	return nil, errInvalid
}

func equalWire(a, b any) bool {
	x, e := json.Marshal(a)
	if e != nil {
		return false
	}
	y, e := json.Marshal(b)
	return e == nil && bytes.Equal(x, y)
}

func matches(row, want map[string]any) bool {
	for k, v := range want {
		if !equalWire(row[k], v) {
			return false
		}
	}
	return row != nil
}

func (c *Client) authMatch(ctx context.Context, name, index string, want map[string]any) bool {
	rows, e := c.readList(ctx, "credentials", "files")
	if e != nil {
		return false
	}
	found := false
	for _, v := range rows {
		row := obj(v)
		if (name == "" || str(row["name"]) == name) && (index == "" || str(row["auth_index"]) == index) {
			if found || !matches(row, want) {
				return false
			}
			found = true
		}
	}
	return found
}

func (c *Client) SetAuthFileStatus(ctx context.Context, name, authIndex string, disabled bool) (WriteOutcome, error) {
	if !validName(name) || authIndex != "" && !validName(authIndex) {
		return WriteOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	body := map[string]any{"name": name, "disabled": disabled}
	if authIndex != "" {
		body["auth_index"] = authIndex
	}
	return c.apply(ctx, "PATCH", "credentials/status", "", nil, body, func() bool { return c.authMatch(ctx, name, authIndex, map[string]any{"disabled": disabled}) }, true, "accounts", "quotas")
}

func (c *Client) PatchAuthFileFields(ctx context.Context, name string, patch AuthFileFieldsPatch) (WriteOutcome, error) {
	fields, e := patchFields(patch)
	if e != nil || !validName(name) || !nullOption(fields, "clearWeight", "weight") || !nullOption(fields, "clearRequestRetry", "request_retry") || len(fields) == 0 {
		return WriteOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	body := map[string]any{"name": name}
	for k, v := range fields {
		switch k {
		case "priority", "note", "weight", "websockets", "request_retry":
			body[k] = v
		default:
			return WriteOutcome{}, errWriteArgument
		}
	}
	return c.apply(ctx, "PATCH", "credentials/fields", "", nil, body, func() bool { return c.authMatch(ctx, name, "", fields) }, true, "accounts", "quotas")
}

func (c *Client) RefreshAuthFile(ctx context.Context, name, index string, all bool) (RefreshAuthResult, error) {
	var r RefreshAuthResult
	body := map[string]any{}
	if all {
		if name != "" || index != "" {
			return r, errWriteArgument
		}
		body["all"] = true
	} else {
		if !validName(name) || index != "" && !validName(index) {
			return r, errWriteArgument
		}
		body["name"] = name
		if index != "" {
			body["auth_index"] = index
		}
	}
	if !writeMu.TryLock() {
		return r, ErrWriteBusy
	}
	defer writeMu.Unlock()
	raw, e := c.mutate(ctx, "POST", "credentials/refresh", "", nil, body)
	if e != nil {
		return r, e
	}
	defer clear(raw)
	// Decode only the timestamp needed for reconciliation, never metadata,
	// attributes, proxy_url, IDs, plugin messages or individual result errors.
	var ack struct {
		Auth *struct {
			LastRefreshedAt string `json:"last_refreshed_at"`
		} `json:"auth"`
		OK      bool `json:"ok"`
		Results []struct {
			Success *bool `json:"success"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &ack) != nil || !ack.OK {
		return r, errInvalid
	}
	r.WriteOutcome = outcome(false, false, "accounts", "quotas")
	if all {
		for _, v := range ack.Results {
			if v.Success == nil {
				return RefreshAuthResult{}, errInvalid
			}
			if *v.Success {
				r.Succeeded++
			} else {
				r.Failed++
			}
		}
	} else {
		if ack.Auth == nil {
			return r, errInvalid
		}
		r.Succeeded = 1
		ts := ack.Auth.LastRefreshedAt
		if timestamp.MatchString(ts) && c.authMatch(ctx, name, index, map[string]any{"last_refresh": ts}) {
			r.WriteOutcome = outcome(true, true, "accounts", "quotas")
		}
	}
	if !r.RuntimeVerified {
		r.ReadBackSummary = "refresh_acknowledged"
	}
	return r, nil
}

func (c *Client) ResetQuota(ctx context.Context, index, pluginID string) (WriteOutcome, error) {
	if !validName(index) || pluginID != "" && !validName(pluginID) {
		return WriteOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	verify := func() bool {
		return c.authMatch(ctx, "", index, map[string]any{"cooldowns": []any{}, "unavailable": false})
	}
	if pluginID != "" {
		return c.apply(ctx, "DELETE", "plugins/:id/quota", pluginID, url.Values{"auth_index": {index}}, nil, verify, true, "accounts", "quotas")
	}
	return c.apply(ctx, "POST", "routing/cooldown/reset", "", nil, map[string]any{"auth_index": index}, verify, true, "accounts", "quotas")
}

func (c *Client) RefreshModels(ctx context.Context) (WriteOutcome, error) {
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	raw, e := c.mutate(ctx, "POST", "models/refresh", "", nil, nil)
	clear(raw)
	if e != nil {
		return WriteOutcome{}, e
	}
	return outcome(true, true, "models"), nil
}

func (c *Client) DeleteSessionAffinity(ctx context.Context) (WriteOutcome, error) {
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	raw, e := c.mutate(ctx, "DELETE", "routing/session-affinity", "", nil, nil)
	clear(raw)
	if e != nil {
		return WriteOutcome{}, e
	}
	return outcome(true, true, "routing"), nil
}

func (c *Client) UpdateRuntimeSetting(ctx context.Context, key string, value any, secretProxy []byte) (WriteOutcome, error) {
	defer clear(secretProxy)
	spec, ok := settingSpecs[key]
	if !ok {
		return WriteOutcome{}, errWriteArgument
	}
	method := "PUT"
	switch spec.kind {
	case "bool":
		if _, ok := value.(bool); !ok {
			return WriteOutcome{}, errWriteArgument
		}
	case "int":
		switch v := value.(type) {
		case int:
		case float64:
			if v != float64(int(v)) {
				return WriteOutcome{}, errWriteArgument
			}
			value = int(v)
		case json.Number:
			i, e := strconv.Atoi(v.String())
			if e != nil {
				return WriteOutcome{}, errWriteArgument
			}
			value = i
		default:
			return WriteOutcome{}, errWriteArgument
		}
	case "enum":
		s, ok := value.(string)
		if !ok || !slices.Contains([]string{"round-robin", "weighted-round-robin", "fill-first"}, s) {
			return WriteOutcome{}, errWriteArgument
		}
	case "proxy":
		if secretProxy != nil {
			if value != nil || !validSecret(secretProxy) {
				return WriteOutcome{}, errWriteArgument
			}
			value = string(secretProxy)
			clear(secretProxy)
			if !validURL(value.(string), true) {
				return WriteOutcome{}, errWriteArgument
			}
		} else if value == nil || value == "" {
			method = "DELETE"
			value = ""
		} else {
			s, ok := value.(string)
			if !ok || !validURL(s, false) {
				return WriteOutcome{}, errWriteArgument
			}
		}
	default:
		return WriteOutcome{}, errWriteArgument
	}
	if key != "proxy-url" && secretProxy != nil {
		return WriteOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	var body any
	if method != "DELETE" {
		body = value
	}
	return c.apply(ctx, method, spec.route, "", nil, body, func() bool {
		v, e := c.readValue(ctx, spec.route, nil)
		if method == "DELETE" {
			var ce *domain.CPAError
			if errors.As(e, &ce) && ce != nil && ce.Kind == domain.EndpointUnavailable {
				return true
			}
			if e != nil {
				return false
			}
			if v == nil || equalWire(v, "") {
				return true
			}
			if m := obj(v); m != nil {
				inner, ok := m[path.Base(spec.route)]
				return ok && (inner == nil || equalWire(inner, ""))
			}
			return false
		}
		if e != nil {
			return false
		}
		if equalWire(v, value) {
			return true
		}
		if m := obj(v); m != nil {
			inner, ok := m[path.Base(spec.route)]
			return ok && equalWire(inner, value)
		}
		return false
	}, false, "config")
}

func (c *Client) providerRows(ctx context.Context, ref ResourceRef) ([]any, error) {
	p, ok := pools[ref.Pool]
	if !ok || ref.Index < 0 {
		return nil, errWriteArgument
	}
	rows, e := c.readList(ctx, p.route, ref.Pool, p.legacyKey)
	if e != nil {
		return nil, e
	}
	if ref.Index >= len(rows) || obj(rows[ref.Index]) == nil {
		return nil, errWriteArgument
	}
	if ref.Pool == "openai-compatibility" && (ref.MatchName == "" || str(obj(rows[ref.Index])["name"]) != ref.MatchName) {
		return nil, errWriteArgument
	}
	return rows, nil
}

var v8KeyLevelFields = map[string]bool{
	"api-key":                    true,
	"weight":                     true,
	"websockets":                 true,
	"alpha-search":               true,
	"fingerprint-profile":        true,
	"rebuild-mid-system-message": true,
	"cloak":                      true,
}

func cloneProviderEntry(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	maps.Copy(dst, src)
	if ks := arr(src["keys"]); ks != nil {
		clonedKeys := make([]any, len(ks))
		for i, item := range ks {
			if km := obj(item); km != nil {
				cm := make(map[string]any, len(km))
				maps.Copy(cm, km)
				clonedKeys[i] = cm
			} else {
				clonedKeys[i] = item
			}
		}
		dst["keys"] = clonedKeys
	}
	return dst
}

func extractProviderField(entry map[string]any, field string) any {
	if ks := arr(entry["keys"]); len(ks) > 0 && v8KeyLevelFields[field] {
		if km := obj(ks[0]); km != nil {
			if v, ok := km[field]; ok {
				return v
			}
		}
	}
	return entry[field]
}

func (c *Client) PatchProvider(ctx context.Context, ref ResourceRef, patch ProviderPatch, newAPIKey, newProxyURL []byte) (WriteOutcome, error) {
	defer clear(newAPIKey)
	defer clear(newProxyURL)
	p, ok := pools[ref.Pool]
	m, e := patchFields(patch)
	if !ok || ref.Index < 0 || e != nil || !nullOption(m, "clearWeight", "weight") || !nullOption(m, "clearDisableCooling", "disable-cooling") {
		return WriteOutcome{}, errWriteArgument
	}
	compatKey := ""
	if newAPIKey != nil {
		if !validSecret(newAPIKey) || !bytes.Equal(bytes.TrimSpace(newAPIKey), newAPIKey) {
			return WriteOutcome{}, errWriteArgument
		}
		if ref.Pool == "openai-compatibility" {
			compatKey = string(newAPIKey)
		} else {
			m["api-key"] = string(newAPIKey)
		}
		clear(newAPIKey)
	}
	if newProxyURL != nil {
		s := string(newProxyURL)
		clear(newProxyURL)
		if s != "" && !validURL(s, true) {
			return WriteOutcome{}, errWriteArgument
		}
		m["proxy-url"] = s
	}
	caps := strings.Fields(p.patch)
	for k := range m {
		if !slices.Contains(caps, k) {
			return WriteOutcome{}, errWriteArgument
		}
	}
	if len(m) == 0 && compatKey == "" {
		return WriteOutcome{}, errWriteArgument
	}
	if patch.Headers != nil {
		for k, v := range *patch.Headers {
			if !headerName.MatchString(k) || sensitive(norm(k)) || safeText(v) != v || strings.ContainsAny(v, "\r\n") {
				return WriteOutcome{}, errWriteArgument
			}
		}
	}
	if patch.Name != nil && strings.TrimSpace(*patch.Name) == "" {
		return WriteOutcome{}, errWriteArgument
	}
	if patch.BaseURL != nil {
		s := *patch.BaseURL
		if s != "" && !validURL(s, false) || s == "" && slices.Contains([]string{"openai-compatibility", "codex", "xai"}, ref.Pool) {
			return WriteOutcome{}, errWriteArgument
		}
	}
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	rows, e := c.providerRows(ctx, ref)
	if e != nil {
		return WriteOutcome{}, e
	}
	current := obj(rows[ref.Index])
	if ref.Pool == "gemini" || ref.Pool == "interactions" {
		key := str(extractProviderField(current, "api-key"))
		base := str(current["base-url"])
		if m["api-key"] != nil {
			key = str(m["api-key"])
		}
		if patch.BaseURL != nil {
			base = *patch.BaseURL
		}
		if strings.TrimSpace(key) == "" && strings.TrimSpace(base) == "" {
			return WriteOutcome{}, errWriteArgument
		}
	}

	updatedEntry := cloneProviderEntry(current)
	keysField := "keys"
	if ref.Pool == "openai-compatibility" {
		if current["keys"] == nil && current["api-key-entries"] != nil {
			keysField = "api-key-entries"
		}
		if compatKey != "" {
			entries := arr(current[keysField])
			if len(entries) > 1 || (current[keysField] != nil && entries == nil) {
				return WriteOutcome{}, errWriteArgument
			}
			entry := map[string]any{"api-key": compatKey}
			if len(entries) == 1 {
				row := obj(entries[0])
				if row == nil {
					return WriteOutcome{}, errInvalid
				}
				for k, v := range row {
					switch k {
					case "weight", "proxy-url":
						entry[k] = v
					case "auth-index", "auth_index", "api-key":
					default:
						return WriteOutcome{}, errWriteArgument
					}
				}
			}
			m[keysField] = []any{entry}
		}
	}

	hasV8Keys := ref.Pool != "openai-compatibility" && arr(updatedEntry["keys"]) != nil
	for k, v := range m {
		if hasV8Keys && v8KeyLevelFields[k] {
			ks := arr(updatedEntry["keys"])
			if len(ks) == 0 {
				ks = []any{map[string]any{}}
			}
			km := obj(ks[0])
			if km == nil {
				return WriteOutcome{}, errInvalid
			}
			if v == nil {
				delete(km, k)
			} else {
				km[k] = v
			}
			updatedEntry["keys"] = ks
		} else {
			if v == nil {
				delete(updatedEntry, k)
			} else {
				updatedEntry[k] = v
			}
		}
	}

	nextRows := make([]any, len(rows))
	copy(nextRows, rows)
	nextRows[ref.Index] = updatedEntry

	return c.apply(ctx, "PUT", p.route, "", nil, nextRows, func() bool {
		after, e := c.readList(ctx, p.route, ref.Pool, p.legacyKey)
		if e != nil || len(after) != len(rows) {
			return false
		}
		got := obj(after[ref.Index])
		if got == nil {
			return false
		}
		for k, v := range m {
			switch k {
			case "cloak":
				if !matches(obj(extractProviderField(got, k)), obj(v)) {
					return false
				}
			case "keys", "api-key-entries":
				a := arr(got[k])
				if len(a) != 1 || !matches(obj(a[0]), obj(arr(v)[0])) {
					return false
				}
			default:
				if !equalWire(extractProviderField(got, k), v) {
					return false
				}
			}
		}
		return true
	}, false, "providers", "accounts", "quotas")
}

func (c *Client) DeleteProvider(ctx context.Context, ref ResourceRef) (WriteOutcome, error) {
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	rows, e := c.providerRows(ctx, ref)
	if e != nil {
		return WriteOutcome{}, e
	}
	p := pools[ref.Pool]
	want := slices.Delete(slices.Clone(rows), ref.Index, ref.Index+1)
	if want == nil {
		want = []any{}
	}
	return c.apply(ctx, "PUT", p.route, "", nil, want, func() bool {
		after, e := c.readList(ctx, p.route, ref.Pool, p.legacyKey)
		return e == nil && slices.EqualFunc(want, after, reflect.DeepEqual)
	}, false, "providers", "accounts", "quotas")
}

func (c *Client) AddClientAPIKey(ctx context.Context, secret []byte) (WriteOutcome, error) {
	return c.clientKey(ctx, "add", -1, secret)
}

func (c *Client) ReplaceClientAPIKey(ctx context.Context, index int, secret []byte) (WriteOutcome, error) {
	return c.clientKey(ctx, "replace", index, secret)
}

func (c *Client) DeleteClientAPIKey(ctx context.Context, index int) (WriteOutcome, error) {
	return c.clientKey(ctx, "delete", index, nil)
}

func (c *Client) clientKey(ctx context.Context, op string, index int, secret []byte) (WriteOutcome, error) {
	defer clear(secret)
	var key string
	if op != "delete" {
		if !validSecret(secret) {
			return WriteOutcome{}, errWriteArgument
		}
		key = string(secret)
		clear(secret)
	}
	if op != "add" && index < 0 {
		return WriteOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return WriteOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	rows, e := c.readList(ctx, "config/access/api-keys", "api-keys")
	if e != nil {
		return WriteOutcome{}, e
	}
	for _, v := range rows {
		s, ok := v.(string)
		if !ok || s == "" {
			return WriteOutcome{}, errInvalid
		}
		if op != "delete" && s == key {
			return WriteOutcome{}, errWriteArgument
		}
	}
	if op != "add" && index >= len(rows) {
		return WriteOutcome{}, errWriteArgument
	}
	updated := slices.Clone(rows)
	switch op {
	case "add":
		updated = append(updated, key)
	case "replace":
		updated[index] = key
	case "delete":
		updated = slices.Delete(updated, index, index+1)
	}
	if updated == nil {
		updated = []any{}
	}
	return c.apply(ctx, "PUT", "config/access/api-keys", "", nil, updated, func() bool {
		after, e := c.readList(ctx, "config/access/api-keys", "api-keys")
		return e == nil && slices.EqualFunc(updated, after, reflect.DeepEqual)
	}, false, "providers", "inference")
}

func (c *Client) ClearLogs(ctx context.Context) (ClearLogsResult, error) {
	var r ClearLogsResult
	if !writeMu.TryLock() {
		return r, ErrWriteBusy
	}
	defer writeMu.Unlock()
	raw, e := c.mutate(ctx, "DELETE", "observability/logs", "", nil, nil)
	if e != nil {
		return r, e
	}
	defer clear(raw)
	var ack struct {
		Success bool
		Removed *int
	}
	if json.Unmarshal(raw, &ack) != nil || !ack.Success || ack.Removed == nil || *ack.Removed < 0 {
		return r, errInvalid
	}
	r.Removed = *ack.Removed
	m, e := c.readObject(ctx, "observability/logs", url.Values{"limit": {"1"}})
	lines, ok := m["lines"].([]any)
	r.WriteOutcome = outcome(e == nil && ok && len(lines) == 0, false, "logs")
	return r, nil
}
