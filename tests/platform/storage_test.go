package platform_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
	_ "modernc.org/sqlite"
)

func TestQueueAndRollback(t *testing.T) {
	ctx := context.Background()
	s, e := storage.OpenSpike(ctx, filepath.Join(t.TempDir(), "中文 # %.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if e := s.Insert(ctx, storage.Document{ID: int64(i + 1), Body: `共同词 "可见"`}); e != nil {
				t.Error(e)
			}
			if _, e := s.Search(ctx, "共同词"); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	ids, e := s.Search(ctx, `共同词 "可见"`)
	if e != nil || len(ids) != 32 {
		t.Fatalf("hits=%d err=%v", len(ids), e)
	}
	if e := s.Insert(ctx, storage.Document{ID: 99, Body: "rollback"}, storage.Document{ID: 1, Body: "duplicate"}); e == nil {
		t.Fatal("duplicate committed")
	}
	if hits, e := s.Search(ctx, "rollback"); e != nil || len(hits) != 0 {
		t.Fatal(hits, e)
	}
	if e := s.Insert(ctx, storage.Document{ID: 99, Body: "committed"}); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{`missing" OR 共同词`, "***", "() : +-"} {
		if got, e := s.Search(ctx, q); e != nil || len(got) != 0 {
			t.Fatalf("query %q: %v %v", q, got, e)
		}
	}
}
func TestUncleanExit(t *testing.T) {
	const key = "M0_WAL_CHILD_PATH"
	ctx := context.Background()
	if p := os.Getenv(key); p != "" {
		s, e := storage.OpenSpike(ctx, p)
		if e != nil {
			t.Fatal(e)
		}
		if e = s.Insert(ctx, storage.Document{ID: 7, Body: "恢复"}); e != nil {
			t.Fatal(e)
		}
		os.Exit(23)
	}
	p := filepath.Join(t.TempDir(), "crash.db")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUncleanExit$")
	cmd.Env = append(os.Environ(), key+"="+p)
	out, e := cmd.CombinedOutput()
	if ex, ok := e.(*exec.ExitError); !ok || ex.ExitCode() != 23 {
		t.Fatalf("child: %v %s", e, out)
	}
	if st, e := os.Stat(p + "-wal"); e != nil || st.Size() == 0 {
		t.Fatal("missing live WAL", e)
	}
	s, e := storage.OpenSpike(ctx, p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	hits, e := s.Search(ctx, "恢复")
	if e != nil || !slices.Equal(hits, []int64{7}) {
		t.Fatal(hits, e)
	}
}
func TestRejectCorrupt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bad.db")
	before := fmt.Sprintf("%04096s", "not a database")
	if e := os.WriteFile(p, []byte(before), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := storage.OpenSpike(t.Context(), p)
	if e == nil {
		s.Close()
		t.Fatal("accepted corrupt DB")
	}
	after, e := os.ReadFile(p)
	if e != nil || string(after) != before {
		t.Fatal("corrupt DB replaced", e)
	}
}
