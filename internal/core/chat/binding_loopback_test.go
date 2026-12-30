package chat

import (
	"net/http"
	"net/url"
	"testing"
)

func TestLoopbackHTTPBindingAcceptedAndRejected(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		wantHost string
		wantPath string
	}{
		{"http://127.0.0.1:8317/v8/management/", "127.0.0.1:8317", "/v1/models"},
		{"HTTP://LOCALHOST:80/proxy/v0/management", "localhost", "/proxy/v1/models"},
		{"http://[::1]:8317/v1", "[::1]:8317", "/v1/models"},
		{"http://127.20.30.40:8317/management.html", "127.20.30.40:8317", "/v1/models"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			calls := 0
			e := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Scheme != "http" || r.URL.Host != tc.wantHost || r.URL.Path != tc.wantPath ||
					r.Header.Get("Authorization") != "Bearer synthetic-fixture-1" {
					t.Fatalf("unexpected loopback request: %s %s", r.Method, r.URL.String())
				}
				return response(200, `{"data":[{"id":"gpt-local"}]}`), nil
			}))
			b := binding(t, e, tc.raw, 1)
			models, err := b.Models(t.Context())
			if err != nil || calls != 1 || len(models) != 1 || models[0].ID != "gpt-local" {
				t.Fatalf("loopback Models failed: models=%v err=%v calls=%d", models, err, calls)
			}
		})
	}

	for _, raw := range []string{
		"http://192.168.1.10:8317/v1/models",
		"http://0.0.0.0:8317/v1/models",
		"https://0.0.0.0:8443/v1/models",
		"http://[::]:8317/v1/models",
		"https://[::]:8443/v1/models",
		"http://sub.localhost:8317/v1/models",
		"https://sub.localhost:8443/v1/models",
		"http://localhost.:8317/v1/models",
		"http://127.0.0.1.nip.io:8317/v1/models",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(raw, err)
		}
		if validBindingURL(u) {
			t.Fatalf("validBindingURL wrongly accepted %q", raw)
		}
	}
}
