package websearch

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
)

// The legacy catalog describes quick search only. The routing catalog also
// advertises the independent fixed-endpoint contents reader.
func exaEntry() routeEntry {
	d := exaDescriptor()
	d.Capabilities = []Capability{CapSearch, CapFetch}
	return routeEntry{Descriptor: d, NewSearch: newExaSearcher, NewFetch: func(wire http.RoundTripper, _ netguard.Guard) Fetcher { return exaFetcher{wire} }}
}

func exaDescriptor() Descriptor {
	return Descriptor{
		ID:           "exa",
		DisplayName:  "Exa",
		Capabilities: []Capability{CapSearch},
		NeedsKey:     true,
		Endpoint:     "https://api.exa.ai/search",
		Supports:     Features{Recency: true},
		Tier:         TierNative,
		LegacyV1:     true,
	}
}

func newExaSearcher(wire http.RoundTripper) Searcher {
	return endpointAdapter{descriptor: exaDescriptor(), wire: wire, build: buildExaRequest, decode: decodeExa, classify: classifyExaError, errorLimit: errorResponseLimit}
}

func buildExaRequest(ctx context.Context, key string, q SearchQuery, endpoint string) *http.Request {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+key)
	payload := map[string]any{
		"query":      q.Text,
		"type":       "auto",
		"numResults": ClampMax(q.Max),
		"contents": map[string]any{
			"highlights": map[string]any{"maxCharacters": MaxExcerptRunes},
		},
	}
	if q.Recency != RecencyAny {
		payload["startPublishedDate"] = exaStartPublishedDate(q.Recency, now().UTC())
	}
	return providerRequest(ctx, endpoint, payload, nil, header)
}

func exaStartPublishedDate(recency Recency, current time.Time) string {
	current = current.UTC()
	var start time.Time
	switch recency {
	case RecencyDay:
		start = current.AddDate(0, 0, -1)
	case RecencyWeek:
		start = current.AddDate(0, 0, -7)
	case RecencyMonth:
		start = addMonthsClamped(current, -1)
	case RecencyYear:
		start = addMonthsClamped(current, -12)
	default:
		return ""
	}
	return start.Format(time.RFC3339)
}

func addMonthsClamped(t time.Time, months int) time.Time {
	year, month, day := t.Date()
	hour, minute, second := t.Clock()
	first := time.Date(year, month+time.Month(months), 1, hour, minute, second, t.Nanosecond(), t.Location())
	year, month, _ = first.Date()
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, t.Location()).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, month, day, hour, minute, second, t.Nanosecond(), t.Location())
}

func decodeExa(body []byte, key, endpoint string, max int) (searchPayload, bool) {
	rows, ok := providerRows("exa", body)
	if !ok {
		return searchPayload{}, false
	}
	var sources []Source
	for _, raw := range rows {
		var row struct {
			Title         string   `json:"title"`
			URL           string   `json:"url"`
			Text          *string  `json:"text"`
			Summary       string   `json:"summary"`
			Highlights    []string `json:"highlights"`
			PublishedDate string   `json:"publishedDate"`
		}
		if json.Unmarshal(raw, &row) != nil {
			return searchPayload{}, false
		}
		excerpt := ""
		if len(row.Highlights) != 0 {
			excerpt = strings.Join(row.Highlights, "\n\n")
		}
		if excerpt == "" && row.Text != nil {
			excerpt = *row.Text
		}
		if excerpt == "" {
			excerpt = row.Summary
		}
		excerpt = truncateRunes(excerpt, MaxExcerptRunes)
		source, valid := makeSource(row.Title, row.URL, excerpt, row.PublishedDate, "exa", key, endpoint)
		if valid {
			sources = append(sources, source)
			if len(sources) == max {
				break
			}
		}
	}
	return searchPayload{sources: sources, costMicros: exaCostMicros(body)}, true
}

func exaCostMicros(body []byte) *int64 {
	var root struct {
		Cost json.RawMessage `json:"costDollars"`
	}
	if json.Unmarshal(body, &root) != nil || len(root.Cost) == 0 || string(root.Cost) == "null" {
		return nil
	}
	var cost struct {
		Total json.RawMessage `json:"total"`
	}
	if json.Unmarshal(root.Cost, &cost) != nil || len(cost.Total) == 0 {
		return nil
	}
	value, ok := dollarsToMicros(cost.Total)
	if !ok {
		return nil
	}
	return value
}

// dollarsToMicros converts a JSON number exactly at micro-dollar precision,
// rounding half up. A positive sub-micro cost rounds up to one micro so zero
// remains reserved for an explicitly free response. Malformed, negative or
// unreasonably large values are unknown.
func dollarsToMicros(raw json.RawMessage) (*int64, bool) {
	literal := strings.TrimSpace(string(raw))
	if literal == "" || literal[0] != '-' && (literal[0] < '0' || literal[0] > '9') {
		return nil, false
	}
	var number json.Number
	if json.Unmarshal(raw, &number) != nil || number == "" {
		return nil, false
	}
	s := number.String()
	if len(s) > 40 {
		return nil, false
	}
	if at := strings.IndexAny(s, "eE"); at >= 0 {
		exponent, err := strconv.Atoi(s[at+1:])
		if err != nil || exponent < -18 || exponent > 18 {
			return nil, false
		}
	}
	rat, ok := new(big.Rat).SetString(s)
	if !ok || rat.Sign() < 0 {
		return nil, false
	}
	scaled := new(big.Rat).Mul(rat, big.NewRat(1_000_000, 1))
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(scaled.Num(), scaled.Denom(), remainder)
	if remainder.Sign() != 0 && new(big.Int).Lsh(remainder, 1).Cmp(scaled.Denom()) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if rat.Sign() > 0 && quotient.Sign() == 0 {
		quotient.SetInt64(1)
	}
	if !quotient.IsInt64() {
		return nil, false
	}
	value := quotient.Int64()
	return &value, true
}

func classifyExaError(status int, body []byte, retryAfter string, at time.Time) (Reason, time.Duration) {
	_, wait := ClassifyHTTPStatus(status, retryAfter, at)
	switch tag := exaErrorTag(body); {
	case tag == "INVALID_API_KEY":
		return ReasonKeyRejected, wait
	case tag == "NO_MORE_CREDITS" || strings.HasSuffix(tag, "_BUDGET_EXCEEDED"):
		return ReasonOutOfCredits, wait
	case tag == "PROHIBITED_CONTENT" || tag == "CONTENT_FILTER_ERROR":
		return ReasonBlocked, wait
	case tag == "SERVICE_OVERLOADED":
		return ReasonUnavailable, wait
	}
	return ClassifyHTTPStatus(status, retryAfter, at)
}

func exaErrorTag(body []byte) string {
	var envelope struct {
		Tag   string          `json:"tag"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return ""
	}
	if envelope.Tag != "" {
		return envelope.Tag
	}
	if len(envelope.Error) == 0 || envelope.Error[0] != '{' {
		return ""
	}
	var nested struct {
		Tag string `json:"tag"`
	}
	if json.Unmarshal(envelope.Error, &nested) != nil {
		return ""
	}
	return nested.Tag
}
