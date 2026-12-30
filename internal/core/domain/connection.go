package domain

import (
	"encoding/json"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type TrustZone string

const (
	TrustZoneLoopback  TrustZone = "loopback"
	TrustZoneRemoteTLS TrustZone = "remote_tls"
)

// IsLoopbackHost reports whether rawHost is exact "localhost" (case-insensitive,
// no subdomain or trailing dot) or a numeric loopback IP address without an IPv6 zone.
func IsLoopbackHost(rawHost string) bool {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(h)
	if err != nil || ip.Zone() != "" {
		return false
	}
	return ip.Unmap().IsLoopback()
}

func isForbiddenServerHost(rawHost string) bool {
	h := strings.ToLower(strings.TrimSpace(rawHost))
	if h == "" || strings.HasSuffix(h, ".") || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.Zone() != "" || ip.Unmap().IsUnspecified() {
			return true
		}
	}
	return false
}

type CPAServer struct{ base string }

func NewCPAServer(input string) (CPAServer, error) {
	input = strings.TrimSpace(input)
	bad := localError(InvalidServer)
	if strings.ContainsAny(input, `\?#`) {
		return CPAServer{}, bad
	}
	u, e := url.Parse(input)
	if e != nil || u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return CPAServer{}, bad
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return CPAServer{}, bad
	}
	rawHost := strings.ToLower(u.Hostname())
	if isForbiddenServerHost(rawHost) {
		return CPAServer{}, bad
	}
	if scheme == "http" && !IsLoopbackHost(rawHost) {
		return CPAServer{}, bad
	}
	host := rawHost
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		ip, e := netip.ParseAddr(host)
		if e != nil || !ip.Is6() || !strings.HasPrefix(u.Host, "[") || ip.Zone() != "" || ip.Unmap().IsUnspecified() {
			return CPAServer{}, bad
		}
		host = "[" + host + "]"
	}
	if p := u.Port(); p != "" {
		n, e := strconv.ParseUint(p, 10, 16)
		if e != nil || n == 0 {
			return CPAServer{}, bad
		}
		defaultPort := uint64(443)
		if scheme == "http" {
			defaultPort = 80
		}
		if n != defaultPort {
			host += ":" + strconv.FormatUint(n, 10)
		}
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if !safePath(path) {
		return CPAServer{}, bad
	}
	for _, suffix := range []string{"/v8/management", "/v0/management", "/management.html"} {
		if strings.HasSuffix(path, suffix) {
			path = strings.TrimRight(strings.TrimSuffix(path, suffix), "/")
			break
		}
	}
	origin := (&url.URL{Scheme: scheme, Host: host}).String()
	return CPAServer{base: origin + path}, nil
}

func safePath(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		s, e := url.PathUnescape(segment)
		if e != nil || s == "." || s == ".." || strings.ContainsAny(s, `/\`) {
			return false
		}
	}
	return true
}
func (s CPAServer) Identifier() string { return s.base }
func (s CPAServer) Scheme() string {
	if strings.HasPrefix(s.base, "http://") {
		return "http"
	}
	if strings.HasPrefix(s.base, "https://") {
		return "https"
	}
	return ""
}
func (s CPAServer) TrustZone() TrustZone {
	if s.base == "" {
		return ""
	}
	if u, err := url.Parse(s.base); err == nil && IsLoopbackHost(u.Hostname()) {
		return TrustZoneLoopback
	}
	return TrustZoneRemoteTLS
}
func (s CPAServer) ManagementEndpoint(path string) string   { return s.endpoint("v0", path) }
func (s CPAServer) V8ManagementEndpoint(path string) string { return s.endpoint("v8", path) }

// Endpoint paths are fixed route names, never caller-provided URLs or queries.
func (s CPAServer) endpoint(version, path string) string {
	if s.base == "" || strings.ContainsAny(path, "?#") || !safePath(path) {
		return ""
	}
	return s.base + "/" + version + "/management/" + strings.TrimLeft(path, "/")
}
func (s CPAServer) MarshalJSON() ([]byte, error) {
	// A literal repeated management suffix must survive restoration without peeling twice.
	base := s.base
	switch {
	case strings.HasSuffix(base, "/v8/management"):
		base += "/v8/management"
	case strings.HasSuffix(base, "/v0/management"), strings.HasSuffix(base, "/management.html"):
		base += "/v0/management"
	}
	return json.Marshal(base)
}
func (s *CPAServer) UnmarshalJSON(data []byte) error {
	var raw string
	if json.Unmarshal(data, &raw) != nil {
		return localError(InvalidServer)
	}
	v, e := NewCPAServer(raw)
	if e == nil {
		*s = v
	}
	return e
}

type ManagementKey struct{ value string }
type CPAClientAPIKey struct{ value string }

func key(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" || len(s) > 4096 || !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", localError(InvalidCredential)
	}
	return s, nil
}
func NewManagementKey(raw string) (ManagementKey, error) {
	s, e := key(raw)
	return ManagementKey{s}, e
}
func NewCPAClientAPIKey(raw string) (CPAClientAPIKey, error) {
	s, e := key(raw)
	return CPAClientAPIKey{s}, e
}
func (ManagementKey) String() string                   { return "<redacted management key>" }
func (k ManagementKey) GoString() string               { return k.String() }
func (k ManagementKey) MarshalJSON() ([]byte, error)   { return json.Marshal(k.String()) }
func (CPAClientAPIKey) String() string                 { return "<redacted client API key>" }
func (k CPAClientAPIKey) GoString() string             { return k.String() }
func (k CPAClientAPIKey) MarshalJSON() ([]byte, error) { return json.Marshal(k.String()) }

// InferenceKeyWriter is implemented by the protected inference namespace adapter.
type InferenceKeyWriter interface {
	PutInference(CPAServer, []byte) error
}

func (k CPAClientAPIKey) StoreFor(server CPAServer, vault InferenceKeyWriter) error {
	if k.value == "" || server.Identifier() == "" {
		return localError(InvalidCredential)
	}
	b := []byte(k.value)
	defer clear(b)
	return vault.PutInference(server, b)
}
func (k CPAClientAPIKey) Hint() string {
	r := []rune(k.value)
	if len(r) <= 4 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

// HeaderSetter allows trusted request builders to attach a key without a plaintext getter.
type HeaderSetter interface{ Set(string, string) }

func (k ManagementKey) SetBearer(h HeaderSetter) error {
	if k.value == "" {
		return localError(InvalidCredential)
	}
	h.Set("Authorization", "Bearer "+k.value)
	return nil
}
func (k CPAClientAPIKey) SetBearer(h HeaderSetter) error {
	if k.value == "" {
		return localError(InvalidCredential)
	}
	h.Set("Authorization", "Bearer "+k.value)
	return nil
}
