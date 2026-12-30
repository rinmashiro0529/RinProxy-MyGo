package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"github.com/egoist/mygo"
)

type MCPService struct {
	mainAccess
	mcp *app.MCPWorkspace
}

func NewMCPService(m *app.MCPWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) MCPService {
	return MCPService{
		mainAccess: mainAccess{page: p, handle: h},
		mcp:        m,
	}
}

func (s MCPService) ListServers(ctx context.Context) ([]app.MCPServerDTO, error) {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return nil, errCaller
	}
	return s.mcp.ListServers(ctx)
}

func (s MCPService) PromptConfirmStdioServer(ctx context.Context, req app.UpsertStdioServerRequest) (app.ConfirmPromptResult, error) {
	owner := s.caller(ctx)
	if owner == 0 || s.mcp == nil {
		return app.ConfirmPromptResult{}, errCaller
	}
	return s.mcp.PromptConfirmStdioServer(ctx, owner, req)
}

func (s MCPService) UpsertStdioServer(ctx context.Context, req app.UpsertStdioServerRequest) (app.MCPServerDTO, error) {
	owner := s.caller(ctx)
	if owner == 0 || s.mcp == nil {
		return app.MCPServerDTO{}, errCaller
	}
	return s.mcp.UpsertStdioServer(ctx, owner, req)
}

func (s MCPService) UpsertHTTPServer(ctx context.Context, req app.UpsertHTTPServerRequest) (app.MCPServerDTO, error) {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return app.MCPServerDTO{}, errCaller
	}
	return s.mcp.UpsertHTTPServer(ctx, req)
}

func (s MCPService) DeleteServer(ctx context.Context, serverId string) error {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return errCaller
	}
	return s.mcp.DeleteServer(ctx, serverId)
}

func (s MCPService) PromptMCPSecret(ctx context.Context, secretRef string) (ports.SecretInputResult, error) {
	owner := s.caller(ctx)
	if owner == 0 || s.mcp == nil {
		return ports.SecretInputResult{}, errCaller
	}
	return s.mcp.PromptMCPSecret(ctx, owner, secretRef)
}

func (s MCPService) SaveMCPSecret(ctx context.Context, secretRef, handleId string) error {
	owner := s.caller(ctx)
	if owner == 0 || s.mcp == nil {
		return errCaller
	}
	return s.mcp.SaveMCPSecret(owner, secretRef, handleId)
}

func (s MCPService) DeleteMCPSecret(ctx context.Context, secretRef string) error {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return errCaller
	}
	return s.mcp.DeleteMCPSecret(secretRef)
}

func (s MCPService) ListPendingApprovals(ctx context.Context) ([]app.MCPPendingApprovalDTO, error) {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return nil, errCaller
	}
	return s.mcp.ListPendingApprovals()
}

func (s MCPService) ResolveApproval(ctx context.Context, req app.ResolveMCPApprovalRequest) (app.MCPPendingApprovalDTO, error) {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return app.MCPPendingApprovalDTO{}, errCaller
	}
	return s.mcp.ResolveApproval(req)
}

func (s MCPService) WatchPendingApprovals(ctx context.Context, ch *mygo.Channel[[]app.MCPPendingApprovalDTO]) error {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return errCaller
	}
	return watchSnapshots(ctx, ch, func() ([]app.MCPPendingApprovalDTO, <-chan struct{}, <-chan struct{}) {
		list, changed, err := s.mcp.WatchPendingApprovals()
		if err != nil {
			closed := make(chan struct{})
			return []app.MCPPendingApprovalDTO{}, closed, nil
		}
		return list, changed, nil
	})
}

func (s MCPService) ListActiveLeases(ctx context.Context) ([]app.MCPLeaseDTO, error) {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return nil, errCaller
	}
	return s.mcp.ListActiveLeases()
}

func (s MCPService) RevokeAllLeases(ctx context.Context) (app.MCPRevokeLeasesResult, error) {
	if s.caller(ctx) == 0 || s.mcp == nil {
		return app.MCPRevokeLeasesResult{}, errCaller
	}
	return s.mcp.RevokeAllLeases()
}

func (s MCPService) PromptAndGrantSubKeyLease(ctx context.Context, req app.GrantSubKeyLeaseRequest) (app.MCPLeaseDTO, error) {
	owner := s.caller(ctx)
	if owner == 0 || s.mcp == nil {
		return app.MCPLeaseDTO{}, errCaller
	}
	return s.mcp.PromptAndGrantSubKeyLease(ctx, owner, req)
}
