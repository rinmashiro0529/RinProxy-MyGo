package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const searchCanary = "wp14-synthetic+/canary"

// Embedded nil port makes accidental Put/Delete fail the test.
type testVault struct {
	ports.SecretStore
	get func(ports.Namespace, string) ([]byte, error)
}

func (v testVault) Get(n ports.Namespace, k string) ([]byte, error) { return v.get(n, k) }

func searchVault(t *testing.T, provider SearchProvider) testVault {
	t.Helper()
	return testVault{get: func(ns ports.Namespace, binding string) ([]byte, error) {
		t.Helper()
		if ns != ports.Search || binding != string(provider) {
			t.Fatal("looked up an unrelated credential")
		}
		return []byte(" " + searchCanary + "\n"), nil
	}}
}

func assertSearchPrivacy(t *testing.T, got SearchResult) {
	t.Helper()
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{string(data), fmt.Sprint(got), fmt.Sprintf("%#v", got), withSources("question", got)} {
		if containsAny(strings.ToLower(view), strings.ToLower(searchCanary), strings.ToLower(url.QueryEscape(searchCanary)), "api_key", "serpapi.com/search.json") {
			t.Fatal("search projection includes private request data")
		}
	}
}

func TestSearchProviderVectors(t *testing.T) {
	var cases []struct {
		Provider          SearchProvider
		Method, URL, Auth string
		Query             url.Values
		Body              map[string]any
		Response          json.RawMessage
	}
	if err := json.Unmarshal([]byte(fixture(t, "search-providers-v1.json")), &cases); err != nil {
		t.Fatal(err)
	}
	var seen []SearchProvider
	for _, tc := range cases {
		seen = append(seen, tc.Provider)
		t.Run(string(tc.Provider), func(t *testing.T) {
			calls := 0
			wire := trip(func(r *http.Request) (*http.Response, error) {
				calls++
				wantQuery := tc.Query
				if wantQuery == nil {
					wantQuery = make(url.Values)
				}
				if tc.Provider == SerpAPI {
					wantQuery.Set("api_key", searchCanary)
				}
				if r.Method != tc.Method || r.URL.Scheme+"://"+r.URL.Host+r.URL.EscapedPath() != tc.URL ||
					r.URL.User != nil || r.URL.Fragment != "" || !reflect.DeepEqual(r.URL.Query(), wantQuery) {
					t.Fatal("wrong method, endpoint or query")
				}
				wantHeader := http.Header{}
				wantHeader.Set("Accept", "application/json")
				wantHeader.Set("Cache-Control", "no-store")
				if tc.Auth != "" {
					value := searchCanary
					if tc.Auth == "Authorization" {
						value = "Bearer " + value
					}
					wantHeader.Set(tc.Auth, value)
				}
				if tc.Body != nil {
					wantHeader.Set("Content-Type", "application/json")
					if !reflect.DeepEqual(readWire(t, r), tc.Body) {
						t.Fatal("wrong JSON request payload")
					}
				} else if r.Body != nil {
					t.Fatal("GET has a body")
				}
				if !reflect.DeepEqual(r.Header, wantHeader) {
					t.Fatal("unexpected headers or replayed cookie")
				}
				res := response(200, string(tc.Response))
				res.Header.Set("Set-Cookie", "session=do-not-replay; Secure")
				return res, nil
			})
			for range 2 {
				got := Search(t.Context(), tc.Provider, "  a+b & 茶 ", searchVault(t, tc.Provider), wire)
				assertSearchPrivacy(t, got)
				if got.Status != SearchCompleted || !slices.Equal(got.Sources, []SearchSource{{"One", "https://one.invalid/", "Excerpt"}}) {
					t.Fatal("wrong provider response mapping")
				}
			}
			if calls != 2 {
				t.Fatal("unexpected retry or cached response")
			}
		})
	}
	if !slices.Equal(seen, []SearchProvider{Tavily, Brave, Exa, Serper, SerpAPI}) {
		t.Fatal("missing or duplicate provider vectors")
	}
}

func TestSearchValidResultLimit(t *testing.T) {
	var rows []map[string]string
	for _, link := range []string{"file:///tmp/f", "javascript:void(0)", "https://", "http://:80/x", "//example.invalid", "relative"} {
		rows = append(rows, map[string]string{"url": link, "title": "invalid"})
	}
	for i := range 7 {
		rows = append(rows, map[string]string{"url": " HTTP://result.invalid/path ", "title": fmt.Sprint(i), "summary": "fallback"})
	}
	body, _ := json.Marshal(map[string]any{"results": rows})
	got := Search(t.Context(), Exa, "q", searchVault(t, Exa), trip(func(*http.Request) (*http.Response, error) {
		return response(200, string(body)), nil
	}))
	if got.Status != SearchCompleted || len(got.Sources) != 5 {
		t.Fatal("did not keep the first five valid sources")
	}
	for i, src := range got.Sources {
		if src != (SearchSource{fmt.Sprint(i), "HTTP://result.invalid/path", "fallback"}) {
			t.Fatal("wrong source order, URL validation or Exa summary fallback")
		}
	}
}

func TestSearchUnavailableNeverSends(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider SearchProvider
		key      string
		err      error
		want     SearchStatus
	}{
		{"unknown", "https://other.invalid", "", nil, SearchNotConfigured},
		{"missing", SerpAPI, "", ports.ErrNotFound, SearchNotConfigured},
		{"whitespace", SerpAPI, "\n\t", nil, SearchNotConfigured},
		{"locked", SerpAPI, "", fmt.Errorf("%s: %w", searchCanary, ports.ErrDecryptFailed), SearchFailed},
		{"invalid", SerpAPI, "x\r\nbad", nil, SearchFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault := testVault{get: func(ports.Namespace, string) ([]byte, error) {
				if tc.name == "unknown" {
					t.Fatal("unknown provider read the vault")
				}
				return []byte(tc.key), tc.err
			}}
			got := Search(t.Context(), tc.provider, "q", vault, trip(func(*http.Request) (*http.Response, error) {
				t.Fatal("unavailable provider dispatched a request")
				return nil, nil
			}))
			assertSearchPrivacy(t, got)
			if got.Status != tc.want || len(got.Sources) != 0 || withSources("plain", got) != "plain" {
				t.Fatal("did not degrade to a plain prompt with explicit status")
			}
		})
	}
}

func TestSerpAPIFailuresAndReflectionsArePrivate(t *testing.T) {
	run := func(t *testing.T, makeResponse trip, want SearchStatus) SearchResult {
		t.Helper()
		calls := 0
		got := Search(t.Context(), SerpAPI, "q", searchVault(t, SerpAPI), trip(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls > 1 {
				t.Fatal("redirect or retry followed")
			}
			return makeResponse(r)
		}))
		assertSearchPrivacy(t, got)
		if calls != 1 || got.Status != want || (want == SearchFailed && (got.Sources != nil || withSources("plain", got) != "plain")) {
			t.Fatal("wrong status, source set or request count")
		}
		return got
	}
	t.Run("all-3xx", func(t *testing.T) {
		for status := 300; status < 400; status++ {
			run(t, func(r *http.Request) (*http.Response, error) {
				v := response(status, r.URL.String())
				v.Header.Set("Location", "https://redirect.invalid/?api_key="+searchCanary)
				return v, nil
			}, SearchFailed)
		}
	})
	for name, wire := range map[string]trip{
		"transport": func(r *http.Request) (*http.Response, error) {
			return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: errors.New(searchCanary)}
		},
		"http":   func(r *http.Request) (*http.Response, error) { return response(403, r.URL.String()), nil },
		"decode": func(r *http.Request) (*http.Response, error) { return response(200, r.URL.String()), nil },
		"response-error": func(r *http.Request) (*http.Response, error) {
			return response(200, fmt.Sprintf(`{"error":%q}`, r.URL.String())), nil
		},
		"wrong-shape": func(*http.Request) (*http.Response, error) { return response(200, `{"results":[]}`), nil },
		"read": func(r *http.Request) (*http.Response, error) {
			rd, wr := io.Pipe()
			_ = wr.CloseWithError(errors.New(r.URL.String()))
			return &http.Response{StatusCode: 200, Body: rd}, nil
		},
	} {
		t.Run(name, func(t *testing.T) { run(t, wire, SearchFailed) })
	}
	t.Run("successful-echo", func(t *testing.T) {
		got := run(t, func(r *http.Request) (*http.Response, error) {
			link := "https://result.invalid/"
			rows := []map[string]string{
				{"title": "echo", "link": r.URL.String()},
				{"title": searchCanary, "link": link},
				{"title": "key", "link": link, "snippet": url.QueryEscape(searchCanary)},
				{"title": "encoded", "link": link + "?%61pi_key=unknown"},
				{"title": "api_key", "link": link},
				{"title": "safe", "link": link, "snippet": "text"},
			}
			body, _ := json.Marshal(map[string]any{"organic_results": rows, "search_metadata": r.URL.String()})
			return response(200, string(body)), nil
		}, SearchCompleted)
		if !slices.Equal(got.Sources, []SearchSource{{"safe", "https://result.invalid/", "text"}}) {
			t.Fatal("reflected private data accepted or safe result lost")
		}
	})
	t.Run("valid-empty", func(t *testing.T) {
		got := run(t, func(*http.Request) (*http.Response, error) { return response(200, `{"organic_results":[]}`), nil }, SearchCompleted)
		if len(got.Sources) != 0 || withSources("plain", got) != "plain" {
			t.Fatal("empty success invented sources")
		}
	})
}

func TestSearchResponseBudget(t *testing.T) {
	for _, declared := range []int64{searchResponseLimit + 1, 1, -1} {
		reader := strings.NewReader(strings.Repeat(" ", searchResponseLimit+200))
		initial := reader.Len()
		got := Search(t.Context(), SerpAPI, "q", searchVault(t, SerpAPI), trip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: declared, Body: io.NopCloser(reader)}, nil
		}))
		assertSearchPrivacy(t, got)
		wantRead := searchResponseLimit + 1
		if declared > searchResponseLimit {
			wantRead = 0
		}
		if got.Status != SearchFailed || initial-reader.Len() != wantRead {
			t.Fatal("declared or cumulative body budget not enforced")
		}
	}
}

func TestSearchCancellationClosesOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rd, wr := io.Pipe()
	defer wr.Close()
	body := &stalledBody{PipeReader: rd}
	result := make(chan SearchResult, 1)
	go func() {
		result <- Search(ctx, SerpAPI, "q", searchVault(t, SerpAPI), trip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: body}, nil
		}))
	}()
	if _, err := io.WriteString(wr, `{"organic_`); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case got := <-result:
		assertSearchPrivacy(t, got)
		if got.Status != SearchFailed || got.Sources != nil || body.closes.Load() != 1 {
			t.Fatal("cancelled response returned data or did not close once")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation left a blocked body")
	}
	got := Search(ctx, SerpAPI, "q", testVault{}, trip(func(*http.Request) (*http.Response, error) {
		t.Fatal("pre-cancelled search dispatched a request")
		return nil, nil
	}))
	if got.Status != SearchFailed {
		t.Fatal("pre-cancelled search reported success")
	}
}
