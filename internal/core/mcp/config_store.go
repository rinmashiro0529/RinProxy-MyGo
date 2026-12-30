package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/ports"
)

const maxMCPServersFileBytes = 256 << 10

func cloneServerConfig(cfg ports.MCPServerConfig) ports.MCPServerConfig {
	out := cfg
	out.Args = slices.Clone(cfg.Args)
	if cfg.SecretEnvMap != nil {
		out.SecretEnvMap = maps.Clone(cfg.SecretEnvMap)
	}
	if cfg.SecretHeaderMap != nil {
		out.SecretHeaderMap = maps.Clone(cfg.SecretHeaderMap)
	}
	if cfg.ToolSafety != nil {
		out.ToolSafety = maps.Clone(cfg.ToolSafety)
	}
	return out
}

// ValidateServerConfig enforces strict non-secret metadata rules before saving or launching.
func ValidateServerConfig(cfg ports.MCPServerConfig) error {
	id := strings.TrimSpace(cfg.ServerID)
	if id == "" || id == ports.BuiltinWebSearchServerID || !SafeIdentifier(id, 128) || strings.Contains(id, "/") {
		return ports.ErrMCPInvalidConfig
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" || len(name) > 128 || ContainsSecretMaterial(name) {
		return ports.ErrMCPInvalidConfig
	}
	switch cfg.Kind {
	case ports.MCPServerKindStdio:
		cmd := strings.TrimSpace(cfg.Command)
		if cmd == "" || len(cmd) > 512 || ContainsSecretMaterial(cmd) || strings.TrimSpace(cfg.URL) != "" {
			return ports.ErrMCPInvalidConfig
		}
		if len(cfg.Args) > 64 {
			return ports.ErrMCPInvalidConfig
		}
		for _, arg := range cfg.Args {
			if len(arg) > 1024 || ContainsSecretMaterial(arg) {
				return ports.ErrMCPInvalidConfig
			}
		}
		for envKey, secretRef := range cfg.SecretEnvMap {
			if !validEnvVarName(envKey) || !SafeIdentifier(secretRef, 128) || ContainsSecretMaterial(secretRef) {
				return ports.ErrMCPInvalidConfig
			}
		}
	case ports.MCPServerKindStreamableHTTP:
		if strings.TrimSpace(cfg.Command) != "" || len(cfg.Args) > 0 {
			return ports.ErrMCPInvalidConfig
		}
		rawURL := strings.TrimSpace(cfg.URL)
		if rawURL == "" || len(rawURL) > 1024 || ContainsSecretMaterial(rawURL) {
			return ports.ErrMCPInvalidConfig
		}
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Hostname() == "" {
			return ports.ErrMCPInvalidConfig
		}
		for hdrName, secretRef := range cfg.SecretHeaderMap {
			if !validHTTPHeaderName(hdrName) || !SafeIdentifier(secretRef, 128) || ContainsSecretMaterial(secretRef) {
				return ports.ErrMCPInvalidConfig
			}
		}
	default:
		return ports.ErrMCPInvalidConfig
	}
	for toolName, safety := range cfg.ToolSafety {
		if !SafeIdentifier(toolName, 128) {
			return ports.ErrMCPInvalidConfig
		}
		if safety != ports.SafetyReadSafe && safety != ports.SafetyWriteExec {
			return ports.ErrMCPInvalidConfig
		}
	}
	return nil
}

func validEnvVarName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 && c >= '0' && c <= '9' {
			return false
		}
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

func validHTTPHeaderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// MemoryConfigStore stores non-secret MCP server configurations in memory for unit tests.
type MemoryConfigStore struct {
	mu      sync.RWMutex
	servers []ports.MCPServerConfig
}

func NewMemoryConfigStore(initial ...ports.MCPServerConfig) *MemoryConfigStore {
	cloned := make([]ports.MCPServerConfig, 0, len(initial))
	for _, s := range initial {
		cloned = append(cloned, cloneServerConfig(s))
	}
	return &MemoryConfigStore{servers: cloned}
}

func (m *MemoryConfigStore) LoadServers(ctx context.Context) ([]ports.MCPServerConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ports.MCPServerConfig, len(m.servers))
	for i, s := range m.servers {
		out[i] = cloneServerConfig(s)
	}
	return out, nil
}

func (m *MemoryConfigStore) SaveServers(ctx context.Context, servers []ports.MCPServerConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cloned := make([]ports.MCPServerConfig, 0, len(servers))
	for _, s := range servers {
		if err := ValidateServerConfig(s); err != nil {
			return err
		}
		cloned = append(cloned, cloneServerConfig(s))
	}
	m.mu.Lock()
	m.servers = cloned
	m.mu.Unlock()
	return nil
}

type fileConfigPayload struct {
	Version int                     `json:"version"`
	Servers []ports.MCPServerConfig `json:"servers"`
}

// FileConfigStore persists non-secret MCP server metadata atomically with 0600 permissions.
type FileConfigStore struct {
	mu   sync.Mutex
	path string
}

func NewFileConfigStore(path string) *FileConfigStore {
	return &FileConfigStore{path: path}
}

func (s *FileConfigStore) LoadServers(ctx context.Context) ([]ports.MCPServerConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(s.path) == "" {
		return nil, nil
	}
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxMCPServersFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMCPServersFileBytes {
		return nil, ports.ErrMCPInvalidConfig
	}
	var payload fileConfigPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	out := make([]ports.MCPServerConfig, 0, len(payload.Servers))
	for _, srv := range payload.Servers {
		if err := ValidateServerConfig(srv); err != nil {
			return nil, err
		}
		out = append(out, cloneServerConfig(srv))
	}
	return out, nil
}

func (s *FileConfigStore) SaveServers(ctx context.Context, servers []ports.MCPServerConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(s.path) == "" {
		return ports.ErrStorageUnavailable
	}
	cleanList := make([]ports.MCPServerConfig, 0, len(servers))
	for _, srv := range servers {
		if err := ValidateServerConfig(srv); err != nil {
			return err
		}
		cleanList = append(cleanList, cloneServerConfig(srv))
	}
	data, err := json.MarshalIndent(fileConfigPayload{
		Version: 1,
		Servers: cleanList,
	}, "", "  ")
	if err != nil || len(data) > maxMCPServersFileBytes {
		return ports.ErrMCPInvalidConfig
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcp-servers-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}
