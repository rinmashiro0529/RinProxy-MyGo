package bridge_test

import (
	"context"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/platform/input"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type ramPrefs struct{ ports.ConnectionPreferences }

func (p *ramPrefs) Load() (ports.ConnectionPreferences, error) { return p.ConnectionPreferences, nil }
func (p *ramPrefs) Save(v ports.ConnectionPreferences) error   { p.ConnectionPreferences = v; return nil }

type absent struct{}

func (absent) Get(ports.Namespace, string) ([]byte, error) { return nil, ports.ErrNotFound }
func (absent) Put(ports.Namespace, string, []byte) error   { return ports.ErrStorageUnavailable }
func (absent) Delete(ports.Namespace, string) error        { return ports.ErrNotFound }

type offline struct{ requests atomic.Int32 }

func (o *offline) Do(r *http.Request, _ domain.Layer) (ports.HTTPResponse, error) {
	o.requests.Add(1)
	return ports.HTTPResponse{StatusCode: 200, Body: []byte(`[{"id":"private@example.invalid","auth_index":"AUTH-CANARY","disabled":true,"email":"private@example.invalid"}]`)}, nil
}
func TestHandleAndIPC(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	clock := ports.SystemClock{}
	h := &offline{}
	cancel := false
	const key = "WP06-synthetic-secret-canary"
	reg := input.New(func(_ context.Context, o uintptr, s string) ([]byte, bool, error) {
		if o != 42 || s != "https://test.invalid/p" {
			t.Fatal("dialog received wrong target", s)
		}
		return []byte(key), cancel, nil
	}, func() time.Time { return now }, time.Minute)
	w := app.NewWorkspace(connection.New(absent{}, &ramPrefs{}, h, clock), reg, clock)
	prompt := func() ports.SecretInputResult {
		t.Helper()
		v, e := w.Prompt(ctx, 42, " https://TEST.invalid:443/p/v0/management ")
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	cancel = true
	if v := prompt(); !v.Cancelled || v.HandleID != "" {
		t.Fatal("cancel returned handle")
	}
	cancel = false
	bad := func(o uintptr, addr, id string) {
		t.Helper()
		if _, e := w.Connect(o, app.ConnectRequest{ServerAddress: addr, SecretHandleID: id}); e == nil {
			t.Fatal("accepted invalid handle")
		}
	}
	v := prompt()
	const dest = "https://test.invalid/p"
	bad(42, "https://other.invalid/p", v.HandleID)
	bad(42, dest, v.HandleID)
	v = prompt()
	bad(43, dest, v.HandleID)
	v = prompt()
	now = now.Add(time.Minute)
	bad(42, dest, v.HandleID)
	if h.requests.Load() != 0 {
		t.Fatal("rejected handles caused network")
	}
	v = prompt()
	r, e := w.Connect(42, app.ConnectRequest{ServerAddress: dest, SecretHandleID: v.HandleID})
	if e != nil {
		t.Fatal(e)
	}
	bad(42, dest, v.HandleID)
	deadline := time.After(3 * time.Second)
	for {
		s, ch := w.Sessions.Watch()
		if s.State == "connected" {
			break
		}
		select {
		case <-ch:
		case <-deadline:
			t.Fatal(s)
		}
	}
	snap, _, _ := w.QuotaWatch()
	if len(snap.Accounts) != 1 || snap.Operation.OperationID == "" {
		t.Fatal("missing published quota operation")
	}
	detail, e := w.Detail(snap.Accounts[0].AccountID)
	if e != nil {
		t.Fatal(e)
	}
	diag := w.Diagnostics()
	if len(diag.Accounts) != 1 || diag.Accounts[0].StatusKind != "disabled" || diag.Accounts[0].Status != "已停用" {
		t.Fatal("diagnostic status kind", diag.Accounts)
	}
	b, e := json.Marshal([]any{v, r, snap, detail, diag})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(b), `"statusKind":"disabled"`) {
		t.Fatal("statusKind missing from IPC JSON")
	}
	for _, canary := range []string{key, "private@example.invalid", "AUTH-CANARY"} {
		if strings.Contains(string(b), canary) {
			t.Fatal("canary reached IPC")
		}
	}
	if h.requests.Load() != 1 {
		t.Fatal("unexpected calls")
	}
}
