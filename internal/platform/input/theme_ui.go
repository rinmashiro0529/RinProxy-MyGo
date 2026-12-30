package input

import (
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// HostConfig wires native mygo/ui modal dialogs to the live HostShell window
// session and preview window visibility suspension hook.
type HostConfig struct {
	// ResolveWindow validates owner against the live host window session.
	// It returns (win, true) when owner is the active main window HWND,
	// (nil, true) when owner is a dedicated host-level token while the main
	// window is closed, and (nil, false) for stale/unauthorized handles.
	ResolveWindow func(owner uintptr) (parent *mygo.Window, allowed bool)
	// SuspendVisibility temporarily hides any active owned popup preview window
	// while a modal security dialog is open, returning an idempotent restore fn.
	SuspendVisibility func() func()
}

var (
	hostMu        sync.RWMutex
	hostCfg       HostConfig
	activeDialogs sync.Map // owner uintptr -> struct{}
)

// ConfigureHost installs or updates the HostShell bridge hooks for native dialogs.
func ConfigureHost(cfg HostConfig) {
	hostMu.Lock()
	hostCfg = cfg
	hostMu.Unlock()
}

func resolveDialogHost(owner uintptr) (parent *mygo.Window, resume func(), ok bool) {
	if owner == 0 || !mygo.App.IsReady() {
		return nil, nil, false
	}
	hostMu.RLock()
	cfg := hostCfg
	hostMu.RUnlock()

	if cfg.ResolveWindow != nil {
		var allowed bool
		parent, allowed = cfg.ResolveWindow(owner)
		if !allowed {
			return nil, nil, false
		}
		if parent != nil && parent.IsDestroyed() {
			return nil, nil, false
		}
	}
	resume = func() {}
	if cfg.SuspendVisibility != nil {
		if fn := cfg.SuspendVisibility(); fn != nil {
			resume = fn
		}
	}
	return parent, resume, true
}

// DialogPalette exposes Design System 2.0 OKLCH semantic and elevation tokens
// shared across native GPU modal windows (theme_ui, secret, confirm, flyouts).
type DialogPalette struct {
	Well          ui.Color // L-1 --bg-well recessed code/diff well
	Canvas        ui.Color // L1 --bg-canvas
	Surface       ui.Color // L2 --bg-surface
	Raised        ui.Color // L2.5 --bg-raised
	BorderSubtle  ui.Color // 1px subtle border
	InkPrimary    ui.Color
	InkSecondary  ui.Color
	Accent        ui.Color // Terracotta primary brand action
	AccentHover   ui.Color
	AccentPressed ui.Color
	Healthy       ui.Color // 152 deg
	Active        ui.Color // 250 deg electric blue
	Cooldown      ui.Color // 285 deg indigo-violet
	Degraded      ui.Color // 75 deg amber warning
	Fatal         ui.Color // 22 deg danger
	FatalSoft     ui.Color
}

// Palette returns the Design System 2.0 OKLCH low-chroma palette (C <= 0.005 in dark).
func Palette(dark bool) DialogPalette {
	if dark {
		fatal := ui.Oklch(0.64, 0.19, 22)
		return DialogPalette{
			Well:          ui.Oklch(0.152, 0.003, 70),
			Canvas:        ui.Oklch(0.192, 0.004, 70),
			Surface:       ui.Oklch(0.220, 0.004, 70),
			Raised:        ui.Oklch(0.250, 0.004, 70),
			BorderSubtle:  ui.Oklch(0.305, 0.005, 70),
			InkPrimary:    ui.Oklch(0.945, 0.004, 75),
			InkSecondary:  ui.Oklch(0.715, 0.005, 75),
			Accent:        ui.Oklch(0.62, 0.145, 38),
			AccentHover:   ui.Oklch(0.66, 0.145, 38),
			AccentPressed: ui.Oklch(0.57, 0.145, 38),
			Healthy:       ui.Oklch(0.73, 0.14, 152),
			Active:        ui.Oklch(0.69, 0.15, 250),
			Cooldown:      ui.Oklch(0.71, 0.14, 285),
			Degraded:      ui.Oklch(0.78, 0.14, 75),
			Fatal:         fatal,
			FatalSoft:     fatal.Alpha(0.16),
		}
	}
	fatal := ui.Oklch(0.50, 0.19, 22)
	return DialogPalette{
		Well:          ui.Oklch(0.946, 0.006, 75),
		Canvas:        ui.Oklch(0.974, 0.006, 80),
		Surface:       ui.Oklch(0.992, 0.003, 80),
		Raised:        ui.Oklch(0.996, 0.002, 80),
		BorderSubtle:  ui.Oklch(0.865, 0.006, 75),
		InkPrimary:    ui.Oklch(0.205, 0.005, 70),
		InkSecondary:  ui.Oklch(0.455, 0.006, 70),
		Accent:        ui.Oklch(0.54, 0.15, 38),
		AccentHover:   ui.Oklch(0.49, 0.15, 38),
		AccentPressed: ui.Oklch(0.44, 0.15, 38),
		Healthy:       ui.Oklch(0.48, 0.14, 152),
		Active:        ui.Oklch(0.48, 0.16, 250),
		Cooldown:      ui.Oklch(0.48, 0.15, 285),
		Degraded:      ui.Oklch(0.49, 0.13, 75),
		Fatal:         fatal,
		FatalSoft:     fatal.Alpha(0.12),
	}
}

// DialogTheme builds a mygo/ui Theme aligned with Design System 2.0 OKLCH tokens.
func DialogTheme(dark bool) *ui.Theme {
	p := Palette(dark)
	scrollbar := ui.RGBA(0, 0, 0, 0.28)
	if dark {
		scrollbar = ui.RGBA(255, 255, 255, 0.28)
	}
	return &ui.Theme{
		Dark:            dark,
		Background:      p.Canvas,
		Surface:         p.Surface,
		SurfaceHover:    p.Raised,
		SurfacePressed:  p.Well,
		Border:          p.BorderSubtle,
		Text:            p.InkPrimary,
		TextMuted:       p.InkSecondary,
		Accent:          p.Accent,
		AccentHover:     p.AccentHover,
		AccentPressed:   p.AccentPressed,
		AccentText:      ui.Hex("#ffffff"),
		InactiveAccent:  p.Accent,
		Danger:          p.Fatal,
		Warning:         p.Degraded,
		Success:         p.Healthy,
		Selection:       p.Active.Alpha(0.32),
		Focus:           p.Active.Alpha(0.65),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       scrollbar,
		Radius:          6,
		Spacing:         4,
		FontSize:        13.5,
	}
}
