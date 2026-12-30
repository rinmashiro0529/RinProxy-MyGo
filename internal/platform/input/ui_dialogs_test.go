package input

import (
	"bytes"
	"context"
	"cpa-quota-mygo/internal/core/ports"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestNativeUISecretAndConfirmDefaultCancelFocus(t *testing.T) {
	basePlan := ports.ConfirmPlan{
		Action:          "更换运行时代理",
		Target:          "https://node-alpha.example.invalid:8317",
		Summary:         "更新上游出站代理配置 (intent-9f3a)",
		RiskLevel:       "L3",
		Irreversible:    true,
		BlastRadius:     "node-alpha 全量出站流量",
		TargetEpoch:     "epoch-12",
		PolicyScope:     "runtime.proxy-url",
		LeaseTTLSeconds: 120,
		DiffItems: []ports.ConfirmDiffItem{
			{Field: "proxy-url", Before: "http://127.0.0.1:7890", After: "socks5://127.0.0.1:1080"},
			{Field: "request-log", Before: "false", After: "true"},
		},
	}

	t.Run("1_confirm_first_frame_enter_rejects_default_cancel_focus", func(t *testing.T) {
		var decided bool
		var accepted = true
		model := NewConfirmDialogView(basePlan, func(ok bool) {
			decided = true
			accepted = ok
		})
		tt := ui.NewTesterWith(model.View, 520, 420, ui.TesterOptions{Dark: true})
		tt.SetFocused(true)

		if !tt.Focused(ConfirmCancelLabel) {
			t.Fatal("expected initial keyboard focus to be locked on Cancel button")
		}
		if !tt.HasText(basePlan.Target) || !tt.HasText("socks5://127.0.0.1:1080") {
			t.Fatal("expected L-1 well to render target and structured DiffItems")
		}
		for _, want := range []string{
			"高风险操作确认",
			"操作对象",
			"操作说明",
			"影响范围",
			"有效期",
			"2 分钟",
			"修改内容对比",
			"此操作提交后无法撤销，请确认无误后继续。",
		} {
			if !tt.HasText(want) {
				t.Fatalf("expected confirm dialog to render %q, got texts=%v", want, tt.Texts())
			}
		}
		for _, hidden := range []string{"L3", "策略域", "目标世代", "runtime.proxy-url", "epoch-12"} {
			if tt.HasText(hidden) {
				t.Fatalf("expected confirm dialog to hide internal detail %q, got texts=%v", hidden, tt.Texts())
			}
		}

		// Blindly pressing Enter on first frame MUST reject (accepted == false).
		tt.Key(0, ui.KeyEnter)
		if !decided || accepted {
			t.Fatalf("expected blind Enter to cancel (decided=%v accepted=%v)", decided, accepted)
		}

		// Escape also cancels cleanly.
		decided, accepted = false, true
		modelEsc := NewConfirmDialogView(basePlan, func(ok bool) {
			decided = true
			accepted = ok
		})
		ttEsc := ui.NewTester(modelEsc.View, 520, 420)
		ttEsc.SetFocused(true)
		ttEsc.Key(0, ui.KeyEscape)
		if !decided || accepted {
			t.Fatalf("expected Escape to cancel (decided=%v accepted=%v)", decided, accepted)
		}
	})

	t.Run("2_confirm_explicit_tab_then_enter_or_click_accepts_and_diff_tamper_fails", func(t *testing.T) {
		reg := NewConfirm(func(_ context.Context, _ uintptr, plan ports.ConfirmPlan) (bool, error) {
			var decided, accepted bool
			model := NewConfirmDialogView(plan, func(ok bool) {
				decided = true
				accepted = ok
			})
			tt := ui.NewTesterWith(model.View, 520, 420, ui.TesterOptions{Dark: true})
			tt.SetFocused(true)
			if !tt.Focused(ConfirmCancelLabel) {
				t.Fatal("expected first frame focus on Cancel")
			}
			// Explicit Tab moves focus from [取消 (Esc)] to [确认执行].
			tt.Key(0, ui.KeyTab)
			if !tt.Focused(ConfirmAcceptLabel) {
				t.Fatal("expected Tab to focus ConfirmAcceptLabel")
			}
			tt.Key(0, ui.KeyEnter)
			if !decided || !accepted {
				t.Fatalf("expected Tab+Enter to accept (decided=%v accepted=%v)", decided, accepted)
			}
			return accepted, nil
		}, time.Now)

		res, err := reg.PromptConfirm(context.Background(), 0x55, basePlan)
		if err != nil || res.Cancelled || res.HandleID == "" {
			t.Fatalf("expected valid confirmation handle, got res=%+v err=%v", res, err)
		}

		// Tampering with a single character in ConfirmPlan.DiffItems MUST reject with ErrHandle
		// and immediately burn the single-use confirmation handle.
		tampered := basePlan
		tampered.DiffItems = []ports.ConfirmDiffItem{
			{Field: "proxy-url", Before: "http://127.0.0.1:7890", After: "socks5://127.0.0.1:1081"},
			{Field: "request-log", Before: "false", After: "true"},
		}
		if err := reg.ConsumeConfirm(0x55, tampered.Hash(), res.HandleID); !errors.Is(err, ErrHandle) {
			t.Fatalf("expected ErrHandle on DiffItems 1-char tamper, got %v", err)
		}
		// Replay with original hash must also fail because single-use attempt burned it.
		if err := reg.ConsumeConfirm(0x55, basePlan.Hash(), res.HandleID); !errors.Is(err, ErrHandle) {
			t.Fatalf("expected burned handle to reject replay, got %v", err)
		}

		// Also verify explicit pointer Click on ConfirmAcceptLabel succeeds and exact Hash consumes cleanly.
		regClick := NewConfirm(func(_ context.Context, _ uintptr, plan ports.ConfirmPlan) (bool, error) {
			var accepted bool
			model := NewConfirmDialogView(plan, func(ok bool) { accepted = ok })
			tt := ui.NewTester(model.View, 520, 420)
			if err := tt.Click(ConfirmAcceptLabel); err != nil {
				return false, err
			}
			return accepted, nil
		}, time.Now)
		resClick, err := regClick.PromptConfirm(context.Background(), 0x55, basePlan)
		if err != nil || resClick.HandleID == "" {
			t.Fatalf("click confirm failed: %+v %v", resClick, err)
		}
		if err := regClick.ConsumeConfirm(0x55, basePlan.Hash(), resClick.HandleID); err != nil {
			t.Fatalf("expected untouched plan hash to consume cleanly, got %v", err)
		}
	})

	t.Run("3_secret_dialog_zeros_scratch_buffer_on_submit_and_cancel_and_fails_closed_headless", func(t *testing.T) {
		const typedSecret = "sk-cpa-ephemeral-secret-key-987654321"

		// Case A: Submit via Enter wipes intermediate scratch buffer to 100% 0x00.
		var submitted []byte
		var wasCancelled = true
		submitModel := NewSecretDialogView("search", "https://api.tavily.invalid", func(raw []byte, cancelled bool) {
			submitted = raw
			wasCancelled = cancelled
		})
		ttSubmit := ui.NewTesterWith(submitModel.View, 460, 250, ui.TesterOptions{Dark: true})
		ttSubmit.SetFocused(true)
		ttSubmit.Type(typedSecret)

		scratchBeforeSubmit := submitModel.ScratchBuffer()
		if !bytes.Equal(scratchBeforeSubmit, []byte(typedSecret)) {
			t.Fatalf("expected scratch buffer to hold typed secret before submit, got %q", scratchBeforeSubmit)
		}

		ttSubmit.Key(0, ui.KeyEnter)
		if wasCancelled || string(submitted) != typedSecret {
			t.Fatalf("expected submitted secret, got cancelled=%v len=%d", wasCancelled, len(submitted))
		}
		if len(scratchBeforeSubmit) != len(typedSecret) || !bytes.Equal(scratchBeforeSubmit, make([]byte, len(scratchBeforeSubmit))) {
			t.Fatal("intermediate scratch []byte buffer was not 100% zeroed to 0x00 on submit")
		}
		clear(submitted)

		// Case B: Cancel via Escape wipes intermediate scratch buffer to 100% 0x00.
		var cancelRaw []byte
		var cancelFlag bool
		cancelModel := NewSecretDialogView("admin", "https://node.invalid · epoch 3", func(raw []byte, cancelled bool) {
			cancelRaw = raw
			cancelFlag = cancelled
		})
		ttCancel := ui.NewTester(cancelModel.View, 460, 250)
		ttCancel.SetFocused(true)
		ttCancel.Type(typedSecret)

		scratchBeforeCancel := cancelModel.ScratchBuffer()
		if !bytes.Equal(scratchBeforeCancel, []byte(typedSecret)) {
			t.Fatal("expected scratch buffer populated before cancel")
		}

		ttCancel.Key(0, ui.KeyEscape)
		if !cancelFlag || len(cancelRaw) != 0 {
			t.Fatalf("expected cancel outcome with nil bytes, got cancelled=%v len=%d", cancelFlag, len(cancelRaw))
		}
		if !bytes.Equal(scratchBeforeCancel, make([]byte, len(scratchBeforeCancel))) {
			t.Fatal("intermediate scratch []byte buffer was not 100% zeroed to 0x00 on cancel")
		}

		// Case C: Headless / unready graphical host fails closed with ErrInput / ports.ErrNativeInputUnavailable.
		if _, _, err := NativeDialog(context.Background(), 0x10, "https://node.invalid"); !errors.Is(err, ErrInput) || !errors.Is(err, ports.ErrNativeInputUnavailable) {
			t.Fatalf("expected Fail-Closed ErrNativeInputUnavailable without active GUI host, got %v", err)
		}
		if _, _, err := MCPSecretDialog(context.Background(), 0x10, "MCP Vault (demo)"); !errors.Is(err, ErrInput) || !errors.Is(err, ports.ErrNativeInputUnavailable) {
			t.Fatalf("expected MCP secret Fail-Closed ErrNativeInputUnavailable without active GUI host, got %v", err)
		}
		if _, err := NativeConfirmDialog(context.Background(), 0x10, basePlan); !errors.Is(err, ErrInput) || !errors.Is(err, ports.ErrNativeInputUnavailable) {
			t.Fatalf("expected confirm Fail-Closed ErrNativeInputUnavailable without active GUI host, got %v", err)
		}

		// Case D: Verify plain Chinese secret dialog titles across all 4 purposes.
		wantTitles := map[string]string{
			"management": "CPA Quota · 服务管理密钥",
			"admin":      "CPA Quota · 操作验证密钥",
			"search":     "CPA Quota · 搜索服务密钥",
			"mcp":        "CPA Quota · 工具服务密钥",
		}
		for kind, wantTitle := range wantTitles {
			m := NewSecretDialogView(kind, "target", nil)
			if m.Title() != wantTitle {
				t.Fatalf("NewSecretDialogView(%q).Title() = %q, want %q", kind, m.Title(), wantTitle)
			}
		}
	})
}

func relativeLuminance(c ui.Color) float64 {
	return 0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)
}

func TestPaletteLightAndDarkElevationMonotonicity(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pal := Palette(tc.dark)
			well := relativeLuminance(pal.Well)
			canvas := relativeLuminance(pal.Canvas)
			surface := relativeLuminance(pal.Surface)
			raised := relativeLuminance(pal.Raised)

			if !(well < canvas && canvas < surface && surface < raised) {
				t.Fatalf("%s elevation ladder must be strictly monotonic (Well < Canvas < Surface < Raised); got Well=%.2f Canvas=%.2f Surface=%.2f Raised=%.2f",
					tc.name, well, canvas, surface, raised)
			}

			theme := DialogTheme(tc.dark)
			if !(relativeLuminance(theme.Background) < relativeLuminance(theme.Surface)) {
				t.Fatalf("%s DialogTheme Surface must be lighter than Background (Canvas)", tc.name)
			}
		})
	}
}
