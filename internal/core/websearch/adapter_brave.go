package websearch

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

func braveDescriptor() Descriptor {
	return Descriptor{
		ID:           "brave",
		DisplayName:  "Brave Search",
		Capabilities: []Capability{CapSearch},
		NeedsKey:     true,
		Endpoint:     "https://api.search.brave.com/res/v1/web/search",
		Tier:         TierNative,
		LegacyV1:     true,
	}
}

func newBraveSearcher(wire http.RoundTripper) Searcher {
	return endpointAdapter{descriptor: braveDescriptor(), wire: wire, build: buildBraveRequest, decode: func(body []byte, key, endpoint string, max int) (searchPayload, bool) {
		return decodeLegacySources("brave", body, key, endpoint, max)
	}}
}

func buildBraveRequest(ctx context.Context, key string, q SearchQuery, endpoint string) *http.Request {
	header := http.Header{}
	header.Set("X-Subscription-Token", key)
	params := url.Values{"q": {q.Text}, "count": {strconv.Itoa(ClampMax(q.Max))}}
	return providerRequest(ctx, endpoint, nil, params, header)
}
