package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
)

type ImportConflict struct {
	Kind string
	// Index is the zero-based position in the input array; Parent is the
	// containing object ID for nested records. Never return differing values.
	Index  int
	Parent string
}

type ImportSummary struct {
	Conversations, Messages, Attachments, Attempts int
	Memories, Skills, Preferences, Skipped         int
	HasServerIdentifier                            bool
	Warnings                                       []string
	Conflicts                                      []ImportConflict
}

// PreflightImport takes a trusted host-selected package directory. It never
// stages files or mutates the store. An identity conflict returns the populated
// report and ErrConflict. A malformed package is not a partial import plan.
func PreflightImport(ctx context.Context, s *ChatStore, dir string) (ImportSummary, error) {
	return runImport(ctx, s, dir, false)
}

// ExecuteImport rereads all bytes; it never trusts counts or skip decisions
// from the preview. The caller owns consent and the selected package lifetime.
func ExecuteImport(ctx context.Context, s *ChatStore, dir string) (ImportSummary, error) {
	return runImport(ctx, s, dir, true)
}

func runImport(ctx context.Context, s *ChatStore, dir string, execute bool) (ImportSummary, error) {
	p, err := readExchange(ctx, dir)
	if err != nil {
		return ImportSummary{}, err
	}
	blobs, report, err := p.validate()
	if err != nil {
		return ImportSummary{}, err
	}
	err = s.serial(ctx, func() error {
		// Borrow the pinned connection synchronously under the owner's gate.
		// The private admission token lets us reuse the frozen public WP-11
		// reads and InsertRecords without releasing the owner's token between
		// comparison and commit. This view never escapes and must not Close.
		view := &ChatStore{db: s.db, conn: s.conn, dir: s.dir, opts: s.opts, gate: make(chan struct{}, 1)}
		view.gate <- struct{}{}
		batch, err := p.compare(ctx, view, blobs, &report)
		if err != nil || !execute {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(batch.Transcripts)+len(batch.Library.Memories)+len(batch.Library.Skills)+len(batch.Preferences) == 0 && batch.Library.Settings == nil {
			return nil
		}
		var absent []string
		for _, b := range p.Attachments {
			_, err := os.Lstat(filepath.Join(view.dir, b.SHA256))
			if errors.Is(err, os.ErrNotExist) {
				absent = append(absent, b.SHA256)
			} else if err != nil {
				return err
			}
		}
		if err = view.InsertRecords(ctx, batch); err != nil {
			// On a live rollback clean only files this batch could have created;
			// keep unrelated crash residue intact. Do not trust a failed COMMIT
			// as proof that a file is unreferenced. Process death uses WP-11 GC.
			for _, hash := range absent {
				_, e := metadata(view.conn.QueryRowContext(context.WithoutCancel(ctx), attachmentSelect+" WHERE sha256=?", hash))
				if errors.Is(e, ErrNotFound) {
					e = os.Remove(filepath.Join(view.dir, hash))
					if errors.Is(e, os.ErrNotExist) {
						e = nil
					}
				}
				err = errors.Join(err, e)
			}
		}
		return err
	})
	return report, err
}

var importID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type idSet map[string]bool

func (seen idSet) add(id string) bool {
	if !importID.MatchString(id) || seen[id] {
		return false
	}
	seen[id] = true
	return true
}
func terminal(v string) bool {
	return v == "completed" || v == "interrupted" || v == "failed" || v == "stopped"
}
func dates(created, updated int64) bool { return created > 0 && updated >= created }

func (p *exchangeManifest) validate() (map[string]*exchangeBlob, ImportSummary, error) {
	r := ImportSummary{Conversations: len(p.Conversations), Attachments: len(p.Attachments), Memories: len(p.Memories), Skills: len(p.Skills), Preferences: len(p.Preferences), Warnings: []string{"privateContent"}}
	blobs := make(map[string]*exchangeBlob)
	for i := range p.Attachments {
		b := &p.Attachments[i]
		if blobs[b.SHA256] != nil {
			return nil, r, errPackage
		}
		blobs[b.SHA256] = b
	}
	refs := map[string]bool{}
	unknownHistory := false
	var refBytes int64
	chats, messages, attemptIDs := idSet{}, idSet{}, idSet{}
	for _, tr := range p.Conversations {
		if !chats.add(tr.ID) || !dates(tr.CreatedAt, tr.UpdatedAt) {
			return nil, r, errPackage
		}
		if tr.ServerIdentifier != "" {
			if !validServer(tr.ServerIdentifier) {
				return nil, r, errPackage
			}
			r.HasServerIdentifier = true
		} else if len(tr.Messages) != 0 {
			unknownHistory = true
		}
		seen := idSet{}
		last := tr.CreatedAt
		for _, m := range tr.Messages {
			r.Messages++
			if !messages.add(m.ID) || !dates(m.CreatedAt, m.UpdatedAt) || m.CreatedAt < last ||
				(m.ReplyToMessageID != "" && !seen[m.ReplyToMessageID]) ||
				!terminal(m.State) || (m.Role != "assistant" && (m.Role != "user" || m.State != "completed" || len(m.Attempts) != 0)) ||
				min(m.OmittedTurns, m.OmittedMessages, m.OmittedCharacters, m.OmittedImages) < 0 {
				return nil, r, errPackage
			}
			last = m.CreatedAt
			seen[m.ID] = true
			var previous int64
			for _, a := range m.Attempts {
				r.Attempts++
				if !attemptIDs.add(a.ID) || !terminal(a.State) || !dates(a.CreatedAt, a.CompletedAt) || a.CreatedAt < previous {
					return nil, r, errPackage
				}
				previous = a.CreatedAt
			}
			for _, hash := range m.AttachmentDigests {
				b := blobs[hash]
				if b == nil {
					return nil, r, errPackage
				}
				refs[hash] = true
				refBytes += *b.SizeBytes
				if refBytes > packageLimit {
					return nil, r, ErrImportBudget
				}
			}
		}
	}
	if len(refs) != len(blobs) {
		return nil, r, errPackage
	}
	mems, skills := idSet{}, idSet{}
	commands := map[string]bool{}
	for _, m := range p.Memories {
		if !mems.add(m.ID) || !dates(m.CreatedAt, m.UpdatedAt) {
			return nil, r, errPackage
		}
	}
	for i := range p.Skills {
		s := &p.Skills[i]
		cmd, err := command(s.Command)
		if err != nil || commands[cmd] || !skills.add(s.ID) || !dates(s.CreatedAt, s.UpdatedAt) {
			return nil, r, errPackage
		}
		s.Command = cmd
		commands[cmd] = true
	}
	if p.Settings != nil && p.Settings.SearchProvider != "" && !v1Provider(p.Settings.SearchProvider) {
		return nil, r, errPackage
	}
	servers := map[string]bool{}
	for _, pref := range p.Preferences {
		if !validServer(pref.ServerIdentifier) || servers[pref.ServerIdentifier] {
			return nil, r, errPackage
		}
		servers[pref.ServerIdentifier] = true
		r.HasServerIdentifier = true
	}
	if r.HasServerIdentifier {
		r.Warnings = append(r.Warnings, "serverIdentifierDisclosesInfrastructure")
	}
	if unknownHistory {
		r.Warnings = append(r.Warnings, "unknownHistoryRequiresConfirmation")
	}
	return blobs, r, nil
}

func (r *ImportSummary) collision(kind string, index int, parent string) {
	r.Conflicts = append(r.Conflicts, ImportConflict{kind, index, parent})
}

func (p *exchangeManifest) compare(ctx context.Context, s *ChatStore, blobs map[string]*exchangeBlob, r *ImportSummary) (Records, error) {
	var out Records
	for i, b := range p.Attachments {
		a, err := metadata(s.conn.QueryRowContext(ctx, attachmentSelect+" WHERE sha256=?", b.SHA256))
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return out, err
		case a.MIMEType != b.MIMEType || a.SizeBytes != *b.SizeBytes:
			r.collision("attachment", i, "")
		default:
			if err := s.verify(a, io.Discard); err != nil {
				return out, err
			}
			r.Skipped++
		}
	}
	for i, tr := range p.Conversations {
		old, ms, err := s.Read(ctx, tr.ID)
		exists := err == nil
		if err != nil && !errors.Is(err, ErrNotFound) {
			return out, err
		}
		if exists {
			old.Version, old.MessageCount, old.LastMessageAt = 0, 0, 0
			old.PinnedAt, old.FolderID = 0, ""
			old.SummaryText, old.LastMessageState = "", ""
			if old != tr.Conversation || len(ms) != len(tr.Messages) {
				r.collision("conversation", i, "")
			} else {
				r.Skipped++
			}
		}
		t := Transcript{Conversation: tr.Conversation}
		for j, m := range tr.Messages {
			if exists && j < len(ms) && ms[j].ID == m.ID {
				old := ms[j]
				if !sameExchangeMessage(old, m) {
					r.collision("message", j, tr.ID)
				} else {
					r.Skipped++
				}
				if slices.EqualFunc(old.Attempts, m.Attempts, func(a, b Attempt) bool {
					return projectV1Attempt(a) == projectV1Attempt(b)
				}) {
					r.Skipped += len(m.Attempts)
				} else {
					r.collision("attemptHistory", j, tr.ID)
				}
				continue
			}
			if exists {
				r.collision("message", j, tr.ID)
				continue
			}
			// Message/attempt IDs are global within their record type, even
			// when the conversation itself is new.
			found, err := importIDExists(ctx, s, "SELECT 1 FROM messages WHERE id=?1 UNION ALL SELECT 1 FROM reply_versions WHERE id=?1", m.ID)
			if err != nil {
				return out, err
			}
			if found {
				r.collision("message", j, tr.ID)
			}
			for k, a := range m.Attempts {
				found, err = importIDExists(ctx, s, `SELECT 1 FROM attempts WHERE id=?1 UNION ALL SELECT 1 FROM reply_versions,json_each(attempts_json) WHERE json_extract(json_each.value,'$.ID')=?1`, a.ID)
				if err != nil {
					return out, err
				}
				if found {
					r.collision("attempt", k, m.ID)
				}
			}
			entry := Entry{Message: m.Message}
			for _, hash := range m.AttachmentDigests {
				b := blobs[hash]
				entry.Files = append(entry.Files, Blob{SHA256: hash, MIMEType: b.MIMEType, Data: bytes.NewReader(b.data)})
			}
			t.Entries = append(t.Entries, entry)
		}
		if !exists {
			out.Transcripts = append(out.Transcripts, t)
		}
	}
	local, err := s.ReadLibrary(ctx)
	if err != nil {
		return out, err
	}
	if p.Settings != nil {
		switch {
		case local.Settings == nil:
			out.Library.Settings = p.Settings
		case *local.Settings == *p.Settings:
			r.Skipped++
		default:
			// An old package can match the retained legacy settings above, or
			// the v1 projection of the current search chain. Never import a chain.
			cfg, _, err := s.ReadWebSearchConfig(ctx)
			if err != nil {
				return out, err
			}
			projected := *local.Settings
			projected.SearchProvider = ProjectV1SearchProvider(cfg.SearchChain, projected.SearchProvider)
			if projected == *p.Settings {
				r.Skipped++
			} else {
				r.collision("settings", 0, "")
			}
		}
	}
	out.Library.Memories = compareByID(p.Memories, local.Memories, func(v Memory) string { return v.ID }, "memory", r)
	out.Library.Skills = compareByID(p.Skills, local.Skills, func(v Skill) string { return v.ID }, "skill", r)
	owners := map[string]string{}
	for _, sk := range local.Skills {
		owners[sk.Command] = sk.ID
	}
	for i, sk := range p.Skills {
		if owner := owners[sk.Command]; owner != "" && owner != sk.ID {
			r.collision("skillCommand", i, "")
		}
	}
	if len(p.Preferences) > 0 {
		local, err := s.Preferences(ctx)
		if err != nil {
			return out, err
		}
		out.Preferences = compareByID(p.Preferences, local, func(v ModelPreference) string { return v.ServerIdentifier }, "preference", r)
	}
	if len(r.Conflicts) > 0 {
		return out, ErrConflict
	}
	return out, nil
}

func compareByID[T comparable](incoming, local []T, key func(T) string, kind string, r *ImportSummary) []T {
	index := map[string]T{}
	for _, v := range local {
		index[key(v)] = v
	}
	var out []T
	for i, v := range incoming {
		old, ok := index[key(v)]
		switch {
		case !ok:
			out = append(out, v)
		case old == v:
			r.Skipped++
		default:
			r.collision(kind, i, "")
		}
	}
	return out
}

func importIDExists(ctx context.Context, s *ChatStore, query, id string) (bool, error) {
	var one int
	err := s.conn.QueryRowContext(ctx, query, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func sameExchangeMessage(old Message, m exchangeMessage) bool {
	if len(old.Attachments) != len(m.AttachmentDigests) || !slices.Equal(ProjectV1Sources(old.SearchSources), ProjectV1Sources(m.SearchSources)) {
		return false
	}
	for i, a := range old.Attachments {
		if a.SHA256 != m.AttachmentDigests[i] {
			return false
		}
	}
	// Seq is represented by position; compare ordered attempts separately.
	old.Seq = 0
	old.ToolSteps, old.LastInputTokens = nil, ""
	old.VersionIndex = 0
	old.Attachments = nil
	old.Attempts, m.Attempts = nil, nil
	old.SearchSources, m.SearchSources = nil, nil
	return reflect.DeepEqual(old, m.Message)
}
