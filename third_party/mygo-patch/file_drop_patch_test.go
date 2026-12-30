package mygo

import "testing"

func TestDisablePageFileDropBlocksRendererBroadcast(t *testing.T) {
	paths := []string{`C:\secrets\auth.json`, `D:\workspace\prompt.md`}

	t.Run("disabled_fires_go_listener_only_zero_renderer_messages", func(t *testing.T) {
		w := &Window{trusted: true}
		w.opts.DisablePageFileDrop = true

		var got *FileDropEvent
		w.OnFileDrop(func(ev *FileDropEvent) { got = ev })

		w.filesDropped(paths, 42, 84)
		if got == nil || len(got.Paths) != 2 || got.Paths[0] != paths[0] || got.X != 42 || got.Y != 84 {
			t.Fatalf("expected Go OnFileDrop listener to receive dropped files, got %+v", got)
		}
		w.outMu.Lock()
		queued := len(w.outbox) + len(w.held)
		w.outMu.Unlock()
		if queued != 0 {
			t.Fatalf("expected 0 messages queued to WebView when DisablePageFileDrop=true, got %d", queued)
		}
	})

	t.Run("enabled_by_default_enqueues_event_for_trusted_page", func(t *testing.T) {
		w := &Window{trusted: true}

		var got *FileDropEvent
		w.OnFileDrop(func(ev *FileDropEvent) { got = ev })

		w.filesDropped(paths, 10, 20)
		if got == nil || len(got.Paths) != 2 {
			t.Fatalf("expected Go OnFileDrop listener to fire, got %+v", got)
		}
		w.outMu.Lock()
		queued := len(w.outbox) + len(w.held)
		w.outMu.Unlock()
		if queued != 1 {
			t.Fatalf("expected 1 message held/queued for trusted page when DisablePageFileDrop=false, got %d", queued)
		}
	})
}
