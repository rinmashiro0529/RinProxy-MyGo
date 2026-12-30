package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/netguard"
	"cpa-quota-mygo/internal/core/storage"
	"cpa-quota-mygo/internal/core/websearch"
)

var agentTools = []ToolSpec{
	{"web_search", "按关键词检索公开网页，获得可引用的来源编号。", json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1},"recency":{"type":"string","enum":["any","day","week","month","year"]}},"required":["query"],"additionalProperties":false}`)},
	{"web_fetch", "按已登记的来源编号阅读网页；不能提供新网址。", json.RawMessage(`{"type":"object","properties":{"sourceId":{"type":"integer","minimum":1},"focus":{"type":"string"}},"required":["sourceId"],"additionalProperties":false}`)},
}

const (
	maxSources   = 30
	toolRunes    = 36000
	budgetNotice = "已达工具内容回填上限，请基于已有来源作答"
)

var explicitURL = regexp.MustCompile("(?i)https?://[^\\s<>\"'`，。；！？、（）【】]+")

func clipRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// Normalize identity only. Always send the exact registered URL to the
// router (including the original query parameter order and escaping).
func sourceKey(raw string) string {
	if !websearch.ValidatePublicURL(raw) {
		return ""
	}
	u, _ := url.Parse(raw)
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = u.Host[:strings.LastIndexByte(u.Host, ':')]
	}
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

type sourceTable []storage.Source

func (t *sourceTable) add(s storage.Source) int {
	key := sourceKey(s.URL)
	if key == "" {
		return 0
	}
	for i, prev := range *t {
		if sourceKey(prev.URL) == key {
			if prev.Snippet == "" && s.Snippet != "" {
				s.ID, s.URL = prev.ID, prev.URL
				(*t)[i] = s
			}
			return prev.ID
		}
	}
	if len(*t) == maxSources {
		return 0
	}
	s.ID = len(*t) + 1
	*t = append(*t, s)
	return s.ID
}

func userSources(text string) sourceTable {
	var table sourceTable
	for len(table) < 5 {
		loc := explicitURL.FindStringIndex(text)
		if loc == nil {
			break
		}
		raw := strings.TrimRight(text[loc[0]:loc[1]], ".,;!")
		text = text[loc[1]:]
		for strings.HasSuffix(raw, "]") && strings.Count(raw, "]") > strings.Count(raw, "[") {
			raw = strings.TrimSuffix(raw, "]")
		}
		for strings.HasSuffix(raw, ")") && strings.Count(raw, ")") > strings.Count(raw, "(") {
			raw = strings.TrimSuffix(raw, ")")
		}
		if !websearch.ValidatePublicURL(raw) {
			continue
		}
		u, _ := url.Parse(raw)
		h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if ip, err := netip.ParseAddr(h); err == nil {
			if !netguard.IsPublicIP(ip) {
				continue
			}
		} else if !strings.Contains(h, ".") || slices.ContainsFunc([]string{".localhost", ".local", ".internal", ".invalid", ".onion"}, func(s string) bool { return strings.HasSuffix(h, s) }) {
			continue
		}
		table.add(storage.Source{Title: u.Hostname(), URL: raw})
	}
	return table
}

// ToolStepStatus projects a persisted (therefore terminal) tool summary.
func ToolStepStatus(s storage.ToolStep) string {
	if s.Kind == "frozen_tool" {
		return "frozen"
	}
	if s.Reason == string(websearch.ReasonCompleted) || s.Kind == "fallback" {
		return "done"
	}
	return "failed"
}

func liveStep(s storage.ToolStep) LiveToolStep {
	return LiveToolStep{s.ID, s.Kind, s.Target, s.Provider, ToolStepStatus(s), s.Reason, s.SourceCount, s.Chars, s.ElapsedMs, s.CostMicros}
}

func (s LiveToolStep) persisted() storage.ToolStep {
	return storage.ToolStep{ID: s.ID, Kind: s.Kind, Target: s.HostOrQuerySummary, Provider: s.Provider, Reason: s.Reason,
		SourceCount: s.SourceCount, Chars: s.Chars, ElapsedMs: s.ElapsedMs, CostMicros: s.CostMicros}
}

type toolTask struct {
	step     storage.ToolStep
	query    websearch.SearchQuery
	fetch    websearch.FetchRequest
	sourceID int
	errText  string
	reason   websearch.Reason
}

func parseTask(id string, call ToolCall, table sourceTable, cfg storage.WebSearchConfig, localOnly bool) toolTask {
	t := toolTask{step: storage.ToolStep{ID: id, Kind: "tool"}, errText: "无效的工具名称或参数", reason: websearch.ReasonInvalidRequest}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(call.Arguments), &fields) != nil || fields == nil {
		return t
	}
	read := func(name string, dst any) bool {
		value := fields[name]
		delete(fields, name)
		return value != nil && string(value) != "null" && json.Unmarshal(value, dst) == nil
	}
	switch call.Name {
	case "web_search":
		t.step.Kind = "search"
		if !read("query", &t.query.Text) || strings.TrimSpace(t.query.Text) == "" {
			return t
		}
		t.query.Max = websearch.DefaultMaxResults
		if _, ok := fields["recency"]; ok {
			var recency string
			if !read("recency", &recency) || !slices.Contains([]string{"any", "day", "week", "month", "year"}, recency) {
				return t
			}
			if recency != "any" {
				t.query.Recency = websearch.Recency(recency)
			}
		}
	case "web_fetch":
		t.step.Kind = "fetch"
		if !read("sourceId", &t.sourceID) || t.sourceID < 1 || t.sourceID > len(table) {
			return t
		}
		if _, ok := fields["focus"]; ok && !read("focus", &t.fetch.Focus) {
			return t
		}
		t.fetch.URL = table[t.sourceID-1].URL
		u, _ := url.Parse(t.fetch.URL)
		t.step.Target = u.Hostname()
	default:
		return t
	}
	if len(fields) != 0 {
		return t
	}
	if localOnly {
		t.errText = "请仅根据用户提供的原文作答，不要联网"
		t.reason = websearch.ReasonBlocked
		return t
	}
	if t.step.Kind == "fetch" && len(cfg.FetchChain) == 0 {
		t.errText = "未启用网页阅读服务"
		t.reason = websearch.ReasonNotConfigured
		return t
	}
	if t.step.Kind == "search" {
		t.step.Target = searchQuerySummary(t.query.Text)
	}
	t.errText = ""
	return t
}

type toolOutcome struct {
	index  int
	search websearch.RouteSearchResult
	fetch  websearch.RouteFetchResult
}

func (t toolTask) execute(ctx context.Context, session *websearch.Session, cfg storage.WebSearchConfig, index int) toolOutcome {
	o := toolOutcome{index: index}
	if t.errText == "" {
		if t.step.Kind == "search" {
			o.search = session.Search(ctx, t.query, cfg.SearchChain)
		} else {
			o.fetch = session.Fetch(ctx, t.fetch, cfg.FetchChain)
		}
	}
	return o
}

type agentLedger struct {
	table          sourceTable
	left, requests int
	capped         bool
	contentFull    bool
}

// Merge only in declaration order. Cached calls get their own timeline entry,
// but cannot charge another provider attempt or another copy of its cost.
func (a *agentLedger) merge(t toolTask, out toolOutcome, callID string, remainingCalls int) ToolResult {
	content := t.errText
	reason := out.reason(t)
	var blocks []string
	if reason == websearch.ReasonCompleted && t.step.Kind == "search" {
		r := out.search
		seen := map[int]bool{}
		for _, s := range r.Outcome.Sources {
			id := a.table.add(storage.Source{Title: s.Title, URL: s.URL, Snippet: clipRunes(s.Excerpt, websearch.MaxExcerptRunes), Published: s.Published, Provider: s.Provider})
			if id != 0 && !seen[id] {
				seen[id] = true
				row := a.table[id-1]
				blocks = append(blocks, sourceBlock(id, row.Title, row.URL, row.Snippet))
			}
		}
	} else if reason == websearch.ReasonCompleted {
		r := out.fetch
		s := &a.table[t.sourceID-1]
		s.Fetched, s.Snippet = true, clipRunes(r.Outcome.Content, websearch.MaxExcerptRunes)
		blocks = append(blocks, fetchBlock(s.ID, s.Title, s.URL, r.Outcome.Content, websearch.MaxFetchRunes))
	}
	if content == "" {
		switch {
		case len(blocks) > 0:
			content = strings.Join(blocks, "\n")
		case reason == websearch.ReasonCompleted:
			content = "没有可用来源"
		default:
			content = "工具未能取得来源：" + string(reason)
		}
	}
	// Reserve a short, valid response for every pending call in this batch.
	notice := utf8.RuneCountInString(budgetNotice)
	n := utf8.RuneCountInString(content)
	if a.contentFull || n > a.left-remainingCalls*notice {
		content, n, a.contentFull = budgetNotice, notice, true
	}
	a.left -= n
	return ToolResult{CallID: callID, Content: content, IsError: reason != websearch.ReasonCompleted || content == budgetNotice}
}

func (o toolOutcome) reason(t toolTask) websearch.Reason {
	switch {
	case t.errText != "":
		return t.reason
	case t.step.Kind == "search":
		return o.search.Outcome.Reason
	default:
		return o.fetch.Outcome.Reason
	}
}

func (a *agentLedger) completed(t toolTask, out toolOutcome) []LiveToolStep {
	step := t.step
	reason := out.reason(t)
	step.Reason = string(reason)
	var attempts []websearch.RouteAttempt
	var cached bool
	if t.step.Kind == "search" {
		r := out.search
		attempts, cached = r.Attempts, r.FromCache
		step.Provider, step.CostMicros, step.SourceCount = r.Outcome.Provider, r.Outcome.CostMicros, len(r.Outcome.Sources)
		for _, s := range r.Outcome.Sources {
			step.Chars += utf8.RuneCountInString(s.Excerpt)
		}
		a.capped = a.capped || r.BudgetExhausted
	} else if t.step.Kind == "fetch" {
		r := out.fetch
		attempts, cached = r.Attempts, r.FromCache
		step.Provider, step.CostMicros = r.Outcome.Provider, r.Outcome.CostMicros
		if reason == websearch.ReasonCompleted {
			step.SourceCount, step.Chars = 1, utf8.RuneCountInString(r.Outcome.Content)
		}
		a.capped = a.capped || r.BudgetExhausted
	}
	var rows []LiveToolStep
	if cached {
		step.CostMicros = nil
	} else {
		for i, attempt := range attempts {
			if attempt.Sent {
				a.requests++
			}
			if i == len(attempts)-1 && attempt.Provider == step.Provider && attempt.Reason == reason {
				step.ElapsedMs = attempt.Elapsed.Milliseconds()
				break
			}
			sub := t.step
			sub.ID += "-p" + strconv.Itoa(i+1)
			sub.Provider, sub.Reason, sub.ElapsedMs = attempt.Provider, string(attempt.Reason), attempt.Elapsed.Milliseconds()
			rows = append(rows, liveStep(sub))
		}
	}
	rows = append(rows, liveStep(step))
	return rows
}

func (r *generationRun) tools(ctx context.Context, a *agentLedger, session *websearch.Session, cfg storage.WebSearchConfig, round int, calls []ToolCall, localOnly bool) []ToolResult {
	tasks := make([]toolTask, len(calls))
	done := make(chan toolOutcome, len(calls))
	ready := make(map[int]toolOutcome)
	results := make([]ToolResult, len(calls))
	for i, c := range calls {
		tasks[i] = parseTask(fmt.Sprintf("tool-%d-%d", round, i+1), c, a.table, cfg, localOnly)
	}
	next, running, merged := 0, 0, 0
	for merged < len(tasks) && r.authorized() {
		for next < len(tasks) && running < 2 {
			i := next
			r.mu.Lock()
			if !r.allowedLocked() {
				r.mu.Unlock()
				return nil
			}
			step := liveStep(tasks[i].step)
			step.Status = "running"
			r.steps = append(r.steps, step)
			if r.streamBuf != nil {
				r.streamBuf.SetSteps(r.steps)
			}
			r.signal()
			r.mu.Unlock()
			r.wg.Add(1)
			go func() {
				defer r.wg.Done()
				done <- tasks[i].execute(ctx, session, cfg, i)
			}()
			next++
			running++
		}
		select {
		case <-r.ctx.Done():
			return nil
		case <-ctx.Done():
			// A transport can return late. Close every pending call ID without
			// waiting on it, so the reserved final round still has a valid batch.
			r.mu.Lock()
			if !r.allowedLocked() {
				r.mu.Unlock()
				return nil
			}
			for i := merged; i < len(tasks); i++ {
				if v, ok := ready[i]; ok {
					results[i] = a.merge(tasks[i], v, calls[i].ID, len(tasks)-i-1)
					continue
				}
				t := tasks[i]
				t.errText = "工具执行超时"
				results[i] = a.merge(t, toolOutcome{}, calls[i].ID, len(tasks)-i-1)
				step := t.step
				step.Reason = "timeout"
				if i < next {
					pos := slices.IndexFunc(r.steps, func(s LiveToolStep) bool { return s.ID == step.ID })
					r.steps[pos] = liveStep(step)
				} else {
					r.steps = append(r.steps, liveStep(step))
				}
			}
			if r.streamBuf != nil {
				r.streamBuf.SetSteps(r.steps)
			}
			if r.saveSourcesLocked(string(SearchFailed), a.table) {
				r.checkpointLocked()
			}
			r.mu.Unlock()
			return results
		case <-r.ticks:
			r.mu.Lock()
			r.checkpointLocked()
			r.mu.Unlock()
		case out := <-done:
			ready[out.index] = out
			running--
			r.mu.Lock()
			if !r.allowedLocked() {
				r.mu.Unlock()
				return nil
			}
			t := tasks[out.index]
			pos := slices.IndexFunc(r.steps, func(s LiveToolStep) bool { return s.ID == t.step.ID })
			r.steps = slices.Replace(r.steps, pos, pos+1, a.completed(t, out)...)
			if r.streamBuf != nil {
				r.streamBuf.SetSteps(r.steps)
			}
			before := merged
			for merged < len(tasks) {
				v, ok := ready[merged]
				if !ok {
					break
				}
				results[merged] = a.merge(tasks[merged], v, calls[merged].ID, len(tasks)-merged-1)
				delete(ready, merged)
				merged++
			}
			status := SearchCompleted
			if r.reply.SearchStatus == string(SearchFailed) || slices.ContainsFunc(results[before:merged], func(result ToolResult) bool { return result.IsError }) {
				status = SearchFailed
			}
			if before == merged || r.saveSourcesLocked(string(status), a.table) {
				r.checkpointLocked()
			}
			r.mu.Unlock()
		}
	}
	return results
}

// Settle the wire attempts for one round before starting tools or another
// request. There is deliberately no provisional model attempt during tool I/O.
func (r *generationRun) settle(res Result) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.allowedLocked() {
		return false
	}
	r.snapshot = res.Snapshot
	if r.streamBuf != nil {
		r.streamBuf.SyncRoundResult(r.base, r.oldReasoning, res.Snapshot, r.continuing)
	}
	p := r.progress(res.State, &res)
	r.reply.Attempts, r.reply.LastInputTokens = p.Attempts, p.LastInputTokens
	r.base, r.oldReasoning = p.DisplayText, p.Reasoning
	if r.streamBuf != nil {
		r.streamBuf.CommitRoundHistory(r.reply.Attempts, r.reply.LastInputTokens)
	}
	r.snapshot, r.attemptID = Snapshot{}, ""
	return r.checkpointLocked()
}

// The catalog may not report a window. When it does, conservatively count
// serialized bytes (including history, tools, images and signed blocks);
// never treat the cumulative billing total as the next request's input.
func (r *generationRun) fitsAgentWindow(req Request) bool {
	if req.Model.ContextWindow <= 0 {
		return true
	}
	var plan Plan
	if req.Continuation != nil {
		plan = req.Continuation.plan
	} else {
		profile, _ := r.generation.b.profileFor(req.Model.ID)
		respOpts := r.generation.b.currentResponsesOptions()
		route := protocol(req.Model)
		if route == Messages && profile.endpointUnsupported {
			route = ChatCompletions
		} else if route == ChatCompletions && respOpts.Enabled && !profile.responsesUnsupported && IsResponsesEligibleModel(req.Model) {
			route = Responses
		}
		plan = planFor(req.Model, req.Effort, route, profile, false)
	}
	var body []byte
	if plan.Protocol == Responses {
		body, _ = responsesPayload(req, plan, false)
	} else {
		body, _ = payload(req, plan)
	}
	reserve := plan.MaxTokens
	if reserve == 0 {
		reserve = 1024
		if req.Model.MaxTokens > 0 {
			reserve = min(reserve, req.Model.MaxTokens)
		}
	}
	return len(body) <= req.Model.ContextWindow-reserve
}

func (r *generationRun) sendAgent(req Request) Result {
	if !r.fitsAgentWindow(req) {
		if req.Continuation == nil {
			return terminal(Result{}, &Failure{Kind: "contextLimit"})
		}
		req.Tools = nil
		for i := range req.ToolResults {
			if utf8.RuneCountInString(req.ToolResults[i].Content) > utf8.RuneCountInString(budgetNotice) {
				req.ToolResults[i].Content, req.ToolResults[i].IsError = budgetNotice, true
			}
		}
		if !r.fitsAgentWindow(req) {
			return terminal(Result{}, &Failure{Kind: "contextLimit"})
		}
	}
	return r.send(req)
}

func (r *generationRun) agent(cfg storage.WebSearchConfig, session *websearch.Session) Result {
	req := r.request(SearchResult{})
	req.Tools = agentTools
	req.Instructions += "\n\n" + agentInstructions
	a := agentLedger{table: userSources(r.input.Display), left: toolRunes}
	if len(a.table) > 0 {
		req.Prompt += "\n\n用户提供的候选来源（可按编号阅读）："
		for _, s := range a.table {
			req.Prompt += "\n" + sourceBlock(s.ID, s.Title, s.URL, "")
		}
		r.mu.Lock()
		r.saveSourcesLocked("", a.table)
		r.mu.Unlock()
	}
	command := strings.Fields(strings.ToLower(strings.TrimSpace(r.input.Display)))
	localOnly := len(command) > 0 && (command[0] == "/translate" || command[0] == "/polish")
	maxRounds := cfg.MaxRounds
	if maxRounds <= 0 {
		maxRounds = storage.DefaultWebSearchMaxRounds
	}
	ctx, cancel := context.WithTimeout(r.ctx, 120*time.Second)
	defer cancel()
	for round := 1; ; round++ {
		res := r.sendAgent(req)
		if res.ToolsRejected && round == 1 && (len(res.Attempts) == 0 || r.settle(res)) {
			r.mu.Lock()
			if !r.allowedLocked() {
				r.mu.Unlock()
				return res
			}
			r.steps = append(r.steps, liveStep(storage.ToolStep{ID: "fallback-1", Kind: "fallback", Reason: "toolsUnsupported"}))
			if r.streamBuf != nil {
				r.streamBuf.SetSteps(r.steps)
			}
			r.checkpointLocked()
			r.mu.Unlock()
			if localOnly {
				return r.sendAgent(r.request(SearchResult{}))
			}
			return r.sendAgent(r.quickRequest(session, cfg.SearchChain, nil))
		}
		if !res.StopForTools || !r.settle(res) {
			return res
		}
		req.Continuation = res.NextContinuation
		req.ToolResults = r.tools(ctx, &a, session, cfg, round, res.Calls, localOnly)
		if !r.authorized() {
			return Result{}
		}
		if localOnly || round >= min(maxRounds, 10) || a.requests >= 16 || a.capped || a.contentFull || a.left < maxToolCalls*utf8.RuneCountInString(budgetNotice) || ctx.Err() != nil {
			req.Tools = nil
			return r.sendAgent(req)
		}
	}
}
