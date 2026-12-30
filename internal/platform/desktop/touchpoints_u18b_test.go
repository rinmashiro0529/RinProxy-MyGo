package desktop

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestU18bFlyoutZeroHiddenPollingAndFourZoneDashboard(t *testing.T) {
	nowVal := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	now := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return nowVal
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		nowVal = nowVal.Add(d)
		clockMu.Unlock()
	}

	var (
		readCount       atomic.Int64
		subCount        atomic.Int64
		unsubCount      atomic.Int64
		invalidateCount atomic.Int64
		dismissCount    atomic.Int64

		studioOpened     atomic.Int64
		privacyToggles   atomic.Int64
		privacyState     atomic.Bool
		trippedThreadID  string
		flightEnabled    atomic.Bool
		flightToggles    atomic.Int64
		drainQuitCalls   atomic.Int64
		fallbackQuitCall atomic.Int64

		pushMu sync.Mutex
		pushFn func()
	)
	flightEnabled.Store(true)

	cb := HostCallbacks{
		OpenStudio: func() { studioOpened.Add(1) },
		ReadFlyoutSnapshot: func() FlyoutSnapshot {
			n := readCount.Add(1)
			return FlyoutSnapshot{
				GatewayAddr:     ":8317",
				GatewayOnline:   true,
				GatewayState:    "healthy",
				PrivacyShield:   privacyState.Load(),
				InFlightRPS:     0,
				InFlightStreams: 4,
				Nodes: []FederatedNodeSummary{
					{ID: "node-local", Name: "本地网关", Status: "active", LatencyMS: 12, ActiveStreams: 3},
					{ID: "node-tokyo", Name: "东京节点", Status: "cooldown", LatencyMS: 0, ActiveStreams: 0},
				},
				RunawayThreads: []RunawayThreadSummary{
					{ID: "th-runaway-9", Label: "agent-loop-9", IterationCount: 42},
				},
				MCPWriteLeaseActive:  false,
				MCPWriteLeaseSummary: "",
				QuotaPaces: []QuotaPaceItem{
					{AccountLabel: "acct-healthy", UsedFraction: 0.25, PaceDeltaFraction: -0.05, Status: "healthy", ResetHint: "5h"},
					{AccountLabel: "acct-429-hot", UsedFraction: 0.92, PaceDeltaFraction: 0.28, Status: "cooldown", ResetHint: "429 · 40s"},
					{AccountLabel: "acct-degraded", UsedFraction: 0.78, PaceDeltaFraction: 0.14, Status: "degraded", ResetHint: "1h 20m"},
					{AccountLabel: "acct-fatal", UsedFraction: 0.99, PaceDeltaFraction: 0.41, Status: "fatal", ResetHint: "已耗尽"},
				},
				FlightRecorderEnabled: flightEnabled.Load(),
				FreshnessTag:          fmt.Sprintf("快照 #%d", n),
			}
		},
		SubscribeFlyoutChanges: func(onChange func()) func() {
			subCount.Add(1)
			pushMu.Lock()
			pushFn = onChange
			pushMu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					unsubCount.Add(1)
				})
			}
		},
		TogglePrivacyShield: func(enabled bool) (bool, error) {
			privacyToggles.Add(1)
			privacyState.Store(enabled)
			return enabled, nil
		},
		TripRunawayThread: func(threadID string) error {
			trippedThreadID = threadID
			return nil
		},
		SetFlightRecorderEnabled: func(enabled bool) (bool, error) {
			flightToggles.Add(1)
			flightEnabled.Store(enabled)
			return enabled, nil
		},
		DrainAndQuit: func() { drainQuitCalls.Add(1) },
		Quit:         func() { fallbackQuitCall.Add(1) },
	}

	model := NewFlyoutModel(cb, FlyoutModelOptions{
		Now:               now,
		MinChangeInterval: 500 * time.Millisecond,
		Invalidate:        func() { invalidateCount.Add(1) },
		OnDismiss:         func() { dismissCount.Add(1) },
	})

	// 1. Strict U18b Zero Hidden Polling: while hidden, 0 snapshot reads, 0 timers,
	// 0 subscriptions, and 0 redraws even across simulated time advances.
	tt := ui.NewTesterWith(model.View, FlyoutWidth, FlyoutMaxHeight, ui.TesterOptions{Dark: true})
	tt.SetWindowHidden(true)
	for range 5 {
		advanceClock(30 * time.Second)
		tt.Advance(30 * time.Second)
		tt.Frame()
	}
	if readCount.Load() != 0 {
		t.Fatalf("U18b violation: expected 0 ReadFlyoutSnapshot calls while hidden, got %d", readCount.Load())
	}
	if subCount.Load() != 0 {
		t.Fatalf("U18b violation: expected 0 SubscribeFlyoutChanges calls while hidden, got %d", subCount.Load())
	}
	if invalidateCount.Load() != 0 {
		t.Fatalf("U18b violation: expected 0 invalidations while hidden, got %d", invalidateCount.Load())
	}
	if tt.FramePending() {
		t.Fatal("U18b violation: flyout scheduled an animation/timer frame while hidden")
	}

	// 2. OnShow triggers AT MOST 1 automatic snapshot read per open cycle (even with
	// repeated OnShow calls or simulated time passing without state changes).
	tt.SetWindowHidden(false)
	tt.SetFocused(true)
	model.OnShow()
	model.OnShow() // duplicate in same cycle must coalesce
	tt.Frame()
	advanceClock(10 * time.Second)
	tt.Advance(10 * time.Second)
	tt.Frame()

	if readCount.Load() != 1 {
		t.Fatalf("U18b violation: expected at most 1 automatic ReadFlyoutSnapshot in open cycle, got %d", readCount.Load())
	}
	if subCount.Load() != 1 || unsubCount.Load() != 0 {
		t.Fatalf("expected active visible subscription (sub=%d unsub=%d)", subCount.Load(), unsubCount.Load())
	}

	// Verify all 4 zones render plain Chinese labels, honest metrics, and Top 3 quota remaining bars.
	requiredTexts := []string{
		":8317",
		"快照 #1",
		FlyoutOpenStudioLabel,
		FlyoutPrivacyShieldLabel,
		"本机代理",
		"处理中 4 个请求",
		"本地网关",
		"12ms · 处理中 3",
		"东京节点",
		"agent-loop-9",
		FlyoutTripRunawayLabel,
		"账号剩余额度",
		"acct-fatal",
		"剩余 1%",
		"acct-429-hot",
		"剩余 8%",
		"acct-degraded",
		"剩余 22%",
		FlyoutFlightSwitchLabel,
		FlyoutDrainQuitLabel,
	}
	for _, want := range requiredTexts {
		if !tt.HasText(want) {
			t.Fatalf("expected flyout to render %q; got texts=%v", want, tt.Texts())
		}
	}
	// Forbidden jargon, fake zero metrics, and removed high-risk buttons must never render in flyout.
	forbiddenTexts := []string{
		"0.0 RPS",
		"0ms · 0流",
		"Pace Δ",
		"覆盖窗 5m",
		"本机入口 · 联邦 /v8",
		FlyoutShredBlackboxLabel,
		FlyoutGrantMCPLeaseLabel,
		"粉碎黑匣子",
		"授予 15m MCP 写租约",
		"优雅排空并退出",
	}
	for _, bad := range forbiddenTexts {
		if tt.HasText(bad) {
			t.Fatalf("expected flyout NOT to render %q; got texts=%v", bad, tt.Texts())
		}
	}
	// Top-3 cap must omit the least urgent 4th account ("acct-healthy").
	if tt.HasText("acct-healthy") {
		t.Fatalf("expected QuotaPaces to cap at Top 3 urgent items, but found acct-healthy in %v", tt.Texts())
	}

	// 3. Interactive actions across Zones ①, ②, ③, ④.
	if err := tt.Click(FlyoutPrivacyShieldLabel); err != nil {
		t.Fatalf("click privacy shield: %v", err)
	}
	if privacyToggles.Load() != 1 || !privacyState.Load() {
		t.Fatalf("expected privacy shield toggle on, toggles=%d state=%v", privacyToggles.Load(), privacyState.Load())
	}
	if !tt.HasText("隐私打码中") {
		t.Fatalf("expected privacy active pill 隐私打码中, got texts=%v", tt.Texts())
	}

	if err := tt.Click(FlyoutTripRunawayLabel); err != nil {
		t.Fatalf("click runaway trip: %v", err)
	}
	if trippedThreadID != "th-runaway-9" {
		t.Fatalf("expected TripRunawayThread(th-runaway-9), got %q", trippedThreadID)
	}

	if err := tt.Click(FlyoutFlightSwitchLabel); err != nil {
		t.Fatalf("click flight recorder switch: %v", err)
	}
	if flightToggles.Load() != 1 || flightEnabled.Load() {
		t.Fatalf("expected FlightRecorder toggled off (toggles=%d enabled=%v)", flightToggles.Load(), flightEnabled.Load())
	}

	// 4. Low-frequency push notification while visible coalesces rapid bursts and refreshes once after window.
	pushMu.Lock()
	capturedPush := pushFn
	pushMu.Unlock()
	if capturedPush == nil {
		t.Fatal("expected SubscribeFlyoutChanges callback to be captured")
	}
	// Burst inside minChangeInterval (now is already +10s from OnShow; first push succeeds, immediate second coalesces).
	capturedPush()
	capturedPush()
	capturedPush()
	if readCount.Load() != 2 {
		t.Fatalf("expected coalesced single low-freq refresh on visible burst, got readCount=%d", readCount.Load())
	}

	// 5. OnHide detaches subscription IMMEDIATELY; stale pushes & time advances while hidden cause 0 reads & 0 redraws.
	invBeforeHide := invalidateCount.Load()
	model.OnHide()
	tt.SetWindowHidden(true)
	if unsubCount.Load() != 1 {
		t.Fatalf("expected OnHide to detach subscription immediately, unsubCount=%d", unsubCount.Load())
	}

	advanceClock(2 * time.Minute)
	capturedPush()
	capturedPush()
	tt.Advance(2 * time.Minute)
	tt.Frame()
	if readCount.Load() != 2 {
		t.Fatalf("U18b violation: expected 0 ReadFlyoutSnapshot calls after OnHide, got %d", readCount.Load())
	}
	if invalidateCount.Load() != invBeforeHide {
		t.Fatalf("U18b violation: expected 0 redraw invalidations after OnHide, got %d -> %d", invBeforeHide, invalidateCount.Load())
	}

	// 6. Second open cycle triggers 1 sync, clicking DrainAndQuit dispatches DrainAndQuit and dismisses.
	tt.SetWindowHidden(false)
	model.OnShow()
	tt.Frame()
	if readCount.Load() != 3 || subCount.Load() != 2 {
		t.Fatalf("expected second open cycle sync=3 sub=2, got read=%d sub=%d", readCount.Load(), subCount.Load())
	}
	if err := tt.Click(FlyoutDrainQuitLabel); err != nil {
		t.Fatalf("click drain quit: %v", err)
	}
	if drainQuitCalls.Load() != 1 || fallbackQuitCall.Load() != 0 || model.IsVisible() {
		t.Fatalf("expected DrainAndQuit=1 Quit=0 visible=false, got drain=%d quit=%d visible=%v", drainQuitCalls.Load(), fallbackQuitCall.Load(), model.IsVisible())
	}
	if unsubCount.Load() != 2 {
		t.Fatalf("expected dismiss after DrainAndQuit to detach subscription, unsub=%d", unsubCount.Load())
	}

	// 7. OpenStudio click & Escape dismiss + Quit fallback when DrainAndQuit is nil.
	model.OnShow()
	tt.Frame()
	if err := tt.Click(FlyoutOpenStudioLabel); err != nil {
		t.Fatalf("click open studio: %v", err)
	}
	if studioOpened.Load() != 1 || model.IsVisible() {
		t.Fatalf("expected OpenStudio=1 and hidden flyout, got studio=%d visible=%v", studioOpened.Load(), model.IsVisible())
	}

	model.OnShow()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	if model.IsVisible() || dismissCount.Load() < 3 {
		t.Fatalf("expected Escape to dismiss flyout cleanly, visible=%v dismiss=%d", model.IsVisible(), dismissCount.Load())
	}

	// Verify Zone ④ fallback to Quit when DrainAndQuit is unset.
	var onlyQuitCalled int
	fallbackModel := NewFlyoutModel(HostCallbacks{
		Quit: func() { onlyQuitCalled++ },
	})
	fallbackModel.OnShow()
	ttFallback := ui.NewTester(fallbackModel.View, FlyoutWidth, FlyoutMaxHeight)
	if err := ttFallback.Click(FlyoutDrainQuitLabel); err != nil {
		t.Fatalf("click fallback quit: %v", err)
	}
	if onlyQuitCalled != 1 {
		t.Fatalf("expected DrainAndQuit unset to fall back to Quit, got %d", onlyQuitCalled)
	}
}

func TestAltSpaceLauncherFastSearchAndHighRiskL3Confirm(t *testing.T) {
	// Populate 300 in-memory items to validate < 5ms search SLA under realistic load.
	dynamicItems := make([]LauncherItem, 0, 300)
	for i := range 300 {
		dynamicItems = append(dynamicItems, LauncherItem{
			ID:       fmt.Sprintf("node-%03d", i),
			Title:    fmt.Sprintf("联邦节点 region-%03d", i),
			Subtitle: fmt.Sprintf("https://node-%03d.internal:8317/v8", i),
			Category: "节点",
			Keywords: []string{"federated", "v8", fmt.Sprintf("tokyo-%03d", i)},
			Status:   "healthy",
		})
	}

	var confirmAllowed atomic.Bool
	var confirmCalls atomic.Int64
	var leaseCalls atomic.Int64
	var dismissCalls atomic.Int64

	model := NewLauncherModel(HostCallbacks{
		ListLauncherItems: func() []LauncherItem { return dynamicItems },
		ConfirmHighRiskAction: func(item LauncherItem) (bool, error) {
			confirmCalls.Add(1)
			return confirmAllowed.Load(), nil
		},
		GrantMCPWriteLease: func(ttl time.Duration) error {
			leaseCalls.Add(1)
			return nil
		},
	}, LauncherModelOptions{
		OnDismiss: func() { dismissCalls.Add(1) },
	})

	// Benchmark/assert < 5ms in-memory fuzzy search latency.
	queries := []string{"tokyo-247", "429", "mcp 租约", "shred", "region-099"}
	for _, q := range queries {
		start := time.Now()
		hits := model.Search(q)
		elapsed := time.Since(start)
		if len(hits) == 0 {
			t.Fatalf("expected non-empty hits for query %q", q)
		}
		if elapsed >= 5*time.Millisecond {
			t.Fatalf("search for %q exceeded < 5ms budget: took %v", q, elapsed)
		}
	}
	if top := model.Search("tokyo-247")[0]; top.ID != "node-247" {
		t.Fatalf("expected top fuzzy match node-247, got %+v", top)
	}

	// Empty search hides high-risk commands and never exposes deep links as subtitles.
	for _, it := range model.Search("") {
		if it.HighRisk {
			t.Fatalf("expected high-risk item %q hidden from empty default list", it.ID)
		}
		if strings.Contains(it.Subtitle, "cpaquota://") {
			t.Fatalf("expected natural Chinese subtitle for %q, got %q", it.ID, it.Subtitle)
		}
	}

	// Verify high-risk write routes through host confirm callback.
	model.OnShow()
	tt := ui.NewTesterWith(model.View, LauncherWidth, LauncherHeight, ui.TesterOptions{Dark: true})
	tt.SetFocused(true)
	tt.Type("mcp 租约")
	if !tt.HasText("授权外部工具临时写权限") || !tt.HasText("需确认") {
		t.Fatalf("expected high-risk MCP lease command with 需确认 badge, got %v", tt.Texts())
	}

	// Denied by L3 confirmation -> must NOT execute and must remain open.
	confirmAllowed.Store(false)
	tt.Key(0, ui.KeyEnter)
	if confirmCalls.Load() != 1 || leaseCalls.Load() != 0 || !model.IsVisible() {
		t.Fatalf("expected denied L3 confirm to block write and keep launcher open (confirm=%d lease=%d visible=%v)", confirmCalls.Load(), leaseCalls.Load(), model.IsVisible())
	}

	// Approved by L3 confirmation -> executes once and hides cleanly.
	confirmAllowed.Store(true)
	tt.Key(0, ui.KeyEnter)
	if confirmCalls.Load() != 2 || leaseCalls.Load() != 1 || model.IsVisible() || dismissCalls.Load() != 1 {
		t.Fatalf("expected approved L3 confirm to execute and hide (confirm=%d lease=%d visible=%v dismiss=%d)", confirmCalls.Load(), leaseCalls.Load(), model.IsVisible(), dismissCalls.Load())
	}

	// Esc and Blur both dismiss standard launcher cleanly; KeyDown/KeyUp navigate results.
	model.OnShow()
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyEscape)
	if model.IsVisible() {
		t.Fatal("expected Escape to dismiss launcher")
	}
	model.OnShow()
	model.OnBlur()
	if model.IsVisible() {
		t.Fatal("expected OnBlur to dismiss launcher outside handoff commit")
	}
}

func TestAltSpaceLauncherQuestionPrefixSafeHandoffAtomicity(t *testing.T) {
	const rawSecret = "sk-live-secret999888777666"
	const questionInput = "? 分析 429 退避"

	var (
		clipboardReads atomic.Int64
		ensureCalls    atomic.Int64
		commitCalls    atomic.Int64
		dismissCalls   atomic.Int64
		refocusCalls   atomic.Int64
		failCommit     atomic.Bool
		lastDraft      StudioHandoffDraft
		model          *LauncherModel
	)
	failCommit.Store(true)

	model = NewLauncherModel(HostCallbacks{
		EnsureWindow: func() {
			ensureCalls.Add(1)
			// Simulate real OS focus transfer from launcher panel to main window
			// triggering OnBlur while CommitStudioHandoff has not yet confirmed!
			model.OnBlur()
		},
		ReadClipboardExplicit: func() (ClipboardPayload, error) {
			clipboardReads.Add(1)
			return ClipboardPayload{
				Kind: "text",
				Text: "Authorization: Bearer " + rawSecret + "\nHTTP 429 Retry-After: 30",
			}, nil
		},
		CommitStudioHandoff: func(draft StudioHandoffDraft) error {
			commitCalls.Add(1)
			lastDraft = draft
			if failCommit.Load() {
				return errors.New("对话输入框尚未就绪")
			}
			return nil
		},
	}, LauncherModelOptions{
		OnDismiss: func() { dismissCalls.Add(1) },
		OnRefocus: func() { refocusCalls.Add(1) },
	})

	model.OnShow()
	tt := ui.NewTesterWith(model.View, LauncherWidth, LauncherHeight, ui.TesterOptions{Dark: true})
	tt.SetFocused(true)
	tt.Type(questionInput)

	// 1. Zero silent clipboard snooping when entering '?' mode without explicit action.
	tt.Advance(2 * time.Second)
	tt.Frame()
	if clipboardReads.Load() != 0 {
		t.Fatalf("privacy violation: expected 0 silent clipboard reads in '?' mode, got %d", clipboardReads.Load())
	}
	if !tt.HasText("? 提问") || !tt.HasText("分析 429 退避") {
		t.Fatalf("expected '?' quick-ask mode UI, got texts=%v", tt.Texts())
	}
	if tt.HasText("? Studio") || tt.HasText("原子草稿移交") || tt.HasText("草稿槽待确认") {
		t.Fatalf("expected dev jargon removed from '?' mode, got texts=%v", tt.Texts())
	}

	// 2. Failed CommitStudioHandoff MUST preserve user's original input, keep launcher
	// visible (even though EnsureWindow fired OnBlur!), preserve handoff slot, and show inline error.
	tt.Key(0, ui.KeyEnter)
	if ensureCalls.Load() != 1 || commitCalls.Load() != 1 {
		t.Fatalf("expected EnsureWindow=1 CommitStudioHandoff=1, got ensure=%d commit=%d", ensureCalls.Load(), commitCalls.Load())
	}
	if clipboardReads.Load() != 0 {
		t.Fatalf("privacy violation: Enter in '?' mode must not silently read clipboard, got %d", clipboardReads.Load())
	}
	if !model.IsVisible() || dismissCalls.Load() != 0 {
		t.Fatalf("failed CommitStudioHandoff must keep launcher visible (visible=%v dismiss=%d)", model.IsVisible(), dismissCalls.Load())
	}
	if refocusCalls.Load() != 1 {
		t.Fatalf("expected failed CommitStudioHandoff to refocus launcher, got %d", refocusCalls.Load())
	}
	if model.InputValue() != questionInput {
		t.Fatalf("failed CommitStudioHandoff lost or altered input: got %q, want %q", model.InputValue(), questionInput)
	}
	if _, hasPending := model.PendingHandoff(); !hasPending {
		t.Fatal("expected one-time handoff slot to remain staged on failed commit")
	}
	if !tt.HasText("对话输入框尚未就绪") {
		t.Fatalf("expected inline error rendered on failed commit, got texts=%v", tt.Texts())
	}

	// 3. Explicit user click on [吸附剪贴板] reads clipboard ONCE and redacts secret in preview.
	if err := tt.Click(LauncherAttachClipboardLabel); err != nil {
		t.Fatalf("click attach clipboard: %v", err)
	}
	if clipboardReads.Load() != 1 {
		t.Fatalf("expected exactly 1 explicit clipboard read after clicking %q, got %d", LauncherAttachClipboardLabel, clipboardReads.Load())
	}
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, rawSecret) {
			t.Fatalf("secret leak: unredacted clipboard secret rendered in preview: %q", txt)
		}
	}
	if !tt.HasText("已脱敏") {
		t.Fatalf("expected redacted preview marker in texts=%v", tt.Texts())
	}

	// 4. Successful CommitStudioHandoff atomically clears input, clears one-time memory
	// handoff slot, hides launcher, and NEVER logs '?' query or clipboard into history.
	failCommit.Store(false)
	if err := tt.Click(LauncherSendStudioLabel); err != nil {
		t.Fatalf("click send studio: %v", err)
	}
	if commitCalls.Load() != 2 || ensureCalls.Load() != 2 {
		t.Fatalf("expected second commit attempt (ensure=%d commit=%d)", ensureCalls.Load(), commitCalls.Load())
	}
	if lastDraft.Query != "分析 429 退避" || lastDraft.Token == "" || lastDraft.Clipboard == nil {
		t.Fatalf("unexpected committed draft payload: %+v", lastDraft)
	}
	if model.InputValue() != "" {
		t.Fatalf("expected launcher input cleared after confirmed commit, got %q", model.InputValue())
	}
	if _, hasPending := model.PendingHandoff(); hasPending {
		t.Fatal("expected one-time handoff slot cleared after confirmed commit")
	}
	if model.IsVisible() || dismissCalls.Load() != 1 {
		t.Fatalf("expected launcher hidden after confirmed commit (visible=%v dismiss=%d)", model.IsVisible(), dismissCalls.Load())
	}
	if hist := model.RecentHistory(); len(hist) != 0 {
		t.Fatalf("privacy violation: '?' query must never be logged to history, got %v", hist)
	}
}

func TestTouchpointsLightDarkAndVibrancyVisualIsomorphism(t *testing.T) {
	flyout := NewFlyoutModel(HostCallbacks{
		ReadFlyoutSnapshot: func() FlyoutSnapshot {
			return FlyoutSnapshot{
				GatewayAddr:   ":8317",
				GatewayOnline: true,
				GatewayState:  "cooldown",
			}
		},
	})
	launcher := NewLauncherModel(HostCallbacks{})

	for _, dark := range []bool{true, false} {
		for _, vib := range []bool{true, false} {
			flyout.OnShow()
			tf := ui.NewTesterWith(flyout.View, FlyoutWidth, FlyoutDefaultHeight, ui.TesterOptions{Dark: dark})
			tf.SetVibrancy(vib)
			tf.Frame()
			if tf.Image() == nil {
				t.Fatalf("flyout failed to render image (dark=%v vibrancy=%v)", dark, vib)
			}
			flyout.OnHide()

			launcher.OnShow()
			tl := ui.NewTesterWith(launcher.View, LauncherWidth, LauncherHeight, ui.TesterOptions{Dark: dark})
			tl.SetVibrancy(vib)
			tl.Frame()
			if tl.Image() == nil {
				t.Fatalf("launcher failed to render image (dark=%v vibrancy=%v)", dark, vib)
			}
			launcher.OnHide()
		}
	}
}

func TestHighRiskActionsRequireConfirmCallback(t *testing.T) {
	// 1. Launcher: built-in HighRisk items with bound Action MUST fail closed with
	// ErrHighRiskConfirmRequired when ConfirmHighRiskAction is nil.
	var shredCalls, leaseCalls atomic.Int64
	launcher := NewLauncherModel(HostCallbacks{
		ShredFlightRecorder: func() error {
			shredCalls.Add(1)
			return nil
		},
		GrantMCPWriteLease: func(time.Duration) error {
			leaseCalls.Add(1)
			return nil
		},
	})
	launcher.OnShow()
	launcher.SetInput("清空本地请求录制")
	if err := launcher.Submit(); !errors.Is(err, ErrHighRiskConfirmRequired) {
		t.Fatalf("expected ErrHighRiskConfirmRequired for launcher flight.shred without confirm callback, got %v", err)
	}
	if shredCalls.Load() != 0 || !launcher.IsVisible() {
		t.Fatalf("expected flight.shred blocked and launcher open, shredCalls=%d visible=%v", shredCalls.Load(), launcher.IsVisible())
	}

	launcher.SetInput("授权外部工具临时写权限")
	if err := launcher.Submit(); !errors.Is(err, ErrHighRiskConfirmRequired) {
		t.Fatalf("expected ErrHighRiskConfirmRequired for launcher mcp.grant15m without confirm callback, got %v", err)
	}
	if leaseCalls.Load() != 0 || !launcher.IsVisible() {
		t.Fatalf("expected mcp.grant15m blocked and launcher open, leaseCalls=%d visible=%v", leaseCalls.Load(), launcher.IsVisible())
	}

	// 2. Flyout: idle proxy shows 运行中 (never fake 0.0 RPS), active MCP write lease renders
	// read-only warning banner without grant/shred buttons, and empty quota reports unknown state.
	flyout := NewFlyoutModel(HostCallbacks{
		ReadFlyoutSnapshot: func() FlyoutSnapshot {
			return FlyoutSnapshot{
				GatewayAddr:          ":8317",
				GatewayOnline:        true,
				GatewayState:         "healthy",
				MCPWriteLeaseActive:  true,
				MCPWriteLeaseSummary: "15 分钟内有效",
			}
		},
	})
	flyout.OnShow()
	tf := ui.NewTesterWith(flyout.View, FlyoutWidth, FlyoutMaxHeight, ui.TesterOptions{Dark: true})
	if !tf.HasText("账号额度尚未同步（状态未知）") {
		t.Fatalf("expected honest unsynced quota notice when QuotaPaces empty, got texts=%v", tf.Texts())
	}
	if !tf.HasText("运行中") || tf.HasText("0.0 RPS") {
		t.Fatalf("expected idle flyout to render 运行中 without fake 0.0 RPS, got texts=%v", tf.Texts())
	}
	if !tf.HasText("外部工具临时写权限生效中") {
		t.Fatalf("expected active MCP write lease banner in flyout, got texts=%v", tf.Texts())
	}
	if tf.HasText(FlyoutShredBlackboxLabel) || tf.HasText(FlyoutGrantMCPLeaseLabel) {
		t.Fatalf("expected shred and grant buttons removed from flyout, got texts=%v", tf.Texts())
	}
}

func TestLauncherPrivacyShieldBidirectionalToggle(t *testing.T) {
	// Case A: backed by host ReadFlyoutSnapshot + TogglePrivacyShield.
	var shield atomic.Bool
	var toggleArgs []bool
	launcher := NewLauncherModel(HostCallbacks{
		ReadFlyoutSnapshot: func() FlyoutSnapshot {
			return FlyoutSnapshot{PrivacyShield: shield.Load()}
		},
		TogglePrivacyShield: func(enabled bool) (bool, error) {
			toggleArgs = append(toggleArgs, enabled)
			shield.Store(enabled)
			return enabled, nil
		},
	})

	launcher.OnShow()
	hits := launcher.Search("隐藏敏感信息")
	if len(hits) == 0 || hits[0].Title != "开启隐藏敏感信息" {
		t.Fatalf("expected initial privacy item title 开启隐藏敏感信息, got %+v", hits)
	}

	launcher.SetInput("隐藏敏感信息")
	if err := launcher.Submit(); err != nil {
		t.Fatalf("first privacy toggle failed: %v", err)
	}
	if !shield.Load() {
		t.Fatal("expected privacy shield enabled after first toggle")
	}

	launcher.OnShow()
	hits = launcher.Search("隐藏敏感信息")
	if len(hits) == 0 || hits[0].Title != "关闭隐藏敏感信息" {
		t.Fatalf("expected enabled privacy item title 关闭隐藏敏感信息, got %+v", hits)
	}

	launcher.SetInput("隐藏敏感信息")
	if err := launcher.Submit(); err != nil {
		t.Fatalf("second privacy toggle failed: %v", err)
	}
	if shield.Load() {
		t.Fatal("expected privacy shield disabled after second toggle")
	}
	if len(toggleArgs) != 2 || !toggleArgs[0] || toggleArgs[1] {
		t.Fatalf("expected toggle sequence [true, false], got %v", toggleArgs)
	}

	// External state flip (e.g. from tray flyout or web topbar) syncs on next OnShow.
	shield.Store(true)
	launcher.OnShow()
	hits = launcher.Search("隐藏敏感信息")
	if len(hits) == 0 || hits[0].Title != "关闭隐藏敏感信息" {
		t.Fatalf("expected external shield state to sync title on OnShow, got %+v", hits)
	}

	// Case B: without ReadFlyoutSnapshot, internal state still toggles bidirectionally.
	var localArgs []bool
	localLauncher := NewLauncherModel(HostCallbacks{
		TogglePrivacyShield: func(enabled bool) (bool, error) {
			localArgs = append(localArgs, enabled)
			return enabled, nil
		},
	})
	localLauncher.OnShow()
	localLauncher.SetInput("隐藏敏感信息")
	if err := localLauncher.Submit(); err != nil {
		t.Fatalf("local first toggle failed: %v", err)
	}
	localLauncher.OnShow()
	localLauncher.SetInput("隐藏敏感信息")
	if err := localLauncher.Submit(); err != nil {
		t.Fatalf("local second toggle failed: %v", err)
	}
	if len(localArgs) != 2 || !localArgs[0] || localArgs[1] {
		t.Fatalf("expected local toggle sequence [true, false], got %v", localArgs)
	}
}

func TestLauncherScreenshotHandoffPreservesDraftOnError(t *testing.T) {
	const inputText = "? 帮我排查这张报错截图"
	screenshotErr := errors.New("已打开对话窗口，请按 Ctrl+V 直接粘贴剪贴板图片")

	var dismissCalls atomic.Int64
	launcher := NewLauncherModel(HostCallbacks{
		ReadClipboardExplicit: func() (ClipboardPayload, error) {
			return ClipboardPayload{
				Kind:            "screenshot",
				ImageBytes:      4096,
				ImageSummary:    "剪贴板截图 (4 KB)",
				RedactedPreview: "剪贴板截图 (4 KB)",
			}, nil
		},
		CommitStudioHandoff: func(draft StudioHandoffDraft) error {
			if draft.Clipboard != nil && draft.Clipboard.Kind == "screenshot" {
				return screenshotErr
			}
			return nil
		},
	}, LauncherModelOptions{
		OnDismiss: func() { dismissCalls.Add(1) },
	})

	launcher.OnShow()
	launcher.SetInput(inputText)
	if err := launcher.AttachClipboardExplicit(nil); err != nil {
		t.Fatalf("attach screenshot payload: %v", err)
	}
	if err := launcher.Submit(); !errors.Is(err, screenshotErr) {
		t.Fatalf("expected screenshot handoff error, got %v", err)
	}
	if launcher.InputValue() != inputText {
		t.Fatalf("expected original input preserved on screenshot error, got %q", launcher.InputValue())
	}
	if !launcher.IsVisible() || dismissCalls.Load() != 0 {
		t.Fatalf("expected launcher kept open on screenshot error, visible=%v dismiss=%d", launcher.IsVisible(), dismissCalls.Load())
	}
	if launcher.InlineError() != screenshotErr.Error() {
		t.Fatalf("expected inline error %q, got %q", screenshotErr.Error(), launcher.InlineError())
	}
	if _, ok := launcher.PendingHandoff(); !ok {
		t.Fatal("expected pending handoff slot retained when screenshot commit fails")
	}
}
