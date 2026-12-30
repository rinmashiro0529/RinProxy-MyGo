package domain

import (
	"math"
	"time"
)

// RemainingFraction clamps only the display value, not the underlying usage.
func (w QuotaWindow) RemainingFraction() *float64 {
	if w.UsedFraction == nil {
		return nil
	}
	u := *w.UsedFraction
	if u < 0 || math.IsNaN(u) || math.IsInf(u, 0) {
		return nil
	}
	r := max(0, 1-u)
	return &r
}
func (s *QuotaSnapshot) ObservationTime() *time.Time {
	if s == nil {
		return nil
	}
	if s.ObservedAt != nil {
		return s.ObservedAt
	}
	if s.Source == Live {
		return s.FetchedAt
	}
	return nil
}
func (s *QuotaSnapshot) IsStale(now time.Time) bool {
	t := s.ObservationTime()
	if t == nil {
		return true
	}
	age := now.Sub(*t)
	return age < -time.Minute || age >= 5*time.Minute
}
