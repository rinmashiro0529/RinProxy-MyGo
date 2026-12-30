package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

func wantError(t *testing.T, e error, k domain.ErrorKind, l domain.Layer, status int) *domain.CPAError {
	t.Helper()
	var ce *domain.CPAError
	if !errors.As(e, &ce) || ce.Kind != k || ce.Layer != l || ce.StatusCode != status {
		t.Fatalf("want %s/%s/%d; got %#v", k, l, status, e)
	}
	return ce
}
func TestEnvelopeVectors(t *testing.T) {
	data, e := os.ReadFile("../../../testdata/contracts/v1/cpa-envelope-v1.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Name     string
		Now      int64
		Envelope json.RawMessage
		Expected struct {
			Valid  bool
			Status int
			Retry  *int64 `json:"retry_after_seconds"`
		}
	}
	if e = json.Unmarshal(data, &cases); e != nil || len(cases) != 28 {
		t.Fatal(e, len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			now := time.Unix(c.Now, 0).UTC()
			body, e := UnwrapAPICallEnvelope(c.Envelope, now)
			x := c.Expected
			if x.Valid && x.Status >= 200 && x.Status < 300 {
				if e != nil {
					t.Fatal(e)
				}
				var wire struct{ Body json.RawMessage }
				if err := json.Unmarshal(c.Envelope, &wire); err != nil {
					t.Fatal(err)
				}
				want := wire.Body
				if want[0] == '"' {
					var s string
					if json.Unmarshal(want, &s) != nil {
						t.Fatal("invalid fixture")
					}
					want = []byte(s)
				}
				if !bytes.Equal(body, want) {
					t.Fatal("wrong unwrapped body")
				}
				return
			}
			kind := domain.InvalidResponse
			if x.Valid {
				kind = domain.UpstreamFailure
				if x.Status == 429 {
					kind = domain.RateLimited
				}
			}
			ce := wantError(t, e, kind, domain.Upstream, x.Status)
			if body != nil || (ce.RetryAt == nil) != (x.Retry == nil) || x.Retry != nil && !ce.RetryAt.Equal(now.Add(time.Duration(*x.Retry)*time.Second)) {
				t.Fatal("incorrect retry date or body")
			}
		})
	}
}
func TestEnvelopeExactFractionAndNonSuccess(t *testing.T) {
	now := time.Now()
	for _, s := range []string{"200.00000000000000000001", "1e999999999", "-2e2"} {
		_, e := UnwrapAPICallEnvelope([]byte(`{"status_code":`+s+`,"body":{}}`), now)
		wantError(t, e, domain.InvalidResponse, domain.Upstream, 0)
	}
	for _, n := range []string{"401", "403"} {
		_, e := UnwrapAPICallEnvelope([]byte(`{"status_code":`+n+`}`), now)
		if ce := e.(*domain.CPAError); ce.Kind != domain.UpstreamUnauthorized || ce.Layer != domain.Upstream {
			t.Fatal(e)
		}
	}
	body, e := UnwrapAPICallEnvelope([]byte(`{"STATUS_CODE":200,"BODY":" [9007199254740993] "}`), now)
	if e != nil || string(body) != "[9007199254740993]" {
		t.Fatal(string(body), e)
	}
}
func TestRetryAfter(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, s := range []string{"7200", "Fri, 15 Jan 2027 10:00:00 GMT", "Fri, 15 Jan 2027 10:00:00 UTC", "2027-01-15T11:00:00+01:00"} {
		p := ParseRetryAfter(s, now)
		if p == nil || !p.Equal(now.Add(2*time.Hour)) {
			t.Fatal(s, p)
		}
	}
	for _, s := range []string{"", "-1", "1e100", "2027-01-15T10:00:00", "Fri, 15 Jan 2027 10:00:00 PDT", "2027-01-15T10:00:00+24:00", "2027-01-15T10:00:00+00:60"} {
		if ParseRetryAfter(s, now) != nil {
			t.Fatal(s)
		}
	}
}
