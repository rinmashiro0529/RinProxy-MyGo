package cpaadmin

import (
	"bytes"
	"cpa-quota-mygo/internal/core/domain"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const mask = "••••"

var errInvalid = &domain.CPAError{Kind: domain.InvalidResponse, Layer: domain.Management}

func ContainsAnySecret(payload string, canaries []string) bool {
	for _, s := range canaries {
		if s != "" && strings.Contains(payload, s) {
			return true
		}
	}
	return false
}
func norm(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if r == '-' || r == '_' {
			return -1
		}
		return r
	}, s))
}
func keyHint(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= 12 {
		return mask
	}
	return mask + string(r[len(r)-4:])
}

var credential = regexp.MustCompile(`(?i)(?:\b(?:sk-|pk_live_|rk_live_|gh[pousr]_|github_pat_|xox[baprs]-|AIza|ya29\.|eyJ)[a-z0-9._=+/\-]{5,}|-----BEGIN [^-]*PRIVATE KEY-----|\b(?:Bearer|Basic)\s+\S+|(?:api[-_]?keys?|token|cookie|password|secret|authorization)\s*[:=]\s*\S+)`)
var urls = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s<>"']+`)
var ident = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/@+-]{0,255}$`)
var headerName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,95}$`)

func safeURL(s string) string {
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || !strings.Contains(" http https socks5 socks5h socks4 ", " "+u.Scheme+" ") {
		return mask
	}
	user := ""
	if u.User != nil {
		user = "***:***@"
	}
	if credential.MatchString(u.Host) {
		return mask
	}
	p := u.EscapedPath()
	if credential.MatchString(u.Path) || strings.ContainsAny(u.Path, "@\\") {
		p = "/"
	}
	return u.Scheme + "://" + user + u.Host + p
}
func proxyHost(s string) string {
	u, e := url.Parse(s)
	if e != nil || u.Hostname() == "" || credential.MatchString(u.Host) {
		return ""
	}
	return u.Host
}
func safeText(s string) string {
	if len(s) > 4096 || strings.Contains(s, "-----BEGIN") || strings.ContainsAny(s, "\r\n\x00") {
		return mask
	}
	s = urls.ReplaceAllStringFunc(s, safeURL)
	if credential.MatchString(s) {
		return mask
	}
	return s
}
func scheme(s string) string {
	f := strings.Fields(s)
	if len(f) > 1 {
		switch strings.ToLower(f[0]) {
		case "bearer":
			return "Bearer " + mask
		case "basic":
			return "Basic " + mask
		case "digest":
			return "Digest " + mask
		case "token":
			return "Token " + mask
		}
	}
	return mask
}

// Only an explicitly OAuth-backed, conventional mailbox is displayable as
// an account. Unknown account types (and ambiguous short keys) stay masked.
var mailbox = regexp.MustCompile(`^[A-Za-z0-9_.+%-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)

func publicAccount(row map[string]any) bool {
	s := str(row["account"])
	return strings.EqualFold(str(row["account_type"]), "oauth") && len(s) <= 254 && mailbox.MatchString(s) && safeText(s) == s
}

func sensitive(k string) bool {
	switch k {
	case "account", "quotaprobe", "headers", "proxyurl", "apikeyentries", "apikeys", "cookies", "key", "passphrase", "credential", "credentials", "sensitivewords":
		return true
	}
	for _, s := range []string{"apikey", "token", "secret", "password", "cookie", "authorization", "privatekey", "managementkey"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}
func str(v any) string         { s, _ := v.(string); return s }
func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func arr(v any) []any          { a, _ := v.([]any); return a }
func decode(data []byte) (any, error) {
	if len(data) > 4<<20 || !json.Valid(data) {
		return nil, errInvalid
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil, errInvalid
	}
	return v, nil
}

// Gather credentials before projecting *any* sibling. An upstream label or
// error can echo a short credential that cannot be detected by its shape.
type broker struct{ replace *strings.Replacer }

func newBroker(v any, known ...string) (broker, error) {
	seen := map[string]bool{}
	for _, s := range known {
		if s != "" {
			seen[s] = true
		}
	}
	nodes := 0
	var visit func(any, int, bool) error
	visit = func(v any, d int, secret bool) error {
		nodes++
		if d > 64 || nodes > 250000 || len(seen) > 16384 {
			return errInvalid
		}
		switch x := v.(type) {
		case string:
			if secret && x != "" {
				seen[x] = true
			}
			for _, s := range urls.FindAllString(x, -1) {
				if u, e := url.Parse(s); e == nil && u.User != nil {
					if n := u.User.Username(); n != "" {
						seen[n] = true
					}
					if p, b := u.User.Password(); b && p != "" {
						seen[p] = true
					}
				}
			}
		case []any:
			for _, v := range x {
				if e := visit(v, d+1, secret); e != nil {
					return e
				}
			}
		case map[string]any:
			for k, v := range x {
				nk := norm(k)
				if _, s, b := strings.Cut(k, "|"); b && s != "" {
					seen[s] = true
				}
				sens := sensitive(nk)
				// The provider envelope is a list of records (or v8 api-keys pool map / group keys list),
				// not a list of raw key strings.
				if _, ok := v.([]any); ok {
					for _, p := range pools {
						if k == p.legacyKey {
							sens = false
							break
						}
					}
				}
				if nk == "apikeys" && obj(v) != nil {
					sens = false
				}
				if nk == "keys" {
					if list, ok := v.([]any); ok && !allObjects(list) {
						sens = true
					}
				}
				if nk == "account" && publicAccount(x) {
					sens = false
				}
				if nk == "apikeyentries" || nk == "idtoken" && obj(v) != nil || nk == "proxyurl" {
					sens = false
				}
				if nk == "authorization" || nk == "proxyauthorization" {
					if _, s, b := strings.Cut(str(v), " "); b && s != "" {
						seen[s] = true
					}
				}
				if e := visit(v, d+1, secret || sens); e != nil {
					return e
				}
			}
		}
		return nil
	}
	if e := visit(v, 0, false); e != nil {
		return broker{}, e
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	pairs := make([]string, 0, len(keys)*2)
	for _, k := range keys {
		pairs = append(pairs, k, mask)
	}
	return broker{strings.NewReplacer(pairs...)}, nil
}
func (b broker) text(s string) string { return b.replace.Replace(safeText(s)) }
func (b broker) identifier(s string) string {
	if !ident.MatchString(s) || b.text(s) != s {
		return mask
	}
	return s
}

// Names in opaque plugin config and map-shaped wire payloads can themselves be secrets.
var knownSecretNames = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range strings.Fields("apikey apikeys apikeyentries accesstoken refreshtoken idtoken token secret password cookie cookies authorization proxyauthorization xapikey headers proxyurl quotaprobe account privatekey key passphrase credential credentials managementkey clientsecret sensitivewords") {
		m[s] = true
	}
	return m
}()
var displayFields = func() map[string]bool {
	m := map[string]bool{}
	for _, k := range strings.Fields(`id auth_index name type provider label status status_message disabled unavailable runtime_only source size success failed recent_requests time quota model_quotas observed_at signals supports_quota quota_provider quota_plugin_id email project_id account_type created_at modtime updated_at last_refresh next_retry_after priority note weight websockets request_retry cooldowns model models alias display_name owned_by prefix base_url excluded_models disable_cooling alpha_search support_prompt_cache_key fingerprint_profile rebuild_mid_system_message cloak mode strict_mode cache_user_id version description author installed installed_version install_source_status path configured registered enabled effective_enabled supports_oauth oauth_provider metadata config_fields menus menu enum_values github_repository install_type homepage license tags platforms goos goarch update_available auth_required auth_configured repository fork action match match-regexr strategy session-affinity session-affinity-ttl session-affinity-subagents switch-project switch-preview-model antigravity-credits plan_type chatgpt_account_id chatgpt_subscription_active_start chatgpt_subscription_active_until reason level scope next_available_at expires_at model_id model_key retry_at remaining_seconds backoff_level http_status cooling reset_at include exclude idle-conn-timeout max-idle-conns-per-host max-sessions disable-private-remote-ips public-ip udp-port-min udp-port-max`) {
		m[norm(k)] = true
	}
	return m
}()

// scrub is fail-closed for unknown names (which themselves can contain keys).
// In opaque plugin configuration even familiar field names have unknown semantics.
func (b broker) scrub(v any, k string, count *int, opaque bool) any {
	n := norm(k)
	if sensitive(n) {
		*count++
		if opaque {
			return mask
		}
		switch n {
		case "proxyurl":
			if str(v) != "" {
				return b.replace.Replace(safeURL(str(v)))
			}
		case "authorization", "proxyauthorization":
			return scheme(str(v))
		case "headers":
			m := map[string]any{}
			for h, val := range obj(v) {
				if !headerName.MatchString(h) || b.text(h) != h {
					continue
				}
				if norm(h) == "authorization" || norm(h) == "proxyauthorization" {
					m[h] = scheme(str(val))
				} else {
					m[h] = mask
				}
			}
			return m
		}
		return map[string]any{"configured": v != nil && v != "", "hint": mask}
	}
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, val := range x {
			nk := norm(key)
			if nk == "keys" {
				if list, ok := val.([]any); ok && allObjects(list) {
					out[key] = b.scrub(val, key, count, opaque)
					continue
				}
				*count++
				out[key] = mask
				continue
			}
			if !displayFields[nk] && !knownSecretNames[nk] {
				*count++
				out["_redacted"] = mask
				continue
			}
			if len(key) > 100 || strings.Contains(key, "|") || b.text(key) != key {
				*count++
				out["_redacted"] = mask
				continue
			}
			out[key] = b.scrub(val, key, count, opaque)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = b.scrub(v, k, count, opaque)
		}
		return out
	case string:
		if opaque || k == "" {
			*count++
			return mask
		}
		s := b.text(x)
		if s != x {
			*count++
		}
		return s
	default:
		if opaque && v != nil {
			*count++
			return mask
		}
		return v
	}
}
func (b broker) raw(v any, opaque bool) (string, int, error) {
	n := 0
	o := b.scrub(v, "", &n, opaque)
	j, e := json.MarshalIndent(o, "", "  ")
	if e != nil {
		return "", 0, errInvalid
	}
	return string(j), n, nil
}
func SanitizeRawJSON(data []byte) (string, int, error) {
	v, e := decode(data)
	if e != nil {
		return "", 0, e
	}
	b, e := newBroker(v)
	if e != nil {
		return "", 0, e
	}
	return b.raw(v, false)
}
func project(v any, target any) error {
	raw, e := json.Marshal(v)
	if e != nil || json.Unmarshal(raw, target) != nil {
		return errInvalid
	}
	return nil
}

// Fold only schema keys at the outer level; nested dynamic identifiers keep their spelling.
func folded(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[norm(k)] = v
	}
	return out
}
func (b broker) fields(m map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			n := 0
			out[k] = b.scrub(v, k, &n, false)
		}
	}
	return out
}
func safeSegment(s string) bool {
	return len(s) > 0 && len(s) <= 255 && utf8.ValidString(s) && s != "." && s != ".." && !strings.ContainsAny(s, "/\\%?#:\x00\r\n")
}

func allObjects(list []any) bool {
	for _, it := range list {
		if obj(it) == nil {
			return false
		}
	}
	return true
}

var errArgument = errors.New("invalid management read argument")
