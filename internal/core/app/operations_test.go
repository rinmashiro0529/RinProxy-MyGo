package app_test

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/app"
)

func watch(t *testing.T, r *app.OperationRegistry, id, n string) (<-chan app.Frame, func()) {
	t.Helper()
	q, close, err := r.Watch(id, n)
	if err != nil {
		t.Fatal(err)
	}
	return q, close
}
func snapshot(t *testing.T, r *app.OperationRegistry, id string) app.Snapshot {
	t.Helper()
	s, err := r.GetSnapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func waitEnd(t *testing.T, r *app.OperationRegistry, id string) app.Snapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s := snapshot(t, r, id)
		if s.State != "running" {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatal("no terminal")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOverflowAndSnapshotWatchRace(t *testing.T) {
	r := app.NewOperationRegistry()
	defer r.ChangeEpoch()
	var starts atomic.Int32
	steps := make(chan string)
	ack := make(chan struct{})
	k, err := r.Start(func(ctx context.Context, write func(string) error) error {
		starts.Add(1)
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case s, ok := <-steps:
				if !ok {
					return nil
				}
				if err := write(s); err != nil {
					return err
				}
				select {
				case ack <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	push := func(s string) { steps <- s; <-ack }
	q, stop := watch(t, r, k.OperationID, "0")
	defer stop()
	for i := 0; i < app.QueueDepth+2; i++ {
		push("甲")
	}
	if len(q) != app.QueueDepth {
		t.Fatalf("depth %d", len(q))
	}
	var marker bool
	for f := range q {
		marker = f.Kind == "resyncRequired"
	}
	if !marker {
		t.Fatal("overflow without marker")
	}
	stale, release := watch(t, r, k.OperationID, "0")
	if f := <-stale; f.Kind != "resyncRequired" {
		t.Fatal(f)
	}
	release()
	s := snapshot(t, r, k.OperationID)
	push("乙")
	q2, release2 := watch(t, r, k.OperationID, s.Seq)
	push("丙")
	release2()
	s2 := snapshot(t, r, k.OperationID)
	q3, release3 := watch(t, r, k.OperationID, s2.Seq)
	defer release3()
	push("丁")
	close(steps)
	var suffix string
	for f := range q2 {
		suffix += f.Payload
	}
	if suffix != "乙丙" {
		t.Fatalf("replay/live %q", suffix)
	}
	var terminals int
	for f := range q3 {
		if f.Kind == "text" {
			s2.Text += f.Payload
		} else if f.Kind == "terminal" && f.Payload == "completed" {
			terminals++
		}
	}
	if want := strings.Repeat("甲", app.QueueDepth+2) + "乙丙丁"; s2.Text != want || snapshot(t, r, k.OperationID).Text != want || starts.Load() != 1 || terminals != 1 {
		t.Fatal("resync mismatch")
	}
}

func TestEpochAnd100ConcurrentCancels(t *testing.T) {
	r := app.NewOperationRegistry()
	defer r.ChangeEpoch()
	base := runtime.NumGoroutine()
	block := func(ctx context.Context, _ func(string) error) error { <-ctx.Done(); return ctx.Err() }
	old, err := r.Start(block)
	if err != nil {
		t.Fatal(err)
	}
	q, _ := watch(t, r, old.OperationID, "0")
	r.ChangeEpoch()
	if _, ok := <-q; ok {
		t.Fatal("stale subscription")
	}
	for i := 0; i < 100; i++ {
		k, err := r.Start(block)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Cancel(old.Epoch, k.OperationID); !errors.Is(err, app.ErrUnknown) {
			t.Fatal("wrong epoch accepted")
		}
		if s := snapshot(t, r, k.OperationID); s.State != "running" {
			t.Fatal(s)
		}
		q, stop := watch(t, r, k.OperationID, "0")
		var wg sync.WaitGroup
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := r.Cancel(k.Epoch, k.OperationID); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		s := waitEnd(t, r, k.OperationID)
		if s.State != "cancelled" || s.Seq != "1" {
			t.Fatal(s)
		}
		f := <-q
		if f.Kind != "terminal" || f.Payload != "cancelled" {
			t.Fatal(f)
		}
		if _, ok := <-q; ok {
			t.Fatal("duplicate terminal")
		}
		stop()
	}
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	end := runtime.NumGoroutine()
	t.Logf("100 tasks x 8 cancel; goroutines baseline=%d end=%d", base, end)
	if end > base {
		t.Fatal("goroutines not recovered")
	}
}

func TestPacedWorkload(t *testing.T) {
	if os.Getenv("M0_PACED") != "1" {
		t.Skip("set M0_PACED=1 for 60s load")
	}
	r := app.NewOperationRegistry()
	defer r.ChangeEpoch()
	start := make(chan struct{})
	k, err := r.Start(func(ctx context.Context, write func(string) error) error {
		<-start
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for i := 0; i < 6000; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
			if err := write("甲"); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	q, stop := watch(t, r, k.OperationID, "0")
	defer stop()
	slow, stopSlow := watch(t, r, k.OperationID, "0")
	defer stopSlow()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base := m.HeapAlloc
	peak := base
	started := time.Now()
	close(start)
	var i, terminal, peakQueue int
	var text strings.Builder
	for f := range q {
		i++
		if f.Epoch != k.Epoch || f.OperationID != k.OperationID || f.Version != 1 || f.Seq != strconv.Itoa(i) {
			t.Fatal(f)
		}
		switch f.Kind {
		case "text":
			text.WriteString(f.Payload)
		case "terminal":
			if f.Payload != "completed" {
				t.Fatal(f)
			}
			terminal++
		default:
			t.Fatal(f)
		}
		if d := len(slow); d > peakQueue {
			peakQueue = d
		}
		if i%100 == 0 {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak {
				peak = m.HeapAlloc
			}
		}
	}
	if text.String() != strings.Repeat("甲", 6000) || snapshot(t, r, k.OperationID).Text != text.String() || terminal != 1 || peakQueue != app.QueueDepth {
		t.Fatal("load mismatch")
	}
	t.Logf("6000 text + %d terminal, elapsed=%v max_slow_queue=%d heap_base=%d heap_sample_peak=%d", terminal, time.Since(started), peakQueue, base, peak)
}
