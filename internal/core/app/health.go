package app

import (
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type Health struct {
	now func() time.Time
}

func NewHealth(now func() time.Time) Health { return Health{now: now} }

func (h Health) Info() domain.HealthInfo {
	return domain.HealthInfo{Status: "ready", CheckedAt: h.now().UTC().Format(time.RFC3339Nano)}
}
