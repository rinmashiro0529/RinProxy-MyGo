package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCPAServer(t *testing.T) {
	for _, raw := range []string{"HTTPS://CPA.EXAMPLE:443/proxy/v0/management/// ", "https://cpa.example/proxy/management.html/"} {
		s, e := NewCPAServer(raw)
		if e != nil || s.Identifier() != "https://cpa.example/proxy" || s.ManagementEndpoint("auth-files") != s.Identifier()+"/v0/management/auth-files" || s.V8ManagementEndpoint("config/access/api-keys") != s.Identifier()+"/v8/management/config/access/api-keys" {
			t.Fatal(raw, s, e)
		}
	}
	for _, raw := range []string{"https://EXAMPLE:65535/v0/management/v0/management/", "https://[::1]:443/p%20q"} {
		s, e := NewCPAServer(raw)
		if e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(s)
		var r CPAServer
		if e != nil || json.Unmarshal(b, &r) != nil || s != r {
			t.Fatal(raw, s, r)
		}
	}
	for _, raw := range []string{"http://127.0.0.1:8317/v8/management/", "HTTP://LOCALHOST:80", "http://[::1]:8317"} {
		s, e := NewCPAServer(raw)
		if e != nil || s.TrustZone() != TrustZoneLoopback || s.Scheme() != "http" {
			t.Fatalf("expected loopback http accepted for %q: got %v (%v)", raw, s, e)
		}
	}
	for _, raw := range []string{"http://host", "http://192.168.1.10:8317", "http://0.0.0.0:8317", "https://0.0.0.0:8317", "http://[::]:8317", "https://[::]:8317", "http://sub.localhost:8317", "https://sub.localhost:8443", "http://127.0.0.1.nip.io:8317", "http://localhost.:8317", "file:///x", "https:///a", "https://@host", "https://host/?", "https://host/#", `https://host/a\b`, "https://host/%5C", "https://host/a/../b", "https://host/./v0/management", "https://host/%2e%2E", "https://host/a%2Fb", "https://host:0", "https://host:65536", "https://host:", "https://host:%", "https://host:81:44", "https://[vague]"} {
		b, _ := json.Marshal(raw)
		var s CPAServer
		if _, e := NewCPAServer(raw); e == nil || json.Unmarshal(b, &s) == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

type headers map[string]string

func (h headers) Set(k, v string) { h[k] = v }
func TestCredentialBoundary(t *testing.T) {
	const raw = "secret文字abcd"
	m, e := NewManagementKey("  " + raw + "\n")
	if e != nil {
		t.Fatal(e)
	}
	c, e := NewCPAClientAPIKey(raw)
	if e != nil || c.Hint() != "••••abcd" {
		t.Fatal(e, c.Hint())
	}
	for _, k := range []interface{ SetBearer(HeaderSetter) error }{m, c} {
		h := headers{}
		if k.SetBearer(h) != nil || h["Authorization"] != "Bearer "+raw {
			t.Fatal("header mismatch")
		}
		b, _ := json.Marshal(k)
		for _, s := range []string{fmt.Sprint(k), fmt.Sprintf("%#v", k), fmt.Sprintf("%+v", k), string(b)} {
			if strings.Contains(s, raw) || !strings.Contains(s, "redacted") {
				t.Fatal("redaction failed")
			}
		}
	}
	short, _ := NewCPAClientAPIKey("🙂🙂🙂🙂")
	if short.Hint() != "••••" {
		t.Fatal("short hint")
	}
	for _, s := range []string{"  ", "a\x7fb", "x\r\ny", "a\u0085b", string([]byte{0xff}), strings.Repeat("é", 2049)} {
		if _, e := NewManagementKey(s); e == nil {
			t.Fatal("accepted invalid management key")
		}
		if _, e := NewCPAClientAPIKey(s); e == nil {
			t.Fatal("accepted invalid client key")
		}
	}
	if _, e := NewManagementKey(strings.Repeat("é", 2048)); e != nil {
		t.Fatal(e)
	}
	if (&CPAError{Kind: ErrorKind(raw)}).Error() == raw {
		t.Fatal("leaked unknown error kind")
	}
}

func TestExactIdentity(t *testing.T) {
	for _, s := range []string{"42.0", "4.2e1", "42.1", "true", "null", "01", "+1", "9007199254740992", "-9007199254740992"} {
		if _, e := ParseIdentityToken([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
	for raw, want := range map[string]string{"42": "42", " 0 ": "0", "9007199254740991": "9007199254740991", "-9007199254740991": "-9007199254740991", `"000900719925474099200"`: "000900719925474099200", `" id "`: " id "} {
		got, e := ParseIdentityToken([]byte(raw))
		if e != nil || got != want {
			t.Fatal(raw, got, e)
		}
	}
}
