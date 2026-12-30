package bridge

import (
	"context"
	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
	"testing"
	"time"
)

type stalled struct{ closed chan struct{} }

func (s stalled) Send(app.Frame) error { <-s.closed; return mygo.ErrChannelClosed }
func (s stalled) Close()               { close(s.closed) }
func TestUnacknowledgedSendReleasesBridge(t *testing.T) {
	s := stalled{make(chan struct{})}
	q := make(chan app.Frame, 1)
	q <- app.Frame{}
	done := make(chan error, 1)
	go func() { done <- forward(context.Background(), q, s, 5*time.Millisecond) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked send outlived timeout")
	}
}
