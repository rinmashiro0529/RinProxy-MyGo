package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	manifestLimit = 8 << 20
	fileLimit     = 4 << 20
	packageLimit  = 32 << 20
	blobLimit     = 256
)

var errPackage = fmt.Errorf("%w: invalid migration package", ErrInvalid)
var ErrImportBudget = fmt.Errorf("%w: migration budget exceeded", ErrInvalid)
var ErrImportVersion = fmt.Errorf("%w: unsupported migration version", ErrInvalid)

// Only these wire fields participate in exchange. Embedded WP-11 types are
// decoded AFTER checking the wire schema; local projections are never inputs.
type exchangeManifest struct {
	FormatVersion int
	Conversations []exchangeTranscript
	Attachments   []exchangeBlob
	Memories      []Memory
	Skills        []Skill
	Settings      *Settings
	Preferences   []ModelPreference
}

type exchangeTranscript struct {
	Conversation
	Messages []exchangeMessage
}

type exchangeMessage struct {
	Message
	AttachmentDigests []string
}

type exchangeBlob struct {
	SHA256, MIMEType   string
	SizeBytes          *int64
	Path, InlineBase64 *string
	data               []byte
}

// V1Source is the complete source shape allowed in a v1 manifest. Keeping a
// separate wire type prevents future local fields from leaking into an export.
type V1Source struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

func ProjectV1Sources(sources []Source) []V1Source {
	out := make([]V1Source, 0, len(sources))
	for _, s := range sources {
		out = append(out, V1Source{s.Title, s.URL, s.Snippet})
	}
	return out
}

// V1Attempt contains only attempt fields represented by a v1 package.
// A replay must not compare or overwrite timings measured locally.
type V1Attempt struct {
	ID, Protocol, ModelID, RequestedEffort, AppliedEffort string
	OmittedEffort                                         bool
	State, FailureKind                                    string
	FailureStatus                                         int
	SkippedEvent                                          bool
	Usage                                                 Usage
	CreatedAt, CompletedAt                                int64
}

func projectV1Attempt(a Attempt) V1Attempt {
	return V1Attempt{
		ID: a.ID, Protocol: a.Protocol, ModelID: a.ModelID, RequestedEffort: a.RequestedEffort, AppliedEffort: a.AppliedEffort,
		OmittedEffort: a.OmittedEffort, State: a.State, FailureKind: a.FailureKind, FailureStatus: a.FailureStatus,
		SkippedEvent: a.SkippedEvent, Usage: a.Usage, CreatedAt: a.CreatedAt, CompletedAt: a.CompletedAt,
	}
}

func v1Provider(id string) bool {
	switch id {
	case "tavily", "brave", "exa", "serper", "serpAPI":
		return true
	}
	return false
}

// ProjectV1SearchProvider selects the first representable provider without
// modifying the independent settings or websearch_config snapshots.
func ProjectV1SearchProvider(chain []string, legacy string) string {
	for _, id := range chain {
		if v1Provider(id) {
			return id
		}
	}
	if v1Provider(legacy) {
		return legacy
	}
	return ""
}

var wireFields = map[string]string{
	"manifest":      "formatVersion conversations attachments memories skills settings preferences",
	"conversations": "id title serverIdentifier systemPrompt modelID reasoningEffort isPlaceholderTitle webSearchEnabled createdAt updatedAt messages",
	"messages":      "id role displayText expandedPrompt reasoning modelID state resolution failureKind searchStatus searchQuery searchSources replyToMessageID omittedTurns omittedMessages omittedCharacters omittedImages createdAt updatedAt attempts attachmentDigests",
	"attempts":      "id protocol modelID requestedEffort appliedEffort omittedEffort state failureKind failureStatus skippedEvent usage createdAt completedAt",
	"usage":         "input output reasoning total cacheRead cacheWrite",
	"searchSources": "title url snippet",
	"attachments":   "sha256 mimeType sizeBytes path inlineBase64",
	"settings":      "globalRules memoryEnabled searchProvider",
	"memories":      "id content pinned enabled createdAt updatedAt",
	"skills":        "id command name template enabled createdAt updatedAt",
	"preferences":   "serverIdentifier modelID reasoningEffort",
}

var arrayLimits = map[string]int{
	"conversations": 512, "messages": 4096, "attachments": blobLimit,
	"attachmentDigests": 4096, "attempts": 8192, "searchSources": 4096,
	"memories": 2048, "skills": 512, "preferences": 512,
}

// Count before allocating typed slices. Context-specific exact keys also
// reject case-folded aliases, duplicate keys and hidden/ignored subobjects.
func checkWire(ctx context.Context, raw []byte) error {
	if !utf8.Valid(raw) {
		return errPackage
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	count := map[string]int{}
	var value func(string, bool) error
	value = func(kind string, element bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		t, err := d.Token()
		if err != nil || t == nil {
			return errPackage
		}
		var close json.Delim
		switch {
		case !element && arrayLimits[kind] != 0:
			if t != json.Delim('[') {
				return errPackage
			}
			for d.More() {
				count[kind]++
				if count[kind] > arrayLimits[kind] {
					return ErrImportBudget
				}
				if err := value(kind, true); err != nil {
					return err
				}
			}
			close = ']'
		case wireFields[kind] != "":
			if t != json.Delim('{') {
				return errPackage
			}
			seen := make(map[string]bool)
			for d.More() {
				keyToken, err := d.Token()
				key, ok := keyToken.(string)
				if err != nil || !ok || len(key) == 0 || len(key) > 32 || strings.Contains(key, " ") ||
					!strings.Contains(" "+wireFields[kind]+" ", " "+key+" ") || seen[key] {
					return errPackage
				}
				seen[key] = true
				if err := value(key, false); err != nil {
					return err
				}
			}
			close = '}'
		default:
			if _, nested := t.(json.Delim); nested {
				return errPackage
			}
			return nil
		}
		t, err = d.Token()
		if err != nil || t != close {
			return errPackage
		}
		return nil
	}
	if err := value("manifest", false); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errPackage
	}
	return nil
}

var leafPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,95}$`)
var deviceName = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\.|$)`)

func safeLeaf(name string) bool {
	return leafPattern.MatchString(name) && !strings.Contains(name, "..") &&
		!strings.HasSuffix(name, ".") && !deviceName.MatchString(name)
}

// Use rooted handles for both directories; never resolve an archive-supplied
// path with os.Open. Check the opened identity against a non-following stat.
func checkRoot(r *os.Root, info os.FileInfo, max int) ([]os.DirEntry, error) {
	f, err := r.Open(".")
	if err != nil {
		return nil, errPackage
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errPackage
	}
	entries, err := f.ReadDir(max + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errPackage
	}
	if len(entries) > max {
		return nil, ErrImportBudget
	}
	return entries, nil
}

func readSized(r *os.Root, name string, info os.FileInfo) ([]byte, error) {
	f, err := r.Open(name)
	if err != nil {
		return nil, errPackage
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) || actual.Size() != info.Size() {
		return nil, errPackage
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errPackage
	}
	return data, nil
}

func readExchange(ctx context.Context, dir string) (*exchangeManifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, errPackage
	}
	// Clean only the trusted picker path, never a name from the manifest.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errPackage
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errPackage
	}
	defer root.Close()
	entries, err := checkRoot(root, info, 2)
	if err != nil {
		return nil, err
	}
	var manifest os.FileInfo
	var files *os.Root
	inventory := map[string]os.FileInfo{}
	var total int64
	for _, entry := range entries {
		st, err := root.Lstat(entry.Name())
		if err != nil {
			return nil, errPackage
		}
		switch entry.Name() {
		case "manifest.json":
			if !st.Mode().IsRegular() {
				return nil, errPackage
			}
			if st.Size() > manifestLimit {
				return nil, ErrImportBudget
			}
			manifest = st
			total += st.Size()
		case "attachments":
			if !st.IsDir() {
				return nil, errPackage
			}
			files, err = root.OpenRoot("attachments")
			if err != nil {
				return nil, errPackage
			}
			defer files.Close()
			children, err := checkRoot(files, st, blobLimit)
			if err != nil {
				return nil, err
			}
			for _, child := range children {
				if !safeLeaf(child.Name()) {
					return nil, errPackage
				}
				fi, err := files.Lstat(child.Name())
				if err != nil || !fi.Mode().IsRegular() {
					return nil, errPackage
				}
				if fi.Size() > fileLimit {
					return nil, ErrImportBudget
				}
				total += fi.Size()
				inventory[child.Name()] = fi
			}
		default:
			return nil, errPackage
		}
	}
	if total > packageLimit {
		return nil, ErrImportBudget
	}
	if manifest == nil {
		return nil, errPackage
	}
	raw, err := readSized(root, "manifest.json", manifest)
	if err != nil {
		return nil, err
	}
	if err = checkWire(ctx, raw); err != nil {
		return nil, err
	}
	var p exchangeManifest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(&p); err != nil {
		return nil, errPackage
	}
	if p.FormatVersion != 1 {
		return nil, ErrImportVersion
	}
	for i := range p.Attachments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := &p.Attachments[i]
		if !validDigest(b.SHA256) || b.MIMEType == "" || b.SizeBytes == nil || *b.SizeBytes < 0 ||
			(b.Path == nil) == (b.InlineBase64 == nil) {
			return nil, errPackage
		}
		if *b.SizeBytes > fileLimit {
			return nil, ErrImportBudget
		}
		if b.Path != nil {
			leaf, ok := strings.CutPrefix(*b.Path, "attachments/")
			st := inventory[leaf]
			if !ok || !safeLeaf(leaf) || st == nil || st.Size() != *b.SizeBytes {
				return nil, errPackage
			}
			b.data, err = readSized(files, leaf, st)
			if err != nil {
				return nil, err
			}
			delete(inventory, leaf)
		} else {
			src := *b.InlineBase64
			if len(src) != base64.StdEncoding.EncodedLen(int(*b.SizeBytes)) || strings.ContainsAny(src, "\r\n") {
				return nil, errPackage
			}
			b.data, err = base64.StdEncoding.Strict().DecodeString(src)
			if err != nil || int64(len(b.data)) != *b.SizeBytes {
				return nil, errPackage
			}
		}
		sum := sha256.Sum256(b.data)
		if hex.EncodeToString(sum[:]) != b.SHA256 {
			return nil, ErrAttachmentCorrupt
		}
	}
	if len(inventory) != 0 {
		return nil, errPackage
	}
	return &p, nil
}
