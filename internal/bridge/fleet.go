package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

type FleetService struct {
	mainAccess
	fleet *app.FleetWorkspace
}

func NewFleetService(f *app.FleetWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) FleetService {
	return FleetService{
		mainAccess: mainAccess{page: p, handle: h},
		fleet:      f,
	}
}

func (s FleetService) ListNodes(ctx context.Context) ([]app.FleetNodeDTO, error) {
	if s.caller(ctx) == 0 || s.fleet == nil {
		return nil, errCaller
	}
	return s.fleet.ListNodes(ctx)
}

func (s FleetService) ListDesiredChanges(ctx context.Context, nodeID string) ([]app.DesiredChangeDTO, error) {
	if s.caller(ctx) == 0 || s.fleet == nil {
		return nil, errCaller
	}
	return s.fleet.ListDesiredChanges(ctx, nodeID)
}

func (s FleetService) PromptConfirmDistribute(ctx context.Context, req app.DistributeCredentialRefRequest) (app.ConfirmPromptResult, error) {
	owner := s.caller(ctx)
	if owner == 0 || s.fleet == nil {
		return app.ConfirmPromptResult{}, errCaller
	}
	return s.fleet.PromptConfirmDistribute(ctx, owner, req)
}

func (s FleetService) DistributeCredentialByRef(ctx context.Context, req app.DistributeCredentialRefRequest) (app.DistributeCredentialResult, error) {
	owner := s.caller(ctx)
	if owner == 0 || s.fleet == nil {
		return app.DistributeCredentialResult{}, errCaller
	}
	return s.fleet.DistributeCredentialByRef(ctx, owner, req)
}
