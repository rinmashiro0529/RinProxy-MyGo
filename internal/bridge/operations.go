package bridge

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

// OperationsService projects one registry only to the designated main page.
// The composition root sets owner when it creates that page; nil fails closed.
type OperationsService struct {
	registry *app.OperationRegistry
	owner    *atomic.Pointer[mygo.Page]
}

func NewOperationsService(r *app.OperationRegistry, owner *atomic.Pointer[mygo.Page]) OperationsService {
	return OperationsService{r, owner}
}

var errCaller = errors.New("invalid_caller")

func (s OperationsService) allowed(ctx context.Context) bool {
	p := mygo.CallerPage(ctx)
	return p != nil && p == s.owner.Load()
}
func (s OperationsService) GetSnapshot(ctx context.Context, id string) (app.Snapshot, error) {
	if !s.allowed(ctx) {
		return app.Snapshot{}, errCaller
	}
	return s.registry.GetSnapshot(id)
}
func (s OperationsService) Cancel(ctx context.Context, epoch, id string) error {
	if !s.allowed(ctx) {
		return errCaller
	}
	return s.registry.Cancel(epoch, id)
}
func (s OperationsService) Watch(ctx context.Context, id, afterSeq string, out *mygo.Channel[app.Frame]) error {
	if !s.allowed(ctx) {
		return errCaller
	}
	q, release, err := s.registry.Watch(id, afterSeq)
	if err != nil {
		return err
	}
	defer release()
	return forward(ctx, q, out, 2*time.Second)
}

type frameSink interface {
	Send(app.Frame) error
	Close()
}

// Closing the transport wakes Channel.Send if WebView stopped acknowledging
// frames. A close without terminal always tells the client to read a snapshot.
func forward(ctx context.Context, q <-chan app.Frame, out frameSink, deadline time.Duration) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case f, ok := <-q:
			if !ok {
				return nil
			}
			timer := time.AfterFunc(deadline, out.Close)
			err := out.Send(f)
			if !timer.Stop() {
				return nil
			}
			if err != nil {
				if errors.Is(err, mygo.ErrChannelClosed) {
					return nil
				}
				return err
			}
		}
	}
}
