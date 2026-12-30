package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
)

type generation struct {
	ctx                              context.Context
	cancel                           context.CancelCauseFunc
	id, epoch                        string
	nodeID, topologyEpoch, streamKey string
	arenaGroupID                     string
	credRev                          uint64
	independentBinding, ownedBinding bool
	version                          int64
	b                                *Binding
	change                           *ServerChange
	req                              Request
	c                                storage.Conversation
	reply                            storage.Message
	input                            ExpandedInput
	settings                         PromptSettings
	provider                         SearchProvider
	steps                            []LiveToolStep
	autoTitle, continuing            bool
	base, oldReasoning               string
	boundary                         replayBoundary
	snapshot                         Snapshot
	streamBuf                        *activeStreamBuffer
	coalescer                        *deltaCoalescer
	attemptID                        string
	started                          int64
}
type TokenCounts struct {
	Input      string `json:"input"`
	Output     string `json:"output"`
	Reasoning  string `json:"reasoning"`
	Total      string `json:"total"`
	CacheRead  string `json:"cacheRead"`
	CacheWrite string `json:"cacheWrite"`
}

func Counts(history []storage.Attempt, latest storage.Usage) TokenCounts {
	var sums [6]big.Int
	add := func(u storage.Usage) {
		for i, n := range [...]uint64{u.Input, u.Output, u.Reasoning, u.Total, u.CacheRead, u.CacheWrite} {
			var v big.Int
			sums[i].Add(&sums[i], v.SetUint64(n))
		}
	}
	for _, a := range history {
		add(a.Usage)
	}
	add(latest)
	return TokenCounts{sums[0].String(), sums[1].String(), sums[2].String(), sums[3].String(), sums[4].String(), sums[5].String()}
}
func (g *generation) live() Live {
	if g.streamBuf != nil {
		lv := g.streamBuf.LiveProjection()
		lv.Version = strconv.FormatInt(g.version, 10)
		lv.Steps = append([]LiveToolStep{}, g.steps...)
		return lv
	}
	return Live{ConversationID: g.c.ID, MessageID: g.reply.ID, OperationID: g.id, Epoch: g.epoch, Version: strconv.FormatInt(g.version, 10),
		Text: g.base + g.snapshot.Text, Reasoning: g.oldReasoning + g.snapshot.Reasoning, Usage: Counts(g.reply.Attempts, storage.Usage(g.snapshot.Usage)),
		Steps: append([]LiveToolStep{}, g.steps...), LastInputTokens: g.lastInput()}
}

func (g *generation) lastInput() string {
	if g.streamBuf != nil {
		_, _, u := g.streamBuf.CurrentProgressValues()
		if u.Input != 0 {
			return strconv.FormatUint(u.Input, 10)
		}
		return g.reply.LastInputTokens
	}
	if n := g.snapshot.Usage.Input; n != 0 {
		return strconv.FormatUint(n, 10)
	}
	return g.reply.LastInputTokens
}
func (o *Orchestrator) Start(ctx context.Context, mode string, cmd Command) (Decision, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.start(ctx, draft{cmd: cmd, mode: mode, b: o.b}, false)
}
func (o *Orchestrator) Confirm(ctx context.Context, id, token string) (Decision, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	d, ok := o.pending[id]
	if !ok || d.token != token || d.b != o.b || !o.current() {
		return Decision{}, ErrConfirmation
	}
	delete(o.pending, id)
	return o.start(ctx, d, true)
}
func (o *Orchestrator) start(ctx context.Context, d draft, confirmed bool) (Decision, error) {
	id := d.cmd.Scope.ConversationID
	if o.active[id] != nil {
		return Decision{}, ErrBusy
	}
	if !o.current() || o.b == nil {
		return Decision{}, ErrKey
	}
	if o.selected.ID == "" {
		return Decision{}, ErrModel
	}
	c, msgs, err := o.store.Read(ctx, id)
	if err != nil {
		return Decision{}, err
	}
	if strconv.FormatInt(c.Version, 10) != d.cmd.Scope.Version {
		return Decision{}, storage.ErrConflict
	}
	full := Request{ConversationID: id, PreviousServer: c.ServerIdentifier, Model: o.selected, Effort: o.effort}
	for _, m := range msgs {
		text := m.DisplayText
		if m.Role == "user" && m.ExpandedPrompt != "" {
			text = m.ExpandedPrompt
		}
		full.History = append(full.History, Turn{m.Role, text, make([]Image, len(m.Attachments))})
	}
	proof := o.b.RequiredChange(full)
	at := slices.IndexFunc(msgs, func(m storage.Message) bool { return m.ID == d.cmd.MessageID })
	cut, q := len(msgs), -1
	text := d.cmd.Text
	ids := d.cmd.Attachments
	use, _ := ctx.Value(imageUseKey{}).(ImageUse)
	if len(ids) > 0 {
		if use == nil || len(ids) > MaxImages || (d.mode != "edit" && d.mode != "send") {
			return Decision{}, ErrInput
		}
		if err := use(id, o.credentials.Epoch, ids, nil); err != nil {
			return Decision{}, err
		}
	}
	switch d.mode {
	case "send":
		if d.cmd.MessageID != "" || strings.TrimSpace(text) == "" && len(ids) == 0 {
			return Decision{}, ErrInput
		}
	case "edit":
		if at < 0 || msgs[at].Role != "user" || strings.TrimSpace(text) == "" && len(msgs[at].Attachments) == 0 && len(ids) == 0 {
			return Decision{}, ErrInput
		}
		cut, q = at, at
	case "continue", "regenerate":
		if at < 1 || msgs[at].Role != "assistant" {
			return Decision{}, ErrInput
		}
		if d.mode == "continue" && (at != len(msgs)-1 || !continuable(msgs[at])) {
			return Decision{}, ErrInput
		}
		cut = at
		q = at - 1
		for q >= 0 && msgs[q].Role != "user" {
			q--
		}
		if q < 0 || msgs[at].ReplyToMessageID != "" && msgs[at].ReplyToMessageID != msgs[q].ID {
			return Decision{}, ErrInput
		}
		text = msgs[q].DisplayText
	default:
		return Decision{}, ErrInput
	}
	truncate := 0
	if d.mode == "edit" || d.mode == "regenerate" {
		truncate = len(msgs) - cut
	}
	result := Decision{Epoch: o.credentials.Epoch, Truncate: truncate}
	if confirmed {
		if (proof == nil) != (d.change == nil) || proof != nil && *proof != *d.change {
			return Decision{}, ErrConfirmation
		}
	} else if proof != nil || truncate > 0 {
		d.change = proof
		d.token = rand.Text()
		o.pending[id] = d
		result.ConfirmationID = d.token
		if proof != nil {
			result.PreviousServer = proof.PreviousServer
			result.CurrentServer = proof.CurrentServer
			result.Messages = proof.Messages
			result.Images = proof.Images
		}
		return result, nil
	}
	l, err := o.store.ReadLibrary(ctx)
	if err != nil {
		return Decision{}, err
	}
	skills, settings, provider, err := promptLibrary(l, c.SystemPrompt)
	if err != nil {
		return Decision{}, err
	}
	input := skills.Expand(text)
	if q >= 0 && d.mode != "edit" && msgs[q].ExpandedPrompt != "" {
		input.Prompt = msgs[q].ExpandedPrompt
	}
	end := cut
	if q >= 0 {
		end = q
	}
	// Resolve attachments from the authoritative transcript, never a renderer path.
	// Only the retained suffix and current question need bytes.
	question := Turn{Role: "user", Text: input.Prompt}
	if q >= 0 && len(ids) == 0 {
		question.Images = full.History[q].Images
	}
	history := full.History[:end]
	partial := ""
	continuing := d.mode == "continue"
	if continuing {
		partial = msgs[at].DisplayText
	}
	pinned := continuing && strings.TrimSpace(partial) != ""
	var omitted Omissions
	excerpt := ""
	if pinned {
		history, excerpt, omitted = pinnedHistory(history, question, partial)
		input.Prompt = continuePrompt
	} else {
		history, omitted = boundedHistory(history)
	}
	// A retained history is always a suffix of earlier, followed by the pinned
	// pair if continuing. Populate image bytes only after consent and trimming.
	older := len(history)
	if pinned {
		older -= 2
	}
	fill := func(images []Image, m storage.Message) error {
		for i := range images {
			a := m.Attachments[i]
			data, e := o.store.ReadAttachment(ctx, a.SHA256)
			if e != nil {
				return e
			}
			images[i] = Image{a.MIMEType, data}
		}
		return nil
	}
	for i := 0; i < older; i++ {
		if history[i].Role == "assistant" && len(history[i].Images) != 0 {
			return Decision{}, ErrInput
		}
		if err := fill(history[i].Images, msgs[end-older+i]); err != nil {
			return Decision{}, err
		}
	}
	if q >= 0 {
		if err := fill(question.Images, msgs[q]); err != nil {
			return Decision{}, err
		}
	}
	full.History = history
	if !pinned {
		full.Images = question.Images
	}
	if d.mode == "send" && len(msgs) > 0 {
		if anchor, ok := o.respAnchors[id]; ok &&
			anchor.server == o.credentials.Server.Identifier() &&
			anchor.revision == o.revision &&
			anchor.leafMessageID == msgs[len(msgs)-1].ID {
			full.PreviousResponseID = anchor.responseID
		} else {
			delete(o.respAnchors, id)
		}
	} else {
		delete(o.respAnchors, id)
	}
	userID := rand.Text()
	if q >= 0 {
		userID = msgs[q].ID
	}
	reply := storage.Message{ID: rand.Text(), Role: "assistant", ModelID: o.selected.ID, ReplyToMessageID: userID}
	if continuing {
		reply = msgs[at]
		reply.ModelID = o.selected.ID
	}
	reply.State = "streaming"
	reply.FailureKind = ""
	reply.Resolution = ""
	reply.OmittedTurns = omitted.Turns
	reply.OmittedMessages = omitted.Messages
	reply.OmittedCharacters = omitted.Characters
	reply.OmittedImages = omitted.Images
	entries := []storage.Entry{}
	if d.mode == "edit" || d.mode == "send" {
		user := storage.Message{ID: userID, Role: "user", ExpandedPrompt: input.Prompt, Progress: storage.Progress{State: "completed", DisplayText: text}}
		entry := storage.Entry{Message: user}
		if q >= 0 && len(ids) == 0 {
			for _, a := range msgs[q].Attachments {
				entry.Files = append(entry.Files, storage.Blob{SHA256: a.SHA256, MIMEType: a.MIMEType})
			}
		}
		entries = append(entries, entry)
	}
	reply.Seq = int64(cut + len(entries))
	if c.WebSearchEnabled && !continuing {
		reply.SearchQuery = input.SearchQuery
	}
	opID := rand.Text()
	streamKey := FormatChatStreamKey(id, opID)
	nodeID := o.currentNodeIDLocked()
	topEpoch := o.currentTopologyEpochLocked()
	arenaGroup := o.arenaGroups[id]
	bnd := boundary(partial, excerpt)
	g := &generation{
		id:            opID,
		epoch:         result.Epoch,
		nodeID:        nodeID,
		topologyEpoch: topEpoch,
		credRev:       o.revision,
		streamKey:     streamKey,
		arenaGroupID:  arenaGroup,
		c:             c,
		b:             o.b,
		change:        proof,
		req:           full,
		input:         input,
		settings:      settings,
		provider:      provider,
		reply:         reply,
		continuing:    continuing,
		base:          partial,
		oldReasoning:  reply.Reasoning,
		boundary:      bnd,
		attemptID:     rand.Text(),
		started:       time.Now().UnixMilli(),
	}
	for _, step := range reply.ToolSteps {
		g.steps = append(g.steps, liveStep(step))
	}
	g.streamBuf = newActiveStreamBuffer(activeStreamMeta{
		TopologyEpoch:      topEpoch,
		NodeID:             nodeID,
		StreamKey:          streamKey,
		NodeEpoch:          result.Epoch,
		CredentialRevision: strconv.FormatUint(o.revision, 10),
		ConversationID:     id,
		MessageID:          reply.ID,
		OperationID:        opID,
		ArenaGroupID:       arenaGroup,
		InitialVersion:     c.Version,
		BaseText:           partial,
		BaseReasoning:      reply.Reasoning,
		PriorAttempts:      slices.Clone(reply.Attempts),
		PriorLastInput:     reply.LastInputTokens,
		InitialSteps:       slices.Clone(g.steps),
		Continuing:         continuing,
		Boundary:           bnd,
	})
	reply.Progress = g.progress("streaming", nil)
	entries = append(entries, storage.Entry{Message: reply})
	g.autoTitle = c.IsPlaceholderTitle && !slices.ContainsFunc(msgs, func(m storage.Message) bool { return m.Role == "assistant" && m.State == "completed" })
	if !o.current() {
		return Decision{}, ErrConnectionChanged
	}
	server := o.credentials.Server.Identifier()
	commit := func(images [][]byte) error {
		for _, jpeg := range images {
			entries[0].Files = append(entries[0].Files, storage.Blob{MIMEType: "image/jpeg", Data: bytes.NewReader(jpeg)})
			g.req.Images = append(g.req.Images, Image{"image/jpeg", jpeg})
		}
		if cut == len(msgs) {
			g.version, err = o.store.AppendWithServer(ctx, id, c.Version, server, entries...)
		} else if d.mode == "regenerate" {
			g.version, err = o.store.ArchiveTailReply(ctx, id, c.Version, int64(cut), server, entries[0])
		} else {
			g.version, err = o.store.ReplaceTailWithServer(ctx, id, c.Version, int64(cut), server, entries...)
		}
		return err
	}
	if len(ids) > 0 {
		err = use(id, result.Epoch, ids, commit)
	} else {
		err = commit(nil)
	}
	var cleanup *storage.CleanupError
	if err != nil && !errors.As(err, &cleanup) {
		return Decision{}, err
	}
	delete(o.pending, id)
	if j := o.titles[id]; j != nil {
		j.cancel()
	}
	g.streamBuf.SetVersion(g.version)
	g.ctx, g.cancel = context.WithCancelCause(context.Background())
	onDeltaFlush := func() {
		if o.deltaHub == nil || !o.deltaHub.HasSubscribers(streamKey) {
			o.Notify()
		}
	}
	g.coalescer = newDeltaCoalescer(g.streamBuf, o.deltaHub, o.deltaTicker, DefaultDeltaInterval, onDeltaFlush)
	o.active[id] = g
	o.activeByStream[streamKey] = g
	o.signal()
	o.wg.Add(1)
	go func() { defer o.wg.Done(); o.run(g) }()
	result.OperationID = g.id
	return result, nil
}

func promptLibrary(l storage.Library, rules string) (Skills, PromptSettings, SearchProvider, error) {
	settings := PromptSettings{ConversationRules: rules}
	var list []Skill
	var provider SearchProvider
	if l.Settings != nil {
		settings.GlobalRules = l.Settings.GlobalRules
		settings.MemoryEnabled = l.Settings.MemoryEnabled
		provider = SearchProvider(l.Settings.SearchProvider)
	}
	if l.Settings == nil && len(l.Skills) == 0 {
		list = DefaultSkills()
	}
	for _, s := range l.Skills {
		if s.Enabled {
			list = append(list, Skill{s.Command, s.Name, s.Template})
		}
	}
	for _, m := range l.Memories {
		if m.Enabled {
			settings.Memories = append(settings.Memories, Memory{m.Content, m.Pinned, time.UnixMilli(m.CreatedAt)})
		}
	}
	s, err := NewSkills(list)
	return s, settings, provider, err
}

func searchQuerySummary(query string) string {
	const maxRunes = 80
	normalized := strings.Join(strings.Fields(query), " ")
	runes := []rune(normalized)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes])
	}
	return normalized
}

func routeSearchSteps(query string, result websearch.RouteSearchResult) []storage.ToolStep {
	if len(result.Attempts) == 0 {
		return nil
	}
	target := searchQuerySummary(query)
	steps := make([]storage.ToolStep, 0, len(result.Attempts))
	for i, attempt := range result.Attempts {
		step := storage.ToolStep{
			ID:        "search-" + strconv.Itoa(i),
			Kind:      "search",
			Target:    target,
			Provider:  attempt.Provider,
			Reason:    string(attempt.Reason),
			ElapsedMs: attempt.Elapsed.Milliseconds(),
		}
		if i == len(result.Attempts)-1 && result.Outcome.Reason == websearch.ReasonCompleted && attempt.Provider == result.Outcome.Provider {
			step.SourceCount = len(result.Outcome.Sources)
			if result.Outcome.CostMicros != nil {
				cost := *result.Outcome.CostMicros
				step.CostMicros = &cost
			}
		}
		steps = append(steps, step)
	}
	return steps
}

func routerSearch(g *generation, session *websearch.Session, chain []string) (SearchResult, []storage.Source, []storage.ToolStep) {
	if len(chain) == 0 {
		return SearchResult{Status: SearchNotConfigured}, nil, nil
	}
	result := session.Search(g.ctx, websearch.SearchQuery{Text: g.input.SearchQuery, Max: websearch.DefaultMaxResults}, chain)
	steps := routeSearchSteps(g.input.SearchQuery, result)
	var sources []storage.Source
	outcome := result.Outcome
	switch outcome.Reason {
	case websearch.ReasonCompleted:
		search := SearchResult{Status: SearchCompleted}
		for i, source := range outcome.Sources {
			search.Sources = append(search.Sources, SearchSource{Title: source.Title, URL: source.URL, Snippet: source.Excerpt})
			provider := source.Provider
			if provider == "" {
				provider = outcome.Provider
			}
			sources = append(sources, storage.Source{Title: source.Title, URL: source.URL, Snippet: source.Excerpt, ID: i + 1, Provider: provider, Published: source.Published})
		}
		return search, sources, steps
	case websearch.ReasonNotConfigured:
		return SearchResult{Status: SearchNotConfigured}, nil, steps
	default:
		return SearchResult{Status: SearchFailed}, nil, steps
	}
}

func searchProviderLabel(id string) string {
	if id == "serper" {
		return "Serper (Google)"
	}
	if desc, ok := websearch.Lookup(id); ok {
		return desc.DisplayName
	}
	return "搜索服务"
}

func fallbackReasonPhrase(reason string) string {
	switch websearch.Reason(reason) {
	case websearch.ReasonNotConfigured:
		return "未配置密钥"
	case websearch.ReasonOutOfCredits:
		return "额度不足"
	case websearch.ReasonRateLimited:
		return "触发限流"
	case websearch.ReasonUnavailable:
		return "暂时不可用"
	default:
		return "调用失败"
	}
}

// SearchNote is deterministic and fixed-template: provider diagnostics, keys,
// and response text never cross into this user-facing projection.
func SearchNote(status string, steps []storage.ToolStep) string {
	searchSteps := make([]storage.ToolStep, 0, len(steps))
	partial := false
	for _, step := range steps {
		if step.Kind == "fallback" && step.Reason == "toolsUnsupported" {
			return "当前模型不支持智能工具调用，已自动退回快速联网"
		}
		if step.Kind == "search" {
			searchSteps = append(searchSteps, step)
		}
		if status == string(SearchFailed) && step.Reason == string(websearch.ReasonCompleted) && step.SourceCount > 0 {
			partial = true
		}
	}
	if partial {
		return "部分联网步骤未完成，已保留获取的参考来源"
	}
	if status == string(SearchCompleted) {
		if len(searchSteps) > 1 {
			first := searchSteps[0]
			final := searchSteps[len(searchSteps)-1]
			if final.Reason == string(websearch.ReasonCompleted) && first.Provider != final.Provider && first.Reason != string(websearch.ReasonCompleted) {
				return searchProviderLabel(first.Provider) + " " + fallbackReasonPhrase(first.Reason) + "，已自动改用 " + searchProviderLabel(final.Provider)
			}
		}
		return ""
	}
	var reason websearch.Reason
	if len(searchSteps) > 0 {
		reason = websearch.Reason(searchSteps[len(searchSteps)-1].Reason)
	}
	switch reason {
	case websearch.ReasonRateLimited:
		return "搜索服务限流中，请稍后重试"
	case websearch.ReasonKeyRejected:
		return "搜索密钥无效，请在设置中重新录入"
	case websearch.ReasonBlocked:
		return "当前查询被搜索服务策略拒绝"
	case websearch.ReasonOutOfCredits:
		return "搜索服务额度不足，请检查额度或更换搜索服务"
	case websearch.ReasonUnavailable:
		return "搜索服务暂时不可用，请稍后重试"
	case websearch.ReasonInvalidRequest:
		return "当前搜索请求无效，请检查搜索设置后重试"
	case websearch.ReasonNotConfigured:
		return "未配置搜索密钥或默认搜索服务，本次已退化为无联网搜索回答"
	}
	if status == string(SearchNotConfigured) {
		return "未配置搜索密钥或默认搜索服务，本次已退化为无联网搜索回答"
	}
	if status == string(SearchFailed) {
		return "联网搜索请求未成功，本次已退化为无联网搜索回答"
	}
	return ""
}

// The run goroutine owns every storage write. Workers only perform I/O;
// snapshots published from the engine share the Watch mutex, never the CAS.
type generationRun struct {
	*Orchestrator
	*generation
	ticks <-chan time.Time
}

func (r *generationRun) allowedLocked() bool {
	if r.active[r.c.ID] != r.generation {
		return false
	}
	if r.independentBinding {
		if r.closed || r.generation.b == nil || r.generation.b.life.Err() != nil {
			r.cancel(ErrConnectionChanged)
		}
		return r.ctx.Err() == nil
	}
	if !r.current() || r.Orchestrator.b != r.generation.b || r.generation.b.life.Err() != nil {
		r.cancel(ErrConnectionChanged)
	}
	return r.ctx.Err() == nil
}

func (r *generationRun) authorized() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.allowedLocked()
}

func (r *generationRun) acceptWrite(n int64, err error) bool {
	var cleanup *storage.CleanupError
	if err != nil && !errors.As(err, &cleanup) {
		if r.ctx.Err() == nil {
			r.discard(r.generation)
		}
		return false
	}
	r.version = n
	if r.streamBuf != nil {
		r.streamBuf.SetVersion(n)
	}
	r.signal()
	return true
}

func (r *generationRun) checkpointLocked() bool {
	return r.allowedLocked() && r.acceptWrite(r.store.Checkpoint(r.ctx, r.c.ID, r.version, r.reply.ID, r.progress("streaming", nil)))
}

func (r *generationRun) saveSourcesLocked(status string, sources []storage.Source) bool {
	if !r.allowedLocked() || !r.acceptWrite(r.store.SetReplySearch(r.ctx, r.c.ID, r.version, r.reply.ID, status, sources)) {
		return false
	}
	r.reply.SearchSources, r.reply.SearchStatus = slices.Clone(sources), status
	return true
}

func (g *generation) request(search SearchResult) Request {
	// History was budgeted with pinned-turn awareness before commit. Assemble
	// instructions and citations without running that history through a second trim.
	template := g.req
	template.History = nil
	request, _ := AssembleRequest(template, g.settings, time.Now, g.input, search)
	request.History = g.req.History
	if g.continuing && len(g.reply.SearchSources) > 0 {
		summary := continuationSources(g.reply.SearchSources)
		ids := make([]int, len(summary.Sources))
		for i := range ids {
			ids[i] = g.reply.SearchSources[i].ID
		}
		request.Prompt = withSources(g.input.Prompt, summary, ids...)
	}
	return request
}

func (r *generationRun) send(request Request) Result {
	r.mu.Lock()
	if r.allowedLocked() {
		c, _, err := r.store.Read(r.ctx, r.c.ID)
		if (err != nil || c.Version != r.version) && r.ctx.Err() == nil {
			r.discard(r.generation)
		}
	}
	if !r.allowedLocked() {
		r.mu.Unlock()
		return Result{}
	}
	if r.attemptID == "" {
		r.attemptID, r.started = rand.Text(), time.Now().UnixMilli()
	}
	attemptID := r.attemptID
	r.mu.Unlock()
	if r.streamBuf != nil {
		r.streamBuf.ResetRound()
	}
	done := make(chan Result, 1)
	go func() {
		done <- r.generation.b.SendDelta(withRelayRequestID(r.ctx, attemptID), request, r.change, func(chunk DeltaChunk) {
			if r.ctx.Err() != nil || !r.authorized() {
				return
			}
			if r.streamBuf != nil {
				r.streamBuf.AppendChunk(chunk)
			}
		})
	}()
	for {
		select {
		case result := <-done:
			if r.coalescer != nil {
				r.coalescer.FlushNow()
			}
			return result
		case <-r.ticks:
			r.mu.Lock()
			r.checkpointLocked()
			r.mu.Unlock()
		}
	}
}

func (r *generationRun) quickRequest(session *websearch.Session, chain []string, configErr error) Request {
	var search SearchResult
	var sources []storage.Source
	var steps []storage.ToolStep
	if r.authorized() {
		switch {
		case configErr != nil:
			search.Status = SearchFailed
		case session != nil:
			search, sources, steps = routerSearch(r.generation, session, chain)
		default:
			search = Search(r.ctx, r.provider, r.input.SearchQuery, r.vault, r.wire)
			for _, s := range search.Sources {
				sources = append(sources, storage.Source{Title: s.Title, URL: s.URL, Snippet: s.Snippet})
			}
		}
		r.mu.Lock()
		if len(r.reply.SearchSources) > 0 {
			// A tools-rejected first round may already have disclosed candidate
			// IDs. A quick fallback must not reassign those IDs to search hits.
			table := sourceTable(slices.Clone(r.reply.SearchSources))
			for _, s := range sources {
				table.add(s)
			}
			sources = table
			if search.Status == SearchCompleted {
				search = continuationSources(table)
			}
		}
		if r.saveSourcesLocked(string(search.Status), sources) {
			for _, s := range steps {
				r.steps = append(r.steps, liveStep(s))
			}
			if r.streamBuf != nil {
				r.streamBuf.SetSteps(r.steps)
			}
			if len(r.steps) > 0 {
				r.checkpointLocked()
			}
		}
		r.mu.Unlock()
	}
	return r.request(search)
}

func (o *Orchestrator) run(g *generation) {
	defer g.cancel(nil)
	ticks, stop := o.ticker(2 * time.Second)
	defer stop()
	run := generationRun{o, g, ticks}
	o.mu.Lock()
	router := o.webRouter
	o.mu.Unlock()
	var r Result
	if g.c.WebSearchEnabled && !g.continuing && run.authorized() {
		var cfg storage.WebSearchConfig
		var err error
		var session *websearch.Session
		if router != nil {
			cfg, _, err = o.store.ReadWebSearchConfig(g.ctx)
			if len(cfg.SearchChain) == 0 && g.provider != "" {
				cfg.SearchChain = []string{string(g.provider)}
			}
			session = router.NewSession(websearch.RequestBudget{MaxRequests: 16, Authorized: run.authorized})
		}
		if err == nil && cfg.Mode == "agent" && len(cfg.SearchChain) > 0 {
			r = run.agent(cfg, session)
		} else {
			r = run.send(run.quickRequest(session, cfg.SearchChain, err))
		}
	} else {
		r = run.send(g.request(SearchResult{}))
	}
	if g.coalescer != nil {
		g.coalescer.Stop()
	}
	if g.ownedBinding && g.b != nil {
		defer g.b.Close()
	}
	o.mu.Lock()
	if o.active[g.c.ID] != g {
		o.mu.Unlock()
		return
	}
	if !run.allowedLocked() {
		// Only seal the existing placeholder on cancellation. Do not publish
		// any tool/model payload that arrived after retirement.
		r = terminal(r, g.b.cancelled(g.ctx))
		for i := range g.steps {
			if g.steps[i].Status == "running" {
				g.steps[i].Status, g.steps[i].Reason = "failed", r.Failure.Kind
			}
		}
	} else {
		g.snapshot = r.Snapshot
		if g.streamBuf != nil {
			g.streamBuf.SyncRoundResult(g.base, g.oldReasoning, r.Snapshot, g.continuing)
		}
	}
	if g.continuing && g.ctx.Err() == nil {
		var added string
		if g.streamBuf != nil {
			added = g.streamBuf.FinalizeContinuationBoundary()
		} else {
			added = g.boundary.suffix(r.Text, true)
		}
		g.snapshot.Text = added
		if r.State == "completed" && added == "" {
			r.State = "failed"
			r.Failure = &Failure{Kind: "continuationAddedNothing"}
		}
	}
	if g.streamBuf != nil {
		g.streamBuf.SetSteps(g.steps)
	}
	p := g.progress(r.State, &r)
	n, err := o.store.Finish(context.Background(), g.c.ID, g.version, g.reply.ID, p)
	finalVersion := g.version
	if err == nil {
		finalVersion = n
	}
	var termFrame ChatDeltaFrame
	if g.streamBuf != nil {
		termFrame = g.streamBuf.SealTerminal(r.State, p.FailureKind, g.steps, finalVersion)
		o.recordRetiredStreamLocked(retiredStreamMeta{
			Watermark:      termFrame.Watermark,
			ConversationID: g.c.ID,
			MessageID:      g.reply.ID,
			OperationID:    g.id,
			ArenaGroupID:   g.arenaGroupID,
		})
	}
	if err == nil && r.State == "completed" && r.ResponseID != "" && g.b != nil {
		o.respAnchors[g.c.ID] = responseAnchor{
			server:        g.b.server.Identifier(),
			revision:      g.credRev,
			leafMessageID: g.reply.ID,
			responseID:    r.ResponseID,
		}
	}
	delete(o.active, g.c.ID)
	delete(o.activeByStream, g.streamKey)
	o.signal()
	if err == nil && r.State == "completed" && g.autoTitle && o.current() && o.b == g.b {
		o.title(g, n, p.DisplayText)
	}
	hub := o.deltaHub
	o.mu.Unlock()
	if g.streamBuf != nil && hub != nil {
		hub.Publish(termFrame)
	}
}
func (o *Orchestrator) discard(g *generation) {
	g.cancel(context.Canceled)
	delete(o.active, g.c.ID)
	delete(o.activeByStream, g.streamKey)
	o.signal()
}

func failureKind(f *Failure) string {
	if f == nil {
		return ""
	}
	if f.Kind == "requestRejected" || f.Kind == "endpointUnavailable" {
		switch f.Status {
		case 401:
			return "unauthorized"
		case 403:
			return "forbidden"
		case 404:
			return "modelUnavailable"
		}
		if f.Status >= 500 {
			return "upstream"
		}
	}
	return f.Kind
}
func (g *generation) progress(state string, r *Result) storage.Progress {
	displayText := g.base + g.snapshot.Text
	reasoning := g.oldReasoning + g.snapshot.Reasoning
	latestUsage := g.snapshot.Usage
	if g.streamBuf != nil {
		displayText, reasoning, latestUsage = g.streamBuf.CurrentProgressValues()
	}
	p := storage.Progress{State: state, DisplayText: displayText, Reasoning: reasoning, Attempts: slices.Clone(g.reply.Attempts), LastInputTokens: g.lastInput()}
	for _, step := range g.steps {
		if step.Status != "running" {
			p.ToolSteps = append(p.ToolSteps, step.persisted())
		}
	}
	if r != nil {
		p.FailureKind = failureKind(r.Failure)
	}
	if g.attemptID == "" {
		return p
	}
	// The first provisional attempt ID survives all checkpoints. Before Send
	// returns no compatibility plan is authoritative yet.
	var prevCreatedAt int64
	if n := len(p.Attempts); n > 0 {
		prevCreatedAt = p.Attempts[n-1].CreatedAt
	}
	a := storage.Attempt{ID: g.attemptID, State: state, CreatedAt: max(g.started, prevCreatedAt), ModelID: g.req.Model.ID, RequestedEffort: string(g.req.Effort)}
	if r == nil {
		a.Usage = storage.Usage(latestUsage)
		p.Attempts = append(p.Attempts, a)
		return p
	}
	a.CompletedAt = time.Now().UnixMilli()
	if len(r.Attempts) == 0 {
		a.CompletedAt = max(a.CompletedAt, a.CreatedAt)
		a.FailureKind = p.FailureKind
		p.Attempts = append(p.Attempts, a)
		return p
	}
	for i, t := range r.Attempts {
		row := a
		if i > 0 {
			row.ID = rand.Text()
		}
		if !t.StartedAt.IsZero() {
			row.CreatedAt = t.StartedAt.UnixMilli()
		}
		row.CreatedAt = max(row.CreatedAt, prevCreatedAt)
		prevCreatedAt = row.CreatedAt
		if !t.CompletedAt.IsZero() {
			row.CompletedAt = t.CompletedAt.UnixMilli()
		}
		row.CompletedAt = max(row.CompletedAt, row.CreatedAt)
		row.DurationNS = sql.NullInt64{Int64: t.Duration.Nanoseconds(), Valid: t.HasDuration}
		row.TTFTNS = sql.NullInt64{Int64: t.TTFT.Nanoseconds(), Valid: t.HasTTFT}
		row.Protocol = string(t.Plan.Protocol)
		row.RequestedEffort = string(t.Plan.Requested)
		row.AppliedEffort = string(t.Plan.Applied)
		row.OmittedEffort = t.Plan.Omitted
		row.SkippedEvent = t.SkippedEvent
		row.FailureKind = failureKind(t.Failure)
		if t.Failure != nil {
			row.FailureStatus = t.Failure.Status
		}
		if i < len(r.Attempts)-1 {
			row.State = "failed"
		} else {
			row.Usage = storage.Usage(latestUsage)
			if t.Failure == nil {
				row.FailureKind = p.FailureKind
			}
			if t.Plan.Omitted {
				p.Resolution = "omitted"
			} else if t.Plan.Applied != "" && t.Plan.Applied != t.Plan.Requested {
				p.Resolution = string(t.Plan.Applied)
			}
		}
		p.Attempts = append(p.Attempts, row)
	}
	return p
}
func (o *Orchestrator) title(g *generation, v int64, answer string) {
	ctx, cancel := context.WithCancel(context.Background())
	j := &titleJob{cancel, v}
	o.titles[g.c.ID] = j
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		defer cancel()
		userSnippet := truncateRunes(g.input.Display, maxTitlePromptSnippetRunes)
		answerSnippet := truncateRunes(answer, maxTitlePromptSnippetRunes)
		prompt := "请用不超过12个字的简短纯文本概括对话标题。只输出标题本身，严禁使用 Markdown 语法（如 #、*、**、---、反引号），严禁输出“标题：”“对话标题：”等前缀或任何解释，不要换行。\n用户：" + userSnippet + "\n回答：" + answerSnippet
		r := g.b.Send(ctx, Request{Model: g.req.Model, Effort: Off, Prompt: prompt}, nil, nil)
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.titles[g.c.ID] != j {
			return
		}
		delete(o.titles, g.c.ID)
		if ctx.Err() != nil || r.State != "completed" || !o.current() || o.b != g.b {
			return
		}
		title := SanitizeConversationTitle(r.Text)
		if title == "" {
			return
		}
		if _, err := o.store.AutoTitle(ctx, g.c.ID, j.version, title); err == nil {
			o.signal()
		}
	}()
}
