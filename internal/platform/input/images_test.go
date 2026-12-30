package input

import (
	"cpa-quota-mygo/internal/core/chat"
	"errors"
	"testing"
	"time"
)

func TestImageBatchAtomicScopeAndExpiry(t *testing.T) {
	now := time.Now()
	r := NewImageRegistry(func() time.Time { return now })
	a, expires, _ := r.Put(1, "", "e", []byte{1})
	b, _, _ := r.Put(1, "c", "e", []byte{2})
	if !expires.Equal(now.Add(2 * time.Minute)) {
		t.Fatal(expires)
	}
	check := func(owner uintptr, c, e string, ids ...string) {
		t.Helper()
		if err := r.With(owner)(c, e, ids, func([][]byte) error { t.Fatal("invalid batch committed"); return nil }); err != chat.ErrInput {
			t.Fatal(err)
		}
	}
	check(1, "c", "e", a)
	r.BindDraft(1, "e", "c")
	check(2, "c", "e", a)
	check(1, "other", "e", a)
	check(1, "c", "other", a)
	check(1, "c", "e", a, a)
	check(1, "c", "e", a, "unknown")
	failed := errors.New("storage failure")
	if err := r.With(1)("c", "e", []string{a, b}, func([][]byte) error { return failed }); err != failed {
		t.Fatal(err)
	}
	if err := r.With(1)("c", "e", []string{b, a}, func(v [][]byte) error {
		if len(v) != 2 || v[0][0] != 2 || v[1][0] != 1 {
			t.Fatal("order")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(1, "c", "e", a)
	a, _, _ = r.Put(1, "c", "e", nil)
	now = now.Add(2 * time.Minute)
	check(1, "c", "e", a)
}
