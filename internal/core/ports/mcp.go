package ports

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

const (
	// Clock 1: short-lived host native modal L3 confirmation handle TTL.
	NativeL3ConfirmTTL = 2 * time.Minute
	// Clock 2: built-in Studio non-modal interactive write-tool approval TTL.
	StudioInteractiveApprovalTTL = 330 * time.Second
	// Per-step MCP tool execution budget (started strictly AFTER interactive approval resolves).
	DefaultMCPToolExecTimeout = 120 * time.Second
	// Clock 3: bounded write capability lease max TTL and default call-count cap.
	MaxMCPWriteLeaseTTL          = 15 * time.Minute
	DefaultMCPWriteLeaseMaxCalls = 64

	BuiltinWebSearchServerID = "@builtin/websearch"
)

type MCPToolSafety string

const (
	SafetyReadSafe  MCPToolSafety = "read_safe"
	SafetyWriteExec MCPToolSafety = "write_exec"
)

type MCPServerKind string

const (
	MCPServerKindBuiltin        MCPServerKind = "builtin"
	MCPServerKindStdio          MCPServerKind = "stdio"
	MCPServerKindStreamableHTTP MCPServerKind = "streamable_http"
)

type MCPApprovalAction string

const (
	MCPApprovalAllowOnce MCPApprovalAction = "allow_once"
	MCPApprovalLease15m  MCPApprovalAction = "lease_15m"
	MCPApprovalDeny      MCPApprovalAction = "deny"
)

type MCPApprovalTerminalState string

const (
	MCPApprovalStatePending   MCPApprovalTerminalState = "pending"
	MCPApprovalStateAllowOnce MCPApprovalTerminalState = "approved_allow_once"
	MCPApprovalStateLease15m  MCPApprovalTerminalState = "approved_lease_15m"
	MCPApprovalStateDenied    MCPApprovalTerminalState = "denied"
	MCPApprovalStateExpired   MCPApprovalTerminalState = "expired"
	MCPApprovalStateCanceled  MCPApprovalTerminalState = "canceled"
)

var (
	ErrMCPUnauthorizedWrite = errors.New("mcp_write_tool_unauthorized")
	ErrMCPApprovalDenied    = errors.New("mcp_approval_denied")
	ErrMCPApprovalExpired   = errors.New("mcp_approval_expired")
	ErrMCPApprovalCanceled  = errors.New("mcp_approval_canceled")
	ErrMCPApprovalNotFound  = errors.New("mcp_approval_not_found")
	ErrMCPToolNotFound      = errors.New("mcp_tool_not_found")
	ErrMCPServerNotFound    = errors.New("mcp_server_not_found")
	ErrMCPInvalidConfig     = errors.New("mcp_invalid_config")
)

type MCPToolDescriptor struct {
	ServerID     string          `json:"serverId"`
	Name         string          `json:"name"`
	UpstreamName string          `json:"upstreamName,omitempty"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	Safety       MCPToolSafety   `json:"safety"`
}

// MCPServerConfig stores non-secret upstream MCP server metadata.
// Secret values are never stored here; SecretEnvMap and SecretHeaderMap map
// target variable/header names to secret reference IDs inside Vault[MCPAuth].
type MCPServerConfig struct {
	ServerID        string                   `json:"serverId"`
	Name            string                   `json:"name"`
	Kind            MCPServerKind            `json:"kind"`
	Enabled         bool                     `json:"enabled"`
	Command         string                   `json:"command,omitempty"`
	Args            []string                 `json:"args,omitempty"`
	WorkDir         string                   `json:"workDir,omitempty"`
	SecretEnvMap    map[string]string        `json:"secretEnvMap,omitempty"`
	URL             string                   `json:"url,omitempty"`
	SecretHeaderMap map[string]string        `json:"secretHeaderMap,omitempty"`
	ToolSafety      map[string]MCPToolSafety `json:"toolSafety,omitempty"`
	CreatedAt       int64                    `json:"createdAt"`
	UpdatedAt       int64                    `json:"updatedAt"`
}

type MCPConfigStore interface {
	LoadServers(ctx context.Context) ([]MCPServerConfig, error)
	SaveServers(ctx context.Context, servers []MCPServerConfig) error
}

// MCPCaller identifies the authenticated caller invoking the local /mcp Hub.
type MCPCaller struct {
	VirtualKeyID   string
	Scope          string
	IsStudio       bool
	WinGen         uint64
	ConversationID string
}

// MCPHTTPHandler handles JSON-RPC 2.0 MCP Streamable HTTP traffic mounted at /mcp.
type MCPHTTPHandler interface {
	ServeMCPHTTP(w http.ResponseWriter, r *http.Request, caller MCPCaller)
}
