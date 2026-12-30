// Package quota implements connection-scoped, read-only CPA inventory and quota readers.
package quota

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type raw = json.RawMessage
type object map[string]raw

func local(kind domain.ErrorKind) *domain.CPAError {
	return &domain.CPAError{Kind: kind, Layer: domain.Local}
}
func invalid() error { return local(domain.InvalidResponse) }
func obj(v raw) object {
	var o object
	if json.Unmarshal(v, &o) != nil {
		return nil
	}
	return o
}
func array(v raw) []raw {
	var a []raw
	if json.Unmarshal(v, &a) != nil {
		return nil
	}
	return a
}
func missing(v raw) bool { return len(v) == 0 || bytes.Equal(v, []byte("null")) }
func (o object) get(keys ...string) raw {
	for _, k := range keys {
		if !missing(o[k]) {
			return o[k]
		}
	}
	return nil
}
func text(v raw) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}
func (o object) str(keys ...string) string {
	for _, k := range keys {
		if s := text(o[k]); strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
func scalar(v raw) string {
	if len(v) > 0 && v[0] == '"' {
		return strings.TrimSpace(text(v))
	}
	return string(v)
}
func number(v raw) *float64 {
	n, e := strconv.ParseFloat(scalar(v), 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return &n
}
func boolean(v raw) *bool {
	switch strings.ToLower(scalar(v)) {
	case "true", "1":
		return ptr(true)
	case "false", "0":
		return ptr(false)
	}
	return nil
}
func ptr[T any](v T) *T { return &v }
func duration(v raw, scale float64) *int64 {
	if n := number(v); n != nil {
		s := *n * scale
		if s > 0 && s < math.Exp2(63) && math.Trunc(s) == s {
			return ptr(int64(s))
		}
	}
	return nil
}
func timestamp(v raw) *time.Time {
	if t, e := time.Parse(time.RFC3339Nano, text(v)); e == nil {
		return ptr(t.UTC())
	}
	if n := number(v); n != nil && *n >= -62135596800 && *n < 253402300800 {
		s, f := math.Modf(*n)
		return ptr(time.Unix(int64(s), int64(f*1e9)).UTC())
	}
	return nil
}
func reset(abs, rel raw, base time.Time) *time.Time {
	if t := timestamp(abs); t != nil {
		return t
	}
	if n := number(rel); n != nil && *n >= 0 && *n < float64(math.MaxInt64)/1e9 {
		return ptr(base.Add(time.Duration(*n * 1e9)))
	}
	return nil
}
func percent(v raw) *float64 {
	if n := number(v); n != nil && *n >= 0 {
		return ptr(*n / 100)
	}
	return nil
}
func collection(o object, k string) ([]raw, error) {
	if missing(o[k]) {
		return nil, nil
	}
	a := array(o[k])
	if a == nil {
		return nil, invalid()
	}
	return a, nil
}
func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
func slug(s string) string {
	parts := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') })
	return strings.Join(parts, "-")
}
