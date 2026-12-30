package preview

import "testing"

type mockPreviewProcess struct {
	sent []command
	done chan struct{}
}

func (p *mockPreviewProcess) send(c command) error {
	p.sent = append(p.sent, c)
	return nil
}
func (p *mockPreviewProcess) close() error {
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	return nil
}
func (p *mockPreviewProcess) doneChan() <-chan struct{} { return p.done }

func TestManagerSuspendVisibility(t *testing.T) {
	var nilMgr *Manager
	nilMgr.SuspendVisibility()()

	m := NewManager(nil)
	// Not open -> no-op closure.
	m.SuspendVisibility()()

	proc := &mockPreviewProcess{done: make(chan struct{})}
	m.p = proc
	m.doc = document{
		Owner: 1,
		State: State{
			Open:        true,
			Kind:        "html",
			Mode:        "docked",
			Theme:       "dark",
			Viewport:    "fit",
			NetworkMode: "offline",
			Zoom:        1,
			Bounds:      Bounds{X: 10, Y: 20, Width: 400, Height: 300, DPR: 1.5, Visible: true},
		},
	}

	resume := m.SuspendVisibility()
	if len(proc.sent) != 1 || proc.sent[0].Action != "bounds" || proc.sent[0].State.Bounds.Visible {
		t.Fatalf("expected hidden bounds command on suspend, got %+v", proc.sent)
	}
	st, _, _ := m.Watch()
	if st.Bounds.Visible {
		t.Fatal("expected manager state visible=false while suspended")
	}

	resume()
	resume() // idempotent second call
	if len(proc.sent) != 2 || proc.sent[1].Action != "bounds" || !proc.sent[1].State.Bounds.Visible {
		t.Fatalf("expected single restore bounds command on resume, got %+v", proc.sent)
	}
	st, _, _ = m.Watch()
	if !st.Bounds.Visible {
		t.Fatal("expected manager state visible=true after resume")
	}
}
