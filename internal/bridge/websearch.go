package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"github.com/egoist/mygo"
)

type WebSearchService struct {
	mainAccess
	ws *app.WebSearchWorkspace
}

func NewWebSearchService(ws *app.WebSearchWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) WebSearchService {
	return WebSearchService{mainAccess{page: p, handle: h}, ws}
}

func (s WebSearchService) ListProviders(ctx context.Context) ([]app.WebSearchProviderDTO, error) {
	o := s.caller(ctx)
	if o == 0 {
		return nil, errCaller
	}
	return s.ws.ListProviders(), nil
}

func (s WebSearchService) GetConfig(ctx context.Context) (app.WebSearchConfigDTO, error) {
	o := s.caller(ctx)
	if o == 0 {
		return app.WebSearchConfigDTO{}, errCaller
	}
	return s.ws.GetConfig(ctx)
}

func (s WebSearchService) SaveConfig(ctx context.Context, req app.SaveWebSearchConfigRequest) (app.WebSearchConfigDTO, error) {
	o := s.caller(ctx)
	if o == 0 {
		return app.WebSearchConfigDTO{}, errCaller
	}
	return s.ws.SaveConfig(ctx, req)
}

func (s WebSearchService) PromptKey(ctx context.Context, providerId string) (ports.SecretInputResult, error) {
	o := s.caller(ctx)
	if o == 0 {
		return ports.SecretInputResult{}, errCaller
	}
	return s.ws.PromptKey(ctx, o, providerId)
}

func (s WebSearchService) SaveKey(ctx context.Context, providerId, handleId string) (app.WebSearchProviderDTO, error) {
	o := s.caller(ctx)
	if o == 0 {
		return app.WebSearchProviderDTO{}, errCaller
	}
	return s.ws.SaveKey(o, providerId, handleId)
}

func (s WebSearchService) ClearKey(ctx context.Context, providerId string) (app.WebSearchProviderDTO, error) {
	o := s.caller(ctx)
	if o == 0 {
		return app.WebSearchProviderDTO{}, errCaller
	}
	return s.ws.ClearKey(providerId)
}

func (s WebSearchService) TestProvider(ctx context.Context, providerId string) (app.WebSearchTestResultDTO, error) {
	o := s.caller(ctx)
	if o == 0 {
		return app.WebSearchTestResultDTO{}, errCaller
	}
	return s.ws.TestProvider(ctx, providerId)
}
