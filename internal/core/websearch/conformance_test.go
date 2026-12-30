package websearch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const conformanceCanary = "ws14-synthetic+/canary"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type conformanceVault struct {
	ports.SecretStore
	get func(ports.Namespace, string) ([]byte, error)
}

func (v conformanceVault) Get(n ports.Namespace, id string) ([]byte, error) { return v.get(n, id) }

func configuredVault(t *testing.T, provider string) conformanceVault {
	t.Helper()
	return conformanceVault{get: func(ns ports.Namespace, id string) ([]byte, error) {
		t.Helper()
		if ns != ports.Search || id != provider {
			t.Fatal("looked up an unrelated credential")
		}
		return []byte(" " + conformanceCanary + "\n"), nil
	}}
}

func conformanceResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

type countingReadCloser struct {
	io.Reader
	closeFn func() error
	reads   atomic.Int64
	closes  atomic.Int32
}

func (b *countingReadCloser) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.reads.Add(int64(n))
	return n, err
}

func (b *countingReadCloser) Close() error {
	b.closes.Add(1)
	if b.closeFn != nil {
		return b.closeFn()
	}
	return nil
}

func sourceRow(provider, title, link, excerpt string) map[string]any {
	row := map[string]any{"title": title}
	switch provider {
	case "tavily":
		row["url"] = link
		row["content"] = excerpt
	case "brave":
		row["url"] = link
		row["description"] = excerpt
	case "exa":
		row["url"] = link
		row["highlights"] = []string{excerpt}
	case "serper", "serpAPI":
		row["link"] = link
		row["snippet"] = excerpt
	}
	return row
}

func providerBody(t *testing.T, provider string, rows []map[string]any) string {
	t.Helper()
	if rows == nil {
		rows = []map[string]any{}
	}
	var body any
	switch provider {
	case "brave":
		body = map[string]any{"web": map[string]any{"results": rows}}
	case "serper":
		body = map[string]any{"organic": rows}
	case "serpAPI":
		body = map[string]any{"organic_results": rows}
	default:
		body = map[string]any{"results": rows}
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertOutcomePrivate(t *testing.T, outcome SearchOutcome, endpoint string) {
	t.Helper()
	data, err := json.Marshal(outcome)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{string(data), fmt.Sprint(outcome), fmt.Sprintf("%#v", outcome)} {
		lower := strings.ToLower(view)
		if strings.Contains(view, conformanceCanary) || strings.Contains(view, url.QueryEscape(conformanceCanary)) ||
			strings.Contains(lower, "api_key") || strings.Contains(lower, strings.ToLower(endpoint)) {
			t.Fatal("outcome includes private request data")
		}
	}
}

func TestNewTransport(t *testing.T) {
	transport := NewTransport()
	if transport == nil || !transport.ForceAttemptHTTP2 || transport.MaxIdleConnsPerHost != 8 || transport.IdleConnTimeout != 90*time.Second {
		t.Fatal("search transport does not have the required HTTP/2 and keep-alive settings")
	}
	if transport == http.DefaultTransport {
		t.Fatal("search transport aliases http.DefaultTransport")
	}
}

func TestRegistryOrderAndMetadata(t *testing.T) {
	list := List()
	if len(list) != 5 {
		t.Fatal("wrong provider count")
	}
	want := []string{"tavily", "brave", "exa", "serper", "serpAPI"}
	for i, descriptor := range list {
		if descriptor.ID != want[i] || !descriptor.LegacyV1 || !IsV1Provider(descriptor.ID) {
			t.Fatal("wrong registry order or v1 projection")
		}
		lookup, ok := Lookup(descriptor.ID)
		if !ok || lookup.ID != descriptor.ID || lookup.Endpoint == "" || !lookup.NeedsKey || len(lookup.Capabilities) != 1 || lookup.Capabilities[0] != CapSearch {
			t.Fatal("wrong provider descriptor")
		}
		data, err := json.Marshal(lookup)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), lookup.Endpoint) {
			t.Fatal("fixed endpoint leaked into descriptor JSON")
		}
	}
	if IsV1Provider("unknown") {
		t.Fatal("unknown provider reported as v1")
	}
	if list[2].ID == "exa" && !list[2].Supports.Recency {
		t.Fatal("Exa recency feature is not advertised")
	}
}

func TestConformance(t *testing.T) {
	for _, descriptor := range List() {
		descriptor := descriptor
		t.Run(descriptor.ID, func(t *testing.T) {
			run := func(body string) SearchOutcome {
				t.Helper()
				return SearchOnce(t.Context(), descriptor.ID, SearchQuery{Text: "  query  "}, configuredVault(t, descriptor.ID), roundTripFunc(func(*http.Request) (*http.Response, error) {
					return conformanceResponse(200, body), nil
				}))
			}

			t.Run("success", func(t *testing.T) {
				rows := []map[string]any{sourceRow(descriptor.ID, "One", "https://one.invalid/", "Excerpt")}
				outcome := run(providerBody(t, descriptor.ID, rows))
				assertOutcomePrivate(t, outcome, descriptor.Endpoint)
				if outcome.Reason != ReasonCompleted || outcome.Provider != descriptor.ID || len(outcome.Sources) != 1 {
					t.Fatal("successful provider response was not completed")
				}
				source := outcome.Sources[0]
				if source.Title != "One" || source.URL != "https://one.invalid/" || source.Excerpt != "Excerpt" || source.Provider != descriptor.ID {
					t.Fatal("wrong source projection")
				}
			})

			t.Run("valid-empty", func(t *testing.T) {
				outcome := run(providerBody(t, descriptor.ID, nil))
				assertOutcomePrivate(t, outcome, descriptor.Endpoint)
				if outcome.Reason != ReasonCompleted || len(outcome.Sources) != 0 {
					t.Fatal("valid empty result was treated as failure or invented sources")
				}
			})

			t.Run("invalid-url-and-key-reflections", func(t *testing.T) {
				rows := []map[string]any{
					sourceRow(descriptor.ID, "invalid", "file:///tmp/f", "text"),
					sourceRow(descriptor.ID, "invalid", "javascript:void(0)", "text"),
					sourceRow(descriptor.ID, "echo", descriptor.Endpoint+"?api_key="+url.QueryEscape(conformanceCanary), "text"),
					sourceRow(descriptor.ID, conformanceCanary, "https://result.invalid/", "text"),
					sourceRow(descriptor.ID, "escaped-key", "https://result.invalid/", url.QueryEscape(conformanceCanary)),
					sourceRow(descriptor.ID, "encoded-api-key", "https://result.invalid/?%61pi_key=unknown", "text"),
					sourceRow(descriptor.ID, "safe", "https://result.invalid/", "safe text"),
				}
				outcome := run(providerBody(t, descriptor.ID, rows))
				assertOutcomePrivate(t, outcome, descriptor.Endpoint)
				if outcome.Reason != ReasonCompleted || len(outcome.Sources) != 1 || outcome.Sources[0].Title != "safe" {
					t.Fatal("invalid URL accepted or reflected private data survived")
				}
			})

			t.Run("malformed-json", func(t *testing.T) {
				outcome := run(`{"results":`)
				assertOutcomePrivate(t, outcome, descriptor.Endpoint)
				if outcome.Reason != ReasonFailed || outcome.Sources != nil {
					t.Fatal("malformed JSON was not a private failure")
				}
			})

			t.Run("http-status", func(t *testing.T) {
				cases := []struct {
					status int
					want   Reason
				}{
					{302, ReasonFailed},
					{400, ReasonInvalidRequest},
					{401, ReasonKeyRejected},
					{402, ReasonOutOfCredits},
					{429, ReasonRateLimited},
					{500, ReasonUnavailable},
				}
				for _, tc := range cases {
					t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
						calls := 0
						outcome := SearchOnce(t.Context(), descriptor.ID, SearchQuery{Text: "query"}, configuredVault(t, descriptor.ID), roundTripFunc(func(*http.Request) (*http.Response, error) {
							calls++
							resp := conformanceResponse(tc.status, `{"message":"`+conformanceCanary+`"}`)
							if tc.status == 429 {
								resp.Header.Set("Retry-After", "2")
							}
							if tc.status == 302 {
								resp.Header.Set("Location", "https://redirect.invalid/?api_key="+conformanceCanary)
							}
							return resp, nil
						}))
						assertOutcomePrivate(t, outcome, descriptor.Endpoint)
						if calls != 1 || outcome.Reason != tc.want {
							t.Fatalf("status %d: calls=%d reason=%q want=%q", tc.status, calls, outcome.Reason, tc.want)
						}
						if tc.status == 429 && outcome.RetryAfter != 2*time.Second {
							t.Fatal("Retry-After was not converted to a duration")
						}
					})
				}
			})

			t.Run("oversized-response", func(t *testing.T) {
				for _, tc := range []struct {
					name     string
					declared int64
					wantRead int64
				}{
					{"declared", ResponseLimit + 1, 0},
					{"streaming", -1, ResponseLimit + 1},
				} {
					t.Run(tc.name, func(t *testing.T) {
						body := &countingReadCloser{Reader: strings.NewReader(strings.Repeat(" ", ResponseLimit+200))}
						outcome := SearchOnce(t.Context(), descriptor.ID, SearchQuery{Text: "query"}, configuredVault(t, descriptor.ID), roundTripFunc(func(*http.Request) (*http.Response, error) {
							return &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: tc.declared, Body: body}, nil
						}))
						assertOutcomePrivate(t, outcome, descriptor.Endpoint)
						if outcome.Reason != ReasonFailed || body.reads.Load() != tc.wantRead || body.closes.Load() != 1 {
							t.Fatalf("budget not enforced: read=%d closes=%d reason=%q", body.reads.Load(), body.closes.Load(), outcome.Reason)
						}
					})
				}
			})

			t.Run("context-cancel-closes-once", func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				reader, writer := io.Pipe()
				defer writer.Close()
				body := &countingReadCloser{Reader: reader, closeFn: reader.Close}
				result := make(chan SearchOutcome, 1)
				go func() {
					result <- SearchOnce(ctx, descriptor.ID, SearchQuery{Text: "query"}, configuredVault(t, descriptor.ID), roundTripFunc(func(*http.Request) (*http.Response, error) {
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: body}, nil
					}))
				}()
				if _, err := io.WriteString(writer, `{"partial`); err != nil {
					t.Fatal(err)
				}
				cancel()
				select {
				case outcome := <-result:
					assertOutcomePrivate(t, outcome, descriptor.Endpoint)
					if outcome.Reason != ReasonFailed || outcome.Sources != nil || body.closes.Load() != 1 {
						t.Fatalf("cancelled response returned data or closed %d times", body.closes.Load())
					}
				case <-time.After(2 * time.Second):
					t.Fatal("cancellation left a blocked body")
				}
			})

			t.Run("key-bytes-zeroed", func(t *testing.T) {
				raw := []byte(" " + conformanceCanary + "\n")
				vault := conformanceVault{get: func(ns ports.Namespace, id string) ([]byte, error) {
					if ns != ports.Search || id != descriptor.ID {
						t.Fatal("looked up an unrelated credential")
					}
					return raw, nil
				}}
				outcome := SearchOnce(t.Context(), descriptor.ID, SearchQuery{Text: "query"}, vault, roundTripFunc(func(*http.Request) (*http.Response, error) {
					return conformanceResponse(200, providerBody(t, descriptor.ID, nil)), nil
				}))
				if outcome.Reason != ReasonCompleted {
					t.Fatal("key-zeroing probe did not complete")
				}
				for _, b := range raw {
					if b != 0 {
						t.Fatal("vault key bytes were not zeroed")
					}
				}
			})

			t.Run("missing-key-never-sends", func(t *testing.T) {
				vault := conformanceVault{get: func(ns ports.Namespace, id string) ([]byte, error) {
					if ns != ports.Search || id != descriptor.ID {
						t.Fatal("looked up an unrelated credential")
					}
					return nil, ports.ErrNotFound
				}}
				outcome := SearchOnce(t.Context(), descriptor.ID, SearchQuery{Text: "query"}, vault, roundTripFunc(func(*http.Request) (*http.Response, error) {
					t.Fatal("missing key dispatched a request")
					return nil, nil
				}))
				assertOutcomePrivate(t, outcome, descriptor.Endpoint)
				if outcome.Reason != ReasonNotConfigured {
					t.Fatal("missing key did not produce notConfigured")
				}
			})
		})
	}
}
