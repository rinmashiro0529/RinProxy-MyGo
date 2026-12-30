package main

import (
	"context"
	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/platform/desktop"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

const studioChatDeepLink = "cpaquota://open?workspace=chat"

var (
	errStudioScreenshotHandoffUnsupported = errors.New("已打开对话窗口，请按 Ctrl+V 直接粘贴剪贴板图片")
	errNoEnabledVirtualKey                = errors.New("未找到已启用的本机代理密钥，请先创建或启用后再试")
)

// dispatchSubcommand intercepts headless --gateway and CLI subcommands before
// any single-instance lock or GUI event loop initialization.
func dispatchSubcommand(exe string, args []string, stderr io.Writer) (handled bool, exitCode int) {
	cmd, ok := parseSubcommand(exe, args)
	if !ok {
		return false, 0
	}
	return true, executeCLIWithSignals(cmd, os.Stdout, stderr)
}

// InFlightDrainer coordinates graceful drain of active data-plane streams
// before explicit process shutdown or update swap.
type InFlightDrainer interface {
	BeginDrain()
	Drain(ctx context.Context) error
}

// NoopDrainer is the L1-01 lock-free placeholder replaced by InFlightRegistry in L1-02.
type NoopDrainer struct{}

func (NoopDrainer) BeginDrain()                 {}
func (NoopDrainer) Drain(context.Context) error { return nil }

// HostWindowSession coordinates main window ownership across zero-WebView
// close/reopen generations, preserving in-memory non-secret prompt drafts and
// revoking stale secret/confirmation/image handles when a window destroys.
type HostWindowSession struct {
	owner     atomic.Pointer[mygo.Page]
	hwnd      atomic.Uintptr
	winGen    atomic.Uint64
	window    atomic.Pointer[mygo.Window]
	drafts    sync.Map
	hostToken uintptr

	mu           sync.Mutex
	invalidators []func(uintptr)
	resets       []func()
}

func NewHostWindowSession() *HostWindowSession {
	return &HostWindowSession{hostToken: ^uintptr(0)}
}

func (s *HostWindowSession) RegisterRegistry(invalidate func(uintptr), reset func()) {
	s.mu.Lock()
	if invalidate != nil {
		s.invalidators = append(s.invalidators, invalidate)
	}
	if reset != nil {
		s.resets = append(s.resets, reset)
	}
	s.mu.Unlock()
}

func (s *HostWindowSession) OwnerPtr() *atomic.Pointer[mygo.Page] { return &s.owner }
func (s *HostWindowSession) HWND() uintptr                        { return s.hwnd.Load() }
func (s *HostWindowSession) Window() *mygo.Window                 { return s.window.Load() }
func (s *HostWindowSession) Generation() uint64                   { return s.winGen.Load() }
func (s *HostWindowSession) HostOwnerToken() uintptr              { return s.hostToken }

func (s *HostWindowSession) AttachWindow(w *mygo.Window, p *mygo.Page, handle uintptr) uint64 {
	s.window.Store(w)
	s.hwnd.Store(handle)
	s.owner.Store(p)
	return s.winGen.Add(1)
}

func (s *HostWindowSession) DetachWindow(w *mygo.Window, p *mygo.Page, oldHandle uintptr) uint64 {
	s.window.CompareAndSwap(w, nil)
	if p != nil {
		s.owner.CompareAndSwap(p, nil)
	} else if w == nil {
		s.owner.Store(nil)
	}
	if oldHandle != 0 {
		s.hwnd.CompareAndSwap(oldHandle, 0)
	}
	gen := s.winGen.Add(1)

	s.mu.Lock()
	invalidators := slices.Clone(s.invalidators)
	s.mu.Unlock()
	if oldHandle != 0 {
		for _, fn := range invalidators {
			fn(oldHandle)
		}
	}
	return gen
}

func (s *HostWindowSession) ResetRegistries() {
	s.mu.Lock()
	resets := slices.Clone(s.resets)
	s.mu.Unlock()
	for _, fn := range resets {
		fn()
	}
}

func (s *HostWindowSession) ResolveDialogWindow(owner uintptr) (*mygo.Window, bool) {
	if owner == 0 {
		return nil, false
	}
	if cur := s.hwnd.Load(); cur != 0 && owner == cur {
		w := s.window.Load()
		if w != nil && !w.IsDestroyed() {
			return w, true
		}
		return nil, false
	}
	if s.hostToken != 0 && owner == s.hostToken {
		w := s.window.Load()
		if w != nil && !w.IsDestroyed() {
			return w, true
		}
		return nil, true
	}
	return nil, false
}

func (s *HostWindowSession) SaveDraft(key, text string) {
	if key == "" {
		return
	}
	if text == "" {
		s.drafts.Delete(key)
		return
	}
	s.drafts.Store(key, text)
}

func (s *HostWindowSession) LoadDraft(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	v, ok := s.drafts.Load(key)
	if !ok {
		return "", false
	}
	str, ok := v.(string)
	return str, ok
}

func (s *HostWindowSession) ClearDraft(key string) {
	if key == "" {
		return
	}
	s.drafts.Delete(key)
}

func (s *HostWindowSession) ClearDrafts() {
	s.drafts.Clear()
}

func mainWindowOptions() mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:               "CPA Quota",
		Width:               1280,
		Height:              840,
		MinWidth:            840,
		MinHeight:           600,
		TitleBarStyle:       mygo.TitleBarHiddenInset,
		TitleBarHeight:      40,
		BackgroundColor:     "light-dark(#faf8f4, #151514)",
		Vibrancy:            mygo.VibrancySidebar,
		DisablePageFileDrop: true,
		Hidden:              true,
		StateKey:            "main",
		URL:                 "/",
	}
}

func runExplicitShutdown(drainer InFlightDrainer, session *HostWindowSession, closeStore func() error) error {
	if drainer != nil {
		drainer.BeginDrain()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = drainer.Drain(ctx)
		cancel()
	}
	if session != nil {
		session.ClearDrafts()
		session.ResetRegistries()
	}
	if closeStore != nil {
		return closeStore()
	}
	return nil
}

func buildHighRiskConfirmPlan(item desktop.LauncherItem) ports.ConfirmPlan {
	switch item.ID {
	case "flight.shred":
		return ports.ConfirmPlan{
			Action:       "清空本地请求录制",
			Target:       "本地请求录制存储",
			Summary:      "即将销毁本地加密密钥并清空所有已录制的请求记录。该操作不可逆，清空后无法恢复。",
			RiskLevel:    "L3",
			Irreversible: true,
			BlastRadius:  "本机所有历史请求录制记录将被永久清空",
			PolicyScope:  "telemetry.flight_recorder.shred",
		}
	case "mcp.grant15m":
		return ports.ConfirmPlan{
			Action:          "授权外部工具临时写权限",
			Target:          "当前启用的本机代理密钥",
			Summary:         "即将为当前启用的本机代理密钥临时开放 15 分钟外部工具写权限。",
			RiskLevel:       "L3",
			Irreversible:    false,
			BlastRadius:     "临时允许外部工具执行写操作，最长持续 15 分钟",
			PolicyScope:     "mcp.write_lease",
			LeaseTTLSeconds: 900,
		}
	default:
		action := strings.TrimSpace(item.Title)
		if action == "" {
			action = "执行高风险操作"
		}
		target := strings.TrimSpace(item.ID)
		if target == "" {
			target = "本机应用"
		}
		summary := strings.TrimSpace(item.Subtitle)
		if summary == "" {
			summary = "此操作提交后可能无法撤销，请确认无误后继续。"
		}
		return ports.ConfirmPlan{
			Action:       action,
			Target:       target,
			Summary:      summary,
			RiskLevel:    "L3",
			Irreversible: true,
			BlastRadius:  "可能影响本地状态或安全策略，请确认目标无误",
			PolicyScope:  "desktop.high_risk",
		}
	}
}

func selectFirstEnabledVirtualKey(vks []app.VirtualKeyDTO) (app.VirtualKeyDTO, error) {
	for _, vk := range vks {
		if vk.Enabled && strings.TrimSpace(vk.VirtualKeyID) != "" {
			return vk, nil
		}
	}
	return app.VirtualKeyDTO{}, errNoEnabledVirtualKey
}

func commitStudioHandoffDraft(
	session *HostWindowSession,
	draft desktop.StudioHandoffDraft,
	ensureWindow func(),
	navigate func(string) (app.DeepLinkResultDTO, error),
) error {
	if draft.Clipboard != nil && draft.Clipboard.Kind == "screenshot" {
		if navigate != nil {
			_, _ = navigate(studioChatDeepLink)
		}
		if ensureWindow != nil {
			ensureWindow()
		}
		return errStudioScreenshotHandoffUnsupported
	}

	q := strings.TrimSpace(draft.Query)
	var clipText string
	if draft.Clipboard != nil && draft.Clipboard.Kind == "text" {
		clipText = strings.TrimSpace(draft.Clipboard.Text)
	}

	var incoming string
	switch {
	case q != "" && clipText != "":
		incoming = q + "\n\n" + clipText
	case q != "":
		incoming = q
	case clipText != "":
		incoming = clipText
	default:
		return desktop.ErrStudioHandoffUnavailable
	}

	if session == nil || navigate == nil {
		return desktop.ErrStudioHandoffUnavailable
	}

	prev, hadPrev := session.LoadDraft("new")
	merged := incoming
	if hadPrev {
		existing := strings.TrimSpace(prev)
		if existing != "" && existing != incoming {
			merged = existing + "\n\n" + incoming
		}
	}

	session.SaveDraft("new", merged)
	if _, navErr := navigate(studioChatDeepLink); navErr != nil {
		if hadPrev {
			session.SaveDraft("new", prev)
		} else {
			session.ClearDraft("new")
		}
		return navErr
	}
	if ensureWindow != nil {
		ensureWindow()
	}
	return nil
}

func buildFlyoutQuotaSummary(snap app.QuotaWorkspaceSnapshot, now time.Time) ([]desktop.QuotaPaceItem, string) {
	if !snap.Loaded {
		if snap.LastError != nil {
			return nil, "账号额度同步异常（状态未知）"
		}
		return nil, "账号额度尚未同步（状态未知）"
	}
	if len(snap.Accounts) == 0 {
		return nil, "已连接，当前暂无可用账号"
	}

	paces := make([]desktop.QuotaPaceItem, 0, len(snap.Accounts))
	for _, acct := range snap.Accounts {
		if acct.Disabled {
			continue
		}
		w := pickPrimaryQuotaWindow(acct)
		if w == nil && !acct.Unavailable && acct.LastError == nil {
			continue
		}

		used := quotaWindowUsedFraction(w)
		limitReached := w != nil && w.LimitReached != nil && *w.LimitReached
		if (limitReached || acct.Unavailable) && used < 1 {
			used = 1
		}

		var paceDelta float64
		var resetHint string
		if w != nil && w.ResetAt != "" {
			if resetAt, err := time.Parse(time.RFC3339Nano, w.ResetAt); err == nil && resetAt.After(now) {
				remaining := resetAt.Sub(now)
				resetHint = formatCompactDuration(remaining)
				if w.DurationSeconds != nil {
					if durSec, err := strconv.ParseInt(*w.DurationSeconds, 10, 64); err == nil && durSec > 0 {
						elapsed := 1 - remaining.Seconds()/float64(durSec)
						if elapsed < 0 {
							elapsed = 0
						} else if elapsed > 1 {
							elapsed = 1
						}
						paceDelta = used - elapsed
					}
				}
			}
		}

		status := "healthy"
		switch {
		case acct.Unavailable || limitReached || used >= 0.98:
			status = "fatal"
			if resetHint == "" {
				if acct.Unavailable {
					resetHint = "不可用"
				} else {
					resetHint = "已耗尽"
				}
			}
		case acct.LastError != nil && acct.LastError.Status == 429:
			status = "cooldown"
			if resetHint == "" {
				resetHint = "429 冷却"
			} else {
				resetHint = "429 · " + resetHint
			}
		case acct.LastError != nil || acct.IsStale || used >= 0.80 || paceDelta >= 0.15:
			status = "degraded"
			if resetHint == "" && acct.IsStale {
				resetHint = "已过期"
			}
		case used >= 0.50:
			status = "active"
		}

		label := strings.TrimSpace(acct.DisplayName)
		if label == "" {
			label = strings.TrimSpace(acct.Provider)
		}
		if label == "" {
			label = "账号"
		}

		paces = append(paces, desktop.QuotaPaceItem{
			AccountLabel:      label,
			Provider:          acct.Provider,
			UsedFraction:      used,
			PaceDeltaFraction: paceDelta,
			Status:            status,
			ResetHint:         resetHint,
		})
	}

	if len(paces) == 0 {
		return nil, "已同步账号，暂无额度读数"
	}
	return paces, ""
}

func pickPrimaryQuotaWindow(acct app.AccountDetailDTO) *app.WindowDTO {
	if acct.FiveHour != nil {
		return acct.FiveHour
	}
	if acct.SevenDay != nil {
		return acct.SevenDay
	}
	var best *app.WindowDTO
	bestScore := -1.0
	for i := range acct.Windows {
		w := &acct.Windows[i]
		score := quotaWindowUsedFraction(w)
		if w.LimitReached != nil && *w.LimitReached {
			score = 2.0
		}
		if best == nil || score > bestScore {
			best = w
			bestScore = score
		}
	}
	return best
}

func quotaWindowUsedFraction(w *app.WindowDTO) float64 {
	if w == nil {
		return 0
	}
	if w.UsedFraction != nil {
		return *w.UsedFraction
	}
	if w.RemainingFraction != nil {
		return 1 - *w.RemainingFraction
	}
	return 0
}

func formatCompactDuration(d time.Duration) string {
	if d <= 0 {
		return "即将重置"
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(1, int(d/time.Second)))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	hours := int(d / time.Hour)
	mins := int((d % time.Hour) / time.Minute)
	if mins == 0 {
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dh %dm", hours, mins)
}
