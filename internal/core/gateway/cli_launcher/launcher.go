package cli_launcher

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const (
	DefaultGatewayOrigin = "http://127.0.0.1:8317"
	DefaultScope         = "default"
	OwnerPIDFileName     = ".cpa-owner-pid"
)

// ToolKind identifies a supported zero-pollution CLI target.
type ToolKind string

const (
	ToolCodex    ToolKind = "codex"
	ToolClaude   ToolKind = "claude"
	ToolGemini   ToolKind = "gemini"
	ToolOpenCode ToolKind = "opencode"
	ToolRun      ToolKind = "run"
)

var (
	ErrNilSupervisor   = errors.New("cli_launcher: nil process supervisor")
	ErrUnsupportedTool = errors.New("cli_launcher: unsupported tool")
	ErrInvalidScope    = errors.New("cli_launcher: invalid gateway scope")
	ErrMissingCommand  = errors.New("cli_launcher: missing target command")
	ErrSecretInArgs    = errors.New("cli_launcher: secret/token forbidden in process argv")
)

// LaunchRequest configures one isolated child CLI session.
// VirtualKey is injected strictly via in-memory child Env (never Args/argv)
// and real user dotfiles under UserHomeDir are never modified.
type LaunchRequest struct {
	Tool           ToolKind
	Command        string
	Args           []string
	GatewayOrigin  string
	Scope          string
	VirtualKey     string
	WorkDir        string
	BaseEnv        []string
	ExtraEnv       map[string]string
	UserHomeDir    string
	SessionBaseDir string
	OwnerPID       int
	Stdin          io.Reader
	Stdout         io.Writer
	Stderr         io.Writer
	SweepOrphans   bool
}

// Session represents a running zero-pollution CLI child process and its
// isolated 0700 temporary session directory.
type Session struct {
	Tool       ToolKind
	GatewayURL string
	SessionDir string
	Spec       ports.ManagedProcessSpec
	Process    ports.ManagedProcess

	cleanupOnce sync.Once
	cleanupErr  error
}

// PID returns the child process ID.
func (s *Session) PID() int {
	if s == nil || s.Process == nil {
		return 0
	}
	return s.Process.PID()
}

// Wait waits for the child process to exit and cleans up SessionDir.
func (s *Session) Wait() error {
	if s == nil || s.Process == nil {
		return nil
	}
	err := s.Process.Wait()
	_ = s.Cleanup()
	return err
}

// Terminate gracefully terminates the child process tree (with hard kill after
// grace) and cleans up SessionDir.
func (s *Session) Terminate(grace time.Duration) error {
	if s == nil || s.Process == nil {
		return nil
	}
	err := s.Process.Terminate(grace)
	_ = s.Cleanup()
	return err
}

// KillTree forcibly kills the entire child process tree and cleans up SessionDir.
func (s *Session) KillTree() error {
	if s == nil || s.Process == nil {
		return nil
	}
	err := s.Process.KillTree()
	_ = s.Cleanup()
	return err
}

// Cleanup safely removes the isolated temporary session directory without
// following or damaging linked user read-only directories (skills/plugins).
func (s *Session) Cleanup() error {
	if s == nil || s.SessionDir == "" {
		return nil
	}
	s.cleanupOnce.Do(func() {
		s.cleanupErr = safeRemoveDir(s.SessionDir)
	})
	return s.cleanupErr
}

// Launcher manages zero-pollution CLI invocations through ports.ProcessSupervisor.
type Launcher struct {
	supervisor ports.ProcessSupervisor
}

// New constructs a Launcher backed by supervisor.
func New(supervisor ports.ProcessSupervisor) (*Launcher, error) {
	if supervisor == nil {
		return nil, ErrNilSupervisor
	}
	return &Launcher{supervisor: supervisor}, nil
}

// SweepOrphans delegates dead-PID orphan workdir cleanup to the ProcessSupervisor.
func (l *Launcher) SweepOrphans(baseDir string) (int, error) {
	if l == nil || l.supervisor == nil {
		return 0, ErrNilSupervisor
	}
	return l.supervisor.SweepOrphanWorkdirs(baseDir)
}

// BuildGatewayURL validates scope and returns "<origin>/s/<scope>/v1".
func BuildGatewayURL(origin, scope string) (string, error) {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	if origin == "" {
		origin = DefaultGatewayOrigin
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = DefaultScope
	}
	if !isValidScope(scope) {
		return "", fmt.Errorf("%w: %q", ErrInvalidScope, scope)
	}
	return origin + "/s/" + scope + "/v1", nil
}

// Launch prepares an isolated 0700 session workspace, links eligible read-only
// user skills/plugins directories without touching real user configs, injects
// gateway URL and VirtualKey strictly via in-memory Env (zero secrets in argv),
// and starts the supervised process.
func (l *Launcher) Launch(ctx context.Context, req LaunchRequest) (*Session, error) {
	if l == nil || l.supervisor == nil {
		return nil, ErrNilSupervisor
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tool := ToolKind(strings.ToLower(strings.TrimSpace(string(req.Tool))))
	if !isSupportedTool(tool) {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedTool, req.Tool)
	}

	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = DefaultScope
	}
	gatewayURL, err := BuildGatewayURL(req.GatewayOrigin, scope)
	if err != nil {
		return nil, err
	}

	command, args, err := resolveCommandAndArgs(tool, req.Command, req.Args)
	if err != nil {
		return nil, err
	}

	// Hard security guard: never permit virtual keys or tokens inside argv.
	if req.VirtualKey != "" {
		for _, a := range args {
			if strings.Contains(a, req.VirtualKey) {
				return nil, ErrSecretInArgs
			}
		}
		if strings.Contains(command, req.VirtualKey) {
			return nil, ErrSecretInArgs
		}
	}

	sessionBase := strings.TrimSpace(req.SessionBaseDir)
	if sessionBase == "" {
		sessionBase = filepath.Join(os.TempDir(), "cpa-cli-sessions")
	}
	if err := os.MkdirAll(sessionBase, 0o700); err != nil {
		return nil, fmt.Errorf("cli_launcher: mkdir session base: %w", err)
	}
	if req.SweepOrphans {
		_, _ = l.supervisor.SweepOrphanWorkdirs(sessionBase)
	}

	ownerPID := req.OwnerPID
	if ownerPID <= 0 {
		ownerPID = os.Getpid()
	}
	sessionDir, err := createIsolatedSessionDir(sessionBase, tool, ownerPID)
	if err != nil {
		return nil, err
	}

	homeDir := strings.TrimSpace(req.UserHomeDir)
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}

	envOverrides, removeKeys, err := l.prepareToolWorkspace(tool, sessionDir, homeDir, gatewayURL, scope, req.VirtualKey)
	if err != nil {
		_ = safeRemoveDir(sessionDir)
		return nil, err
	}
	for k, v := range req.ExtraEnv {
		if strings.TrimSpace(k) != "" {
			envOverrides[k] = v
		}
	}

	baseEnv := req.BaseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	mergedEnv := mergeEnv(baseEnv, envOverrides, removeKeys)

	spec := ports.ManagedProcessSpec{
		Command: command,
		Args:    append([]string(nil), args...),
		Env:     mergedEnv,
		Dir:     req.WorkDir,
		Stdin:   req.Stdin,
		Stdout:  req.Stdout,
		Stderr:  req.Stderr,
	}

	proc, err := l.supervisor.Start(ctx, spec)
	if err != nil {
		_ = safeRemoveDir(sessionDir)
		return nil, err
	}

	return &Session{
		Tool:       tool,
		GatewayURL: gatewayURL,
		SessionDir: sessionDir,
		Spec:       spec,
		Process:    proc,
	}, nil
}

func (l *Launcher) prepareToolWorkspace(
	tool ToolKind,
	sessionDir, homeDir, gatewayURL, scope, virtualKey string,
) (map[string]string, []string, error) {
	overrides := map[string]string{
		"CPA_GATEWAY_URL": gatewayURL,
		"CPA_SCOPE":       scope,
	}
	var removeKeys []string

	linkIfDirExists := func(linkPath, targetPath string) error {
		if homeDir == "" {
			return nil
		}
		fi, err := os.Stat(targetPath)
		if err != nil || !fi.IsDir() {
			return nil
		}
		return l.supervisor.CreateDirLink(linkPath, targetPath)
	}

	switch tool {
	case ToolCodex:
		codexHome := filepath.Join(sessionDir, "codex-home")
		if err := os.MkdirAll(codexHome, 0o700); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(codexHome, "skills"), filepath.Join(homeDir, ".codex", "skills")); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(codexHome, "prompts"), filepath.Join(homeDir, ".codex", "prompts")); err != nil {
			return nil, nil, err
		}
		overrides["CODEX_HOME"] = codexHome
		overrides["OPENAI_BASE_URL"] = gatewayURL
		if virtualKey != "" {
			overrides["OPENAI_API_KEY"] = virtualKey
		}

	case ToolClaude:
		claudeCfg := filepath.Join(sessionDir, "claude-config")
		if err := os.MkdirAll(claudeCfg, 0o700); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(claudeCfg, "plugins"), filepath.Join(homeDir, ".claude", "plugins")); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(claudeCfg, "skills"), filepath.Join(homeDir, ".claude", "skills")); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(claudeCfg, "commands"), filepath.Join(homeDir, ".claude", "commands")); err != nil {
			return nil, nil, err
		}
		overrides["CLAUDE_CONFIG_DIR"] = claudeCfg
		overrides["ANTHROPIC_BASE_URL"] = gatewayURL
		if virtualKey != "" {
			overrides["ANTHROPIC_AUTH_TOKEN"] = virtualKey
			removeKeys = append(removeKeys, "ANTHROPIC_API_KEY")
		}

	case ToolGemini:
		geminiHome := filepath.Join(sessionDir, "gemini-home")
		if err := os.MkdirAll(geminiHome, 0o700); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(geminiHome, "extensions"), filepath.Join(homeDir, ".gemini", "extensions")); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(geminiHome, "skills"), filepath.Join(homeDir, ".gemini", "skills")); err != nil {
			return nil, nil, err
		}
		overrides["GEMINI_CLI_HOME"] = geminiHome
		overrides["GEMINI_API_BASE_URL"] = gatewayURL
		overrides["GOOGLE_GEMINI_BASE_URL"] = gatewayURL
		if virtualKey != "" {
			overrides["GEMINI_API_KEY"] = virtualKey
		}

	case ToolOpenCode:
		xdgConfig := filepath.Join(sessionDir, "opencode-config")
		ocDir := filepath.Join(xdgConfig, "opencode")
		if err := os.MkdirAll(ocDir, 0o700); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(ocDir, "plugins"), filepath.Join(homeDir, ".config", "opencode", "plugins")); err != nil {
			return nil, nil, err
		}
		if err := linkIfDirExists(filepath.Join(ocDir, "skills"), filepath.Join(homeDir, ".config", "opencode", "skills")); err != nil {
			return nil, nil, err
		}
		overrides["XDG_CONFIG_HOME"] = xdgConfig
		overrides["OPENAI_BASE_URL"] = gatewayURL
		overrides["ANTHROPIC_BASE_URL"] = gatewayURL
		if virtualKey != "" {
			overrides["OPENAI_API_KEY"] = virtualKey
			overrides["ANTHROPIC_AUTH_TOKEN"] = virtualKey
		}

	case ToolRun:
		overrides["OPENAI_BASE_URL"] = gatewayURL
		overrides["ANTHROPIC_BASE_URL"] = gatewayURL
		overrides["GEMINI_API_BASE_URL"] = gatewayURL
		overrides["GOOGLE_GEMINI_BASE_URL"] = gatewayURL
		if virtualKey != "" {
			overrides["OPENAI_API_KEY"] = virtualKey
			overrides["ANTHROPIC_AUTH_TOKEN"] = virtualKey
			overrides["GEMINI_API_KEY"] = virtualKey
		}
	}

	return overrides, removeKeys, nil
}

func resolveCommandAndArgs(tool ToolKind, command string, args []string) (string, []string, error) {
	command = strings.TrimSpace(command)
	if tool != ToolRun {
		if command == "" {
			command = string(tool)
		}
		return command, args, nil
	}

	cleaned := append([]string(nil), args...)
	if len(cleaned) > 0 && cleaned[0] == "--" {
		cleaned = cleaned[1:]
	}
	if command != "" {
		return command, cleaned, nil
	}
	if len(cleaned) == 0 || strings.TrimSpace(cleaned[0]) == "" {
		return "", nil, ErrMissingCommand
	}
	return cleaned[0], cleaned[1:], nil
}

func createIsolatedSessionDir(baseDir string, tool ToolKind, ownerPID int) (string, error) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf("cpa-%s-%s", tool, hex.EncodeToString(rnd[:]))
	dir := filepath.Join(baseDir, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("cli_launcher: create session dir: %w", err)
	}
	marker := filepath.Join(dir, OwnerPIDFileName)
	if err := os.WriteFile(marker, []byte(strconv.Itoa(ownerPID)+"\n"), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("cli_launcher: write owner pid marker: %w", err)
	}
	return dir, nil
}

func isSupportedTool(t ToolKind) bool {
	switch t {
	case ToolCodex, ToolClaude, ToolGemini, ToolOpenCode, ToolRun:
		return true
	default:
		return false
	}
}

func isValidScope(scope string) bool {
	if scope == "" || len(scope) > 64 || scope == "." || scope == ".." || strings.Contains(scope, "..") {
		return false
	}
	for i := 0; i < len(scope); i++ {
		c := scope[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func mergeEnv(base []string, overrides map[string]string, removeKeys []string) []string {
	removeSet := make(map[string]struct{}, len(removeKeys)+len(overrides))
	for _, k := range removeKeys {
		removeSet[strings.ToUpper(k)] = struct{}{}
	}
	for k := range overrides {
		removeSet[strings.ToUpper(k)] = struct{}{}
	}

	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		keyUpper := strings.ToUpper(kv[:eq])
		if _, drop := removeSet[keyUpper]; drop {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

func safeRemoveDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return os.Remove(dir)
	}

	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(dir, e.Name())
		cfi, lerr := os.Lstat(child)
		if lerr != nil {
			if errors.Is(lerr, os.ErrNotExist) {
				continue
			}
			return lerr
		}
		if cfi.Mode()&os.ModeSymlink != 0 || !cfi.IsDir() {
			if rerr := os.Remove(child); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return rerr
			}
			continue
		}
		if rerr := safeRemoveDir(child); rerr != nil {
			return rerr
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
