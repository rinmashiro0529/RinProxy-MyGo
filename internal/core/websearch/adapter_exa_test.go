package websearch

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func exaFixture(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../testdata/websearch/exa-v2/search-highlights.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func requestJSON(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestExaHighlightsFixture(t *testing.T) {
	var request map[string]any
	outcome := SearchOnce(t.Context(), "exa", SearchQuery{Text: "golang release"}, configuredVault(t, "exa"), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		request = requestJSON(t, r)
		return conformanceResponse(200, exaFixture(t)), nil
	}))
	assertOutcomePrivate(t, outcome, exaDescriptor().Endpoint)
	if outcome.Reason != ReasonCompleted || len(outcome.Sources) != 2 {
		t.Fatalf("fixture did not complete: reason=%q sources=%d", outcome.Reason, len(outcome.Sources))
	}
	if request["query"] != "golang release" || request["type"] != "auto" || request["numResults"] != float64(DefaultMaxResults) {
		t.Fatal("wrong Exa v2 search envelope")
	}
	if _, deprecated := request["startPublishedDate"]; deprecated {
		t.Fatal("recency-neutral request included startPublishedDate")
	}
	contents, ok := request["contents"].(map[string]any)
	if !ok {
		t.Fatal("missing contents object")
	}
	if _, deprecated := contents["text"]; deprecated {
		t.Fatal("Exa v2 request still asks for deprecated text payload")
	}
	highlights, ok := contents["highlights"].(map[string]any)
	if !ok || highlights["maxCharacters"] != float64(MaxExcerptRunes) {
		t.Fatal("wrong highlights maxCharacters")
	}
	first, second := outcome.Sources[0], outcome.Sources[1]
	if first.Title != "Go release notes" || first.Excerpt != "first highlight\n\nsecond highlight" || first.Published != "2026-11-01T12:00:00Z" || first.Provider != "exa" {
		t.Fatal("highlights were not joined or metadata was lost")
	}
	if second.Excerpt != "text fallback" {
		t.Fatal("empty highlights did not fall back to text")
	}
	if outcome.CostMicros == nil || *outcome.CostMicros != 1234 {
		t.Fatalf("wrong cost micros: %v", outcome.CostMicros)
	}
}

func TestExaHighlightTruncationAndFallbacks(t *testing.T) {
	first := strings.Repeat("界", 700)
	second := strings.Repeat("x", 700)
	joined := first + "\n\n" + second
	want := string([]rune(joined)[:MaxExcerptRunes])
	rows := []map[string]any{
		{"title": "highlights", "url": "https://example.invalid/h", "highlights": []string{first, second}},
		{"title": "text", "url": "https://example.invalid/t", "text": "text fallback", "summary": "summary"},
		{"title": "summary", "url": "https://example.invalid/s", "summary": "summary fallback"},
	}
	body := providerBody(t, "exa", rows)
	outcome := SearchOnce(t.Context(), "exa", SearchQuery{Text: "query"}, configuredVault(t, "exa"), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return conformanceResponse(200, body), nil
	}))
	if outcome.Reason != ReasonCompleted || len(outcome.Sources) != 3 {
		t.Fatal("fallback rows were not decoded")
	}
	if outcome.Sources[0].Excerpt != want || len([]rune(outcome.Sources[0].Excerpt)) != MaxExcerptRunes {
		t.Fatal("highlights were not rune-truncated after joining")
	}
	if outcome.Sources[1].Excerpt != "text fallback" || outcome.Sources[2].Excerpt != "summary fallback" {
		t.Fatal("text/summary fallback order is wrong")
	}
}

func TestExaRecencyDates(t *testing.T) {
	oldNow := now
	defer func() { now = oldNow }()
	cases := []struct {
		name    string
		fixed   time.Time
		recency Recency
		want    string
	}{
		{"day", time.Date(2026, 3, 31, 15, 4, 5, 0, time.UTC), RecencyDay, "2026-03-30T15:04:05Z"},
		{"week", time.Date(2026, 3, 31, 15, 4, 5, 0, time.UTC), RecencyWeek, "2026-03-24T15:04:05Z"},
		{"month-clamped", time.Date(2026, 3, 31, 15, 4, 5, 0, time.UTC), RecencyMonth, "2026-02-28T15:04:05Z"},
		{"year", time.Date(2026, 3, 31, 15, 4, 5, 0, time.UTC), RecencyYear, "2025-03-31T15:04:05Z"},
		{"leap-year-clamped", time.Date(2024, 2, 29, 15, 4, 5, 0, time.UTC), RecencyYear, "2023-02-28T15:04:05Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now = func() time.Time { return tc.fixed }
			var request map[string]any
			outcome := SearchOnce(t.Context(), "exa", SearchQuery{Text: "query", Max: 99, Recency: tc.recency}, configuredVault(t, "exa"), roundTripFunc(func(r *http.Request) (*http.Response, error) {
				request = requestJSON(t, r)
				return conformanceResponse(200, `{"results":[]}`), nil
			}))
			if outcome.Reason != ReasonCompleted {
				t.Fatal("recency request did not complete")
			}
			if request["startPublishedDate"] != tc.want {
				t.Fatalf("startPublishedDate=%v want %s", request["startPublishedDate"], tc.want)
			}
			if request["numResults"] != float64(MaxResultsCap) {
				t.Fatal("numResults was not clamped")
			}
		})
	}
}

func TestExaCostDollars(t *testing.T) {
	cases := []struct {
		name    string
		cost    string
		want    int64
		present bool
	}{
		{"missing", "", 0, false},
		{"zero", `{"total":0}`, 0, true},
		{"one-micro", `{"total":0.000001}`, 1, true},
		{"half-up", `{"total":0.0012345}`, 1235, true},
		{"positive-sub-micro", `{"total":0.0000004}`, 1, true},
		{"exponent", `{"total":1e-6}`, 1, true},
		{"string", `{"total":"0.1"}`, 0, false},
		{"negative", `{"total":-0.1}`, 0, false},
		{"missing-total", `{}`, 0, false},
		{"overflow", `{"total":999999999999999999}`, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"results":[]`
			if tc.cost != "" {
				body += `,"costDollars":` + tc.cost
			}
			body += `}`
			outcome := SearchOnce(t.Context(), "exa", SearchQuery{Text: "query"}, configuredVault(t, "exa"), roundTripFunc(func(*http.Request) (*http.Response, error) {
				return conformanceResponse(200, body), nil
			}))
			if outcome.Reason != ReasonCompleted {
				t.Fatal("cost metadata invalidated otherwise valid results")
			}
			if !tc.present {
				if outcome.CostMicros != nil {
					t.Fatalf("cost should be unknown, got %d", *outcome.CostMicros)
				}
				return
			}
			if outcome.CostMicros == nil || *outcome.CostMicros != tc.want {
				t.Fatalf("cost=%v want %d", outcome.CostMicros, tc.want)
			}
		})
	}
}

func TestExaOversizedErrorBodyDoesNotExposeTag(t *testing.T) {
	padding := strings.Repeat(" ", errorResponseLimit)
	body := `{"tag":"INVALID_API_KEY","error":{"message":"` + padding + `"}}`
	outcome := SearchOnce(t.Context(), "exa", SearchQuery{Text: "query"}, configuredVault(t, "exa"), roundTripFunc(func(*http.Request) (*http.Response, error) {
		return conformanceResponse(400, body), nil
	}))
	assertOutcomePrivate(t, outcome, exaDescriptor().Endpoint)
	if outcome.Reason != ReasonInvalidRequest {
		t.Fatalf("oversized error body was parsed as a tag: reason=%q", outcome.Reason)
	}
}

func TestExaErrorTagsAndPrivacy(t *testing.T) {
	cases := []struct {
		name   string
		tag    string
		nested bool
		status int
		want   Reason
	}{
		{"invalid-api-key", "INVALID_API_KEY", true, 400, ReasonKeyRejected},
		{"no-more-credits", "NO_MORE_CREDITS", false, 400, ReasonOutOfCredits},
		{"budget-exceeded", "SEARCH_BUDGET_EXCEEDED", true, 429, ReasonOutOfCredits},
		{"prohibited-content", "PROHIBITED_CONTENT", false, 400, ReasonBlocked},
		{"content-filter", "CONTENT_FILTER_ERROR", true, 400, ReasonBlocked},
		{"overloaded", "SERVICE_OVERLOADED", false, 429, ReasonUnavailable},
		{"unknown-tag", "UNRECOGNIZED", true, 400, ReasonInvalidRequest},
		{"no-tag", "", false, 500, ReasonUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			message := "rejected key " + conformanceCanary + " at " + exaDescriptor().Endpoint + " api_key"
			var payload any
			if tc.nested {
				payload = map[string]any{"error": map[string]any{"message": message}}
				if tc.tag != "" {
					payload.(map[string]any)["error"].(map[string]any)["tag"] = tc.tag
				}
			} else {
				payload = map[string]any{"message": message}
				if tc.tag != "" {
					payload.(map[string]any)["tag"] = tc.tag
				}
			}
			body, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			outcome := SearchOnce(t.Context(), "exa", SearchQuery{Text: "query"}, configuredVault(t, "exa"), roundTripFunc(func(*http.Request) (*http.Response, error) {
				resp := conformanceResponse(tc.status, string(body))
				resp.Header.Set("Retry-After", "2")
				return resp, nil
			}))
			assertOutcomePrivate(t, outcome, exaDescriptor().Endpoint)
			if outcome.Reason != tc.want {
				t.Fatalf("tag %q: reason=%q want %q", tc.tag, outcome.Reason, tc.want)
			}
			if outcome.RetryAfter != 2*time.Second {
				t.Fatal("tag classification dropped Retry-After")
			}
			if strings.Contains(fmt.Sprint(outcome), message) {
				t.Fatal("provider error text leaked into outcome")
			}
		})
	}
}
