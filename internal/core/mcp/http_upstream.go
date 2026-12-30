package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/ports"
)

const (
	maxHTTPMCPResponseBytes = 16 << 20
	mcpSessionHeader        = "Mcp-Session-Id"
)

var errHTTPRedirectForbidden = errors.New("mcp streamable http redirects are forbidden")

// HTTPUpstream hosts an external Streamable HTTP MCP server strictly gated by
// netguard.Guard (both pre-flight URL validation and DialContext IP re-verification,
// zero proxy bypass, zero redirects) to prevent SSRF and DNS Rebinding.
type HTTPUpstream struct {
	cfg       ports.MCPServerConfig
	targetURL *url.URL
	guard     *netguard.Guard
	vault     ports.SecretStore
	client    *http.Client

	reqSeq    atomic.Uint64
	initMu    sync.Mutex
	inited    bool
	sessionMu sync.RWMutex
	sessionID string

	toolsMu sync.RWMutex
	tools   []ports.MCPToolDescriptor
}

func NewHTTPUpstream(cfg ports.MCPServerConfig, guard *netguard.Guard, vault ports.SecretStore) (*HTTPUpstream, error) {
	if err := ValidateServerConfig(cfg); err != nil || cfg.Kind != ports.MCPServerKindStreamableHTTP {
		return nil, ports.ErrMCPInvalidConfig
	}
	parsed, err := url.Parse(strings.TrimSpace(cfg.URL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.Hostname() == "" {
		return nil, ports.ErrMCPInvalidConfig
	}
	if guard == nil {
		guard = netguard.NewGuard()
	}

	u := &HTTPUpstream{
		cfg:       cloneServerConfig(cfg),
		targetURL: parsed,
		guard:     guard,
		vault:     vault,
	}
	transport := &http.Transport{
		Proxy: nil, // Never bypass netguard via ambient HTTP_PROXY.
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return u.guard.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	u.client = &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errHTTPRedirectForbidden
		},
	}
	return u, nil
}

func (u *HTTPUpstream) ServerID() string          { return u.cfg.ServerID }
func (u *HTTPUpstream) Kind() ports.MCPServerKind { return ports.MCPServerKindStreamableHTTP }

func (u *HTTPUpstream) Tools() []ports.MCPToolDescriptor {
	u.toolsMu.RLock()
	defer u.toolsMu.RUnlock()
	return cloneToolDescriptors(u.tools)
}

func (u *HTTPUpstream) Close() error {
	if u.client != nil {
		if tr, ok := u.client.Transport.(*http.Transport); ok && tr != nil {
			tr.CloseIdleConnections()
		}
	}
	return nil
}

func (u *HTTPUpstream) ensureInitialized(ctx context.Context) error {
	u.initMu.Lock()
	defer u.initMu.Unlock()
	if u.inited {
		return nil
	}
	initParams, _ := json.Marshal(map[string]any{
		"protocolVersion": DefaultProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "cpa-mcp-hub",
			"version": "1.0.0",
		},
	})
	if _, err := u.roundTrip(ctx, "initialize", initParams, false); err != nil {
		return err
	}
	_, _ = u.roundTrip(ctx, "notifications/initialized", nil, true)
	u.inited = true
	return nil
}

func (u *HTTPUpstream) applySecretHeaders(req *http.Request) error {
	if len(u.cfg.SecretHeaderMap) == 0 {
		return nil
	}
	if u.vault == nil {
		return ports.ErrStorageUnavailable
	}
	keys := make([]string, 0, len(u.cfg.SecretHeaderMap))
	for k := range u.cfg.SecretHeaderMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, hdrName := range keys {
		ref := strings.TrimSpace(u.cfg.SecretHeaderMap[hdrName])
		if !validHTTPHeaderName(hdrName) || ref == "" {
			return ports.ErrMCPInvalidConfig
		}
		raw, err := u.vault.Get(ports.MCPAuth, ref)
		if err != nil {
			return err
		}
		secretVal := strings.TrimSpace(string(raw))
		clear(raw)
		if secretVal == "" {
			return ports.ErrNotFound
		}
		if strings.EqualFold(hdrName, "Authorization") && !strings.Contains(secretVal, " ") {
			req.Header.Set("Authorization", "Bearer "+secretVal)
		} else {
			req.Header.Set(hdrName, secretVal)
		}
	}
	return nil
}

func (u *HTTPUpstream) roundTrip(ctx context.Context, method string, params json.RawMessage, notification bool) (Response, error) {
	if err := u.guard.Validate(ctx, u.targetURL, false); err != nil {
		return Response{}, err
	}

	var rpcReq Request
	rpcReq.JSONRPC = JSONRPCVersion
	rpcReq.Method = method
	rpcReq.Params = params
	var expectedID string
	if !notification {
		expectedID = strconv.FormatUint(u.reqSeq.Add(1), 10)
		rpcReq.ID = json.RawMessage(expectedID)
	}

	payload, err := json.Marshal(rpcReq)
	if err != nil {
		return Response{}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u.targetURL.String(), bytes.NewReader(payload))
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")

	u.sessionMu.RLock()
	sid := u.sessionID
	u.sessionMu.RUnlock()
	if sid != "" {
		httpReq.Header.Set(mcpSessionHeader, sid)
	}
	if err := u.applySecretHeaders(httpReq); err != nil {
		return Response{}, err
	}

	httpResp, err := u.client.Do(httpReq)
	if err != nil {
		return Response{}, err
	}
	defer httpResp.Body.Close()

	if newSID := strings.TrimSpace(httpResp.Header.Get(mcpSessionHeader)); newSID != "" {
		u.sessionMu.Lock()
		u.sessionID = newSID
		u.sessionMu.Unlock()
	}

	if notification {
		_, _ = io.Copy(io.Discard, io.LimitReader(httpResp.Body, 4096))
		if httpResp.StatusCode >= 200 && httpResp.StatusCode < 300 {
			return Response{}, nil
		}
		return Response{}, fmt.Errorf("mcp http notification status %d", httpResp.StatusCode)
	}

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(httpResp.Body, 4096))
		return Response{}, fmt.Errorf("mcp http upstream returned status %d", httpResp.StatusCode)
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		return parseSSEResponse(httpResp.Body, expectedID)
	}

	rawBody, err := io.ReadAll(io.LimitReader(httpResp.Body, maxHTTPMCPResponseBytes+1))
	if err != nil {
		return Response{}, err
	}
	if len(rawBody) > maxHTTPMCPResponseBytes {
		return Response{}, errors.New("mcp http response exceeded 16 MiB cap")
	}
	var resp Response
	if err := json.Unmarshal(rawBody, &resp); err != nil {
		return Response{}, err
	}
	if resp.Error != nil {
		return resp, fmt.Errorf("mcp http error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	return resp, nil
}

func parseSSEResponse(body io.Reader, expectedID string) (Response, error) {
	scanner := bufio.NewScanner(io.LimitReader(body, maxHTTPMCPResponseBytes))
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 2<<20)

	var dataLines []string
	tryDecode := func(raw string) (Response, bool) {
		var resp Response
		if json.Unmarshal([]byte(raw), &resp) != nil {
			return Response{}, false
		}
		if expectedID == "" || canonicalIDKey(resp.ID) == expectedID {
			return resp, true
		}
		return Response{}, false
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if len(dataLines) > 0 {
				joined := strings.Join(dataLines, "\n")
				dataLines = dataLines[:0]
				if resp, ok := tryDecode(joined); ok {
					if resp.Error != nil {
						return resp, fmt.Errorf("mcp http sse error %d: %s", resp.Error.Code, resp.Error.Message)
					}
					return resp, nil
				}
			}
			continue
		}
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(after))
		}
	}
	if len(dataLines) > 0 {
		if resp, ok := tryDecode(strings.Join(dataLines, "\n")); ok {
			if resp.Error != nil {
				return resp, fmt.Errorf("mcp http sse error %d: %s", resp.Error.Code, resp.Error.Message)
			}
			return resp, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return Response{}, err
	}
	return Response{}, errors.New("mcp http sse stream ended without matching response")
}

func (u *HTTPUpstream) RefreshTools(ctx context.Context) ([]ports.MCPToolDescriptor, error) {
	if err := u.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	resp, err := u.roundTrip(ctx, "tools/list", json.RawMessage(`{}`), false)
	if err != nil {
		return nil, err
	}
	rawRes, err := json.Marshal(resp.Result)
	if err != nil {
		return nil, err
	}
	var listRes ToolsListResult
	if err := json.Unmarshal(rawRes, &listRes); err != nil {
		return nil, err
	}
	mapped := mapDiscoveredTools(u.cfg, listRes.Tools)
	u.toolsMu.Lock()
	u.tools = cloneToolDescriptors(mapped)
	u.toolsMu.Unlock()
	return mapped, nil
}

func (u *HTTPUpstream) CallTool(ctx context.Context, upstreamToolName string, args json.RawMessage) (CallToolResult, error) {
	if err := u.ensureInitialized(ctx); err != nil {
		return CallToolResult{}, err
	}
	paramsBytes, err := json.Marshal(CallToolParams{
		Name:      upstreamToolName,
		Arguments: defaultJSONObject(args),
	})
	if err != nil {
		return CallToolResult{}, err
	}
	resp, err := u.roundTrip(ctx, "tools/call", paramsBytes, false)
	if err != nil {
		return CallToolResult{}, err
	}
	return decodeCallToolResult(resp.Result)
}
