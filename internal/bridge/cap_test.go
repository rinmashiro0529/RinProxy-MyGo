package bridge

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

type capSink struct {
	seen   chan string
	ack    chan struct{}
	closed chan struct{}
}

func newSink() *capSink {
	return &capSink{make(chan string, 8), make(chan struct{}), make(chan struct{})}
}
func (s *capSink) Send(v app.CAPWorkspaceSnapshot) error {
	s.seen <- v.Seq
	select {
	case <-s.ack:
		return nil
	case <-s.closed:
		return mygo.ErrChannelClosed
	}
}
func (s *capSink) Close() { close(s.closed) }

func TestCAPSlowSnapshotResync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		seq := "1"
		changed := make(chan struct{})
		read := func() (app.CAPWorkspaceSnapshot, <-chan struct{}, <-chan struct{}) {
			return app.CAPWorkspaceSnapshot{Epoch: "43", Seq: seq}, changed, nil
		}
		watch := func(ctx context.Context, s *capSink) chan error {
			done := make(chan error, 1)
			go func() { done <- sendSnapshots(ctx, s, read, 2*time.Second) }()
			return done
		}
		s := newSink()
		done := watch(t.Context(), s)
		if <-s.seen != "1" {
			t.Fatal("missing baseline")
		}
		for _, n := range []string{"2", "3", "4"} {
			seq = n
			close(changed)
			changed = make(chan struct{})
		}
		s.ack <- struct{}{}
		if <-s.seen != "4" {
			t.Fatal("queued intermediate snapshots")
		}
		time.Sleep(3 * time.Second)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		next := newSink()
		ctx, cancel := context.WithCancel(t.Context())
		done = watch(ctx, next)
		if <-next.seen != "4" {
			t.Fatal("resubscription lost high-water mark")
		}
		cancel()
		next.ack <- struct{}{}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
