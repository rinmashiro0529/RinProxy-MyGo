package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

type GatewayService struct {
	mainAccess
	gateway *app.GatewayWorkspace
}

func NewGatewayService(g *app.GatewayWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) GatewayService {
	return GatewayService{
		mainAccess: mainAccess{page: p, handle: h},
		gateway:    g,
	}
}

func (s GatewayService) GetStatus(ctx context.Context) (app.GatewayStatusDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return app.GatewayStatusDTO{}, errCaller
	}
	return s.gateway.GetStatus(ctx)
}

func (s GatewayService) SetFlightRecorderEnabled(ctx context.Context, enabled bool) (app.GatewayStatusDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return app.GatewayStatusDTO{}, errCaller
	}
	return s.gateway.SetFlightRecorderEnabled(ctx, enabled)
}

func (s GatewayService) ShredFlightRecorder(ctx context.Context) (app.GatewayStatusDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return app.GatewayStatusDTO{}, errCaller
	}
	return s.gateway.ShredFlightRecorder(ctx)
}

func (s GatewayService) ListVirtualKeys(ctx context.Context) ([]app.VirtualKeyDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return nil, errCaller
	}
	return s.gateway.ListVirtualKeys(ctx)
}

func (s GatewayService) UpsertVirtualKey(ctx context.Context, req app.UpsertVirtualKeyRequest) (app.UpsertVirtualKeyResult, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return app.UpsertVirtualKeyResult{}, errCaller
	}
	return s.gateway.UpsertVirtualKey(ctx, req)
}

func (s GatewayService) ListRoutingRules(ctx context.Context) ([]app.RoutingRuleDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return nil, errCaller
	}
	return s.gateway.ListRoutingRules(ctx)
}

func (s GatewayService) UpsertRoutingRule(ctx context.Context, req app.UpsertRoutingRuleRequest) (app.RoutingRuleDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return app.RoutingRuleDTO{}, errCaller
	}
	return s.gateway.UpsertRoutingRule(ctx, req)
}

func (s GatewayService) DeleteRoutingRule(ctx context.Context, ruleID string) error {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return errCaller
	}
	return s.gateway.DeleteRoutingRule(ctx, ruleID)
}

func (s GatewayService) EvaluateRouteDryRun(ctx context.Context, req app.DryRunSpec) (app.DryRunEvaluationDTO, error) {
	if s.caller(ctx) == 0 || s.gateway == nil {
		return app.DryRunEvaluationDTO{}, errCaller
	}
	return s.gateway.EvaluateRouteDryRun(ctx, req)
}
