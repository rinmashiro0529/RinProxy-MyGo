package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
)

const (
	mcpControlDirName          = "mcp_control"
	mcpGrantEndpointFileName   = "grant_endpoint.json"
	mcpControlTokenHeader      = "X-CPA-Control-Token"
	maxMCPGrantControlBodySize = 8192
)

type mcpGrantEndpointDescriptor struct {
	Addr    string `json:"addr"`
	Token   string `json:"token"`
	HostPID int    `json:"hostPid"`
	Mode    string `json:"mode"`
}

// mcpGrantWireRequest carries ONLY the normalized privilege-request parameters.
// No bypass flags, confirm handles, plan hashes, or tokens are accepted.
type mcpGrantWireRequest struct {
	SubKeyID   string   `json:"subKeyId"`
	TTLSeconds int64    `json:"ttlSeconds"`
	Tools      []string `json:"tools,omitempty"`
	CallerPID  int      `json:"callerPid"`
	CallerCmd  string   `json:"callerCmd,omitempty"`
}

// mcpGrantWireResponse returns ONLY non-secret lease status metadata to the CLI.
// Zero capability tokens, secrets, or confirm handles ever leave the host process.
type mcpGrantWireResponse struct {
	Granted      bool     `json:"granted"`
	SubKeyID     string   `json:"subKeyId,omitempty"`
	AllowedTools []string `json:"allowedTools,omitempty"`
	TTLSeconds   int64    `json:"ttlSeconds,omitempty"`
	ExpiresAtMs  int64    `json:"expiresAtMs,omitempty"`
	Error        string   `json:"error,omitempty"`
	Message      string   `json:"message,omitempty"`
}

type mcpGrantControlConfig struct {
	DataDir   string
	Headless  bool
	HostOwner uintptr
	Workspace *app.MCPWorkspace
}

type mcpGrantControlServer struct {
	cfg          mcpGrantControlConfig
	token        string
	endpointFile string
	localAddr    string
	listener     net.Listener
	httpSrv      *http.Server

	promptMu  sync.Mutex
	closeOnce sync.Once
}

func mcpGrantControlEndpointPath(dataDir string) (string, string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", "", errors.New("mcp_control: empty data directory")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", "", err
	}
	ctrlDir := filepath.Join(dataDir, mcpControlDirName)
	return ctrlDir, filepath.Join(ctrlDir, mcpGrantEndpointFileName), nil
}

func startMCPGrantControlServer(cfg mcpGrantControlConfig) (*mcpGrantControlServer, error) {
	ctrlDir, endpointPath, err := mcpGrantControlEndpointPath(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if err := ensurePrivateControlDir(ctrlDir); err != nil {
		return nil, err
	}

	var tokenRaw [32]byte
	if _, err := rand.Read(tokenRaw[:]); err != nil {
		return nil, err
	}
	tokenHex := hex.EncodeToString(tokenRaw[:])

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	boundAddr := ln.Addr().String()

	mode := "desktop"
	if cfg.Headless {
		mode = "headless"
	}
	desc := mcpGrantEndpointDescriptor{
		Addr:    boundAddr,
		Token:   tokenHex,
		HostPID: os.Getpid(),
		Mode:    mode,
	}
	descBytes, err := json.Marshal(desc)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}

	tmp, err := os.CreateTemp(ctrlDir, ".grant-ep-*.tmp")
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	tmpName := tmp.Name()
	_ = tmp.Chmod(0o600)
	_, writeErr := tmp.Write(descBytes)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil || os.Rename(tmpName, endpointPath) != nil {
		_ = os.Remove(tmpName)
		_ = ln.Close()
		return nil, errors.New("mcp_control: failed writing 0600 control descriptor")
	}

	s := &mcpGrantControlServer{
		cfg:          cfg,
		token:        tokenHex,
		endpointFile: endpointPath,
		localAddr:    boundAddr,
		listener:     ln,
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ReadHeaderTimeout: 5 * time.Second,
	}
	s.httpSrv = srv
	go func() {
		_ = srv.Serve(ln)
	}()
	return s, nil
}

func (s *mcpGrantControlServer) Addr() string {
	if s == nil {
		return ""
	}
	return s.localAddr
}

func (s *mcpGrantControlServer) Close() error {
	if s == nil {
		return nil
	}
	var err error
	s.closeOnce.Do(func() {
		if s.endpointFile != "" {
			_ = os.Remove(s.endpointFile)
		}
		if s.httpSrv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err = s.httpSrv.Shutdown(ctx)
			cancel()
		}
	})
	return err
}

func writeGrantControlJSON(w http.ResponseWriter, status int, resp mcpGrantWireResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *mcpGrantControlServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/mcp/grant" {
		writeGrantControlJSON(w, http.StatusNotFound, mcpGrantWireResponse{
			Error:   "not_found",
			Message: "unknown local control endpoint",
		})
		return
	}
	// Block any browser cross-origin or same-origin XHR/fetch requests.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeGrantControlJSON(w, http.StatusForbidden, mcpGrantWireResponse{
			Error:   "browser_origin_forbidden",
			Message: "browser requests are forbidden on the host control channel",
		})
		return
	}
	hostOnly, _, splitErr := net.SplitHostPort(r.Host)
	if splitErr != nil {
		hostOnly = r.Host
	}
	if hostOnly != "127.0.0.1" {
		writeGrantControlJSON(w, http.StatusForbidden, mcpGrantWireResponse{
			Error:   "forbidden_host",
			Message: "loopback 127.0.0.1 host header required",
		})
		return
	}

	gotToken := strings.TrimSpace(r.Header.Get(mcpControlTokenHeader))
	if len(gotToken) != len(s.token) || subtle.ConstantTimeCompare([]byte(gotToken), []byte(s.token)) != 1 {
		writeGrantControlJSON(w, http.StatusUnauthorized, mcpGrantWireResponse{
			Error:   "unauthorized_control_token",
			Message: "invalid single-user control authentication token",
		})
		return
	}

	var req mcpGrantWireRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxMCPGrantControlBodySize))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeGrantControlJSON(w, http.StatusBadRequest, mcpGrantWireResponse{
			Error:   "invalid_grant_request",
			Message: "malformed or spoofed grant request payload",
		})
		return
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeGrantControlJSON(w, http.StatusBadRequest, mcpGrantWireResponse{
			Error:   "invalid_grant_request",
			Message: "unexpected trailing payload in grant request",
		})
		return
	}

	// Headless --gateway mode has no interactive desktop GUI host -> 100% denied immediately.
	if s.cfg.Headless || s.cfg.Workspace == nil || s.cfg.HostOwner == 0 {
		writeGrantControlJSON(w, http.StatusForbidden, mcpGrantWireResponse{
			Error:   "headless_host_no_gui",
			Message: "cpa mcp grant requires a running desktop GUI host; headless --gateway mode denies all write lease escalations",
		})
		return
	}

	// Kernel peer PID verification (anti-PID-spoofing).
	kernelPID, kernelExe, verifiedByKernel := verifyLocalPeerProcess(s.localAddr, r.RemoteAddr)
	effectivePID := req.CallerPID
	if verifiedByKernel && kernelPID > 0 {
		if req.CallerPID <= 0 || req.CallerPID != kernelPID {
			writeGrantControlJSON(w, http.StatusForbidden, mcpGrantWireResponse{
				Error:   "caller_pid_spoofed",
				Message: "claimed caller PID does not match kernel-verified loopback socket owner PID",
			})
			return
		}
		effectivePID = kernelPID
	} else {
		if req.CallerPID <= 0 || !isSameUserLivePID(req.CallerPID) {
			writeGrantControlJSON(w, http.StatusForbidden, mcpGrantWireResponse{
				Error:   "caller_pid_invalid",
				Message: "caller PID could not be verified as a live same-user process",
			})
			return
		}
	}

	callerSummary := sanitizeCallerSummary(kernelExe, req.CallerCmd)

	if !s.promptMu.TryLock() {
		writeGrantControlJSON(w, http.StatusConflict, mcpGrantWireResponse{
			Error:   "grant_dialog_busy",
			Message: "another host L3 confirmation dialog is currently active",
		})
		return
	}
	defer s.promptMu.Unlock()

	lease, err := s.cfg.Workspace.PromptAndGrantSubKeyLease(r.Context(), s.cfg.HostOwner, app.GrantSubKeyLeaseRequest{
		SubKeyID:      req.SubKeyID,
		TTLSeconds:    req.TTLSeconds,
		Tools:         req.Tools,
		CallerPID:     effectivePID,
		CallerSummary: callerSummary,
	})
	if err != nil {
		status := http.StatusForbidden
		code := err.Error()
		if errors.Is(err, app.ErrInvalidCPAAdminArgument) {
			status = http.StatusBadRequest
		} else if errors.Is(err, app.ErrMCPSubKeyNotFound) {
			status = http.StatusNotFound
		}
		writeGrantControlJSON(w, status, mcpGrantWireResponse{
			Granted: false,
			Error:   code,
			Message: "host L3 confirmation denied or validation failed",
		})
		return
	}

	ttlSec := (lease.ExpiresAtMs - lease.IssuedAtMs) / 1000
	if ttlSec <= 0 {
		ttlSec = req.TTLSeconds
	}
	writeGrantControlJSON(w, http.StatusOK, mcpGrantWireResponse{
		Granted:      true,
		SubKeyID:     lease.SubjectID,
		AllowedTools: lease.AllowedTools,
		TTLSeconds:   ttlSec,
		ExpiresAtMs:  lease.ExpiresAtMs,
	})
}

func sanitizeCallerSummary(kernelExe, claimedCmd string) string {
	var b strings.Builder
	if kernelExe != "" {
		b.WriteString(kernelExe)
	}
	cleaned := strings.TrimSpace(claimedCmd)
	if cleaned != "" {
		cleaned = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, cleaned)
		if len(cleaned) > 160 {
			cleaned = cleaned[:160]
		}
		if b.Len() > 0 {
			b.WriteString(" · ")
		}
		b.WriteString(cleaned)
	}
	if b.Len() == 0 {
		return "cpa mcp grant"
	}
	return b.String()
}

func readMCPGrantControlDescriptor(dataDir string) (mcpGrantEndpointDescriptor, error) {
	ctrlDir, endpointPath, err := mcpGrantControlEndpointPath(dataDir)
	if err != nil {
		return mcpGrantEndpointDescriptor{}, err
	}
	if err := ensurePrivateControlDir(ctrlDir); err != nil {
		return mcpGrantEndpointDescriptor{}, err
	}
	if err := verifyControlFileSafety(endpointPath); err != nil {
		return mcpGrantEndpointDescriptor{}, err
	}
	raw, err := os.ReadFile(endpointPath)
	if err != nil {
		return mcpGrantEndpointDescriptor{}, err
	}
	if len(raw) > 4096 {
		return mcpGrantEndpointDescriptor{}, errors.New("mcp_control: oversized descriptor")
	}
	var desc mcpGrantEndpointDescriptor
	if err := json.Unmarshal(raw, &desc); err != nil {
		return mcpGrantEndpointDescriptor{}, err
	}
	if strings.TrimSpace(desc.Addr) == "" || strings.TrimSpace(desc.Token) == "" {
		return mcpGrantEndpointDescriptor{}, errors.New("mcp_control: incomplete descriptor")
	}
	return desc, nil
}

type mcpGrantCLIFlags struct {
	SubKeyID string
	TTL      time.Duration
	Tools    []string
}

func parseMCPSubcommand(args []string) (mcpGrantCLIFlags, string, bool) {
	const usage = "usage: cpa mcp grant --subkey <id> [--ttl 15m] [--tools tool1,tool2]"
	if len(args) == 0 || args[0] != "grant" {
		return mcpGrantCLIFlags{}, usage, false
	}
	out := mcpGrantCLIFlags{
		TTL: ports.MaxMCPWriteLeaseTTL,
	}
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch {
		case arg == "--subkey":
			if i+1 >= len(rest) {
				return mcpGrantCLIFlags{}, usage, false
			}
			out.SubKeyID = strings.TrimSpace(rest[i+1])
			i++
		case strings.HasPrefix(arg, "--subkey="):
			out.SubKeyID = strings.TrimSpace(strings.TrimPrefix(arg, "--subkey="))
		case arg == "--ttl":
			if i+1 >= len(rest) {
				return mcpGrantCLIFlags{}, usage, false
			}
			d, err := time.ParseDuration(strings.TrimSpace(rest[i+1]))
			if err != nil {
				return mcpGrantCLIFlags{}, "invalid --ttl duration (max 15m)", false
			}
			out.TTL = d
			i++
		case strings.HasPrefix(arg, "--ttl="):
			d, err := time.ParseDuration(strings.TrimSpace(strings.TrimPrefix(arg, "--ttl=")))
			if err != nil {
				return mcpGrantCLIFlags{}, "invalid --ttl duration (max 15m)", false
			}
			out.TTL = d
		case arg == "--tools":
			if i+1 >= len(rest) {
				return mcpGrantCLIFlags{}, usage, false
			}
			out.Tools = splitNonEmptyCSV(rest[i+1])
			i++
		case strings.HasPrefix(arg, "--tools="):
			out.Tools = splitNonEmptyCSV(strings.TrimPrefix(arg, "--tools="))
		default:
			// Explicitly reject --approved, --yes, --force, --confirm-handle, and any unknown flags!
			return mcpGrantCLIFlags{}, fmt.Sprintf("unknown or forbidden flag %q; %s", arg, usage), false
		}
	}
	if out.SubKeyID == "" {
		return mcpGrantCLIFlags{}, "missing required --subkey <id>; " + usage, false
	}
	if out.TTL <= 0 || out.TTL > ports.MaxMCPWriteLeaseTTL {
		return mcpGrantCLIFlags{}, "--ttl must be > 0s and <= 15m", false
	}
	return out, "", true
}

func splitNonEmptyCSV(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func runMCPGrantCLI(ctx context.Context, flags mcpGrantCLIFlags, env cliEnv) int {
	desc, err := readMCPGrantControlDescriptor(env.DataDir)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa mcp grant: running desktop host unavailable (%v)\n", err)
		return 1
	}

	ttlSec := int64(flags.TTL / time.Second)
	if ttlSec <= 0 {
		ttlSec = 1
	}
	cmdSummary := fmt.Sprintf("cpa mcp grant --subkey %s --ttl %s", flags.SubKeyID, flags.TTL)
	wireReq := mcpGrantWireRequest{
		SubKeyID:   flags.SubKeyID,
		TTLSeconds: ttlSec,
		Tools:      flags.Tools,
		CallerPID:  os.Getpid(),
		CallerCmd:  cmdSummary,
	}
	bodyBytes, err := json.Marshal(wireReq)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa mcp grant: encode request failed: %v\n", err)
		return 1
	}

	client := &http.Client{
		Timeout:   ports.NativeL3ConfirmTTL + 5*time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+desc.Addr+"/v1/mcp/grant", bytes.NewReader(bodyBytes))
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa mcp grant: build request failed: %v\n", err)
		return 1
	}
	httpReq.Host = desc.Addr
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(mcpControlTokenHeader, desc.Token)

	resp, err := client.Do(httpReq)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "cpa mcp grant: contact host control endpoint failed: %v\n", err)
		return 1
	}
	defer resp.Body.Close()

	var wireResp mcpGrantWireResponse
	_ = json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&wireResp)
	if resp.StatusCode != http.StatusOK || !wireResp.Granted {
		errCode := wireResp.Error
		if errCode == "" {
			errCode = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		_, _ = fmt.Fprintf(env.Stderr, "cpa mcp grant denied (%s): %s\n", errCode, wireResp.Message)
		return 1
	}

	enc := json.NewEncoder(env.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(wireResp)
	return 0
}
