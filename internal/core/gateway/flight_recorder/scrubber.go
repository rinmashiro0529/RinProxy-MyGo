package flight_recorder

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

const VaultSecretMask = "[REDACTED_VAULT_SECRET]"

var allowlistedHeaders = map[string]struct{}{
	"Accept":                        {},
	"Accept-Encoding":               {},
	"Anthropic-Beta":                {},
	"Anthropic-Version":             {},
	"Cf-Ray":                        {},
	"Content-Length":                {},
	"Content-Type":                  {},
	"Openai-Beta":                   {},
	"Request-Id":                    {},
	"Retry-After":                   {},
	"User-Agent":                    {},
	"X-Ratelimit-Limit-Requests":    {},
	"X-Ratelimit-Limit-Tokens":      {},
	"X-Ratelimit-Remaining-Requests": {},
	"X-Ratelimit-Remaining-Tokens":  {},
	"X-Ratelimit-Reset-Requests":    {},
	"X-Ratelimit-Reset-Tokens":      {},
	"X-Request-Id":                  {},
}

type regexRule struct {
	re   *regexp.Regexp
	repl string
}

var (
	pass2Rules = []regexRule{
		// PEM Private Keys (raw multiline or JSON \n escaped)
		{
			re:   regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----.*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`),
			repl: `[REDACTED_PEM_KEY]`,
		},
		// JWT tokens (3-part or 2-part eyJ...)
		{
			re:   regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]{8,})?\b`),
			repl: `[REDACTED_JWT]`,
		},
		// OpenAI / Anthropic / DeepSeek / Stripe sk-* and session tokens
		{
			re:   regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{12,}|sk_(?:live|test)_[A-Za-z0-9]{12,}|rk_(?:live|test)_[A-Za-z0-9]{12,}|sess-[A-Za-z0-9_-]{16,})\b`),
			repl: `[REDACTED_SK_TOKEN]`,
		},
		// Google API keys, OAuth access tokens, client secrets, refresh tokens
		{
			re:   regexp.MustCompile(`\b(?:AIza[0-9A-Za-z_-]{20,}|ya29\.[0-9A-Za-z_.-]{16,}|GOCSPX-[0-9A-Za-z_-]{16,})\b`),
			repl: `[REDACTED_GOOGLE_SECRET]`,
		},
		{
			re:   regexp.MustCompile(`1//0[0-9A-Za-z_-]{20,}`),
			repl: `[REDACTED_GOOGLE_REFRESH]`,
		},
		// GitHub / GitLab / npm / PyPI tokens
		{
			re:   regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|glptt-[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{16,}|pypi-[A-Za-z0-9_-]{20,})\b`),
			repl: `[REDACTED_GIT_PKG_TOKEN]`,
		},
		// Slack bot/user/app tokens and incoming webhook paths
		{
			re:   regexp.MustCompile(`\b(?:xox[baprs]-[0-9A-Za-z-]{12,}|xapp-[0-9A-Za-z-]{12,})\b`),
			repl: `[REDACTED_SLACK_TOKEN]`,
		},
		{
			re:   regexp.MustCompile(`hooks\.slack\.com/services/T[A-Z0-9]+/B[A-Z0-9]+/[A-Za-z0-9]+`),
			repl: `hooks.slack.com/services/[REDACTED_WEBHOOK]`,
		},
		// AWS Access Key IDs & Secret Access Keys
		{
			re:   regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[0-9A-Z]{16}\b`),
			repl: `[REDACTED_AWS_KEY_ID]`,
		},
		{
			re:   regexp.MustCompile(`(?i)(aws_secret_access_key\s*(?:\\?["'])?\s*[:=]\s*(?:\\?["'])?)[A-Za-z0-9/+=]{24,}`),
			repl: `${1}[REDACTED_AWS_SECRET]`,
		},
		// AI / Cloud / Subkey ecosystem prefixes (HuggingFace, Groq, Perplexity, Replicate, SendGrid, DigitalOcean, HashiCorp Vault, CPA subkeys)
		{
			re:   regexp.MustCompile(`\b(?:hf_[A-Za-z0-9]{16,}|gsk_[A-Za-z0-9]{16,}|pplx-[A-Za-z0-9]{16,}|r8_[A-Za-z0-9]{16,}|SG\.[A-Za-z0-9_-]{12,}\.[A-Za-z0-9_-]{12,}|dop_v1_[0-9a-fA-F]{24,}|hvs\.[A-Za-z0-9_-]{16,}|cpa_[A-Za-z0-9_-]{16,})\b`),
			repl: `[REDACTED_API_TOKEN]`,
		},
		// Authorization scheme echoes in body / error messages
		{
			re:   regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`),
			repl: `Bearer [REDACTED_BEARER_TOKEN]`,
		},
		{
			re:   regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=_-]{8,}`),
			repl: `Basic [REDACTED_BASIC_AUTH]`,
		},
		// URL embedded userinfo credentials (https://user:secret@host)
		{
			re:   regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@"']+:)` + `([^@\s"'\\]+)` + `(@)`),
			repl: `${1}[REDACTED_URL_SECRET]${3}`,
		},
		// URL query string secret parameters (?api_key=... / &access_token=...)
		{
			re:   regexp.MustCompile(`(?i)([?&](?:api[-_]?key|apikey|access[-_]?token|refresh[-_]?token|client[-_]?secret|auth[-_]?token|x-api-key|key|token|password|secret)=)([^&\s"'\\]{6,})`),
			repl: `${1}[REDACTED_QUERY_SECRET]`,
		},
	}

	jsonSecretFieldRe = regexp.MustCompile(
		`(?i)("(?:api[-_]?key|apikey|access[-_]?token|refresh[-_]?token|id[-_]?token|client[-_]?secret|private[-_]?key|secret[-_]?key|auth[-_]?token|webhook[-_]?secret|signing[-_]?secret|password|passwd|x-api-key)"\s*:\s*")((?:\\.|[^"\\\r\n]){4,})(")`,
	)

	escapedJSONSecretFieldRe = regexp.MustCompile(
		`(?i)(\\"(?:api[-_]?key|apikey|access[-_]?token|refresh[-_]?token|id[-_]?token|client[-_]?secret|private[-_]?key|secret[-_]?key|auth[-_]?token|webhook[-_]?secret|signing[-_]?secret|password|passwd|x-api-key)\\"\s*:\s*\\")([^"\\\r\n]{4,})(\\")`,
	)
)

// Scrubber implements the two-pass payload & header scrubber:
// Pass 1: Strict header allowlist + managed Vault credential dictionary exact erasure.
// Pass 2: Pure Go RE2 pattern erasure preserving business code and valid JSON structure.
type Scrubber struct {
	mu       sync.Mutex
	secrets  map[string]struct{}
	replacer atomic.Pointer[strings.Replacer]
}

func NewScrubber(initialVaultSecrets ...string) *Scrubber {
	s := &Scrubber{
		secrets: make(map[string]struct{}),
	}
	if len(initialVaultSecrets) > 0 {
		s.RegisterVaultSecrets(initialVaultSecrets...)
	}
	return s
}

func (s *Scrubber) RegisterVaultSecrets(fragments ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := false
	for _, frag := range fragments {
		trimmed := strings.TrimSpace(frag)
		if len(trimmed) < 4 {
			continue
		}
		if _, exists := s.secrets[trimmed]; !exists {
			s.secrets[trimmed] = struct{}{}
			changed = true
		}
	}
	if changed {
		s.rebuildReplacerLocked()
	}
}

func (s *Scrubber) RegisterVaultSecretBytes(secret []byte) {
	if len(secret) == 0 {
		return
	}
	s.RegisterVaultSecrets(string(secret))
}

func (s *Scrubber) ClearVaultSecrets() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.secrets)
	s.replacer.Store(nil)
}

func (s *Scrubber) rebuildReplacerLocked() {
	if len(s.secrets) == 0 {
		s.replacer.Store(nil)
		return
	}
	variantSet := make(map[string]struct{}, len(s.secrets)*4)
	for raw := range s.secrets {
		variantSet[raw] = struct{}{}
		if q := url.QueryEscape(raw); len(q) >= 4 {
			variantSet[q] = struct{}{}
		}
		jsonEsc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(raw)
		if len(jsonEsc) >= 4 {
			variantSet[jsonEsc] = struct{}{}
		}
		if len(raw) >= 6 {
			b64 := base64.StdEncoding.EncodeToString([]byte(raw))
			variantSet[b64] = struct{}{}
		}
	}

	ordered := make([]string, 0, len(variantSet))
	for v := range variantSet {
		ordered = append(ordered, v)
	}
	// Longest-first ordering ensures full tokens match before shorter sub-fragments.
	sort.Slice(ordered, func(i, j int) bool {
		if len(ordered[i]) != len(ordered[j]) {
			return len(ordered[i]) > len(ordered[j])
		}
		return ordered[i] < ordered[j]
	})

	pairs := make([]string, 0, len(ordered)*2)
	for _, v := range ordered {
		pairs = append(pairs, v, VaultSecretMask)
	}
	s.replacer.Store(strings.NewReplacer(pairs...))
}

// FilterAllowlistedHeaders performs Pass 1A: strips all non-allowlisted HTTP headers
// (such as Authorization, X-Api-Key, Cookie, Set-Cookie, Proxy-Authorization).
func FilterAllowlistedHeaders(h http.Header) map[string][]string {
	if len(h) == 0 {
		return nil
	}
	var out map[string][]string
	for k, vals := range h {
		canon := http.CanonicalHeaderKey(k)
		if _, ok := allowlistedHeaders[canon]; !ok {
			continue
		}
		if out == nil {
			out = make(map[string][]string, len(vals))
		}
		copied := make([]string, len(vals))
		copy(copied, vals)
		out[canon] = copied
	}
	return out
}

// ScrubHeaders runs Pass 1A header allowlist stripping plus Pass 1B + Pass 2
// scrubbing across retained header values.
func (s *Scrubber) ScrubHeaders(h http.Header) map[string][]string {
	filtered := FilterAllowlistedHeaders(h)
	for k, vals := range filtered {
		for i, v := range vals {
			vals[i] = s.ScrubString(v)
		}
		filtered[k] = vals
	}
	return filtered
}

// ScrubPayload runs Pass 1B (managed Vault dictionary erasure) and Pass 2
// (RE2 secret masking) on arbitrary request/response/error bytes.
func (s *Scrubber) ScrubPayload(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	return []byte(s.ScrubString(string(raw)))
}

// ScrubString runs Pass 1B + Pass 2 over text while preserving business code and JSON validity.
func (s *Scrubber) ScrubString(in string) string {
	if in == "" {
		return ""
	}
	out := in

	// Pass 1B: Managed Vault dictionary exact erasure.
	if s != nil {
		if rep := s.replacer.Load(); rep != nil {
			out = rep.Replace(out)
		}
	}

	// Pass 2: Pure Go RE2 structured & high-entropy secret scrubbing.
	for _, rule := range pass2Rules {
		out = rule.re.ReplaceAllString(out, rule.repl)
	}

	out = redactSecretJSONFields(out, jsonSecretFieldRe, `[REDACTED_FIELD]`)
	out = redactSecretJSONFields(out, escapedJSONSecretFieldRe, `[REDACTED_FIELD]`)
	return out
}

func redactSecretJSONFields(in string, re *regexp.Regexp, mask string) string {
	return re.ReplaceAllStringFunc(in, func(match string) string {
		sub := re.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		val := strings.TrimSpace(sub[2])
		if strings.HasPrefix(val, "[REDACTED_") && strings.HasSuffix(val, "]") {
			return match
		}
		return sub[1] + mask + sub[3]
	})
}
