package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/storage"
)

func TestSanitizeConversationTitle(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "multiline meta heading skipped before bold title",
			raw:  "## 标题概括\n**HTML自我介绍**",
			want: "HTML自我介绍",
		},
		{
			name: "multiline meta heading with longer bold title",
			raw:  "## 标题概括\n**HTML自我介绍网页**",
			want: "HTML自我介绍网页",
		},
		{
			name: "bold wrapped meta prefix",
			raw:  "**对话标题：Claude精美网页**",
			want: "Claude精美网页",
		},
		{
			name: "inline heading meta prefix bold and trailing divider",
			raw:  "# 标题 **并发限流设计** --- # 正文",
			want: "并发限流设计",
		},
		{
			name: "multiline heading meta bold and divider line",
			raw:  "# 标题\n**并发限流设计**\n---",
			want: "并发限流设计",
		},
		{
			name: "preserve chinese book title marks inside bold",
			raw:  "**《并发编程实战》**",
			want: "《并发编程实战》",
		},
		{
			name: "preserve chinese book title marks with ellipsis",
			raw:  "**《深入理解分布式系统...》**",
			want: "《深入理解分布式系统...》",
		},
		{
			name: "strip wrapping quotes while keeping chinese book title marks",
			raw:  "“**《并发编程实战》**”",
			want: "《并发编程实战》",
		},
		{
			name: "divider and whitespace only returns empty",
			raw:  "---\n   ",
			want: "",
		},
		{
			name: "multiple divider variants only returns empty",
			raw:  "***\r\n___\r\n===\r\n - - - \r\n",
			want: "",
		},
		{
			name: "standalone meta headings only returns empty",
			raw:  "## 标题概括\n---\n标题：",
			want: "",
		},
		{
			name: "meta line with colon followed by actual title",
			raw:  "### 对话标题：\nGo WebSocket 调试",
			want: "Go WebSocket 调试",
		},
		{
			name: "nested meta prefixes quotes and inline code",
			raw:  "标题：对话标题：  “**Go语言`goroutine`调度**”",
			want: "Go语言goroutine调度",
		},
		{
			name: "english meta labels case insensitive",
			raw:  "> **Chat Title:** 'Async Stream Fix'",
			want: "Async Stream Fix",
		},
		{
			name: "ordered list and underscore bold",
			raw:  "1. __概括标题：__ 并发排障",
			want: "并发排障",
		},
		{
			name: "chinese numbered list and session prefix",
			raw:  "1、会话标题：My-App_v2 架构",
			want: "My-App_v2 架构",
		},
		{
			name: "code fence wrapping multiline heading",
			raw:  "```markdown\r\n## 标题概括\r\n- **HTML自我介绍**\r\n```",
			want: "HTML自我介绍",
		},
		{
			name: "preserve hyphens multiplication snake_case and special names",
			raw:  "Title: well-known 2 * 3 = 6",
			want: "well-known 2 * 3 = 6",
		},
		{
			name: "preserve C sharp and A star",
			raw:  "学习 C# 与 A* 算法",
			want: "学习 C# 与 A* 算法",
		},
		{
			name: "preserve legitimate title starting with meta word substring",
			raw:  "标题栏样式优化",
			want: "标题栏样式优化",
		},
		{
			name: "preserve legitimate english phrase starting with title",
			raw:  "Title case conversion in Go",
			want: "Title case conversion in Go",
		},
		{
			name: "preserve decimal number at start",
			raw:  "3.14 圆周率计算",
			want: "3.14 圆周率计算",
		},
		{
			name: "preserve snake case identifier",
			raw:  "调试 my_snake_case 变量",
			want: "调试 my_snake_case 变量",
		},
		{
			name: "truncate at 30 runes cleanly",
			raw:  "**" + strings.Repeat("测", 45) + "**",
			want: strings.Repeat("测", 30),
		},
		{
			name: "trailing atx hashes and trailing divider stripped",
			raw:  "## Go 并发模式 ## ---",
			want: "Go 并发模式",
		},
		{
			name: "collapse repeated whitespace",
			raw:  "  Go\t\t并发   模式  ",
			want: "Go 并发 模式",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeConversationTitle(tc.raw)
			if got != tc.want {
				t.Fatalf("SanitizeConversationTitle(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if utf8.RuneCountInString(got) > maxConversationTitleRunes {
				t.Fatalf("result exceeds %d runes: %d (%q)", maxConversationTitleRunes, utf8.RuneCountInString(got), got)
			}
		})
	}
}

func TestAutoTitlePromptTruncationEffortOffAndSanitization(t *testing.T) {
	store, err := storage.Open(t.Context(), t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var (
		mu       sync.Mutex
		requests []map[string]any
	)
	longUser := strings.Repeat("问", 800)
	longAnswer := strings.Repeat("答", 900)

	eng := NewEngine(trip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			return response(200, `{"data":[{"id":"gpt-4o"}]}`), nil
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		mu.Lock()
		callIdx := len(requests)
		requests = append(requests, body)
		mu.Unlock()

		if callIdx == 0 {
			sse := fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", longAnswer)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       ioNopCloserString(sse),
			}, nil
		}
		dirtyTitle := "## 标题概括\n**HTML自我介绍**\n---"
		sse := fmt.Sprintf("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", dirtyTitle)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       ioNopCloserString(sse),
		}, nil
	}))

	o := NewOrchestrator(store, nil, eng, nil, nil, func(time.Duration) (<-chan time.Time, func()) {
		return make(chan time.Time), func() {}
	})
	defer o.Close()

	srv, _ := domain.NewCPAServer("https://title-test.invalid")
	key, _ := domain.NewCPAClientAPIKey("synthetic-title-key")
	life, cancelLife := context.WithCancel(context.Background())
	defer cancelLife()
	o.adopt(connection.InferenceCredentials{Server: srv, Epoch: "1", CredentialRevision: "1", Lifetime: life})
	if err := o.bind(key); err != nil {
		t.Fatal(err)
	}
	o.models = []Model{{ID: "gpt-4o"}}
	o.selected = o.models[0]
	o.effort = High

	ver, err := store.Create(t.Context(), storage.Conversation{
		ID:                 "conv-title",
		Title:              "新对话",
		IsPlaceholderTitle: true,
		CreatedAt:          1,
		UpdatedAt:          1,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := o.Start(t.Context(), "send", Command{
		Scope: Scope{ConversationID: "conv-title", Version: fmt.Sprintf("%d", ver)},
		Text:  longUser,
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conv, _, err := store.Read(t.Context(), "conv-title")
		if err == nil && !conv.IsPlaceholderTitle {
			if conv.Title != "HTML自我介绍" {
				t.Fatalf("expected sanitized title %q, got %q", "HTML自我介绍", conv.Title)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	conv, _, err := store.Read(t.Context(), "conv-title")
	if err != nil || conv.IsPlaceholderTitle || conv.Title != "HTML自我介绍" {
		t.Fatalf("auto-title did not settle to sanitized value: conv=%+v err=%v", conv, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) < 2 {
		t.Fatalf("expected at least 2 requests (chat + title), got %d", len(requests))
	}
	titleReq := requests[1]
	if gotEffort, _ := titleReq["reasoning_effort"].(string); gotEffort != "none" {
		t.Fatalf("expected title request reasoning_effort=\"none\" (Effort: Off), got %q", gotEffort)
	}
	msgs, _ := titleReq["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatalf("expected title request messages, got %+v", titleReq)
	}
	msgObj, _ := msgs[len(msgs)-1].(map[string]any)
	promptText, _ := msgObj["content"].(string)
	if !strings.Contains(promptText, "用户："+strings.Repeat("问", maxTitlePromptSnippetRunes)+"\n回答："+strings.Repeat("答", maxTitlePromptSnippetRunes)) {
		t.Fatalf("title prompt did not truncate user and answer snippets to %d runes", maxTitlePromptSnippetRunes)
	}
	if strings.Contains(promptText, strings.Repeat("问", maxTitlePromptSnippetRunes+1)) || strings.Contains(promptText, strings.Repeat("答", maxTitlePromptSnippetRunes+1)) {
		t.Fatalf("title prompt leaked untruncated content beyond %d runes", maxTitlePromptSnippetRunes)
	}
}

func ioNopCloserString(s string) *stringReadCloser {
	return &stringReadCloser{Reader: strings.NewReader(s)}
}

type stringReadCloser struct {
	*strings.Reader
}

func (s *stringReadCloser) Close() error { return nil }
