package input

import (
	"bytes"
	"context"
	"math"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const maxSecretChars = 4096

type secretDialogKind uint8

const (
	secretKindManagement secretDialogKind = iota
	secretKindAdminSecret
	secretKindSearch
	secretKindMCP
)

type secretCopy struct {
	title       string
	destination string
	label       string
}

func secretCopyForKind(k secretDialogKind) secretCopy {
	switch k {
	case secretKindAdminSecret:
		return secretCopy{
			title:       "CPA Quota · 操作验证密钥",
			destination: "本次密钥仅提交给以下操作目标：",
			label:       "供应商密钥、客户端密钥或代理凭据（非服务管理密钥）",
		}
	case secretKindSearch:
		return secretCopy{
			title:       "CPA Quota · 搜索服务密钥",
			destination: "仅向以下搜索服务发送密钥：",
			label:       "搜索服务 API Key（非服务管理密钥）",
		}
	case secretKindMCP:
		return secretCopy{
			title:       "CPA Quota · 工具服务密钥",
			destination: "仅将密钥保存到以下工具服务凭据项：",
			label:       "工具服务密钥（非服务管理密钥）",
		}
	default:
		return secretCopy{
			title:       "CPA Quota · 服务管理密钥",
			destination: "发送服务管理密钥到以下服务器：",
			label:       "服务管理密钥",
		}
	}
}

// SecretDialogModel drives the pure mygo/ui password modal view and owns the
// scratch []byte buffer so both production windows and ui.Tester tests share
// identical rendering, focus, and zeroing semantics.
type SecretDialogModel struct {
	copy           secretCopy
	target         string
	inputValue     string
	scratch        []byte
	maxScratchUsed int
	validationHint string
	done           bool
	onDone         func(raw []byte, cancelled bool)
}

func newSecretDialogModel(k secretDialogKind, target string, onDone func(raw []byte, cancelled bool)) *SecretDialogModel {
	return &SecretDialogModel{
		copy:    secretCopyForKind(k),
		target:  target,
		scratch: make([]byte, 0, maxSecretChars),
		onDone:  onDone,
	}
}

// NewSecretDialogView constructs a testable secret dialog model for purpose
// ("management", "admin", "search", "mcp").
func NewSecretDialogView(kind, target string, onDone func(raw []byte, cancelled bool)) *SecretDialogModel {
	k := secretKindManagement
	switch kind {
	case "admin":
		k = secretKindAdminSecret
	case "search":
		k = secretKindSearch
	case "mcp":
		k = secretKindMCP
	}
	return newSecretDialogModel(k, target, onDone)
}

// Title returns the native dialog window title for this secret prompt.
func (m *SecretDialogModel) Title() string {
	return m.copy.title
}

// ScratchBuffer returns the active portion of the underlying scratch backing
// array that has ever held secret bytes, allowing tests to verify 100% 0x00 wipe.
func (m *SecretDialogModel) ScratchBuffer() []byte {
	n := max(m.maxScratchUsed, len(m.scratch))
	return m.scratch[:n]
}

func (m *SecretDialogModel) syncScratch() {
	clear(m.scratch[:cap(m.scratch)])
	m.scratch = append(m.scratch[:0], m.inputValue...)
	if len(m.scratch) > m.maxScratchUsed {
		m.maxScratchUsed = len(m.scratch)
	}
}

// Wipe zeroes the entire scratch backing buffer and clears the bound input value.
func (m *SecretDialogModel) Wipe() {
	clear(m.scratch[:cap(m.scratch)])
	m.scratch = m.scratch[:0]
	m.inputValue = ""
}

func (m *SecretDialogModel) finish(in ui.Element, cancelled bool) {
	if m.done {
		return
	}
	var out []byte
	if !cancelled {
		out = bytes.Clone(m.scratch)
	}
	m.done = true
	m.Wipe()
	in.ReplaceText(0, math.MaxInt, "")
	if m.onDone != nil {
		m.onDone(out, cancelled)
	}
}

// View builds one frame of the native password dialog.
func (m *SecretDialogModel) View(c *ui.Context) {
	dark := c.Theme().Dark
	theme := DialogTheme(dark)
	pal := Palette(dark)
	c.SetTheme(theme)

	ui.Column(c).Fill().Padding(16).Gap(10).Children(func() {
		ui.Text(c, m.copy.destination).FontSize(12).TextColor(pal.InkSecondary)

		// L-1 recessed well displaying the trusted destination target.
		ui.Box(c).FillWidth().Padding(8, 10).Radius(theme.Radius).Background(pal.Well).Border(1, pal.BorderSubtle).Children(func() {
			ui.Text(c, m.target).FontSize(12).Selectable()
		})

		ui.Text(c, m.copy.label).FontSize(12).TextColor(pal.InkSecondary)

		in := ui.TextInput(c, &m.inputValue).
			Password().
			MaxLength(maxSecretChars).
			Placeholder("••••").
			FillWidth().
			AutoFocus()

		m.syncScratch()

		if m.validationHint != "" {
			ui.Text(c, m.validationHint).FontSize(11).TextColor(pal.Fatal)
		}

		ui.Spacer(c)

		var cancelClicked, submitClicked bool
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, "取消 (Esc)").Clicked() {
				cancelClicked = true
			}
			if ui.PrimaryButton(c, "确认").Clicked() {
				submitClicked = true
			}
		})

		if cancelClicked || c.Shortcut(0, ui.KeyEscape) {
			m.finish(in, true)
			return
		}
		if submitClicked || in.Submitted() {
			if len(m.scratch) == 0 || len(m.scratch) > maxSecretChars {
				m.validationHint = "请输入有效长度（1-4096 字节）的凭据。"
				return
			}
			m.validationHint = ""
			m.finish(in, false)
		}
	})
}

func NativeDialog(ctx context.Context, owner uintptr, target string) ([]byte, bool, error) {
	return runSecretDialog(ctx, owner, target, secretKindManagement)
}

func AdminSecretDialog(ctx context.Context, owner uintptr, target string) ([]byte, bool, error) {
	return runSecretDialog(ctx, owner, target, secretKindAdminSecret)
}

func SearchDialog(ctx context.Context, owner uintptr, target string) ([]byte, bool, error) {
	return runSecretDialog(ctx, owner, target, secretKindSearch)
}

func MCPSecretDialog(ctx context.Context, owner uintptr, target string) ([]byte, bool, error) {
	return runSecretDialog(ctx, owner, target, secretKindMCP)
}

func runSecretDialog(ctx context.Context, owner uintptr, target string, k secretDialogKind) ([]byte, bool, error) {
	if ctx.Err() != nil {
		return nil, true, nil
	}
	parent, resume, ok := resolveDialogHost(owner)
	if !ok {
		return nil, false, ErrInput
	}
	if _, busy := activeDialogs.LoadOrStore(owner, struct{}{}); busy {
		resume()
		return nil, false, ErrInput
	}
	defer activeDialogs.Delete(owner)
	defer resume()

	type outcome struct {
		raw       []byte
		cancelled bool
	}
	resCh := make(chan outcome, 1)
	closedCh := make(chan struct{})
	var resOnce, closeOnce sync.Once

	var win *mygo.Window
	var winMu sync.Mutex
	requestClose := func() {
		closeOnce.Do(func() {
			go func() {
				winMu.Lock()
				w := win
				winMu.Unlock()
				if w != nil && !w.IsDestroyed() {
					w.Close()
				}
			}()
		})
	}

	model := newSecretDialogModel(k, target, func(raw []byte, cancelled bool) {
		resOnce.Do(func() {
			resCh <- outcome{raw: raw, cancelled: cancelled}
		})
		requestClose()
	})

	winMu.Lock()
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:             model.copy.title,
		Width:             460,
		Height:            250,
		UseContentSize:    true,
		Hidden:            true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		SkipTaskbar:       parent != nil,
		Parent:            parent,
		Modal:             parent != nil,
		AlwaysOnTop:       parent == nil,
		BackgroundColor:   "light-dark(#faf8f4, #151514)",
		Content:           ui.View(model.View),
	})
	winMu.Unlock()

	win.OnReadyToShow(func() { win.Show() })
	win.OnClosed(func() {
		model.Wipe()
		resOnce.Do(func() {
			resCh <- outcome{cancelled: true}
		})
		close(closedCh)
	})

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			requestClose()
		case <-closedCh:
		case <-stopWatch:
		}
	}()

	<-closedCh
	res := <-resCh
	if ctx.Err() != nil {
		clear(res.raw)
		return nil, true, nil
	}
	if res.cancelled {
		clear(res.raw)
		return nil, true, nil
	}
	return res.raw, false, nil
}
