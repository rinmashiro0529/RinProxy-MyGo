package bridge_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"github.com/egoist/mygo"
)

// Byte-backed fake mirroring the host file store: decode through the Core allowlist.
type memPrefs struct {
	data             []byte
	direct           *app.UIPreferences
	loadErr, saveErr error
	loads, saves     int
}

func (m *memPrefs) Load() (app.UIPreferences, error) {
	m.loads++
	switch {
	case m.loadErr != nil:
		return app.DefaultUIPreferences(), m.loadErr
	case m.direct != nil:
		return *m.direct, nil
	case m.data == nil:
		return app.DefaultUIPreferences(), nil
	}
	return app.DecodeUIPreferences(m.data)
}
func (m *memPrefs) Save(v app.UIPreferences) error {
	m.saves++
	if m.saveErr != nil {
		return m.saveErr
	}
	m.data, _ = json.Marshal(v)
	m.direct = nil
	return nil
}

func newPrefs(t *testing.T, store *memPrefs) (bridge.PreferencesService, context.Context) {
	p := new(atomic.Pointer[mygo.Page])
	p.Store(new(mygo.Page))
	return bridge.NewPreferencesService(store, p, func() uintptr { return 7 }), capCaller{t.Context(), p.Load()}
}

func TestPreferencesGetSaveAndAllowlist(t *testing.T) {
	store := &memPrefs{}
	s, ctx := newPrefs(t, store)
	d := app.DefaultUIPreferences()
	if d.ThemeMode != "system" || d.QuotaDisplayMode != "remaining" || d.QuotaView != "table" || !d.ChatSidebarOpen || d.MessageStyle != "bubbles" || d.ReadingSerif || d.MessageFontSize != 15 || !d.UsageSamplingEnabled || d.ShowDiagnosticFields {
		t.Fatal("unexpected defaults", d)
	}
	if v, e := s.Get(ctx); e != nil || v != d {
		t.Fatal("empty store", v, e)
	}
	want := app.UIPreferences{ThemeMode: "light", QuotaDisplayMode: "used", QuotaView: "cards", MessageStyle: "flow", ReadingSerif: true, MessageFontSize: 14, ShowDiagnosticFields: true}
	if e := s.Save(ctx, want); e != nil {
		t.Fatal(e)
	}
	if v, e := s.Get(ctx); e != nil || v != want {
		t.Fatal("round trip", v, e)
	}
	if e := s.Save(ctx, app.UIPreferences{ThemeMode: "https://server.invalid", QuotaDisplayMode: "both", QuotaView: "grid", MessageStyle: "BUBBLES", MessageFontSize: 15_000, ReadingSerif: true}); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(store.data), "server.invalid") || strings.Contains(string(store.data), "BUBBLES") {
		t.Fatal("unvalidated value reached the store", string(store.data))
	}
	v, _ := s.Get(ctx)
	if v.ThemeMode != d.ThemeMode || v.QuotaDisplayMode != d.QuotaDisplayMode || v.QuotaView != d.QuotaView || v.MessageStyle != d.MessageStyle || v.MessageFontSize != d.MessageFontSize || !v.ReadingSerif {
		t.Fatal("allowlist fallback", v)
	}
	store.direct = &app.UIPreferences{ThemeMode: "neon", MessageFontSize: 13, QuotaView: "cards"}
	if v, _ = s.Get(ctx); v.ThemeMode != d.ThemeMode || v.MessageFontSize != d.MessageFontSize || v.QuotaView != "cards" {
		t.Fatal("Get must normalize what the store returns", v)
	}
	b, _ := json.Marshal(v)
	var keys map[string]any
	if json.Unmarshal(b, &keys) != nil || len(keys) != 9 {
		t.Fatal("IPC shape is not the nine allowlisted fields", string(b))
	}
}

func TestPreferencesCorruptOversizedAndFailingStore(t *testing.T) {
	store := &memPrefs{}
	s, ctx := newPrefs(t, store)
	d := app.DefaultUIPreferences()
	for _, bad := range []string{"{", "null", "[]", `"dark"`} {
		store.data = []byte(bad)
		if v, e := s.Get(ctx); e != nil || v != d {
			t.Fatalf("corrupt %q: %v %v", bad, v, e)
		}
	}
	store.data = []byte(`{"themeMode":"dark","messageFontSize":16.5,"quotaView":7,"serverAddress":"https://server.invalid","token":"secret"}`)
	if v, e := s.Get(ctx); e != nil || v.ThemeMode != "dark" || v.MessageFontSize != d.MessageFontSize || v.QuotaView != d.QuotaView {
		t.Fatal("field-wise fallback", v, e)
	}
	// The host store reports an oversized or unreadable file as unavailable.
	store.loadErr = ports.ErrStorageUnavailable
	if v, e := s.Get(ctx); e != nil || v != d {
		t.Fatal("unavailable store must fall back to defaults", v, e)
	}
	store.loadErr = nil
	store.saveErr = errors.New(`open C:\Users\someone\AppData\Roaming\CPAQuota.ui.json: denied`)
	e := s.Save(ctx, d)
	if !errors.Is(e, app.ErrPreferences) || strings.Contains(e.Error(), "AppData") {
		t.Fatal("storage failure leaked or was swallowed", e)
	}
}

func TestEveryPreferencesMethodRejectsForeignPage(t *testing.T) {
	store := &memPrefs{}
	svc := bridge.NewPreferencesService(store, new(atomic.Pointer[mygo.Page]), func() uintptr { return 7 })
	s := reflect.ValueOf(svc)
	for i := 0; i < s.NumMethod(); i++ {
		f := s.Method(i)
		args := []reflect.Value{reflect.ValueOf(context.Background())}
		for j := 1; j < f.Type().NumIn(); j++ {
			args = append(args, reflect.Zero(f.Type().In(j)))
		}
		ret := f.Call(args)
		e, ok := ret[len(ret)-1].Interface().(error)
		if !ok || e.Error() != "invalid_caller" {
			t.Fatal(s.Type().Method(i).Name, e)
		}
	}
	if store.loads != 0 || store.saves != 0 {
		t.Fatal("foreign caller reached the store")
	}
}
