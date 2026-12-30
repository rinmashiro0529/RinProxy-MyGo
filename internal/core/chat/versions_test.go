package chat

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/storage"
	_ "modernc.org/sqlite"
)

func TestRegenerateSelectThenSendUsesOnlySelectedVersion(t *testing.T) {
	ctx := t.Context()
	db, err := storage.Open(ctx, t.TempDir(), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	bodies := make(chan string, 5)
	replies := make(chan string, 5)
	wire := trip(func(r *http.Request) (*http.Response, error) {
		body, e := io.ReadAll(r.Body)
		if e != nil {
			return nil, e
		}
		bodies <- string(body)
		select {
		case text := <-replies:
			return response(200, fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", text)), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	o := NewOrchestrator(db, nil, NewEngine(wire), nil, wire, nil)
	defer o.Close()
	server, err := domain.NewCPAServer("https://mock.invalid")
	if err != nil {
		t.Fatal(err)
	}
	o.credentials = connection.InferenceCredentials{Server: server, Lifetime: ctx, Epoch: "1"}
	o.b = binding(t, o.engine, server.Identifier(), 1)
	o.selected = Model{ID: "fixture"}
	o.effort = Automatic
	const rules = " rules with spacing \n"
	const id = "c"
	v, err := db.Create(ctx, storage.Conversation{ID: id, Title: "fixed", SystemPrompt: rules})
	if err != nil {
		t.Fatal(err)
	}
	read := func() ([]storage.Message, map[string][]storage.ReplyVersion) {
		t.Helper()
		c, m, versions, e := db.ReadWithVersions(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		v = c.Version
		if c.SystemPrompt != rules {
			t.Fatal("changed system prompt")
		}
		return m, versions
	}
	run := func(mode, mid, q string) {
		t.Helper()
		d, e := o.Start(ctx, mode, Command{Scope: Scope{id, strconv.FormatInt(v, 10)}, MessageID: mid, Text: q})
		if e == nil && d.ConfirmationID != "" {
			_, e = o.Confirm(ctx, id, d.ConfirmationID)
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	run("send", "", "question")
	<-bodies
	read()
	v, err = o.SetWebSearch(ctx, id, v, true)
	if err != nil {
		t.Fatal(err)
	}
	replies <- "originalanswer"
	o.wg.Wait()
	ms, _ := read()
	first := ms[1].ID
	if ms[1].SearchStatus != "" {
		t.Fatal(ms[1])
	}
	run("regenerate", first, "")
	<-bodies
	ms, versions := read()
	if len(versions[ms[0].ID]) != 1 || ms[1].VersionIndex != 2 || ms[1].SearchStatus != "searchNotConfigured" {
		t.Fatal(ms, versions)
	}
	if _, e := o.SelectReplyVersion(ctx, id, v, first); !errors.Is(e, ErrBusy) {
		t.Fatal(e)
	}
	replies <- "discardedanswer"
	o.wg.Wait()
	ms, _ = read()
	second := ms[1].ID
	v, err = o.SelectReplyVersion(ctx, id, v, first)
	if err != nil {
		t.Fatal(err)
	}
	run("regenerate", first, "")
	<-bodies
	replies <- "thirdanswer"
	o.wg.Wait()
	ms, versions = read()
	if ms[1].VersionIndex != 3 || len(versions[ms[0].ID]) != 2 || versions[ms[0].ID][1].ID != second {
		t.Fatal(ms, versions)
	}
	v, err = o.SelectReplyVersion(ctx, id, v, first)
	if err != nil {
		t.Fatal(err)
	}
	run("send", "", "next")
	body := <-bodies
	replies <- "nextanswer"
	o.wg.Wait()
	if !strings.Contains(body, "originalanswer") || strings.Contains(body, "discardedanswer") || strings.Contains(body, "thirdanswer") {
		t.Fatal("wrong prompt history", body)
	}
}
