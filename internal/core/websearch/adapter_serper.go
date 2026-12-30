package websearch

import (
	"context"
	"net/http"
)

func serperDescriptor() Descriptor {
	return Descriptor{
		ID:           "serper",
		DisplayName:  "Serper",
		Capabilities: []Capability{CapSearch},
		NeedsKey:     true,
		Endpoint:     "https://google.serper.dev/search",
		Tier:         TierNative,
		LegacyV1:     true,
	}
}

func newSerperSearcher(wire http.RoundTripper) Searcher {
	return endpointAdapter{descriptor: serperDescriptor(), wire: wire, build: buildSerperRequest, decode: func(body []byte, key, endpoint string, max int) (searchPayload, bool) {
		return decodeLegacySources("serper", body, key, endpoint, max)
	}}
}

func buildSerperRequest(ctx context.Context, key string, q SearchQuery, endpoint string) *http.Request {
	header := http.Header{}
	header.Set("X-API-KEY", key)
	payload := map[string]any{"q": q.Text, "num": ClampMax(q.Max)}
	return providerRequest(ctx, endpoint, payload, nil, header)
}
