package cap

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCalendarSelectionAndRetention(t *testing.T) {
	now := time.Date(2024, 2, 29, 12, 5, 59, 999, time.UTC)
	y, err := NewWindow("months:12", now)
	if err != nil || y.Start.Format(time.RFC3339) != "2023-02-28T12:05:00Z" {
		t.Fatal(y, err)
	}
	for s, want := range map[string]time.Duration{"1800": 30 * time.Minute, "hours:23": 23 * time.Hour, "days:6": 144 * time.Hour, "604800": 168 * time.Hour} {
		w, err := NewWindow(s, now)
		if err != nil || w.End.Sub(w.Start) != want {
			t.Fatal(w, err)
		}
	}
	for _, pair := range [][2]string{{"2026-03-31", "2026-02-28"}, {"2024-03-31", "2024-02-29"}} {
		now, _ := time.Parse(time.RFC3339, pair[0]+"T16:25:59.99+02:00")
		w, err := NewWindow("months:1", now)
		if err != nil || w.Start.Format(time.RFC3339) != pair[1]+"T14:25:00Z" || w.End.Format(time.RFC3339) != pair[0]+"T14:25:00Z" {
			t.Fatal(w, err)
		}
		for input, want := range map[string]string{"": "unknown", "bad": "unknown", w.End.Format(time.RFC3339): "noOverlap", w.End.Add(time.Minute).Format(time.RFC3339): "noOverlap", w.Start.Format(time.RFC3339): "covered", w.Start.Add(time.Second).Format(time.RFC3339): "partial"} {
			if got := w.Coverage(input); got != want {
				t.Fatal(input, got, want)
			}
		}
	}
	for raw, want := range map[string]string{`1800`: `1800`, `"hours:24"`: `86400`, `"days:7"`: `604800`, `"days:1"`: `"days:1"`, `"months:12"`: `"months:12"`} {
		var r Range
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(r)
		if err != nil || string(b) != want {
			t.Fatal(raw, string(b), err)
		}
	}
	for _, raw := range []string{`3600`, `"1800"`, `"days:8"`, `"hours:0"`, `"months:13"`, `"hours:01"`, `1800.0`, `null`} {
		var r Range
		if json.Unmarshal([]byte(raw), &r) == nil {
			t.Fatal("accepted", raw)
		}
	}
}
