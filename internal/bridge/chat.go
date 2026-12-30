package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"cpa-quota-mygo/internal/platform/input"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/storage"
	"github.com/egoist/mygo"
)

const (
	maxDraftScopeKeyLen = 256
	maxDraftTextLen     = 1 << 20 // 1 MiB non-secret composer text limit
)

// DraftStore backs host-memory non-secret composer drafts across WebView close/reopen.
type DraftStore interface {
	SaveDraft(key, text string)
	LoadDraft(key string) (string, bool)
	ClearDraft(key string)
}

type memoryDraftStore struct {
	mu     sync.Mutex
	drafts map[string]string
}

func newMemoryDraftStore() *memoryDraftStore {
	return &memoryDraftStore{drafts: make(map[string]string)}
}

func (m *memoryDraftStore) SaveDraft(key, text string) {
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if text == "" {
		delete(m.drafts, key)
		return
	}
	m.drafts[key] = text
}

func (m *memoryDraftStore) LoadDraft(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.drafts[key]
	return v, ok
}

func (m *memoryDraftStore) ClearDraft(key string) {
	if key == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.drafts, key)
}

// HostDropQueue stages dropped files exclusively in Go host space (DisablePageFileDrop: true)
// and notifies the active WebView with opaque handles only (zero host paths).
type HostDropQueue struct {
	mu      sync.Mutex
	pending []PickImagesResult
	changed chan struct{}
}

func NewHostDropQueue() *HostDropQueue {
	return &HostDropQueue{changed: make(chan struct{})}
}

func (q *HostDropQueue) push(res PickImagesResult) {
	if q == nil || (len(res.Accepted) == 0 && len(res.Rejected) == 0) {
		return
	}
	q.mu.Lock()
	if len(q.pending) >= 16 {
		q.pending = q.pending[1:]
	}
	q.pending = append(q.pending, res)
	close(q.changed)
	q.changed = make(chan struct{})
	q.mu.Unlock()
}

func (q *HostDropQueue) drain() (PickImagesResult, <-chan struct{}) {
	out := PickImagesResult{Accepted: []ImageHandle{}, Rejected: []RejectedImage{}}
	if q == nil {
		ch := make(chan struct{})
		return out, ch
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, item := range q.pending {
		out.Accepted = append(out.Accepted, item.Accepted...)
		out.Rejected = append(out.Rejected, item.Rejected...)
		out.EvictedHandleIDs = append(out.EvictedHandleIDs, item.EvictedHandleIDs...)
	}
	q.pending = nil
	return out, q.changed
}

type ChatService struct {
	mainAccess
	chat       *app.ChatWorkspace
	native     ChatDialogs
	images     *input.AttachmentPool
	drafts     DraftStore
	dropQueue  *HostDropQueue
	blacklists []string
	winGen     func() uint64
}

type ChatDialogs struct {
	Open               func() ([]string, error)
	Save               func(name string) (string, error)
	ClipboardReadImage func() []byte
	ClipboardReadFiles func() ([]string, error)
	BlacklistedRoots   []string
	Drafts             DraftStore
	DropQueue          *HostDropQueue
	WindowGeneration   func() uint64
}

func NewChatService(w *app.ChatWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) ChatService {
	return NewChatServiceWithDialogs(w, p, h, ChatDialogs{}, input.NewImageRegistry(time.Now))
}

func NewChatServiceWithDialogs(w *app.ChatWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr, d ChatDialogs, r *input.ImageRegistry) ChatService {
	drafts := d.Drafts
	if drafts == nil {
		drafts = newMemoryDraftStore()
	}
	drops := d.DropQueue
	if drops == nil {
		drops = NewHostDropQueue()
	}
	return ChatService{
		mainAccess: mainAccess{page: p, handle: h},
		chat:       w,
		native:     d,
		images:     r,
		drafts:     drafts,
		dropQueue:  drops,
		blacklists: slices.Clone(d.BlacklistedRoots),
		winGen:     d.WindowGeneration,
	}
}

type ImageHandle struct {
	HandleID         string `json:"handleId"`
	ThumbnailDataURL string `json:"thumbnailDataUrl"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	ExpiresAt        string `json:"expiresAt"`
}
type RejectedImage struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}
type PickImagesResult struct {
	Accepted         []ImageHandle   `json:"accepted"`
	Rejected         []RejectedImage `json:"rejected"`
	EvictedHandleIDs []string        `json:"evictedHandleIds,omitempty"`
}

func (s ChatService) currentWinGen() uint64 {
	if s.winGen != nil {
		return s.winGen()
	}
	return 0
}

func stagePathsIntoPool(
	ctx context.Context,
	workspace *app.ChatWorkspace,
	pool *input.AttachmentPool,
	owner uintptr,
	winGen uint64,
	conversationID string,
	paths []string,
	blacklistedRoots []string,
	redactBlockedNames bool,
) (PickImagesResult, error) {
	out := PickImagesResult{Accepted: []ImageHandle{}, Rejected: []RejectedImage{}}
	if workspace == nil || workspace.Tasks == nil || pool == nil {
		return out, errors.New("chatUnavailable")
	}
	if conversationID == "new" {
		conversationID = ""
	}
	epoch := workspace.Tasks.InferenceState().Epoch
	for i, rawPath := range paths {
		name := filepath.Base(rawPath)
		if redactBlockedNames {
			name = "dropped-file"
		}
		reject := func(reason string) {
			n := name
			if reason == input.ErrAttachmentPathBlocked.Error() && redactBlockedNames {
				n = "blocked"
			}
			out.Rejected = append(out.Rejected, RejectedImage{Name: n, Reason: reason})
		}
		if i >= chat.MaxImages {
			reject("tooMany")
			continue
		}
		if ctx.Err() != nil {
			return out, context.Canceled
		}
		if epoch != workspace.Tasks.InferenceState().Epoch {
			reject("expired")
			continue
		}
		img, err := readValidatedImage(ctx, rawPath, blacklistedRoots)
		if ctx.Err() != nil {
			return out, context.Canceled
		}
		if err != nil {
			reject(err.Error())
			continue
		}
		if epoch != workspace.Tasks.InferenceState().Epoch {
			reject("expired")
			continue
		}
		lease, evicted, err := pool.Stage(input.StageAttachmentRequest{
			Owner:          owner,
			WinGen:         winGen,
			ConversationID: conversationID,
			Epoch:          epoch,
			JPEG:           img.JPEG,
			Thumbnail:      img.Thumbnail,
			Width:          img.Width,
			Height:         img.Height,
		})
		if len(evicted) > 0 {
			out.EvictedHandleIDs = append(out.EvictedHandleIDs, evicted...)
		}
		if err != nil {
			reject(err.Error())
			continue
		}
		out.Accepted = append(out.Accepted, ImageHandle{
			HandleID:         lease.HandleID,
			ThumbnailDataURL: img.Thumbnail,
			Width:            img.Width,
			Height:           img.Height,
			ExpiresAt:        lease.ExpiresAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return out, nil
}

// NewHostFileDropHandler returns a Go-only callback for mygo.Window.OnFileDrop.
// File paths are validated and sanitized inside Go and NEVER cross IPC into WebView.
func NewHostFileDropHandler(
	workspace *app.ChatWorkspace,
	pool *input.AttachmentPool,
	dropQueue *HostDropQueue,
	blacklistedRoots []string,
	winGen func() uint64,
) func(ctx context.Context, owner uintptr, paths []string) PickImagesResult {
	roots := slices.Clone(blacklistedRoots)
	return func(ctx context.Context, owner uintptr, paths []string) PickImagesResult {
		if owner == 0 || len(paths) == 0 {
			return PickImagesResult{Accepted: []ImageHandle{}, Rejected: []RejectedImage{}}
		}
		var gen uint64
		if winGen != nil {
			gen = winGen()
		}
		res, err := stagePathsIntoPool(ctx, workspace, pool, owner, gen, "", paths, roots, true)
		if err != nil {
			return PickImagesResult{Accepted: []ImageHandle{}, Rejected: []RejectedImage{}}
		}
		if dropQueue != nil {
			dropQueue.push(res)
		}
		return res
	}
}

func (s ChatService) PickImages(ctx context.Context, conversationId string) (PickImagesResult, error) {
	out := PickImagesResult{[]ImageHandle{}, []RejectedImage{}, nil}
	owner := s.caller(ctx)
	if owner == 0 {
		return out, errCaller
	}
	if s.native.Open == nil {
		return out, errors.New("pickerUnavailable")
	}
	paths, e := s.native.Open()
	if e != nil {
		return out, errors.New("pickerUnavailable")
	}
	return stagePathsIntoPool(ctx, s.chat, s.images, owner, s.currentWinGen(), conversationId, paths, s.blacklists, false)
}

// CaptureClipboardAttachment reads an image bitmap or copied image files directly
// from the host clipboard with ZERO path/bytes parameters from WebView.
func (s ChatService) CaptureClipboardAttachment(ctx context.Context, conversationId string) (PickImagesResult, error) {
	out := PickImagesResult{Accepted: []ImageHandle{}, Rejected: []RejectedImage{}}
	owner := s.caller(ctx)
	if owner == 0 {
		return out, errCaller
	}
	if s.chat == nil || s.chat.Tasks == nil || s.images == nil {
		return out, errors.New("chatUnavailable")
	}
	if conversationId == "new" {
		conversationId = ""
	}

	if s.native.ClipboardReadImage != nil {
		if rawImg := s.native.ClipboardReadImage(); len(rawImg) > 0 {
			epoch := s.chat.Tasks.InferenceState().Epoch
			if epoch == "" {
				out.Rejected = append(out.Rejected, RejectedImage{Name: "clipboard.png", Reason: "expired"})
				return out, nil
			}
			if len(rawImg) > chat.MaxImageBytes {
				out.Rejected = append(out.Rejected, RejectedImage{Name: "clipboard.png", Reason: "tooLarge"})
				return out, nil
			}
			img, err := chat.SanitizeImage(ctx, bytes.NewReader(rawImg))
			if ctx.Err() != nil {
				return out, context.Canceled
			}
			if err != nil {
				out.Rejected = append(out.Rejected, RejectedImage{Name: "clipboard.png", Reason: err.Error()})
				return out, nil
			}
			if epoch != s.chat.Tasks.InferenceState().Epoch {
				out.Rejected = append(out.Rejected, RejectedImage{Name: "clipboard.png", Reason: "expired"})
				return out, nil
			}
			lease, evicted, err := s.images.Stage(input.StageAttachmentRequest{
				Owner:          owner,
				WinGen:         s.currentWinGen(),
				ConversationID: conversationId,
				Epoch:          epoch,
				JPEG:           img.JPEG,
				Thumbnail:      img.Thumbnail,
				Width:          img.Width,
				Height:         img.Height,
			})
			out.EvictedHandleIDs = evicted
			if err != nil {
				out.Rejected = append(out.Rejected, RejectedImage{Name: "clipboard.png", Reason: err.Error()})
				return out, nil
			}
			out.Accepted = append(out.Accepted, ImageHandle{
				HandleID:         lease.HandleID,
				ThumbnailDataURL: img.Thumbnail,
				Width:            img.Width,
				Height:           img.Height,
				ExpiresAt:        lease.ExpiresAt.UTC().Format(time.RFC3339Nano),
			})
			return out, nil
		}
	}

	if s.native.ClipboardReadFiles != nil {
		files, err := s.native.ClipboardReadFiles()
		if err == nil && len(files) > 0 {
			return stagePathsIntoPool(ctx, s.chat, s.images, owner, s.currentWinGen(), conversationId, files, s.blacklists, true)
		}
	}
	return out, nil
}

func (s ChatService) DrainDroppedAttachments(ctx context.Context, conversationId string) (PickImagesResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return PickImagesResult{}, errCaller
	}
	res, _ := s.dropQueue.drain()
	if conversationId != "" && conversationId != "new" && len(res.Accepted) > 0 && s.chat != nil && s.chat.Tasks != nil && s.images != nil {
		s.images.BindDraft(owner, s.chat.Tasks.InferenceState().Epoch, conversationId)
	}
	return res, nil
}

func (s ChatService) WatchDroppedAttachments(ctx context.Context, ch *mygo.Channel[PickImagesResult]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	if ch == nil {
		return errors.New("invalid_channel")
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		res, changed := s.dropQueue.drain()
		if len(res.Accepted) > 0 || len(res.Rejected) > 0 {
			timer := time.AfterFunc(2*time.Second, ch.Close)
			err := ch.Send(res)
			if !timer.Stop() || err != nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
	}
}

func (s ChatService) PinQueuedAttachments(ctx context.Context, handleIds []string, pinned bool) error {
	owner := s.caller(ctx)
	if owner == 0 {
		return errCaller
	}
	if s.images == nil {
		return chat.ErrInput
	}
	return chatError(s.images.PinQueuedAttachments(owner, handleIds, pinned))
}

func (s ChatService) ReleaseAttachments(ctx context.Context, handleIds []string) error {
	owner := s.caller(ctx)
	if owner == 0 {
		return errCaller
	}
	if s.images == nil {
		return chat.ErrInput
	}
	return chatError(s.images.ReleaseAttachments(owner, handleIds))
}

func readValidatedImage(ctx context.Context, path string, blacklistedRoots []string) (chat.SanitizedImage, error) {
	var no chat.SanitizedImage
	f, info, err := input.OpenValidatedAttachmentFile(path, blacklistedRoots)
	if err != nil {
		if errors.Is(err, input.ErrAttachmentPathBlocked) {
			return no, input.ErrAttachmentPathBlocked
		}
		return no, errors.New("decodeFailed")
	}
	defer f.Close()
	if info.Size() > chat.MaxImageBytes {
		return no, errors.New("tooLarge")
	}
	return chat.SanitizeImage(ctx, f)
}

func (s ChatService) GetMessageImageThumbnails(ctx context.Context, conversationId, messageId string) ([]string, error) {
	return chatCall(s, ctx, func() ([]string, error) { return s.chat.MessageThumbnails(ctx, conversationId, messageId) })
}

type ExportResult struct {
	Status    string `json:"status"`
	ErrorCode string `json:"errorCode,omitempty"`
}

func exportName(title string) string {
	r := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, title))
	name := strings.Trim(string(r[:min(80, len(r))]), " .")
	if name == "" {
		name = "对话"
	}
	if !filepath.IsLocal(name + ".md") {
		name = "_" + name
	}
	return name + ".md"
}

func (s ChatService) ExportConversation(ctx context.Context, conversationId string) (ExportResult, error) {
	if s.caller(ctx) == 0 {
		return ExportResult{}, errCaller
	}
	failed := ExportResult{"failed", "exportFailed"}
	data, e := s.chat.ExportMarkdown(ctx, conversationId)
	if e != nil || s.native.Save == nil {
		return failed, nil
	}
	title, _, _ := strings.Cut(strings.TrimPrefix(string(data), "# "), "\n")
	path, e := s.native.Save(exportName(title))
	if e != nil {
		return failed, nil
	}
	if path == "" || ctx.Err() != nil {
		return ExportResult{Status: "cancelled"}, nil
	}
	if atomicExport(ctx, path, data) != nil {
		return failed, nil
	}
	return ExportResult{Status: "saved"}, nil
}

func atomicExport(ctx context.Context, path string, data []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".chat-*.tmp")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	_, e = f.Write(data)
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return os.Rename(name, path)
}

// No SQL, filesystem, transport, or formatted provider diagnostics cross IPC.
func chatError(e error) error {
	if e == nil {
		return nil
	}
	for _, known := range []error{
		chat.ErrBusy,
		chat.ErrConfirmation,
		chat.ErrInput,
		chat.ErrKey,
		chat.ErrModel,
		chat.ErrVaultWrite,
		chat.ErrConnectionChanged,
		chat.ErrForkUnavailable,
		chat.ErrForkModeForbidden,
		chat.ErrCleanTurnBoundaryRequired,
		connection.ErrNotConnected,
		storage.ErrConflict,
		storage.ErrNotFound,
		storage.ErrReplyNotSelectable,
		storage.ErrInvalid,
		context.Canceled,
	} {
		if errors.Is(e, known) {
			return known
		}
	}
	var failure *chat.Failure
	if errors.As(e, &failure) {
		return errors.New(failure.Kind)
	}
	var cleanup *storage.CleanupError
	if errors.As(e, &cleanup) {
		return errors.New("committedCleanupPending")
	}
	return errors.New("chatUnavailable")
}

func chatCall[T any](s ChatService, ctx context.Context, fn func() (T, error)) (T, error) {
	if s.caller(ctx) == 0 {
		var zero T
		return zero, errCaller
	}
	v, e := fn()
	return v, chatError(e)
}

func (s ChatService) CreateConversation(ctx context.Context, webSearch bool, systemPrompt string) (app.ChatSummary, error) {
	return chatCall(s, ctx, func() (app.ChatSummary, error) {
		epoch := s.chat.Tasks.InferenceState().Epoch
		v, e := s.chat.Create(ctx, webSearch, systemPrompt)
		if e == nil {
			s.images.BindDraft(s.caller(ctx), epoch, v.ID)
		}
		return v, e
	})
}

func (s ChatService) ListSummaries(ctx context.Context) ([]app.ChatSummary, error) {
	return chatCall(s, ctx, func() ([]app.ChatSummary, error) { return s.chat.List(ctx) })
}

func (s ChatService) ReadConversation(ctx context.Context, conversationId string) (app.ChatConversation, error) {
	return chatCall(s, ctx, func() (app.ChatConversation, error) { return s.chat.Read(ctx, conversationId) })
}

func (s ChatService) Delete(ctx context.Context, scope chat.Scope) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return chatError(s.chat.Delete(ctx, scope))
}

func (s ChatService) Rename(ctx context.Context, scope chat.Scope, title string) (string, error) {
	return chatCall(s, ctx, func() (string, error) { return s.chat.Rename(ctx, scope, title) })
}

func (s ChatService) UpdateConversationSettings(ctx context.Context, scope chat.Scope, systemPrompt string, webSearch bool) (string, error) {
	return chatCall(s, ctx, func() (string, error) { return s.chat.UpdateSettings(ctx, scope, systemPrompt, webSearch) })
}

func (s ChatService) DiscoverInferenceKeys(ctx context.Context) (chat.KeyChoices, error) {
	return chatCall(s, ctx, func() (chat.KeyChoices, error) { return s.chat.Tasks.Discover(ctx) })
}

func (s ChatService) SelectInferenceKey(ctx context.Context, optionId string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return chatError(s.chat.Tasks.SelectKey(optionId))
}

func (s ChatService) GetInferenceState(ctx context.Context) (chat.InferenceState, error) {
	return chatCall(s, ctx, func() (chat.InferenceState, error) { return s.chat.Tasks.InferenceState(), nil })
}

func (s ChatService) RefreshModels(ctx context.Context) ([]chat.Model, error) {
	return chatCall(s, ctx, func() ([]chat.Model, error) { return s.chat.Tasks.Models(ctx) })
}

func (s ChatService) SelectModel(ctx context.Context, modelId, effort string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return chatError(s.chat.Tasks.SelectModel(modelId, chat.Effort(effort)))
}

func (s ChatService) command(ctx context.Context, mode string, cmd chat.Command) (chat.Decision, error) {
	return chatCall(s, ctx, func() (chat.Decision, error) {
		owner := s.caller(ctx)
		d, err := s.chat.Tasks.Start(chat.WithImageUse(ctx, s.images.With(owner)), mode, cmd)
		if err == nil && d.ConfirmationID != "" && len(cmd.Attachments) > 0 && s.images != nil {
			_ = s.images.PinQueuedAttachments(owner, cmd.Attachments, true)
		}
		return d, err
	})
}

func (s ChatService) Send(ctx context.Context, cmd chat.Command) (chat.Decision, error) {
	return s.command(ctx, "send", cmd)
}

func (s ChatService) EditAndResend(ctx context.Context, cmd chat.Command) (chat.Decision, error) {
	return s.command(ctx, "edit", cmd)
}

func (s ChatService) Regenerate(ctx context.Context, cmd chat.Command) (chat.Decision, error) {
	return s.command(ctx, "regenerate", cmd)
}

func (s ChatService) Continue(ctx context.Context, cmd chat.Command) (chat.Decision, error) {
	return s.command(ctx, "continue", cmd)
}

func (s ChatService) Confirm(ctx context.Context, conversationId, confirmationId string) (chat.Decision, error) {
	return chatCall(s, ctx, func() (chat.Decision, error) {
		return s.chat.Tasks.Confirm(chat.WithImageUse(ctx, s.images.With(s.caller(ctx))), conversationId, confirmationId)
	})
}

func (s ChatService) StopGeneration(ctx context.Context, epoch, operationId string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	s.chat.Tasks.Stop(epoch, operationId)
	return nil
}

func (s ChatService) SearchConversations(ctx context.Context, query string) ([]string, error) {
	return chatCall(s, ctx, func() ([]string, error) { return s.chat.Search(ctx, query) })
}

func (s ChatService) GetLibrary(ctx context.Context) (app.ChatLibrary, error) {
	return chatCall(s, ctx, func() (app.ChatLibrary, error) { return s.chat.Library(ctx) })
}

func (s ChatService) UpdateLibrary(ctx context.Context, library app.ChatLibrary) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return chatError(s.chat.SaveLibrary(ctx, library))
}

func (s ChatService) GetSnapshot(ctx context.Context) (chat.ChatEvent, error) {
	return chatCall(s, ctx, func() (chat.ChatEvent, error) { v, _, _ := s.chat.Tasks.Watch(); return v, nil })
}

func (s ChatService) Watch(ctx context.Context, ch *mygo.Channel[chat.ChatEvent]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, ch, s.chat.Tasks.Watch)
}

func (s ChatService) GetLiveSnapshot(ctx context.Context, streamKey string) (chat.LiveStreamSnapshot, error) {
	return chatCall(s, ctx, func() (chat.LiveStreamSnapshot, error) {
		return s.chat.GetLiveSnapshot(ctx, streamKey)
	})
}

func (s ChatService) WatchDelta(ctx context.Context, streamKey string, ch *mygo.Channel[chat.ChatDeltaFrame]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	if ch == nil {
		return errors.New("invalid_channel")
	}
	if s.chat == nil || s.chat.Tasks == nil {
		return errors.New("chatUnavailable")
	}
	sub := s.chat.Tasks.SubscribeDelta(streamKey)
	defer sub.Close()

	sendBounded := func(frame chat.ChatDeltaFrame) bool {
		timer := time.AfterFunc(2*time.Second, ch.Close)
		err := ch.Send(frame)
		if !timer.Stop() || err != nil {
			return false
		}
		return true
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case rf := <-sub.ResyncSignal():
			_ = sendBounded(rf)
			return nil
		case frame, ok := <-sub.Frames():
			if !ok {
				if rf, hasResync := sub.ResyncFrame(); hasResync {
					_ = sendBounded(rf)
				}
				return nil
			}
			if !sendBounded(frame) {
				return nil
			}
		}
	}
}

func (s ChatService) InspectForkEligibility(ctx context.Context, traceId, sourceNodeId string) (chat.ForkEligibility, error) {
	return chatCall(s, ctx, func() (chat.ForkEligibility, error) {
		return s.chat.InspectForkEligibility(ctx, traceId, sourceNodeId)
	})
}

func (s ChatService) ForkFromTrace(ctx context.Context, req chat.ForkFromTraceRequest) (chat.ForkFromTraceResult, error) {
	return chatCall(s, ctx, func() (chat.ForkFromTraceResult, error) {
		return s.chat.ForkFromTrace(ctx, req)
	})
}

func (s ChatService) StartArena(ctx context.Context, req chat.StartArenaRequest) (chat.StartArenaResult, error) {
	return chatCall(s, ctx, func() (chat.StartArenaResult, error) {
		owner := s.caller(ctx)
		if len(req.Attachments) > 0 && s.images != nil && (req.DraftScope == "" || req.DraftScope == "new") {
			arenaDraftScope := "arena-draft-" + rand.Text()
			s.images.BindDraft(owner, s.chat.Tasks.InferenceState().Epoch, arenaDraftScope)
			req.DraftScope = arenaDraftScope
		}
		return s.chat.StartArena(chat.WithImageUse(ctx, s.images.With(owner)), req)
	})
}

func validDraftScopeKey(scopeKey string) bool {
	return scopeKey != "" && len(scopeKey) <= maxDraftScopeKeyLen && !strings.ContainsRune(scopeKey, 0)
}

func (s ChatService) SaveDraft(ctx context.Context, scopeKey, text string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	if !validDraftScopeKey(scopeKey) || len(text) > maxDraftTextLen {
		return chat.ErrInput
	}
	if s.drafts != nil {
		s.drafts.SaveDraft(scopeKey, text)
	}
	return nil
}

func (s ChatService) LoadDraft(ctx context.Context, scopeKey string) (string, error) {
	if s.caller(ctx) == 0 {
		return "", errCaller
	}
	if !validDraftScopeKey(scopeKey) {
		return "", chat.ErrInput
	}
	if s.drafts == nil {
		return "", nil
	}
	v, ok := s.drafts.LoadDraft(scopeKey)
	if !ok {
		return "", nil
	}
	return v, nil
}

func (s ChatService) ClearDraft(ctx context.Context, scopeKey string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	if !validDraftScopeKey(scopeKey) {
		return chat.ErrInput
	}
	if s.drafts != nil {
		s.drafts.ClearDraft(scopeKey)
	}
	return nil
}

func (s ChatService) SetPinned(ctx context.Context, scope chat.Scope, pinned bool) (string, error) {
	return chatCall(s, ctx, func() (string, error) { return s.chat.SetPinned(ctx, scope, pinned) })
}

func (s ChatService) MoveToFolder(ctx context.Context, scope chat.Scope, folderId string) (string, error) {
	return chatCall(s, ctx, func() (string, error) { return s.chat.MoveToFolder(ctx, scope, folderId) })
}

func (s ChatService) SetWebSearch(ctx context.Context, scope chat.Scope, webSearch bool) (string, error) {
	return chatCall(s, ctx, func() (string, error) { return s.chat.SetWebSearch(ctx, scope, webSearch) })
}

func (s ChatService) SelectReplyVersion(ctx context.Context, scope chat.Scope, versionId string) (string, error) {
	return chatCall(s, ctx, func() (string, error) { return s.chat.SelectReplyVersion(ctx, scope, versionId) })
}

func (s ChatService) ListFolders(ctx context.Context) ([]app.ChatFolder, error) {
	return chatCall(s, ctx, func() ([]app.ChatFolder, error) { return s.chat.ListFolders(ctx) })
}

func (s ChatService) CreateFolder(ctx context.Context, name string) (app.ChatFolder, error) {
	return chatCall(s, ctx, func() (app.ChatFolder, error) { return s.chat.CreateFolder(ctx, name) })
}

func (s ChatService) RenameFolder(ctx context.Context, id, name string) (app.ChatFolder, error) {
	return chatCall(s, ctx, func() (app.ChatFolder, error) { return s.chat.RenameFolder(ctx, id, name) })
}

func (s ChatService) ReadReplyVersion(ctx context.Context, conversationId, versionId string) (app.ChatMessage, error) {
	return chatCall(s, ctx, func() (app.ChatMessage, error) { return s.chat.ReadReplyVersion(ctx, conversationId, versionId) })
}

func (s ChatService) DeleteFolder(ctx context.Context, id string) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return chatError(s.chat.Tasks.DeleteFolder(ctx, id))
}
