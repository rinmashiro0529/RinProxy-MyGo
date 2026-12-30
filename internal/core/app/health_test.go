package app_test

import (
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/domain"
)

func TestHealthInfoUsesCurrentUTCTime(t *testing.T) {
	now := time.Date(2026, 1, 1, 2, 3, 4, 0, time.FixedZone("UTC+8", 8*60*60))
	h := app.NewHealth(func() time.Time { return now })
	for _, stamp := range []string{"2025-12-31T18:03:04Z", "2025-12-31T18:03:05Z"} {
		if got, want := h.Info(), (domain.HealthInfo{Status: "ready", CheckedAt: stamp}); got != want {
			t.Fatalf("Info() = %+v; want %+v", got, want)
		}
		now = now.Add(time.Second)
	}
}
