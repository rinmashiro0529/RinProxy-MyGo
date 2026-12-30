package cap

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

var validBodies = map[Resource]string{
	Stats:    `{"summary":{}}`,
	Initial:  `{"schema_version":2,"generated_at":"now","range":"custom","last_used":"","bucket_seconds":60,"summary":{},"models":[],"series":[],"sources":[]}`,
	Trends:   `{"schema_version":2,"generated_at":"now","range":"custom","bucket_seconds":60,"model_series":[]}`,
	Groups:   `{"schema_version":2,"generated_at":"now","range":"custom","total":1,"items":[{}]}`,
	Costs:    `{"schema_version":2,"generated_at":"now","range":"custom","currency":"USD","estimate_basis":"catalog","price_book_revision":1,"summary":{},"models":[{"model":"m","provider":"p"}],"series":[],"missing_prices":[{"model":"m","provider":"p","requests":42}]}`,
	Requests: `{"total":1,"offset":0,"limit":500,"items":[{}]}`,
}

func TestWireRequiredAndNullable(t *testing.T) {
	for resource, body := range validBodies {
		t.Run(string(resource), func(t *testing.T) {
			if _, err := Decode(resource, []byte(body)); err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			_ = json.Unmarshal([]byte(body), &fields)
			for k, v := range fields {
				for _, missing := range []bool{true, false} {
					if missing {
						delete(fields, k)
					} else {
						fields[k] = json.RawMessage("null")
					}
					b, _ := json.Marshal(fields)
					if _, err := Decode(resource, b); err == nil {
						t.Fatal("accepted missing/null", k)
					}
				}
				fields[k] = v
			}
		})
	}
	for _, field := range []string{"provider", "model", "requests"} {
		for _, item := range []string{"models", "series", "missing_prices"} {
			if field == "requests" && item != "missing_prices" {
				continue
			}
			var o object
			_ = json.Unmarshal([]byte(validBodies[Costs]), &o)
			for _, val := range []string{"missing", "null"} {
				row := object{"provider": []byte(`"p"`), "model": []byte(`"m"`), "requests": []byte(`1`)}
				delete(row, field)
				if val == "null" {
					row[field] = []byte("null")
				}
				o[item], _ = json.Marshal([]object{row})
				b, _ := json.Marshal(o)
				if _, err := Decode(Costs, b); err == nil {
					t.Fatal("accepted", item, field, val)
				}
			}
		}
	}
	for resource, body := range map[Resource]string{Initial: strings.Replace(validBodies[Initial], `"sources":[]`, `"sources":[null]`, 1), Groups: strings.Replace(validBodies[Groups], `[{}]`, `[null]`, 1), Stats: `{"summary":{},"series":"wrong"}`, Requests: `{"total":1,"offset":0,"limit":1,"items":[{"failed":"false"}]}`} {
		if _, err := Decode(resource, []byte(body)); err == nil {
			t.Fatal("accepted bad type", resource)
		}
	}
	r, err := Decode(Stats, []byte(`{"summary":{"requests":null},"groups":null,"sources":null}`))
	if err != nil || r.Summary.Counts != nil || r.Sources != nil {
		t.Fatal(r, err)
	}
}
func TestUnsignedTokens(t *testing.T) {
	if _, err := Decode(Stats, []byte(`{"summary":{"requests":-1,"requests":0}}`)); err == nil {
		t.Fatal("duplicate name hid an invalid counter")
	}
	for _, field := range []string{"sequence", "input_tokens", "ttft_ns"} {
		decode := func(token string) (Result, error) {
			return Decode(Requests, []byte(strings.Replace(validBodies[Requests], "[{}]", `[{"`+field+`":`+token+`}]`, 1)))
		}
		for _, s := range []string{"-0", "-1", "0.0", "1e0", "18446744073709551616", `"42"`, "true", "{}"} {
			if _, e := decode(s); e == nil {
				t.Fatal(field, s)
			}
		}
		r, e := decode("18446744073709551615")
		if e != nil || r.Rows["items"][0].Counts[field] != math.MaxUint64 {
			t.Fatal(r, e)
		}
	}
}
