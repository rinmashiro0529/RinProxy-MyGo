package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/core/storage"
)

type ChatWorkspace struct {
	Tasks   *chat.Orchestrator
	store   *storage.ChatStore
	thumbMu sync.Mutex
	thumbs  []cachedThumbnail
}

func NewChatWorkspace(s *storage.ChatStore, t *chat.Orchestrator) *ChatWorkspace {
	return &ChatWorkspace{Tasks: t, store: s}
}

type ChatSummary struct {
	ID            string `json:"id"`
	Version       string `json:"version"`
	Title         string `json:"title"`
	Placeholder   bool   `json:"placeholder"`
	Server        string `json:"server"`
	Summary       string `json:"summary"`
	MessageCount  string `json:"messageCount"`
	LastState     string `json:"lastState"`
	WebSearch     bool   `json:"webSearch"`
	UpdatedAt     string `json:"updatedAt"`
	LastMessageAt string `json:"lastMessageAt"`
	Pinned        bool   `json:"pinned"`
	FolderID      string `json:"folderId"`
	ArenaGroupID  string `json:"arenaGroupId,omitempty"`
}
type ChatPerformance struct {
	DurationMs        *float64 `json:"durationMs,omitempty"`
	TTFTMs            *float64 `json:"ttftMs,omitempty"`
	EndToEndTPS       *float64 `json:"endToEndTps,omitempty"`
	GenerationTPS     *float64 `json:"generationTps,omitempty"`
	EndToEndSamples   int      `json:"endToEndSamples,omitempty"`
	GenerationSamples int      `json:"generationSamples,omitempty"`
}
type ChatAttempt struct {
	ID          string           `json:"id"`
	Model       string           `json:"model"`
	Protocol    string           `json:"protocol"`
	Requested   string           `json:"requested"`
	Applied     string           `json:"applied"`
	Omitted     bool             `json:"omitted"`
	State       string           `json:"state"`
	Failure     string           `json:"failure"`
	Status      int              `json:"status"`
	Skipped     bool             `json:"skipped"`
	Usage       chat.TokenCounts `json:"usage"`
	CreatedAt   string           `json:"createdAt"`
	CompletedAt string           `json:"completedAt"`
	Performance *ChatPerformance `json:"performance,omitempty"`
}
type ReplyVersionsInfo struct {
	Current    int      `json:"current"`
	Total      int      `json:"total"`
	IDs        []string `json:"ids"`
	Selectable bool     `json:"selectable"`
}
type ChatToolStep struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Target      string `json:"hostOrQuerySummary"`
	Provider    string `json:"provider"`
	Status      string `json:"status"`
	Reason      string `json:"reason"`
	SourceCount int    `json:"sourceCount"`
	Chars       int    `json:"chars"`
	ElapsedMs   int64  `json:"elapsedMs"`
	CostMicros  *int64 `json:"costMicros"`
}
type ChatMessage struct {
	ID              string             `json:"id"`
	Seq             string             `json:"seq"`
	Role            string             `json:"role"`
	State           string             `json:"state"`
	Text            string             `json:"text"`
	ExpandedPrompt  string             `json:"expandedPrompt"`
	Reasoning       string             `json:"reasoning"`
	Failure         string             `json:"failure"`
	Resolution      string             `json:"resolution"`
	ReplyTo         string             `json:"replyTo"`
	SearchStatus    string             `json:"searchStatus"`
	SearchQuery     string             `json:"searchQuery"`
	Sources         []storage.Source   `json:"sources"`
	Omissions       chat.Omissions     `json:"omissions"`
	ImageCount      int                `json:"imageCount"`
	Attempts        []ChatAttempt      `json:"attempts"`
	Usage           chat.TokenCounts   `json:"usage"`
	ModelID         string             `json:"modelId"`
	CreatedAt       string             `json:"createdAt"`
	UpdatedAt       string             `json:"updatedAt"`
	VersionIndex    int                `json:"versionIndex"`
	Server          string             `json:"server,omitempty"`
	Versions        *ReplyVersionsInfo `json:"versions,omitempty"`
	SearchNote      string             `json:"searchNote,omitempty"`
	LastInputTokens string             `json:"lastInputTokens,omitempty"`
	ToolSteps       []ChatToolStep     `json:"toolSteps,omitempty"`
	Performance     *ChatPerformance   `json:"performance,omitempty"`
}
type ChatConversation struct {
	SystemPrompt string        `json:"systemPrompt"`
	Summary      ChatSummary   `json:"summary"`
	Messages     []ChatMessage `json:"messages"`
}

func chatInt(n int64) string { return strconv.FormatInt(n, 10) }
func summary(c storage.Conversation) ChatSummary {
	return ChatSummary{c.ID, chatInt(c.Version), c.Title, c.IsPlaceholderTitle, c.ServerIdentifier, c.SummaryText, chatInt(c.MessageCount), c.LastMessageState, c.WebSearchEnabled, chatInt(c.UpdatedAt), chatInt(c.LastMessageAt), c.PinnedAt != 0, c.FolderID, ""}
}
func (w *ChatWorkspace) summaryWithArena(ctx context.Context, c storage.Conversation) ChatSummary {
	s := summary(c)
	if w.Tasks != nil {
		s.ArenaGroupID = w.Tasks.ArenaGroupID(ctx, c.ID)
	}
	return s
}
func (w *ChatWorkspace) Create(ctx context.Context, webSearch bool, rules string) (ChatSummary, error) {
	at := time.Now().UnixMilli()
	c := storage.Conversation{ID: rand.Text(), Title: "新对话", IsPlaceholderTitle: true, WebSearchEnabled: webSearch, SystemPrompt: rules, CreatedAt: at, UpdatedAt: at}
	n, e := w.store.Create(ctx, c)
	if e != nil {
		return ChatSummary{}, e
	}
	c.Version = n
	w.Tasks.Notify()
	return w.summaryWithArena(ctx, c), nil
}
func (w *ChatWorkspace) List(ctx context.Context) ([]ChatSummary, error) {
	rows, e := w.store.List(ctx)
	out := make([]ChatSummary, 0, len(rows))
	for _, c := range rows {
		out = append(out, w.summaryWithArena(ctx, c))
	}
	return out, e
}
func (w *ChatWorkspace) Read(ctx context.Context, id string) (ChatConversation, error) {
	c, rows, versions, e := w.store.ReadWithVersions(ctx, id)
	if e != nil {
		return ChatConversation{}, e
	}
	out := ChatConversation{SystemPrompt: c.SystemPrompt, Summary: w.summaryWithArena(ctx, c), Messages: make([]ChatMessage, 0, len(rows))}
	for i, m := range rows {
		dto := chatMessage(m)
		if m.Role == "assistant" {
			archive := versions[m.ReplyToMessageID]
			ids := make([]string, 0, len(archive)+1)
			for _, r := range archive {
				if r.Index < m.VersionIndex {
					ids = append(ids, r.ID)
				}
			}
			ids = append(ids, m.ID)
			for _, r := range archive {
				if r.Index > m.VersionIndex {
					ids = append(ids, r.ID)
				}
			}
			dto.Versions = &ReplyVersionsInfo{Current: m.VersionIndex, Total: len(ids), IDs: ids, Selectable: len(ids) > 1 && i == len(rows)-1 && m.State != "streaming"}
			if i == len(rows)-1 {
				dto.Server = c.ServerIdentifier
			}
		}
		out.Messages = append(out.Messages, dto)
	}
	return out, nil
}

type chatSpeed struct {
	tokens, ns big.Int
	samples    int
}

func (s *chatSpeed) add(tokens uint64, ns int64) {
	var n, d big.Int
	s.tokens.Add(&s.tokens, n.SetUint64(tokens))
	s.ns.Add(&s.ns, d.SetInt64(ns))
	s.samples++
}
func ratFloat(num, den *big.Int) *float64 {
	if den.Sign() == 0 {
		return nil
	}
	v, _ := new(big.Rat).SetFrac(num, den).Float64()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}
func (s *chatSpeed) tps() *float64 {
	if s.samples == 0 || s.tokens.Sign() <= 0 || s.ns.Sign() <= 0 {
		return nil
	}
	num := new(big.Int).Mul(&s.tokens, big.NewInt(1_000_000_000))
	v := ratFloat(num, &s.ns)
	if v == nil || *v <= 0 {
		return nil
	}
	return v
}
func performanceMs(ns int64) *float64 {
	if ns < 0 {
		return nil
	}
	v := float64(ns) / 1e6
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}
func endToEndSample(t storage.Attempt) bool {
	return t.State == "completed" && t.Usage.Output > 0 && t.DurationNS.Valid && t.DurationNS.Int64 > 0
}
func generationSample(t storage.Attempt) bool {
	return endToEndSample(t) && t.TTFTNS.Valid && t.TTFTNS.Int64 > 0 && t.TTFTNS.Int64 < t.DurationNS.Int64
}
func validTTFT(t storage.Attempt) bool {
	return t.TTFTNS.Valid && t.TTFTNS.Int64 >= 0 && (!t.DurationNS.Valid || t.TTFTNS.Int64 <= t.DurationNS.Int64)
}
func performanceSpeeds(attempts ...storage.Attempt) (end, generation chatSpeed) {
	for _, t := range attempts {
		if !endToEndSample(t) {
			continue
		}
		end.add(t.Usage.Output, t.DurationNS.Int64)
		if generationSample(t) {
			generation.add(t.Usage.Output, t.DurationNS.Int64-t.TTFTNS.Int64)
		}
	}
	return
}
func emptyPerformance(p *ChatPerformance) bool {
	return p.DurationMs == nil && p.TTFTMs == nil && p.EndToEndTPS == nil && p.GenerationTPS == nil
}
func attemptPerformance(t storage.Attempt) *ChatPerformance {
	end, generation := performanceSpeeds(t)
	p := &ChatPerformance{EndToEndTPS: end.tps(), GenerationTPS: generation.tps(), EndToEndSamples: end.samples, GenerationSamples: generation.samples}
	if t.DurationNS.Valid && t.DurationNS.Int64 >= 0 {
		p.DurationMs = performanceMs(t.DurationNS.Int64)
	}
	if validTTFT(t) {
		p.TTFTMs = performanceMs(t.TTFTNS.Int64)
	}
	if emptyPerformance(p) {
		return nil
	}
	return p
}
func messagePerformance(attempts []storage.Attempt) *ChatPerformance {
	end, generation := performanceSpeeds(attempts...)
	p := &ChatPerformance{EndToEndTPS: end.tps(), GenerationTPS: generation.tps(), EndToEndSamples: end.samples, GenerationSamples: generation.samples}
	if end.samples > 0 {
		p.DurationMs = ratFloat(&end.ns, big.NewInt(1_000_000))
	}
	for _, t := range attempts {
		if t.State != "completed" {
			continue
		}
		if validTTFT(t) {
			p.TTFTMs = performanceMs(t.TTFTNS.Int64)
		}
		break
	}
	if emptyPerformance(p) {
		return nil
	}
	return p
}
func chatMessage(m storage.Message) ChatMessage {
	a := make([]ChatAttempt, 0, len(m.Attempts))
	for _, t := range m.Attempts {
		a = append(a, ChatAttempt{
			ID:          t.ID,
			Model:       t.ModelID,
			Protocol:    t.Protocol,
			Requested:   t.RequestedEffort,
			Applied:     t.AppliedEffort,
			Omitted:     t.OmittedEffort,
			State:       t.State,
			Failure:     t.FailureKind,
			Status:      t.FailureStatus,
			Skipped:     t.SkippedEvent,
			Usage:       chat.Counts(nil, t.Usage),
			CreatedAt:   chatInt(t.CreatedAt),
			CompletedAt: chatInt(t.CompletedAt),
			Performance: attemptPerformance(t),
		})
	}
	src := m.SearchSources
	if src == nil {
		src = []storage.Source{}
	}
	var steps []ChatToolStep
	for _, step := range m.ToolSteps {
		var cost *int64
		if step.CostMicros != nil {
			value := *step.CostMicros
			cost = &value
		}
		steps = append(steps, ChatToolStep{ID: step.ID, Kind: step.Kind, Target: step.Target, Provider: step.Provider, Status: chat.ToolStepStatus(step), Reason: step.Reason, SourceCount: step.SourceCount, Chars: step.Chars, ElapsedMs: step.ElapsedMs, CostMicros: cost})
	}
	return ChatMessage{
		ID:              m.ID,
		Seq:             chatInt(m.Seq),
		Role:            m.Role,
		State:           m.State,
		Text:            m.DisplayText,
		ExpandedPrompt:  m.ExpandedPrompt,
		Reasoning:       m.Reasoning,
		Failure:         m.FailureKind,
		Resolution:      m.Resolution,
		ReplyTo:         m.ReplyToMessageID,
		SearchStatus:    m.SearchStatus,
		SearchQuery:     m.SearchQuery,
		Sources:         src,
		Omissions:       chat.Omissions{Turns: m.OmittedTurns, Messages: m.OmittedMessages, Characters: m.OmittedCharacters, Images: m.OmittedImages},
		ImageCount:      len(m.Attachments),
		Attempts:        a,
		Usage:           chat.Counts(m.Attempts, storage.Usage{}),
		ModelID:         m.ModelID,
		CreatedAt:       chatInt(m.CreatedAt),
		UpdatedAt:       chatInt(m.UpdatedAt),
		VersionIndex:    m.VersionIndex,
		Server:          "",
		Versions:        nil,
		SearchNote:      chat.SearchNote(m.SearchStatus, m.ToolSteps),
		LastInputTokens: m.LastInputTokens,
		ToolSteps:       steps,
		Performance:     messagePerformance(m.Attempts),
	}
}
func chatVersion(s string) (int64, error) {
	n, e := strconv.ParseInt(s, 10, 64)
	if e != nil || n <= 0 || chatInt(n) != s {
		return 0, chat.ErrInput
	}
	return n, nil
}
func (w *ChatWorkspace) Delete(ctx context.Context, s chat.Scope) error {
	n, e := chatVersion(s.Version)
	if e != nil {
		return e
	}
	return w.Tasks.Delete(ctx, s.ConversationID, n)
}
func (w *ChatWorkspace) Rename(ctx context.Context, s chat.Scope, title string) (string, error) {
	n, e := chatVersion(s.Version)
	if e != nil || strings.TrimSpace(title) == "" {
		return "", chat.ErrInput
	}
	v, e := w.Tasks.Rename(ctx, s.ConversationID, n, title)
	return chatInt(v), e
}
func (w *ChatWorkspace) UpdateSettings(ctx context.Context, s chat.Scope, systemPrompt string, webSearch bool) (string, error) {
	n, e := chatVersion(s.Version)
	if e != nil {
		return "", e
	}
	v, e := w.Tasks.UpdateSettings(ctx, s.ConversationID, n, systemPrompt, webSearch)
	return chatInt(v), e
}
func (w *ChatWorkspace) Search(ctx context.Context, text string) ([]string, error) {
	ids, e := w.store.SearchConversations(ctx, text)
	if ids == nil {
		ids = []string{}
	}
	return ids, e
}

type cachedThumbnail struct{ sha, url string }

func (w *ChatWorkspace) MessageThumbnails(ctx context.Context, id, message string) ([]string, error) {
	_, msgs, e := w.store.Read(ctx, id)
	if e != nil {
		return nil, e
	}
	idx := slices.IndexFunc(msgs, func(m storage.Message) bool { return m.ID == message })
	if idx < 0 {
		return nil, storage.ErrNotFound
	}
	out := []string{}
	w.thumbMu.Lock()
	defer w.thumbMu.Unlock()
	for _, a := range msgs[idx].Attachments {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		n := slices.IndexFunc(w.thumbs, func(c cachedThumbnail) bool { return c.sha == a.SHA256 })
		var item cachedThumbnail
		if n >= 0 {
			item = w.thumbs[n]
			w.thumbs = slices.Delete(w.thumbs, n, n+1)
		} else {
			if a.SizeBytes > chat.MaxImageBytes {
				return nil, chat.ErrInput
			}
			data, e := w.store.ReadAttachment(ctx, a.SHA256)
			if e != nil {
				return nil, e
			}
			img, e := chat.SanitizeImage(ctx, bytes.NewReader(data))
			if e != nil {
				return nil, chat.ErrInput
			}
			item = cachedThumbnail{a.SHA256, img.Thumbnail}
			if len(w.thumbs) == 64 {
				w.thumbs = slices.Delete(w.thumbs, 0, 1)
			}
		}
		w.thumbs = append(w.thumbs, item)
		out = append(out, item.url)
	}
	return out, nil
}
func (w *ChatWorkspace) ExportMarkdown(ctx context.Context, id string) ([]byte, error) {
	c, msgs, e := w.store.Read(ctx, id)
	if e != nil {
		return nil, e
	}
	return renderMarkdown(c, msgs), nil
}
func renderMarkdown(c storage.Conversation, msgs []storage.Message) []byte {
	var b bytes.Buffer
	stamp := func(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano) }
	fmt.Fprintf(&b, "# %s\n\n创建：%s\n", c.Title, stamp(c.CreatedAt))
	for _, m := range msgs {
		fmt.Fprintf(&b, "\n## %s · %s\n\n%s\n", m.Role, stamp(m.CreatedAt), m.DisplayText)
		if len(m.Attachments) > 0 {
			fmt.Fprintf(&b, "\n[图片 ×%d]\n", len(m.Attachments))
		}
		if m.Reasoning != "" {
			fmt.Fprintf(&b, "\n> 推理\n>\n> %s\n", strings.ReplaceAll(m.Reasoning, "\n", "\n> "))
		}
		if len(m.SearchSources) > 0 {
			b.WriteString("\n来源：\n")
			for _, src := range m.SearchSources {
				fmt.Fprintf(&b, "- %s：%s\n", src.Title, src.URL)
			}
		}
	}
	return b.Bytes()
}

type ChatMemory struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	Pinned    bool   `json:"pinned"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"createdAt"`
}
type ChatSkill struct {
	ID       string `json:"id"`
	Command  string `json:"command"`
	Name     string `json:"name"`
	Template string `json:"template"`
	Enabled  bool   `json:"enabled"`
}
type ChatLibrary struct {
	GlobalRules    string       `json:"globalRules"`
	MemoryEnabled  bool         `json:"memoryEnabled"`
	SearchProvider string       `json:"searchProvider"`
	Memories       []ChatMemory `json:"memories"`
	Skills         []ChatSkill  `json:"skills"`
}

func (w *ChatWorkspace) Library(ctx context.Context) (ChatLibrary, error) {
	l, e := w.store.ReadLibrary(ctx)
	if e != nil {
		return ChatLibrary{}, e
	}
	out := ChatLibrary{Memories: []ChatMemory{}, Skills: []ChatSkill{}}
	if l.Settings != nil {
		out.GlobalRules = l.Settings.GlobalRules
		out.MemoryEnabled = l.Settings.MemoryEnabled
		out.SearchProvider = l.Settings.SearchProvider
	} else if len(l.Skills) == 0 {
		for _, s := range chat.DefaultSkills() {
			out.Skills = append(out.Skills, ChatSkill{s.Command, s.Command, s.Title, s.Prompt, true})
		}
	}
	for _, m := range l.Memories {
		out.Memories = append(out.Memories, ChatMemory{m.ID, m.Content, m.Pinned, m.Enabled, chatInt(m.CreatedAt)})
	}
	for _, s := range l.Skills {
		out.Skills = append(out.Skills, ChatSkill{s.ID, s.Command, s.Name, s.Template, s.Enabled})
	}
	return out, nil
}
func (w *ChatWorkspace) SaveLibrary(ctx context.Context, in ChatLibrary) error {
	l := storage.Library{Settings: &storage.Settings{GlobalRules: in.GlobalRules, MemoryEnabled: in.MemoryEnabled, SearchProvider: in.SearchProvider}}
	now := time.Now().UnixMilli()
	for _, m := range in.Memories {
		at := now
		if m.CreatedAt != "" {
			n, e := strconv.ParseInt(m.CreatedAt, 10, 64)
			if e != nil {
				return chat.ErrInput
			}
			at = n
		}
		if m.ID == "" {
			m.ID = rand.Text()
		}
		l.Memories = append(l.Memories, storage.Memory{ID: m.ID, Content: m.Content, Enabled: m.Enabled, Pinned: m.Pinned, CreatedAt: at, UpdatedAt: now})
	}
	for _, s := range in.Skills {
		if s.ID == "" {
			s.ID = rand.Text()
		}
		l.Skills = append(l.Skills, storage.Skill{ID: s.ID, Command: s.Command, Name: s.Name, Template: s.Template, Enabled: s.Enabled, CreatedAt: now, UpdatedAt: now})
	}
	e := w.store.SaveLibrary(ctx, l)
	if e == nil {
		w.Tasks.Notify()
	}
	return e
}

func (w *ChatWorkspace) ReadReplyVersion(ctx context.Context, id, versionID string) (ChatMessage, error) {
	r, err := w.store.ReadReplyVersion(ctx, id, versionID)
	if err != nil {
		return ChatMessage{}, err
	}
	m := chatMessage(r.Message)
	m.Server = r.ServerIdentifier
	return m, nil
}

type ChatFolder struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SortOrder string `json:"sortOrder"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func chatFolder(f storage.Folder) ChatFolder {
	return ChatFolder{f.ID, f.Name, chatInt(f.SortOrder), chatInt(f.CreatedAt), chatInt(f.UpdatedAt)}
}
func (w *ChatWorkspace) ListFolders(ctx context.Context) ([]ChatFolder, error) {
	rows, e := w.store.ListFolders(ctx)
	out := make([]ChatFolder, 0, len(rows))
	for _, f := range rows {
		out = append(out, chatFolder(f))
	}
	return out, e
}
func (w *ChatWorkspace) CreateFolder(ctx context.Context, name string) (ChatFolder, error) {
	f, e := w.store.CreateFolder(ctx, name)
	if e != nil {
		return ChatFolder{}, e
	}
	w.Tasks.Notify()
	return chatFolder(f), nil
}
func (w *ChatWorkspace) RenameFolder(ctx context.Context, id, name string) (ChatFolder, error) {
	f, e := w.store.RenameFolder(ctx, id, name)
	if e != nil {
		return ChatFolder{}, e
	}
	w.Tasks.Notify()
	return chatFolder(f), nil
}
func scopedChange[T any](ctx context.Context, s chat.Scope, value T, change func(context.Context, string, int64, T) (int64, error)) (string, error) {
	v, e := chatVersion(s.Version)
	if e != nil {
		return "", e
	}
	n, e := change(ctx, s.ConversationID, v, value)
	if e != nil {
		return "", e
	}
	return chatInt(n), nil
}
func (w *ChatWorkspace) SetPinned(ctx context.Context, s chat.Scope, pinned bool) (string, error) {
	return scopedChange(ctx, s, pinned, w.Tasks.SetPinned)
}
func (w *ChatWorkspace) MoveToFolder(ctx context.Context, s chat.Scope, folderId string) (string, error) {
	return scopedChange(ctx, s, folderId, w.Tasks.MoveToFolder)
}
func (w *ChatWorkspace) SetWebSearch(ctx context.Context, s chat.Scope, webSearch bool) (string, error) {
	return scopedChange(ctx, s, webSearch, w.Tasks.SetWebSearch)
}
func (w *ChatWorkspace) SelectReplyVersion(ctx context.Context, s chat.Scope, versionId string) (string, error) {
	return scopedChange(ctx, s, versionId, w.Tasks.SelectReplyVersion)
}

func (w *ChatWorkspace) GetLiveSnapshot(ctx context.Context, streamKey string) (chat.LiveStreamSnapshot, error) {
	if w == nil || w.Tasks == nil {
		return chat.LiveStreamSnapshot{}, chat.ErrInput
	}
	return w.Tasks.GetLiveSnapshot(ctx, streamKey)
}

func (w *ChatWorkspace) InspectForkEligibility(ctx context.Context, traceID, sourceNodeID string) (chat.ForkEligibility, error) {
	if w == nil || w.Tasks == nil {
		return chat.ForkEligibility{}, chat.ErrForkUnavailable
	}
	return w.Tasks.InspectForkEligibility(ctx, traceID, sourceNodeID)
}

func (w *ChatWorkspace) ForkFromTrace(ctx context.Context, req chat.ForkFromTraceRequest) (chat.ForkFromTraceResult, error) {
	if w == nil || w.Tasks == nil {
		return chat.ForkFromTraceResult{}, chat.ErrForkUnavailable
	}
	return w.Tasks.ForkFromTrace(ctx, req)
}

func (w *ChatWorkspace) StartArena(ctx context.Context, req chat.StartArenaRequest) (chat.StartArenaResult, error) {
	if w == nil || w.Tasks == nil {
		return chat.StartArenaResult{}, chat.ErrInput
	}
	return w.Tasks.StartArena(ctx, req)
}
