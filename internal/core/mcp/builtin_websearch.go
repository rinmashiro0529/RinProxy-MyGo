package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/websearch"
)

var (
	builtinWebSearchSchema = json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1},"max":{"type":"integer","minimum":1,"maximum":10},"recency":{"type":"string","enum":["any","day","week","month","year"]}},"required":["query"],"additionalProperties":false}`)
	builtinWebFetchSchema  = json.RawMessage(`{"type":"object","properties":{"url":{"type":"string","minLength":1},"focus":{"type":"string"}},"required":["url"],"additionalProperties":false}`)
)

type WebSearchChainsFunc func(ctx context.Context) (searchChain, fetchChain []string)

// BuiltinWebSearchUpstream hosts @builtin/websearch in-process with zero subprocesses,
// wrapping websearch.Router directly and exposing web_search and web_fetch (SafetyReadSafe).
type BuiltinWebSearchUpstream struct {
	router     *websearch.Router
	chainsFunc WebSearchChainsFunc
}

func NewBuiltinWebSearchUpstream(router *websearch.Router, chainsFunc WebSearchChainsFunc) *BuiltinWebSearchUpstream {
	return &BuiltinWebSearchUpstream{
		router:     router,
		chainsFunc: chainsFunc,
	}
}

func (b *BuiltinWebSearchUpstream) ServerID() string          { return ports.BuiltinWebSearchServerID }
func (b *BuiltinWebSearchUpstream) Kind() ports.MCPServerKind { return ports.MCPServerKindBuiltin }
func (b *BuiltinWebSearchUpstream) Close() error              { return nil }

func (b *BuiltinWebSearchUpstream) Tools() []ports.MCPToolDescriptor {
	return []ports.MCPToolDescriptor{
		{
			ServerID:     ports.BuiltinWebSearchServerID,
			Name:         "web_search",
			UpstreamName: "web_search",
			Description:  "Search public web pages using configured search providers.",
			InputSchema:  builtinWebSearchSchema,
			Safety:       ports.SafetyReadSafe,
		},
		{
			ServerID:     ports.BuiltinWebSearchServerID,
			Name:         "web_fetch",
			UpstreamName: "web_fetch",
			Description:  "Fetch and extract readable content from a public web URL gated by netguard.",
			InputSchema:  builtinWebFetchSchema,
			Safety:       ports.SafetyReadSafe,
		},
	}
}

func (b *BuiltinWebSearchUpstream) RefreshTools(_ context.Context) ([]ports.MCPToolDescriptor, error) {
	return b.Tools(), nil
}

func (b *BuiltinWebSearchUpstream) resolveChains(ctx context.Context) (searchChain, fetchChain []string) {
	if b.chainsFunc != nil {
		searchChain, fetchChain = b.chainsFunc(ctx)
	}
	if len(searchChain) == 0 {
		for _, desc := range websearch.DefaultRegistry().RouteProviders() {
			if slices.Contains(desc.Capabilities, websearch.CapSearch) {
				searchChain = append(searchChain, desc.ID)
			}
		}
	}
	if len(fetchChain) == 0 {
		fetchChain = []string{"exa", "corefetch"}
	}
	return searchChain, fetchChain
}

func (b *BuiltinWebSearchUpstream) CallTool(ctx context.Context, upstreamToolName string, args json.RawMessage) (CallToolResult, error) {
	if b == nil || b.router == nil {
		return TextToolResult("websearch router unavailable", true), nil
	}
	searchChain, fetchChain := b.resolveChains(ctx)
	sess := b.router.NewSession(websearch.RequestBudget{MaxRequests: 4})

	switch upstreamToolName {
	case "web_search":
		var req struct {
			Query   string `json:"query"`
			Max     int    `json:"max,omitempty"`
			Recency string `json:"recency,omitempty"`
		}
		dec := json.NewDecoder(strings.NewReader(string(defaultJSONObject(args))))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || strings.TrimSpace(req.Query) == "" {
			return CallToolResult{}, fmt.Errorf("invalid web_search arguments")
		}
		rec := websearch.RecencyAny
		switch req.Recency {
		case "", "any":
			rec = websearch.RecencyAny
		case "day", "week", "month", "year":
			rec = websearch.Recency(req.Recency)
		default:
			return CallToolResult{}, fmt.Errorf("invalid web_search recency %q", req.Recency)
		}
		maxResults := req.Max
		if maxResults <= 0 {
			maxResults = websearch.DefaultMaxResults
		}
		res := sess.Search(ctx, websearch.SearchQuery{
			Text:    req.Query,
			Max:     maxResults,
			Recency: rec,
		}, searchChain)
		if res.Outcome.Reason != websearch.ReasonCompleted {
			return TextToolResult("web_search failed: "+string(res.Outcome.Reason), true), nil
		}
		outBytes, _ := json.Marshal(map[string]any{
			"provider": res.Outcome.Provider,
			"sources":  res.Outcome.Sources,
		})
		return TextToolResult(string(outBytes), false), nil

	case "web_fetch":
		var req struct {
			URL   string `json:"url"`
			Focus string `json:"focus,omitempty"`
		}
		dec := json.NewDecoder(strings.NewReader(string(defaultJSONObject(args))))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || strings.TrimSpace(req.URL) == "" {
			return CallToolResult{}, fmt.Errorf("invalid web_fetch arguments")
		}
		res := sess.Fetch(ctx, websearch.FetchRequest{
			URL:   strings.TrimSpace(req.URL),
			Focus: strings.TrimSpace(req.Focus),
		}, fetchChain)
		if res.Outcome.Reason != websearch.ReasonCompleted {
			return TextToolResult("web_fetch failed: "+string(res.Outcome.Reason), true), nil
		}
		outBytes, _ := json.Marshal(map[string]any{
			"provider": res.Outcome.Provider,
			"title":    res.Outcome.Title,
			"url":      res.Outcome.URL,
			"content":  res.Outcome.Content,
		})
		return TextToolResult(string(outBytes), false), nil

	default:
		return CallToolResult{}, ports.ErrMCPToolNotFound
	}
}

func defaultJSONObject(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage("{}")
	}
	return raw
}
