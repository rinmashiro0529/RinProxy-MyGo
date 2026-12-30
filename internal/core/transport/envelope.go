package transport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

func ParseRetryAfter(value string, now time.Time) *time.Time {
	s := strings.TrimSpace(value)
	var t time.Time
	if n, e := strconv.ParseUint(s, 10, 63); e == nil && n <= uint64((1<<63-1)/int64(time.Second)) {
		t = now.Add(time.Duration(n) * time.Second)
	} else if strings.HasSuffix(s, " GMT") || strings.HasSuffix(s, " UTC") {
		v, e := http.ParseTime(strings.TrimSuffix(strings.TrimSuffix(s, " GMT"), " UTC") + " GMT")
		if e != nil {
			return nil
		}
		t = v
	} else {
		v, e := time.Parse(time.RFC3339, s)
		if e != nil {
			return nil
		}
		// time.Parse accepts +24:00 and normalizes +00:60; neither is an RFC3339 offset.
		if !strings.HasSuffix(s, "Z") {
			zone := s[len(s)-6:]
			if zone[1:3] > "23" || zone[4:6] > "59" {
				return nil
			}
		}
		t = v
	}
	t = t.UTC()
	return &t
}

// HTTP status accepts exact integral decimal/exponent numbers (unlike account
// identities). Inspect digits, never round through float64 or expand exponents.
func envelopeStatus(raw json.RawMessage) int {
	s := string(raw)
	if len(s) == 0 {
		return 0
	}
	if s[0] == '"' {
		var str string
		if json.Unmarshal(raw, &str) != nil {
			return 0
		}
		n, e := strconv.ParseUint(strings.TrimSpace(str), 10, 16)
		if e != nil || n < 100 || n > 599 {
			return 0
		}
		return int(n)
	}
	mant, exp, has := strings.Cut(strings.ToLower(s), "e")
	var exponent int64
	if has {
		n, e := strconv.ParseInt(exp, 10, 32)
		if e != nil {
			return 0
		}
		exponent = n
	}
	whole, frac, _ := strings.Cut(mant, ".")
	digits := strings.TrimLeft(whole+frac, "0")
	sig := strings.TrimRight(digits, "0")
	if len(sig) == 0 || len(sig) > 3 || int64(len(digits)-len(frac))+exponent != 3 {
		return 0
	}
	n, e := strconv.Atoi(sig + strings.Repeat("0", 3-len(sig)))
	if e != nil || n < 100 || n > 599 {
		return 0
	}
	return n
}

func firstAlias(a, b json.RawMessage) json.RawMessage {
	if len(a) == 0 || string(a) == "null" {
		return b
	}
	return a
}
func envelopeRetry(raw json.RawMessage, now time.Time) *time.Time {
	var h struct {
		Retry json.RawMessage `json:"Retry-After"`
	}
	if json.Unmarshal(raw, &h) != nil || len(h.Retry) == 0 {
		return nil
	}
	items := []json.RawMessage{h.Retry}
	if h.Retry[0] == '[' {
		if json.Unmarshal(h.Retry, &items) != nil {
			return nil
		}
	}
	for _, v := range items {
		s := string(v)
		if v[0] == '"' {
			if json.Unmarshal(v, &s) != nil {
				continue
			}
		}
		if t := ParseRetryAfter(s, now); t != nil {
			return t
		}
	}
	return nil
}

// UnwrapAPICallEnvelope operates only on a successful management response.
// A missing upstream retry date remains nil; the account coordinator supplies its fallback.
func UnwrapAPICallEnvelope(data []byte, now time.Time) (json.RawMessage, error) {
	var wire struct {
		Status                json.RawMessage `json:"status_code"`
		Alias                 json.RawMessage `json:"statusCode"`
		Header, Headers, Body json.RawMessage
	}
	err := &domain.CPAError{Kind: domain.InvalidResponse, Layer: domain.Upstream}
	if json.Unmarshal(data, &wire) != nil {
		return nil, err
	}
	status := envelopeStatus(firstAlias(wire.Status, wire.Alias))
	err.StatusCode = status
	if status == 0 {
		return nil, err
	}
	if status < 200 || status >= 300 {
		switch status {
		case 401, 403:
			err.Kind = domain.UpstreamUnauthorized
		case 429:
			err.Kind = domain.RateLimited
		default:
			err.Kind = domain.UpstreamFailure
		}
		err.RetryAt = envelopeRetry(firstAlias(wire.Header, wire.Headers), now)
		return nil, err
	}
	body := wire.Body
	if len(body) > 0 && body[0] == '"' {
		var text string
		if json.Unmarshal(body, &text) != nil {
			return nil, err
		}
		body = bytes.TrimSpace([]byte(text))
		if !json.Valid(body) {
			return nil, err
		}
	}
	if len(body) == 0 || body[0] != '{' && body[0] != '[' {
		return nil, err
	}
	return body, nil
}
