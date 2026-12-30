package bridge

import (
	"context"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/ports"
	"errors"
	"github.com/egoist/mygo"
	"sync/atomic"
	"time"
)

type mainAccess struct {
	w      *app.Workspace
	page   *atomic.Pointer[mygo.Page]
	handle func() uintptr
}

func (a mainAccess) caller(ctx context.Context) uintptr {
	p := mygo.CallerPage(ctx)
	if p == nil || p != a.page.Load() {
		return 0
	}
	return a.handle()
}

type ConnectionService struct{ mainAccess }
type QuotaService struct{ mainAccess }

func NewConnectionService(w *app.Workspace, p *atomic.Pointer[mygo.Page], h func() uintptr) ConnectionService {
	return ConnectionService{mainAccess{w, p, h}}
}
func NewQuotaService(w *app.Workspace, p *atomic.Pointer[mygo.Page], h func() uintptr) QuotaService {
	return QuotaService{mainAccess{w, p, h}}
}

type ConnectionReceipt struct {
	Epoch       string `json:"epoch"`
	OperationID string `json:"operationId"`
	IntentID    string `json:"intentId"`
}
type OperationReceipt struct {
	Epoch       string `json:"epoch"`
	OperationID string `json:"operationId"`
}
type ConnectionEvent struct {
	Version     int                           `json:"version"`
	Epoch       string                        `json:"epoch"`
	OperationID string                        `json:"operationId"`
	Seq         string                        `json:"seq"`
	Kind        string                        `json:"kind"`
	Payload     connection.ConnectionSnapshot `json:"payload"`
}

func (s ConnectionService) GetSnapshot(ctx context.Context) connection.ConnectionSnapshot {
	if s.caller(ctx) == 0 {
		return connection.ConnectionSnapshot{}
	}
	v, _ := s.w.Sessions.Watch()
	return v
}
func (s ConnectionService) PromptManagementKey(ctx context.Context, serverAddress string) (ports.SecretInputResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return ports.SecretInputResult{}, errCaller
	}
	return s.w.Prompt(ctx, owner, serverAddress)
}
func (s ConnectionService) Connect(ctx context.Context, req app.ConnectRequest) (ConnectionReceipt, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return ConnectionReceipt{}, errCaller
	}
	r, e := s.w.Connect(owner, req)
	return ConnectionReceipt{r.Epoch, r.OperationID, r.OperationID}, e
}
func (s ConnectionService) CancelConnect(ctx context.Context, intentId string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	s.w.Sessions.Cancel(intentId)
	return nil
}
func (s ConnectionService) ForgetConnection(ctx context.Context) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return s.w.Sessions.Forget()
}
func (s ConnectionService) RestoreSaved(ctx context.Context) (connection.ConnectionSnapshot, error) {
	if s.caller(ctx) == 0 {
		return connection.ConnectionSnapshot{}, errCaller
	}
	return s.w.Sessions.Restore()
}

// Watches send replaceable full snapshots, never replay side effects. No queue
// accumulates on a slow page. Closing or timing out a subscription stops only it.
func watchSnapshots[T any](ctx context.Context, ch *mygo.Channel[T], read func() (T, <-chan struct{}, <-chan struct{})) error {
	if ch == nil {
		return errors.New("invalid_channel")
	}
	return sendSnapshots(ctx, ch, read, 2*time.Second)
}

type snapshotSink[T any] interface {
	Send(T) error
	Close()
}

func sendSnapshots[T any](ctx context.Context, ch snapshotSink[T], read func() (T, <-chan struct{}, <-chan struct{}), deadline time.Duration) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		v, a, b := read()
		t := time.AfterFunc(deadline, ch.Close)
		e := ch.Send(v)
		if !t.Stop() || e != nil {
			return nil
		}
		select {
		case <-a:
		case <-b:
		case <-ctx.Done():
			return nil
		}
	}
}
func (s ConnectionService) Watch(ctx context.Context, ch *mygo.Channel[ConnectionEvent]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, ch, func() (ConnectionEvent, <-chan struct{}, <-chan struct{}) {
		v, c := s.w.Sessions.Watch()
		return ConnectionEvent{1, v.Epoch, v.IntentID, v.Seq, "snapshot", v}, c, nil
	})
}
func (s QuotaService) GetSnapshot(ctx context.Context) app.QuotaWorkspaceSnapshot {
	if s.caller(ctx) == 0 {
		return app.QuotaWorkspaceSnapshot{}
	}
	v, _, _ := s.w.QuotaWatch()
	return v
}
func (s QuotaService) RefreshAll(ctx context.Context, force bool) (OperationReceipt, error) {
	if s.caller(ctx) == 0 {
		return OperationReceipt{}, errCaller
	}
	r, e := s.w.Refresh(force, nil)
	return OperationReceipt(r), e
}
func (s QuotaService) RefreshAccount(ctx context.Context, accountId string, force bool) (OperationReceipt, error) {
	if s.caller(ctx) == 0 {
		return OperationReceipt{}, errCaller
	}
	r, e := s.w.Refresh(force, &accountId)
	return OperationReceipt(r), e
}
func (s QuotaService) CancelRefresh(ctx context.Context, epoch string, operationId string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	s.w.Sessions.CancelRefresh(epoch, operationId)
	return nil
}
func (s QuotaService) GetAccountDetail(ctx context.Context, accountId string) (app.AccountDetailDTO, error) {
	if s.caller(ctx) == 0 {
		return app.AccountDetailDTO{}, errCaller
	}
	return s.w.Detail(accountId)
}
func (s QuotaService) GetDiagnostics(ctx context.Context) (app.DiagnosticsSnapshotDTO, error) {
	if s.caller(ctx) == 0 {
		return app.DiagnosticsSnapshotDTO{}, errCaller
	}
	return s.w.Diagnostics(), nil
}
func (s QuotaService) Watch(ctx context.Context, ch *mygo.Channel[app.QuotaWorkspaceSnapshot]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, ch, s.w.QuotaWatch)
}
