package bridge_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"github.com/egoist/mygo"
)

// Synthetic host context: exercise the actual bound methods without opening a WebView.
type capCaller struct {
	context.Context
	page *mygo.Page
}

func (c capCaller) Value(k any) any {
	if reflect.TypeOf(k).PkgPath() == "github.com/egoist/mygo" {
		return c.page
	}
	return c.Context.Value(k)
}

const capCanary = "synthetic-cap-key-never-return"
const maxCount = "18446744073709551615"

type pendingCAP struct {
	r     *http.Request
	reply chan string
}
type capHTTP struct {
	requests chan pendingCAP
	calls    atomic.Int64
}

func (h *capHTTP) Do(r *http.Request, l domain.Layer) (ports.HTTPResponse, error) {
	if strings.HasSuffix(r.URL.Path, "/auth-files") || strings.HasSuffix(r.URL.Path, "/v8/management/credentials") {
		return ports.HTTPResponse{StatusCode: 200, Body: []byte(`[]`)}, nil
	}
	if strings.HasSuffix(r.URL.Path, "/v8/management/config") {
		return ports.HTTPResponse{StatusCode: 200, Body: []byte(`{}`)}, nil
	}
	h.calls.Add(1)
	p := pendingCAP{r, make(chan string, 1)}
	h.requests <- p
	// Deliberately return even if cancelled: the publisher must reject late completions.
	select {
	case b := <-p.reply:
		if b == "FAIL" {
			return ports.HTTPResponse{}, &domain.CPAError{Kind: domain.RequestRejected, Layer: l, StatusCode: 503}
		}
		return ports.HTTPResponse{StatusCode: 200, Body: []byte(b)}, nil
	case <-time.After(5 * time.Second):
		return ports.HTTPResponse{}, errors.New("fixture_timeout")
	}
}

type capHarness struct {
	svc bridge.CAPService
	ctx context.Context
	w   *app.Workspace
	h   *capHTTP
}

func newCAP(t *testing.T) *capHarness {
	t.Helper()
	clock := ports.SystemClock{}
	h := &capHTTP{requests: make(chan pendingCAP, 16)}
	w := app.NewWorkspace(connection.New(absent{}, &ramPrefs{}, h, clock), nil, clock)
	owner := new(atomic.Pointer[mygo.Page])
	owner.Store(new(mygo.Page))
	c := &capHarness{bridge.NewCAPService(w, owner, func() uintptr { return 7 }), capCaller{t.Context(), owner.Load()}, w, h}
	c.connect(t, "https://first.invalid")
	return c
}
func (c *capHarness) connect(t *testing.T, address string) {
	t.Helper()
	old, _, _ := c.w.Sessions.CAP()
	s, _ := domain.NewCPAServer(address)
	if _, e := c.w.Sessions.Connect(s, []byte(capCanary), false); e != nil {
		t.Fatal(e)
	}
	for {
		ep, store, ch := c.w.Sessions.CAP()
		if ep != old && store != nil {
			return
		}
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("session not accepted")
		}
	}
}
func (c *capHarness) next(t *testing.T) pendingCAP {
	t.Helper()
	select {
	case p := <-c.h.requests:
		return p
	case <-time.After(2 * time.Second):
		t.Fatal("missing CAP request")
		return pendingCAP{}
	}
}
func (c *capHarness) wait(t *testing.T, condition func(app.CAPWorkspaceSnapshot) bool) app.CAPWorkspaceSnapshot {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		v, a, b := c.w.CAPWatch()
		if condition(v) {
			return c.svc.GetSnapshot(c.ctx)
		}
		select {
		case <-a:
		case <-b:
		case <-timeout:
			t.Fatal("state not reached", v)
		}
	}
}
func success(p pendingCAP) string {
	const meta = `"schema_version":2,"generated_at":"2026-01-02T00:00:00Z","range":"custom"`
	q := p.r.URL.Query()
	switch path.Base(p.r.URL.Path) {
	case "initial":
		return `{` + meta + `,"last_used":"","bucket_seconds":60,"summary":{"requests":3},"models":[{"model":"m","provider":"p","requests":1},{"model":"m","provider":"q","requests":2}],"series":[],"sources":[]}`
	case "trends":
		return `{` + meta + `,"bucket_seconds":60,"model_series":[]}`
	case "groups":
		return `{` + meta + `,"total":100,"items":[{"model":"m","requests":` + q.Get("offset") + `}]}`
	case "costs":
		return `{` + meta + `,"currency":"USD","estimate_basis":"list","price_book_revision":2,"summary":{"total_usd":1.2},"models":[],"series":[],"missing_prices":[]}`
	default:
		return fmt.Sprintf(`{"offset":%s,"limit":%s,"total":1,"items":[{"sequence":%s,"source":"oauth-private","alias":"private@example.invalid","model":"echo-%s","output_tokens":%s,"ttft_ns":%s,"api_key":"unprojected-secret"}]}`, q.Get("offset"), q.Get("limit"), maxCount, capCanary, maxCount, maxCount)
	}
}
func (c *capHarness) overview(t *testing.T, choice string, sample bool, batches int, fail string) app.CAPWorkspaceSnapshot {
	t.Helper()
	if _, e := c.svc.LoadOverview(c.ctx, app.CAPQueryRequest{Range: choice, IncludeSample: sample}); e != nil {
		t.Fatal(e)
	}
	seen := map[string]bool{}
	for range batches {
		p := c.next(t)
		r := path.Base(p.r.URL.Path)
		if seen[r] {
			t.Fatal("duplicate resource", r)
		}
		seen[r] = true
		if r == fail {
			p.reply <- "FAIL"
		} else {
			p.reply <- success(p)
		}
	}
	return c.wait(t, func(v app.CAPWorkspaceSnapshot) bool {
		return v.Initial.Status != "loading" && v.Trends.Status != "loading" && v.Groups.Status != "loading" && v.Costs.Status != "loading" && v.SampleSummary.Status != "loading"
	})
}
func TestCAPIndependentSnapshotsAndRetry(t *testing.T) {
	c := newCAP(t)
	a := c.overview(t, "hours:1", false, 4, "")
	b := c.overview(t, "days:1", false, 4, "costs")
	if b.Costs.Status != "failed" || b.Costs.Error.Status != 503 || b.Costs.Snapshot.Window != a.Costs.Snapshot.Window || b.Costs.RequestedQuery.Window.Range != "days:1" || b.Costs.Snapshot.Window.Range != "hours:1" || b.Groups.Status != "ready" || b.Trends.Status != "ready" || b.Initial.Status != "ready" {
		t.Fatal(b)
	}
	original := b.Costs.RequestedQuery
	if _, e := c.svc.RetryResource(c.ctx, "costs"); e != nil {
		t.Fatal(e)
	}
	p := c.next(t)
	if path.Base(p.r.URL.Path) != "costs" || p.r.URL.Query().Get("start") != original.Window.Start {
		t.Fatal(p.r.URL)
	}
	p.reply <- success(p)
	c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.Costs.Status == "ready" })
	if _, e := c.svc.LoadGroupsPage(c.ctx, app.CAPPageRequest{Offset: "50", Limit: "12"}); e != nil {
		t.Fatal(e)
	}
	p = c.next(t)
	want := p.r.URL.String()
	p.reply <- "FAIL"
	f := c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.Groups.Status == "failed" })
	if *f.Groups.Snapshot.Query.Offset != "0" || *f.Groups.RequestedQuery.Offset != "50" || *f.Groups.RequestedQuery.Limit != "12" {
		t.Fatal(f.Groups)
	}
	if _, e := c.svc.RetryResource(c.ctx, "groups"); e != nil {
		t.Fatal(e)
	}
	p = c.next(t)
	if p.r.URL.String() != want {
		t.Fatal("wrong retry query", p.r.URL)
	}
	p.reply <- success(p)
	c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.Groups.Status == "ready" })
	for _, req := range []app.CAPPageRequest{{Offset: "-1", Limit: "1"}, {Offset: "18446744073709551616", Limit: "1"}, {Offset: "0", Limit: "501"}, {Offset: "0", Limit: "0"}} {
		if _, e := c.svc.LoadRequestsPage(c.ctx, req); e == nil {
			t.Fatal("accepted invalid query", req)
		}
	}
	if c.h.calls.Load() != 11 {
		t.Fatal("unexpected request count", c.h.calls.Load())
	}
}
func TestCAPMonthReadPolicy(t *testing.T) {
	c := newCAP(t)
	m := c.overview(t, "months:1", true, 1, "")
	if !m.MonthlyOverview || c.h.calls.Load() != 1 || len(m.Initial.Snapshot.MonthlyModels) != 1 || *m.Initial.Snapshot.MonthlyModels[0].Requests != "3" || m.Initial.Snapshot.MonthlyModels[0].Provider != nil || m.Initial.Snapshot.MonthlyModels[0].EndToEndTps != nil || m.SampleSummary.Snapshot != nil {
		t.Fatal(m)
	}
	if _, e := c.svc.LoadOverview(c.ctx, app.CAPQueryRequest{Range: "months:2", IncludeSample: true}); e != nil {
		t.Fatal(e)
	}
	p := c.next(t)
	p.reply <- strings.Replace(success(p), `"summary"`, `"retained_since":"9999-01-01T00:00:00Z","summary"`, 1)
	m = c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.Initial.Status == "ready" })
	if m.Initial.Snapshot.Coverage != "noOverlap" || m.Initial.Snapshot.Summary != nil || len(m.Initial.Snapshot.MonthlyModels) != 0 || c.h.calls.Load() != 2 {
		t.Fatal(m.Initial)
	}
	v := c.overview(t, "hours:24", true, 5, "")
	if v.MonthlyOverview || v.SelectedRange != "86400" || len(v.Initial.Snapshot.MonthlyModels) != 0 || v.SampleSummary.Snapshot.Completeness != "singlePage" || *v.SampleSummary.Snapshot.Summary.Requests != "1" {
		t.Fatal(v)
	}
}
func waitCancel(t *testing.T, p pendingCAP) {
	t.Helper()
	select {
	case <-p.r.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("in-flight request not cancelled")
	}
}
func TestCAPReplacementCancelAndLatePages(t *testing.T) {
	synctest.Test(t, capLatePages)
}
func capLatePages(t *testing.T) {
	c := newCAP(t)
	req := app.CAPPageRequest{Offset: "0", Limit: "1"}
	old, e := c.svc.LoadRequestsPage(c.ctx, req)
	if e != nil {
		t.Fatal(e)
	}
	p := c.next(t)
	_, e = c.svc.LoadRequestsPage(c.ctx, app.CAPPageRequest{Offset: "40", Limit: "1"})
	if e != nil {
		t.Fatal(e)
	}
	newer := c.next(t)
	waitCancel(t, p)
	if e = c.svc.CancelOperation(c.ctx, old.Epoch, old.OperationID); e != nil || newer.r.Context().Err() != nil {
		t.Fatal("old cancel reached replacement", e)
	}
	newer.reply <- success(newer)
	v := c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.RequestsPage.Status == "ready" })
	p.reply <- success(p)
	synctest.Wait()
	if c.svc.GetSnapshot(c.ctx).Seq != v.Seq {
		t.Fatal("late page republished")
	}
	if *v.RequestsPage.Snapshot.Offset != "40" {
		t.Fatal(v.RequestsPage)
	}
	_, e = c.svc.LoadRequestsPage(c.ctx, req)
	if e != nil {
		t.Fatal(e)
	}
	p = c.next(t)
	v, e = c.svc.SetAccessMode(c.ctx, "managementKey")
	if e != nil || v.RequestsPage.Status != "idle" || v.RequestsPage.Snapshot != nil {
		t.Fatal(v, e)
	}
	waitCancel(t, p)
	if _, e = c.svc.LoadRequestsPage(c.ctx, req); e != nil {
		t.Fatal(e)
	}
	newer = c.next(t)
	if p.r.Header.Get("Authorization") != "" || newer.r.Header.Get("Authorization") != "Bearer "+capCanary {
		t.Fatal("wrong access mode")
	}
	newer.reply <- success(newer)
	v = c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.RequestsPage.Status == "ready" })
	p.reply <- "FAIL"
	synctest.Wait()
	if c.svc.GetSnapshot(c.ctx).Seq != v.Seq {
		t.Fatal("late anonymous failure republished")
	}
	row := v.RequestsPage.Snapshot.Items[0]
	if *row.Sequence != maxCount || *row.TtftNs != maxCount || *row.OutputTokens != maxCount || v.RequestsPage.Snapshot.Query.AccessMode != "managementKey" {
		t.Fatal("unsafe or stale projection")
	}
	b, _ := json.Marshal(v)
	for _, needle := range []string{capCanary, "private@example.invalid", "oauth-private", "unprojected-secret", "Bearer "} {
		if strings.Contains(string(b), needle) {
			t.Fatal("credential or identifier reached IPC")
		}
	}
	if !strings.Contains(string(b), `"sequence":"`+maxCount+`"`) {
		t.Fatal("imprecise IPC")
	}
	if e = c.svc.Watch(c.ctx, new(mygo.Channel[app.CAPWorkspaceSnapshot])); e != nil {
		t.Fatal(e)
	}
	if c.svc.GetSnapshot(c.ctx).Seq != v.Seq || c.h.calls.Load() != 4 {
		t.Fatal("remount replayed command or seq")
	}
	old, e = c.svc.LoadGroupsPage(c.ctx, req)
	if e != nil {
		t.Fatal(e)
	}
	p = c.next(t)
	c.connect(t, "https://replacement.invalid")
	waitCancel(t, p)
	newOp, e := c.svc.LoadGroupsPage(c.ctx, req)
	if e != nil {
		t.Fatal(e)
	}
	newer = c.next(t)
	if newOp.Epoch == old.Epoch || newer.r.Header.Get("Authorization") != "" {
		t.Fatal("epoch/mode migrated")
	}
	_ = c.svc.CancelOperation(c.ctx, old.Epoch, newOp.OperationID)
	if newer.r.Context().Err() != nil {
		t.Fatal("old epoch cancelled current operation")
	}
	_ = c.svc.CancelOperation(c.ctx, newOp.Epoch, newOp.OperationID)
	waitCancel(t, newer)
	newer.reply <- success(newer)
	p.reply <- success(p)
	synctest.Wait()
	v = c.svc.GetSnapshot(c.ctx)
	if v.Groups.Status != "idle" || v.RequestsPage.Snapshot != nil || v.Groups.Snapshot != nil {
		t.Fatal("late result on new epoch", v)
	}
}
func TestCAPMainPageOnly(t *testing.T) {
	c := newCAP(t)
	for _, ctx := range []context.Context{t.Context(), capCaller{t.Context(), new(mygo.Page)}} {
		if c.svc.GetSnapshot(ctx).Epoch != "" {
			t.Fatal("snapshot disclosed")
		}
		_, a := c.svc.SetAccessMode(ctx, "managementKey")
		_, b := c.svc.LoadOverview(ctx, app.CAPQueryRequest{Range: "1800"})
		_, d := c.svc.LoadGroupsPage(ctx, app.CAPPageRequest{})
		_, e := c.svc.LoadRequestsPage(ctx, app.CAPPageRequest{})
		_, f := c.svc.RetryResource(ctx, "costs")
		for _, err := range []error{a, b, d, e, f, c.svc.CancelOperation(ctx, "", ""), c.svc.Watch(ctx, nil)} {
			if err == nil || err.Error() != "invalid_caller" {
				t.Fatal(err)
			}
		}
	}
	if c.h.calls.Load() != 0 {
		t.Fatal("unauthorized caller sent requests")
	}
}

func TestCAPLateGroupPageKeepsReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCAP(t)
		for _, mode := range []string{"", "automatic"} {
			if _, e := c.svc.SetAccessMode(c.ctx, mode); e == nil {
				t.Fatal("invalid mode accepted")
			}
		}
		first, e := c.svc.LoadGroupsPage(c.ctx, app.CAPPageRequest{Offset: "0", Limit: "50"})
		if e != nil {
			t.Fatal(e)
		}
		old := c.next(t)
		_, e = c.svc.LoadGroupsPage(c.ctx, app.CAPPageRequest{Offset: "50", Limit: "50"})
		if e != nil {
			t.Fatal(e)
		}
		current := c.next(t)
		waitCancel(t, old)
		current.reply <- success(current)
		v := c.wait(t, func(v app.CAPWorkspaceSnapshot) bool { return v.Groups.Status == "ready" })
		old.reply <- "FAIL"
		synctest.Wait()
		if e = c.svc.CancelOperation(c.ctx, first.Epoch, first.OperationID); e != nil {
			t.Fatal(e)
		}
		now := c.svc.GetSnapshot(c.ctx)
		if now.Seq != v.Seq || now.Groups.Error != nil || *now.Groups.Snapshot.Query.Offset != "50" || *now.Groups.Snapshot.Items[0].Requests != "50" || c.h.calls.Load() != 2 {
			t.Fatal("late group page won", now.Groups)
		}
	})
}
