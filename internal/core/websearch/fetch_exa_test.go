package websearch

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestContentsRequestAndFixture(t *testing.T) {
	body, err := os.ReadFile("../../../testdata/websearch/exa-v2/contents-highlights.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, focus := range []string{"  why? ", "   "} {
		f := exaFetcher{roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != "POST" || r.URL.String() != exaContentsEndpoint || r.Header.Get("Authorization") != "Bearer "+conformanceCanary {
				t.Fatal("wrong contents destination/auth")
			}
			obj := requestJSON(t, r)
			ids := obj["ids"].([]any)
			if len(obj) != 2 || len(ids) != 1 || ids[0] != "https://example.org/page" {
				t.Fatal(obj)
			}
			if strings.TrimSpace(focus) == "" {
				if obj["text"].(map[string]any)["maxCharacters"] != float64(MaxFetchRunes) {
					t.Fatal(obj)
				}
			} else {
				h := obj["highlights"].(map[string]any)
				if h["query"] != "why?" || h["maxCharacters"] != float64(MaxFetchRunes) {
					t.Fatal(h)
				}
			}
			return conformanceResponse(200, string(body)), nil
		})}
		out := f.Fetch(t.Context(), []byte(conformanceCanary), FetchRequest{"https://example.org/page", focus})
		if out.Reason != ReasonCompleted || out.Content != "first\n\nsecond" || out.Title != "Example" || out.CostMicros == nil || *out.CostMicros != 1250 {
			t.Fatal(out)
		}
	}
}
func TestContentsStatusesPrivacyAndLimits(t *testing.T) {
	run := func(code int, body string) FetchOutcome {
		f := exaFetcher{roundTripFunc(func(*http.Request) (*http.Response, error) {
			resp := conformanceResponse(code, body)
			resp.Header.Set("Location", "https://other.example")
			return resp, nil
		})}
		return f.Fetch(t.Context(), []byte(conformanceCanary), FetchRequest{URL: "https://example.org"})
	}
	for tag, want := range map[string]Reason{"CRAWL_TIMEOUT": ReasonUnavailable, "CRAWL_BLOCKED": ReasonBlocked, "UNKNOWN": ReasonFailed} {
		out := run(200, `{"statuses":[{"status":"error","error":{"tag":"`+tag+`","message":"`+conformanceCanary+`"}}]}`)
		if out.Reason != want || out.Content != "" {
			t.Fatal(out)
		}
	}
	for _, private := range []string{conformanceCanary, exaContentsEndpoint, "api_key"} {
		for _, field := range []string{"title", "text", "url"} {
			row := map[string]string{"title": "ok", "text": "ok", "url": "https://example.org"}
			row[field] += private
			b, _ := json.Marshal(map[string]any{"results": []any{row}})
			out := run(200, string(b))
			if out.Reason != ReasonFailed || out.Content != "" || out.Title != "" || out.URL != "" {
				t.Fatal("private response returned")
			}
		}
	}
	if out := run(200, `{"results":[{"url":"https://example.org","text":"`+strings.Repeat("界", MaxFetchRunes+1)+`"}]}`); out.Reason != ReasonCompleted || len([]rune(out.Content)) != MaxFetchRunes {
		t.Fatal("bad text truncation")
	}
	if run(200, strings.Repeat(" ", FetchResponseLimit+1)).Reason != ReasonFailed || run(302, "").Reason != ReasonFailed {
		t.Fatal("accepted redirect or oversized response")
	}
}
