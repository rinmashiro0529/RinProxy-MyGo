package app

import (
	"bytes"
	"cpa-quota-mygo/internal/core/storage"
	"os"
	"testing"
)

func TestMarkdownGolden(t *testing.T) {
	want, e := os.ReadFile("../../../testdata/chat/export-v1.md")
	if e != nil {
		t.Fatal(e)
	}
	got := renderMarkdown(storage.Conversation{Title: "导出测试"}, []storage.Message{{Role: "user", CreatedAt: 1000, Progress: storage.Progress{DisplayText: "看图"}, Attachments: []storage.Attachment{{}, {}}}, {Role: "assistant", CreatedAt: 2000, Progress: storage.Progress{DisplayText: "答复", Reasoning: "第一行\n第二行"}, SearchSources: []storage.Source{{Title: "示例", URL: "https://example.invalid/"}}}})
	if !bytes.Equal(got, bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
		t.Fatalf("export mismatch:\n%s", got)
	}
}
