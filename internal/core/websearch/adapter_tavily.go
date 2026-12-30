package websearch

import (
	"context"
	"net/http"
)

func tavilyDescriptor() Descriptor {
	return Descriptor{
		ID:           "tavily",
		DisplayName:  "Tavily",
		Capabilities: []Capability{CapSearch},
		NeedsKey:     true,
		Endpoint:     "https://api.tavily.com/search",
		Tier:         TierNative,
		LegacyV1:     true,
	}
}

func newTavilySearcher(wire http.RoundTripper) Searcher {
	return endpointAdapter{descriptor: tavilyDescriptor(), wire: wire, build: buildTavilyRequest, decode: func(body []byte, key, endpoint string, max int) (searchPayload, bool) {
		return decodeLegacySources("tavily", body, key, endpoint, max)
	}}
}

func buildTavilyRequest(ctx context.Context, key string, q SearchQuery, endpoint string) *http.Request {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+key)
	payload := map[string]any{"query": q.Text, "max_results": ClampMax(q.Max), "search_depth": "basic"}
	return providerRequest(ctx, endpoint, payload, nil, header)
}
