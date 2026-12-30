package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/ports"
)

const (
	maxStdioMessageBytes = 16 << 20
	stdioInitTimeout     = 10 * time.Second
	stdioTerminateGrace  = 250 * time.Millisecond
)

var safeInheritedEnvKeys = []string{
	"PATH",
	"SYSTEMROOT",
	"SystemRoot",
	"WINDIR",
	"windir",
	"COMSPEC",
	"ComSpec",
	"PATHEXT",
	"TEMP",
	"TMP",
	"TMPDIR",
	"HOME",
	"USERPROFILE",
	"APPDATA",
	"LOCALAPPDATA",
	"PROGRAMDATA",
	"ProgramData",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_CACHE_HOME",
	"XDG_RUNTIME_DIR",
	"LANG",
	"LC_ALL",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
}

func buildStdioChildEnv(secretEnvMap map[string]string, vault ports.SecretStore) ([]string, error) {
	seen := make(map[string]bool, len(safeInheritedEnvKeys)+len(secretEnvMap))
	env := make([]string, 0, len(safeInheritedEnvKeys)+len(secretEnvMap))

	for _, k := range safeInheritedEnvKeys {
		upper := strings.ToUpper(k)
		if seen[upper] {
			continue
		}
		if val, ok := os.LookupEnv(k); ok && val != "" {
			seen[upper] = true
			env = append(env, k+"="+val)
		}
	}

	if len(secretEnvMap) > 0 {
		if vault == nil {
			return nil, ports.ErrStorageUnavailable
		}
		keys := make([]string, 0, len(secretEnvMap))
		for k := range secretEnvMap {
			keys = append(keys, k)
		}
		slices.Sort(keys)

		for _, envName := range keys {
			secretRef := strings.TrimSpace(secretEnvMap[envName])
			if !validEnvVarName(envName) || secretRef == "" {
				return nil, ports.ErrMCPInvalidConfig
			}
			rawSecret, err := vault.Get(ports.MCPAuth, secretRef)
			if err != nil {
				return nil, err
			}
			val := strings.TrimSpace(string(rawSecret))
			clear(rawSecret)
			if val == "" {
				return nil, ports.ErrNotFound
			}
			env = append(env, envName+"="+val)
		}
	}
	return env, nil
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf []byte
	cap int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cap <= 0 {
		b.cap = 8192
	}
	if len(p) >= b.cap {
		b.buf = append(b.buf[:0], p[len(p)-b.cap:]...)
		return len(p), nil
	}
	if len(b.buf)+len(p) > b.cap {
		drop := len(b.buf) + len(p) - b.cap
		copy(b.buf, b.buf[drop:])
		b.buf = b.buf[:len(b.buf)-drop]
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

// StdioUpstream hosts an external stdio MCP server managed exclusively through
// ports.ProcessSupervisor (Windows Job Object / Unix -pgid + Pdeathsig).
type StdioUpstream struct {
	cfg        ports.MCPServerConfig
	supervisor ports.ProcessSupervisor
	vault      ports.SecretStore

	startMu sync.Mutex
	proc    ports.ManagedProcess
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	closed  atomic.Bool

	writeMu sync.Mutex
	reqSeq  atomic.Uint64

	pendMu  sync.Mutex
	pending map[string]chan Response
	doneCh  chan struct{}

	toolsMu sync.RWMutex
	tools   []ports.MCPToolDescriptor
}

func NewStdioUpstream(cfg ports.MCPServerConfig, sup ports.ProcessSupervisor, vault ports.SecretStore) (*StdioUpstream, error) {
	if err := ValidateServerConfig(cfg); err != nil || cfg.Kind != ports.MCPServerKindStdio {
		return nil, ports.ErrMCPInvalidConfig
	}
	if sup == nil {
		return nil, errors.New("mcp: process supervisor is required for stdio upstream")
	}
	return &StdioUpstream{
		cfg:        cloneServerConfig(cfg),
		supervisor: sup,
		vault:      vault,
		pending:    make(map[string]chan Response),
	}, nil
}

func (s *StdioUpstream) ServerID() string          { return s.cfg.ServerID }
func (s *StdioUpstream) Kind() ports.MCPServerKind { return ports.MCPServerKindStdio }

func (s *StdioUpstream) PID() int {
	s.startMu.Lock()
	p := s.proc
	s.startMu.Unlock()
	if p == nil {
		return 0
	}
	return p.PID()
}

func (s *StdioUpstream) Tools() []ports.MCPToolDescriptor {
	s.toolsMu.RLock()
	defer s.toolsMu.RUnlock()
	return cloneToolDescriptors(s.tools)
}

func (s *StdioUpstream) ensureStarted(ctx context.Context) error {
	if s.closed.Load() {
		return errors.New("mcp: stdio upstream closed")
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()

	if s.closed.Load() {
		return errors.New("mcp: stdio upstream closed")
	}
	if s.proc != nil && s.doneCh != nil {
		select {
		case <-s.doneCh:
			s.cleanupProcessLocked()
		default:
			return nil
		}
	}

	childEnv, err := buildStdioChildEnv(s.cfg.SecretEnvMap, s.vault)
	if err != nil {
		return err
	}

	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	stderrSink := &boundedBuffer{cap: 8192}

	mp, err := s.supervisor.Start(context.Background(), ports.ManagedProcessSpec{
		Command: s.cfg.Command,
		Args:    slices.Clone(s.cfg.Args),
		Env:     childEnv,
		Dir:     s.cfg.WorkDir,
		Stdin:   stdinR,
		Stdout:  stdoutW,
		Stderr:  stderrSink,
	})
	for i := range childEnv {
		childEnv[i] = ""
	}
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return err
	}

	doneCh := make(chan struct{})
	s.proc = mp
	s.stdinW = stdinW
	s.stdoutR = stdoutR
	s.doneCh = doneCh

	go func() {
		_ = mp.Wait()
		_ = stdoutW.Close()
		_ = stdinR.Close()
		close(doneCh)
		s.failAllPending()
	}()
	go s.readLoop(stdoutR, doneCh)

	initCtx, cancel := context.WithTimeout(ctx, stdioInitTimeout)
	defer cancel()
	if err := s.handshake(initCtx); err != nil {
		s.cleanupProcessLocked()
		return err
	}
	return nil
}

func (s *StdioUpstream) handshake(ctx context.Context) error {
	initParams, _ := json.Marshal(map[string]any{
		"protocolVersion": DefaultProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "cpa-mcp-hub",
			"version": "1.0.0",
		},
	})
	if _, err := s.roundTrip(ctx, "initialize", initParams, doneChSnapshot(s)); err != nil {
		return fmt.Errorf("mcp stdio initialize failed: %w", err)
	}
	_ = s.sendNotification("notifications/initialized", nil)
	return nil
}

func doneChSnapshot(s *StdioUpstream) <-chan struct{} {
	return s.doneCh
}

func (s *StdioUpstream) readLoop(r io.Reader, doneCh <-chan struct{}) {
	br := bufio.NewReaderSize(r, 32*1024)
	for {
		line, err := readBoundedLine(br, maxStdioMessageBytes)
		if len(bytes.TrimSpace(line)) > 0 {
			var resp Response
			if json.Unmarshal(line, &resp) == nil && len(resp.ID) > 0 {
				key := canonicalIDKey(resp.ID)
				s.pendMu.Lock()
				ch, ok := s.pending[key]
				if ok {
					delete(s.pending, key)
				}
				s.pendMu.Unlock()
				if ok {
					select {
					case ch <- resp:
					default:
					}
				}
			}
		}
		if err != nil {
			s.failAllPending()
			return
		}
		select {
		case <-doneCh:
			s.failAllPending()
			return
		default:
		}
	}
}

func readBoundedLine(br *bufio.Reader, maxBytes int) ([]byte, error) {
	var acc []byte
	for {
		frag, isPrefix, err := br.ReadLine()
		if len(frag) > 0 {
			if len(acc)+len(frag) > maxBytes {
				return nil, errors.New("mcp stdio frame exceeded 16 MiB cap")
			}
			acc = append(acc, frag...)
		}
		if err != nil {
			return acc, err
		}
		if !isPrefix {
			return acc, nil
		}
	}
}

func canonicalIDKey(raw json.RawMessage) string {
	return string(bytes.TrimSpace(raw))
}

func (s *StdioUpstream) failAllPending() {
	s.pendMu.Lock()
	pending := s.pending
	s.pending = make(map[string]chan Response)
	s.pendMu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

func (s *StdioUpstream) sendNotification(method string, params json.RawMessage) error {
	req := Request{
		JSONRPC: JSONRPCVersion,
		Method:  method,
		Params:  params,
	}
	frame, err := json.Marshal(req)
	if err != nil {
		return err
	}
	frame = append(frame, '\n')
	s.writeMu.Lock()
	w := s.stdinW
	var writeErr error
	if w == nil {
		writeErr = io.ErrClosedPipe
	} else {
		_, writeErr = w.Write(frame)
	}
	s.writeMu.Unlock()
	return writeErr
}

func (s *StdioUpstream) roundTrip(ctx context.Context, method string, params json.RawMessage, procDone <-chan struct{}) (Response, error) {
	idStr := strconv.FormatUint(s.reqSeq.Add(1), 10)
	rawID := json.RawMessage(idStr)
	ch := make(chan Response, 1)

	s.pendMu.Lock()
	if s.closed.Load() {
		s.pendMu.Unlock()
		return Response{}, errors.New("mcp: stdio upstream closed")
	}
	s.pending[idStr] = ch
	s.pendMu.Unlock()

	defer func() {
		s.pendMu.Lock()
		delete(s.pending, idStr)
		s.pendMu.Unlock()
	}()

	frame, err := json.Marshal(Request{
		JSONRPC: JSONRPCVersion,
		ID:      rawID,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return Response{}, err
	}
	frame = append(frame, '\n')

	s.writeMu.Lock()
	w := s.stdinW
	var writeErr error
	if w == nil {
		writeErr = io.ErrClosedPipe
	} else {
		_, writeErr = w.Write(frame)
	}
	s.writeMu.Unlock()
	if writeErr != nil {
		return Response{}, writeErr
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return Response{}, errors.New("mcp: stdio subprocess exited during request")
		}
		if resp.Error != nil {
			return resp, fmt.Errorf("mcp stdio error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp, nil
	case <-procDone:
		return Response{}, errors.New("mcp: stdio subprocess terminated")
	case <-ctx.Done():
		return Response{}, ctx.Err()
	}
}

func (s *StdioUpstream) RefreshTools(ctx context.Context) ([]ports.MCPToolDescriptor, error) {
	if err := s.ensureStarted(ctx); err != nil {
		return nil, err
	}
	s.startMu.Lock()
	procDone := s.doneCh
	s.startMu.Unlock()

	resp, err := s.roundTrip(ctx, "tools/list", json.RawMessage(`{}`), procDone)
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
	mapped := mapDiscoveredTools(s.cfg, listRes.Tools)
	s.toolsMu.Lock()
	s.tools = cloneToolDescriptors(mapped)
	s.toolsMu.Unlock()
	return mapped, nil
}

func (s *StdioUpstream) CallTool(ctx context.Context, upstreamToolName string, args json.RawMessage) (CallToolResult, error) {
	if err := s.ensureStarted(ctx); err != nil {
		return CallToolResult{}, err
	}
	s.startMu.Lock()
	procDone := s.doneCh
	s.startMu.Unlock()

	paramsBytes, err := json.Marshal(CallToolParams{
		Name:      upstreamToolName,
		Arguments: defaultJSONObject(args),
	})
	if err != nil {
		return CallToolResult{}, err
	}
	resp, err := s.roundTrip(ctx, "tools/call", paramsBytes, procDone)
	if err != nil {
		return CallToolResult{}, err
	}
	return decodeCallToolResult(resp.Result)
}

func (s *StdioUpstream) cleanupProcessLocked() {
	s.writeMu.Lock()
	w := s.stdinW
	s.stdinW = nil
	s.writeMu.Unlock()
	if w != nil {
		_ = w.Close()
	}
	if s.stdoutR != nil {
		_ = s.stdoutR.Close()
		s.stdoutR = nil
	}
	p := s.proc
	s.proc = nil
	s.doneCh = nil
	if p != nil {
		_ = p.Terminate(stdioTerminateGrace)
		_ = p.KillTree()
	}
	s.failAllPending()
}

func (s *StdioUpstream) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	s.startMu.Lock()
	defer s.startMu.Unlock()
	s.cleanupProcessLocked()
	return nil
}

func mapDiscoveredTools(cfg ports.MCPServerConfig, wireTools []ToolWireSpec) []ports.MCPToolDescriptor {
	out := make([]ports.MCPToolDescriptor, 0, len(wireTools))
	for _, wt := range wireTools {
		name := strings.TrimSpace(wt.Name)
		if !SafeIdentifier(name, 128) {
			continue
		}
		// Fail-Closed default: external MCP tools are SafetyWriteExec unless explicitly
		// declared SafetyReadSafe in the trusted local MCPServerConfig.ToolSafety map.
		safety := ports.SafetyWriteExec
		if override, ok := cfg.ToolSafety[name]; ok && override == ports.SafetyReadSafe {
			safety = ports.SafetyReadSafe
		}
		schema := wt.InputSchema
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out = append(out, ports.MCPToolDescriptor{
			ServerID:     cfg.ServerID,
			Name:         name,
			UpstreamName: name,
			Description:  wt.Description,
			InputSchema:  slices.Clone(schema),
			Safety:       safety,
		})
	}
	return out
}

func cloneToolDescriptors(in []ports.MCPToolDescriptor) []ports.MCPToolDescriptor {
	if len(in) == 0 {
		return nil
	}
	out := make([]ports.MCPToolDescriptor, len(in))
	for i, d := range in {
		out[i] = d
		out[i].InputSchema = slices.Clone(d.InputSchema)
	}
	return out
}

func decodeCallToolResult(raw any) (CallToolResult, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return CallToolResult{}, err
	}
	var out CallToolResult
	if err := json.Unmarshal(b, &out); err != nil {
		return CallToolResult{}, err
	}
	if out.Content == nil {
		out.Content = []ContentBlock{}
	}
	return out, nil
}
