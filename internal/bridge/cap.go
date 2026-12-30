package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/cap"
	"github.com/egoist/mygo"
)

type CAPService struct{ mainAccess }

func NewCAPService(w *app.Workspace, p *atomic.Pointer[mygo.Page], h func() uintptr) CAPService {
	return CAPService{mainAccess{w, p, h}}
}
func (s CAPService) GetSnapshot(ctx context.Context) app.CAPWorkspaceSnapshot {
	if s.caller(ctx) == 0 {
		return app.CAPWorkspaceSnapshot{}
	}
	v, _, _ := s.w.CAPWatch()
	return v
}
func (s CAPService) SetAccessMode(ctx context.Context, mode string) (app.CAPWorkspaceSnapshot, error) {
	if s.caller(ctx) == 0 {
		return app.CAPWorkspaceSnapshot{}, errCaller
	}
	return s.w.CAPAccess(mode)
}
func (s CAPService) LoadOverview(ctx context.Context, req app.CAPQueryRequest) (OperationReceipt, error) {
	if s.caller(ctx) == 0 {
		return OperationReceipt{}, errCaller
	}
	r, e := s.w.CAPOverview(req)
	return OperationReceipt(r), e
}
func (s CAPService) LoadGroupsPage(ctx context.Context, req app.CAPPageRequest) (OperationReceipt, error) {
	if s.caller(ctx) == 0 {
		return OperationReceipt{}, errCaller
	}
	r, e := s.w.CAPPage(cap.Groups, req)
	return OperationReceipt(r), e
}
func (s CAPService) LoadRequestsPage(ctx context.Context, req app.CAPPageRequest) (OperationReceipt, error) {
	if s.caller(ctx) == 0 {
		return OperationReceipt{}, errCaller
	}
	r, e := s.w.CAPPage(cap.Requests, req)
	return OperationReceipt(r), e
}
func (s CAPService) RetryResource(ctx context.Context, resource string) (OperationReceipt, error) {
	if s.caller(ctx) == 0 {
		return OperationReceipt{}, errCaller
	}
	r, e := s.w.CAPRetry(resource)
	return OperationReceipt(r), e
}
func (s CAPService) CancelOperation(ctx context.Context, epoch string, operationId string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	s.w.CAPCancel(epoch, operationId)
	return nil
}
func (s CAPService) Watch(ctx context.Context, ch *mygo.Channel[app.CAPWorkspaceSnapshot]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, ch, s.w.CAPWatch)
}
