package desktop

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"cpa-quota-mygo/internal/platform/input"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	DefaultLauncherShortcut = "Alt+Space"

	LauncherWidth  = 620
	LauncherHeight = 320

	LauncherAttachClipboardLabel = "粘贴剪贴板"
	LauncherDetachClipboardLabel = "移除剪贴板内容"
	LauncherSendStudioLabel      = "带到对话框"
	LauncherCancelLabel          = "Esc 关闭"

	maxLauncherVisibleResults = 6
	maxClipboardPreviewRunes  = 120
)

var (
	// ErrStudioHandoffUnavailable is returned when no Studio composer commit
	// callback is registered, preventing silent draft loss.
	ErrStudioHandoffUnavailable = errors.New("对话输入框尚未就绪，已保留原输入")
	// ErrHighRiskConfirmRequired is returned when a HighRisk launcher item has
	// no host confirmation callback wired.
	ErrHighRiskConfirmRequired = errors.New("此操作需要弹窗确认后才能继续")
	// ErrHighRiskCancelled indicates the user declined native confirmation.
	ErrHighRiskCancelled = errors.New("已取消操作")
	// ErrClipboardEmpty indicates explicit clipboard capture found no content.
	ErrClipboardEmpty = errors.New("剪贴板为空")
)

// LauncherItem describes one searchable command, federated node, or action in
// the < 5ms in-memory launcher index.
type LauncherItem struct {
	ID       string
	Title    string
	Subtitle string
	Category string
	Keywords []string
	Status   string // optional: healthy | active | cooldown | degraded | fatal
	HighRisk bool
	Action   func() error
}

// ClipboardPayload holds explicitly captured plain text or screenshot metadata.
// It is never populated automatically and never logged to history.
type ClipboardPayload struct {
	Kind            string // "text" | "screenshot"
	Text            string
	ImageBytes      int
	ImageSummary    string
	RedactedPreview string
}

// StudioHandoffDraft is stored in the launcher's in-process one-time memory
// slot until CommitStudioHandoff confirms it was written to Studio Composer.
type StudioHandoffDraft struct {
	Token     string
	Query     string
	Clipboard *ClipboardPayload
	CreatedAt time.Time
}

// LauncherModelOptions configures optional hooks and clock overrides.
type LauncherModelOptions struct {
	Now        func() time.Time
	Invalidate func()
	OnDismiss  func()
	OnRefocus  func()
}

// LauncherWindowOptions constructs the 620x320 frameless transparent panel
// options for the native Alt+Space Command Launcher.
func LauncherWindowOptions(content mygo.Content) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             "CPA Quota 快捷面板",
		Width:             LauncherWidth,
		Height:            LauncherHeight,
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		Panel:             true,
		Hidden:            true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		SkipTaskbar:       true,
		CornerRadius:      12,
		Vibrancy:          mygo.VibrancyHUD,
		Content:           content,
	}
}

type indexedLauncherItem struct {
	item         LauncherItem
	titleLower   string
	subLower     string
	catLower     string
	keyLower     string
	combinedText string
}

// LauncherModel drives the < 5ms frameless native Command Launcher and the
// '?' prefix atomic draft handoff state machine.
type LauncherModel struct {
	mu         sync.Mutex
	cb         HostCallbacks
	ctrl       trayController
	now        func() time.Time
	invalidate func()
	onDismiss  func()
	onRefocus  func()

	visible           bool
	instantWake       bool
	inputValue        string
	pendingInputClear bool
	selectedIdx       int
	index             []indexedLauncherItem
	lastQuery         string
	filtered          []LauncherItem
	recentCommandIDs  []string // never records '?' queries or clipboard data

	attachedClipboard      *ClipboardPayload
	pendingClipboardAttach bool
	handoffSlot            *StudioHandoffDraft
	handoffInFlight        bool
	handoffSeq             atomic.Uint64
	privacyShield          bool
	inlineError            string
	inlineNotice           string
}

// NewLauncherModel creates a Command Launcher model with pre-indexed built-in
// and callback-supplied commands.
func NewLauncherModel(cb HostCallbacks, opts ...LauncherModelOptions) *LauncherModel {
	m := &LauncherModel{
		cb:   cb,
		ctrl: trayController{cb: cb},
		now:  time.Now,
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.Now != nil {
			m.now = o.Now
		}
		m.invalidate = o.Invalidate
		m.onDismiss = o.OnDismiss
		m.onRefocus = o.OnRefocus
	}
	m.RefreshIndex()
	return m
}

// SetWindowHooks wires host window invalidation, hide, and refocus callbacks.
func (m *LauncherModel) SetWindowHooks(invalidate, onDismiss, onRefocus func()) {
	m.mu.Lock()
	m.invalidate = invalidate
	m.onDismiss = onDismiss
	m.onRefocus = onRefocus
	m.mu.Unlock()
}

// RefreshIndex rebuilds the pure in-memory search index from built-in commands
// and optional callback-supplied dynamic items.
func (m *LauncherModel) RefreshIndex() {
	builtIn := m.builtInItems()
	var dynamic []LauncherItem
	if m.cb.ListLauncherItems != nil {
		dynamic = m.cb.ListLauncherItems()
	}

	all := make([]indexedLauncherItem, 0, len(builtIn)+len(dynamic))
	seen := make(map[string]struct{}, len(builtIn)+len(dynamic))
	add := func(it LauncherItem) {
		if it.ID != "" {
			if _, dup := seen[it.ID]; dup {
				return
			}
			seen[it.ID] = struct{}{}
		}
		all = append(all, buildIndexedItem(it))
	}
	for _, it := range dynamic {
		add(it)
	}
	for _, it := range builtIn {
		add(it)
	}

	m.mu.Lock()
	m.index = all
	m.lastQuery = "\x00" // force filter refresh on next view/search
	m.mu.Unlock()
}

// OnShow prepares the launcher for 0ms instant wake and refreshes the in-memory index.
func (m *LauncherModel) OnShow() {
	m.RefreshIndex()
	m.mu.Lock()
	m.visible = true
	m.instantWake = true
	m.inlineError = ""
	m.inlineNotice = ""
	inv := m.invalidate
	m.mu.Unlock()
	if inv != nil {
		inv()
	}
}

// OnHide marks the launcher hidden.
func (m *LauncherModel) OnHide() {
	m.mu.Lock()
	m.visible = false
	m.instantWake = false
	m.mu.Unlock()
}

// OnBlur hides the launcher and yields focus back to the prior app, EXCEPT
// while a '?' handoff commit is in flight (EnsureWindow may momentarily focus
// the main window before CommitStudioHandoff returns).
func (m *LauncherModel) OnBlur() {
	m.mu.Lock()
	if !m.visible || m.handoffInFlight {
		m.mu.Unlock()
		return
	}
	m.visible = false
	m.instantWake = false
	dismiss := m.onDismiss
	m.mu.Unlock()
	if dismiss != nil {
		dismiss()
	}
}

// Dismiss hides the launcher via Esc or explicit cancel.
func (m *LauncherModel) Dismiss() {
	m.mu.Lock()
	if m.handoffInFlight {
		m.mu.Unlock()
		return
	}
	m.visible = false
	m.instantWake = false
	dismiss := m.onDismiss
	m.mu.Unlock()
	if dismiss != nil {
		dismiss()
	}
}

// IsVisible reports whether the launcher panel is currently shown.
func (m *LauncherModel) IsVisible() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.visible
}

// InputValue returns the current launcher input text.
func (m *LauncherModel) InputValue() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inputValue
}

// SetInput updates the launcher input programmatically (useful for tests).
func (m *LauncherModel) SetInput(v string) {
	m.mu.Lock()
	m.inputValue = v
	m.pendingInputClear = false
	m.mu.Unlock()
}

// InlineError returns the current inline error string, if any.
func (m *LauncherModel) InlineError() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inlineError
}

// PendingHandoff returns a copy of the in-process one-time memory handoff slot,
// if a draft is currently staged or awaiting retry.
func (m *LauncherModel) PendingHandoff() (StudioHandoffDraft, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.handoffSlot == nil {
		return StudioHandoffDraft{}, false
	}
	return cloneDraft(*m.handoffSlot), true
}

// RecentHistory returns IDs of executed standard commands. '?' quick-ask
// queries and clipboard payloads are never stored here.
func (m *LauncherModel) RecentHistory() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.recentCommandIDs...)
}

// Search performs a < 5ms pure in-memory fuzzy search over the indexed items.
func (m *LauncherModel) Search(query string) []LauncherItem {
	m.mu.Lock()
	idx := m.index
	m.mu.Unlock()
	return searchIndexedItems(idx, query)
}

// AttachClipboardExplicit reads plain text or screenshot metadata from the
// clipboard ONLY when explicitly requested by the user. Never called silently.
func (m *LauncherModel) AttachClipboardExplicit(fallbackRead func() string) error {
	var payload ClipboardPayload
	var err error
	if m.cb.ReadClipboardExplicit != nil {
		payload, err = m.cb.ReadClipboardExplicit()
		if err != nil {
			m.mu.Lock()
			m.inlineError = err.Error()
			m.mu.Unlock()
			return err
		}
	} else if fallbackRead != nil {
		txt := strings.TrimSpace(fallbackRead())
		if txt == "" {
			m.mu.Lock()
			m.inlineError = ErrClipboardEmpty.Error()
			m.mu.Unlock()
			return ErrClipboardEmpty
		}
		payload = ClipboardPayload{
			Kind: "text",
			Text: txt,
		}
	} else {
		m.mu.Lock()
		m.inlineError = ErrClipboardEmpty.Error()
		m.mu.Unlock()
		return ErrClipboardEmpty
	}

	payload = finalizeClipboardPayload(payload)
	if payload.RedactedPreview == "" {
		m.mu.Lock()
		m.inlineError = ErrClipboardEmpty.Error()
		m.mu.Unlock()
		return ErrClipboardEmpty
	}

	m.mu.Lock()
	m.attachedClipboard = &payload
	m.inlineError = ""
	m.inlineNotice = "已附加剪贴板内容（敏感字段已隐藏）"
	m.mu.Unlock()
	return nil
}

// DetachClipboard removes any attached clipboard payload from the draft.
func (m *LauncherModel) DetachClipboard() {
	m.mu.Lock()
	clearClipboardPayload(m.attachedClipboard)
	m.attachedClipboard = nil
	m.inlineNotice = ""
	m.mu.Unlock()
}

// Submit executes either the '?' safe Studio draft handoff or the selected
// command item. Exposed for direct controller verification as well as UI calls.
func (m *LauncherModel) Submit() error {
	m.mu.Lock()
	raw := m.inputValue
	m.mu.Unlock()

	if isQuickAskInput(raw) {
		return m.commitQuickAsk(raw, nil)
	}
	return m.executeSelectedCommand(nil)
}

func (m *LauncherModel) commitQuickAsk(raw string, clearInputWidget func()) error {
	question := extractQuickAskQuestion(raw)
	m.mu.Lock()
	attached := cloneClipboardPayload(m.attachedClipboard)
	if question == "" && attached == nil {
		m.inlineError = "请输入要提问的内容"
		m.mu.Unlock()
		return errors.New("empty studio question")
	}

	seq := m.handoffSeq.Add(1)
	now := m.now()
	draft := StudioHandoffDraft{
		Token:     fmt.Sprintf("handoff-%d-%d", seq, now.UnixNano()),
		Query:     question,
		Clipboard: attached,
		CreatedAt: now,
	}
	// Stage into the in-process one-time memory handoff slot BEFORE awakening
	// the main window.
	slotCopy := cloneDraft(draft)
	m.handoffSlot = &slotCopy
	m.handoffInFlight = true
	m.inlineError = ""
	m.inlineNotice = ""
	commitFn := m.cb.CommitStudioHandoff
	m.mu.Unlock()

	// Step 1: Awaken/focus main window (OnBlur is guarded while handoffInFlight).
	m.ctrl.ensureWindow()

	// Step 2: Confirm write into Studio Composer / stream start.
	var commitErr error
	if commitFn == nil {
		commitErr = ErrStudioHandoffUnavailable
	} else {
		commitErr = commitFn(cloneDraft(draft))
	}

	if commitErr != nil {
		// Failure path: preserve original user input, attached clipboard, and
		// handoff slot; keep launcher OPEN and display error inline (zero lost drafts!).
		m.mu.Lock()
		m.handoffInFlight = false
		m.visible = true
		m.inlineError = commitErr.Error()
		m.inlineNotice = ""
		refocus := m.onRefocus
		inv := m.invalidate
		m.mu.Unlock()
		if refocus != nil {
			refocus()
		}
		if inv != nil {
			inv()
		}
		return commitErr
	}

	// Success path: ONLY clear input, clipboard, and one-time memory handoff
	// slot AFTER CommitStudioHandoff returned nil.
	m.mu.Lock()
	clearClipboardPayload(m.attachedClipboard)
	m.attachedClipboard = nil
	if m.handoffSlot != nil {
		clearClipboardPayload(m.handoffSlot.Clipboard)
		m.handoffSlot.Query = ""
		m.handoffSlot.Token = ""
		m.handoffSlot = nil
	}
	m.inputValue = ""
	if clearInputWidget == nil {
		m.pendingInputClear = true
	} else {
		m.pendingInputClear = false
	}
	m.inlineError = ""
	m.inlineNotice = ""
	m.handoffInFlight = false
	m.visible = false
	m.instantWake = false
	dismiss := m.onDismiss
	m.mu.Unlock()

	if clearInputWidget != nil {
		clearInputWidget()
	}
	if dismiss != nil {
		dismiss()
	}
	return nil
}

func (m *LauncherModel) executeSelectedCommand(clearInputWidget func()) error {
	m.mu.Lock()
	m.ensureFilteredLocked()
	if len(m.filtered) == 0 {
		m.inlineError = "未找到匹配的命令"
		m.mu.Unlock()
		return errors.New("no matching command")
	}
	idx := m.selectedIdx
	if idx < 0 || idx >= len(m.filtered) {
		idx = 0
	}
	item := m.filtered[idx]
	m.mu.Unlock()

	return m.executeItem(item, clearInputWidget)
}

func (m *LauncherModel) executeItem(item LauncherItem, clearInputWidget func()) error {
	if item.HighRisk {
		if m.cb.ConfirmHighRiskAction == nil {
			m.setInlineError(ErrHighRiskConfirmRequired.Error())
			return ErrHighRiskConfirmRequired
		}
		ok, err := m.cb.ConfirmHighRiskAction(item)
		if err != nil {
			m.setInlineError(err.Error())
			return err
		}
		if !ok {
			m.setInlineError(ErrHighRiskCancelled.Error())
			return ErrHighRiskCancelled
		}
	}

	var execErr error
	switch {
	case m.cb.ExecuteLauncherItem != nil:
		execErr = m.cb.ExecuteLauncherItem(item)
	case item.Action != nil:
		execErr = item.Action()
	default:
		execErr = errors.New("命令未绑定执行器")
	}

	if execErr != nil {
		m.setInlineError(execErr.Error())
		return execErr
	}

	m.mu.Lock()
	if item.ID != "" {
		m.recentCommandIDs = append(m.recentCommandIDs, item.ID)
		if len(m.recentCommandIDs) > 20 {
			m.recentCommandIDs = m.recentCommandIDs[len(m.recentCommandIDs)-20:]
		}
	}
	m.inputValue = ""
	if clearInputWidget == nil {
		m.pendingInputClear = true
	} else {
		m.pendingInputClear = false
	}
	m.selectedIdx = 0
	m.inlineError = ""
	m.inlineNotice = ""
	m.visible = false
	m.instantWake = false
	dismiss := m.onDismiss
	m.mu.Unlock()

	if clearInputWidget != nil {
		clearInputWidget()
	}
	if dismiss != nil {
		dismiss()
	}
	return nil
}

func (m *LauncherModel) setInlineError(msg string) {
	m.mu.Lock()
	m.inlineError = msg
	m.inlineNotice = ""
	inv := m.invalidate
	m.mu.Unlock()
	if inv != nil {
		inv()
	}
}

func (m *LauncherModel) consumeInstantWake() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.instantWake {
		return false
	}
	m.instantWake = false
	return true
}

func (m *LauncherModel) ensureFilteredLocked() {
	q := m.inputValue
	if q == m.lastQuery {
		return
	}
	m.lastQuery = q
	m.filtered = searchIndexedItems(m.index, q)
	if m.selectedIdx >= len(m.filtered) {
		m.selectedIdx = 0
	}
}

func (m *LauncherModel) moveSelection(delta int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureFilteredLocked()
	n := min(len(m.filtered), maxLauncherVisibleResults)
	if n == 0 {
		m.selectedIdx = 0
		return
	}
	m.selectedIdx = (m.selectedIdx + delta) % n
	if m.selectedIdx < 0 {
		m.selectedIdx += n
	}
}

// View renders one GPU frame of the 620x320 frameless native Command Launcher.
func (m *LauncherModel) View(c *ui.Context) {
	if m.consumeInstantWake() {
		// Raycast 0ms instant wake discipline: zero zoom/ease-in lag.
		c.DisableAnimations()
	}

	dark := c.Theme().Dark
	theme := input.DialogTheme(dark)
	pal := input.Palette(dark)
	c.SetTheme(theme)

	topHighlight := topHighlightColor(dark)
	c.Root().Background(ui.Transparent)

	shellBg := pal.Canvas
	if c.Vibrancy() {
		shellBg = pal.Canvas.Alpha(0.86)
	}

	var (
		submitRequested       bool
		attachClipboardAction bool
		detachClipboardAction bool
		clickedItem           *LauncherItem
		dismissRequested      bool
		in                    ui.Element
	)

	m.mu.Lock()
	pendingClear := m.pendingInputClear
	if pendingClear {
		m.pendingInputClear = false
	}
	if m.pendingClipboardAttach {
		m.pendingClipboardAttach = false
		attachClipboardAction = true
	}
	m.mu.Unlock()

	ui.Column(c).
		Fill().
		Padding(12).
		Gap(10).
		Radius(12).
		Background(shellBg).
		Border(1, pal.BorderSubtle).
		InsetShadow(0, 1, 0, 0, topHighlight).
		Children(func() {
			// Top search / '?' quick-ask input bar.
			quickAskNow := isQuickAskInput(m.inputValue)
			badgeText := "快捷"
			badgeFG := pal.Active
			badgeBG := pal.Active.Alpha(0.16)
			if quickAskNow {
				badgeText = "? 提问"
				badgeFG = pal.Cooldown
				badgeBG = pal.Cooldown.Alpha(0.18)
			}

			ui.Row(c).
				FillWidth().
				AlignItems(ui.Center).
				Gap(8).
				Padding(6, 10).
				Radius(theme.Radius).
				Background(pal.Well).
				Border(1, pal.BorderSubtle).
				Children(func() {
					ui.Box(c).Padding(2, 7).Radius(4).Background(badgeBG).Border(1, badgeFG.Alpha(0.55)).Children(func() {
						ui.Text(c, badgeText).
							Font("monospace").
							FontFeatures("tnum").
							FontSize(11).
							Bold().
							TextColor(badgeFG).
							SingleLine()
					})

					in = ui.TextInput(c, &m.inputValue).
						Placeholder("搜索功能，或输入 ? 快捷提问…").
						Grow(1).
						AutoFocus().
						OnTextKey(func(k ui.TextKey) bool {
							switch k.Key {
							case ui.KeyEscape:
								m.Dismiss()
								return true
							case ui.KeyDown:
								if !isQuickAskInput(k.Text()) {
									m.moveSelection(1)
									return true
								}
							case ui.KeyUp:
								if !isQuickAskInput(k.Text()) {
									m.moveSelection(-1)
									return true
								}
							case ui.KeyV:
								if isQuickAskInput(k.Text()) && (k.Mods == (ui.Cmd|ui.Shift) || k.Mods == (ui.Ctrl|ui.Shift)) {
									if m.cb.ReadClipboardExplicit != nil {
										_ = m.AttachClipboardExplicit(nil)
									} else {
										m.mu.Lock()
										m.pendingClipboardAttach = true
										m.mu.Unlock()
									}
									return true
								}
							}
							return false
						})
					if pendingClear {
						in.ReplaceText(0, math.MaxInt, "")
					}

					ui.Text(c, "Alt+Space").
						Font("monospace").
						FontFeatures("tnum").
						FontSize(10.5).
						TextColor(pal.InkSecondary).
						Shrink(0).
						SingleLine()
				})

			m.mu.Lock()
			rawInput := m.inputValue
			attached := cloneClipboardPayload(m.attachedClipboard)
			errText := m.inlineError
			noticeText := m.inlineNotice
			m.mu.Unlock()

			if isQuickAskInput(rawInput) {
				// '?' Prefix Safe Draft Handoff Mode
				question := extractQuickAskQuestion(rawInput)
				ui.Column(c).
					Grow(1).
					FillWidth().
					Padding(10).
					Gap(8).
					Radius(theme.Radius).
					Background(pal.Surface).
					Border(1, pal.Cooldown.Alpha(0.5)).
					InsetShadow(0, 1, 0, 0, topHighlight).
					Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
							ui.Text(c, "快捷提问").
								FontSize(11.5).
								Bold().
								TextColor(pal.InkPrimary).
								SingleLine()
						})

						ui.Box(c).FillWidth().Padding(8, 10).Radius(theme.Radius).Background(pal.Well).Border(1, pal.BorderSubtle).Children(func() {
							preview := question
							color := pal.InkPrimary
							if preview == "" {
								preview = "输入问题，按 Enter 带入对话框…"
								color = pal.InkSecondary
							}
							ui.Text(c, preview).FontSize(12.5).TextColor(color)
						})

						if attached != nil {
							ui.Row(c).
								FillWidth().
								AlignItems(ui.Center).
								Justify(ui.SpaceBetween).
								Gap(8).
								Padding(6, 8).
								Radius(4).
								Background(pal.Well).
								Border(1, pal.Active.Alpha(0.55)).
								Children(func() {
									kindTag := "剪贴板文本"
									if attached.Kind == "screenshot" {
										kindTag = "剪贴板图片"
									}
									ui.Text(c, "["+kindTag+"·已脱敏] "+attached.RedactedPreview).
										Font("monospace").
										FontFeatures("tnum").
										FontSize(11).
										TextColor(pal.Active).
										Grow(1).
										SingleLine()
									if ui.Button(c, LauncherDetachClipboardLabel).Shrink(0).Clicked() {
										detachClipboardAction = true
									}
								})
						}

						ui.Spacer(c)

						ui.Row(c).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(8).Children(func() {
							if ui.Button(c, LauncherAttachClipboardLabel).Clicked() {
								attachClipboardAction = true
							}
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								if ui.Button(c, LauncherCancelLabel).Clicked() {
									dismissRequested = true
								}
								if ui.PrimaryButton(c, LauncherSendStudioLabel).Clicked() {
									submitRequested = true
								}
							})
						})
					})
			} else {
				// Standard < 5ms In-Memory Index Search Mode
				m.mu.Lock()
				m.ensureFilteredLocked()
				results := append([]LauncherItem(nil), m.filtered...)
				selIdx := m.selectedIdx
				m.mu.Unlock()

				ui.Scroll(c).Grow(1).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						if len(results) == 0 {
							ui.Box(c).FillWidth().Padding(14, 10).Radius(theme.Radius).Background(pal.Surface).Border(1, pal.BorderSubtle).Children(func() {
								ui.Text(c, "无匹配结果。输入 ? 可直接快捷提问。").FontSize(12).TextColor(pal.InkSecondary)
							})
							return
						}
						limit := min(len(results), maxLauncherVisibleResults)
						for i := range limit {
							item := results[i]
							selected := i == selIdx
							rowBg := pal.Surface
							rowBorder := pal.BorderSubtle
							if selected {
								rowBg = pal.Raised
								rowBorder = pal.Active.Alpha(0.7)
							}
							row := ui.Row(c).
								Key("cmd-"+item.ID).
								FillWidth().
								AlignItems(ui.Center).
								Justify(ui.SpaceBetween).
								Gap(8).
								Padding(7, 10).
								Radius(theme.Radius).
								Background(rowBg).
								Border(1, rowBorder)
							if row.Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(8).Grow(1).Children(func() {
									if item.Status != "" {
										sFG, _, sSym, _ := semanticStatusStyle(pal, item.Status)
										ui.Text(c, sSym).FontSize(11).TextColor(sFG).Shrink(0)
									}
									ui.Column(c).Grow(1).Gap(1).Children(func() {
										ui.Text(c, item.Title).FontSize(12.5).Bold().TextColor(pal.InkPrimary).SingleLine()
										if item.Subtitle != "" {
											ui.Text(c, item.Subtitle).FontSize(11).TextColor(pal.InkSecondary).SingleLine()
										}
									})
								})
								ui.Row(c).AlignItems(ui.Center).Gap(6).Shrink(0).Children(func() {
									if item.HighRisk {
										ui.Box(c).Padding(1, 5).Radius(4).Background(pal.FatalSoft).Border(1, pal.Fatal.Alpha(0.7)).Children(func() {
											ui.Text(c, "需确认").Font("monospace").FontFeatures("tnum").FontSize(10).Bold().TextColor(pal.Fatal).SingleLine()
										})
									}
									if item.Category != "" {
										ui.Text(c, item.Category).FontSize(10.5).TextColor(pal.InkSecondary).SingleLine()
									}
								})
							}).Clicked() {
								it := item
								clickedItem = &it
							}
						}
					})
				})
			}

			if errText != "" {
				ui.Box(c).FillWidth().Padding(6, 10).Radius(4).Background(pal.FatalSoft).Border(1, pal.Fatal.Alpha(0.75)).Children(func() {
					ui.Text(c, "◆ "+errText).FontSize(11.5).TextColor(pal.Fatal)
				})
			} else if noticeText != "" {
				ui.Box(c).FillWidth().Padding(5, 10).Radius(4).Background(pal.Well).Border(1, pal.BorderSubtle).Children(func() {
					ui.Text(c, noticeText).FontSize(11).TextColor(pal.InkSecondary)
				})
			}
		})

	if dismissRequested || c.Shortcut(0, ui.KeyEscape) {
		m.Dismiss()
		return
	}
	if detachClipboardAction {
		m.DetachClipboard()
		return
	}
	if attachClipboardAction {
		_ = m.AttachClipboardExplicit(c.ReadClipboard)
		return
	}

	clearWidget := func() {
		in.ReplaceText(0, math.MaxInt, "")
	}

	if clickedItem != nil {
		_ = m.executeItem(*clickedItem, clearWidget)
		return
	}
	if submitRequested || in.Submitted() {
		if isQuickAskInput(m.inputValue) {
			_ = m.commitQuickAsk(m.inputValue, clearWidget)
		} else {
			_ = m.executeSelectedCommand(clearWidget)
		}
	}
}

func (m *LauncherModel) readPrivacyShield() bool {
	if m.cb.ReadPrivacyShield != nil {
		cur := m.cb.ReadPrivacyShield()
		m.mu.Lock()
		m.privacyShield = cur
		m.mu.Unlock()
		return cur
	}
	if m.cb.ReadFlyoutSnapshot != nil {
		cur := m.cb.ReadFlyoutSnapshot().PrivacyShield
		m.mu.Lock()
		m.privacyShield = cur
		m.mu.Unlock()
		return cur
	}
	m.mu.Lock()
	cur := m.privacyShield
	m.mu.Unlock()
	return cur
}

func (m *LauncherModel) builtInItems() []LauncherItem {
	shieldOn := m.readPrivacyShield()
	privacyTitle := "开启隐藏敏感信息"
	privacySubtitle := "对截屏与敏感内容打码隐藏（当前：已关闭）"
	if shieldOn {
		privacyTitle = "关闭隐藏敏感信息"
		privacySubtitle = "恢复正常显示界面内容（当前：已开启）"
	}

	return []LauncherItem{
		{
			ID:       "studio.open",
			Title:    "打开对话",
			Subtitle: "打开主窗口并进入对话界面",
			Category: "常用",
			Keywords: []string{"studio", "chat", "composer", "工作台", "对话", "聊天"},
			Status:   "active",
			Action: func() error {
				m.ctrl.openStudio()
				return nil
			},
		},
		{
			ID:       "quotas.open",
			Title:    "查看账号额度",
			Subtitle: "查看各账号剩余额度与限流冷却状态",
			Category: "常用",
			Keywords: []string{"quota", "quotas", "429", "cooldown", "配额", "额度", "冷却"},
			Status:   "cooldown",
			Action: func() error {
				m.ctrl.navigate("cpaquota://open?workspace=quotas")
				m.ctrl.ensureWindow()
				return nil
			},
		},
		{
			ID:       "usage.open",
			Title:    "查看用量与费用",
			Subtitle: "查看调用次数、Token 消耗与费用统计",
			Category: "常用",
			Keywords: []string{"usage", "telemetry", "rps", "cost", "用量", "费用", "遥测"},
			Status:   "healthy",
			Action: func() error {
				m.ctrl.navigate("cpaquota://open?workspace=usage")
				m.ctrl.ensureWindow()
				return nil
			},
		},
		{
			ID:       "accounts.open",
			Title:    "打开服务管理",
			Subtitle: "管理账号列表、连接节点与服务配置",
			Category: "管理",
			Keywords: []string{"accounts", "nodes", "fleet", "v8", "admin", "账号", "节点", "服务", "管理"},
			Status:   "healthy",
			Action: func() error {
				m.ctrl.navigate("cpaquota://open?workspace=accounts")
				m.ctrl.ensureWindow()
				return nil
			},
		},
		{
			ID:       "privacy.toggle",
			Title:    privacyTitle,
			Subtitle: privacySubtitle,
			Category: "隐私",
			Keywords: []string{"privacy", "shield", "护盾", "隐私", "敏感信息", "打码", "隐藏", "切换", "开启", "关闭"},
			Action: func() error {
				cur := m.readPrivacyShield()
				next := !cur
				if m.cb.TogglePrivacyShield == nil {
					m.mu.Lock()
					m.privacyShield = next
					m.mu.Unlock()
					m.RefreshIndex()
					return nil
				}
				actual, err := m.cb.TogglePrivacyShield(next)
				if err != nil {
					return err
				}
				m.mu.Lock()
				m.privacyShield = actual
				m.mu.Unlock()
				m.RefreshIndex()
				return nil
			},
		},
		{
			ID:       "app.drain_quit",
			Title:    "退出 CPA Quota",
			Subtitle: "等待当前请求完成后安全退出应用",
			Category: "应用",
			Keywords: []string{"drain", "quit", "exit", "排空", "退出"},
			Action: func() error {
				m.ctrl.drainAndQuit()
				return nil
			},
		},
		{
			ID:       "mcp.grant15m",
			Title:    "授权外部工具临时写权限",
			Subtitle: "经弹窗确认后临时开放 15 分钟外部工具写权限",
			Category: "高级",
			Keywords: []string{"mcp", "grant", "lease", "write", "租约", "授权", "写权限", "外部工具"},
			Status:   "degraded",
			HighRisk: true,
			Action: func() error {
				if m.cb.GrantMCPWriteLease == nil {
					return ErrHighRiskConfirmRequired
				}
				return m.cb.GrantMCPWriteLease(defaultMCPWriteLeaseTTL)
			},
		},
		{
			ID:       "flight.shred",
			Title:    "清空本地请求录制",
			Subtitle: "经弹窗确认后不可逆清空所有本地请求录制数据",
			Category: "高级",
			Keywords: []string{"shred", "blackbox", "flight", "粉碎", "黑匣子", "清空", "录制"},
			Status:   "fatal",
			HighRisk: true,
			Action: func() error {
				if m.cb.ShredFlightRecorder == nil {
					return ErrHighRiskConfirmRequired
				}
				return m.cb.ShredFlightRecorder()
			},
		},
	}
}

func isQuickAskInput(raw string) bool {
	trimmed := strings.TrimLeft(raw, " \t")
	return strings.HasPrefix(trimmed, "?") || strings.HasPrefix(trimmed, "？")
}

func extractQuickAskQuestion(raw string) string {
	trimmed := strings.TrimLeft(raw, " \t")
	if strings.HasPrefix(trimmed, "?") {
		return strings.TrimSpace(strings.TrimPrefix(trimmed, "?"))
	}
	if strings.HasPrefix(trimmed, "？") {
		return strings.TrimSpace(strings.TrimPrefix(trimmed, "？"))
	}
	return strings.TrimSpace(raw)
}

func buildIndexedItem(item LauncherItem) indexedLauncherItem {
	titleLower := strings.ToLower(item.Title)
	subLower := strings.ToLower(item.Subtitle)
	catLower := strings.ToLower(item.Category)
	keyLower := strings.ToLower(strings.Join(item.Keywords, " "))
	return indexedLauncherItem{
		item:         item,
		titleLower:   titleLower,
		subLower:     subLower,
		catLower:     catLower,
		keyLower:     keyLower,
		combinedText: titleLower + " " + keyLower + " " + subLower + " " + catLower,
	}
}

func searchIndexedItems(index []indexedLauncherItem, query string) []LauncherItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		out := make([]LauncherItem, 0, len(index))
		for i := range index {
			if index[i].item.HighRisk {
				continue
			}
			out = append(out, index[i].item)
		}
		return out
	}

	type scored struct {
		item  LauncherItem
		score int
		order int
	}
	tokens := strings.Fields(q)
	matches := make([]scored, 0, min(len(index), 32))
	for i := range index {
		entry := &index[i]
		total := 0
		matchedAll := true
		for _, tok := range tokens {
			s := scoreIndexedToken(entry, tok)
			if s <= 0 {
				matchedAll = false
				break
			}
			total += s
		}
		if matchedAll {
			matches = append(matches, scored{item: entry.item, score: total, order: i})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].order < matches[j].order
	})

	out := make([]LauncherItem, len(matches))
	for i := range matches {
		out[i] = matches[i].item
	}
	return out
}

func scoreIndexedToken(entry *indexedLauncherItem, tok string) int {
	if strings.HasPrefix(entry.titleLower, tok) {
		return 120
	}
	if strings.Contains(entry.titleLower, tok) {
		return 95
	}
	if strings.Contains(entry.keyLower, tok) {
		return 85
	}
	if strings.Contains(entry.subLower, tok) {
		return 65
	}
	if strings.Contains(entry.catLower, tok) {
		return 55
	}
	if subseqScore := orderedSubsequenceScore(entry.combinedText, tok); subseqScore > 0 {
		return subseqScore
	}
	return 0
}

func orderedSubsequenceScore(haystack, needle string) int {
	if needle == "" {
		return 0
	}
	nRunes := []rune(needle)
	matched := 0
	consecutive := 0
	maxConsecutive := 0
	for _, r := range haystack {
		if r == nRunes[matched] {
			matched++
			consecutive++
			if consecutive > maxConsecutive {
				maxConsecutive = consecutive
			}
			if matched == len(nRunes) {
				return 25 + maxConsecutive*5
			}
		} else {
			consecutive = 0
		}
	}
	return 0
}

var (
	secretBearerRE = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretPrefixRE = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{12,}|AIza[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,})`)
	secretAssignRE = regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|refresh[_-]?token|token|secret|password)\s*([:=])\s*([^\s,;'"` + "`" + `]+)`)
	longOpaqueRE   = regexp.MustCompile(`\b[A-Za-z0-9+/_=-]{32,}\b`)
)

// RedactClipboardPreview sanitizes clipboard text before rendering any UI
// preview so bearer tokens, API keys, and opaque secrets are masked.
func RedactClipboardPreview(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = secretBearerRE.ReplaceAllString(s, "Bearer [已脱敏]")
	s = secretPrefixRE.ReplaceAllString(s, "[已脱敏密钥]")
	s = secretAssignRE.ReplaceAllString(s, "$1$2[已脱敏]")
	s = longOpaqueRE.ReplaceAllString(s, "[已脱敏凭证]")

	var b strings.Builder
	b.Grow(min(len(s), maxClipboardPreviewRunes*3))
	prevSpace := false
	runeCount := 0
	truncated := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				runeCount++
				prevSpace = true
			}
		} else {
			b.WriteRune(r)
			runeCount++
			prevSpace = false
		}
		if runeCount >= maxClipboardPreviewRunes {
			truncated = true
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if truncated {
		out += "…"
	}
	return out
}

func finalizeClipboardPayload(in ClipboardPayload) ClipboardPayload {
	out := in
	if out.Kind == "" {
		if out.ImageBytes > 0 || out.ImageSummary != "" {
			out.Kind = "screenshot"
		} else {
			out.Kind = "text"
		}
	}
	if out.Kind == "screenshot" {
		if strings.TrimSpace(out.RedactedPreview) == "" {
			if strings.TrimSpace(out.ImageSummary) != "" {
				out.RedactedPreview = RedactClipboardPreview(out.ImageSummary)
			} else if out.ImageBytes > 0 {
				out.RedactedPreview = fmt.Sprintf("截图 (%d KB)", max(1, (out.ImageBytes+512)/1024))
			}
		}
		return out
	}
	if strings.TrimSpace(out.RedactedPreview) == "" {
		out.RedactedPreview = RedactClipboardPreview(out.Text)
	} else {
		out.RedactedPreview = RedactClipboardPreview(out.RedactedPreview)
	}
	return out
}

func cloneClipboardPayload(in *ClipboardPayload) *ClipboardPayload {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func clearClipboardPayload(p *ClipboardPayload) {
	if p == nil {
		return
	}
	p.Kind = ""
	p.Text = ""
	p.ImageBytes = 0
	p.ImageSummary = ""
	p.RedactedPreview = ""
}

func cloneDraft(d StudioHandoffDraft) StudioHandoffDraft {
	out := d
	out.Clipboard = cloneClipboardPayload(d.Clipboard)
	return out
}
