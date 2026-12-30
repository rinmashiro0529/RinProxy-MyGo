package bridge

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/platform/preview"
)

func TestPreviewUnauthorized(t *testing.T) {
	s := reflect.ValueOf(PreviewService{caller: func(context.Context) uintptr { return 0 }})
	for i := 0; i < s.NumMethod(); i++ {
		m := s.Method(i)
		t.Run(s.Type().Method(i).Name, func(t *testing.T) {
			args := []reflect.Value{reflect.ValueOf(t.Context())}
			for j := 1; j < m.Type().NumIn(); j++ {
				args = append(args, reflect.Zero(m.Type().In(j)))
			}
			out := m.Call(args)
			err, _ := out[len(out)-1].Interface().(error)
			if !errors.Is(err, errCaller) {
				t.Fatal(err)
			}
		})
	}
}

type previewFixture struct {
	t   *testing.T
	ops []string
}

func (f *previewFixture) ReadArtifact(c, m string, i int) (chat.ArtifactBlock, error) {
	if c != "conv" || m != "msg" || i != 2 {
		f.t.Fatal(c, m, i)
	}
	return chat.ArtifactBlock{Kind: "svg", Title: "from DB", Code: "<svg/>"}, nil
}
func (f *previewFixture) Open(w uintptr, k, title, source, mode, theme string, b preview.Bounds) (preview.State, error) {
	if w != 9 || k != "svg" || title != "from DB" || source != "<svg/>" || mode != "docked" || theme != "light" {
		f.t.Fatal("incorrect authoritative open")
	}
	return preview.State{Open: true}, nil
}
func (f *previewFixture) Change(k, v string, n float64, b preview.Bounds) (preview.State, error) {
	f.ops = append(f.ops, k)
	return preview.State{}, nil
}
func (f *previewFixture) Export(context.Context, func(string) (string, error)) error {
	f.ops = append(f.ops, "export")
	return nil
}
func (f *previewFixture) Close() error { f.ops = append(f.ops, "close"); return nil }
func (f *previewFixture) Watch() (preview.State, <-chan struct{}, <-chan struct{}) {
	return preview.State{Kind: "svg"}, nil, nil
}
func TestPreviewAuthorized(t *testing.T) {
	f := &previewFixture{t: t}
	s := PreviewService{func(context.Context) uintptr { return 9 }, f, f, nil, func() error { return nil }}
	ctx := t.Context()
	if v, err := s.Capabilities(ctx); err != nil || !v.Supported || v.Reason != "" {
		t.Fatal(v, err)
	}
	if v, err := s.Open(ctx, PreviewOpen{"conv", "msg", 2, "docked", "light", preview.Bounds{}}); err != nil || !v.Open {
		t.Fatal(v, err)
	}
	s.SetDockedBounds(ctx, preview.Bounds{})
	s.SetMode(ctx, "standalone")
	s.SetNetworkMode(ctx, "offline")
	s.SetViewport(ctx, "fit")
	s.SetZoom(ctx, 1)
	s.SetTheme(ctx, "dark")
	s.Reload(ctx)
	s.OpenDevTools(ctx)
	s.Export(ctx)
	s.Close(ctx)
	if !reflect.DeepEqual(f.ops, []string{"bounds", "mode", "network", "viewport", "zoom", "theme", "reload", "devtools", "export", "close"}) {
		t.Fatal(f.ops)
	}
	if v, err := s.GetState(ctx); err != nil || v.Kind != "svg" {
		t.Fatal(v, err)
	}
	if err := s.WatchState(ctx, nil); err == nil || errors.Is(err, errCaller) {
		t.Fatal(err)
	}
}

func TestPreviewUnavailable(t *testing.T) {
	missing := errors.New("missing preview/mermaid.min.js")
	s := PreviewService{caller: func(context.Context) uintptr { return 9 }, availability: func() error { return missing }}
	if v, err := s.Capabilities(t.Context()); err != nil || v.Supported || v.Reason != missing.Error() {
		t.Fatal(v, err)
	}
	if _, err := s.Open(t.Context(), PreviewOpen{}); !errors.Is(err, preview.ErrUnavailable) || !errors.Is(err, missing) {
		t.Fatal(err)
	}
}
