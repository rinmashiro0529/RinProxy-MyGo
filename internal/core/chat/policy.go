package chat

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Protocol string

const (
	ChatCompletions Protocol = "openAIChatCompletions"
	Messages        Protocol = "anthropicMessages"
	maximumAttempts          = 6
	errorLimit               = 16384
)

type Effort string

const (
	Automatic Effort = "automatic"
	Off       Effort = "off"
	Low       Effort = "low"
	Medium    Effort = "medium"
	High      Effort = "high"
	XHigh     Effort = "xhigh"
	Max       Effort = "max"
)

var (
	levels  = []string{"max", "xhigh", "high", "medium", "low", "minimal", "none"}
	budgets = [...]int{32768, 24576, 16384, 8192, 2048}
	version = regexp.MustCompile(`^claude-(?:(?:opus|sonnet|haiku)-)?([0-9]+)(?:[-.]([0-9]{1,2})(?:[^0-9]|$))?`)
)

func leaf(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	return id[strings.LastIndexByte(id, '/')+1:]
}

func protocol(m Model) Protocol {
	id, owner := leaf(m.ID), strings.TrimSpace(strings.ToLower(m.Owner))
	if owner == "claude" || owner == "anthropic" || id == "claude" || strings.HasPrefix(id, "claude-") || strings.HasPrefix(id, "claude_") {
		return Messages
	}
	return ChatCompletions
}

func legacyBudget(id string) bool {
	v := version.FindStringSubmatch(leaf(id))
	if v == nil {
		return false
	}
	major, _ := strconv.Atoi(v[1])
	minor, _ := strconv.Atoi(v[2])
	return major < 4 || major == 4 && minor < 6
}

type Plan struct {
	Protocol  Protocol
	Requested Effort
	Applied   Effort // empty for automatic or omitted
	Omitted   bool   // explicit effort stripped for compatibility
	Wire      string // reasoning_effort or output_config.effort
	Style     string // "", "adaptive", or "budget"
	Budget    int
	MaxTokens int
	Tools     bool `json:"-"`
}

type toolCapability struct {
	protocol Protocol
	effort   Effort
}

func (q Plan) toolKey() toolCapability { return toolCapability{q.Protocol, q.Requested} }

type profile struct {
	endpointUnsupported, responsesUnsupported, noReasoning, noBudget, noAdaptive bool
	ceiling                                                                      int
	// Two independent sets of rejected values (including exclusions from
	// a provider's allowed-values list). Value copies are race independent.
	openAI, anthropic [7]bool
	toolsUnsupported  map[toolCapability]bool // immutable after publication
}

func planFor(m Model, effort Effort, route Protocol, p profile, providerDefault bool) Plan {
	q := Plan{Protocol: route, Requested: effort}
	cap := 64000
	for _, n := range []int{m.MaxTokens, p.ceiling} {
		if n > 0 {
			cap = min(cap, n)
		}
	}
	if route == Messages {
		q.MaxTokens = min(16384, cap)
		if effort == Off {
			q.Applied = Off
			return q
		}
	}
	if effort == Automatic {
		return q
	}
	q.Omitted = true
	if p.noReasoning || providerDefault {
		return q
	}
	idx := slices.Index(levels[:5], string(effort))
	if route == Messages {
		if p.noBudget && p.noAdaptive {
			return q
		}
		if !p.noBudget && (legacyBudget(m.ID) || p.noAdaptive) {
			if cap <= 1024 {
				return q
			}
			q.Budget = min(budgets[idx], max(1024, cap-1024))
			q.MaxTokens = min(cap, max(16384, q.Budget+8192))
			for idx < 4 && q.Budget < budgets[idx] {
				idx++
			}
			q.Style, q.Applied, q.Omitted = "budget", Effort(levels[idx]), false
			return q
		}
	}
	candidates := levels[max(0, idx):5]
	blocked := p.openAI
	if effort == Off {
		candidates = []string{"none", "minimal", "low"}
	}
	if route == Messages {
		blocked = p.anthropic
	}
	for _, v := range candidates {
		if blocked[slices.Index(levels, v)] {
			continue
		}
		q.Wire, q.Applied, q.Omitted = v, Effort(v), false
		switch v {
		case "none":
			q.Applied = Off
		case "minimal":
			q.Applied = Low
		}
		if route == Messages {
			q.Style = "adaptive"
		}
		break
	}
	return q
}

type rejection struct {
	kind    string
	allowed []string
	ceiling int
}

func (p *profile) record(q Plan, r rejection) {
	switch r.kind {
	case "tools":
		p.toolsUnsupported = maps.Clone(p.toolsUnsupported)
		if p.toolsUnsupported == nil {
			p.toolsUnsupported = make(map[toolCapability]bool)
		}
		p.toolsUnsupported[q.toolKey()] = true
	case "endpoint":
		p.endpointUnsupported = true
	case "responsesEndpoint":
		p.responsesUnsupported = true
	case "parameter":
		p.noReasoning = true
	case "adaptive":
		p.noAdaptive = true
	case "budget":
		p.noBudget = true
	case "ceiling":
		if p.ceiling == 0 || r.ceiling < p.ceiling {
			p.ceiling = r.ceiling
		}
	case "value":
		values := &p.openAI
		if q.Protocol == Messages {
			values = &p.anthropic
		}
		for i, v := range levels {
			if v == q.Wire || len(r.allowed) != 0 && !slices.Contains(r.allowed, v) {
				values[i] = true
			}
		}
	}
}

func containsAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

const toolFeature = `\b(?:tools|tool[ _-]calling|function[ _-]calling)\b`

var (
	ceilingPattern = regexp.MustCompile(`(?:max_tokens[^0-9]*[0-9]+\s*>\s*|maximum(?: allowed)?(?: is| of)?\s*[:=]?\s*|at most\s+|<=\s*|limit(?: of| is)?\s*[:=]?\s*)([0-9]+)`)
	allowedAnchor  = regexp.MustCompile(`(?:supported values|allowed values|valid values|must be one of|expected one of|one of:)`)
	effortWord     = regexp.MustCompile(`\b(?:max|xhigh|high|medium|low|minimal|none)\b`)
	toolRefusal    = regexp.MustCompile(`\b(?:does not support|cannot use|unsupported|unknown|unrecognized)(?: (?:parameter|field|argument|feature))?[: ]*` + toolFeature + `|` + toolFeature + `(?: (?:are|is))? (?:not supported|unsupported|not available|not enabled)\b`)
	unquoteFeature = strings.NewReplacer("doesn't", "does not", "'", "", "\"", "", "`", "")
	toolSubfield   = regexp.MustCompile(`\btools\s*(?:\[|\.\w)`)
	paramRefusal   = regexp.MustCompile(`^(?:(?:this|the) parameter is )?(?:not supported|unsupported)(?: (?:on|for|by) |[.!]?$)`)
)

// Only provider rejection details are inspected; they are never returned.
func classify(q Plan, body []byte) rejection {
	if len(body) == 0 || len(body) > errorLimit {
		return rejection{}
	}
	s := strings.ToLower(string(body))
	message := s
	var param, code string
	if strings.HasPrefix(strings.TrimSpace(s), "{") {
		var envelope struct{ Error json.RawMessage }
		if json.Unmarshal(body, &envelope) != nil {
			return rejection{}
		}
		if envelope.Error != nil {
			body = envelope.Error
		}
		var detail struct{ Message, Param, Type, Code string }
		if json.Unmarshal(body, &detail) != nil {
			return rejection{}
		}
		param, code = strings.ToLower(detail.Param), strings.ToLower(detail.Code)
		message = strings.ToLower(detail.Message)
		switch param {
		case "tools", "function_calling":
			if !q.Tools {
				return rejection{}
			}
		case "", "max_tokens", "effort", "reasoning", "reasoning_effort", "reasoning.effort", "thinking", "thinking.type", "thinking.budget_tokens", "budget_tokens", "output_config", "output_config.effort":
		default:
			return rejection{}
		}
		s = strings.ToLower(strings.Join([]string{detail.Param, detail.Type, detail.Code, detail.Message}, " "))
	}
	if containsAny(s, "context", "prompt is too long", "image", "billing", "quota", "filter", "content policy", "safety", "rate limit", "rate_limit", "rate-limit", "invalid_key", "invalid_api_key", "invalid api key", "invalid key", "authentication", "unauthorized", "insufficient credit") {
		return rejection{}
	}
	if q.Tools {
		if containsAny(s, "invalid argument", "invalid_argument", "tool_call_id", "tool_use_id", "schema", "arguments", "forbidden", "permission", "access denied", "access_denied", "authoriz", "auth_error", "api key", "api_key", "policy", "moderation") || toolSubfield.MatchString(s) {
			return rejection{}
		}
		featureParam := param == "tools" || param == "function_calling"
		message = strings.TrimSpace(unquoteFeature.Replace(message))
		if (param == "" || featureParam) && (toolRefusal.MatchString(message) || featureParam && (code == "unsupported_parameter" || paramRefusal.MatchString(message))) {
			return rejection{kind: "tools"}
		}
		if featureParam {
			return rejection{}
		}
	}
	if q.Protocol == Messages && strings.Contains(s, "max_tokens") {
		if match := ceilingPattern.FindStringSubmatch(s); match != nil {
			if n, err := strconv.Atoi(match[1]); err == nil && n > 0 && n < q.MaxTokens {
				return rejection{kind: "ceiling", ceiling: n}
			}
		}
	}
	if param == "max_tokens" || q.Wire == "" && q.Style == "" {
		return rejection{}
	}
	if param == "" && !containsAny(s, "reasoning_effort", "reasoning.effort", "thinking.", "thinking_config", "output_config", "budget_tokens",
		"unsupported reasoning", "reasoning is not supported", "does not support reasoning", "unsupported thinking", "thinking is not supported", "does not support thinking") {
		return rejection{}
	}
	if q.Wire != "" && strings.Contains(s, "effort") {
		if loc := allowedAnchor.FindStringIndex(s); loc != nil {
			return rejection{kind: "value", allowed: effortWord.FindAllString(s[loc[1]:], -1)}
		}
		if containsAny(s, "invalid_reasoning_effort", "invalid value", "unsupported value", "'"+q.Wire+"'", `"`+q.Wire+`"`) {
			return rejection{kind: "value"}
		}
	}
	if !containsAny(s, "not supported", "unsupported", "invalid", "deprecated", "unrecognized", "unknown", "extra inputs", "not permitted", "not allowed", "not enabled", "does not support", "must be", "should be", "use adaptive", "remove") {
		return rejection{}
	}
	if q.Style == "budget" && containsAny(s, "adaptive", "budget_tokens", "thinking.enabled") {
		return rejection{kind: "budget"}
	}
	if q.Style == "adaptive" && containsAny(s, "adaptive", "output_config", "'enabled'") {
		return rejection{kind: "adaptive"}
	}
	return rejection{kind: "parameter"}
}
