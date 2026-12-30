package websearch

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const exaContentsEndpoint = "https://api.exa.ai/contents"

type exaFetcher struct{ wire http.RoundTripper }

func (f exaFetcher) Fetch(parent context.Context, raw []byte, req FetchRequest) (out FetchOutcome) {
	started := time.Now()
	defer func() { out.Elapsed = time.Since(started) }()
	out.Provider = "exa"
	key, reason := ValidateKey(raw)
	if reason != ReasonCompleted {
		out.Reason = reason
		return
	}
	out.Reason = ReasonInvalidRequest
	if !ValidatePublicURL(req.URL) || ContainsPrivateData(req.URL, key, exaContentsEndpoint) || ContainsPrivateData(req.Focus, key, exaContentsEndpoint) {
		return
	}
	ctx, cancel := context.WithTimeout(parent, RouterFetchTimeout)
	defer cancel()
	out.Reason = ReasonFailed
	if ctx.Err() != nil {
		return
	}
	payload := map[string]any{"ids": []string{req.URL}}
	if focus := strings.TrimSpace(req.Focus); focus != "" {
		payload["highlights"] = map[string]any{"query": focus, "maxCharacters": MaxFetchRunes}
	} else {
		payload["text"] = map[string]int{"maxCharacters": MaxFetchRunes}
	}
	r := providerRequest(ctx, exaContentsEndpoint, payload, nil, http.Header{"Authorization": {"Bearer " + key}})
	wire := f.wire
	if wire == nil {
		wire = http.DefaultTransport
	}
	resp, e := wire.RoundTrip(r)
	if e != nil || resp == nil || resp.Body == nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if ctx.Err() == nil {
			out.Reason = ReasonUnavailable
		}
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, ok := ReadBoundedJSON(ctx, resp, errorResponseLimit)
		if ctx.Err() != nil {
			return
		}
		if !ok {
			return
		}
		out.Reason, out.RetryAfter = classifyExaError(resp.StatusCode, body, resp.Header.Get("Retry-After"), now())
		return
	}
	body, ok := ReadBoundedJSON(ctx, resp, FetchResponseLimit)
	if !ok {
		return
	}
	var data struct {
		Error   json.RawMessage `json:"error"`
		Results []struct {
			Title, URL, Text string
			Highlights       []string
		} `json:"results"`
		Statuses []struct {
			Status string
			Error  struct{ Tag string }
		} `json:"statuses"`
	}
	if json.Unmarshal(body, &data) != nil || data.Error != nil || len(data.Statuses) > 1 {
		return
	}
	out.CostMicros = exaCostMicros(body)
	if len(data.Statuses) == 1 {
		switch strings.ToLower(data.Statuses[0].Status) {
		case "error":
			out.Reason = contentsError(data.Statuses[0].Error.Tag)
			return
		case "success":
		default:
			return
		}
	}
	if len(data.Results) == 0 {
		return
	}
	row := data.Results[0]
	content := strings.TrimSpace(strings.Join(row.Highlights, "\n\n"))
	if content == "" {
		content = strings.TrimSpace(row.Text)
	}
	if content == "" || !ValidatePublicURL(row.URL) {
		return
	}
	for _, field := range []string{row.Title, row.URL, content} {
		if ContainsPrivateData(field, key, exaContentsEndpoint) || ContainsPrivateData(field, key, exaDescriptor().Endpoint) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	out.Reason = ReasonCompleted
	out.Title = truncateRunes(row.Title, MaxExcerptRunes)
	out.URL = row.URL
	out.Content = truncateRunes(content, MaxFetchRunes)
	return
}

func contentsError(tag string) Reason {
	switch strings.ToUpper(tag) {
	case "CRAWL_BLOCKED", "CRAWL_ROBOTS_DENIED", "CRAWL_FORBIDDEN", "PROHIBITED_CONTENT", "CONTENT_FILTER_ERROR", "SOURCE_BLOCKED":
		return ReasonBlocked
	case "CRAWL_TIMEOUT", "CRAWL_LIVECRAWL_TIMEOUT", "CRAWL_UNAVAILABLE", "SOURCE_UNAVAILABLE", "SERVICE_OVERLOADED":
		return ReasonUnavailable
	default:
		return ReasonFailed
	}
}
