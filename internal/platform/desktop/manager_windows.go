package desktop

import (
	"context"

	"cpa-quota-mygo/internal/core/app"

	"github.com/egoist/mygo"
)

type windowsManager struct {
	tp desktopTouchpoints
}

func NewManager() TrayManager { return &windowsManager{} }

func (m *windowsManager) Attach(cb HostCallbacks) (bool, bool) {
	if !mygo.App.IsReady() {
		return false, false
	}
	if cb.Quit == nil {
		cb.Quit = mygo.App.Quit
	}
	m.tp.ctrl = trayController{cb: cb}
	menu := m.tp.buildTrayMenu()

	// A named, non-temporary MyGo tray is restored on TaskbarCreated by
	// its Windows backend. Do not run the destructive M0 icon probe here.
	t, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "cpa-quota-desktop",
		ToolTip: "CPA Quota",
		Menu:    menu,
		Icon:    trayIcon(),
	})
	notify := mygo.NotificationsSupported()
	if err != nil {
		m.tp.initTouchpoints(cb, nil)
		return false, notify
	}
	// v0.10.0 marks NIM_ADD complete without checking its BOOL. Only
	// report trayAvailable after the shell confirms a real icon rectangle.
	if r := t.Bounds(); r.Width <= 0 || r.Height <= 0 {
		t.Destroy()
		m.tp.initTouchpoints(cb, nil)
		return false, notify
	}

	m.tp.initTouchpoints(cb, t)
	t.OnClick(m.tp.ToggleFlyout)
	return true, notify
}

func (m *windowsManager) Notify(ctx context.Context, n app.LocalNotice) string {
	return m.tp.notify(ctx, n)
}
