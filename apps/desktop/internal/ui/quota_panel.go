package ui

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	gateway "github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
)

const QuotaPanelLabel = "quota-panel"

// Each opening owns a new scope. Closing drops demand synchronously and
// disposes pending graph posts. Worker callbacks check the session too.
type quotaPanelSession struct {
	window *shell.Surface
	active atomic.Bool
	mu     sync.Mutex
	update func(*traypanel.QuotaModel)
}

func (s *quotaPanelSession) open() bool {
	return s != nil && !s.window.IsDestroyed() && s.active.Load()
}

func (t *trayController) quotaPanelOpen() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.quotaPanel.open()
}

func (t *trayController) quotaModel() *traypanel.QuotaModel {
	t.mu.Lock()
	plans, at, refreshing := t.widgetPlans, t.widgetReadAt, t.refreshing
	t.mu.Unlock()
	p := t.preferences()
	projection := trayProjection{values: p, now: t.now()}
	return &traypanel.QuotaModel{
		Locale: p.Locale, ThemePref: p.Theme, QuotaRemainingMode: p.QuotaDisplayMode != prefs.QuotaUsed,
		Phase: traypanel.Phase(t.view().Phase), Refreshing: refreshing, UseMaterial: true,
		Plans: projection.planServices(plans), ReadAt: at,
	}
}

func (t *trayController) pushQuotaPanel() {
	t.mu.Lock()
	s := t.quotaPanel
	t.mu.Unlock()
	if s == nil {
		return
	}
	// Serialize snapshot creation through posting so a slow projection cannot
	// overwrite a newer read or preference change. update uses the scope's Post.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.update(t.quotaModel())
}

func (t *trayController) closeQuotaPanel(s *quotaPanelSession) {
	s.active.Store(false)
	t.mu.Lock()
	if t.quotaPanel != s {
		t.mu.Unlock()
		return
	}
	t.quotaPanel = nil
	t.mu.Unlock()
	s.window.Close()
}

func (t *trayController) quotaActions(s *quotaPanelSession, enqueue func(func())) traypanel.QuotaActions {
	worker := func(fn func()) func() {
		return func() {
			enqueue(func() {
				t.mu.Lock()
				live := t.quotaPanel == s
				t.mu.Unlock()
				if live && s.window.IsVisible() {
					fn()
				}
			})
		}
	}
	closePanel := worker(func() { t.closeQuotaPanel(s) })
	return traypanel.QuotaActions{
		Close: func() {
			s.active.Store(false)
			closePanel()
		},
		Refresh: worker(func() {
			if t.view().Phase == gateway.PhaseReady {
				t.requestRefresh(true, planRefresh{kind: planForce})
			}
		}),
		OpenMain: worker(t.a.ShowMain),
	}
}

// FitContent can grow downwards after the window manager has placed the
// unread panel. Use the measured size even if the OS still reports the old one.
func fitQuotaPanel(cx *core.Scope, root core.View) core.View {
	window := cx.CurrentWindow()
	fitted := core.NewSignal(cx, core.Size{})
	positioned := core.NewMemo(cx, func() bool { return window.Frame().Move })
	root.OnLayout = func(b core.Bounds) { fitted.Set(b.Size) }
	cx.Effect(func() {
		if !window.Visible() || !desktop.Capabilities(cx).Place || !positioned.Get() {
			return
		}
		// Wait for the first position, then let the user drag freely between
		// monitors. Only a new fit or display change needs another clamp.
		size := fitted.Get()
		frame := core.Untracked(cx, window.Frame)
		if size.Width <= 0 || size.Height <= 0 {
			return
		}
		work := shell.WindowDisplay(cx, frame).WorkArea
		if work.Width <= 0 || work.Height <= 0 {
			return
		}
		left, top := core.Points(work.X), core.Points(work.Y)
		x := max(left, min(frame.X, left+max(0, core.Points(work.Width)-size.Width)))
		y := max(top, min(frame.Y, top+max(0, core.Points(work.Height)-size.Height)))
		if x != frame.X || y != frame.Y {
			window.SetFrame(core.WindowFrame{X: x, Y: y, Move: true})
		}
	})
	return root
}

// toggleQuotaPanel runs on the shell worker, in order with tray actions.
func (t *trayController) toggleQuotaPanel() {
	t.hide()
	t.mu.Lock()
	current := t.quotaPanel
	t.mu.Unlock()
	if current != nil && !current.window.IsDestroyed() {
		t.closeQuotaPanel(current)
		return
	}
	s := &quotaPanelSession{}
	initial := t.quotaModel()
	s.window = shell.NewNativePanel(QuotaPanelLabel, shell.NativePanelOptions{
		Tray: nil, Width: 1080, Height: 2880, FitContent: true, HideOnBlur: false, Material: desktop.WindowMaterialPopover,
	}, func(cx *core.Scope, enqueue func(func())) core.Node {
		if desktop.Capabilities(cx).Level {
			desktop.SetWindowLevel(cx, desktop.WindowLevelFloating)
		}
		window := cx.CurrentWindow()
		cx.Effect(func() {
			visible := window.Visible()
			if was := s.active.Swap(visible); visible && !was {
				enqueue(func() {
					if s.open() {
						t.requestRefresh(true, ifOlderThan(planRefreshBackground))
					}
				})
			}
		})
		window.OnClosing(cx, func(*core.WindowClosing) { s.active.Store(false) })
		root := traypanel.MountQuota(cx, initial, t.quotaActions(s, enqueue), func(update func(*traypanel.QuotaModel), _ func()) {
			s.update = update
		})
		return fitQuotaPanel(cx, root)
	})
	if s.window == nil || s.update == nil {
		return
	}
	closePanel := func() { t.closeQuotaPanel(s) }
	s.window.OnClosing(closePanel)
	s.window.OnHidden(closePanel)
	s.window.OnClosed(closePanel)
	t.mu.Lock()
	t.quotaPanel = s
	if !t.refreshing || t.retryPlans.kind == planReuse {
		t.subscriptionsAttemptAt = time.Time{}
	}
	t.mu.Unlock()
	// Catch changes during mount before the first visible frame.
	t.pushQuotaPanel()
	s.window.Show()
}
