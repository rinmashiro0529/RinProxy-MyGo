package quota

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
)

type pendingRead struct {
	id   string
	code chan int
}

func batchFixture(t *testing.T) (*QuotaStore, chan pendingRead, *atomic.Int32) {
	t.Helper()
	started := make(chan pendingRead, 10)
	var discovery atomic.Int32
	c, _ := client(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/prefix/v8/management/credentials":
			var accounts []any
			for _, id := range []string{"a", "b", "c", "d", "e", "f", "off"} {
				accounts = append(accounts, map[string]any{
					"id":              id,
					"auth_index":      id,
					"provider":        "codex",
					"disabled":        id == "off",
					"supports_quota":  true,
					"quota_plugin_id": "codex-quota",
					"quota": map[string]any{
						"observed_at": 100,
						"signals":     map[string]string{"x-codex-primary-used-percent": "30"},
					},
				})
			}
			data, _ := json.Marshal(accounts)
			return reply(200, string(data))
		case "/prefix/v8/management/plugins":
			discovery.Add(1)
			return reply(200, `{"plugins":[{"id":"codex-quota","enabled":true,"effective_enabled":true,"supports_quota":true,"quota_provider":"codex"}]}`)
		case "/prefix/v8/management/plugins/codex-quota/quota":
			p := pendingRead{id: r.URL.Query().Get("auth_index"), code: make(chan int, 1)}
			started <- p
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case code := <-p.code:
				if code != 200 {
					return reply(code, "")
				}
				return reply(200, `{"groups":[{"displayName":"primary","buckets":[{"window":"5h","remainingFraction":0.55}]}]}`)
			}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			return reply(500, "")
		}
	})
	s := NewQuotaStore(c)
	if e := s.LoadInventory(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !s.Snapshot().Loaded || discovery.Load() != 0 || len(started) != 0 {
		t.Fatal("candidate triggered quota or discovery")
	}
	return s, started, &discovery
}

func conserve(t *testing.T, o domain.QuotaOperation) {
	t.Helper()
	if len(o.Planned) != len(o.Processed)+len(o.Skipped) || len(o.Processed) != len(o.Succeeded)+len(o.Failed) {
		t.Fatal("partition counts", o)
	}
	for id := range o.Planned {
		_, p := o.Processed[id]
		_, k := o.Skipped[id]
		_, s := o.Succeeded[id]
		_, f := o.Failed[id]
		if p == k || p != (s || f) || (s && f) {
			t.Fatal("partition overlap or gap", id, o)
		}
	}
}

func startBatch(s *QuotaStore, ctx context.Context) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- s.RefreshAll(ctx, true) }()
	return ch
}

func firstThree(t *testing.T, started chan pendingRead) map[string]chan int {
	t.Helper()
	p := map[string]chan int{}
	for range 3 {
		r := recv(t, started)
		p[r.id] = r.code
	}
	if p["a"] == nil || p["b"] == nil || p["c"] == nil || len(started) != 0 {
		t.Fatal("unexpected initial worker set")
	}
	return p
}

func TestStoreProgressiveAndConservation(t *testing.T) {
	s, started, discovery := batchFixture(t)
	ctx := context.Background()
	run := startBatch(s, ctx)
	p := firstThree(t, started)
	if s.LoadInventory(ctx) != ErrBusy || s.RefreshAccount(ctx, "a", true) != ErrBusy || discovery.Load() != 1 {
		t.Fatal("busy opened another run")
	}
	p["c"] <- 200
	fourth := recv(t, started)
	v := s.Snapshot()
	if fourth.id != "d" || v.Accounts[2].Snapshot.Source != domain.Live || !v.Busy || len(v.Operation.Succeeded) != 1 || v.Accounts[0].Snapshot.Source != domain.Passive {
		t.Fatal("slow account blocked publication")
	}
	*v.Accounts[2].Snapshot.Windows[0].UsedFraction = 0
	delete(v.Operation.Succeeded, "c")
	if *s.Snapshot().Accounts[2].Snapshot.Windows[0].UsedFraction == 0 || len(s.Snapshot().Operation.Succeeded) != 1 {
		t.Fatal("snapshot aliases store")
	}
	fourth.code <- 502
	recv(t, started).code <- 200
	recv(t, started).code <- 200
	p["a"] <- 200
	p["b"] <- 200
	if e := recv(t, run); e != nil {
		t.Fatal(e)
	}
	v = s.Snapshot()
	conserve(t, v.Operation)
	if v.Operation.Phase != domain.Completed || v.LastError != nil || len(v.Operation.Succeeded) != 5 || len(v.Operation.Failed) != 1 || len(v.Operation.Skipped) != 1 || v.Accounts[3].LastError.Kind != domain.RequestRejected || v.Accounts[3].Snapshot.ObservedAt.Unix() != 100 {
		t.Fatal("account failure lost prior observation or polluted global state")
	}
	if e := s.LoadInventory(ctx); e != nil {
		t.Fatal(e)
	}
	if s.Snapshot().Accounts[2].Snapshot.Source != domain.Live {
		t.Fatal("older inventory observation overwrote live snapshot")
	}
}

func TestStoreManagementBlockStopsScheduling(t *testing.T) {
	s, started, _ := batchFixture(t)
	run := startBatch(s, context.Background())
	p := firstThree(t, started)
	p["b"] <- 401
	expectKind(t, recv(t, run), domain.ManagementUnauthorized)
	v := s.Snapshot()
	conserve(t, v.Operation)
	if len(started) != 0 || v.LastError.Kind != domain.ManagementUnauthorized || v.Operation.Phase != domain.Failed || len(v.Operation.Failed) != 1 || len(v.Operation.Skipped) != 6 {
		t.Fatal("management block continued scheduling", v.Operation)
	}
	expectKind(t, s.RefreshAll(context.Background(), true), domain.ManagementUnauthorized)
	if len(started) != 0 {
		t.Fatal("force bypassed block")
	}
}

func TestStoreCancelKeepsOldSnapshots(t *testing.T) {
	s, started, _ := batchFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := startBatch(s, ctx)
	p := firstThree(t, started)
	p["c"] <- 502
	d := recv(t, started)
	if d.id != "d" {
		t.Fatal(d.id)
	}
	cancel()
	expectKind(t, recv(t, run), domain.Cancelled)
	v := s.Snapshot()
	conserve(t, v.Operation)
	if v.Operation.Phase != domain.OperationCancelled || len(v.Operation.Failed) != 1 || len(v.Operation.Skipped) != 6 || len(started) != 0 {
		t.Fatal("cancel partitions", v.Operation)
	}
	for _, a := range v.Accounts {
		if a.Snapshot.ObservedAt.Unix() != 100 {
			t.Fatal("cancel/failed changed timestamp")
		}
	}
}

func TestSingleAccountAndEmptyCandidate(t *testing.T) {
	s, started, _ := batchFixture(t)
	ctx := context.Background()
	ch := make(chan error, 1)
	go func() { ch <- s.RefreshAccount(ctx, "b", true) }()
	p := recv(t, started)
	if p.id != "b" {
		t.Fatal(p.id)
	}
	p.code <- 200
	if e := recv(t, ch); e != nil {
		t.Fatal(e)
	}
	v := s.Snapshot()
	conserve(t, v.Operation)
	if len(v.Operation.Planned) != 1 || len(v.Operation.Succeeded) != 1 {
		t.Fatal(v.Operation)
	}
	if e := s.RefreshAccount(ctx, "off", true); e != nil {
		t.Fatal(e)
	}
	if _, ok := s.Snapshot().Operation.Skipped["off"]; !ok {
		t.Fatal("disabled not skipped")
	}
	var paths []string
	c, _ := client(t, func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		return reply(200, `{"files":[]}`)
	})
	s = NewQuotaStore(c)
	if e := s.LoadInventory(ctx); e != nil || !s.Snapshot().Loaded || len(s.Snapshot().Accounts) != 0 || !slices.Equal(paths, []string{"/prefix/v8/management/credentials"}) {
		t.Fatal("empty candidate rejected or fetched live", paths, e)
	}
}
