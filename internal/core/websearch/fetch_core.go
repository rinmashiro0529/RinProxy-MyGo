package websearch

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
	"golang.org/x/net/html"
)

func coreFetchEntry() routeEntry {
	return routeEntry{Descriptor: Descriptor{ID: "corefetch", DisplayName: "Core Fetch", Tier: TierNative, Capabilities: []Capability{CapFetch}}, NewFetch: func(_ http.RoundTripper, guard netguard.Guard) Fetcher { return coreFetcher{guard} }}
}

type coreFetcher struct{ guard netguard.Guard }

func (f coreFetcher) Fetch(parent context.Context, _ []byte, request FetchRequest) (out FetchOutcome) {
	started := time.Now()
	defer func() { out.Elapsed = time.Since(started) }()
	out.Provider = "corefetch"
	ctx, cancel := context.WithTimeout(parent, RouterFetchTimeout)
	defer cancel()
	out.Reason = ReasonInvalidRequest
	if !ValidatePublicURL(request.URL) {
		return
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, request.URL, nil)
	if e != nil {
		return
	}
	out.Reason = ReasonFailed
	if ctx.Err() != nil {
		return
	}
	if f.guard.Validate(ctx, req.URL, false) != nil {
		out.Reason = ReasonBlocked
		return
	}
	// Deliberately not a provider transport: no keys, cookies, proxies, or
	// pooled connections to an address that a later DNS lookup might prohibit.
	tr := &http.Transport{DialContext: f.guard.DialContext, DisableKeepAlives: true, MaxResponseHeaderBytes: 65536, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		r.Header = make(http.Header)
		if len(via) > 5 || r.Method != http.MethodGet {
			return netguard.ErrDenied
		}
		return f.guard.Validate(ctx, r.URL, false)
	}}
	resp, e := client.Do(req)
	if e != nil {
		if ctx.Err() == nil {
			if errors.Is(e, netguard.ErrDenied) {
				out.Reason = ReasonBlocked
			} else {
				out.Reason = ReasonUnavailable
			}
		}
		return
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 451 {
			out.Reason = ReasonBlocked
		} else {
			out.Reason, out.RetryAfter = ClassifyHTTPStatus(resp.StatusCode, resp.Header.Get("Retry-After"), now())
		}
		return
	}
	mt, _, e := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if e != nil || mt != "text/plain" && mt != "text/html" && mt != "application/xhtml+xml" {
		resp.Body.Close()
		out.Reason = ReasonBlocked
		return
	}
	body, ok := ReadBoundedJSON(ctx, resp, FetchResponseLimit)
	if !ok {
		return
	}
	var title, content string
	if mt == "text/plain" {
		content = strings.TrimSpace(strings.ToValidUTF8(string(body), "�"))
	} else {
		title, content = extractPage(body)
	}
	if content == "" || ctx.Err() != nil {
		return
	}
	out.Reason = ReasonCompleted
	out.Title = truncateRunes(title, MaxExcerptRunes)
	out.Content = truncateRunes(content, MaxFetchRunes)
	out.URL = resp.Request.URL.String()
	return
}

func extractPage(body []byte) (string, string) {
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", ""
	}
	var title, text strings.Builder
	var visit func(*html.Node, *strings.Builder)
	visit = func(n *html.Node, dest *strings.Builder) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "svg", "template":
				return
			case "title":
				dest = &title
			case "body":
				dest = &text
			}
		}
		if n.Type == html.TextNode && dest != nil {
			if value := strings.Join(strings.Fields(n.Data), " "); value != "" {
				if dest.Len() > 0 {
					dest.WriteByte(' ')
				}
				dest.WriteString(value)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child, dest)
		}
	}
	visit(root, nil)
	return title.String(), text.String()
}
