// Package cap implements bounded, read-only usage analytics for one accepted session.
package cap

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

var ErrQuery = errors.New("invalid_query")

type Range string

func parseRange(s string) (Range, int, error) {
	switch s {
	case "1800", "86400", "604800":
		n, _ := strconv.Atoi(s)
		return Range(s), n, nil
	}
	unit, digits, _ := strings.Cut(s, ":")
	max := map[string]int{"hours": 24, "days": 7, "months": 12}[unit]
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 || n > max || strconv.Itoa(n) != digits {
		return "", 0, ErrQuery
	}
	switch {
	case s == "hours:24":
		return "86400", 86400, nil
	case s == "days:7":
		return "604800", 604800, nil
	case unit == "hours":
		return Range(s), 3600 * n, nil
	case unit == "days":
		return Range(s), 86400 * n, nil
	default:
		return Range(s), n, nil
	}
}

func (r Range) Monthly() bool { return strings.HasPrefix(string(r), "months:") }
func (r Range) MarshalJSON() ([]byte, error) {
	c, _, err := parseRange(string(r))
	if err != nil {
		return nil, err
	}
	if strings.Contains(string(c), ":") {
		return json.Marshal(string(c))
	}
	return []byte(c), nil
}
func (r *Range) UnmarshalJSON(b []byte) error {
	s := string(b)
	if strings.HasPrefix(s, `"`) {
		if json.Unmarshal(b, &s) != nil || !strings.Contains(s, ":") {
			return ErrQuery
		}
	}
	v, _, err := parseRange(s)
	if err == nil {
		*r = v
	}
	return err
}

type Window struct {
	Range      Range
	Start, End time.Time
}

func NewWindow(choice string, now time.Time) (Window, error) {
	r, n, err := parseRange(choice)
	if err != nil {
		return Window{}, err
	}
	end := now.UTC().Truncate(time.Minute)
	start := end.Add(-time.Duration(n) * time.Second)
	if r.Monthly() {
		// Day zero of the following month determines the target month's actual last day.
		last := time.Date(end.Year(), end.Month()-time.Month(n)+1, 0, end.Hour(), end.Minute(), 0, 0, time.UTC)
		start = time.Date(last.Year(), last.Month(), min(end.Day(), last.Day()), end.Hour(), end.Minute(), 0, 0, time.UTC)
	}
	return Window{r, start, end}, nil
}
func (w Window) Coverage(retained string) string {
	t, err := time.Parse(time.RFC3339Nano, retained)
	switch {
	case err != nil:
		return "unknown"
	case !t.Before(w.End):
		return "noOverlap"
	case t.After(w.Start):
		return "partial"
	default:
		return "covered"
	}
}
