package submeters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type providerAdapter struct {
	descriptor   ProviderDescriptor
	buildRequest func(ctx context.Context, baseURL, token string, req FetchRequest) (*http.Request, error)
	parse        func(body []byte, now time.Time) (*MeterSnapshot, error)
}

var providerOrder = []ProviderID{
	ProviderCodex,
	ProviderClaude,
	ProviderGemini,
	ProviderGrok,
	ProviderKimi,
	ProviderDevin,
	ProviderCopilot,
	ProviderMeta,
	ProviderOpenCodeGo,
	ProviderCommandCode,
}

var providerAdapters = map[ProviderID]providerAdapter{
	ProviderCodex: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderCodex,
			DisplayName:    "Codex",
			DefaultBaseURL: "https://chatgpt.com",
			EndpointPath:   "/backend-api/wham/usage",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, req FetchRequest) (*http.Request, error) {
			r, err := newBearerRequest(ctx, http.MethodGet, baseURL+"/backend-api/wham/usage", token, nil)
			if err != nil {
				return nil, err
			}
			r.Header.Set("Content-Type", "application/json")
			if acct := strings.TrimSpace(req.AccountID); acct != "" {
				r.Header.Set("Chatgpt-Account-Id", acct)
			}
			return r, nil
		},
		parse: ParseCodex,
	},
	ProviderClaude: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderClaude,
			DisplayName:    "Claude",
			DefaultBaseURL: "https://api.anthropic.com",
			EndpointPath:   "/api/oauth/usage",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			r, err := newBearerRequest(ctx, http.MethodGet, baseURL+"/api/oauth/usage", token, nil)
			if err != nil {
				return nil, err
			}
			r.Header.Set("anthropic-beta", "oauth-2025-04-20")
			return r, nil
		},
		parse: ParseClaude,
	},
	ProviderGemini: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderGemini,
			DisplayName:    "Gemini",
			DefaultBaseURL: "https://cloudcode-pa.googleapis.com",
			EndpointPath:   "/v1internal:retrieveUserQuota",
			Method:         http.MethodPost,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, req FetchRequest) (*http.Request, error) {
			payload := map[string]any{}
			if proj := strings.TrimSpace(req.AccountID); proj != "" {
				payload["project"] = proj
			}
			rawBody, err := json.Marshal(payload)
			if err != nil {
				return nil, &domain.CPAError{Kind: domain.InvalidResponse, Layer: domain.Local}
			}
			return newBearerRequest(ctx, http.MethodPost, baseURL+"/v1internal:retrieveUserQuota", token, rawBody)
		},
		parse: ParseGemini,
	},
	ProviderGrok: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderGrok,
			DisplayName:    "Grok",
			DefaultBaseURL: "https://cli-chat-proxy.grok.com",
			EndpointPath:   "/v1/billing",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			return newBearerRequest(ctx, http.MethodGet, baseURL+"/v1/billing", token, nil)
		},
		parse: ParseGrok,
	},
	ProviderKimi: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderKimi,
			DisplayName:    "Kimi",
			DefaultBaseURL: "https://api.moonshot.ai",
			EndpointPath:   "/v1/users/me/quota",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			return newBearerRequest(ctx, http.MethodGet, baseURL+"/v1/users/me/quota", token, nil)
		},
		parse: ParseKimi,
	},
	ProviderDevin: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderDevin,
			DisplayName:    "Devin",
			DefaultBaseURL: "https://api.devin.ai",
			EndpointPath:   "/v1/usage/quota",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			return newBearerRequest(ctx, http.MethodGet, baseURL+"/v1/usage/quota", token, nil)
		},
		parse: ParseDevin,
	},
	ProviderCopilot: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderCopilot,
			DisplayName:    "GitHub Copilot",
			DefaultBaseURL: "https://api.github.com",
			EndpointPath:   "/copilot_internal/user",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			r, err := newBearerRequest(ctx, http.MethodGet, baseURL+"/copilot_internal/user", token, nil)
			if err != nil {
				return nil, err
			}
			r.Header.Set("Accept", "application/vnd.github+json")
			return r, nil
		},
		parse: ParseCopilot,
	},
	ProviderMeta: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderMeta,
			DisplayName:    "Meta",
			DefaultBaseURL: "https://api.llama.com",
			EndpointPath:   "/v1/quota",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			return newBearerRequest(ctx, http.MethodGet, baseURL+"/v1/quota", token, nil)
		},
		parse: ParseMeta,
	},
	ProviderOpenCodeGo: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderOpenCodeGo,
			DisplayName:    "OpenCode Go",
			DefaultBaseURL: "https://api.opencode.ai",
			EndpointPath:   "/v1/subscription/quota",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			return newBearerRequest(ctx, http.MethodGet, baseURL+"/v1/subscription/quota", token, nil)
		},
		parse: ParseOpenCodeGo,
	},
	ProviderCommandCode: {
		descriptor: ProviderDescriptor{
			Provider:       ProviderCommandCode,
			DisplayName:    "CommandCode",
			DefaultBaseURL: "https://api.commandcode.ai",
			EndpointPath:   "/v1/quota",
			Method:         http.MethodGet,
		},
		buildRequest: func(ctx context.Context, baseURL, token string, _ FetchRequest) (*http.Request, error) {
			return newBearerRequest(ctx, http.MethodGet, baseURL+"/v1/quota", token, nil)
		},
		parse: ParseCommandCode,
	},
}

// AllProviders returns all 10 supported subscription quota meter provider IDs.
func AllProviders() []ProviderID {
	out := make([]ProviderID, len(providerOrder))
	copy(out, providerOrder)
	return out
}

// NormalizeProviderID canonicalizes raw into a supported ProviderID.
func NormalizeProviderID(raw string) (ProviderID, bool) {
	id := ProviderID(strings.ToLower(strings.TrimSpace(raw)))
	if _, ok := providerAdapters[id]; !ok {
		return "", false
	}
	return id, true
}

// Descriptor returns the endpoint descriptor for provider.
func Descriptor(provider ProviderID) (ProviderDescriptor, bool) {
	norm, ok := NormalizeProviderID(string(provider))
	if !ok {
		return ProviderDescriptor{}, false
	}
	return providerAdapters[norm].descriptor, true
}

func newBearerRequest(ctx context.Context, method, fullURL, token string, body []byte) (*http.Request, error) {
	var bodyReader *bytes.Reader
	var req *http.Request
	var err error
	if body != nil {
		bodyReader = bytes.NewReader(body)
		req, err = http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	} else {
		req, err = http.NewRequestWithContext(ctx, method, fullURL, nil)
	}
	if err != nil {
		return nil, &domain.CPAError{Kind: domain.InvalidServer, Layer: domain.Local}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// ParseCodex parses OpenAI / Codex WHAM usage responses.
func ParseCodex(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(ProviderCodex, o, now)
	s.Plan = o.str("plan_type", "planType")
	s.Credits = creditsFromObject(obj(o["credits"]))
	mainLimit := obj(o["rate_limit"])
	reviewLimit := obj(o["code_review_rate_limit"])
	extraLimits := array(o["additional_rate_limits"])
	if mainLimit == nil && reviewLimit == nil && len(extraLimits) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}

	addLimit := func(limit object, prefix string) {
		if limit == nil {
			return
		}
		for _, slot := range []string{"primary", "secondary"} {
			w := obj(limit[slot+"_window"])
			if w == nil {
				continue
			}
			mw := MeterWindow{
				QuotaWindow: domain.QuotaWindow{
					ID:              prefix + slot,
					Title:           prefix + slot,
					UsedFraction:    percentFraction(w["used_percent"]),
					DurationSeconds: durationSeconds(w["limit_window_seconds"]),
					ResetAt:         resetTime(w["reset_at"], w["reset_after_seconds"], now),
					Allowed:         boolean(limit["allowed"]),
					LimitReached:    boolean(limit["limit_reached"]),
				},
				WindowStart: timestamp(w.get("window_start", "windowStart")),
			}
			attachPace(&mw, now)
			s.Windows = append(s.Windows, mw)
		}
	}

	addLimit(mainLimit, "")
	addLimit(reviewLimit, "code-review-")
	for i, item := range extraLimits {
		e := obj(item)
		addLimit(obj(e["rate_limit"]), fmt.Sprintf("additional-%s-%d-", slug(e.str("limit_name", "metered_feature")), i+1))
	}
	return s, nil
}

// ParseClaude parses Anthropic Claude OAuth usage responses.
func ParseClaude(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(ProviderClaude, o, now)
	s.Plan = o.str("plan", "tier", "subscription_tier")

	namedWindows := []struct {
		key             string
		id              string
		title           string
		defaultDuration int64
	}{
		{key: "five_hour", id: "five-hour", title: "5-hour window", defaultDuration: 5 * 3600},
		{key: "seven_day", id: "seven-day", title: "7-day window", defaultDuration: 7 * 86400},
		{key: "seven_day_opus", id: "seven-day-opus", title: "7-day Opus", defaultDuration: 7 * 86400},
		{key: "seven_day_sonnet", id: "seven-day-sonnet", title: "7-day Sonnet", defaultDuration: 7 * 86400},
	}

	for _, nw := range namedWindows {
		w := obj(o[nw.key])
		if w == nil {
			continue
		}
		dur := durationSeconds(w.get("duration_seconds", "window_seconds"))
		resetAt := resetTime(w.get("resets_at", "reset_at", "resetAt"), w.get("reset_after_seconds"), now)
		if dur == nil && resetAt != nil {
			dur = ptr(nw.defaultDuration)
		}
		mw := MeterWindow{
			QuotaWindow: domain.QuotaWindow{
				ID:              nw.id,
				Title:           nw.title,
				DurationSeconds: dur,
				UsedFraction:    usedFractionFromObject(w),
				ResetAt:         resetAt,
				Allowed:         boolean(w.get("allowed")),
				LimitReached:    boolean(w.get("limit_reached")),
			},
			WindowStart: timestamp(w.get("window_start", "started_at")),
		}
		attachPace(&mw, now)
		s.Windows = append(s.Windows, mw)
	}

	for i, item := range array(o["windows"]) {
		if w := obj(item); w != nil {
			s.Windows = append(s.Windows, parseGenericWindow(w, fmt.Sprintf("window-%d", i+1), "", now))
		}
	}

	if extra := obj(o["extra_usage"]); extra != nil {
		currency := firstNonEmpty(extra.str("currency"), "USD")
		if used := number(extra.get("used_credits", "used")); used != nil {
			s.Metrics = append(s.Metrics, domain.QuotaMetric{ID: "extra-used", Label: "Extra usage used", Format: "currency", Currency: currency, Value: used})
		}
		if limit := number(extra.get("monthly_limit", "limit")); limit != nil {
			s.Metrics = append(s.Metrics, domain.QuotaMetric{ID: "extra-limit", Label: "Extra usage limit", Format: "currency", Currency: currency, Value: limit})
		}
		if enabled := boolean(extra.get("is_enabled", "enabled")); enabled != nil {
			s.Credits = &domain.QuotaCredits{HasCredits: enabled}
		}
	}

	if len(s.Windows) == 0 && len(s.Metrics) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}
	return s, nil
}

// ParseGemini parses Google Gemini Cloud Code / Code Assist quota responses.
func ParseGemini(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(ProviderGemini, o, now)
	s.Plan = o.str("plan", "tier", "tierName")
	s.Credits = creditsFromObject(obj(o["credits"]))

	buckets := array(o.get("buckets", "quotaBuckets"))
	for i, item := range buckets {
		b := obj(item)
		if b == nil {
			continue
		}
		modelID := b.str("modelId", "model_id", "model", "name")
		id := firstNonEmpty(slug(modelID), fmt.Sprintf("bucket-%d", i+1))
		title := firstNonEmpty(b.str("displayName", "title"), modelID, id)
		mw := MeterWindow{
			QuotaWindow: domain.QuotaWindow{
				ID:              id,
				Title:           title,
				DurationSeconds: durationSeconds(b.get("windowSeconds", "window_seconds", "duration_seconds")),
				UsedFraction:    usedFractionFromObject(b),
				ResetAt:         resetTime(b.get("resetTime", "reset_time", "resetAt", "reset_at"), b.get("resetAfterSeconds", "reset_after_seconds"), now),
				Allowed:         boolean(b.get("allowed")),
				LimitReached:    boolean(b.get("limitReached", "limit_reached")),
			},
			WindowStart: timestamp(b.get("windowStart", "window_start", "startedAt", "started_at")),
		}
		attachPace(&mw, now)
		s.Windows = append(s.Windows, mw)
	}

	if len(s.Windows) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}
	return s, nil
}

// ParseGrok parses xAI / Grok billing and quota responses.
func ParseGrok(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(ProviderGrok, o, now)
	s.Plan = o.str("plan", "tier")
	c := obj(o["config"])

	if c != nil {
		for _, f := range []struct{ key, id, label string }{
			{"monthlyLimit", "monthly-limit", "Monthly limit"},
			{"used", "used", "Used"},
			{"onDemandCap", "on-demand-cap", "On-demand cap"},
		} {
			if n := number(c[f.key]); n != nil {
				s.Metrics = append(s.Metrics, domain.QuotaMetric{
					ID:       f.id,
					Label:    f.label,
					Value:    ptr(*n / 100),
					Format:   "currency",
					Currency: "USD",
				})
			}
		}

		limit := number(c["monthlyLimit"])
		used := number(c["used"])
		var usedFrac *float64
		if limit != nil && *limit > 0 && used != nil && *used >= 0 {
			usedFrac = ptr(*used / *limit)
		}
		start := timestamp(c.get("billingPeriodStart", "billing_period_start"))
		if start == nil {
			start = timestamp(o.get("billingPeriodStart", "billing_period_start"))
		}
		end := timestamp(c.get("billingPeriodEnd", "billing_period_end"))
		if end == nil {
			end = timestamp(o.get("billingPeriodEnd", "billing_period_end"))
		}
		if usedFrac != nil || end != nil || start != nil {
			mw := MeterWindow{
				QuotaWindow: domain.QuotaWindow{
					ID:              "monthly",
					Title:           "Monthly",
					DurationSeconds: durationSeconds(c.get("duration_seconds", "window_seconds")),
					UsedFraction:    usedFrac,
					ResetAt:         end,
				},
				WindowStart: start,
			}
			attachPace(&mw, now)
			s.Windows = append(s.Windows, mw)
		}
	}

	for i, item := range array(o.get("windows", "rate_limits")) {
		if w := obj(item); w != nil {
			s.Windows = append(s.Windows, parseGenericWindow(w, fmt.Sprintf("window-%d", i+1), "", now))
		}
	}

	if len(s.Windows) == 0 && len(s.Metrics) == 0 {
		return nil, invalidResponse()
	}
	return s, nil
}

// ParseKimi parses Moonshot / Kimi subscription quota and balance responses.
func ParseKimi(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	if data := obj(o["data"]); data != nil && o["windows"] == nil && o["limits"] == nil && o["credits"] == nil && o["available_balance"] == nil {
		o = data
	}
	s := newSnapshot(ProviderKimi, o, now)
	s.Plan = o.str("plan", "membership", "tier")
	s.Credits = creditsFromObject(obj(o["credits"]))
	if s.Credits == nil {
		s.Credits = creditsFromObject(o)
	}

	currency := firstNonEmpty(o.str("currency"), "CNY")
	for _, f := range []struct{ key, id, label string }{
		{"available_balance", "available-balance", "Available balance"},
		{"cash_balance", "cash-balance", "Cash balance"},
		{"voucher_balance", "voucher-balance", "Voucher balance"},
	} {
		if n := number(o[f.key]); n != nil {
			s.Metrics = append(s.Metrics, domain.QuotaMetric{
				ID:       f.id,
				Label:    f.label,
				Value:    n,
				Format:   "currency",
				Currency: currency,
			})
		}
	}

	for i, item := range array(o.get("windows", "limits")) {
		if w := obj(item); w != nil {
			s.Windows = append(s.Windows, parseGenericWindow(w, fmt.Sprintf("limit-%d", i+1), "", now))
		}
	}

	if len(s.Windows) == 0 && len(s.Metrics) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}
	return s, nil
}

// ParseDevin parses Cognition Devin ACU consumption and cycle quota responses.
func ParseDevin(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(ProviderDevin, o, now)
	s.Plan = o.str("plan", "tier")
	s.Credits = creditsFromObject(obj(o["credits"]))

	acuUsed := number(o.get("acu_used", "acuUsed"))
	acuLimit := number(o.get("acu_limit", "acuLimit"))
	if acuUsed != nil {
		s.Metrics = append(s.Metrics, domain.QuotaMetric{ID: "acu-used", Label: "ACU used", Unit: "ACU", Value: acuUsed})
	}
	if acuLimit != nil {
		s.Metrics = append(s.Metrics, domain.QuotaMetric{ID: "acu-limit", Label: "ACU limit", Unit: "ACU", Value: acuLimit})
	}

	if acuUsed != nil || acuLimit != nil || !missing(o.get("used_fraction", "used_percent")) {
		mw := parseGenericWindow(o, "acu", "ACU Cycle", now)
		mw.ID = "acu"
		mw.Title = "ACU Cycle"
		s.Windows = append(s.Windows, mw)
	}

	for i, item := range array(o["windows"]) {
		if w := obj(item); w != nil {
			s.Windows = append(s.Windows, parseGenericWindow(w, fmt.Sprintf("window-%d", i+1), "", now))
		}
	}

	if len(s.Windows) == 0 && len(s.Metrics) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}
	return s, nil
}

// ParseCopilot parses GitHub Copilot internal entitlement and quota_snapshots responses.
func ParseCopilot(body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(ProviderCopilot, o, now)
	s.Plan = o.str("copilot_plan", "plan", "access_type_sku")

	topStart := timestamp(o.get("quota_start_date_utc", "quota_start_date", "window_start"))
	topReset := timestamp(o.get("quota_reset_date_utc", "quota_reset_date", "reset_at"))
	topDuration := durationSeconds(o.get("quota_window_seconds", "duration_seconds"))

	if snapshots := obj(o["quota_snapshots"]); snapshots != nil {
		keys := make([]string, 0, len(snapshots))
		for k := range snapshots {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			q := obj(snapshots[k])
			if q == nil {
				continue
			}
			unlimited := boolean(q["unlimited"])
			var usedFrac *float64
			if unlimited == nil || !*unlimited {
				usedFrac = usedFractionFromObject(q)
			}
			winStart := timestamp(q.get("window_start", "quota_start_date_utc"))
			if winStart == nil {
				winStart = topStart
			}
			winReset := resetTime(q.get("reset_at", "quota_reset_date_utc"), q.get("reset_after_seconds"), now)
			if winReset == nil {
				winReset = topReset
			}
			dur := durationSeconds(q.get("duration_seconds", "window_seconds"))
			if dur == nil {
				dur = topDuration
			}
			mw := MeterWindow{
				QuotaWindow: domain.QuotaWindow{
					ID:              slug(k),
					Title:           k,
					DurationSeconds: dur,
					UsedFraction:    usedFrac,
					ResetAt:         winReset,
					Allowed:         boolean(q.get("overage_permitted", "allowed")),
					LimitReached:    boolean(q.get("limit_reached")),
				},
				WindowStart: winStart,
			}
			attachPace(&mw, now)
			s.Windows = append(s.Windows, mw)

			if unlimited != nil && *unlimited && s.Credits == nil {
				s.Credits = &domain.QuotaCredits{Unlimited: unlimited}
			}
		}
	}

	for i, item := range array(o["windows"]) {
		if w := obj(item); w != nil {
			s.Windows = append(s.Windows, parseGenericWindow(w, fmt.Sprintf("window-%d", i+1), "", now))
		}
	}

	if len(s.Windows) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}
	return s, nil
}

// ParseMeta parses Meta / Llama subscription quota responses.
func ParseMeta(body []byte, now time.Time) (*MeterSnapshot, error) {
	return parseStandardMeter(ProviderMeta, body, now)
}

// ParseOpenCodeGo parses OpenCode Go subscription quota responses.
func ParseOpenCodeGo(body []byte, now time.Time) (*MeterSnapshot, error) {
	return parseStandardMeter(ProviderOpenCodeGo, body, now)
}

// ParseCommandCode parses CommandCode subscription quota responses.
func ParseCommandCode(body []byte, now time.Time) (*MeterSnapshot, error) {
	return parseStandardMeter(ProviderCommandCode, body, now)
}

func parseStandardMeter(provider ProviderID, body []byte, now time.Time) (*MeterSnapshot, error) {
	o := obj(body)
	if o == nil {
		return nil, invalidResponse()
	}
	s := newSnapshot(provider, o, now)
	s.Plan = o.str("plan", "tier", "subscription_tier")
	s.Credits = creditsFromObject(obj(o["credits"]))
	s.Metrics = parseMetricsArray(o.get("metrics", "summary"))

	for i, item := range array(o.get("windows", "rate_limits")) {
		if w := obj(item); w != nil {
			s.Windows = append(s.Windows, parseGenericWindow(w, fmt.Sprintf("window-%d", i+1), "", now))
		}
	}

	if usage := obj(o["usage"]); usage != nil && len(s.Windows) == 0 {
		mw := parseGenericWindow(usage, "usage", "Usage", now)
		if mw.UsedFraction != nil || mw.ResetAt != nil || mw.WindowStart != nil {
			s.Windows = append(s.Windows, mw)
		}
	}

	if len(s.Windows) == 0 && len(s.Metrics) == 0 && s.Credits == nil {
		return nil, invalidResponse()
	}
	return s, nil
}
