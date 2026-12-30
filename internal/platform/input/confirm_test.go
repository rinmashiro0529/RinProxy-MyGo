package input

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/core/ports"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestConfirmationBoundAndOnce(t *testing.T) {
	now := time.Now()
	accept := true
	p := ports.ConfirmPlan{
		Action:          "delete",
		Target:          "https://cpa.invalid",
		Summary:         "remove entry 2 (intent A)",
		RiskLevel:       "L3",
		Irreversible:    true,
		DiffItems:       []ports.ConfirmDiffItem{{Field: "proxy-url", Before: "http://old.invalid:8080", After: "<empty>"}},
		BlastRadius:     "single-node",
		TargetEpoch:     "epoch-7",
		PolicyScope:     "runtime.proxy",
		LeaseTTLSeconds: 120,
	}
	r := NewConfirm(func(_ context.Context, o uintptr, plan ports.ConfirmPlan) (bool, error) {
		if o != 42 || !reflect.DeepEqual(p, plan) {
			t.Fatal("wrong native plan")
		}
		return accept, nil
	}, func() time.Time { return now })
	for _, mode := range []string{"ok", "owner", "hash", "diff_tampered", "expired", "cancel", "invalidate"} {
		accept = mode != "cancel"
		h, e := r.PromptConfirm(t.Context(), 42, p)
		if e != nil {
			t.Fatal(e)
		}
		if !accept {
			if !h.Cancelled || h.HandleID != "" {
				t.Fatal(mode)
			}
			continue
		}
		o := uintptr(42)
		hash := p.Hash()
		switch mode {
		case "owner":
			o++
		case "hash":
			changed := p
			changed.Irreversible = false
			hash = changed.Hash()
		case "diff_tampered":
			changed := p
			changed.DiffItems = []ports.ConfirmDiffItem{{Field: "proxy-url", Before: "http://old.invalid:8080", After: "http://evil.invalid:8080"}}
			hash = changed.Hash()
		case "expired":
			now = now.Add(2 * time.Minute)
		case "invalidate":
			r.InvalidateOwner(42)
		}
		if e = r.ConsumeConfirm(o, hash, h.HandleID); (e == nil) != (mode == "ok") {
			t.Fatal(mode, e)
		}
		if !errors.Is(r.ConsumeConfirm(42, p.Hash(), h.HandleID), ErrHandle) {
			t.Fatal("replay")
		}
	}
}

func TestAdminSecretIsolationAndZeroing(t *testing.T) {
	var raw []byte
	d := func(context.Context, uintptr, string) ([]byte, bool, error) { return raw, false, nil }
	r := NewAdminSecret(d, time.Now, time.Minute)
	for _, v := range []string{"", "x\n", "\xff", strings.Repeat("x", 4097), " 有效凭据 "} {
		raw = []byte(v)
		h, e := r.Prompt(t.Context(), 1, "cpa")
		if !bytes.Equal(raw, make([]byte, len(raw))) {
			t.Fatal("dialog bytes retained")
		}
		if v != " 有效凭据 " {
			if e == nil {
				t.Fatal("accepted bad input")
			}
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		for _, other := range []*Registry{New(d, time.Now, time.Minute), NewSearch(d, time.Now, time.Minute)} {
			if _, e := other.Consume(1, "cpa", h.HandleID); e == nil {
				t.Fatal("cross purpose")
			}
		}
		held := r.raw
		b, e := r.Consume(1, "cpa", h.HandleID)
		if !bytes.Equal(held, make([]byte, len(held))) {
			t.Fatal("consumption did not wipe registry buffer")
		}
		if e != nil || string(b) != v || r.raw != nil {
			t.Fatal("ownership transfer")
		}
		clear(b)
		if _, e := r.Consume(1, "cpa", h.HandleID); e == nil {
			t.Fatal("replay")
		}
	}

	// Verify InvalidateOwner wipes held buffer and invalidates handle immediately.
	raw = []byte("ephemeral-window-secret")
	h, err := r.Prompt(t.Context(), 99, "cpa")
	if err != nil {
		t.Fatal(err)
	}
	held := r.raw
	r.InvalidateOwner(77) // wrong owner must not drop owner=99
	if r.raw == nil {
		t.Fatal("unrelated owner invalidation dropped secret")
	}
	r.InvalidateOwner(99)
	if !bytes.Equal(held, make([]byte, len(held))) || r.raw != nil {
		t.Fatal("InvalidateOwner did not zero and clear secret bytes")
	}
	if _, err := r.Consume(99, "cpa", h.HandleID); !errors.Is(err, ErrHandle) {
		t.Fatalf("expected ErrHandle after InvalidateOwner, got %v", err)
	}
}
