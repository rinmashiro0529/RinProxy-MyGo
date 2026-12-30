package bridge_test

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/bridge"
	"github.com/egoist/mygo"
)

func TestEveryDesktopMethodRequiresMainCaller(t *testing.T) {
	p := new(atomic.Pointer[mygo.Page])
	h := func() uintptr { t.Fatal("non-page caller reached native handle"); return 0 }
	for _, svc := range []any{
		bridge.NewDesktopService(nil, p, h),
		bridge.NewGatewayService(nil, p, h),
		bridge.NewFleetService(nil, p, h),
		bridge.NewMCPService(nil, p, h),
	} {
		v := reflect.ValueOf(svc)
		for i := 0; i < v.NumMethod(); i++ {
			name := v.Type().Method(i).Name
			if strings.Contains(name, "Register") || strings.Contains(name, "Create") {
				t.Fatal("unexpected creation IPC", name)
			}
			t.Run(name, func(t *testing.T) {
				f := v.Method(i)
				args := []reflect.Value{reflect.ValueOf(context.Background())}
				for i := 1; i < f.Type().NumIn(); i++ {
					args = append(args, reflect.Zero(f.Type().In(i)))
				}
				out := f.Call(args)
				if name == "GetState" || name == "GetSnapshot" {
					if !out[0].IsZero() {
						t.Fatal("query disclosed state")
					}
					return
				}
				if out[len(out)-1].IsNil() {
					t.Fatal("command permitted")
				}
			})
		}
	}
}
