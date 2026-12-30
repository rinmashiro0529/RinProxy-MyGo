package bridge_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

const (
	testCorrelationUUID = "11111111-1111-4111-8111-111111111111"
	testAccountAlias    = "0123456789abcdef0123456789abcdef"
)

func TestDesktopOnlyNavigatesAndPublishesCounts(t *testing.T) {
	var calls int
	d := app.NewDesktopWorkspace(func(ctx context.Context, n app.LocalNotice) string {
		calls++
		if n.ID() != testCorrelationUUID || n.Title() != "CPA Quota" || n.Body() != "Local quota summary updated." || n.NavigationURL() != "cpaquota://open?workspace=quotas" {
			t.Fatal("uncontrolled notification")
		}
		return "notificationDenied"
	})
	raw := []string{"private@example.invalid", "https://secret.invalid", "AUTH-INDEX"}
	d.UpdateAccountCount(len(raw))
	state, _, _ := d.Watch()
	if state.SharingEnabled || state.SharedProjection != nil {
		t.Fatal("default disclosure")
	}
	on := d.SetSharing(true)
	b, _ := json.Marshal(on.SharedProjection)
	for _, text := range raw {
		if strings.Contains(string(b), text) {
			t.Fatal("raw identity in shared projection")
		}
	}
	if on.SharedProjection == nil || on.SharedProjection.AccountCount != 3 {
		t.Fatal("missing counts")
	}
	off := d.SetSharing(false)
	onSeq, e1 := strconv.ParseUint(on.Seq, 10, 64)
	offSeq, e2 := strconv.ParseUint(off.Seq, 10, 64)
	if off.SharedProjection != nil || e1 != nil || e2 != nil || offSeq <= onSeq {
		t.Fatal("stale slot")
	}
	d.UpdateAccountCount(5)
	state, _, _ = d.Watch()
	if state.SharedProjection != nil {
		t.Fatal("background republished after disable")
	}
	for _, url := range []string{
		"cpaquota://open?workspace=quotas&workspace=chat",
		"http://open?workspace=chat",
		"cpaquota://other?workspace=chat",
		"cpaquota://open/?workspace=chat",
		"cpaquota://open?workspace=chat&token=x",
		"cpaquota://open?workspace=monitor",
		"cpaquota://open?workspace=monitor&sessionId=" + testCorrelationUUID,
		"cpaquota://open?workspace=quotas&sessionId=" + testCorrelationUUID,
		"cpaquota://open?workspace=accounts&accountId=private@example.invalid",
		"cpaquota://open?workspace=chat#ignored",
		"cpaquota://open?workspace=chat&",
		"cpaquota://open?workspace=unknown",
	} {
		if _, e := d.Navigate(url); e == nil {
			t.Fatal("invalid link accepted", url)
		}
	}
	if n, e := d.Navigate("cpaquota://open?workspace=quotas&accountId=" + testAccountAlias); e != nil || n.AccountID != testAccountAlias {
		t.Fatal(n, e)
	}
	d.SetAvailable(true, true)
	if _, e := d.Notify(context.Background(), raw[0], testCorrelationUUID); e == nil {
		t.Fatal("arbitrary category")
	}
	if _, e := d.Notify(context.Background(), "monitor", testCorrelationUUID); e == nil {
		t.Fatal("retired monitor category accepted")
	}
	if _, e := d.Notify(context.Background(), "quota", raw[1]); e == nil {
		t.Fatal("arbitrary correlation")
	}
	if calls != 0 {
		t.Fatal("navigation or rejected input had side effects")
	}
	got, e := d.Notify(context.Background(), "quota", testCorrelationUUID)
	if e != nil || got.Status != "notificationDenied" || calls != 1 {
		t.Fatal(got, e)
	}
	d.SetAvailable(false, false)
	got, e = d.Notify(context.Background(), "quota", testCorrelationUUID)
	if e != nil || got.Status != "unavailable" || calls != 1 {
		t.Fatal(got, e)
	}
}

func TestDesktopSetPrivacyShieldUpdatesStateAndInvokesHostProtection(t *testing.T) {
	d := app.NewDesktopWorkspace(nil)
	page := new(atomic.Pointer[mygo.Page])
	page.Store(new(mygo.Page))
	ctx := capCaller{t.Context(), page.Load()}

	var applied []bool
	svc := bridge.NewDesktopServiceWithLinks(d, page, func() uintptr { return 0x1234 }, bridge.LinkActions{
		SetContentProtection: func(enabled bool) {
			applied = append(applied, enabled)
		},
	})

	if svc.GetState(ctx).PrivacyShield {
		t.Fatal("privacyShield enabled by default")
	}
	onState, err := svc.SetPrivacyShield(ctx, true)
	if err != nil || !onState.PrivacyShield || !d.PrivacyShield() || len(applied) != 1 || !applied[0] {
		t.Fatalf("SetPrivacyShield(true) failed: state=%+v applied=%v err=%v", onState, applied, err)
	}
	offState, err := svc.SetPrivacyShield(ctx, false)
	if err != nil || offState.PrivacyShield || d.PrivacyShield() || len(applied) != 2 || applied[1] {
		t.Fatalf("SetPrivacyShield(false) failed: state=%+v applied=%v err=%v", offState, applied, err)
	}
}
