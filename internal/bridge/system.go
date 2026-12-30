package bridge

import (
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/domain"
)

// SystemService exposes only local, non-identifying health information.
type SystemService struct{ health app.Health }

func NewSystemService(health app.Health) SystemService { return SystemService{health: health} }

func (s SystemService) Health() domain.HealthInfo { return s.health.Info() }
