package migration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"cpa-quota-mygo/internal/core/storage"
)

func vector(name string) string { return filepath.Join("..", "..", "testdata", "migration", name) }

func TestExchangePreflightAndReplay(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	ctx := t.Context()
	p, err := storage.PreflightImport(ctx, s, vector("inline"))
	must(t, err)
	if p.Conversations != 1 || p.Messages != 2 || p.Attachments != 1 || p.Skipped != 0 || p.HasServerIdentifier || !slices.Contains(p.Warnings, "unknownHistoryRequiresConfirmation") {
		t.Fatal(p)
	}
	hits(t, s, "needle")
	assertEmptyImport(t, s, root)
	_, err = storage.ExecuteImport(ctx, s, vector("inline"))
	must(t, err)
	hits(t, s, "needle", "chat-1")
	c, messages, err := s.Read(ctx, "chat-1")
	must(t, err)
	if c.PinnedAt != 0 || c.FolderID != "" || messages[1].VersionIndex != 1 || c.Version < 1 || c.ServerIdentifier != "" || c.MessageCount != 2 || c.SummaryText != "needle reply" ||
		messages[1].ReplyToMessageID != "question" || messages[1].Attempts[0].Usage.Total != ^uint64(0) ||
		messages[1].SearchSources[0].URL != "https://example.invalid/" || messages[0].ExpandedPrompt != "expanded question" {
		t.Fatal(c, messages)
	}
	for _, name := range []string{"inline", "external"} {
		r, err := storage.ExecuteImport(ctx, s, vector(name))
		must(t, err)
		if r.Skipped != 8 || len(r.Conflicts) != 0 {
			t.Fatal(r)
		}
	}
	after, _, err := s.Read(ctx, "chat-1")
	must(t, err)
	if after != c {
		t.Fatal("replay changed projection/revision")
	}
	data, err := s.ReadAttachment(ctx, messages[0].Attachments[0].SHA256)
	must(t, err)
	want, err := os.ReadFile(filepath.Join(vector("external"), "attachments", "pixel.png"))
	must(t, err)
	if !bytes.Equal(data, want) {
		t.Fatal("imported bytes differ from external vector")
	}
	p, err = storage.PreflightImport(ctx, s, vector("valid"))
	must(t, err)
	if !p.HasServerIdentifier || !slices.Contains(p.Warnings, "serverIdentifierDisclosesInfrastructure") || !slices.Contains(p.Warnings, "privateContent") {
		t.Fatal(p)
	}
	_, err = storage.ExecuteImport(ctx, s, vector("valid"))
	must(t, err)
	p, err = storage.ExecuteImport(ctx, s, vector("valid"))
	must(t, err)
	if p.Skipped != 2 {
		t.Fatal(p)
	}
	must(t, s.Close())
	s = open(t, root, storage.Options{})
	hits(t, s, "needle", "chat-1")
	must(t, s.CheckSearch(ctx, false))
	p, err = storage.PreflightImport(ctx, s, vector("inline"))
	must(t, err)
	if p.Skipped != 8 {
		t.Fatal(p)
	}
}

func TestV1ProjectionWithLocalV4Metadata(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	cfg, err := s.SaveWebSearchConfig(ctx, storage.WebSearchConfig{Mode: "agent", MaxRounds: 5, SearchChain: []string{"future", "exa", "brave"}, FetchChain: []string{"future"}}, 0)
	must(t, err)
	_, err = storage.ExecuteImport(ctx, s, vector("inline"))
	must(t, err)
	must(t, s.Close())
	db := fixtureDB(t, root)
	_, err = db.Exec(`UPDATE messages SET tool_steps_json='[{"id":"s","kind":"search"}]',last_input_tokens='94',search_sources_json=json_set(search_sources_json,'$[0].id',1,'$[0].provider','future','$[0].published','2026-06-03','$[0].fetched',json('true')) WHERE id='answer'; UPDATE attempts SET duration_ns=7001,ttft_ns=301 WHERE message_id='answer'`)
	must(t, err)
	must(t, db.Close())
	s = open(t, root, storage.Options{})
	l, err := s.ReadLibrary(ctx)
	must(t, err)
	_, ms, err := s.Read(ctx, "chat-1")
	must(t, err)
	reply := ms[1]
	a := reply.Attempts[0]
	if !a.DurationNS.Valid || a.DurationNS.Int64 != 7001 || !a.TTFTNS.Valid || a.TTFTNS.Int64 != 301 {
		t.Fatal("missing local timing", a)
	}
	if len(reply.ToolSteps) != 1 || reply.SearchSources[0].Provider != "future" || !reply.SearchSources[0].Fetched || reply.LastInputTokens != "94" {
		t.Fatal(reply)
	}
	provider := storage.ProjectV1SearchProvider(cfg.SearchChain, l.Settings.SearchProvider)
	if provider != "exa" || storage.ProjectV1SearchProvider([]string{"future"}, "brave") != "brave" || storage.ProjectV1SearchProvider(nil, "future") != "" {
		t.Fatal(provider)
	}
	sources := storage.ProjectV1Sources(reply.SearchSources)
	b, err := json.Marshal(sources)
	must(t, err)
	var fields []map[string]string
	must(t, json.Unmarshal(b, &fields))
	source := reply.SearchSources[0]
	if !reflect.DeepEqual(fields, []map[string]string{{"title": source.Title, "url": source.URL, "snippet": source.Snippet}}) {
		t.Fatal(fields)
	}
	raw := manifest(t, "inline")
	projected := packageText(t, replaceOne(t, raw, `"searchProvider":"brave"`, `"searchProvider":"`+provider+`"`))
	for _, dir := range []string{vector("inline"), projected} {
		for _, run := range []func(context.Context, *storage.ChatStore, string) (storage.ImportSummary, error){storage.PreflightImport, storage.ExecuteImport} {
			r, err := run(ctx, s, dir)
			must(t, err)
			if r.Skipped != 8 || len(r.Conflicts) != 0 {
				t.Fatal(r)
			}
		}
	}
	before := snapshotImport(t, s, root)
	changedUsage := replaceOne(t, raw, "18446744073709551615", "18446744073709551614")
	// Include a new conversation that would be inserted if the conflict were ignored.
	changedUsage = replaceOne(t, changedUsage, `"conversations": [{`, `"conversations": [{"id":"new-chat","createdAt":1,"updatedAt":2},{`)
	dir := packageText(t, changedUsage)
	for _, run := range []func(context.Context, *storage.ChatStore, string) (storage.ImportSummary, error){storage.PreflightImport, storage.ExecuteImport} {
		r, err := run(ctx, s, dir)
		if !errors.Is(err, storage.ErrConflict) || len(r.Conflicts) != 1 || r.Conflicts[0].Kind != "attemptHistory" {
			t.Fatal(r, err)
		}
		if !reflect.DeepEqual(before, snapshotImport(t, s, root)) {
			t.Fatal("usage conflict changed local records")
		}
	}
	_, err = storage.ExecuteImport(ctx, s, packageText(t, replaceOne(t, raw, `"searchProvider":"brave"`, `"searchProvider":"serper"`)))
	if !errors.Is(err, storage.ErrConflict) {
		t.Fatal("unrelated provider should conflict", err)
	}
	after, found, err := s.ReadWebSearchConfig(ctx)
	must(t, err)
	if !found || !reflect.DeepEqual(after, cfg) {
		t.Fatal("import changed chain", after)
	}
	lib, err := s.ReadLibrary(ctx)
	must(t, err)
	if !reflect.DeepEqual(l, lib) {
		t.Fatal("import changed library", lib)
	}
	_, ms, err = s.Read(ctx, "chat-1")
	must(t, err)
	if !reflect.DeepEqual(ms[1], reply) {
		t.Fatal("import erased richer local reply", ms[1])
	}
}

func assertEmptyImport(t *testing.T, s *storage.ChatStore, root string) {
	t.Helper()
	c, err := s.List(t.Context())
	must(t, err)
	l, err := s.ReadLibrary(t.Context())
	must(t, err)
	p, err := s.Preferences(t.Context())
	must(t, err)
	files, err := os.ReadDir(filepath.Join(root, "attachments"))
	must(t, err)
	if len(c)+len(l.Memories)+len(l.Skills)+len(p)+len(files) != 0 || l.Settings != nil {
		t.Fatal("unexpected partial import", c, l, p, files)
	}
}

func manifest(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(vector(name), "manifest.json"))
	must(t, err)
	return string(b)
}
func packageText(t *testing.T, raw string) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(raw), 0600))
	return dir
}
func replaceOne(t *testing.T, raw, from, to string) string {
	t.Helper()
	if !strings.Contains(raw, from) {
		t.Fatalf("missing vector template %q", from)
	}
	return strings.Replace(raw, from, to, 1)
}

func assertRejected(t *testing.T, s *storage.ChatStore, root, dir string, kind error) {
	t.Helper()
	for _, run := range []func(context.Context, *storage.ChatStore, string) (storage.ImportSummary, error){storage.PreflightImport, storage.ExecuteImport} {
		_, err := run(t.Context(), s, dir)
		if !errors.Is(err, kind) {
			t.Fatalf("expected %v; got %v", kind, err)
		}
		assertEmptyImport(t, s, root)
	}
}
func TestExchangeRejectsMalformedRecords(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	for _, name := range []string{"truncated", "traversal", "excluded-field", "duplicate-id", "bad-hash"} {
		t.Run(name, func(t *testing.T) {
			kind := storage.ErrInvalid
			if name == "bad-hash" {
				kind = storage.ErrAttachmentCorrupt
			}
			assertRejected(t, s, root, vector(name), kind)
		})
	}
	raw := manifest(t, "inline")
	for _, tc := range []struct{ name, from, to string }{
		{"version", "\"formatVersion\": 1", "\"formatVersion\": 2"},
		{"missing-version", "\"formatVersion\": 1,", ""},
		{"wrong-case", "formatVersion", "FormatVersion"},
		{"duplicate-field", "\"formatVersion\": 1", "\"formatVersion\": 2,\"formatVersion\": 1"},
		{"unknown-top", "\"formatVersion\": 1", "\"newFlag\":false,\"formatVersion\":1"},
		{"invalid-type", "\"createdAt\": 10", "\"createdAt\":\"10\""},
		{"null", "\"memoryEnabled\":true", "\"memoryEnabled\":null"},
		{"trailing-json", "\"formatVersion\": 1", "\"formatVersion\": 1} {}"},
		{"trailing-object", raw, raw + ` {}`},
		{"source-revision", "\"modelID\": \"offline\"", "\"version\":7"},
		{"invalid-url", "\"modelID\": \"offline\"", `"serverIdentifier":"https://example.invalid/%2f"`},
		{"dot-url", "\"modelID\": \"offline\"", `"serverIdentifier":"https://example.invalid/%2e%2E/x"`},
		{"bad-base64", "iVBOR", "%VBOR"},
		{"inline-size", `"sizeBytes":68`, `"sizeBytes":69`},
		{"missing-size", `"sizeBytes":68,`, ``},
		{"dual-source", `"inlineBase64":`, `"path":"attachments/pixel.png","inlineBase64":`},
		{"missing-source", `"inlineBase64"`, `"other"`},
		{"dangling-ref", `"attachmentDigests":["0e46`, `"attachmentDigests":["1e46`},
		{"unused-blob", `"attachmentDigests":["0e4646bb686a217319c8eb9c8df0d1644b2253810558805c9847ec740703de49"]`, `"attachmentDigests":[]`},
		{"message-collision", `"id":"answer"`, `"id":"question"`},
		{"unknown-reply", `"replyToMessageID":"question"`, `"replyToMessageID":"absent"`},
		{"future-reply", `"expandedPrompt":"expanded question"`, `"replyToMessageID":"answer"`},
		{"self-reply", `"replyToMessageID":"question"`, `"replyToMessageID":"answer"`},
		{"time-order", `"createdAt":20`, `"createdAt":11`},
		{"backwards-update", `"updatedAt":40`, `"updatedAt":19`},
		{"streaming-message", `"state":"interrupted"`, `"state":"streaming"`},
		{"streaming-attempt", `"state":"interrupted","createdAt":20`, `"state":"streaming","createdAt":20`},
		{"attempt-ttft", `"completedAt":40`, `"completedAt":40,"ttftNs":{"Int64":0,"Valid":true}`},
		{"attempt-duration", `"completedAt":40`, `"completedAt":40,"durationNs":{"Int64":0,"Valid":true}`},
		{"backwards-attempt", `"completedAt":40`, `"completedAt":19`},
		{"usage-overflow", `18446744073709551615`, `18446744073709551616`},
		{"negative-omission", `"omittedTurns":1`, `"omittedTurns":-1`},
		{"unknown-provider", `"searchProvider":"brave"`, `"searchProvider":"unsupported"`},
		{"bad-skill", `"command":"demo"`, `"command":"bad/path"`},
		{"foreign-reply", `"id": "chat-1"`, `"id":"other","createdAt":1,"updatedAt":2,"messages":[{"id":"foreign","state":"completed","role":"user","createdAt":2,"updatedAt":2}]},{"id":"chat-1"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := replaceOne(t, raw, tc.from, tc.to)
			if tc.name == "foreign-reply" {
				v = replaceOne(t, v, `"replyToMessageID":"question"`, `"replyToMessageID":"foreign"`)
			}
			assertRejected(t, s, root, packageText(t, v), storage.ErrInvalid)
		})
	}
	for _, field := range []string{"managementKey", "clientAPIKey", "searchKey", "bridgeBearer", "push_token", "keychainEntries", "credential", "rawAuthResponse", "drafts", "pendingContinuation", "unknownOption"} {
		for _, target := range []string{`"formatVersion": 1`, `"omittedTurns":1`, `"total":18446744073709551615`} {
			t.Run(field+"-"+strings.Split(target, ":")[0], func(t *testing.T) {
				v := replaceOne(t, raw, target, `"`+field+`":"test-marker",`+target)
				assertRejected(t, s, root, packageText(t, v), storage.ErrInvalid)
			})
		}
	}
}

func TestExchangeExternalPathsAndBudgets(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	raw := manifest(t, "external")
	pixel, err := os.ReadFile(filepath.Join(vector("external"), "attachments", "pixel.png"))
	must(t, err)
	for _, name := range []string{"", "..", "../pixel.png", "attachments/../pixel.png", "/pixel.png", "C:/pixel.png", `attachments\\pixel.png`, "attachments/", "attachments//pixel.png", "attachments/a/./pixel.png", "attachments/pixel..png", "attachments/con.png", "attachments/pixel.png."} {
		t.Run("path="+name, func(t *testing.T) {
			dir := packageText(t, replaceOne(t, raw, "attachments/pixel.png", name))
			must(t, os.Mkdir(filepath.Join(dir, "attachments"), 0700))
			must(t, os.WriteFile(filepath.Join(dir, "attachments", "pixel.png"), pixel, 0600))
			assertRejected(t, s, root, dir, storage.ErrInvalid)
		})
	}
	for _, name := range []string{"missing", "short", "substitution", "extra", "manifest-link", "file-link", "directory-link", "root-link"} {
		t.Run(name, func(t *testing.T) {
			dir := packageText(t, raw)
			d := filepath.Join(dir, "attachments")
			must(t, os.Mkdir(d, 0700))
			path := filepath.Join(d, "pixel.png")
			kind := storage.ErrInvalid
			link := func(old, path string) {
				t.Helper()
				e := os.Symlink(old, path)
				if e != nil && runtime.GOOS == "windows" {
					t.Skipf("symlink unavailable: %v", e)
				}
				must(t, e)
			}
			switch name {
			case "short":
				must(t, os.WriteFile(path, pixel[:5], 0600))
			case "substitution":
				must(t, os.WriteFile(path, make([]byte, len(pixel)), 0600))
				kind = storage.ErrAttachmentCorrupt
			case "extra":
				must(t, os.WriteFile(path, pixel, 0600))
				must(t, os.WriteFile(filepath.Join(d, "extra"), nil, 0600))
			case "manifest-link":
				target := filepath.Join(packageText(t, manifest(t, "inline")), "manifest.json")
				dir = t.TempDir()
				link(target, filepath.Join(dir, "manifest.json"))
			case "file-link":
				target := filepath.Join(t.TempDir(), "target")
				must(t, os.WriteFile(target, pixel, 0600))
				link(target, path)
			case "directory-link":
				must(t, os.WriteFile(path, pixel, 0600))
				dir = packageText(t, raw)
				link(d, filepath.Join(dir, "attachments"))
			case "root-link":
				must(t, os.WriteFile(path, pixel, 0600))
				alias := filepath.Join(t.TempDir(), "linked")
				link(dir, alias)
				dir = alias
			}
			assertRejected(t, s, root, dir, kind)
		})
	}
	over := func(t *testing.T, dir string) {
		t.Helper()
		// An empty object would fail semantic validation too. Require an early
		// budget error specifically, not merely any later failure.
		for _, run := range []func(context.Context, *storage.ChatStore, string) (storage.ImportSummary, error){storage.PreflightImport, storage.ExecuteImport} {
			_, err := run(t.Context(), s, dir)
			if !errors.Is(err, storage.ErrImportBudget) {
				t.Fatalf("not a budget rejection: %v", err)
			}
			assertEmptyImport(t, s, root)
		}
	}
	for _, tc := range []struct {
		key            string
		max            int
		prefix, suffix string
	}{
		{"conversations", 512, "", ""}, {"attachments", 256, "", ""}, {"messages", 4096, `"conversations":[{`, `}]`},
	} {
		t.Run(tc.key+"-count", func(t *testing.T) {
			array := strings.Repeat("{},", tc.max) + "{}"
			over(t, packageText(t, `{"formatVersion":1,`+tc.prefix+`"`+tc.key+`":[`+array+`]`+tc.suffix+`}`))
		})
	}
	for _, name := range []string{"manifest-size", "file-size", "total-size", "directory-count", "declared-inline-size"} {
		t.Run(name, func(t *testing.T) {
			dir := packageText(t, raw)
			must(t, os.Mkdir(filepath.Join(dir, "attachments"), 0700))
			n, size := 1, int64(4<<20)+1
			switch name {
			case "manifest-size":
				must(t, os.Truncate(filepath.Join(dir, "manifest.json"), 8<<20+1))
				n = 0
			case "total-size":
				n, size = 8, 4<<20
			case "directory-count":
				n, size = 257, 0
			case "declared-inline-size":
				dir = packageText(t, replaceOne(t, manifest(t, "inline"), `"sizeBytes":68`, `"sizeBytes":4194305`))
				n = 0
			}
			for i := 0; i < n; i++ {
				path := filepath.Join(dir, "attachments", fmt.Sprintf("blob-%d", i))
				must(t, os.WriteFile(path, nil, 0600))
				must(t, os.Truncate(path, size))
			}
			over(t, dir)
		})
	}
}

type importState struct {
	Chats    []storage.Conversation
	Messages map[string][]storage.Message
	Library  storage.Library
	Prefs    []storage.ModelPreference
	Files    map[string]string
	Hits     map[string][]string
}

func snapshotImport(t *testing.T, s *storage.ChatStore, root string) importState {
	t.Helper()
	ctx := t.Context()
	chats, err := s.List(ctx)
	must(t, err)
	l, err := s.ReadLibrary(ctx)
	must(t, err)
	p, err := s.Preferences(ctx)
	must(t, err)
	st := importState{chats, map[string][]storage.Message{}, l, p, map[string]string{}, map[string][]string{}}
	for _, c := range chats {
		_, ms, err := s.Read(ctx, c.ID)
		must(t, err)
		st.Messages[c.ID] = ms
	}
	files, err := os.ReadDir(filepath.Join(root, "attachments"))
	must(t, err)
	for _, f := range files {
		raw, err := os.ReadFile(filepath.Join(root, "attachments", f.Name()))
		must(t, err)
		st.Files[f.Name()] = digest(string(raw))
	}
	for _, q := range []string{"needle", "synthetic", "known", "ghosttitle", "ghostword"} {
		st.Hits[q], err = s.SearchConversations(ctx, q)
		must(t, err)
	}
	must(t, s.CheckSearch(ctx, false))
	return st
}

func TestExchangeConflictsPreserveEntireStore(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	ctx := t.Context()
	for _, name := range []string{"external", "valid"} {
		_, err := storage.ExecuteImport(ctx, s, vector(name))
		must(t, err)
	}
	counts := func() map[string]int64 {
		db := fixtureDB(t, root)
		defer db.Close()
		m := map[string]int64{}
		for _, table := range strings.Fields("conversations messages attempts attachments message_attachments settings memories skills server_model_preferences title_fts body_fts") {
			var n int64
			must(t, db.QueryRow("SELECT count(*) FROM "+table).Scan(&n))
			m[table] = n
		}
		var rev int64
		must(t, db.QueryRow("SELECT value FROM revision_clock WHERE id=1").Scan(&rev))
		m["revision_clock"] = rev
		return m
	}
	must(t, s.Close())
	beforeRows := counts()
	s = open(t, root, storage.Options{})
	before := snapshotImport(t, s, root)
	raw := manifest(t, "inline")
	for _, tc := range []struct{ kind, raw string }{
		{"memory", manifest(t, "conflict")},
		{"conversation", replaceOne(t, raw, "Synthetic example", "Different example")},
		{"message", replaceOne(t, raw, "expanded question", "changed prompt")},
		{"message", replaceOne(t, raw, "offline detail", "changed reasoning")},
		{"attemptHistory", replaceOne(t, raw, "18446744073709551615", "18446744073709551614")},
		{"attachment", replaceOne(t, raw, "image/png", "image/jpeg")},
		{"skill", replaceOne(t, raw, "show example", "different template")},
		{"skillCommand", replaceOne(t, raw, `"id":"skill-1"`, `"id":"different"`)},
		{"settings", replaceOne(t, raw, `"memoryEnabled":true`, `"memoryEnabled":false`)},
		{"preference", replaceOne(t, manifest(t, "valid"), `"modelID":"synthetic"`, `"modelID":"other"`)},
		{"message", replaceOne(t, raw, `"id": "chat-1"`, `"id":"other-chat"`)},
		{"attempt", strings.NewReplacer(`"id": "chat-1"`, `"id":"other-chat"`, `"question"`, `"other-question"`, `"answer"`, `"other-answer"`).Replace(raw)},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dir := packageText(t, tc.raw)
			for _, run := range []func(context.Context, *storage.ChatStore, string) (storage.ImportSummary, error){storage.PreflightImport, storage.ExecuteImport} {
				p, err := run(ctx, s, dir)
				if !errors.Is(err, storage.ErrConflict) || !slices.ContainsFunc(p.Conflicts, func(c storage.ImportConflict) bool { return c.Kind == tc.kind }) {
					t.Fatalf("want %s conflict; got %+v, %v", tc.kind, p, err)
				}
				if !reflect.DeepEqual(before, snapshotImport(t, s, root)) {
					t.Fatal("conflict changed DB records, files or index")
				}
			}
		})
	}
	must(t, s.Close())
	if !reflect.DeepEqual(beforeRows, counts()) {
		t.Fatal("conflicts changed SQL table counts or the revision clock")
	}
}

func TestExchangeRechecksSelectionAndLocalRecords(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	ctx := t.Context()
	dir := packageText(t, manifest(t, "inline"))
	_, err := storage.PreflightImport(ctx, s, dir)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest(t, "bad-hash")), 0600))
	_, err = storage.ExecuteImport(ctx, s, dir)
	if !errors.Is(err, storage.ErrAttachmentCorrupt) {
		t.Fatal(err)
	}
	assertEmptyImport(t, s, root)
	_, err = storage.PreflightImport(ctx, s, vector("inline"))
	must(t, err)
	must(t, s.SaveLibrary(ctx, storage.Library{Settings: &storage.Settings{GlobalRules: "local change"}}))
	before := snapshotImport(t, s, root)
	p, err := storage.ExecuteImport(ctx, s, vector("inline"))
	if !errors.Is(err, storage.ErrConflict) || len(p.Conflicts) != 1 || p.Conflicts[0].Kind != "settings" {
		t.Fatal(p, err)
	}
	if !reflect.DeepEqual(before, snapshotImport(t, s, root)) {
		t.Fatal("stale preflight authorized an insert")
	}
}

func TestExchangeRollbackAfterFinalize(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := open(t, root, storage.Options{Fault: func(p storage.FaultPoint) {
		if p == storage.AfterRename {
			cancel()
		}
	}})
	v := create(t, s, "baseline", entry("kept", "stable"))
	// A global GC here would incorrectly erase this unrelated crash residue.
	orphan := filepath.Join(root, "attachments", digest("old orphan"))
	must(t, os.WriteFile(orphan, []byte("old orphan"), 0600))
	before := snapshotImport(t, s, root)
	_, err := storage.ExecuteImport(ctx, s, vector("inline"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation after file finalization: %v", err)
	}
	if !reflect.DeepEqual(before, snapshotImport(t, s, root)) {
		t.Fatal("rollback changed records, FTS or attachment files")
	}
	_, err = s.ReadAttachment(t.Context(), "0e4646bb686a217319c8eb9c8df0d1644b2253810558805c9847ec740703de49")
	if !errors.Is(err, storage.ErrNotFound) {
		t.Fatal("rolled back attachment metadata remains", err)
	}
	if next := create(t, s, "next"); next != v+1 {
		t.Fatal("rollback advanced revision clock")
	}
}

func TestExchangeConcurrentReplay(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	var wg sync.WaitGroup
	skips := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := storage.ExecuteImport(t.Context(), s, vector("external"))
			if err != nil {
				t.Error(err)
				return
			}
			skips <- p.Skipped
		}()
	}
	wg.Wait()
	close(skips)
	counts := map[int]int{}
	for n := range skips {
		counts[n]++
	}
	if counts[0] != 1 || counts[8] != 7 {
		t.Fatal(counts)
	}
	p, err := storage.ExecuteImport(t.Context(), s, vector("inline"))
	must(t, err)
	if p.Skipped != 8 {
		t.Fatal("inline replay of external package", p)
	}
	hits(t, s, "needle", "chat-1")
}

func TestExchangeMixedReplayAndSharedBlob(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	_, err := storage.ExecuteImport(t.Context(), s, vector("inline"))
	must(t, err)
	raw := manifest(t, "inline")
	hash := "0e4646bb686a217319c8eb9c8df0d1644b2253810558805c9847ec740703de49"
	raw = replaceOne(t, raw, `"conversations": [{`, `"conversations": [{"id":"shared","createdAt":1,"updatedAt":2,"messages":[{"id":"shared-msg","role":"user","state":"completed","displayText":"also indexed","createdAt":2,"updatedAt":2,"attachmentDigests":["`+hash+`"]}]},{`)
	dir := packageText(t, raw)
	p, err := storage.ExecuteImport(t.Context(), s, dir)
	must(t, err)
	if p.Skipped != 8 || p.Conversations != 2 {
		t.Fatal(p)
	}
	files, err := os.ReadDir(filepath.Join(root, "attachments"))
	must(t, err)
	if len(files) != 1 {
		t.Fatal("shared digest duplicated")
	}
	hits(t, s, "indexed", "shared")
	p, err = storage.PreflightImport(t.Context(), s, dir)
	must(t, err)
	if p.Skipped != 10 {
		t.Fatal(p)
	}
}

func TestExchangeAggregateReferenceBudget(t *testing.T) {
	root := t.TempDir()
	s := open(t, root, storage.Options{})
	data := make([]byte, 4<<20)
	hash := digest(string(data))
	refs := strings.TrimSuffix(strings.Repeat(`"`+hash+`",`, 9), ",")
	raw := fmt.Sprintf(`{"formatVersion":1,"attachments":[{"path":"attachments/blob","sha256":%q,"sizeBytes":%d,"mimeType":"application/octet-stream"}],"conversations":[{"id":"c","createdAt":1,"updatedAt":1,"messages":[{"id":"m","role":"user","state":"completed","createdAt":1,"updatedAt":1,"attachmentDigests":[%s]}]}]}`, hash, len(data), refs)
	dir := packageText(t, raw)
	must(t, os.Mkdir(filepath.Join(dir, "attachments"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "attachments", "blob"), data, 0600))
	assertRejected(t, s, root, dir, storage.ErrImportBudget)
}
