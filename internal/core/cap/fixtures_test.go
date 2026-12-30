package cap

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"cpa-quota-mygo/internal/core/domain"
)

type vector struct {
	ID, Suite, Response string
	Input               json.RawMessage
	Expect              struct {
		Outcome, Coverage, Start, End                 string
		CanonicalEncoding                             json.RawMessage
		DurationSeconds                               *int64
		IsCalendarMonthRange                          bool
		Projection                                    map[string]json.RawMessage
		Values, Sums                                  map[string]*string
		Completeness, StoppedBecause, GroupComparison string
		RequestedOffsets                              []int
		ItemCount                                     int
		KeptSequences                                 []*string
		KeptSequenceSummary                           struct {
			NonNullCount, NullCount, UniqueNonNullCount int
			First, Last                                 *string
		}
		Groups []goldenGroup
	}
}

func vectors(t *testing.T, file string, expected int, run func(*testing.T, vector)) {
	t.Helper()
	b, e := os.ReadFile(filepath.Join("../../../testdata/cap", file))
	if e != nil {
		t.Fatal(e)
	}
	var data struct {
		SchemaVersion int
		Cases         []vector
	}
	if e = json.Unmarshal(b, &data); e != nil || data.SchemaVersion != 1 || len(data.Cases) != expected {
		t.Fatal(file, len(data.Cases), e)
	}
	seen := map[string]bool{}
	for _, v := range data.Cases {
		if v.ID == "" || seen[v.ID] {
			t.Fatal("invalid fixture ID", v.ID)
		}
		seen[v.ID] = true
		t.Run(v.ID, func(t *testing.T) { run(t, v) })
	}
}
func TestGoldenWindows(t *testing.T) {
	vectors(t, "windows-and-retention-v1.json", 48, func(t *testing.T, v vector) {
		var in struct {
			Encoded, Range, RetainedSince json.RawMessage
			Now                           string
			Window                        struct{ Start, End time.Time }
		}
		if err := json.Unmarshal(v.Input, &in); err != nil {
			t.Fatal(err)
		}
		if v.Suite == "retentionCoverage" {
			w := Window{Start: in.Window.Start, End: in.Window.End}
			// A non-string retention token is not an epoch timestamp.
			raw := string(in.RetainedSince)
			if strings.HasPrefix(raw, `"`) {
				if err := json.Unmarshal(in.RetainedSince, &raw); err != nil {
					t.Fatal(err)
				}
			}
			if got := w.Coverage(raw); got != v.Expect.Coverage {
				t.Fatal(got, v.Expect.Coverage)
			}
			return
		}
		raw := in.Encoded
		now := time.Unix(0, 0)
		switch v.Suite {
		case "windowComputation":
			raw = in.Range
			var e error
			now, e = time.Parse(time.RFC3339Nano, in.Now)
			if e != nil {
				t.Fatal(e)
			}
		case "rangeCoding":
		default:
			t.Fatal(v.Suite)
		}
		var r Range
		err := json.Unmarshal(raw, &r)
		if v.Expect.Outcome == "reject" {
			if err == nil {
				t.Fatal("accepted", string(raw))
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(r)
		if err != nil || !bytes.Equal(encoded, v.Expect.CanonicalEncoding) || r.Monthly() != v.Expect.IsCalendarMonthRange {
			t.Fatal(string(encoded), err)
		}
		w, err := NewWindow(string(r), now)
		if err != nil {
			t.Fatal(err)
		}
		if d := v.Expect.DurationSeconds; d != nil && w.End.Sub(w.Start) != time.Duration(*d)*time.Second {
			t.Fatal(w)
		}
		if v.Suite == "windowComputation" && (w.Start.Format(time.RFC3339) != v.Expect.Start || w.End.Format(time.RFC3339) != v.Expect.End) {
			t.Fatal(w)
		}
	})
}

type goldenRate struct{ Tokens, Nanoseconds string }
type goldenKey struct {
	Provider, Model *string
	Stream          *bool
}
type goldenGroup struct {
	Key                                        goldenKey
	Counters                                   map[string]*string
	GenerationTps, EndToEndTps                 *goldenRate
	GenerationSampleCount, EndToEndSampleCount uint64
}

func projectedKey(r Row) goldenKey {
	var key goldenKey
	if s, ok := r.Text["provider"]; ok {
		key.Provider = &s
	}
	if s, ok := r.Text["model"]; ok {
		key.Model = &s
	}
	if b, ok := r.Flags["stream"]; ok {
		key.Stream = &b
	}
	return key
}
func checkRate(t *testing.T, r Row, name string, want *goldenRate, count uint64) {
	t.Helper()
	if r.Counts[name+"SampleCount"] != count {
		t.Fatal("wrong speed sample count", name, count, r.Counts)
	}
	got, ok := r.Numbers[name+"Tps"]
	if ok != (want != nil) {
		t.Fatal("wrong speed eligibility", name, ok, want)
	}
	if !ok {
		return
	}
	rat, ok := new(big.Rat).SetString(want.Tokens + "/" + want.Nanoseconds)
	if !ok {
		t.Fatal("bad rational")
	}
	expected, _ := rat.Mul(rat, big.NewRat(1e9, 1)).Float64()
	if got != expected {
		t.Fatal(name, got, expected)
	}
}
func TestGoldenSamples(t *testing.T) {
	vectors(t, "sampling-and-aggregation-v1.json", 53, func(t *testing.T, v vector) {
		var in struct {
			Window struct{ Start, End time.Time }
			Pages  []struct {
				WireBytes int
				Payload   json.RawMessage
			}
			Requests json.RawMessage
		}
		if err := json.Unmarshal(v.Input, &in); err != nil {
			t.Fatal(err)
		}
		switch v.Suite {
		case "sampling":
			var offsets []int
			client, _, _, q := clientFor(func(r *http.Request) (*http.Response, error) {
				i := len(offsets)
				if i >= len(in.Pages) {
					t.Fatal("unexpected next page", i)
				}
				params := r.URL.Query()
				if params.Get("start") != in.Window.Start.Format(time.RFC3339) || params.Get("end") != in.Window.End.Format(time.RFC3339) {
					t.Fatal("sampling window changed", params)
				}
				offset, err := strconv.Atoi(params.Get("offset"))
				if err != nil {
					t.Fatal(err)
				}
				offsets = append(offsets, offset)
				p := in.Pages[i]
				var buf bytes.Buffer
				if err := json.Compact(&buf, p.Payload); err != nil || buf.Len() > p.WireBytes {
					t.Fatal(err, buf.Len(), p.WireBytes)
				}
				return response(200, buf.String()+strings.Repeat(" ", p.WireBytes-buf.Len())), nil
			})
			q.Window = Window{Start: in.Window.Start, End: in.Window.End}
			got, err := client.Sample(t.Context(), q)
			if !reflect.DeepEqual(offsets, v.Expect.RequestedOffsets) {
				t.Fatal(offsets, v.Expect.RequestedOffsets)
			}
			if v.Expect.Outcome == "error" {
				var ce *domain.CPAError
				if !errors.As(err, &ce) || ce.Kind != domain.InvalidResponse {
					t.Fatal(err)
				}
				return
			}
			if err != nil || len(got.Items) != v.Expect.ItemCount || got.Completeness != v.Expect.Completeness {
				t.Fatal(err, len(got.Items), got.Completeness)
			}
			if got.Completeness == "truncated" && got.TruncatedReason != v.Expect.StoppedBecause {
				t.Fatal(got.TruncatedReason, v.Expect.StoppedBecause)
			}
			seqs := make([]*string, len(got.Items))
			unique := map[uint64]bool{}
			known := 0
			for i, r := range got.Items {
				if n, ok := r.Counts["sequence"]; ok {
					s := strconv.FormatUint(n, 10)
					seqs[i] = &s
					unique[n] = true
					known++
				}
			}
			s := v.Expect.KeptSequenceSummary
			if known != s.NonNullCount || len(seqs)-known != s.NullCount || len(unique) != s.UniqueNonNullCount {
				t.Fatal("sequence distribution")
			}
			if v.Expect.KeptSequences != nil && !reflect.DeepEqual(seqs, v.Expect.KeptSequences) {
				t.Fatal("wrong retained sequences")
			}
			if len(seqs) > 0 && (!reflect.DeepEqual(seqs[0], s.First) || !reflect.DeepEqual(seqs[len(seqs)-1], s.Last)) {
				t.Fatal("wrong sequence bounds")
			}
		case "aggregation":
			page, err := Decode(Requests, []byte(`{"total":0,"offset":0,"limit":500,"items":`+string(in.Requests)+`}`))
			if err != nil {
				t.Fatal(err)
			}
			rows := ByModel(page.Rows["items"], false)
			if len(rows) != len(v.Expect.Groups) {
				t.Fatal("group count", len(rows))
			}
			for i, want := range v.Expect.Groups {
				got := rows[i]
				if v.Expect.GroupComparison == "multiset" {
					for _, row := range rows {
						if reflect.DeepEqual(projectedKey(row), want.Key) {
							got = row
							break
						}
					}
				}
				if !reflect.DeepEqual(projectedKey(got), want.Key) {
					t.Fatal("group identity", got.Text, got.Flags)
				}
				checkCounts(t, got, want.Counters)
				checkRate(t, got, "generation", want.GenerationTps, want.GenerationSampleCount)
				checkRate(t, got, "endToEnd", want.EndToEndTps, want.EndToEndSampleCount)
			}
		default:
			t.Fatal(v.Suite)
		}
	})
}

func wireName(k string) string {
	var b strings.Builder
	for _, c := range k {
		if unicode.IsUpper(c) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}
func checkCounts(t *testing.T, row Row, want map[string]*string) {
	t.Helper()
	for key, value := range want {
		n, ok := row.Counts[wireName(key)]
		if ok != (value != nil) || ok && strconv.FormatUint(n, 10) != *value {
			t.Fatal(key, n, ok, value)
		}
	}
}
func checkProjection(t *testing.T, r Result, row Row, want map[string]json.RawMessage) {
	t.Helper()
	for key, b := range want {
		w := wireName(key)
		switch key {
		case "summary", "amounts", "counters":
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(b, &fields); err != nil {
				t.Fatal(err)
			}
			child := row
			if key == "summary" {
				if r.Summary == nil {
					t.Fatal("missing summary")
				}
				child = *r.Summary
			}
			checkProjection(t, r, child, fields)
		case "items", "models", "series", "modelSeries", "missingPrices":
			var a []map[string]json.RawMessage
			if err := json.Unmarshal(b, &a); err != nil {
				t.Fatal(err)
			}
			rows, ok := r.Rows[w]
			if !ok || len(rows) != len(a) {
				t.Fatal(key, len(rows), len(a))
			}
			for i, f := range a {
				checkProjection(t, r, rows[i], f)
			}
		case "sources":
			var a []string
			if err := json.Unmarshal(b, &a); err != nil || !reflect.DeepEqual(a, r.Sources) {
				t.Fatal(a, r.Sources, err)
			}
		default:
			var got any
			if n, ok := row.Counts[w]; ok {
				d := strconv.FormatUint(n, 10)
				if b[0] == '"' {
					got = d
				} else {
					got = json.Number(d)
				}
			} else if s, ok := row.Text[w]; ok {
				got = s
			} else if f, ok := row.Numbers[w]; ok {
				got = f
			} else if f, ok := row.Flags[w]; ok {
				got = f
			} else if w == "failure_status" {
				got = row.FailureStatus
			}
			wire, err := json.Marshal(got)
			if err != nil || !bytes.Equal(wire, b) {
				t.Fatal(key, string(wire), string(b), err)
			}
		}
	}
}
func TestGoldenWire(t *testing.T) {
	vectors(t, "wire-and-uint64-v1.json", 42, func(t *testing.T, v vector) {
		var in struct{ Object, Rows json.RawMessage }
		if err := json.Unmarshal(v.Input, &in); err != nil {
			t.Fatal(err)
		}
		res, body := Resource(v.Response), v.Input
		switch v.Suite {
		case "wireDTO":
			if res == "managementStats" {
				res = Stats
			}
		case "uint64Wire":
			res = Requests
			body = []byte(`{"total":1,"offset":0,"limit":1,"items":[` + string(in.Object) + `]}`)
		case "counterSum":
			res = Groups
			body = []byte(`{"schema_version":1,"generated_at":"","range":"custom","total":2,"items":` + string(in.Rows) + `}`)
		default:
			t.Fatal(v.Suite)
		}
		r, err := Decode(res, body)
		if v.Expect.Outcome == "reject" {
			var ce *domain.CPAError
			if !errors.As(err, &ce) || ce.Kind != domain.InvalidResponse {
				t.Fatal("wanted invalidResponse", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		switch v.Suite {
		case "wireDTO":
			checkProjection(t, r, r.Meta, v.Expect.Projection)
		case "uint64Wire":
			checkCounts(t, r.Rows["items"][0], v.Expect.Values)
		case "counterSum":
			checkCounts(t, ByModel(r.Rows["items"], true)[0], v.Expect.Sums)
		}
	})
}
