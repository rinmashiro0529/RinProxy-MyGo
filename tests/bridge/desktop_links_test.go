package bridge_test

import (
	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"errors"
	"github.com/egoist/mygo"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExternalLinkRequiresPositiveNativeConfirmation(t *testing.T) {
	page := new(atomic.Pointer[mygo.Page])
	page.Store(new(mygo.Page))
	ctx := capCaller{t.Context(), page.Load()}
	var dialogs, opened int
	accept, fail := false, false
	var svc bridge.DesktopService
	svc = bridge.NewDesktopServiceWithLinks(nil, page, func() uintptr { return 1 }, bridge.LinkActions{Confirm: func(l app.ExternalLink) (bool, error) {
		dialogs++
		if l.UnicodeHost != "bücher.invalid" || l.ASCIIHost != "xn--bcher-kva.invalid" {
			t.Fatal(l)
		}
		r, e := svc.OpenExternalLink(ctx, "https://example.invalid")
		if e != nil || r.Status != "busy" {
			t.Fatal("nested link", r, e)
		}
		if fail {
			return true, errors.New("native error")
		}
		return accept, nil
	}, Open: func(u string) error {
		opened++
		if u != "https://xn--bcher-kva.invalid/path" {
			t.Fatal(u)
		}
		return nil
	}})
	for _, s := range []string{"javascript:1", "file:///a", "data:test", "ms-settings:x", "https://user@example.invalid", "https://example.invalid/\n", "https://example.invalid/\x00", "https://example.invalid/x y", "http:///x", "https://example.invalid/" + strings.Repeat("x", 2048)} {
		r, e := svc.OpenExternalLink(ctx, s)
		if e != nil || r.Status != "rejected" || opened != 0 || dialogs != 0 {
			t.Fatal(r, e)
		}
	}
	for i, want := range []string{"cancelled", "failed", "opened"} {
		fail = i == 1
		accept = i == 2
		r, e := svc.OpenExternalLink(ctx, "https://bücher.invalid/path")
		if e != nil || r.Status != want || opened != i/2 || dialogs != i+1 {
			t.Fatal(r, e, opened, dialogs)
		}
	}
}
