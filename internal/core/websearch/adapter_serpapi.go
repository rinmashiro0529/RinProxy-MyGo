package websearch

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

func serpAPIDescriptor() Descriptor {
	return Descriptor{
		ID:           "serpAPI",
		DisplayName:  "SerpApi",
		Capabilities: []Capability{CapSearch},
		NeedsKey:     true,
		Endpoint:     "https://serpapi.com/search.json",
		Tier:         TierNative,
		LegacyV1:     true,
	}
}

func newSerpAPISearcher(wire http.RoundTripper) Searcher {
	return endpointAdapter{descriptor: serpAPIDescriptor(), wire: wire, build: buildSerpAPIRequest, decode: func(body []byte, key, endpoint string, max int) (searchPayload, bool) {
		return decodeLegacySources("serpAPI", body, key, endpoint, max)
	}}
}

func buildSerpAPIRequest(ctx context.Context, key string, q SearchQuery, endpoint string) *http.Request {
	params := url.Values{"engine": {"google"}, "q": {q.Text}, "num": {strconv.Itoa(ClampMax(q.Max))}, "api_key": {key}}
	return providerRequest(ctx, endpoint, nil, params, http.Header{})
}
