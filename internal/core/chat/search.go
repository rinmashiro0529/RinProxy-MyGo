package chat

import (
	"context"
	"net/http"

	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/websearch"
)

type SearchProvider string

const (
	Tavily  SearchProvider = "tavily"
	Brave   SearchProvider = "brave"
	Exa     SearchProvider = "exa"
	Serper  SearchProvider = "serper"
	SerpAPI SearchProvider = "serpAPI"
)

type SearchStatus string

const (
	SearchCompleted     SearchStatus = "searchCompleted"
	SearchNotConfigured SearchStatus = "searchNotConfigured"
	SearchFailed        SearchStatus = "searchFailed"
	searchResponseLimit              = websearch.ResponseLimit
)

type SearchSource struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type SearchResult struct {
	Status  SearchStatus   `json:"status"`
	Sources []SearchSource `json:"sources,omitempty"`
}

// Search is a single trusted Core hop. No transport error, HTTP object, key or
// provider diagnostics cross this boundary. The zero SearchResult means disabled.
func Search(parent context.Context, provider SearchProvider, query string, vault ports.SecretStore, wire http.RoundTripper) SearchResult {
	outcome := websearch.SearchOnce(parent, string(provider), websearch.SearchQuery{Text: query, Max: websearch.DefaultMaxResults}, vault, wire)
	switch outcome.Reason {
	case websearch.ReasonCompleted:
		result := SearchResult{Status: SearchCompleted}
		for _, source := range outcome.Sources {
			result.Sources = append(result.Sources, SearchSource{Title: source.Title, URL: source.URL, Snippet: source.Excerpt})
		}
		return result
	case websearch.ReasonNotConfigured:
		return SearchResult{Status: SearchNotConfigured}
	default:
		return SearchResult{Status: SearchFailed}
	}
}
