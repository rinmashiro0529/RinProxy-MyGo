package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

type searchPayload struct {
	sources    []Source
	costMicros *int64
}

type searchRequestBuilder func(ctx context.Context, key string, q SearchQuery, endpoint string) *http.Request
type searchResponseDecoder func(body []byte, key, endpoint string, max int) (searchPayload, bool)
type searchErrorClassifier func(status int, body []byte, retryAfter string, at time.Time) (Reason, time.Duration)

type endpointAdapter struct {
	descriptor Descriptor
	wire       http.RoundTripper
	build      searchRequestBuilder
	decode     searchResponseDecoder
	classify   searchErrorClassifier
	errorLimit int64
}

func (a endpointAdapter) Search(parent context.Context, key []byte, q SearchQuery) (out SearchOutcome) {
	started := time.Now()
	out.Provider = a.descriptor.ID
	defer func() { out.Elapsed = time.Since(started) }()

	keyText, reason := ValidateKey(key)
	if reason != ReasonCompleted {
		out.Reason = reason
		return out
	}
	q.Text = strings.TrimSpace(q.Text)
	q.Max = ClampMax(q.Max)
	if q.Text == "" || !validRecency(q.Recency) || q.Recency != RecencyAny && !a.descriptor.Supports.Recency {
		out.Reason = ReasonInvalidRequest
		return out
	}
	if parent.Err() != nil {
		out.Reason = ReasonFailed
		return out
	}
	ctx, cancel := context.WithTimeout(parent, DefaultSearchTimeout)
	defer cancel()
	req := a.build(ctx, keyText, q, a.descriptor.Endpoint)
	if req == nil {
		out.Reason = ReasonFailed
		return out
	}
	wire := a.wire
	if wire == nil {
		wire = http.DefaultTransport
	}
	// RoundTrip, not Client.Do: no redirect handling, cookie jar, or cache.
	resp, err := wire.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		out.Reason = ReasonUnavailable
		if ctx.Err() != nil {
			out.Reason = ReasonFailed
		}
		return out
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var body []byte
		if a.errorLimit > 0 {
			body, _ = ReadBoundedJSON(ctx, resp, a.errorLimit)
		} else {
			_ = resp.Body.Close()
		}
		if ctx.Err() != nil {
			out.Reason = ReasonFailed
			return out
		}
		classify := a.classify
		if classify == nil {
			classify = func(status int, _ []byte, retryAfter string, at time.Time) (Reason, time.Duration) {
				return ClassifyHTTPStatus(status, retryAfter, at)
			}
		}
		out.Reason, out.RetryAfter = classify(resp.StatusCode, body, resp.Header.Get("Retry-After"), now().UTC())
		return out
	}
	body, ok := ReadBoundedJSON(ctx, resp, ResponseLimit)
	if !ok {
		out.Reason = ReasonFailed
		return out
	}
	payload, ok := a.decode(body, keyText, a.descriptor.Endpoint, q.Max)
	if !ok || ctx.Err() != nil {
		out.Reason = ReasonFailed
		return out
	}
	out.Reason = ReasonCompleted
	out.Sources = payload.sources
	out.CostMicros = payload.costMicros
	return out
}

func providerRequest(ctx context.Context, endpoint string, payload any, params url.Values, header http.Header) *http.Request {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		method = http.MethodPost
		data, _ := json.Marshal(payload) // only strings, integers and JSON objects
		body = bytes.NewReader(data)
		header.Set("Content-Type", "application/json")
	} else {
		endpoint += "?" + params.Encode()
	}
	req, _ := http.NewRequestWithContext(ctx, method, endpoint, body) // fixed HTTPS routes
	header.Set("Accept", "application/json")
	header.Set("Cache-Control", "no-store")
	req.Header = header
	return req
}

func providerRows(provider string, body []byte) ([]json.RawMessage, bool) {
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil || root["error"] != nil {
		return nil, false
	}
	list := root["results"]
	switch provider {
	case "brave":
		var web struct {
			Results json.RawMessage `json:"results"`
		}
		if json.Unmarshal(root["web"], &web) != nil {
			return nil, false
		}
		list = web.Results
	case "serper":
		list = root["organic"]
	case "serpAPI":
		list = root["organic_results"]
	}
	list = bytes.TrimSpace(list)
	if len(list) == 0 || list[0] != '[' {
		return nil, false
	}
	var rows []json.RawMessage
	if json.Unmarshal(list, &rows) != nil {
		return nil, false
	}
	return rows, true
}

func makeSource(title, link, excerpt, published, provider, key, endpoint string) (Source, bool) {
	link = strings.TrimSpace(link)
	if strings.TrimSpace(title) == "" || !ValidatePublicURL(link) {
		return Source{}, false
	}
	for _, value := range []string{title, link, excerpt, published} {
		if ContainsPrivateData(value, key, endpoint) {
			return Source{}, false
		}
	}
	return Source{Title: title, URL: link, Excerpt: excerpt, Published: published, Provider: provider}, true
}

func decodeLegacySources(provider string, body []byte, key, endpoint string, max int) (searchPayload, bool) {
	rows, ok := providerRows(provider, body)
	if !ok {
		return searchPayload{}, false
	}
	var sources []Source
	for _, raw := range rows {
		var row struct {
			Title       string  `json:"title"`
			URL         string  `json:"url"`
			Link        string  `json:"link"`
			Content     string  `json:"content"`
			Description string  `json:"description"`
			Summary     string  `json:"summary"`
			Snippet     string  `json:"snippet"`
			Text        *string `json:"text"`
		}
		if json.Unmarshal(raw, &row) != nil {
			return searchPayload{}, false
		}
		link, excerpt := row.URL, row.Content
		switch provider {
		case "brave":
			excerpt = row.Description
		case "exa":
			excerpt = row.Summary
			if row.Text != nil {
				excerpt = *row.Text
			}
		case "serper", "serpAPI":
			link, excerpt = row.Link, row.Snippet
		}
		source, valid := makeSource(row.Title, link, excerpt, "", provider, key, endpoint)
		if valid {
			sources = append(sources, source)
			if len(sources) == max {
				break
			}
		}
	}
	return searchPayload{sources: sources}, true
}

type registryEntry struct {
	descriptor  Descriptor
	newSearcher func(http.RoundTripper) Searcher
}

type Registry struct {
	order   []string
	entries map[string]registryEntry
}

func newRegistry() *Registry {
	entries := map[string]registryEntry{
		"tavily":  {tavilyDescriptor(), newTavilySearcher},
		"brave":   {braveDescriptor(), newBraveSearcher},
		"exa":     {exaDescriptor(), newExaSearcher},
		"serper":  {serperDescriptor(), newSerperSearcher},
		"serpAPI": {serpAPIDescriptor(), newSerpAPISearcher},
	}
	return &Registry{order: []string{"tavily", "brave", "exa", "serper", "serpAPI"}, entries: entries}
}

var defaultRegistry = newRegistry()

func copyDescriptor(d Descriptor) Descriptor {
	d.Capabilities = append([]Capability(nil), d.Capabilities...)
	return d
}

func DefaultRegistry() *Registry { return defaultRegistry }

func (r *Registry) Lookup(id string) (Descriptor, bool) {
	entry, ok := r.entries[id]
	return copyDescriptor(entry.descriptor), ok
}

func (r *Registry) List() []Descriptor {
	out := make([]Descriptor, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, copyDescriptor(r.entries[id].descriptor))
	}
	return out
}

func (r *Registry) entry(id string) (registryEntry, bool) {
	entry, ok := r.entries[id]
	return entry, ok
}

func Lookup(id string) (Descriptor, bool) { return DefaultRegistry().Lookup(id) }

func List() []Descriptor { return DefaultRegistry().List() }

func IsV1Provider(id string) bool {
	descriptor, ok := Lookup(id)
	return ok && descriptor.LegacyV1
}

// SearchOnce performs exactly one provider attempt. It never retries, caches,
// or falls through to another provider, and key bytes obtained from the vault
// are zeroed before returning.
func SearchOnce(parent context.Context, id string, q SearchQuery, vault ports.SecretStore, wire http.RoundTripper) (out SearchOutcome) {
	started := time.Now()
	out.Provider = id
	defer func() {
		if out.Elapsed == 0 {
			out.Elapsed = time.Since(started)
		}
	}()
	entry, known := DefaultRegistry().entry(id)
	if !known || vault == nil {
		out.Reason = ReasonNotConfigured
		return out
	}
	if parent.Err() != nil {
		out.Reason = ReasonFailed
		return out
	}
	var keyBytes []byte
	if entry.descriptor.NeedsKey {
		raw, err := vault.Get(ports.Search, id)
		defer clear(raw)
		switch {
		case errors.Is(err, ports.ErrNotFound):
			out.Reason = ReasonNotConfigured
			return out
		case err != nil:
			out.Reason = ReasonFailed
			return out
		}
		key, reason := ValidateKey(raw)
		if reason != ReasonCompleted {
			out.Reason = reason
			return out
		}
		keyBytes = []byte(key)
		defer clear(keyBytes)
	}
	result := entry.newSearcher(wire).Search(parent, keyBytes, q)
	result.Provider = id
	return result
}
