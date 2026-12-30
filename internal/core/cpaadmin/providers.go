package cpaadmin

import (
	"context"
	"path"
	"sort"
	"strings"
)

type poolSpec struct{ route, legacyKey, patch string }

var pools = map[string]poolSpec{
	"gemini":               {"config/api-keys/gemini", "gemini-api-key", "api-key weight prefix base-url proxy-url headers excluded-models disable-cooling request-retry request-scoped-errors"},
	"interactions":         {"config/api-keys/interactions", "interactions-api-key", "api-key weight prefix base-url proxy-url headers excluded-models disable-cooling request-retry request-scoped-errors"},
	"claude":               {"config/api-keys/claude", "claude-api-key", "api-key priority fingerprint-profile weight prefix base-url proxy-url models headers excluded-models rebuild-mid-system-message disable-cooling request-retry request-scoped-errors cloak"},
	"openai-compatibility": {"config/api-keys/openai-compatibility", "openai-compatibility", "name prefix disabled disable-cooling base-url api-key-entries models headers support-prompt-cache-key request-retry request-scoped-errors"},
	"codex":                {"config/api-keys/codex", "codex-api-key", "api-key weight prefix base-url proxy-url alpha-search models headers excluded-models disable-cooling request-retry request-scoped-errors"},
	"xai":                  {"config/api-keys/xai", "xai-api-key", "api-key priority weight prefix base-url websockets proxy-url models headers excluded-models disable-cooling request-retry request-scoped-errors"},
	"meta":                 {"config/api-keys/meta", "meta-api-key", "api-key priority weight prefix base-url proxy-url models headers excluded-models disable-cooling request-retry request-scoped-errors"},
	"vertex":               {"config/api-keys/vertex", "vertex-api-key", "api-key weight prefix base-url proxy-url headers models excluded-models disable-cooling request-retry"},
}

func extractObjectList(v any, keys ...string) ([]map[string]any, error) {
	if v == nil {
		return []map[string]any{}, nil
	}
	var rawList []any
	if a := arr(v); a != nil {
		rawList = a
	} else if m := obj(v); m != nil {
		found := false
		for _, k := range keys {
			if val, ok := m[k]; ok {
				if val != nil && arr(val) == nil {
					return nil, errInvalid
				}
				rawList = arr(val)
				found = true
				break
			}
		}
		if !found {
			return nil, errInvalid
		}
	} else {
		return nil, errInvalid
	}
	out := make([]map[string]any, 0, len(rawList))
	for _, row := range rawList {
		if obj(row) == nil {
			return nil, errInvalid
		}
		out = append(out, obj(row))
	}
	return out, nil
}

func (c *Client) Providers(ctx context.Context, pool string) ([]ProviderEntry, error) {
	p, ok := pools[pool]
	if !ok {
		return nil, errArgument
	}
	v, b, e := c.value(ctx, p.route, "", nil)
	if e != nil {
		return nil, e
	}
	rows, e := extractObjectList(v, pool, p.legacyKey)
	if e != nil {
		return nil, e
	}
	out := make([]ProviderEntry, 0, len(rows))
	for i, m := range rows {
		var d ProviderEntry
		source := m
		// In v8 grouped layout, key-specific metadata may reside on keys[0].
		if ks := arr(m["keys"]); len(ks) > 0 {
			if firstKey := obj(ks[0]); firstKey != nil {
				merged := make(map[string]any, len(m)+len(firstKey))
				for k, val := range firstKey {
					merged[k] = val
				}
				for k, val := range m {
					merged[k] = val
				}
				source = merged
			}
		}
		safe := b.fields(source, strings.Fields("name prefix base-url priority weight disabled models disable-cooling request-retry websockets alpha-search support-prompt-cache-key fingerprint-profile rebuild-mid-system-message")...)
		if e := project(folded(safe), &d); e != nil {
			return nil, e
		}
		if base := str(source["base-url"]); base != "" {
			d.BaseURL = b.text(safeURL(base))
		}
		d.ProxyHostMasked = b.text(proxyHost(str(source["proxy-url"])))
		d.Ref = ResourceRef{Pool: pool, Index: i, HasAuthIndex: str(m["auth-index"]) != "" || str(m["auth_index"]) != ""}
		if pool == "openai-compatibility" {
			d.Ref.MatchName = d.Name
		}
		d.CloakSummary = b.fields(obj(source["cloak"]), "mode", "strict-mode", "cache-user-id")
		for _, v := range arr(m["excluded-models"]) {
			d.ExcludedModels = append(d.ExcludedModels, b.text(str(v)))
		}
		for k := range obj(m["headers"]) {
			if headerName.MatchString(k) && b.text(k) == k {
				d.HeaderKeys = append(d.HeaderKeys, k)
			}
		}
		sort.Strings(d.HeaderKeys)
		keyRows := append([]any{m}, arr(m["api-key-entries"])...)
		keyRows = append(keyRows, arr(m["keys"])...)
		for _, v := range keyRows {
			row := obj(v)
			if str(row["auth-index"]) != "" || str(row["auth_index"]) != "" {
				d.Ref.HasAuthIndex = true
			}
			if k := str(row["api-key"]); k != "" {
				if d.KeyCount == 0 {
					d.KeyHint = keyHint(k)
				}
				d.KeyCount++
			}
		}
		d.KeyConfigured = d.KeyCount > 0
		d.PatchCapabilities = strings.Fields(p.patch)
		d.MaskedRawJSON, _, e = b.raw(m, false)
		if e != nil {
			return nil, e
		}
		out = append(out, d)
	}
	return out, nil
}

// BuildModelRouteIndex describes declared models, not inferred runtime defaults.
// Include original name, alias and prefixed matches; retain disabled and excluded rows.
func BuildModelRouteIndex(entries []ProviderEntry) map[string][]ModelRouteHit {
	index := map[string][]ModelRouteHit{}
	for _, p := range entries {
		for _, m := range p.Models {
			seen := map[string]bool{}
			excluded := false
			for _, pat := range p.ExcludedModels {
				for _, s := range []string{m.Name, m.Alias} {
					if s == "" {
						continue
					}
					if ok, _ := path.Match(strings.ToLower(pat), strings.ToLower(s)); ok {
						excluded = true
					}
				}
			}
			hit := ModelRouteHit{p.Ref, m.Name, m.Alias, p.Priority, p.Weight, excluded, p.Disabled}
			for _, s := range []string{m.Name, m.Alias} {
				if s == "" {
					continue
				}
				keys := []string{s}
				if p.Prefix != "" {
					keys = append(keys, p.Prefix+"/"+s)
				}
				for _, k := range keys {
					if !seen[k] {
						index[k] = append(index[k], hit)
						seen[k] = true
					}
				}
			}
		}
	}
	return index
}

func (c *Client) APIKeys(ctx context.Context) (ClientAPIKeySummary, error) {
	v, _, e := c.value(ctx, "config/access/api-keys", "", nil)
	if e != nil {
		return ClientAPIKeySummary{}, e
	}
	var rawList []any
	switch {
	case v == nil:
	case arr(v) != nil:
		rawList = arr(v)
	case obj(v) != nil:
		inner, ok := obj(v)["api-keys"]
		if !ok || inner != nil && arr(inner) == nil {
			return ClientAPIKeySummary{}, errInvalid
		}
		rawList = arr(inner)
	default:
		return ClientAPIKeySummary{}, errInvalid
	}
	out := ClientAPIKeySummary{Keys: []KeyRef{}}
	for i, item := range rawList {
		k, ok := item.(string)
		if !ok {
			return ClientAPIKeySummary{}, errInvalid
		}
		out.Keys = append(out.Keys, KeyRef{i, k != "", keyHint(k)})
	}
	out.Count = len(out.Keys)
	return out, nil
}

func (c *Client) APIKeyUsage(ctx context.Context) ([]APIKeyUsageEntry, error) {
	r, e := c.document(ctx, "observability/usage/api-keys", "", nil)
	if e != nil {
		return nil, e
	}
	out := []APIKeyUsageEntry{}
	for provider, group := range r.root {
		if obj(group) == nil {
			return nil, errInvalid
		}
		for composite, v := range obj(group) {
			base, k, ok := strings.Cut(composite, "|")
			if !ok || k == "" || obj(v) == nil {
				return nil, errInvalid
			}
			var d APIKeyUsageEntry
			if e := project(folded(r.b.fields(obj(v), "success", "failed", "recent_requests")), &d); e != nil {
				return nil, e
			}
			d.Provider = r.b.identifier(provider)
			if base != "" {
				d.BaseURL = r.b.text(safeURL(base))
			}
			d.KeyHint = keyHint(k)
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.BaseURL != b.BaseURL {
			return a.BaseURL < b.BaseURL
		}
		return a.KeyHint < b.KeyHint
	})
	return out, nil
}

func (c *Client) OAuthRules(ctx context.Context) (OAuthRulesSummary, error) {
	out := OAuthRulesSummary{map[string][]string{}, map[string][]OAuthAlias{}, map[string][]OAuthErrorRule{}}
	rules := []struct {
		route     string
		legacyKey string
	}{
		{"config/oauth/excluded-models", "oauth-excluded-models"},
		{"config/oauth/model-alias", "oauth-model-alias"},
		{"config/oauth/request-scoped-errors", "oauth-request-scoped-errors"},
	}
	for _, spec := range rules {
		r, e := c.document(ctx, spec.route, "", nil)
		if e != nil {
			return OAuthRulesSummary{}, e
		}
		group := r.root
		if wrapped, ok := r.root[spec.legacyKey]; ok {
			if wrapped != nil && obj(wrapped) == nil {
				return OAuthRulesSummary{}, errInvalid
			}
			group = obj(wrapped)
		}
		for provider, list := range group {
			p := r.b.identifier(provider)
			if list != nil && arr(list) == nil {
				return OAuthRulesSummary{}, errInvalid
			}
			for _, it := range arr(list) {
				switch spec.legacyKey {
				case "oauth-excluded-models":
					out.ExcludedModels[p] = append(out.ExcludedModels[p], r.b.text(str(it)))
				case "oauth-model-alias":
					var a OAuthAlias
					if e := project(r.b.fields(obj(it), "name", "alias", "fork"), &a); e != nil {
						return OAuthRulesSummary{}, e
					}
					out.ModelAlias[p] = append(out.ModelAlias[p], a)
				default:
					var rule OAuthErrorRule
					if e := project(folded(r.b.fields(obj(it), "status", "match", "match-regexr", "action")), &rule); e != nil {
						return OAuthRulesSummary{}, e
					}
					out.RequestScopedErrors[p] = append(out.RequestScopedErrors[p], rule)
				}
			}
		}
	}
	return out, nil
}
