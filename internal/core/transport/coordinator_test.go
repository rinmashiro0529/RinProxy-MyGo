package transport

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type inflight struct {
	exit chan error
	done chan error
}

func launchLane(c *ManagementCoordinator, ctx context.Context, lane Lane, s Scope, routeKey string, entered chan<- int, id int) inflight {
	f := inflight{make(chan error, 1), make(chan error, 1)}
	go func() {
		f.done <- c.WithLanePermit(ctx, lane, s, routeKey, func() error {
			entered <- id
			return <-f.exit
		})
	}()
	return f
}

func launch(c *ManagementCoordinator, ctx context.Context, s Scope, entered chan<- int, id int) inflight {
	f := inflight{make(chan error, 1), make(chan error, 1)}
	go func() {
		f.done <- c.WithPermit(ctx, s, func() error {
			entered <- id
			return <-f.exit
		})
	}()
	return f
}

func TestDualLaneFIFOAndQueueCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewManagementCoordinator(nil)
		ent := make(chan int, 12)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var fs []inflight
		scopes := []Scope{{}, AccountScope("a"), {}, AccountScope("b"), {}, AccountScope("c"), {}, {}}
		for i, s := range scopes {
			x := t.Context()
			if i == 5 {
				x = ctx
			}
			fs = append(fs, launchLane(c, x, LaneInteractive, s, "config", ent, i))
			synctest.Wait()
		}
		if len(ent) != InteractiveLanePermits || c.lanes[LaneInteractive].active != InteractiveLanePermits {
			t.Fatalf("expected %d interactive permits active, got ent=%d active=%d",
				InteractiveLanePermits, len(ent), c.lanes[LaneInteractive].active)
		}
		for i := 0; i < InteractiveLanePermits; i++ {
			if <-ent != i {
				t.Fatal("out of order")
			}
		}

		// Cancel queued waiter #5 without disturbing FIFO order of #4, #6, #7.
		cancel()
		wantError(t, <-fs[5].done, domain.Cancelled, domain.Local, 0)

		for i, want := range []int{4, 6, 7} {
			fs[i].exit <- nil
			if e := <-fs[i].done; e != nil {
				t.Fatal(e)
			}
			if <-ent != want {
				t.Fatalf("FIFO violated: want %d", want)
			}
		}
		for _, i := range []int{3, 4, 6, 7} {
			fs[i].exit <- nil
			if e := <-fs[i].done; e != nil {
				t.Fatal(e)
			}
		}
		if c.lanes[LaneInteractive].active != 0 || c.lanes[LaneInteractive].queue.Len() != 0 {
			t.Fatal("interactive permit leaked")
		}
	})
}

func TestDualLaneIsolationAndIndependentWaiterHardLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewManagementCoordinator(nil)
		bulkCtx, cancelBulk := context.WithCancel(t.Context())
		defer cancelBulk()
		interCtx, cancelInter := context.WithCancel(t.Context())
		defer cancelInter()

		bulkEntered := make(chan int, BulkLanePermits)
		var bulkFlights []inflight
		for i := 0; i < BulkLanePermits+MaxCoordinatorWaiters; i++ {
			bulkFlights = append(bulkFlights, launchLane(c, bulkCtx, LaneBulk, Scope{}, "auth-files", bulkEntered, i))
			synctest.Wait()
		}
		if len(bulkEntered) != BulkLanePermits || c.lanes[LaneBulk].queue.Len() != MaxCoordinatorWaiters {
			t.Fatalf("unexpected bulk state: active=%d queue=%d", len(bulkEntered), c.lanes[LaneBulk].queue.Len())
		}
		wantError(t, c.WithLanePermit(bulkCtx, LaneBulk, Scope{}, "auth-files", func() error {
			t.Fatal("bulk overflow reached wire")
			return nil
		}), domain.RequestRejected, domain.Local, 0)

		// While LaneBulk is 100% saturated (2 active + 64 waiters), LaneInteractive
		// admits 4 concurrent interactive requests immediately and enforces its own 64-waiter cap.
		interEntered := make(chan int, InteractiveLanePermits)
		var interFlights []inflight
		for i := 0; i < InteractiveLanePermits+MaxCoordinatorWaiters; i++ {
			interFlights = append(interFlights, launchLane(c, interCtx, LaneInteractive, Scope{}, "credentials", interEntered, i))
			synctest.Wait()
		}
		if len(interEntered) != InteractiveLanePermits || c.lanes[LaneInteractive].queue.Len() != MaxCoordinatorWaiters {
			t.Fatalf("unexpected interactive state: active=%d queue=%d", len(interEntered), c.lanes[LaneInteractive].queue.Len())
		}
		wantError(t, c.WithLanePermit(interCtx, LaneInteractive, Scope{}, "credentials", func() error {
			t.Fatal("interactive overflow reached wire")
			return nil
		}), domain.RequestRejected, domain.Local, 0)

		cancelBulk()
		cancelInter()
		for i, f := range bulkFlights {
			if i < BulkLanePermits {
				f.exit <- nil
			}
			<-f.done
		}
		for i, f := range interFlights {
			if i < InteractiveLanePermits {
				f.exit <- nil
			}
			<-f.done
		}
		if c.lanes[LaneBulk].active != 0 || c.lanes[LaneBulk].queue.Len() != 0 ||
			c.lanes[LaneInteractive].active != 0 || c.lanes[LaneInteractive].queue.Len() != 0 {
			t.Fatal("permit leak after dual-lane drain")
		}
	})
}

func TestT13b_SubRoute403IsolationDoesNotBlockCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewManagementCoordinator(nil)
		ctx := t.Context()

		var logCalls, credCalls, pluginCalls atomic.Int32
		err := c.WithLanePermit(ctx, LaneInteractive, Scope{}, "/v8/management/observability/logs", func() error {
			logCalls.Add(1)
			return httpFailure(403, nil, domain.Management, time.Now())
		})
		wantError(t, err, domain.ManagementForbidden, domain.Management, 403)

		if c.AuthState() != AuthHealthy {
			t.Fatalf("sub-route 403 poisoned node authState: got %v", c.AuthState())
		}
		if e := c.Check(Scope{}); e != nil {
			t.Fatalf("node-wide Check failed after sub-route 403: %v", e)
		}
		wantError(t, c.CheckRoute(Scope{}, "observability/logs"), domain.ManagementForbidden, domain.Management, 403)

		// Subsequent observability/logs call within 5m is blocked without hitting wire.
		wantError(t, c.WithLanePermit(ctx, LaneInteractive, Scope{}, "observability/logs", func() error {
			logCalls.Add(1)
			return nil
		}), domain.ManagementForbidden, domain.Management, 403)
		if logCalls.Load() != 1 {
			t.Fatalf("blocked sub-route hit wire %d times", logCalls.Load())
		}

		// Meanwhile credentials, config, and other sub-routes continue working 100%.
		if err := c.WithLanePermit(ctx, LaneInteractive, Scope{}, "credentials", func() error {
			credCalls.Add(1)
			return nil
		}); err != nil || credCalls.Load() != 1 {
			t.Fatalf("credentials blocked by observability/logs 403: err=%v calls=%d", err, credCalls.Load())
		}
		if err := c.WithLanePermit(ctx, LaneBulk, Scope{}, "plugins", func() error {
			pluginCalls.Add(1)
			return nil
		}); err != nil || pluginCalls.Load() != 1 {
			t.Fatalf("plugins blocked by observability/logs 403: err=%v calls=%d", err, pluginCalls.Load())
		}

		// Still isolated at 4m59s; expires cleanly at 5m.
		time.Sleep(RouteForbiddenTTL - time.Second)
		wantError(t, c.CheckRoute(Scope{}, "observability/logs"), domain.ManagementForbidden, domain.Management, 403)
		time.Sleep(time.Second)
		if err := c.WithLanePermit(ctx, LaneInteractive, Scope{}, "observability/logs", func() error {
			logCalls.Add(1)
			return nil
		}); err != nil || logCalls.Load() != 2 {
			t.Fatalf("sub-route 403 did not expire after 5m: err=%v calls=%d", err, logCalls.Load())
		}
	})
}

func TestT13b_AuthBackoffHalfOpenSingleProbeAndReset(t *testing.T) {
	for _, tc := range []struct {
		name   string
		route  string
		status int
		kind   domain.ErrorKind
	}{
		{"401-on-subroute", "observability/logs", 401, domain.ManagementUnauthorized},
		{"403-on-root-config", "config", 403, domain.ManagementForbidden},
		{"403-on-root-credentials", "credentials", 403, domain.ManagementForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := NewManagementCoordinator(nil)
				ctx := t.Context()
				authErr := httpFailure(tc.status, nil, domain.Management, time.Now())

				// Initial failure -> AuthOpen for 5s.
				wantError(t, c.WithLanePermit(ctx, LaneInteractive, Scope{}, tc.route, func() error {
					return authErr
				}), tc.kind, domain.Management, tc.status)
				if c.AuthState() != AuthOpen {
					t.Fatalf("expected AuthOpen, got %v", c.AuthState())
				}

				// Verify exponential backoff steps: 5s -> 15s -> 30s -> 60s,
				// with strictly 1 singleflight probe admitted at each Half-Open transition.
				for _, step := range []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second} {
					time.Sleep(step - 100*time.Millisecond)
					if c.AuthState() != AuthOpen {
						t.Fatalf("circuit opened early before %v", step)
					}
					wantError(t, c.WithLanePermit(ctx, LaneInteractive, Scope{}, "credentials", func() error {
						t.Fatal("wire reached during AuthOpen")
						return nil
					}), tc.kind, domain.Management, tc.status)

					time.Sleep(100 * time.Millisecond)
					if c.AuthState() != AuthHalfOpen {
						t.Fatalf("expected AuthHalfOpen after %v, got %v", step, c.AuthState())
					}

					var activeProbes, maxProbes, wireHits atomic.Int32
					probeEntered := make(chan struct{})
					probeRelease := make(chan error, 1)
					const callers = 8
					results := make(chan error, callers)

					for i := 0; i < callers; i++ {
						lane := LaneInteractive
						if i%2 == 1 {
							lane = LaneBulk
						}
						go func(l Lane) {
							results <- c.WithLanePermit(ctx, l, Scope{}, "credentials", func() error {
								cur := activeProbes.Add(1)
								for {
									prev := maxProbes.Load()
									if cur <= prev || maxProbes.CompareAndSwap(prev, cur) {
										break
									}
								}
								if wireHits.Add(1) == 1 {
									close(probeEntered)
								}
								defer activeProbes.Add(-1)
								return <-probeRelease
							})
						}(lane)
					}

					<-probeEntered
					synctest.Wait()
					if wireHits.Load() != 1 || maxProbes.Load() != 1 {
						t.Fatalf("Half-Open thundering herd: wireHits=%d maxProbes=%d", wireHits.Load(), maxProbes.Load())
					}

					// Fail the probe -> all 8 concurrent callers fail fast without a 2nd wire hit,
					// and backoff advances to the next step.
					probeRelease <- authErr
					for i := 0; i < callers; i++ {
						wantError(t, <-results, tc.kind, domain.Management, tc.status)
					}
					if wireHits.Load() != 1 || c.AuthState() != AuthOpen {
						t.Fatalf("expected 1 total probe hit and re-opened AuthOpen, got hits=%d state=%v",
							wireHits.Load(), c.AuthState())
					}
				}

				// Now at 60s step: verify blocked at 59.9s, then Half-Open single probe heals on 200 OK!
				time.Sleep(59*time.Second + 900*time.Millisecond)
				if c.AuthState() != AuthOpen {
					t.Fatal("60s backoff expired early")
				}
				time.Sleep(100 * time.Millisecond)
				if c.AuthState() != AuthHalfOpen {
					t.Fatalf("expected AuthHalfOpen at 60s, got %v", c.AuthState())
				}

				var healWireHits, concurrentDuringProbe atomic.Int32
				probeStarted := make(chan struct{})
				allowHeal := make(chan struct{})
				const healCallers = 6
				healDone := make(chan error, healCallers)

				for i := 0; i < healCallers; i++ {
					lane := LaneInteractive
					if i >= 4 {
						lane = LaneBulk
					}
					go func(l Lane) {
						healDone <- c.WithLanePermit(ctx, l, Scope{}, "credentials", func() error {
							if healWireHits.Add(1) == 1 {
								concurrentDuringProbe.Add(1)
								close(probeStarted)
								<-allowHeal
								concurrentDuringProbe.Add(-1)
								return nil
							}
							if concurrentDuringProbe.Load() != 0 {
								t.Error("concurrent caller entered wire before Half-Open probe healed")
							}
							return nil
						})
					}(lane)
				}

				<-probeStarted
				synctest.Wait()
				if healWireHits.Load() != 1 {
					t.Fatalf("expected single probe during Half-Open, got %d", healWireHits.Load())
				}
				close(allowHeal)
				for i := 0; i < healCallers; i++ {
					if err := <-healDone; err != nil {
						t.Fatalf("caller failed after Half-Open heal: %v", err)
					}
				}
				if healWireHits.Load() != healCallers || c.AuthState() != AuthHealthy {
					t.Fatalf("expected all %d callers to succeed and AuthHealthy, got hits=%d state=%v",
						healCallers, healWireHits.Load(), c.AuthState())
				}

				// Because healing reset backoff index to 0, a new failure opens for 5s (not 60s).
				wantError(t, c.WithLanePermit(ctx, LaneInteractive, Scope{}, tc.route, func() error {
					return authErr
				}), tc.kind, domain.Management, tc.status)
				time.Sleep(5 * time.Second)
				if c.AuthState() != AuthHalfOpen {
					t.Fatalf("backoff index did not reset to 5s after heal: state=%v", c.AuthState())
				}

				// Re-open and poison a sub-route, then verify ResetAuthCircuit heals everything in 0ms.
				wantError(t, c.WithLanePermit(ctx, LaneInteractive, Scope{}, tc.route, func() error {
					return authErr
				}), tc.kind, domain.Management, tc.status)
				c.RecordManagementStatus("plugins", 403, nil)
				c.ResetAuthCircuit()

				if c.AuthState() != AuthHealthy || c.CheckRoute(Scope{}, "plugins") != nil || c.Check(Scope{}) != nil {
					t.Fatal("ResetAuthCircuit did not immediately clear auth and sub-route 403 state")
				}

				// AcquireLane + RecordManagementStatus lease lifecycle check.
				rel, err := c.AcquireLane(ctx, LaneInteractive, "config")
				if err != nil {
					t.Fatal(err)
				}
				c.RecordManagementStatus("config", 200, nil)
				rel()
				rel() // idempotent release
				if c.lanes[LaneInteractive].active != 0 {
					t.Fatal("AcquireLane release leaked permit")
				}
			})
		})
	}
}

func limited(l domain.Layer, d time.Duration) error {
	e := failure(domain.RateLimited, l, 429)
	if d != 0 {
		t := time.Now().Add(d)
		e.RetryAt = &t
	}
	return e
}

func TestScopedCooldowns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewManagementCoordinator(nil)
		ctx := t.Context()
		cap1, cap2 := NewAnonymousCAPScope(), NewAnonymousCAPScope()
		a, b := AccountScope("a"), AccountScope("b")
		for _, tc := range []struct {
			s      Scope
			l      domain.Layer
			delay  time.Duration
			others []Scope
		}{{cap1, domain.CAPResource, -time.Hour, []Scope{cap2, {}, a}}, {a, domain.Upstream, 0, []Scope{b, {}, cap2}}} {
			ce := wantError(t, c.WithPermit(ctx, tc.s, func() error { return limited(tc.l, tc.delay) }), domain.RateLimited, tc.l, 429)
			if !ce.RetryAt.Equal(time.Now().Add(time.Minute)) {
				t.Fatal(ce.RetryAt)
			}
			wantError(t, c.WithPermit(ctx, tc.s, func() error { t.Fatal("blocked operation reached wire"); return nil }), domain.RateLimited, tc.l, 429)
			for _, s := range tc.others {
				if e := c.Check(s); e != nil {
					t.Fatal(e)
				}
			}
		}
		time.Sleep(time.Minute)
		if c.Check(cap1) != nil || c.Check(a) != nil {
			t.Fatal("expired cooldown")
		}
		// INV-013: anonymous CAP 401/403 never opens management authState.
		for _, status := range []int{401, 403} {
			capErr := httpFailure(status, nil, domain.CAPResource, time.Now())
			wantError(t, c.WithPermit(ctx, cap1, func() error { return capErr }), domain.ResourceRejected, domain.CAPResource, status)
			if c.AuthState() != AuthHealthy || c.Check(Scope{}) != nil {
				t.Fatalf("anonymous CAP %d opened management authState", status)
			}
		}
		_, e := UnwrapAPICallEnvelope([]byte(`{"status_code":403}`), time.Now())
		wantError(t, c.WithPermit(ctx, a, func() error { return e }), domain.UpstreamUnauthorized, domain.Upstream, 403)
		if c.Check(a) != nil || c.Check(Scope{}) != nil {
			t.Fatal("upstream auth polluted management")
		}
	})
}

func TestLaterDeadlineWins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, s := range []Scope{{}, AccountScope("a"), NewAnonymousCAPScope()} {
			c := NewManagementCoordinator(nil)
			limit := InteractiveLanePermits
			if s.capClient != nil {
				limit = BulkLanePermits
			}
			ent := make(chan int, limit)
			var fs []inflight
			durations := []time.Duration{time.Minute, 3 * time.Minute, 2 * time.Minute}
			if limit == 2 {
				durations = []time.Duration{time.Minute, 3 * time.Minute}
			}
			for i := range durations {
				fs = append(fs, launch(c, t.Context(), s, ent, i))
				<-ent
			}
			for i, d := range durations {
				fs[i].exit <- limited(s.layer(), d)
				<-fs[i].done
			}
			ce := wantError(t, c.Check(s), domain.RateLimited, s.layer(), 429)
			if !ce.RetryAt.Equal(time.Now().Add(3 * time.Minute)) {
				t.Fatal("shortened cooldown")
			}
			if s == (Scope{}) {
				wantError(t, c.Check(AccountScope("x")), domain.RateLimited, domain.Management, 429)
			}
			*ce.RetryAt = time.Time{}
			if c.Check(s) == nil {
				t.Fatal("caller changed circuit state")
			}
			time.Sleep(3 * time.Minute)
			if c.Check(s) != nil {
				t.Fatal("deadline failed to expire")
			}
		}
	})
}
