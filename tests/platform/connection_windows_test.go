package platform_test

import (
	"bytes"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/platform/secret"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fault struct {
	ports.SecretStore
	failID string
}

func (f *fault) Delete(ns ports.Namespace, id string) error {
	e := f.SecretStore.Delete(ns, id)
	if e == nil && id == f.failID {
		return ports.ErrStorageUnavailable
	}
	return e
}

type prefs struct{ v ports.ConnectionPreferences }

func (p *prefs) Load() (ports.ConnectionPreferences, error) { return p.v, nil }
func (p *prefs) Save(v ports.ConnectionPreferences) error   { p.v = v; return nil }

type inventory struct{}

func (inventory) Do(*http.Request, domain.Layer) (ports.HTTPResponse, error) {
	return ports.HTTPResponse{StatusCode: 200, Body: []byte("[]")}, nil
}
func TestWP06DPAPI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vault")
	v := secret.Store{Dir: dir}
	f := &fault{SecretStore: v}
	p := &prefs{}
	m := connection.New(f, p, inventory{}, ports.SystemClock{})
	connect := func(host, outcome string) {
		s, _ := domain.NewCPAServer("https://" + host + ".invalid")
		if _, e := m.Connect(s, []byte("wp06-synthetic-"+host), true); e != nil {
			t.Fatal(e)
		}
		deadline := time.After(4 * time.Second)
		for {
			snap, ch := m.Watch()
			if snap.LastAttempt == outcome {
				break
			}
			select {
			case <-ch:
			case <-deadline:
				t.Fatal(snap)
			}
		}
	}
	connect("a", "accepted")
	const id = "https://a.invalid"
	f.failID = id
	connect("b", "failed")
	b, e := v.Get(ports.Management, id)
	if e != nil || string(b) != "wp06-synthetic-a" || p.v.Saved != id {
		t.Fatal("DPAPI baseline was not restored", e)
	}
	if _, e = v.Get(ports.Management, "https://b.invalid"); !errors.Is(e, ports.ErrNotFound) {
		t.Fatal("candidate not removed")
	}
	files, e := os.ReadDir(dir)
	if e != nil || len(files) != 1 {
		t.Fatal("expected one ciphertext")
	}
	path := filepath.Join(dir, files[0].Name())
	cipher, e := os.ReadFile(path)
	if e != nil || len(cipher) < 10 || bytes.Contains(cipher, b) {
		t.Fatal("invalid ciphertext")
	}
	cipher[len(cipher)-1] ^= 1
	if e = os.WriteFile(path, cipher, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = v.Get(ports.Management, id); !errors.Is(e, ports.ErrDecryptFailed) {
		t.Fatal("tampering not detected", e)
	}
	restart := connection.New(v, p, inventory{}, ports.SystemClock{})
	s, e := restart.Restore()
	if !errors.Is(e, ports.ErrDecryptFailed) || s.State != "unconfigured" || s.LastError != "decrypt_failed" {
		t.Fatal("restore failed open", s, e)
	}
	after, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(cipher, after) {
		t.Fatal("restore overwrote damaged record")
	}
}
