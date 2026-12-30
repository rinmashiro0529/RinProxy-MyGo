package desktop

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"cpa-quota-mygo/internal/platform/input"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	FlyoutWidth              = 328
	FlyoutDefaultHeight      = 380
	FlyoutMinHeight          = 180
	FlyoutMaxHeight          = 520
	FlyoutDefaultGatewayAddr = ":8317"

	FlyoutOpenStudioLabel    = "打开对话"
	FlyoutPrivacyShieldLabel = "👁 隐藏敏感信息"
	FlyoutTripRunawayLabel   = "⏸ 停止异常请求"
	FlyoutGrantMCPLeaseLabel = "外部工具写权限"
	FlyoutFlightSwitchLabel  = "本地请求录制"
	FlyoutShredBlackboxLabel = "清空录制记录"
	FlyoutDrainQuitLabel     = "退出 CPA Quota"

	defaultFlyoutChangeMinInterval = 500 * time.Millisecond
	defaultMCPWriteLeaseTTL        = 15 * time.Minute
)

// FederatedNodeSummary describes one federated /v8 node rendered in Zone ②.
type FederatedNodeSummary struct {
	ID            string
	Name          string
	Status        string // healthy | active | cooldown | degraded | fatal
	LatencyMS     int
	ActiveStreams int
}

// RunawayThreadSummary identifies a detected runaway loop thread that can be
// tripped from Zone ② with a single click.
type RunawayThreadSummary struct {
	ID             string
	Label          string
	IterationCount int
}

// QuotaPaceItem represents one urgent quota pace bar rendered in Zone ③.
type QuotaPaceItem struct {
	AccountLabel      string
	Provider          string
	UsedFraction      float64 // 0..1
	PaceDeltaFraction float64 // positive = burning faster than linear pace
	Status            string  // healthy | active | cooldown | degraded | fatal
	ResetHint         string
}

// FlyoutSnapshot is the local in-memory telemetry snapshot consumed on OnShow.
type FlyoutSnapshot struct {
	GatewayAddr             string
	GatewayOnline           bool
	GatewayState            string // healthy | active | cooldown | degraded | fatal
	PrivacyShield           bool
	InFlightRPS             float64
	InFlightStreams         int
	Nodes                   []FederatedNodeSummary
	RunawayThreads          []RunawayThreadSummary
	MCPWriteLeaseActive     bool
	MCPWriteLeaseSummary    string
	QuotaPaces              []QuotaPaceItem
	QuotaStatusNote         string
	FlightRecorderEnabled   bool
	FlightRecorderShredding bool
	FreshnessTag            string
	CoverageWindowTag       string
	SnapshotAt              time.Time
}

// FlyoutModelOptions configures optional hooks and clock overrides for FlyoutModel.
type FlyoutModelOptions struct {
	Now               func() time.Time
	MinChangeInterval time.Duration
	Invalidate        func()
	OnDismiss         func()
}

// FlyoutWindowOptions builds the canonical 328px native GPU mygo.FlyoutOptions.
func FlyoutWindowOptions(tray *mygo.Tray, content mygo.Content) mygo.FlyoutOptions {
	return mygo.FlyoutOptions{
		Tray:         tray,
		Placement:    mygo.PlacementBottom,
		Gap:          6,
		Width:        FlyoutWidth,
		Height:       FlyoutDefaultHeight,
		MinWidth:     FlyoutWidth,
		MaxWidth:     FlyoutWidth,
		MinHeight:    FlyoutMinHeight,
		MaxHeight:    FlyoutMaxHeight,
		FitContent:   true,
		Focusable:    true,
		Hidden:       true,
		Shadow:       true,
		Popover:      true,
		Vibrancy:     mygo.VibrancyPopover,
		CornerRadius: 10,
		Content:      content,
	}
}

// FlyoutModel drives the 0 MB WebView 328px native Tray Dashboard with strict
// U18b zero-hidden-polling discipline:
//   - While hidden: 0 timers, 0 snapshot reads, 0 frame redraws.
//   - OnShow: coalesces and executes at most 1 synchronous/singleflight local
//     memory snapshot read per open cycle, attaching low-frequency state change
//     notifications only while visible and detaching immediately on OnHide.
type FlyoutModel struct {
	mu                sync.Mutex
	cb                HostCallbacks
	ctrl              trayController
	now               func() time.Time
	minChangeInterval time.Duration
	invalidate        func()
	onDismiss         func()

	visible             bool
	openCycle           uint64
	syncedCycle         uint64
	syncInFlight        bool
	lastSyncAt          time.Time
	instantWake         bool
	unsubscribe         func()
	snap                FlyoutSnapshot
	hasSnap             bool
	flightRecorderState bool
	statusNotice        string
	statusError         string
}

// NewFlyoutModel creates a native TrayFlyout view model starting in hidden state.
func NewFlyoutModel(cb HostCallbacks, opts ...FlyoutModelOptions) *FlyoutModel {
	m := &FlyoutModel{
		cb:                cb,
		ctrl:              trayController{cb: cb},
		now:               time.Now,
		minChangeInterval: defaultFlyoutChangeMinInterval,
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.Now != nil {
			m.now = o.Now
		}
		if o.MinChangeInterval > 0 {
			m.minChangeInterval = o.MinChangeInterval
		}
		m.invalidate = o.Invalidate
		m.onDismiss = o.OnDismiss
	}
	return m
}

// SetWindowHooks updates invalidate and dismiss hooks after window creation.
func (m *FlyoutModel) SetWindowHooks(invalidate, onDismiss func()) {
	m.mu.Lock()
	m.invalidate = invalidate
	m.onDismiss = onDismiss
	m.mu.Unlock()
}

// IsVisible reports whether the flyout is currently open.
func (m *FlyoutModel) IsVisible() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.visible
}

// OpenCycle returns the monotonically increasing open cycle counter.
func (m *FlyoutModel) OpenCycle() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openCycle
}

// Snapshot returns a copy of the latest synchronized snapshot.
func (m *FlyoutModel) Snapshot() FlyoutSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneFlyoutSnapshot(m.snap)
}

// OnShow transitions the flyout into visible state, coalescing repeated OnShow
// events in the same open cycle to at most one local memory snapshot read and
// attaching low-frequency change notifications only while visible.
func (m *FlyoutModel) OnShow() {
	m.mu.Lock()
	if m.visible {
		m.mu.Unlock()
		return
	}
	m.visible = true
	m.openCycle++
	cycle := m.openCycle
	m.instantWake = true
	m.statusNotice = ""
	m.statusError = ""

	shouldRead := m.syncedCycle != cycle && !m.syncInFlight
	if shouldRead {
		m.syncedCycle = cycle
		m.syncInFlight = true
	}
	readFn := m.cb.ReadFlyoutSnapshot
	subFn := m.cb.SubscribeFlyoutChanges
	needSub := m.unsubscribe == nil && subFn != nil
	m.mu.Unlock()

	if shouldRead {
		var snap FlyoutSnapshot
		if readFn != nil {
			snap = readFn()
		}
		snap = normalizeFlyoutSnapshot(snap, m.now())

		m.mu.Lock()
		m.snap = snap
		m.hasSnap = true
		m.flightRecorderState = snap.FlightRecorderEnabled
		m.syncInFlight = false
		m.lastSyncAt = m.now()
		stillVisible := m.visible && m.openCycle == cycle
		inv := m.invalidate
		m.mu.Unlock()

		if stillVisible && inv != nil {
			inv()
		}
	}

	if needSub {
		unsub := subFn(func() {
			m.handleLiveStateChange(cycle)
		})
		m.mu.Lock()
		if !m.visible || m.openCycle != cycle {
			m.mu.Unlock()
			if unsub != nil {
				unsub()
			}
			return
		}
		m.unsubscribe = unsub
		m.mu.Unlock()
	}
}

// OnHide transitions the flyout to hidden state and immediately detaches all
// state change subscriptions so zero timers, refreshes, or redraws occur.
func (m *FlyoutModel) OnHide() {
	m.mu.Lock()
	m.visible = false
	m.instantWake = false
	unsub := m.unsubscribe
	m.unsubscribe = nil
	m.mu.Unlock()

	if unsub != nil {
		unsub()
	}
}

// Dismiss hides the flyout and notifies the host window hook.
func (m *FlyoutModel) Dismiss() {
	m.OnHide()
	m.mu.Lock()
	dismiss := m.onDismiss
	m.mu.Unlock()
	if dismiss != nil {
		dismiss()
	}
}

// handleLiveStateChange processes a low-frequency push notification while open.
// Calls arriving while hidden, from stale cycles, or faster than the low-freq
// coalescing window are dropped cleanly.
func (m *FlyoutModel) handleLiveStateChange(cycle uint64) {
	now := m.now()
	m.mu.Lock()
	if !m.visible || m.openCycle != cycle || m.syncInFlight {
		m.mu.Unlock()
		return
	}
	if !m.lastSyncAt.IsZero() && now.Sub(m.lastSyncAt) < m.minChangeInterval {
		m.mu.Unlock()
		return
	}
	readFn := m.cb.ReadFlyoutSnapshot
	if readFn == nil {
		m.mu.Unlock()
		return
	}
	m.syncInFlight = true
	m.mu.Unlock()

	snap := normalizeFlyoutSnapshot(readFn(), m.now())

	m.mu.Lock()
	m.syncInFlight = false
	if !m.visible || m.openCycle != cycle {
		m.mu.Unlock()
		return
	}
	m.snap = snap
	m.hasSnap = true
	m.flightRecorderState = snap.FlightRecorderEnabled
	m.lastSyncAt = m.now()
	inv := m.invalidate
	m.mu.Unlock()

	if inv != nil {
		inv()
	}
}

func (m *FlyoutModel) consumeInstantWake() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.instantWake {
		return false
	}
	m.instantWake = false
	return true
}

func (m *FlyoutModel) handlePrivacyToggle() {
	m.mu.Lock()
	next := !m.snap.PrivacyShield
	fn := m.cb.TogglePrivacyShield
	m.mu.Unlock()

	if fn != nil {
		actual, err := fn(next)
		m.mu.Lock()
		if err != nil {
			m.statusError = err.Error()
			m.statusNotice = ""
		} else {
			m.snap.PrivacyShield = actual
			m.statusError = ""
			if actual {
				m.statusNotice = "隐藏敏感信息已开启"
			} else {
				m.statusNotice = "隐藏敏感信息已关闭"
			}
		}
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	m.snap.PrivacyShield = next
	m.statusError = ""
	if next {
		m.statusNotice = "隐藏敏感信息已开启"
	} else {
		m.statusNotice = "隐藏敏感信息已关闭"
	}
	m.mu.Unlock()
}

func (m *FlyoutModel) handleTripRunaway(threadID string) {
	m.mu.Lock()
	fn := m.cb.TripRunawayThread
	m.mu.Unlock()

	if fn == nil {
		m.mu.Lock()
		m.statusError = "停止异常请求功能未连接"
		m.statusNotice = ""
		m.mu.Unlock()
		return
	}
	if err := fn(threadID); err != nil {
		m.mu.Lock()
		m.statusError = err.Error()
		m.statusNotice = ""
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	filtered := m.snap.RunawayThreads[:0]
	for _, th := range m.snap.RunawayThreads {
		if th.ID != threadID {
			filtered = append(filtered, th)
		}
	}
	m.snap.RunawayThreads = filtered
	m.statusError = ""
	m.statusNotice = "已停止异常请求 " + threadID
	m.mu.Unlock()
}

func (m *FlyoutModel) handleFlightRecorderToggle(desired bool) {
	m.mu.Lock()
	fn := m.cb.SetFlightRecorderEnabled
	m.mu.Unlock()

	if fn != nil {
		actual, err := fn(desired)
		m.mu.Lock()
		if err != nil {
			m.flightRecorderState = m.snap.FlightRecorderEnabled
			m.statusError = err.Error()
			m.statusNotice = ""
		} else {
			m.snap.FlightRecorderEnabled = actual
			m.flightRecorderState = actual
			m.statusError = ""
			if actual {
				m.statusNotice = "本地请求录制已开启"
			} else {
				m.statusNotice = "本地请求录制已暂停"
			}
		}
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	m.snap.FlightRecorderEnabled = desired
	m.flightRecorderState = desired
	m.statusError = ""
	m.mu.Unlock()
}

// View renders one GPU frame of the 328px 4-zone native Tray Dashboard.
// Strictly contains zero timers, zero animation loops, and zero snapshot reads.
func (m *FlyoutModel) View(c *ui.Context) {
	if m.consumeInstantWake() {
		// Raycast 0ms instant wake discipline: eliminate zoom/ease-in lag on show.
		c.DisableAnimations()
	}

	dark := c.Theme().Dark
	theme := input.DialogTheme(dark)
	pal := input.Palette(dark)
	c.SetTheme(theme)

	topHighlight := topHighlightColor(dark)
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(pal.Canvas)
	}

	m.mu.Lock()
	snap := cloneFlyoutSnapshot(m.snap)
	if !m.hasSnap {
		snap = normalizeFlyoutSnapshot(snap, m.now())
	}
	m.flightRecorderState = snap.FlightRecorderEnabled
	notice := m.statusNotice
	errText := m.statusError
	m.mu.Unlock()

	shellBg := pal.Canvas
	if c.Vibrancy() {
		shellBg = pal.Canvas.Alpha(0.84)
	}

	var openStudioClicked, privacyClicked, drainQuitClicked bool
	var tripThreadID string
	var flightChanged bool
	var flightDesired bool

	ui.Column(c).
		Width(FlyoutWidth).
		Padding(10).
		Gap(8).
		Radius(10).
		Background(shellBg).
		Border(1, pal.BorderSubtle).
		InsetShadow(0, 1, 0, 0, topHighlight).
		Children(func() {
			// Zone ①: :8317 status badge + freshness + [打开对话] + [👁 隐藏敏感信息]
			gwFG, gwBG, gwSym, gwLabel := semanticStatusStyle(pal, snap.GatewayState)
			if !snap.GatewayOnline && snap.GatewayState == "" {
				gwFG, gwBG, gwSym, gwLabel = pal.Degraded, pal.Degraded.Alpha(0.16), "▲", "待命"
			}
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Box(c).Padding(2, 7).Radius(4).Background(gwBG).Border(1, gwFG.Alpha(0.55)).Children(func() {
							ui.Text(c, gwSym+" "+snap.GatewayAddr).
								Font("monospace").
								FontFeatures("tnum").
								FontSize(11.5).
								Bold().
								TextColor(gwFG).
								SingleLine()
						})
						ui.Text(c, gwLabel).FontSize(11.5).Bold().TextColor(pal.InkPrimary).SingleLine()
					})
					ui.Text(c, snap.FreshnessTag).
						Font("monospace").
						FontFeatures("tnum").
						FontSize(10.5).
						TextColor(pal.InkSecondary).
						SingleLine()
				})

				if strings.TrimSpace(snap.CoverageWindowTag) != "" || snap.PrivacyShield {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
						if strings.TrimSpace(snap.CoverageWindowTag) != "" {
							ui.Text(c, snap.CoverageWindowTag).
								Font("monospace").
								FontFeatures("tnum").
								FontSize(10.5).
								TextColor(pal.InkSecondary).
								SingleLine()
						} else {
							ui.Spacer(c)
						}
						if snap.PrivacyShield {
							ui.Box(c).Padding(1, 6).Radius(4).Background(pal.Cooldown.Alpha(0.16)).Border(1, pal.Cooldown.Alpha(0.6)).Children(func() {
								ui.Text(c, "隐私打码中").FontSize(10).Bold().TextColor(pal.Cooldown).SingleLine()
							})
						}
					})
				}

				ui.Row(c).FillWidth().Gap(6).Children(func() {
					if ui.PrimaryButton(c, FlyoutOpenStudioLabel).Grow(1).Clicked() {
						openStudioClicked = true
					}
					shieldBtn := ui.Button(c, FlyoutPrivacyShieldLabel).Shrink(0)
					if snap.PrivacyShield {
						shieldBtn.Border(1, pal.Cooldown).TextColor(pal.Cooldown)
					}
					if shieldBtn.Clicked() {
						privacyClicked = true
					}
				})
			})

			// Zone ②: Local proxy status & nodes + runaway stop + active MCP write-lease banner (read-only)
			ui.Column(c).
				FillWidth().
				Padding(8).
				Gap(6).
				Radius(theme.Radius).
				Background(pal.Surface).
				Border(1, pal.BorderSubtle).
				InsetShadow(0, 1, 0, 0, topHighlight).
				Children(func() {
					trafficText, trafficColor := formatProxyTrafficSummary(snap, pal)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
						ui.Text(c, "本机代理").FontSize(11).Bold().TextColor(pal.InkSecondary).SingleLine()
						ui.Text(c, trafficText).
							Font("monospace").
							FontFeatures("tnum").
							FontSize(11.5).
							Bold().
							TextColor(trafficColor).
							SingleLine()
					})

					if len(snap.Nodes) == 0 {
						idleNodeText := "● 本机代理运行中"
						if !snap.GatewayOnline {
							idleNodeText = "▲ 本机代理未启动"
						}
						ui.Text(c, idleNodeText).FontSize(11).TextColor(pal.InkSecondary).SingleLine()
					} else {
						limit := min(len(snap.Nodes), 3)
						for i := range limit {
							node := snap.Nodes[i]
							nFG, _, nSym, nLabel := semanticStatusStyle(pal, node.Status)
							meta := formatNodeMeta(node, nLabel)
							ui.Row(c).Key("node-"+node.ID).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
								ui.Text(c, nSym+" "+node.Name).FontSize(11.5).TextColor(pal.InkPrimary).Grow(1).SingleLine()
								ui.Text(c, meta).
									Font("monospace").
									FontFeatures("tnum").
									FontSize(11).
									TextColor(nFG).
									Shrink(0).
									SingleLine()
							})
						}
					}

					for i, th := range snap.RunawayThreads {
						if i >= 2 {
							break
						}
						thread := th
						ui.Row(c).
							Key("runaway-"+thread.ID).
							FillWidth().
							AlignItems(ui.Center).
							Justify(ui.SpaceBetween).
							Gap(6).
							Padding(4, 6).
							Radius(4).
							Background(pal.FatalSoft).
							Border(1, pal.Fatal.Alpha(0.75)).
							Children(func() {
								ui.Textf(c, "◆ %s (%d 步)", thread.Label, thread.IterationCount).
									Font("monospace").
									FontFeatures("tnum").
									FontSize(11).
									TextColor(pal.Fatal).
									Grow(1).
									SingleLine()
								if ui.Button(c, FlyoutTripRunawayLabel).Shrink(0).TextColor(pal.Fatal).Clicked() {
									tripThreadID = thread.ID
								}
							})
					}

					if snap.MCPWriteLeaseActive {
						leaseText := strings.TrimSpace(snap.MCPWriteLeaseSummary)
						if leaseText == "" {
							leaseText = "外部工具临时写权限生效中"
						} else if !strings.Contains(leaseText, "写权限") {
							leaseText = "外部工具临时写权限生效中 · " + leaseText
						}
						ui.Row(c).
							FillWidth().
							AlignItems(ui.Center).
							Gap(6).
							Padding(4, 6).
							Radius(4).
							Background(pal.Degraded.Alpha(0.16)).
							Border(1, pal.Degraded.Alpha(0.75)).
							Children(func() {
								ui.Text(c, "▲ "+leaseText).
									FontSize(11).
									Bold().
									TextColor(pal.Degraded).
									Grow(1).
									SingleLine()
							})
					}
				})

			// Zone ③: Account remaining quota bars (Top 3) & local request recording switch
			ui.Column(c).
				FillWidth().
				Padding(8).
				Gap(6).
				Radius(theme.Radius).
				Background(pal.Surface).
				Border(1, pal.BorderSubtle).
				InsetShadow(0, 1, 0, 0, topHighlight).
				Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, "账号剩余额度").FontSize(11).Bold().TextColor(pal.InkSecondary).SingleLine()
					})

					if len(snap.QuotaPaces) == 0 {
						emptyNote := strings.TrimSpace(snap.QuotaStatusNote)
						if emptyNote == "" {
							emptyNote = "账号额度尚未同步（状态未知）"
						}
						ui.Text(c, emptyNote).FontSize(11).TextColor(pal.InkSecondary).SingleLine()
					} else {
						for i, item := range snap.QuotaPaces {
							if i >= 3 {
								break
							}
							qFG, _, qSym, _ := semanticStatusStyle(pal, item.Status)
							remainingFrac := clamp01(1 - clamp01(item.UsedFraction))
							remText := formatRemainingPercent(item.UsedFraction)
							ui.Column(c).Key("pace-"+item.AccountLabel).FillWidth().Gap(3).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
									label := item.AccountLabel
									if item.ResetHint != "" {
										label += " · " + item.ResetHint
									}
									ui.Text(c, qSym+" "+label).FontSize(11).TextColor(pal.InkPrimary).Grow(1).SingleLine()
									ui.Text(c, remText).
										Font("monospace").
										FontFeatures("tnum").
										FontSize(11).
										Bold().
										TextColor(qFG).
										Shrink(0).
										SingleLine()
								})
								ui.Progress(c, remainingFrac).
									TextColor(qFG).
									Background(pal.Well).
									FillWidth().
									Height(4).
									Label(item.AccountLabel)
							})
						}
					}

					ui.Divider(c)

					ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
							if ui.Switch(c, &m.flightRecorderState).Label(FlyoutFlightSwitchLabel).Changed() {
								flightChanged = true
								flightDesired = m.flightRecorderState
							}
							ui.Text(c, FlyoutFlightSwitchLabel).FontSize(11.5).TextColor(pal.InkPrimary).SingleLine()
						})
					})
				})

			if errText != "" {
				ui.Box(c).FillWidth().Padding(5, 8).Radius(4).Background(pal.FatalSoft).Border(1, pal.Fatal.Alpha(0.7)).Children(func() {
					ui.Text(c, "◆ "+errText).FontSize(11).TextColor(pal.Fatal)
				})
			} else if notice != "" {
				ui.Box(c).FillWidth().Padding(5, 8).Radius(4).Background(pal.Well).Border(1, pal.BorderSubtle).Children(func() {
					ui.Text(c, notice).FontSize(11).TextColor(pal.InkSecondary)
				})
			}

			// Zone ④: Quit application
			ui.Row(c).FillWidth().Children(func() {
				if ui.Button(c, FlyoutDrainQuitLabel).FillWidth().Clicked() {
					drainQuitClicked = true
				}
			})
		})

	if c.Shortcut(0, ui.KeyEscape) {
		m.Dismiss()
		return
	}
	if openStudioClicked {
		m.Dismiss()
		m.ctrl.openStudio()
		return
	}
	if privacyClicked {
		m.handlePrivacyToggle()
	}
	if tripThreadID != "" {
		m.handleTripRunaway(tripThreadID)
	}
	if flightChanged {
		m.handleFlightRecorderToggle(flightDesired)
	}
	if drainQuitClicked {
		m.Dismiss()
		m.ctrl.drainAndQuit()
	}
}

func topHighlightColor(dark bool) ui.Color {
	if dark {
		return ui.RGBA(255, 255, 255, 0.08)
	}
	return ui.RGBA(255, 255, 255, 0.65)
}

func semanticStatusStyle(pal input.DialogPalette, status string) (fg, bg ui.Color, symbol, label string) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "cooldown", "429", "429_cooldown":
		return pal.Cooldown, pal.Cooldown.Alpha(0.16), "◐", "限流冷却"
	case "active", "streaming":
		return pal.Active, pal.Active.Alpha(0.16), "◉", "活跃"
	case "degraded", "warning":
		return pal.Degraded, pal.Degraded.Alpha(0.16), "▲", "降级"
	case "offline":
		return pal.Degraded, pal.Degraded.Alpha(0.16), "▲", "离线"
	case "fatal", "error":
		return pal.Fatal, pal.FatalSoft, "◆", "异常"
	default:
		return pal.Healthy, pal.Healthy.Alpha(0.16), "●", "在线"
	}
}

func formatProxyTrafficSummary(snap FlyoutSnapshot, pal input.DialogPalette) (string, ui.Color) {
	if snap.InFlightRPS > 0 && snap.InFlightStreams > 0 {
		return fmt.Sprintf("%.1f RPS · 处理中 %d 个请求", snap.InFlightRPS, snap.InFlightStreams), pal.Active
	}
	if snap.InFlightRPS > 0 {
		return fmt.Sprintf("%.1f RPS", snap.InFlightRPS), pal.Active
	}
	if snap.InFlightStreams > 0 {
		return fmt.Sprintf("处理中 %d 个请求", snap.InFlightStreams), pal.Active
	}
	if !snap.GatewayOnline {
		return "待命", pal.Degraded
	}
	return "运行中", pal.Healthy
}

func formatNodeMeta(node FederatedNodeSummary, fallbackLabel string) string {
	var parts []string
	if node.LatencyMS > 0 {
		parts = append(parts, fmt.Sprintf("%dms", node.LatencyMS))
	}
	if node.ActiveStreams > 0 {
		parts = append(parts, fmt.Sprintf("处理中 %d", node.ActiveStreams))
	}
	if len(parts) == 0 {
		return fallbackLabel
	}
	return strings.Join(parts, " · ")
}

func formatRemainingPercent(usedFraction float64) string {
	remaining := clamp01(1 - clamp01(usedFraction))
	return fmt.Sprintf("剩余 %d%%", int(math.Round(remaining*100)))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func normalizeFlyoutSnapshot(in FlyoutSnapshot, now time.Time) FlyoutSnapshot {
	out := cloneFlyoutSnapshot(in)
	if strings.TrimSpace(out.GatewayAddr) == "" {
		out.GatewayAddr = FlyoutDefaultGatewayAddr
	}
	if strings.TrimSpace(out.GatewayState) == "" {
		if out.GatewayOnline {
			out.GatewayState = "healthy"
		} else {
			out.GatewayState = "degraded"
		}
	}
	if out.SnapshotAt.IsZero() {
		out.SnapshotAt = now
	}
	if strings.TrimSpace(out.FreshnessTag) == "" {
		out.FreshnessTag = "刚同步 · " + out.SnapshotAt.Format("15:04:05")
	}
	if strings.TrimSpace(out.MCPWriteLeaseSummary) == "" && out.MCPWriteLeaseActive {
		out.MCPWriteLeaseSummary = "外部工具临时写权限生效中"
	}
	if len(out.QuotaPaces) > 1 {
		sort.SliceStable(out.QuotaPaces, func(i, j int) bool {
			ri := quotaUrgencyRank(out.QuotaPaces[i])
			rj := quotaUrgencyRank(out.QuotaPaces[j])
			if ri != rj {
				return ri > rj
			}
			if out.QuotaPaces[i].PaceDeltaFraction != out.QuotaPaces[j].PaceDeltaFraction {
				return out.QuotaPaces[i].PaceDeltaFraction > out.QuotaPaces[j].PaceDeltaFraction
			}
			return out.QuotaPaces[i].UsedFraction > out.QuotaPaces[j].UsedFraction
		})
	}
	if len(out.QuotaPaces) > 3 {
		out.QuotaPaces = out.QuotaPaces[:3]
	}
	return out
}

func quotaUrgencyRank(item QuotaPaceItem) int {
	switch strings.ToLower(strings.TrimSpace(item.Status)) {
	case "fatal", "error", "offline":
		return 4
	case "cooldown", "429", "429_cooldown":
		return 3
	case "degraded", "warning":
		return 2
	case "active":
		return 1
	default:
		return 0
	}
}

func cloneFlyoutSnapshot(in FlyoutSnapshot) FlyoutSnapshot {
	out := in
	if len(in.Nodes) > 0 {
		out.Nodes = append([]FederatedNodeSummary(nil), in.Nodes...)
	}
	if len(in.RunawayThreads) > 0 {
		out.RunawayThreads = append([]RunawayThreadSummary(nil), in.RunawayThreads...)
	}
	if len(in.QuotaPaces) > 0 {
		out.QuotaPaces = append([]QuotaPaceItem(nil), in.QuotaPaces...)
	}
	return out
}
