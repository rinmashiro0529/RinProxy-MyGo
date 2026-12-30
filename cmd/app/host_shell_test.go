package main

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/platform/desktop"
	"cpa-quota-mygo/internal/platform/input"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestDispatchSubcommandPreDispatch(t *testing.T) {
	tests := []struct {
		name        string
		exe         string
		args        []string
		wantHandled bool
		wantKind    cliCmdKind
	}{
		{"gui_no_args", "cpa-quota-mygo.exe", nil, false, cmdNone},
		{"preview_helper_passthrough", "cpa-quota-mygo.exe", []string{"--cpa-preview-helper"}, false, cmdNone},
		{"deeplink_passthrough", "cpa-quota-mygo.exe", []string{"cpaquota://open?workspace=quotas"}, false, cmdNone},
		{"gateway_flag", "cpa-quota-mygo.exe", []string{"--gateway"}, true, cmdGateway},
		{"gateway_flag_value", "cpa-quota-mygo.exe", []string{"--gateway=127.0.0.1:8317"}, true, cmdGateway},
		{"cpa_gateway_addr", "cpa-quota-mygo.exe", []string{"cpa", "gateway", "--addr", "127.0.0.1:9000"}, true, cmdGateway},
		{"cpa_status", "cpa-quota-mygo.exe", []string{"cpa", "status"}, true, cmdStatus},
		{"cpa_flight_recorder", "cpa-quota-mygo.exe", []string{"cpa", "flight-recorder", "shred"}, true, cmdFlightRecorder},
		{"mcp_future_subcommand", "cpa-quota-mygo.exe", []string{"mcp", "grant"}, true, cmdFutureDisabled},
		{"cpa_multicall_binary", "/usr/local/bin/cpa", []string{"claude"}, true, cmdLaunchTool},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, handled := parseSubcommand(tt.exe, tt.args)
			if handled != tt.wantHandled || cmd.kind != tt.wantKind {
				t.Fatalf("parseSubcommand(%q, %v) = (%+v, %v), want kind=%v handled=%v",
					tt.exe, tt.args, cmd, handled, tt.wantKind, tt.wantHandled)
			}
			if tt.wantKind == cmdFutureDisabled {
				var stderr bytes.Buffer
				handledExec, code := dispatchSubcommand(tt.exe, tt.args, &stderr)
				if !handledExec || code != 2 || stderr.Len() == 0 {
					t.Fatalf("expected exit 2 for future subcommand, got handled=%v code=%d stderr=%q",
						handledExec, code, stderr.String())
				}
			}
		})
	}
}

type orderDrainer struct {
	steps *[]string
}

func (d orderDrainer) BeginDrain() { *d.steps = append(*d.steps, "BeginDrain") }
func (d orderDrainer) Drain(ctx context.Context) error {
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("missing 10s drain deadline")
	}
	*d.steps = append(*d.steps, "Drain")
	return nil
}

func TestHostWindowSessionGenerationsDraftsAndShutdownDrain(t *testing.T) {
	opts := mainWindowOptions()
	if opts.Width != 1280 || opts.Height != 840 || opts.MinWidth != 840 || opts.MinHeight != 600 ||
		opts.TitleBarStyle != mygo.TitleBarHiddenInset || opts.TitleBarHeight != 40 ||
		opts.BackgroundColor != "light-dark(#faf8f4, #151514)" || opts.Vibrancy != mygo.VibrancySidebar ||
		!opts.DisablePageFileDrop || !opts.Hidden || opts.StateKey != "main" || opts.URL != "/" {
		t.Fatalf("unexpected mainWindowOptions: %+v", opts)
	}

	session := NewHostWindowSession()
	secretReg := input.NewSearch(func(context.Context, uintptr, string) ([]byte, bool, error) {
		return []byte("search-secret-token"), false, nil
	}, time.Now, time.Minute)
	confirmReg := input.NewConfirm(func(context.Context, uintptr, ports.ConfirmPlan) (bool, error) {
		return true, nil
	}, time.Now)

	session.RegisterRegistry(secretReg.InvalidateOwner, secretReg.Reset)
	session.RegisterRegistry(confirmReg.InvalidateOwner, confirmReg.Reset)

	// Generation 1 attaches window 0x1111.
	page1 := new(mygo.Page)
	gen1 := session.AttachWindow(nil, page1, 0x1111)
	if gen1 != 1 || session.HWND() != 0x1111 || session.OwnerPtr().Load() != page1 {
		t.Fatalf("unexpected generation 1 state: gen=%d hwnd=%#x", gen1, session.HWND())
	}

	// Issue secret and confirm handles bound to HWND 0x1111, and save a non-secret prompt draft.
	sh, err := secretReg.Prompt(context.Background(), 0x1111, "https://api.exa.invalid")
	if err != nil {
		t.Fatal(err)
	}
	plan := ports.ConfirmPlan{Action: "resetQuota", Target: "https://cpa.invalid", Summary: "reset idx-1", RiskLevel: "L3"}
	ch, err := confirmReg.PromptConfirm(context.Background(), 0x1111, plan)
	if err != nil {
		t.Fatal(err)
	}
	session.SaveDraft("studio:composer", "未发送的长 Prompt 草稿内容")

	// Closing Window 1 detaches ownership, advances generation, invalidates 0x1111 handles,
	// while keeping the non-secret prompt draft alive in memory for tray reopen.
	gen2 := session.DetachWindow(nil, page1, 0x1111)
	if gen2 != 2 || session.HWND() != 0 || session.OwnerPtr().Load() != nil {
		t.Fatalf("expected detached state at gen 2, got gen=%d hwnd=%#x", gen2, session.HWND())
	}
	if _, err := secretReg.Consume(0x1111, "https://api.exa.invalid", sh.HandleID); !errors.Is(err, input.ErrHandle) {
		t.Fatalf("expected old window secret handle invalidated on OnClosed, got %v", err)
	}
	if err := confirmReg.ConsumeConfirm(0x1111, plan.Hash(), ch.HandleID); !errors.Is(err, input.ErrHandle) {
		t.Fatalf("expected old window confirm handle invalidated on OnClosed, got %v", err)
	}
	if draft, ok := session.LoadDraft("studio:composer"); !ok || draft != "未发送的长 Prompt 草稿内容" {
		t.Fatalf("expected prompt draft preserved across window close/reopen, got %q (ok=%v)", draft, ok)
	}

	// Reopening Window 2 attaches HWND 0x2222; a late OnClosed from 0x1111 must not clobber 0x2222!
	page2 := new(mygo.Page)
	gen3 := session.AttachWindow(nil, page2, 0x2222)
	if gen3 != 3 || session.HWND() != 0x2222 || session.OwnerPtr().Load() != page2 {
		t.Fatal("failed to attach reopened window")
	}
	session.DetachWindow(nil, page1, 0x1111)
	if session.HWND() != 0x2222 || session.OwnerPtr().Load() != page2 {
		t.Fatal("stale DetachWindow clobbered reopened window session")
	}

	// Explicit shutdown runs BeginDrain -> Drain(10s) -> ClearDrafts -> store.Close in exact order.
	var steps []string
	err = runExplicitShutdown(orderDrainer{steps: &steps}, session, func() error {
		if _, ok := session.LoadDraft("studio:composer"); ok {
			t.Fatal("expected drafts cleared before store.Close()")
		}
		steps = append(steps, "store.Close")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 || steps[0] != "BeginDrain" || steps[1] != "Drain" || steps[2] != "store.Close" {
		t.Fatalf("unexpected shutdown sequence: %v", steps)
	}
}

func TestStudioDeepLinkAndHandoffDraftMergeAndScreenshotGuard(t *testing.T) {
	// 1. Legal deep link format vs rejected legacy link.
	parsed, err := app.ParseDeepLink(studioChatDeepLink)
	if err != nil || parsed.Workspace != "chat" {
		t.Fatalf("expected studioChatDeepLink %q to parse to workspace=chat, got %+v err=%v", studioChatDeepLink, parsed, err)
	}
	if _, err := app.ParseDeepLink("cpaquota://chat"); err == nil {
		t.Fatal("expected invalid deep link cpaquota://chat to be rejected")
	}

	session := NewHostWindowSession()
	desk := app.NewDesktopWorkspace(nil)
	session.SaveDraft("new", "原有未发送草稿")

	// 2. Screenshot handoff opens chat window for direct Ctrl+V paste without touching existing draft.
	var ensured int
	err = commitStudioHandoffDraft(session, desktop.StudioHandoffDraft{
		Query: "分析报错图",
		Clipboard: &desktop.ClipboardPayload{
			Kind:       "screenshot",
			ImageBytes: 2048,
		},
	}, func() { ensured++ }, desk.Navigate)
	if !errors.Is(err, errStudioScreenshotHandoffUnsupported) || err.Error() != "已打开对话窗口，请按 Ctrl+V 直接粘贴剪贴板图片" {
		t.Fatalf("expected errStudioScreenshotHandoffUnsupported with plain Chinese hint, got %v", err)
	}
	if ensured != 1 {
		t.Fatalf("expected screenshot handoff to open chat window once, got %d", ensured)
	}
	if got, _ := session.LoadDraft("new"); got != "原有未发送草稿" {
		t.Fatalf("screenshot rejection corrupted existing draft: %q", got)
	}

	// 3. Text handoff merges cleanly with existing unsent draft without clobbering.
	err = commitStudioHandoffDraft(session, desktop.StudioHandoffDraft{
		Query: "新增问题",
		Clipboard: &desktop.ClipboardPayload{
			Kind: "text",
			Text: "附加日志摘录",
		},
	}, func() { ensured++ }, desk.Navigate)
	if err != nil {
		t.Fatalf("expected text handoff to succeed, got %v", err)
	}
	const wantMerged = "原有未发送草稿\n\n新增问题\n\n附加日志摘录"
	if got, ok := session.LoadDraft("new"); !ok || got != wantMerged {
		t.Fatalf("expected merged draft %q, got %q (ok=%v)", wantMerged, got, ok)
	}
	if ensured != 2 {
		t.Fatalf("expected ensureWindow called twice total, got %d", ensured)
	}
	state, _, _ := desk.Watch()
	if state.PendingNavigation == nil || state.PendingNavigation.Workspace != "chat" {
		t.Fatalf("expected desk PendingNavigation workspace=chat, got %+v", state.PendingNavigation)
	}

	// 4. Duplicate handoff with identical text does not duplicate draft content.
	session.SaveDraft("new", "相同草稿")
	err = commitStudioHandoffDraft(session, desktop.StudioHandoffDraft{
		Query: "相同草稿",
	}, func() {}, desk.Navigate)
	if err != nil {
		t.Fatalf("expected identical draft handoff to succeed, got %v", err)
	}
	if got, _ := session.LoadDraft("new"); got != "相同草稿" {
		t.Fatalf("expected identical draft not duplicated, got %q", got)
	}

	// 5. Navigation error rolls back the host draft cleanly and returns the error.
	session.SaveDraft("new", "回滚前草稿")
	navFail := errors.New("navigation_rejected")
	err = commitStudioHandoffDraft(session, desktop.StudioHandoffDraft{
		Query: "新输入",
	}, func() { t.Fatal("ensureWindow must not run when Navigate fails") }, func(string) (app.DeepLinkResultDTO, error) {
		return app.DeepLinkResultDTO{}, navFail
	})
	if !errors.Is(err, navFail) {
		t.Fatalf("expected navFail returned, got %v", err)
	}
	if got, _ := session.LoadDraft("new"); got != "回滚前草稿" {
		t.Fatalf("expected draft rolled back on navigate error, got %q", got)
	}
}

func TestSelectFirstEnabledVirtualKeyAndHighRiskConfirmPlan(t *testing.T) {
	if _, err := selectFirstEnabledVirtualKey(nil); !errors.Is(err, errNoEnabledVirtualKey) {
		t.Fatalf("expected errNoEnabledVirtualKey on empty list, got %v", err)
	}
	if _, err := selectFirstEnabledVirtualKey([]app.VirtualKeyDTO{
		{VirtualKeyID: "vk-disabled-1", Enabled: false},
		{VirtualKeyID: "vk-disabled-2", Enabled: false},
	}); !errors.Is(err, errNoEnabledVirtualKey) {
		t.Fatalf("expected errNoEnabledVirtualKey when all disabled, got %v", err)
	}
	got, err := selectFirstEnabledVirtualKey([]app.VirtualKeyDTO{
		{VirtualKeyID: "vk-disabled-0", Enabled: false},
		{VirtualKeyID: "vk-enabled-1", Enabled: true},
		{VirtualKeyID: "vk-enabled-2", Enabled: true},
	})
	if err != nil || got.VirtualKeyID != "vk-enabled-1" {
		t.Fatalf("expected first enabled virtual key vk-enabled-1, got %+v err=%v", got, err)
	}

	shredPlan := buildHighRiskConfirmPlan(desktop.LauncherItem{ID: "flight.shred", HighRisk: true})
	if shredPlan.RiskLevel != "L3" || !shredPlan.Irreversible || !strings.Contains(shredPlan.Summary, "不可逆") {
		t.Fatalf("unexpected shred L3 confirm plan: %+v", shredPlan)
	}
}

func TestBuildFlyoutQuotaSummary(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	// Unloaded snapshot reports honest unknown state rather than falsely saying "no alerts".
	paces, note := buildFlyoutQuotaSummary(app.QuotaWorkspaceSnapshot{Loaded: false}, now)
	if len(paces) != 0 || !strings.Contains(note, "未知") {
		t.Fatalf("expected honest unknown status for unloaded snapshot, got paces=%v note=%q", paces, note)
	}

	usedHot := 0.92
	dur5h := "18000"
	limitReached := true
	snap := app.QuotaWorkspaceSnapshot{
		Loaded: true,
		Accounts: []app.AccountDetailDTO{
			{
				DisplayName: "disabled-acct",
				Disabled:    true,
				FiveHour:    &app.WindowDTO{UsedFraction: &usedHot},
			},
			{
				DisplayName: "acct-hot",
				Provider:    "codex",
				FiveHour: &app.WindowDTO{
					UsedFraction:    &usedHot,
					DurationSeconds: &dur5h,
					ResetAt:         now.Add(2 * time.Hour).Format(time.RFC3339Nano),
				},
				LastError: &app.ErrorDTO{Status: 429},
			},
			{
				DisplayName: "acct-exhausted",
				Provider:    "claude",
				Windows: []app.WindowDTO{
					{LimitReached: &limitReached},
				},
			},
		},
	}
	paces, note = buildFlyoutQuotaSummary(snap, now)
	if note != "" || len(paces) != 2 {
		t.Fatalf("expected 2 active quota paces and empty note, got paces=%+v note=%q", paces, note)
	}
	if paces[0].AccountLabel != "acct-hot" || paces[0].Status != "cooldown" || paces[0].PaceDeltaFraction <= 0 {
		t.Fatalf("unexpected hot account pace: %+v", paces[0])
	}
	if paces[1].AccountLabel != "acct-exhausted" || paces[1].Status != "fatal" || paces[1].UsedFraction != 1 {
		t.Fatalf("unexpected exhausted account pace: %+v", paces[1])
	}
}
