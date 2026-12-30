package bridge_test

import (
	"bytes"
	"cpa-quota-mygo/internal/bridge"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/platform/input"
	"encoding/binary"
	"encoding/json"
	"github.com/egoist/mygo"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestImageCommandsAndNativeExport(t *testing.T) {
	h := newChat(t, t.TempDir())
	h.connect(t, "fixture", false)
	dir := t.TempDir()
	now := time.Now()
	registry := input.NewImageRegistry(func() time.Time { return now })
	owner := uintptr(7)
	page := new(atomic.Pointer[mygo.Page])
	page.Store(new(mygo.Page))
	h.ctx = capCaller{t.Context(), page.Load()}
	paths := []string{}
	savePath := ""
	h.s = bridge.NewChatServiceWithDialogs(app.NewChatWorkspace(h.db, h.o), page, func() uintptr { return owner }, bridge.ChatDialogs{Open: func() ([]string, error) { return paths, nil }, Save: func(name string) (string, error) {
		if name != "fixed.md" {
			t.Fatal(name)
		}
		return savePath, nil
	}}, registry)
	file := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if e := os.WriteFile(p, data, 0600); e != nil {
			t.Fatal(e)
		}
		return p
	}
	var img bytes.Buffer
	if e := png.Encode(&img, image.NewGray(image.Rect(0, 0, 2, 1))); e != nil {
		t.Fatal(e)
	}
	valid := file("image.bin", img.Bytes())
	large := file("large.gif", nil)
	if err := os.Truncate(large, chat.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	header := append([]byte("GIF89a"), make([]byte, 7)...)
	binary.LittleEndian.PutUint16(header[6:], 10000)
	binary.LittleEndian.PutUint16(header[8:], 5000)
	bad := []string{file("spoof.png", []byte("not an image")), file("bad.png", img.Bytes()[:12]), file("large-dim.gif", header), large, valid}
	paths = bad
	pick := func(scope string) bridge.PickImagesResult {
		t.Helper()
		r, e := h.s.PickImages(h.ctx, scope)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(r)
		if strings.Contains(string(b), filepath.Base(dir)+`\\`) {
			t.Fatal("disclosed path")
		}
		return r
	}
	count := h.io.calls.Load()
	r := pick("")
	want := []string{"unsupportedType", "decodeFailed", "dimensionsTooLarge", "tooLarge", "tooMany"}
	if len(r.Accepted) != 0 || len(r.Rejected) != len(want) {
		t.Fatal(r)
	}
	for i, v := range want {
		if r.Rejected[i].Reason != v || r.Rejected[i].Name != filepath.Base(bad[i]) {
			t.Fatal(r.Rejected)
		}
	}
	if h.io.calls.Load() != count {
		t.Fatal("rejection reached inference")
	}
	paths = []string{valid}
	handle := func(scope string) string {
		t.Helper()
		v := pick(scope)
		if len(v.Accepted) != 1 || len(v.Rejected) != 0 || v.Accepted[0].Width != 2 || !strings.HasPrefix(v.Accepted[0].ThumbnailDataURL, "data:image/jpeg;base64,") {
			t.Fatal(v)
		}
		return v.Accepted[0].HandleID
	}
	draft := handle("")
	s := h.create(t, false, false)
	other := h.create(t, false, false)
	fail := func(s app.ChatSummary, ids ...string) {
		t.Helper()
		before := h.io.calls.Load()
		d, e := h.s.Send(h.ctx, chat.Command{Scope: scope(s), Attachments: ids})
		if e != chat.ErrInput || d.OperationID != "" || h.io.calls.Load() != before {
			t.Fatal(d, e)
		}
	}
	fail(other, draft)
	owner = 8
	fail(s, draft)
	owner = 7
	fail(s, draft, draft)
	fail(s, draft, "unknown")
	fail(s, draft, "a", "b", "c", "d")
	expired := handle(s.ID)
	h.connect(t, "next", false)
	fail(s, expired)
	expired = handle(s.ID)
	now = now.Add(2 * time.Minute)
	fail(s, expired)
	draft = handle("new")
	s = h.create(t, false, false)
	var sent []string
	for i := 0; i < 3; i++ {
		id := draft
		if i != 0 {
			gray := image.NewGray(image.Rect(0, 0, 2, 1))
			gray.SetGray(0, 0, color.Gray{Y: uint8(70 * i)})
			img.Reset()
			if e := png.Encode(&img, gray); e != nil {
				t.Fatal(e)
			}
			paths = []string{file("v.png", img.Bytes())}
			id = handle(s.ID)
		}
		d, e := h.s.Send(h.ctx, chat.Command{Scope: scope(s), Attachments: []string{id}})
		if e != nil || d.OperationID == "" {
			t.Fatal(d, e)
		}
		p := h.next(t)
		last := strings.LastIndex(p.body, "data:image/jpeg;base64,")
		if last < 0 {
			t.Fatal("missing image")
		}
		sent = append(sent, strings.SplitN(p.body[last:], `"`, 2)[0])
		p.chunk(t, "ok", 1)
		p.end(t)
		c := h.idle(t, s.ID)
		s = c.Summary
		msg := c.Messages[len(c.Messages)-2]
		for j := 0; j < 2; j++ {
			thumbs, e := h.s.GetMessageImageThumbnails(h.ctx, s.ID, msg.ID)
			if e != nil || len(thumbs) != 1 {
				t.Fatal(e, thumbs)
			}
		}
		if _, e := h.s.GetMessageImageThumbnails(h.ctx, other.ID, msg.ID); e == nil {
			t.Fatal("cross-conversation thumbnail")
		}
		fail(s, id)
	}
	h.send(t, s, "tail")
	p := h.next(t)
	if strings.Contains(p.body, sent[0]) || !strings.Contains(p.body, sent[1]) || !strings.Contains(p.body, sent[2]) || strings.Count(p.body, "data:image/jpeg;base64,") != 2 {
		t.Fatal("INV-023: expected two most recent image-bearing history messages")
	}
	p.chunk(t, "tail", 1)
	p.end(t)
	c := h.idle(t, s.ID)
	id := handle(s.ID)
	d, e := h.s.EditAndResend(h.ctx, chat.Command{Scope: scope(c.Summary), MessageID: c.Messages[0].ID, Text: "edited", Attachments: []string{id}})
	if e != nil || d.ConfirmationID == "" {
		t.Fatal(d, e)
	}
	owner = 8
	before := h.io.calls.Load()
	if _, e = h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); e != chat.ErrInput || h.io.calls.Load() != before {
		t.Fatal(e)
	}
	owner = 7
	d, e = h.s.EditAndResend(h.ctx, chat.Command{Scope: scope(c.Summary), MessageID: c.Messages[0].ID, Text: "edited", Attachments: []string{id}})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.s.Confirm(h.ctx, s.ID, d.ConfirmationID); e != nil {
		t.Fatal(e)
	}
	p = h.next(t)
	if !strings.Contains(p.body, sent[2]) || strings.Contains(p.body, sent[0]) {
		t.Fatal("edit did not replace image")
	}
	p.end(t)
	c = h.idle(t, s.ID)
	fail(c.Summary, id)
	for _, status := range []string{"cancelled", "saved", "failed"} {
		switch status {
		case "saved":
			savePath = filepath.Join(dir, "saved.md")
		case "failed":
			savePath = dir
		}
		r, e := h.s.ExportConversation(h.ctx, s.ID)
		if e != nil || r.Status != status || strings.Contains(r.ErrorCode, dir) {
			t.Fatal(r, e)
		}
		if status == "saved" {
			data, e := os.ReadFile(savePath)
			if e != nil || !bytes.Contains(data, []byte("[图片 ×1]")) || bytes.Contains(data, []byte("base64")) {
				t.Fatal("export", e)
			}
		}
	}
}
