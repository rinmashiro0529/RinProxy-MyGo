package input

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func staticDialog(secret []byte) Dialog {
	return func(context.Context, uintptr, string) ([]byte, bool, error) {
		return bytes.Clone(secret), false, nil
	}
}

func TestSearchPromptTrimsAndMasks(t *testing.T) {
	const target = "https://search.invalid/api"
	reg := NewSearch(staticDialog([]byte("  search-key-密钥  ")), time.Now, time.Minute)
	result, err := reg.Prompt(context.Background(), 7, target)
	if err != nil {
		t.Fatal(err)
	}
	if result.Cancelled || result.HandleID == "" || result.Hint != "••••" {
		t.Fatalf("unexpected prompt result: %+v", result)
	}
	got, err := reg.Consume(7, target, result.HandleID)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(got)
	if string(got) != "search-key-密钥" {
		t.Fatalf("unexpected secret: %q", got)
	}
}

func TestPurposeBucketsAreIsolated(t *testing.T) {
	constructors := []struct {
		name      string
		construct func(Dialog, func() time.Time, time.Duration) *Registry
	}{
		{"management", New},
		{"search", NewSearch},
		{"adminSecret", NewAdminSecret},
	}
	const owner = uintptr(11)
	const target = "https://target.invalid/api"
	registries := make([]*Registry, len(constructors))
	handles := make([]string, len(constructors))
	for i, ctor := range constructors {
		registries[i] = ctor.construct(staticDialog([]byte("bucket-secret")), time.Now, time.Minute)
		result, err := registries[i].Prompt(context.Background(), owner, target)
		if err != nil {
			t.Fatalf("%s prompt: %v", ctor.name, err)
		}
		if result.HandleID == "" {
			t.Fatalf("%s prompt returned no handle", ctor.name)
		}
		handles[i] = result.HandleID
	}
	for source, handle := range handles {
		for destination, registry := range registries {
			if source == destination {
				continue
			}
			if _, err := registry.Consume(owner, target, handle); !errors.Is(err, ErrHandle) {
				t.Fatalf("%s handle accepted by %s: %v", constructors[source].name, constructors[destination].name, err)
			}
		}
	}
	for i, registry := range registries {
		secret, err := registry.Consume(owner, target, handles[i])
		if err != nil {
			t.Fatalf("%s handle rejected by its own bucket: %v", constructors[i].name, err)
		}
		clear(secret)
	}
}

func TestSearchConsumeTargetMismatchDropsHandle(t *testing.T) {
	const owner = uintptr(13)
	const target = "https://search.invalid/api"
	reg := NewSearch(staticDialog([]byte("search-secret")), time.Now, time.Minute)
	result, err := reg.Prompt(context.Background(), owner, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = reg.Consume(owner, "https://other.invalid/api", result.HandleID); !errors.Is(err, ErrHandle) {
		t.Fatalf("wrong target accepted: %v", err)
	}
	if _, err = reg.Consume(owner, target, result.HandleID); !errors.Is(err, ErrHandle) {
		t.Fatalf("handle survived target mismatch: %v", err)
	}
}

func TestSearchConsumeOnce(t *testing.T) {
	const owner = uintptr(17)
	const target = "https://search.invalid/api"
	reg := NewSearch(staticDialog([]byte("search-secret")), time.Now, time.Minute)
	result, err := reg.Prompt(context.Background(), owner, target)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := reg.Consume(owner, target, result.HandleID)
	if err != nil {
		t.Fatal(err)
	}
	clear(secret)
	if _, err = reg.Consume(owner, target, result.HandleID); !errors.Is(err, ErrHandle) {
		t.Fatalf("handle consumed twice: %v", err)
	}
}

func TestSearchConsumeTTLExpiryDropsHandle(t *testing.T) {
	const owner = uintptr(19)
	const target = "https://search.invalid/api"
	reg := NewSearch(staticDialog([]byte("search-secret")), time.Now, 20*time.Millisecond)
	result, err := reg.Prompt(context.Background(), owner, target)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		reg.mu.Lock()
		dropped := reg.id == "" && reg.raw == nil
		reg.mu.Unlock()
		if dropped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("handle was not cleared after ttl")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if _, err = reg.Consume(owner, target, result.HandleID); !errors.Is(err, ErrHandle) {
		t.Fatalf("expired handle accepted: %v", err)
	}
}

func TestSearchRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name   string
		secret []byte
	}{
		{"crlf", []byte("search\r\nkey")},
		{"nul", []byte("search\x00key")},
		{"whitespace", []byte(" \t\r\n")},
		{"too long", []byte(strings.Repeat("a", 4097))},
		{"invalid utf8", []byte{'s', 0xff, 'e'}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := NewSearch(staticDialog(tt.secret), time.Now, time.Minute)
			result, err := reg.Prompt(context.Background(), 23, "https://search.invalid/api")
			if !errors.Is(err, ErrInput) {
				t.Fatalf("expected ErrInput, got %v", err)
			}
			if result.Cancelled || result.HandleID != "" || result.Hint != "" {
				t.Fatalf("invalid input produced a result: %+v", result)
			}
		})
	}
}

func TestSearchPromptCancelled(t *testing.T) {
	reg := NewSearch(func(context.Context, uintptr, string) ([]byte, bool, error) {
		return nil, true, nil
	}, time.Now, time.Minute)
	result, err := reg.Prompt(context.Background(), 29, "https://search.invalid/api")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Cancelled || result.HandleID != "" || result.Hint != "" {
		t.Fatalf("unexpected cancellation result: %+v", result)
	}
}
