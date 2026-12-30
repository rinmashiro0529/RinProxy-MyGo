package input

import (
	"context"
	"cpa-quota-mygo/internal/core/ports"
	"fmt"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	ConfirmCancelLabel = "取消 (Esc)"
	ConfirmAcceptLabel = "确认执行"
)

// ConfirmDialogModel renders the L3 structured Diff confirmation modal in mygo/ui.
// Initial keyboard focus is strictly locked to the Cancel button on the first frame,
// so pressing Enter blindly or pressing Escape always rejects the operation.
type ConfirmDialogModel struct {
	plan   ports.ConfirmPlan
	done   bool
	onDone func(accepted bool)
}

// NewConfirmDialogView constructs a testable L3 confirmation view model.
func NewConfirmDialogView(plan ports.ConfirmPlan, onDone func(accepted bool)) *ConfirmDialogModel {
	return &ConfirmDialogModel{plan: plan, onDone: onDone}
}

func (m *ConfirmDialogModel) finish(accepted bool) {
	if m.done {
		return
	}
	m.done = true
	if m.onDone != nil {
		m.onDone(accepted)
	}
}

// View builds one frame of the L3 structured Diff confirmation modal.
func (m *ConfirmDialogModel) View(c *ui.Context) {
	dark := c.Theme().Dark
	theme := DialogTheme(dark)
	pal := Palette(dark)
	// Style PrimaryButton with semantic Fatal/Danger emphasis for L3 confirmations.
	theme.Accent = pal.Fatal
	theme.AccentHover = pal.Fatal.Mix(ui.Hex("#ffffff"), 0.10)
	theme.AccentPressed = pal.Fatal.Mix(ui.Hex("#000000"), 0.14)
	c.SetTheme(theme)

	p := m.plan
	ui.Column(c).Fill().Padding(16).Gap(10).Children(func() {
		// Header row: Risk badge (text + geometric symbol) and Action title.
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Box(c).Padding(2, 8).Radius(4).Background(pal.FatalSoft).Border(1, pal.Fatal).Children(func() {
				ui.Text(c, "▲ 高风险操作确认").FontSize(11).Bold().TextColor(pal.Fatal).SingleLine()
			})
			ui.Text(c, p.Action).FontSize(16).Bold().SingleLine()
		})

		// L-1 recessed dark well housing target, metadata, summary, and structured DiffItems.
		ui.Scroll(c).Grow(1).FillWidth().Radius(theme.Radius).Background(pal.Well).Border(1, pal.BorderSubtle).Padding(12).Children(func() {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				metaRow := func(label, val string) {
					if val == "" {
						return
					}
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
						ui.Text(c, label).FontSize(12).TextColor(pal.InkSecondary).Width(72).Shrink(0)
						ui.Text(c, val).FontSize(12).Grow(1).Selectable()
					})
				}
				metaRow("操作对象", p.Target)
				metaRow("操作说明", p.Summary)
				metaRow("影响范围", p.BlastRadius)
				if p.LeaseTTLSeconds > 0 {
					metaRow("有效期", formatLeaseTTL(p.LeaseTTLSeconds))
				}

				if len(p.DiffItems) > 0 {
					ui.Divider(c)
					ui.Text(c, "修改内容对比").FontSize(11).Bold().TextColor(pal.InkSecondary)
					for i, diff := range p.DiffItems {
						before := diff.Before
						if before == "" {
							before = "(空)"
						}
						after := diff.After
						if after == "" {
							after = "(空)"
						}
						ui.Column(c).Key(i).FillWidth().Gap(2).Padding(6, 8).Radius(4).Background(pal.Canvas).Border(1, pal.BorderSubtle).Children(func() {
							ui.Text(c, diff.Field).FontSize(11).Bold().TextColor(pal.InkSecondary)
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
								ui.Text(c, "- "+before).FontSize(12).TextColor(pal.Fatal).Grow(1).Selectable()
								ui.Text(c, "->").FontSize(12).TextColor(pal.InkSecondary).Shrink(0)
								ui.Text(c, "+ "+after).FontSize(12).TextColor(pal.Healthy).Grow(1).Selectable()
							})
						})
					}
				}
			})
		})

		if p.Irreversible {
			ui.Row(c).FillWidth().Padding(8, 10).Radius(theme.Radius).Background(pal.FatalSoft).Border(1, pal.Fatal).Gap(6).Children(func() {
				ui.Text(c, "◆ 此操作提交后无法撤销，请确认无误后继续。").FontSize(12).Bold().TextColor(pal.Fatal)
			})
		}

		// Footer buttons: AutoFocus strictly locks initial keyboard focus onto [取消 (Esc)].
		var cancelClicked, acceptClicked bool
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, ConfirmCancelLabel).AutoFocus().Clicked() {
				cancelClicked = true
			}
			if ui.PrimaryButton(c, ConfirmAcceptLabel).Clicked() {
				acceptClicked = true
			}
		})

		if cancelClicked || c.Shortcut(0, ui.KeyEscape) {
			m.finish(false)
			return
		}
		if acceptClicked {
			m.finish(true)
		}
	})
}

func formatLeaseTTL(seconds int64) string {
	if seconds < 60 {
		return fmt.Sprintf("%d 秒", seconds)
	}
	mins := seconds / 60
	rem := seconds % 60
	if rem == 0 {
		return fmt.Sprintf("%d 分钟", mins)
	}
	return fmt.Sprintf("%d 分 %d 秒", mins, rem)
}

func NativeConfirmDialog(ctx context.Context, owner uintptr, p ports.ConfirmPlan) (bool, error) {
	if ctx.Err() != nil {
		return false, nil
	}
	parent, resume, ok := resolveDialogHost(owner)
	if !ok {
		return false, ErrInput
	}
	if _, busy := activeDialogs.LoadOrStore(owner, struct{}{}); busy {
		resume()
		return false, ErrInput
	}
	defer activeDialogs.Delete(owner)
	defer resume()

	resCh := make(chan bool, 1)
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

	model := NewConfirmDialogView(p, func(accepted bool) {
		resOnce.Do(func() {
			resCh <- accepted
		})
		requestClose()
	})

	height := 340
	if len(p.DiffItems) > 0 {
		height = 420
	}

	winMu.Lock()
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:             "CPA Quota · " + p.Action,
		Width:             520,
		Height:            height,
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
		resOnce.Do(func() {
			resCh <- false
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
	accepted := <-resCh
	if ctx.Err() != nil {
		return false, nil
	}
	return accepted, nil
}
