//go:build !windows

package desktop

import (
	"context"
	"runtime"

	"cpa-quota-mygo/internal/core/app"

	"github.com/egoist/mygo"
)

type otherManager struct {
	tp desktopTouchpoints
}

func NewManager() TrayManager { return &otherManager{} }

func (m *otherManager) Attach(cb HostCallbacks) (bool, bool) {
	if !mygo.App.IsReady() {
		return false, false
	}
	if cb.Quit == nil {
		cb.Quit = mygo.App.Quit
	}
	m.tp.ctrl = trayController{cb: cb}
	menu := m.tp.buildTrayMenu()

	opts := mygo.TrayOptions{
		ID:             "cpa-quota-desktop",
		ToolTip:        "CPA Quota",
		Icon:           trayIcon(),
		IconIsTemplate: runtime.GOOS == "darwin",
	}
	// On macOS, omitting Menu lets left-click open the 328px NSPopover flyout
	// while right-click opens the context menu. On Linux StatusNotifierItem,
	// setting Menu allows single-click to open the menu with the flyout entry.
	if runtime.GOOS != "darwin" {
		opts.Menu = menu
	}

	t, err := mygo.NewTray(opts)
	notify := mygo.NotificationsSupported()
	if err != nil {
		m.tp.initTouchpoints(cb, nil)
		return false, notify
	}

	m.tp.initTouchpoints(cb, t)
	if runtime.GOOS == "darwin" {
		t.OnClick(m.tp.ToggleFlyout)
		t.OnRightClick(func() {
			t.SetMenu(menu)
			t.PopUpMenu()
			t.SetMenu(nil)
		})
	}
	return true, notify
}

func (m *otherManager) Notify(ctx context.Context, n app.LocalNotice) string {
	return m.tp.notify(ctx, n)
}
