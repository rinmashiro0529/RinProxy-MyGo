package desktop

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"cpa-quota-mygo/internal/core/app"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

//go:embed tray_icon.png
var embeddedTrayIcon []byte

func trayIcon() []byte {
	return embeddedTrayIcon
}

// HostCallbacks binds system tray, notification, native 328px TrayFlyout, and
// Alt+Space Command Launcher actions to HostShell lifecycle hooks without
// intercepting or vetoing main window destruction.
type HostCallbacks struct {
	// Preserved core HostShell lifecycle callbacks.
	EnsureWindow func()
	CloseWindow  func()
	Navigate     func(string)
	Quit         func()

	// Optional graceful drain shutdown hook (Zone ④ falls back to Quit if nil).
	DrainAndQuit func()
	// Optional Studio launcher hook (Zone ① falls back to Navigate+EnsureWindow).
	OpenStudio func()

	// Optional 328px TrayFlyout callbacks (U18b zero hidden polling).
	ReadFlyoutSnapshot       func() FlyoutSnapshot
	ReadPrivacyShield        func() bool
	SubscribeFlyoutChanges   func(onChange func()) (unsubscribe func())
	TogglePrivacyShield      func(enabled bool) (bool, error)
	TripRunawayThread        func(threadID string) error
	GrantMCPWriteLease       func(ttl time.Duration) error
	SetFlightRecorderEnabled func(enabled bool) (bool, error)
	ShredFlightRecorder      func() error

	// Optional Alt+Space Command Launcher callbacks.
	LauncherShortcut      string
	ListLauncherItems     func() []LauncherItem
	ExecuteLauncherItem   func(item LauncherItem) error
	ConfirmHighRiskAction func(item LauncherItem) (bool, error)
	ReadClipboardExplicit func() (ClipboardPayload, error)
	CommitStudioHandoff   func(draft StudioHandoffDraft) error
}

// Attach runs on WhenReady. If no usable tray exists it reports
// trayAvailable == false so HostShell quits cleanly when the window closes.
type TrayManager interface {
	Attach(HostCallbacks) (trayAvailable, notificationsAvailable bool)
	Notify(context.Context, app.LocalNotice) string
}

type trayController struct {
	cb HostCallbacks
}

func (c trayController) ensureWindow() {
	if c.cb.EnsureWindow != nil {
		c.cb.EnsureWindow()
	}
}

func (c trayController) closeWindow() {
	if c.cb.CloseWindow != nil {
		c.cb.CloseWindow()
	}
}

func (c trayController) navigate(raw string) {
	if c.cb.Navigate != nil {
		c.cb.Navigate(raw)
	}
}

func (c trayController) quit() {
	if c.cb.Quit != nil {
		c.cb.Quit()
	}
}

func (c trayController) drainAndQuit() {
	if c.cb.DrainAndQuit != nil {
		c.cb.DrainAndQuit()
		return
	}
	c.quit()
}

func (c trayController) openStudio() {
	if c.cb.OpenStudio != nil {
		c.cb.OpenStudio()
		return
	}
	c.navigate("cpaquota://open?workspace=chat")
	c.ensureWindow()
}

// desktopTouchpoints owns the live mygo TrayFlyout, Alt+Space Command Launcher,
// global shortcut binding, and notification lifecycle shared across platforms.
type desktopTouchpoints struct {
	mu                 sync.Mutex
	quitting           atomic.Bool
	shutdownDone       atomic.Bool
	ctrl               trayController
	cb                 HostCallbacks
	tray               *mygo.Tray
	flyoutModel        *FlyoutModel
	flyoutWin          *mygo.Window
	launcherModel      *LauncherModel
	launcherWin        *mygo.Window
	shortcutKey        string
	shortcutRegistered bool

	send sync.Mutex
	last *mygo.Notification
}

func (tp *desktopTouchpoints) prepareQuit() {
	tp.quitting.Store(true)
}

func (tp *desktopTouchpoints) quitAndDrain() {
	tp.prepareQuit()
	tp.ctrl.drainAndQuit()
}

func (tp *desktopTouchpoints) shouldPreventWindowClose() bool {
	return !tp.quitting.Load()
}

func (tp *desktopTouchpoints) trayMenuItems() []*mygo.MenuItem {
	item := func(id, label string, f func()) *mygo.MenuItem {
		return &mygo.MenuItem{ID: id, Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { f() }}
	}
	return []*mygo.MenuItem{
		item("desktop-flyout", "打开状态面板", tp.ToggleFlyout),
		item("desktop-launcher", "快捷面板 (Alt+Space)", tp.ToggleLauncher),
		item("desktop-studio", "打开对话", tp.ctrl.openStudio),
		item("desktop-show", "显示主窗口", tp.ctrl.ensureWindow),
		item("desktop-quit", "退出 CPA Quota", tp.quitAndDrain),
	}
}

func (tp *desktopTouchpoints) buildTrayMenu() *mygo.Menu {
	return mygo.NewMenu(tp.trayMenuItems())
}

func (tp *desktopTouchpoints) initTouchpoints(cb HostCallbacks, tray *mygo.Tray) {
	if cb.ReadClipboardExplicit == nil {
		cb.ReadClipboardExplicit = readOSClipboardExplicit
	}
	rawDrain := cb.DrainAndQuit
	rawQuit := cb.Quit
	if rawDrain != nil {
		cb.DrainAndQuit = func() {
			tp.prepareQuit()
			rawDrain()
		}
	}
	if rawQuit != nil {
		cb.Quit = func() {
			tp.prepareQuit()
			rawQuit()
		}
	}

	tp.mu.Lock()
	tp.cb = cb
	tp.ctrl = trayController{cb: cb}
	tp.tray = tray
	tp.flyoutModel = NewFlyoutModel(cb)
	tp.launcherModel = NewLauncherModel(cb)
	tp.mu.Unlock()

	if tray != nil {
		tp.ensureFlyoutWindow()
	}
	tp.ensureLauncherWindow()

	acc := strings.TrimSpace(cb.LauncherShortcut)
	if acc == "" {
		acc = DefaultLauncherShortcut
	}
	// Gracefully degrade without fatal error if Alt+Space is unavailable/occupied.
	err := mygo.GlobalShortcut.RegisterWith(acc, mygo.GlobalShortcutOptions{
		Description: "CPA Quota 快捷面板",
	}, tp.ToggleLauncher)
	tp.mu.Lock()
	tp.shortcutKey = acc
	tp.shortcutRegistered = err == nil
	tp.mu.Unlock()

	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		tp.prepareQuit()
	})
	mygo.App.OnQuitCanceled(func() {
		if !tp.shutdownDone.Load() {
			tp.quitting.Store(false)
		}
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		tp.shutdown()
	})
}

func (tp *desktopTouchpoints) ensureFlyoutWindow() *mygo.Window {
	tp.mu.Lock()
	if tp.quitting.Load() || tp.tray == nil || tp.flyoutModel == nil {
		tp.mu.Unlock()
		return nil
	}
	if tp.flyoutWin != nil && !tp.flyoutWin.IsDestroyed() {
		w := tp.flyoutWin
		tp.mu.Unlock()
		return w
	}
	tray := tp.tray
	model := tp.flyoutModel
	tp.mu.Unlock()

	w := mygo.NewFlyout(FlyoutWindowOptions(tray, ui.View(model.View)))
	model.SetWindowHooks(
		func() {
			if !w.IsDestroyed() && w.IsVisible() {
				w.Invalidate()
			}
		},
		func() {
			if !w.IsDestroyed() {
				w.Hide()
			}
		},
	)
	w.OnShow(func() { model.OnShow() })
	w.OnHide(func() { model.OnHide() })
	w.OnClose(func(e *mygo.CloseEvent) {
		if !tp.shouldPreventWindowClose() {
			model.OnHide()
			return
		}
		e.PreventDefault()
		w.Hide()
	})
	w.OnClosed(func() {
		model.OnHide()
		tp.mu.Lock()
		if tp.flyoutWin == w {
			tp.flyoutWin = nil
		}
		tp.mu.Unlock()
	})

	tp.mu.Lock()
	tp.flyoutWin = w
	tp.mu.Unlock()
	return w
}

func (tp *desktopTouchpoints) ensureLauncherWindow() *mygo.Window {
	tp.mu.Lock()
	if tp.quitting.Load() || tp.launcherModel == nil {
		tp.mu.Unlock()
		return nil
	}
	if tp.launcherWin != nil && !tp.launcherWin.IsDestroyed() {
		w := tp.launcherWin
		tp.mu.Unlock()
		return w
	}
	model := tp.launcherModel
	tp.mu.Unlock()

	w := mygo.NewWindow(LauncherWindowOptions(ui.View(model.View)))
	model.SetWindowHooks(
		func() {
			if !w.IsDestroyed() {
				w.Invalidate()
			}
		},
		func() {
			if !w.IsDestroyed() {
				w.Hide()
			}
		},
		func() {
			if !w.IsDestroyed() {
				w.Show()
				w.Focus()
			}
		},
	)
	w.OnShow(func() { model.OnShow() })
	w.OnHide(func() { model.OnHide() })
	w.OnBlur(func() { model.OnBlur() })
	w.OnClose(func(e *mygo.CloseEvent) {
		if !tp.shouldPreventWindowClose() {
			model.OnHide()
			return
		}
		e.PreventDefault()
		w.Hide()
	})
	w.OnClosed(func() {
		model.OnHide()
		tp.mu.Lock()
		if tp.launcherWin == w {
			tp.launcherWin = nil
		}
		tp.mu.Unlock()
	})

	tp.mu.Lock()
	tp.launcherWin = w
	tp.mu.Unlock()
	return w
}

// ToggleFlyout opens or hides the 328px native Tray Dashboard with 0ms wake.
func (tp *desktopTouchpoints) ToggleFlyout() {
	if tp.quitting.Load() {
		return
	}
	w := tp.ensureFlyoutWindow()
	if w == nil {
		tp.ctrl.ensureWindow()
		return
	}
	if w.IsVisible() {
		w.Hide()
		return
	}
	w.Show()
}

// ToggleLauncher opens or hides the 620x320 frameless Command Launcher panel.
func (tp *desktopTouchpoints) ToggleLauncher() {
	if tp.quitting.Load() {
		return
	}
	w := tp.ensureLauncherWindow()
	if w == nil {
		return
	}
	if w.IsVisible() {
		w.Hide()
		return
	}
	w.Center()
	w.Show()
	w.Focus()
}

func (tp *desktopTouchpoints) shutdown() {
	tp.quitting.Store(true)
	if !tp.shutdownDone.CompareAndSwap(false, true) {
		return
	}
	tp.mu.Lock()
	acc := tp.shortcutKey
	bound := tp.shortcutRegistered
	tp.shortcutRegistered = false
	fm := tp.flyoutModel
	fw := tp.flyoutWin
	tp.flyoutWin = nil
	lm := tp.launcherModel
	lw := tp.launcherWin
	tp.launcherWin = nil
	tray := tp.tray
	tp.tray = nil
	tp.mu.Unlock()

	if bound && acc != "" {
		mygo.GlobalShortcut.Unregister(acc)
	}
	if fm != nil {
		fm.OnHide()
	}
	if lm != nil {
		lm.OnHide()
	}
	if fw != nil && !fw.IsDestroyed() {
		fw.Destroy()
	}
	if lw != nil && !lw.IsDestroyed() {
		lw.Destroy()
	}
	if tray != nil {
		tray.Destroy()
	}
}

func (tp *desktopTouchpoints) notify(ctx context.Context, n app.LocalNotice) string {
	if !mygo.App.IsReady() {
		return "unavailable"
	}
	if !tp.send.TryLock() {
		return "unavailable"
	}
	defer tp.send.Unlock()
	if tp.last != nil {
		tp.last.Close()
		tp.last = nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	note := mygo.NewNotification(mygo.NotificationOptions{ID: n.ID(), Title: n.Title(), Body: n.Body(), Silent: true})
	note.OnClick(func() { tp.ctrl.navigate(n.NavigationURL()) })
	if err := note.ShowContext(ctx); err != nil {
		if errors.Is(err, mygo.ErrNotificationsDenied) {
			return "notificationDenied"
		}
		return "unavailable"
	}
	tp.last = note
	return "submitted"
}

// readOSClipboardExplicit is invoked ONLY when the user explicitly triggers
// clipboard attachment in '?' mode. It never runs in the background.
func readOSClipboardExplicit() (ClipboardPayload, error) {
	if !mygo.App.IsReady() {
		return ClipboardPayload{}, ErrClipboardEmpty
	}
	if txt := strings.TrimSpace(mygo.Clipboard.ReadText()); txt != "" {
		return ClipboardPayload{
			Kind:            "text",
			Text:            txt,
			RedactedPreview: RedactClipboardPreview(txt),
		}, nil
	}
	if img := mygo.Clipboard.ReadImage(); len(img) > 0 {
		kb := max(1, (len(img)+512)/1024)
		summary := fmt.Sprintf("剪贴板截图 (%d KB)", kb)
		return ClipboardPayload{
			Kind:            "screenshot",
			ImageBytes:      len(img),
			ImageSummary:    summary,
			RedactedPreview: summary,
		}, nil
	}
	return ClipboardPayload{}, ErrClipboardEmpty
}
