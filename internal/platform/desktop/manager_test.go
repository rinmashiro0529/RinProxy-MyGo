package desktop

import (
	"context"
	"testing"

	"cpa-quota-mygo/internal/core/app"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestTrayControllerDispatchesHostLifecycleWithoutCloseVeto(t *testing.T) {
	var ensured, closed, quit int
	var lastRoute string

	ctrl := trayController{
		cb: HostCallbacks{
			EnsureWindow: func() { ensured++ },
			CloseWindow:  func() { closed++ },
			Navigate:     func(raw string) { lastRoute = raw },
			Quit:         func() { quit++ },
		},
	}

	ctrl.ensureWindow()
	ctrl.closeWindow()
	ctrl.ensureWindow()
	ctrl.navigate("cpaquota://open?workspace=quotas")
	ctrl.quit()

	if ensured != 2 || closed != 1 || quit != 1 || lastRoute != "cpaquota://open?workspace=quotas" {
		t.Fatalf("unexpected callback counts: ensured=%d closed=%d quit=%d route=%q", ensured, closed, quit, lastRoute)
	}

	// Zero HostCallbacks must remain nil-safe.
	var empty trayController
	empty.ensureWindow()
	empty.closeWindow()
	empty.navigate("cpaquota://open?workspace=chat")
	empty.quit()
	empty.drainAndQuit()
	empty.openStudio()
}

func TestTrayControllerDrainAndStudioFallbacks(t *testing.T) {
	var drained, quit, studio, ensured int
	var lastRoute string

	// Fallback path: DrainAndQuit nil -> falls back to Quit; OpenStudio nil -> Navigate(chat)+EnsureWindow.
	fallback := trayController{
		cb: HostCallbacks{
			EnsureWindow: func() { ensured++ },
			Navigate:     func(raw string) { lastRoute = raw },
			Quit:         func() { quit++ },
		},
	}
	fallback.openStudio()
	fallback.drainAndQuit()
	if ensured != 1 || lastRoute != "cpaquota://open?workspace=chat" || quit != 1 {
		t.Fatalf("fallback failed: ensured=%d route=%q quit=%d", ensured, lastRoute, quit)
	}

	// Explicit path: DrainAndQuit and OpenStudio take precedence.
	explicit := trayController{
		cb: HostCallbacks{
			DrainAndQuit: func() { drained++ },
			OpenStudio:   func() { studio++ },
			Quit:         func() { quit++ },
		},
	}
	explicit.openStudio()
	explicit.drainAndQuit()
	if studio != 1 || drained != 1 || quit != 1 {
		t.Fatalf("explicit callbacks failed: studio=%d drained=%d quit=%d", studio, drained, quit)
	}
}

func TestTouchpointWindowOptionsAndHeadlessManagerSafety(t *testing.T) {
	flyoutContent := ui.View(func(*ui.Context) {})
	fopts := FlyoutWindowOptions(nil, flyoutContent)
	if fopts.Width != 328 || fopts.MinWidth != 328 || fopts.MaxWidth != 328 {
		t.Fatalf("unexpected flyout width constraints: %+v", fopts)
	}
	if fopts.MinHeight != 180 || fopts.MaxHeight != 520 {
		t.Fatalf("unexpected flyout height constraints: %+v", fopts)
	}
	if !fopts.FitContent || !fopts.Focusable || !fopts.Popover || !fopts.Hidden || fopts.Vibrancy != mygo.VibrancyPopover || fopts.Content == nil {
		t.Fatalf("unexpected flyout flags: %+v", fopts)
	}

	launcherContent := ui.View(func(*ui.Context) {})
	lopts := LauncherWindowOptions(launcherContent)
	if lopts.Width != 620 || lopts.Height != 320 || !lopts.Frameless || !lopts.Transparent || !lopts.Panel || !lopts.Hidden || lopts.Content == nil {
		t.Fatalf("unexpected launcher options: %+v", lopts)
	}

	// Headless manager (mygo.App not running) must degrade cleanly without panicking.
	mgr := NewManager()
	trayOK, notifyOK := mgr.Attach(HostCallbacks{})
	if trayOK || notifyOK {
		t.Fatalf("expected headless Attach to report (false, false), got (%v, %v)", trayOK, notifyOK)
	}
	if got := mgr.Notify(context.Background(), app.LocalNotice{}); got != "unavailable" {
		t.Fatalf("expected headless Notify to return unavailable, got %q", got)
	}
}

func TestTrayMenuUsesPlainChineseLabels(t *testing.T) {
	var tp desktopTouchpoints
	items := tp.trayMenuItems()
	want := []struct {
		id    string
		label string
	}{
		{"desktop-flyout", "打开状态面板"},
		{"desktop-launcher", "快捷面板 (Alt+Space)"},
		{"desktop-studio", "打开对话"},
		{"desktop-show", "显示主窗口"},
		{"desktop-quit", "退出 CPA Quota"},
	}
	if len(items) != len(want) {
		t.Fatalf("expected %d tray menu items, got %d", len(want), len(items))
	}
	for i, w := range want {
		if items[i].ID != w.id || items[i].Label != w.label {
			t.Fatalf("tray menu item[%d] = (%q, %q), want (%q, %q)", i, items[i].ID, items[i].Label, w.id, w.label)
		}
	}
}

func TestTrayQuitDisablesPersistentWindowCloseVetoBeforeShutdown(t *testing.T) {
	var drainCalls int
	var tp desktopTouchpoints
	tp.ctrl = trayController{
		cb: HostCallbacks{
			DrainAndQuit: func() {
				// When App.Quit() closes flyoutWin and launcherWin inside prepareQuit()
				// (prior to OnWillQuit), shouldPreventWindowClose MUST already be false!
				if tp.shouldPreventWindowClose() {
					t.Fatal("expected shouldPreventWindowClose() == false before App.Quit closes hidden touchpoint windows")
				}
				drainCalls++
			},
		},
	}

	if !tp.shouldPreventWindowClose() {
		t.Fatal("expected hidden touchpoint windows to hide-on-close while app is not quitting")
	}

	items := tp.trayMenuItems()
	quitItem := items[len(items)-1]
	if quitItem.ID != "desktop-quit" || quitItem.Click == nil {
		t.Fatalf("unexpected desktop-quit menu item: %+v", quitItem)
	}
	quitItem.Click(quitItem, nil)

	if drainCalls != 1 {
		t.Fatalf("expected DrainAndQuit to fire once on tray quit click, got %d", drainCalls)
	}
	if tp.shouldPreventWindowClose() {
		t.Fatal("expected shouldPreventWindowClose() == false after quit triggered")
	}

	// Verify shutdown() still runs its cleanup pass even after prepareQuit() marked quitting=true.
	if tp.shutdownDone.Load() {
		t.Fatal("expected shutdownDone == false prior to OnWillQuit shutdown()")
	}
	tp.shutdown()
	if !tp.shutdownDone.Load() {
		t.Fatal("expected shutdownDone == true after shutdown() executes")
	}
}
