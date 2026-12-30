package bridge_test

import (
	"context"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

func TestNoCallerGetsNoRegistryAccess(t *testing.T) {
	r := app.NewOperationRegistry()
	defer r.ChangeEpoch()
	key, err := r.Start(func(ctx context.Context, _ func(string) error) error { <-ctx.Done(); return ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	svc := bridge.NewOperationsService(r, new(atomic.Pointer[mygo.Page]))
	ctx := context.Background()
	if _, err = svc.GetSnapshot(ctx, key.OperationID); err == nil {
		t.Fatal("snapshot allowed")
	}
	if err = svc.Cancel(ctx, key.Epoch, key.OperationID); err == nil {
		t.Fatal("cancel allowed")
	}
	if err = svc.Watch(ctx, key.OperationID, "0", nil); err == nil {
		t.Fatal("watch allowed")
	}
}
