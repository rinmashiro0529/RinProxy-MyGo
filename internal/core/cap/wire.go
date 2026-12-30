package cap

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"math"
	"strconv"
	"strings"

	"cpa-quota-mygo/internal/core/domain"
)

type Resource string

const (
	Stats    Resource = "stats"
	Initial  Resource = "initial"
	Trends   Resource = "trends"
	Groups   Resource = "groups"
	Costs    Resource = "costs"
	Requests Resource = "requests"
	Sample   Resource = "sample"
)

// The plugin flattens counters and dimensions into the same row. Only fields
// declared by the resource's schema enter these maps; absence is not zero.
type Row struct {
	Text          map[string]string
	Counts        map[string]uint64
	Flags         map[string]bool
	Numbers       map[string]float64
	FailureStatus *int64
}
type Result struct {
	Meta                          Row
	Summary                       *Row
	Rows                          map[string][]Row
	Sources                       []string
	Completeness, TruncatedReason string
}
type fields struct{ text, counts, flags, numbers, required string }

const (
	tokens       = "input_tokens output_tokens reasoning_tokens cached_tokens cache_read_tokens cache_creation_tokens total_tokens"
	counters     = "requests failed_requests " + tokens + " total_latency_ns total_ttft_ns latency_samples ttft_samples"
	dimensions   = "provider model executor_type alias source auth_type service_tier reasoning_effort"
	amountCounts = "requests priced_requests unpriced_requests"
	amounts      = "input_usd output_usd cache_read_usd cache_creation_usd total_usd"
)

var (
	statFields    = fields{text: dimensions + " hour", counts: counters + " average_latency_ns average_ttft_ns"}
	requestFields = fields{text: dimensions + " time result", counts: "sequence requests failed_requests " + tokens + " latency_ns ttft_ns generation_ns", flags: "stream failed cache_hit", numbers: "tps end_to_end_tps"}
	costFields    = fields{text: "provider model hour", counts: amountCounts, numbers: amounts, required: "provider model"}
	missingFields = fields{text: "provider model", counts: "requests", required: "provider model requests"}
)

type schema struct {
	meta    fields
	summary *fields
	rows    map[string]fields
	sources bool
}

var schemas = map[Resource]schema{
	Stats:    {fields{text: "generated_at range retained_since last_used", counts: "schema_version", required: "summary"}, &fields{counts: counters}, map[string]fields{"groups": statFields, "series": statFields, "model_series": statFields}, true},
	Initial:  {fields{text: "generated_at range retained_since last_used", counts: "schema_version bucket_seconds", required: "schema_version generated_at range last_used bucket_seconds summary models series sources"}, &fields{counts: counters}, map[string]fields{"models": statFields, "series": statFields}, true},
	Trends:   {meta: fields{text: "generated_at range", counts: "schema_version bucket_seconds", required: "schema_version generated_at range bucket_seconds model_series"}, rows: map[string]fields{"model_series": statFields}},
	Groups:   {meta: fields{text: "generated_at range", counts: "schema_version total", required: "schema_version generated_at range total items"}, rows: map[string]fields{"items": statFields}},
	Costs:    {meta: fields{text: "generated_at range currency estimate_basis", counts: "schema_version price_book_revision", required: "schema_version generated_at range currency estimate_basis price_book_revision summary models series missing_prices"}, summary: &fields{counts: amountCounts, numbers: amounts}, rows: map[string]fields{"models": costFields, "series": costFields, "missing_prices": missingFields}},
	Requests: {meta: fields{text: "generated_at range", counts: "price_book_revision total offset limit", required: "total offset limit items"}, rows: map[string]fields{"items": requestFields}},
}

func invalid() error {
	return &domain.CPAError{Kind: domain.InvalidResponse, Layer: domain.CAPResource}
}

type object map[string]jsontext.Value

func present(b jsontext.Value) bool { return len(b) > 0 && !bytes.Equal(b, []byte("null")) }

func unsigned(s string) (uint64, error) {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return 0, invalid()
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, invalid()
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, invalid()
	}
	return n, nil
}
func values[T any](o object, names string, parse func(jsontext.Value) (T, error)) (map[string]T, error) {
	var out map[string]T
	for k := range strings.FieldsSeq(names) {
		if b := o[k]; present(b) {
			v, err := parse(b)
			if err != nil {
				return nil, invalid()
			}
			if out == nil {
				out = make(map[string]T)
			}
			out[k] = v
		}
	}
	return out, nil
}
func scalar[T any](b jsontext.Value) (T, error) {
	var v T
	err := json.Unmarshal(b, &v)
	return v, err
}
func decodeRow(o object, f fields) (Row, error) {
	if o == nil {
		return Row{}, invalid()
	}
	for k := range strings.FieldsSeq(f.required) {
		if !present(o[k]) {
			return Row{}, invalid()
		}
	}
	var r Row
	var err error
	if r.Text, err = values(o, f.text, scalar[string]); err != nil {
		return Row{}, err
	}
	if r.Counts, err = values(o, f.counts, func(b jsontext.Value) (uint64, error) { return unsigned(string(b)) }); err != nil {
		return Row{}, err
	}
	if r.Counts["schema_version"] > math.MaxUint32 {
		return Row{}, invalid()
	}
	if r.Flags, err = values(o, f.flags, scalar[bool]); err != nil {
		return Row{}, err
	}
	if r.Numbers, err = values(o, f.numbers, scalar[float64]); err != nil {
		return Row{}, err
	}
	if f == requestFields && present(o["failure_status"]) {
		n, err := scalar[int64](o["failure_status"])
		if err != nil {
			return Row{}, invalid()
		}
		r.FailureStatus = &n
	}
	return r, nil
}
func Decode(resource Resource, b []byte) (Result, error) {
	s, ok := schemas[resource]
	if !ok {
		return Result{}, ErrQuery
	}
	var o object
	if json.Unmarshal(b, &o) != nil {
		return Result{}, invalid()
	}
	meta, err := decodeRow(o, s.meta)
	if err != nil {
		return Result{}, err
	}
	out := Result{Meta: meta, Rows: make(map[string][]Row)}
	if s.summary != nil && present(o["summary"]) {
		obj, err := scalar[object](o["summary"])
		if err != nil {
			return Result{}, invalid()
		}
		row, err := decodeRow(obj, *s.summary)
		if err != nil {
			return Result{}, err
		}
		out.Summary = &row
	}
	for key, f := range s.rows {
		if !present(o[key]) {
			continue
		}
		items, err := scalar[[]object](o[key])
		if err != nil {
			return Result{}, invalid()
		}
		rows := make([]Row, 0, len(items))
		for _, obj := range items {
			row, err := decodeRow(obj, f)
			if err != nil {
				return Result{}, err
			}
			rows = append(rows, row)
		}
		out.Rows[key] = rows
	}
	if s.sources && present(o["sources"]) {
		items, err := scalar[[]*string](o["sources"])
		if err != nil {
			return Result{}, invalid()
		}
		out.Sources = make([]string, 0, len(items))
		for _, v := range items {
			if v == nil {
				return Result{}, invalid()
			}
			out.Sources = append(out.Sources, *v)
		}
	}
	return out, nil
}
