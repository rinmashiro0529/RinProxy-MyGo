package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/platform/secret"
	_ "modernc.org/sqlite"
)

const (
	firstClient  = "synthetic-first-client"
	secondClient = "synthetic-second-client"
	testServer   = "https://recovery.invalid/team"
)

type inferenceWire struct {
	beforeCatalog                     func()
	multi                             bool
	discovered, catalogs, generations atomic.Int32
	code                              atomic.Int32
	catalog                           atomic.Value
	expect                            atomic.Value
}

func (w *inferenceWire) Do(r *http.Request, _ domain.Layer) (ports.HTTPResponse, error) {
	body := `[]`
	if strings.HasSuffix(r.URL.Path, "/api-keys") {
		w.discovered.Add(1)
		keys := []string{firstClient}
		if w.multi {
			keys = append(keys, secondClient)
		}
		b, _ := json.Marshal(keys)
		body = string(b)
	}
	return ports.HTTPResponse{StatusCode: 200, Body: []byte(body)}, nil
}

func (w *inferenceWire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != testServer+"/v1/models" {
		w.generations.Add(1)
		return nil, errors.New("unexpected request")
	}
	w.catalogs.Add(1)
	if w.beforeCatalog != nil {
		w.beforeCatalog()
	}
	if r.Header.Get("Authorization") != "Bearer "+w.expect.Load().(string) {
		return nil, errors.New("wrong client binding")
	}
	code := int(w.code.Load())
	if code == 0 {
		return nil, errors.New("fixture offline")
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(w.catalog.Load().(string)))}, nil
}

type recoveryApp struct {
	*chat.Orchestrator
	m    *connection.Manager
	db   *storage.ChatStore
	wire *inferenceWire
}

func openRecovery(t *testing.T, dir string, vault ports.SecretStore, p *prefs, multi bool) *recoveryApp {
	t.Helper()
	db, e := storage.Open(t.Context(), dir, storage.Options{})
	if e != nil {
		t.Fatal(e)
	}
	w := &inferenceWire{multi: multi}
	w.catalog.Store(`{"data":[{"id":"A"},{"id":"B"}]}`)
	w.code.Store(200)
	if multi {
		w.expect.Store(secondClient)
	} else {
		w.expect.Store(firstClient)
	}
	m := connection.New(vault, p, w, ports.SystemClock{})
	return &recoveryApp{chat.NewOrchestrator(db, m, chat.NewEngine(w), vault, w, nil), m, db, w}
}

func (h *recoveryApp) stop() { h.Close(); h.db.Close() }
func (h *recoveryApp) connect(t *testing.T, remember bool) {
	t.Helper()
	s, e := domain.NewCPAServer(testServer)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.m.Connect(s, []byte("fixture-management"), remember); e != nil {
		t.Fatal(e)
	}
	timer := time.After(3 * time.Second)
	for {
		v, ch := h.m.Watch()
		if v.State == "connected" {
			return
		}
		select {
		case <-ch:
		case <-timer:
			t.Fatal("management connect timeout")
		}
	}
}
func (h *recoveryApp) wait(t *testing.T, status string) chat.InferenceState {
	t.Helper()
	timer := time.After(3 * time.Second)
	for {
		_, ch, session := h.Watch()
		v := h.InferenceState()
		if v.Status == status {
			return v
		}
		select {
		case <-ch:
		case <-session:
		case <-timer:
			t.Fatalf("status %s, want %s", v.Status, status)
		}
	}
}
func safeJSON(t *testing.T, v any) {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil || strings.Contains(string(b), firstClient) || strings.Contains(string(b), secondClient) {
		t.Fatal("secret reached public projection")
	}
}

func TestInferenceRestartRestoresSelectedKeyAndModel(t *testing.T) {
	for _, multi := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "multiple"}[multi], func(t *testing.T) {
			root := t.TempDir()
			v := secret.Store{Dir: filepath.Join(root, "vault")}
			p := &prefs{}
			dir := filepath.Join(root, "chat")
			func() {
				h := openRecovery(t, dir, v, p, multi)
				defer h.stop()
				h.connect(t, true)
				h.wait(t, "needsKey")
				k, e := h.Discover(t.Context())
				if e != nil {
					t.Fatal(e)
				}
				safeJSON(t, k)
				safeJSON(t, h.InferenceState())
				if multi {
					if _, e = v.Get(ports.Inference, testServer); !errors.Is(e, ports.ErrNotFound) {
						t.Fatal("discovery saved an unselected candidate")
					}
					if len(k.Options) != 2 || k.Selected {
						t.Fatal("invalid choices")
					}
					if e = h.SelectKey(k.Options[1].OptionID); e != nil {
						t.Fatal(e)
					}
				} else if !k.Selected {
					t.Fatal("single candidate not bound")
				}
				if _, e = h.Models(t.Context()); e != nil {
					t.Fatal(e)
				}
				if e = h.SelectModel("B", chat.Effort("high")); e != nil {
					t.Fatal(e)
				}
			}()
			h := openRecovery(t, dir, v, p, multi)
			defer h.stop()
			if _, e := h.m.Restore(); e != nil {
				t.Fatal(e)
			}
			s := h.wait(t, "ready")
			safeJSON(t, s)
			if s.ModelID != "B" || s.Effort != "high" || !s.Bound || h.wire.discovered.Load() != 0 || h.wire.catalogs.Load() != 1 || h.wire.generations.Load() != 0 {
				t.Fatal("restart did not restore the selected binding and preference exactly once")
			}
			for _, step := range []struct{ catalog, want, effort string }{
				{`{"data":[]}`, "", "automatic"}, {`{"data":[{"id":"A"}]}`, "A", "automatic"}, {`{"data":[{"id":"B"},{"id":"A"}]}`, "B", "high"},
			} {
				h.wire.catalog.Store(step.catalog)
				if _, e := h.Models(t.Context()); e != nil {
					t.Fatal(e)
				}
				if s := h.InferenceState(); s.ModelID != step.want || s.Effort != step.effort {
					t.Fatal("fallback replaced preference")
				}
			}
			if e := h.SelectModel("A", chat.Off); e != nil {
				t.Fatal(e)
			}
			if _, e := h.Models(t.Context()); e != nil {
				t.Fatal(e)
			}
			if s := h.InferenceState(); s.ModelID != "A" || s.Effort != "off" {
				t.Fatal("explicit selection lost")
			}
		})
	}
}

type faultyInferenceVault struct {
	ports.SecretStore
	readErr, writeErr error
}

func (v faultyInferenceVault) Get(ns ports.Namespace, id string) ([]byte, error) {
	if ns == ports.Inference && v.readErr != nil {
		return nil, v.readErr
	}
	return v.SecretStore.Get(ns, id)
}
func (v faultyInferenceVault) Put(ns ports.Namespace, id string, b []byte) error {
	if ns == ports.Inference && v.writeErr != nil {
		return v.writeErr
	}
	return v.SecretStore.Put(ns, id, b)
}

func TestInferenceCatalogFailurePolicy(t *testing.T) {
	root := t.TempDir()
	vault := secret.Store{Dir: filepath.Join(root, "vault")}
	p := &prefs{}
	h := openRecovery(t, filepath.Join(root, "chat"), vault, p, false)
	defer h.stop()
	h.connect(t, true)
	for _, code := range []int{0, 429, 503, 401, 403} {
		if _, e := h.Discover(t.Context()); e != nil {
			t.Fatal(e)
		}
		h.wire.code.Store(int32(code))
		if _, e := h.Models(t.Context()); e == nil {
			t.Fatal("accepted failed catalog")
		}
		if slices.Contains([]int{401, 403}, code) {
			if s := h.InferenceState(); s.Bound || s.Status != "keyRejected" {
				t.Fatal("rejected key still active")
			}
		} else {
			if s := h.InferenceState(); !s.Bound || s.Status != "catalogFailed" {
				t.Fatal("lost recoverable binding")
			}
			b, e := vault.Get(ports.Inference, testServer)
			if e != nil || string(b) != firstClient {
				t.Fatal("lost protected record")
			}
			clear(b)
			h.wire.code.Store(200)
			if _, e := h.Models(t.Context()); e != nil {
				t.Fatal("catalog retry failed")
			}
		}
	}
}

func TestLateCatalogCannotPublishAfterSwitch(t *testing.T) {
	root := t.TempDir()
	h := openRecovery(t, filepath.Join(root, "chat"), secret.Store{Dir: filepath.Join(root, "vault")}, &prefs{}, false)
	defer h.stop()
	entered, release := make(chan struct{}), make(chan struct{})
	h.wire.beforeCatalog = func() { close(entered); <-release }
	h.connect(t, true)
	if _, e := h.Discover(t.Context()); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := h.Models(t.Context()); done <- e }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no catalog request")
	}
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	next, _ := domain.NewCPAServer("https://replacement.invalid/team")
	if _, e := h.m.Connect(next, []byte("fixture-other-manager"), true); e != nil {
		t.Fatal(e)
	}
	timeout := time.After(3 * time.Second)
	for {
		s, ch := h.m.Watch()
		if s.ServerAddress == next.Identifier() {
			break
		}
		select {
		case <-ch:
		case <-timeout:
			t.Fatal("switch did not finish")
		}
	}
	close(release)
	if e := <-done; !errors.Is(e, chat.ErrConnectionChanged) {
		t.Fatal("stale catalog accepted")
	}
	if s := h.wait(t, "needsKey"); s.ModelID != "" || s.Bound || len(s.Models) != 0 {
		t.Fatal("prior server projection survived")
	}
}

func TestInferenceVaultAvailability(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "chat")
	v := secret.Store{Dir: filepath.Join(root, "vault")}
	p := &prefs{}
	func() {
		h := openRecovery(t, dir, v, p, false)
		defer h.stop()
		h.connect(t, false)
		if _, e := h.Discover(context.Background()); e != nil {
			t.Fatal(e)
		}
		if _, e := v.Get(ports.Inference, testServer); !errors.Is(e, ports.ErrNotFound) {
			t.Fatal("temporary credential persisted")
		}
	}()
	func() {
		h := openRecovery(t, dir, faultyInferenceVault{SecretStore: v, writeErr: ports.ErrStorageUnavailable}, p, false)
		defer h.stop()
		h.connect(t, true)
		if _, e := h.Discover(t.Context()); !errors.Is(e, chat.ErrVaultWrite) {
			t.Fatal("write failure not reported")
		}
		if s := h.InferenceState(); s.Bound || s.Status != "vaultWriteFailed" {
			t.Fatal("false saved state")
		}
	}()
	for _, tc := range []struct {
		err    error
		status string
	}{{ports.ErrDecryptFailed, "vaultCorrupt"}, {ports.ErrStorageUnavailable, "vaultUnavailable"}} {
		func() {
			h := openRecovery(t, dir, faultyInferenceVault{SecretStore: v, readErr: tc.err}, p, false)
			defer h.stop()
			if _, e := h.m.Restore(); e != nil {
				t.Fatal(e)
			}
			h.wait(t, tc.status)
			if h.wire.discovered.Load() != 0 || h.wire.catalogs.Load() != 0 {
				t.Fatal("vault error triggered network")
			}
		}()
	}
}
