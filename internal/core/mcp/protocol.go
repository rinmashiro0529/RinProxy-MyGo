package mcp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	JSONRPCVersion         = "2.0"
	DefaultProtocolVersion = "2025-03-26"

	CodeParseError            = -32700
	CodeInvalidRequest        = -32600
	CodeMethodNotFound        = -32601
	CodeInvalidParams         = -32602
	CodeInternalError         = -32603
	CodeUnauthorizedWriteTool = -32003
	CodeApprovalRejected      = -32004

	UnauthorizedWriteDoNotRetryMsg = "MCP write tool is unauthorized for this virtual sub-key (no active write capability lease). Do NOT retry; request an interactive host lease via `cpa mcp grant`."
)

type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (r Request) IsNotification() bool {
	trimmed := bytes.TrimSpace(r.ID)
	return len(trimmed) == 0
}

type ErrorObject struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *ErrorObject    `json:"error,omitempty"`
}

type InitializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type ToolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

type ServerCapabilities struct {
	Tools *ToolsCapability `json:"tools,omitempty"`
}

type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo         `json:"serverInfo"`
}

type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
}

type ToolWireSpec struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	InputSchema json.RawMessage  `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

type ToolsListResult struct {
	Tools []ToolWireSpec `json:"tools"`
}

type CallToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type CallToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

func TextToolResult(text string, isError bool) CallToolResult {
	return CallToolResult{
		Content: []ContentBlock{{Type: "text", Text: text}},
		IsError: isError,
	}
}

// CanonicalArgsHash computes a deterministic SHA-256 hex digest over JSON tool arguments
// preserving exact numeric lexemes and sorting all object keys recursively.
func CanonicalArgsHash(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		sum := sha256.Sum256([]byte("{}"))
		return hex.EncodeToString(sum[:]), nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return "", err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", errors.New("trailing_json_tokens")
	}
	if val == nil {
		val = map[string]any{}
	}
	canonical, err := json.Marshal(val)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func PreviewArgs(raw json.RawMessage, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 240
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "{}"
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "{}"
	}
	s := compact.String()
	var b strings.Builder
	count := 0
	for _, r := range s {
		if unicode.IsControl(r) {
			r = ' '
		}
		if count >= maxRunes {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

var forbiddenPlaintextSecretPrefixes = []string{
	"bearer ",
	"basic ",
	"cpa_vk_",
	"sk-",
	"pk_live_",
	"rk_live_",
	"ghp_",
	"gho_",
	"ghu_",
	"ghs_",
	"ghr_",
	"github_pat_",
	"xoxb-",
	"xoxp-",
	"aiza",
	"ya29.",
	"eyjhbgci",
}

// ContainsSecretMaterial detects common credential/token shapes so plaintext secrets
// are rejected from stdio CLI argv, URLs, and persisted JSON server configs.
func ContainsSecretMaterial(s string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	for _, marker := range forbiddenPlaintextSecretPrefixes {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func SafeIdentifier(s string, maxLen int) bool {
	if maxLen <= 0 {
		maxLen = 128
	}
	if s == "" || len(s) > maxLen || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == ':' || c == '@' || c == '/' {
			continue
		}
		return false
	}
	return !strings.Contains(s, "..")
}

func normalizeRawID(id json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return json.RawMessage("null")
	}
	return trimmed
}

func writeJSONRPCResponse(w http.ResponseWriter, statusCode int, id json.RawMessage, result any, errObj *ErrorObject) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(statusCode)
	resp := Response{
		JSONRPC: JSONRPCVersion,
		ID:      normalizeRawID(id),
		Result:  result,
		Error:   errObj,
	}
	_ = json.NewEncoder(w).Encode(resp)
}

var (
	fastRejectPrefix = []byte(`{"jsonrpc":"2.0","id":`)
	fastRejectSuffix = []byte(`,"error":{"code":-32003,"message":"` + UnauthorizedWriteDoNotRetryMsg + `"}}` + "\n")
	nullIDBytes      = []byte("null")
)

// writeFastUnauthorizedWrite writes a pre-framed JSON-RPC 2.0 unauthorized error
// directly to w without reflection marshaling on the < 50 µs fast-reject hot path.
func writeFastUnauthorizedWrite(w http.ResponseWriter, rawID json.RawMessage) {
	id := bytes.TrimSpace(rawID)
	if len(id) == 0 {
		id = nullIDBytes
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	var stackBuf [384]byte
	out := stackBuf[:0]
	out = append(out, fastRejectPrefix...)
	out = append(out, id...)
	out = append(out, fastRejectSuffix...)
	_, _ = w.Write(out)
}

func skipJSONWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanUnescapedJSONString scans a JSON string starting at '"' with no backslash escapes.
// Any escape or control character returns ok=false so callers fall back to encoding/json.
func scanUnescapedJSONString(b []byte, i int) (content []byte, next int, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return nil, 0, false
	}
	start := i + 1
	for j := start; j < len(b); j++ {
		c := b[j]
		if c == '"' {
			return b[start:j], j + 1, true
		}
		if c == '\\' || c < 0x20 {
			return nil, 0, false
		}
	}
	return nil, 0, false
}

func skipJSONValueFast(b []byte, i int, depth int) (int, bool) {
	if depth > 32 {
		return 0, false
	}
	i = skipJSONWS(b, i)
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '"':
		i++
		for i < len(b) {
			c := b[i]
			if c == '"' {
				return i + 1, true
			}
			if c < 0x20 {
				return 0, false
			}
			if c == '\\' {
				i += 2
				if i > len(b) {
					return 0, false
				}
				continue
			}
			i++
		}
		return 0, false
	case '{':
		i = skipJSONWS(b, i+1)
		if i < len(b) && b[i] == '}' {
			return i + 1, true
		}
		for {
			_, next, ok := skipJSONStringAny(b, i)
			if !ok {
				return 0, false
			}
			i = skipJSONWS(b, next)
			if i >= len(b) || b[i] != ':' {
				return 0, false
			}
			nextVal, ok := skipJSONValueFast(b, i+1, depth+1)
			if !ok {
				return 0, false
			}
			i = skipJSONWS(b, nextVal)
			if i >= len(b) {
				return 0, false
			}
			if b[i] == '}' {
				return i + 1, true
			}
			if b[i] != ',' {
				return 0, false
			}
			i = skipJSONWS(b, i+1)
		}
	case '[':
		i = skipJSONWS(b, i+1)
		if i < len(b) && b[i] == ']' {
			return i + 1, true
		}
		for {
			nextVal, ok := skipJSONValueFast(b, i, depth+1)
			if !ok {
				return 0, false
			}
			i = skipJSONWS(b, nextVal)
			if i >= len(b) {
				return 0, false
			}
			if b[i] == ']' {
				return i + 1, true
			}
			if b[i] != ',' {
				return 0, false
			}
			i = skipJSONWS(b, i+1)
		}
	case 't':
		if i+4 <= len(b) && string(b[i:i+4]) == "true" {
			return i + 4, true
		}
		return 0, false
	case 'f':
		if i+5 <= len(b) && string(b[i:i+5]) == "false" {
			return i + 5, true
		}
		return 0, false
	case 'n':
		if i+4 <= len(b) && string(b[i:i+4]) == "null" {
			return i + 4, true
		}
		return 0, false
	default:
		if b[i] == '-' || (b[i] >= '0' && b[i] <= '9') {
			j := i + 1
			for j < len(b) {
				c := b[j]
				if (c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
					j++
				} else {
					break
				}
			}
			return j, true
		}
		return 0, false
	}
}

func skipJSONStringAny(b []byte, i int) ([]byte, int, bool) {
	if i >= len(b) || b[i] != '"' {
		return nil, 0, false
	}
	end, ok := skipJSONValueFast(b, i, 0)
	if !ok {
		return nil, 0, false
	}
	return b[i+1 : end-1], end, true
}

// fastPeekToolsCall extracts ("id", params."name") from a valid unescaped JSON-RPC 2.0
// "tools/call" request with 0 heap allocations and 0 reflection passes. Any escape or
// non-standard shape returns ok=false so ServeMCPHTTP falls back to encoding/json.
func fastPeekToolsCall(raw []byte) (rawID json.RawMessage, toolName []byte, ok bool) {
	i := skipJSONWS(raw, 0)
	if i >= len(raw) || raw[i] != '{' {
		return nil, nil, false
	}
	i = skipJSONWS(raw, i+1)
	if i >= len(raw) || raw[i] == '}' {
		return nil, nil, false
	}
	var hasVer, isToolsCall bool
	for {
		key, next, keyOK := scanUnescapedJSONString(raw, i)
		if !keyOK {
			return nil, nil, false
		}
		i = skipJSONWS(raw, next)
		if i >= len(raw) || raw[i] != ':' {
			return nil, nil, false
		}
		valStart := skipJSONWS(raw, i+1)
		switch string(key) {
		case "jsonrpc":
			v, nextVal, vOK := scanUnescapedJSONString(raw, valStart)
			if !vOK || string(v) != JSONRPCVersion {
				return nil, nil, false
			}
			hasVer = true
			i = nextVal
		case "method":
			v, nextVal, vOK := scanUnescapedJSONString(raw, valStart)
			if !vOK || string(v) != "tools/call" {
				return nil, nil, false
			}
			isToolsCall = true
			i = nextVal
		case "id":
			nextVal, vOK := skipJSONValueFast(raw, valStart, 1)
			if !vOK || nextVal-valStart > 128 {
				return nil, nil, false
			}
			rawID = raw[valStart:nextVal]
			i = nextVal
		case "params":
			if valStart >= len(raw) || raw[valStart] != '{' {
				return nil, nil, false
			}
			p := skipJSONWS(raw, valStart+1)
			if p >= len(raw) || raw[p] == '}' {
				return nil, nil, false
			}
			for {
				pKey, pNext, pOK := scanUnescapedJSONString(raw, p)
				if !pOK {
					return nil, nil, false
				}
				p = skipJSONWS(raw, pNext)
				if p >= len(raw) || raw[p] != ':' {
					return nil, nil, false
				}
				pVal := skipJSONWS(raw, p+1)
				if string(pKey) == "name" {
					nameBytes, pEnd, nOK := scanUnescapedJSONString(raw, pVal)
					if !nOK || len(nameBytes) == 0 {
						return nil, nil, false
					}
					toolName = nameBytes
					p = pEnd
				} else {
					pEnd, sOK := skipJSONValueFast(raw, pVal, 2)
					if !sOK {
						return nil, nil, false
					}
					p = pEnd
				}
				p = skipJSONWS(raw, p)
				if p >= len(raw) {
					return nil, nil, false
				}
				if raw[p] == '}' {
					i = p + 1
					break
				}
				if raw[p] != ',' {
					return nil, nil, false
				}
				p = skipJSONWS(raw, p+1)
			}
		default:
			nextVal, vOK := skipJSONValueFast(raw, valStart, 1)
			if !vOK {
				return nil, nil, false
			}
			i = nextVal
		}
		i = skipJSONWS(raw, i)
		if i >= len(raw) {
			return nil, nil, false
		}
		if raw[i] == '}' {
			i = skipJSONWS(raw, i+1)
			if i != len(raw) {
				return nil, nil, false
			}
			return rawID, toolName, hasVer && isToolsCall && len(toolName) > 0
		}
		if raw[i] != ',' {
			return nil, nil, false
		}
		i = skipJSONWS(raw, i+1)
	}
}
