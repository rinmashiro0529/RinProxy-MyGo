//go:build windows && rlayer

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/transport"
	"cpa-quota-mygo/internal/platform/input"
	"cpa-quota-mygo/internal/platform/paths"
	"cpa-quota-mygo/internal/platform/secret"
	_ "modernc.org/sqlite"
)

// Return only aggregates. Never return driver errors, paths, or chat records.
func catalog(t *testing.T, path string, immutable bool) (version, count int) {
	t.Helper()
	u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(path), RawQuery: "mode=ro"}
	if immutable {
		if f, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) && (err != nil || f.Size() > 0) {
			t.Fatal("cannot verify offline backup without its WAL")
		}
		u.RawQuery += "&immutable=1"
	}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal("catalog open failed")
	}
	defer db.Close()
	if db.QueryRow("PRAGMA user_version").Scan(&version) != nil || db.QueryRow("SELECT count(*) FROM conversations").Scan(&count) != nil {
		t.Fatal("catalog aggregate unavailable")
	}
	if !immutable {
		// Open recovers streams and garbage-collects orphan blobs. Refuse
		// to make those unrelated changes in somebody's real profile.
		var active int
		if db.QueryRow("SELECT count(*) FROM messages WHERE state='streaming'").Scan(&active) != nil || active != 0 {
			t.Fatal("real store would require recovery")
		}
		entries, err := os.ReadDir(filepath.Join(filepath.Dir(path), "attachments"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal("attachment preflight unavailable")
		}
		query := "SELECT EXISTS(SELECT 1 FROM message_attachments WHERE sha256=?1)"
		if version == 2 {
			query += " OR EXISTS(SELECT 1 FROM reply_version_attachments WHERE sha256=?1)"
		}
		digest := regexp.MustCompile(`^[a-f0-9]{64}$`)
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			if strings.HasPrefix(e.Name(), ".pending-") {
				t.Fatal("pending attachment cleanup required")
			}
			if digest.MatchString(e.Name()) {
				var live bool
				if db.QueryRow(query, e.Name()).Scan(&live) != nil || !live {
					t.Fatal("orphan attachment preflight failed")
				}
			}
		}
	}
	return
}

func schema(t *testing.T) {
	// Explicit opt-in plus a separate backup prevent an accidental upgrade on
	// another machine from merely adding the build tag to a test command.
	backup := os.Getenv("CPA_RLAYER_BACKUP_DIR")
	if backup == "" {
		t.Skip("NOT_TESTED: no verified backup supplied")
	}
	root, err := paths.DataDir()
	if err != nil || !filepath.IsAbs(backup) {
		t.Fatal("data or backup location unavailable")
	}
	path := filepath.Join(root, "chat.db")
	orig, err := os.Stat(path)
	copyInfo, e := os.Stat(filepath.Join(backup, "chat.db"))
	if err != nil || e != nil || !copyInfo.Mode().IsRegular() || copyInfo.Size() == 0 || os.SameFile(orig, copyInfo) {
		t.Fatal("distinct preflight backup required")
	}
	before, n := catalog(t, path, false)
	preVersion, preCount := catalog(t, filepath.Join(backup, "chat.db"), true)
	if (preVersion != 1 && preVersion != before) || n != preCount {
		t.Fatal("baseline schema or conversation count mismatch")
	}
	if before != 1 && before != 2 {
		t.Fatal("unexpected starting schema")
	}
	store, err := storage.Open(context.Background(), root, storage.Options{})
	if err != nil {
		t.Fatal("production store open failed")
	}
	if store.Close() != nil {
		t.Fatal("production store close failed")
	}
	after, m := catalog(t, path, false)
	backups, err := filepath.Glob(filepath.Join(root, "chat.db.v1-backup-*.db"))
	if err != nil || len(backups) == 0 || after != 2 || m != n {
		t.Fatal("schema, backup or conversation count mismatch")
	}
	v, k := catalog(t, backups[len(backups)-1], true)
	if v != 1 || k != n {
		t.Fatal("migration backup aggregate mismatch")
	}
	t.Logf("schema_before=%d schema_after=%d conversations_before=%d conversations_after=%d migration_backup_version=%d migration_backup_count=%d", before, after, n, m, v, k)
}

func syntheticJPEG(t *testing.T) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(im, im.Bounds(), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if png.Encode(&buf, im) != nil {
		t.Fatal("synthetic image creation failed")
	}
	v, err := chat.SanitizeImage(context.Background(), &buf)
	if err != nil {
		t.Fatal("sanitization failed")
	}
	prefix := "data:image/jpeg;base64,"
	thumbnail, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v.Thumbnail, prefix))
	if err != nil || !strings.HasPrefix(v.Thumbnail, prefix) {
		t.Fatal("invalid thumbnail")
	}
	for _, sample := range []struct {
		data  []byte
		bound int
	}{{v.JPEG, 1536}, {thumbnail, 256}} {
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(sample.data))
		if err != nil || cfg.Width != 64 || cfg.Height != 64 || max(cfg.Width, cfg.Height) > sample.bound || bytes.Contains(sample.data, []byte("Exif\x00\x00")) {
			t.Fatal("JPEG metadata check failed")
		}
	}
	return v.JPEG
}

func presence(t *testing.T, v ports.SecretStore, ns ports.Namespace, id string) bool {
	t.Helper()
	b, err := v.Get(ns, id)
	defer clear(b)
	if errors.Is(err, ports.ErrNotFound) {
		return false
	}
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		t.Fatal("credential presence indeterminate")
	}
	return true
}

func configuration(t *testing.T, v ports.SecretStore) {
	configured := false
	for _, p := range []chat.SearchProvider{chat.Tavily, chat.Brave, chat.Exa, chat.Serper, chat.SerpAPI} {
		present := presence(t, v, ports.Search, string(p))
		configured = configured || present
	}
	t.Logf("search_configured=%t", configured)
	if !configured {
		t.Skip("NOT_TESTED: not configured on this profile")
	}
}

// The disk loader is private to package main. Compile this test into that
// package using a Go build overlay; neither source files nor profile files are
// copied. The only generated files are test wiring and a path map in TempDir.
func TestRLayer(t *testing.T) {
	if os.Getenv("CPA_RLAYER_BACKUP_DIR") == "" {
		t.Skip("NOT_TESTED: real profile opt-in and verified backup required")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal("project root unavailable")
	}
	tmp := t.TempDir()
	glue := filepath.Join(tmp, "wiring.go")
	const wiring = `//go:build windows && rlayer
package main
import ("testing"; "path/filepath"; "os")
func TestProductionRLayer(t *testing.T) {
	config, e := os.UserConfigDir()
	if e != nil { t.Fatal("profile unavailable") }
	suite(t,config,preferences{filepath.Join(config,"CPAQuota.connection.json")})
}`
	if os.WriteFile(glue, []byte(wiring), 0600) != nil {
		t.Fatal("test wiring unavailable")
	}
	const file = "r_layer_windows_test.go"
	cmdDir := filepath.Join(root, "cmd", "app")
	mapping, err := json.Marshal(map[string]map[string]string{"Replace": {
		filepath.Join(cmdDir, file):                             filepath.Join(root, "tests", "live", file),
		filepath.Join(cmdDir, "r_layer_wiring_windows_test.go"): glue,
	}})
	overlay := filepath.Join(tmp, "overlay.json")
	if err != nil || os.WriteFile(overlay, mapping, 0600) != nil {
		t.Fatal("test overlay unavailable")
	}
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "test", "-json", "-count=1", "-overlay", overlay, "-tags", "rlayer", "-timeout", "4m30s", "-run", "^TestProductionRLayer$", "./cmd/app")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOTOOLCHAIN=local", "GODEBUG=http2debug=0", "GOTRACEBACK=none")
	raw, runErr := cmd.Output()
	// Never relay build output, stack traces, native logs or whole DTOs. Only
	// our own fixed-format test messages and the nine named outcomes may pass.
	message := regexp.MustCompile(`^\s*r_layer_windows_test\.go:\d+: (.+)\n$`)
	name := regexp.MustCompile(`^TestProductionRLayer/(R0[1-9])$`)
	seen := 0
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		var e struct{ Action, Test, Output string }
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		m := name.FindStringSubmatch(e.Test)
		if m == nil {
			continue
		}
		switch e.Action {
		case "output":
			if msg := message.FindStringSubmatch(e.Output); msg != nil {
				t.Logf("%s %s", m[1], msg[1])
			}
		case "pass", "skip", "fail":
			seen++
			t.Logf("%s %s", m[1], e.Action)
		}
	}
	if runErr != nil || seen != 9 {
		t.Fatalf("production checks failed or incomplete: outcomes=%d", seen)
	}
}

// Restoring an already saved session must never modify credentials, resolve
// an interrupted journal, or replace preferences during verification.
type readPrefs struct{ ports.PreferencesStore }

func (readPrefs) Save(ports.ConnectionPreferences) error { return ports.ErrStorageUnavailable }

type readVault struct{ secret.Store }

func (readVault) Put(ports.Namespace, string, []byte) error { return ports.ErrStorageUnavailable }
func (readVault) Delete(ports.Namespace, string) error      { return ports.ErrStorageUnavailable }

func suite(t *testing.T, config string, prefs ports.PreferencesStore) {
	log.SetOutput(io.Discard)
	ok := t.Run("R01", schema)
	v := readVault{secret.Store{Dir: filepath.Join(config, "CPAQuota.vault")}}
	clock := ports.SystemClock{}
	m := connection.New(v, readPrefs{prefs}, transport.NewClient(http.DefaultTransport, clock), clock)
	w := app.NewWorkspace(m, nil, clock)
	connected := false
	t.Run("R02", func(t *testing.T) {
		if !ok {
			t.Skip("NOT_TESTED: schema preflight failed")
		}
		if fi, err := os.Stat(v.Dir); err != nil || !fi.IsDir() {
			t.Fatal("profile vault unavailable")
		}
		s, err := m.Restore()
		if err != nil || s.State != "connected" || !s.IsRememberedInVault {
			var ce *domain.CPAError
			if errors.As(err, &ce) {
				t.Logf("restore_category=%s http=%d", ce.Error(), ce.StatusCode)
			}
			t.Fatal("restore did not yield a remembered connected session")
		}
		q, _, _ := w.QuotaWatch()
		if !q.Loaded {
			t.Fatal("inventory not loaded")
		}
		connected = true
		t.Log("state=connected management_inventory_http_ok=true remembered=true")
	})
	t.Run("R03", func(t *testing.T) {
		if !connected {
			t.Skip("NOT_TESTED: no live session")
		}
		refresh(t, w)
	})
	t.Run("R04", func(t *testing.T) {
		if !connected {
			t.Skip("NOT_TESTED: no live session")
		}
		capOverview(t, w)
	})
	// SelectModel persists preferences; generation also incorporates the
	// library's global rules and memories. Never use the private DB here.
	store, err := storage.Open(t.Context(), t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal("isolated chat store unavailable")
	}
	t.Cleanup(func() {
		if store.Close() != nil {
			t.Error("isolated chat store close failed")
		}
	})
	o := chat.NewOrchestrator(store, m, chat.NewEngine(http.DefaultTransport), v, http.DefaultTransport, nil)
	t.Cleanup(o.Close)
	cw := app.NewChatWorkspace(store, o)
	var openAI, claude, vision string
	t.Run("R05", func(t *testing.T) {
		if !connected {
			t.Skip("NOT_TESTED: no live session")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		if !o.InferenceState().Bound {
			choices, err := o.Discover(ctx)
			if err != nil {
				t.Fatal("key discovery failed")
			}
			if !choices.Selected && (len(choices.Options) == 0 || o.SelectKey(choices.Options[0].OptionID) != nil) {
				t.Fatal("session key binding failed")
			}
		}
		models, err := o.Models(ctx)
		if err != nil || len(models) == 0 || !o.InferenceState().Bound {
			t.Fatal("bound model catalog unavailable")
		}
		var aScore, bScore, vScore int
		for _, model := range models {
			id := path.Base(strings.ToLower(model.ID))
			if strings.HasPrefix(id, "claude-") {
				score := 1
				if strings.Contains(id, "haiku") {
					score = 3
				} else if strings.Contains(id, "sonnet") {
					score = 2
				}
				if score > bScore {
					claude, bScore = model.ID, score
				}
				continue
			}
			if !strings.HasPrefix(id, "gpt-") || strings.Contains(id, "image") || strings.Contains(id, "audio") || strings.Contains(id, "realtime") || strings.Contains(id, "search") || strings.Contains(id, "tts") || strings.Contains(id, "transcribe") {
				continue
			}
			score := 1
			if !strings.Contains(id, "codex") && !strings.Contains(id, "pro") {
				score++
			}
			if strings.Contains(id, "mini") {
				score += 2
			}
			if id == "gpt-4o-mini" || id == "gpt-4.1-mini" {
				score += 3
			}
			if score > aScore {
				openAI, aScore = model.ID, score
			}
			if (strings.HasPrefix(id, "gpt-4o") || strings.HasPrefix(id, "gpt-4.1") || strings.HasPrefix(id, "gpt-5")) && !strings.Contains(id, "codex") && score > vScore {
				vision, vScore = model.ID, score
			}
		}
		if vision == "" {
			vision = claude
		}
		t.Logf("models=%d openai_family=%t anthropic_family=%t", len(models), openAI != "", claude != "")
	})
	t.Run("R06", func(t *testing.T) {
		if openAI == "" {
			t.Skip("NOT_TESTED: no discovered OpenAI-family model")
		}
		p := probe(t, cw, openAI)
		p.generate(t.Context(), "send", "Reply with exactly the word OK.", "", nil, false, chat.ChatCompletions)
		stopped := p.generate(t.Context(), "send", "Give a short numbered list from 1 to 40, one item per line.", "", nil, true, chat.ChatCompletions)
		done := p.generate(t.Context(), "continue", "", stopped.ID, nil, false, chat.ChatCompletions)
		again := p.generate(t.Context(), "regenerate", "", done.ID, nil, false, chat.ChatCompletions)
		versions := again.Versions
		if versions == nil || versions.Total != 2 || versions.Current != 2 || len(versions.IDs) != 2 || versions.IDs[0] != done.ID || versions.IDs[1] != again.ID {
			t.Fatal("regenerated versions mismatch")
		}
		for i, id := range versions.IDs {
			_, err := cw.SelectReplyVersion(t.Context(), p.scope(), id)
			c := p.read()
			msg := c.Messages[len(c.Messages)-1]
			if err != nil || msg.ID != id || msg.Versions == nil || msg.Versions.Current != i+1 {
				t.Fatal("version switch mismatch")
			}
		}
		md, err := cw.ExportMarkdown(t.Context(), p.id)
		if err != nil || !utf8.Valid(md) || !bytes.HasPrefix(md, []byte("# ")) {
			t.Fatal("invalid Markdown export")
		}
		p.organize()
		t.Log("continue=completed regenerated_versions=2 version_switches=2 markdown_utf8=true pinned_and_moved=true")
	})
	t.Run("R07", func(t *testing.T) {
		if claude == "" {
			t.Skip("NOT_TESTED: no discovered Anthropic-family model")
		}
		probe(t, cw, claude).generate(t.Context(), "send", "Reply with exactly OK.", "", nil, false, chat.Messages)
	})
	t.Run("R08", func(t *testing.T) {
		jpg := syntheticJPEG(t)
		t.Log("jpeg_64x64=true thumbnail_within_256=true exif_absent=true")
		if vision == "" {
			t.Skip("NOT_TESTED: no discovered vision candidate")
		}
		p := probe(t, cw, vision)
		r := input.NewImageRegistry(time.Now)
		ep := o.InferenceState().Epoch
		id, _, err := r.Put(1, "", ep, jpg)
		if err != nil {
			t.Fatal("image registration failed")
		}
		r.BindDraft(1, ep, p.id)
		reply := p.generate(chat.WithImageUse(t.Context(), r.With(1)), "send", "What solid color is this image? Reply in 3 words.", "", []string{id}, false, "")
		if !strings.Contains(strings.ToLower(reply.Text), "red") {
			t.Error("vision answer did not identify red")
		}
		_, msgs, err := store.Read(t.Context(), p.id)
		if err != nil || len(msgs) != 2 || len(msgs[0].Attachments) != 1 {
			t.Fatal("attachment reference missing")
		}
		b, err := store.ReadAttachment(t.Context(), msgs[0].Attachments[0].SHA256)
		if err != nil || !bytes.Equal(b, jpg) {
			t.Fatal("external attachment mismatch")
		}
		t.Log("external_jpeg_matches=true")
	})
	t.Run("R09", func(t *testing.T) {
		if fi, err := os.Stat(v.Dir); err != nil || !fi.IsDir() {
			t.Fatal("profile vault unavailable")
		}
		configuration(t, v)
	})
}

func wait(t *testing.T, ctx context.Context, a, b <-chan struct{}) {
	t.Helper()
	select {
	case <-a:
	case <-b:
	case <-ctx.Done():
		t.Fatal("operation deadline reached")
	}
}

func refresh(t *testing.T, w *app.Workspace) {
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	terminal := func(id string) app.QuotaWorkspaceSnapshot {
		for {
			s, a, b := w.QuotaWatch()
			o := s.Operation
			if o.OperationID == id && !o.Busy {
				if o.Planned != o.Processed+o.Skipped || o.Processed != o.Succeeded+o.Failed {
					t.Fatal("quota partition mismatch")
				}
				t.Logf("planned=%d processed=%d succeeded=%d failed=%d skipped=%d", o.Planned, o.Processed, o.Succeeded, o.Failed, o.Skipped)
				return s
			}
			wait(t, ctx, a, b)
		}
	}
	// Restore starts a real refresh itself. Observe that operation rather
	// than needlessly polling every account twice.
	initial, _, _ := w.QuotaWatch()
	defer w.Sessions.CancelRefresh(initial.Epoch, initial.Operation.OperationID)
	s := terminal(initial.Operation.OperationID)
	if s.Operation.Phase != "completed" || s.LastError != nil || !s.Loaded || len(s.Accounts) != s.Operation.Planned {
		t.Fatal("quota refresh did not complete against the inventory")
	}
	d := w.Diagnostics()
	var counts [3]int
	for _, a := range d.Accounts {
		switch a.StatusKind {
		case "enabled":
			counts[0]++
		case "disabled":
			counts[1]++
		case "unavailable":
			counts[2]++
		default:
			t.Fatal("unknown diagnostic status")
		}
	}
	if d.Epoch != s.Epoch || len(d.Accounts) != len(s.Accounts) {
		t.Fatal("diagnostic count mismatch")
	}
	t.Logf("accounts=%d diagnostics=%d enabled=%d disabled=%d unavailable=%d capability_warning=%t", len(s.Accounts), len(d.Accounts), counts[0], counts[1], counts[2], s.CapabilityWarning != nil)
	for {
		_, changed, _ := w.QuotaWatch()
		r, err := w.Refresh(true, nil)
		if errors.Is(err, connection.ErrBusy) {
			wait(t, ctx, changed, nil)
			continue
		}
		if err != nil {
			t.Fatal("cancel probe start failed")
		}
		w.Sessions.CancelRefresh(r.Epoch, r.OperationID)
		if terminal(r.OperationID).Operation.Phase != "cancelled" {
			t.Fatal("cancel probe did not reach cancelled")
		}
		t.Log("cancel_phase=cancelled")
		return
	}
}

func capOverview(t *testing.T, w *app.Workspace) {
	unavailable := false
	for _, span := range []string{"86400", "months:1"} {
		r, err := w.CAPOverview(app.CAPQueryRequest{Range: span})
		if err != nil {
			t.Fatal("CAP overview did not start")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		defer w.CAPCancel(r.Epoch, r.OperationID)
		for {
			s, a, b := w.CAPWatch()
			reg := s.Initial
			if s.Epoch != r.Epoch || s.SelectedRange != span || reg.RequestedQuery == nil || reg.RequestedQuery.Window.Range != span {
				t.Fatal("CAP range mismatch")
			}
			if reg.Status == "ready" && reg.Snapshot != nil && reg.Snapshot.Window.Range == span {
				t.Logf("range=%s overview=ready", span)
				break
			}
			if reg.Status == "failed" && reg.Error != nil {
				e := reg.Error
				// ErrorDTO.Code is manufactured by capRegion/failure; never
				// accept error text from response bodies.
				t.Logf("range=%s code=%s category=%s http=%d", span, e.Code, e.Scope, e.Status)
				if e.Code == "pluginUnavailable" || e.Status == 401 || e.Status == 404 {
					unavailable = true
				} else {
					t.Error("CAP overview failed")
				}
				break
			}
			wait(t, ctx, a, b)
		}
	}
	if unavailable && !t.Failed() {
		t.Skip("NOT_AVAILABLE: see per-range status")
	}
}

type conversationProbe struct {
	t  *testing.T
	w  *app.ChatWorkspace
	id string
}

func probe(t *testing.T, w *app.ChatWorkspace, model string) conversationProbe {
	t.Helper()
	if w.Tasks.SelectModel(model, chat.Automatic) != nil {
		t.Fatal("model selection failed")
	}
	s, err := w.Create(t.Context(), false, "")
	if err != nil {
		t.Fatal("test conversation creation failed")
	}
	p := conversationProbe{t, w, s.ID}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// A final checkpoint may advance the CAS version between read and
		// delete. Never search for a conversation by title or bulk delete.
		for {
			c, e := w.Read(ctx, s.ID)
			if e != nil {
				t.Error("test conversation cleanup read failed")
				return
			}
			e = w.Delete(ctx, chat.Scope{ConversationID: s.ID, Version: c.Summary.Version})
			if errors.Is(e, storage.ErrConflict) && ctx.Err() == nil {
				continue
			}
			if e != nil {
				t.Error("test conversation delete failed")
				return
			}
			if _, e = w.Read(ctx, s.ID); !errors.Is(e, storage.ErrNotFound) {
				t.Error("test conversation absence unverified")
				return
			}
			t.Log("conversation_removed=true")
			return
		}
	})
	// A non-placeholder title disables the automatic extra inference request.
	if _, err = w.Rename(t.Context(), chat.Scope{ConversationID: s.ID, Version: s.Version}, "R-layer probe"); err != nil {
		t.Fatal("test conversation setup failed")
	}
	return p
}

func (p conversationProbe) read() app.ChatConversation {
	p.t.Helper()
	c, err := p.w.Read(p.t.Context(), p.id)
	if err != nil {
		p.t.Fatal("test conversation unavailable")
	}
	return c
}
func (p conversationProbe) scope() chat.Scope {
	return chat.Scope{ConversationID: p.id, Version: p.read().Summary.Version}
}

func (p conversationProbe) generate(parent context.Context, mode, text, msg string, attachments []string, stop bool, proto chat.Protocol) app.ChatMessage {
	t := p.t
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 27*time.Second)
	defer cancel()
	o := p.w.Tasks
	r, err := o.Start(ctx, mode, chat.Command{Scope: p.scope(), Text: text, MessageID: msg, Attachments: attachments})
	if err != nil {
		t.Fatal("generation start failed")
	}
	if r.ConfirmationID != "" {
		if mode != "regenerate" || r.PreviousServer != "" || r.CurrentServer != "" || r.Truncate != 1 {
			t.Fatal("unexpected confirmation requested")
		}
		r, err = o.Confirm(ctx, p.id, r.ConfirmationID)
	}
	if err != nil || r.OperationID == "" {
		t.Fatal("no generation receipt")
	}
	defer o.Stop(r.Epoch, r.OperationID)
	stopSent := false
	for {
		s, a, b := o.Watch()
		active := false
		for _, g := range s.Payload {
			if g.ConversationID != p.id || g.OperationID != r.OperationID {
				continue
			}
			active = true
			if stop && !stopSent && g.Text != "" {
				o.Stop(r.Epoch, r.OperationID)
				stopSent = true
			}
		}
		if !active {
			break
		}
		wait(t, ctx, a, b)
	}
	c := p.read()
	if len(c.Messages) < 2 {
		t.Fatal("missing persisted reply")
	}
	reply := c.Messages[len(c.Messages)-1]
	want := "completed"
	if stop {
		want = "stopped"
	}
	if reply.Role != "assistant" || reply.State != want || reply.Text == "" || (stop && !stopSent) || len(reply.Attempts) == 0 {
		status := 0
		if n := len(reply.Attempts); n > 0 {
			status = reply.Attempts[n-1].Status
		}
		t.Fatalf("generation terminal assertion failed: mode=%s stopped_by_probe=%t http=%d", mode, stopSent, status)
	}
	last := reply.Attempts[len(reply.Attempts)-1]
	if proto != "" && last.Protocol != string(proto) {
		t.Fatal("actual protocol mismatch")
	}
	used := false
	for _, n := range []string{last.Usage.Total, last.Usage.Input, last.Usage.Output} {
		x, err := strconv.ParseUint(n, 10, 64)
		if err != nil {
			t.Fatal("invalid usage counter")
		}
		used = used || x > 0
	}
	if !stop && !used {
		t.Fatal("completed generation reported zero usage")
	}
	t.Logf("mode=%s terminal=%s usage_nonzero=%t", mode, want, used)
	return reply
}

func (p conversationProbe) organize() {
	t := p.t
	ctx := t.Context()
	if _, err := p.w.SetPinned(ctx, p.scope(), true); err != nil || !p.read().Summary.Pinned {
		t.Fatal("pin verification failed")
	}
	f, err := p.w.CreateFolder(ctx, "R-layer probe")
	if err != nil {
		t.Fatal("test folder creation failed")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if p.w.Tasks.DeleteFolder(ctx, f.ID) != nil {
			t.Error("test folder delete failed")
			return
		}
		folders, err := p.w.ListFolders(ctx)
		if err != nil {
			t.Error("test folder absence unverified")
			return
		}
		for _, row := range folders {
			if row.ID == f.ID {
				t.Error("test folder still present")
				return
			}
		}
		c, err := p.w.Read(ctx, p.id)
		if err != nil || c.Summary.FolderID != "" {
			t.Error("folder membership not cleared")
			return
		}
		t.Log("folder_removed=true")
	})
	if _, err := p.w.MoveToFolder(ctx, p.scope(), f.ID); err != nil || p.read().Summary.FolderID != f.ID {
		t.Fatal("folder membership mismatch")
	}
}
