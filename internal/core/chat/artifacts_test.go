package chat

import (
	"cpa-quota-mygo/internal/core/storage"
	"errors"
	"strings"
	"testing"
)

func TestArtifactIndex(t *testing.T) {
	text := "```go\r\n1\r\n```\r\n~~~~HTM\r\n~~~\r\n<h1>Wrong</h1><title> One &amp; Two </title>\r\n<button onclick = 'test()'></button>\r\n~~~~~ \r\n```svg\r\n<title>unfinished</title>"
	for _, i := range []int{-1, 0, 2, 3} {
		if _, err := artifactAt(text, i); !errors.Is(err, ErrArtifact) {
			t.Fatal(i, err)
		}
	}
	a, e := artifactAt(text, 1)
	if e != nil || a.Kind != "html" || a.Language != "htm" || a.Title != "One & Two" || a.LineCount != 3 || !a.HasScript || !strings.HasPrefix(a.Code, "~~~\n") {
		t.Fatal(a, e)
	}
}
func TestArtifactTitles(t *testing.T) {
	for _, v := range [][3]string{{"html", "<h1>Hello <b>World</b></h1>", "Hello World"}, {"html", "x", "HTML 预览"}, {"svg", "<title>" + strings.Repeat("字", 90) + "</title>", strings.Repeat("字", 80)}, {"svg", "<svg/>", "SVG 矢量图"}, {"mermaid", "%% comment\nsequenceDiagram\n", "sequenceDiagram"}, {"mermaid", "x", "Mermaid 图表"}} {
		if got := artifactTitle(v[0], v[1]); got != v[2] {
			t.Fatal(got, v[2])
		}
	}
}
func TestReadArtifactScope(t *testing.T) {
	ctx := t.Context()
	db, e := storage.Open(ctx, t.TempDir(), storage.Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	_, e = db.Create(ctx, storage.Conversation{ID: "first", Title: "first"}, storage.Entry{Message: storage.Message{ID: "m", Role: "user", Progress: storage.Progress{State: "completed", DisplayText: "~~~svg\n<svg/>\n~~~"}}})
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Create(ctx, storage.Conversation{ID: "other", Title: "other"})
	if e != nil {
		t.Fatal(e)
	}
	o := &Orchestrator{store: db}
	a, e := o.ReadArtifact("first", "m", 0)
	if e != nil || a.Code != "<svg/>" {
		t.Fatal(a, e)
	}
	if _, e := o.ReadArtifact("other", "m", 0); !errors.Is(e, ErrArtifact) {
		t.Fatal(e)
	}
}
