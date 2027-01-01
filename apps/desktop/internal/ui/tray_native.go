package ui

import (
	"math"
	"sync"
	"sync/atomic"

	nscore "github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui/traypanel"
)

// One mailbox per mounted window. A slow projection must never replace a
// newer sample, even if the same window has since been presented again.
type trayNativeSession struct {
	reset        func()
	update       func(*traypanel.Model)
	post         func(func())
	sequence     atomic.Uint64
	presentation atomic.Uint64
	mu           sync.Mutex
	pending      *traypanel.Model
}

func (s *trayNativeSession) submit(seq uint64, m *traypanel.Model) {
	s.mu.Lock()
	if seq != s.sequence.Load() {
		s.mu.Unlock()
		return
	}
	scheduled := s.pending != nil
	s.pending = m
	s.mu.Unlock()
	if scheduled {
		return
	}
	s.post(func() {
		s.mu.Lock()
		next := s.pending
		s.pending = nil
		s.mu.Unlock()
		s.update(next)
	})
}

func (t *trayController) projection() trayProjection {
	s := trayProjection{view: t.view(), values: t.preferences(), display: t.a.display(), now: t.now()}
	t.mu.Lock()
	defer t.mu.Unlock()
	s.digest, s.digestAt, s.refreshing = t.digest, t.digestAt, t.refreshing
	s.pending = traypanel.ACPPending{TurnCount: t.acpTurns, ConfigCount: t.acpConfigs}
	if t.credentialPending != nil {
		cp := *t.credentialPending
		cp.ExpiresAt = cloneTime(cp.ExpiresAt)
		s.credentialPending = &cp
	}
	s.copied, s.copyFailed = t.copyFeedback, t.copyError
	// Other updates can project the new Core count before refreshGrants runs.
	if s.view.ActiveRawGrants != t.grants.count {
		return s
	}
	s.grantsError = t.grants.errorKey()
	for _, g := range t.grants.active {
		g.revoking = t.grants.revoking[g.ID] != 0
		s.grants = append(s.grants, g)
	}
	return s
}

func (t *trayController) pushNative() {
	t.mu.Lock()
	s := t.session
	t.mu.Unlock()
	if s != nil {
		seq := s.sequence.Add(1)
		s.submit(seq, t.projection().model())
	}
}

func (t *trayController) setACPPending(turns, configs int) {
	if t.view().Phase != core.PhaseReady {
		turns, configs = 0, 0
	}
	t.mu.Lock()
	changed := turns != t.acpTurns || configs != t.acpConfigs
	t.acpTurns, t.acpConfigs = turns, configs
	t.mu.Unlock()
	if changed {
		t.pushNative()
	}
}

func (t *trayController) setCredentialPending(p *traypanel.PendingCredential) {
	t.mu.Lock()
	if p == nil {
		t.credentialPending = nil
	} else {
		cp := *p
		cp.ExpiresAt = cloneTime(cp.ExpiresAt)
		t.credentialPending = &cp
	}
	t.mu.Unlock()
	t.refreshChrome()
	t.pushNative()
}

// The display containing the click, text scale and effective material are
// graph-owned. Keep the projection independent of window frame changes.
func fitTrayModel(cx *nscore.Scope, tray *shell.Tray, source *traypanel.Model) *traypanel.Model {
	m := *source
	z := float64(cx.Env().FontScale())
	if math.IsNaN(z) || math.IsInf(z, 0) {
		z = 1
	}
	z = min(3, max(1, z))
	m.MaxWidth, m.MaxHeight = PopoverWidth*z, popoverMaxHeight*z
	work := shell.WorkAreaForTray(tray)
	if work.Width > 0 {
		m.MaxWidth = min(m.MaxWidth, max(1, float64(work.Width)-16))
	}
	if work.Height > 0 {
		m.MaxHeight = min(m.MaxHeight, max(1, float64(work.Height)-16-popoverGap))
	}
	m.UseMaterial = cx.Env().OS() != nscore.OSLinux && cx.Env().WindowMaterial() != desktop.WindowMaterialNone
	return &m
}

func (t *trayController) buildPopover(tray *shell.Tray) *shell.Surface {
	s := &trayNativeSession{}
	initial := t.projection().model()
	// The shell enforces WindowMaterialNone on Linux.
	w := shell.NewNativePanel(PopoverLabel, shell.NativePanelOptions{
		Tray: tray, Gap: popoverGap, Width: 1080, Height: 2880,
		FitContent: true, HideOnBlur: true, Material: desktop.WindowMaterialPopover,
	},
		func(cx *nscore.Scope, enqueue func(func())) nscore.Node {
			latest := fitTrayModel(cx, tray, initial)
			return traypanel.Mount(cx, latest, t.nativeActions(s, enqueue), func(update func(*traypanel.Model), reset func()) {
				s.post, s.reset = cx.Post, reset
				s.update = func(m *traypanel.Model) {
					latest = fitTrayModel(cx, tray, m)
					update(latest)
				}
				cx.Effect(func() {
					next := fitTrayModel(cx, tray, latest)
					if next.MaxWidth != latest.MaxWidth || next.MaxHeight != latest.MaxHeight || next.UseMaterial != latest.UseMaterial {
						latest = next
						update(next)
					}
				})
			})
		})
	if w == nil || s.reset == nil {
		return nil
	}
	w.OnClosing(t.closing)
	w.OnHidden(func() { t.onPopoverHidden(w) })
	w.OnPlacementError(func(error) { t.onPopoverPlacementError(w) })
	w.OnClosed(func() {
		t.mu.Lock()
		if t.popover == w && t.session == s {
			t.popover, t.session = nil, nil
			t.presented, t.handoff = false, false
			t.invalidateGrantRowsLocked()
		}
		t.mu.Unlock()
		t.a.windowClosed(PopoverLabel)
	})
	t.mu.Lock()
	t.popover, t.session = w, s
	t.mu.Unlock()
	return w
}

func (t *trayController) privacyNavigationPage() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.digest != nil {
		if p := t.digest.Privacy; p != nil && p.Checked+p.Unchecked > 0 {
			return "privacyOverview"
		}
	}
	return "safety"
}

func (t *trayController) nativeActions(s *trayNativeSession, enqueue func(func())) traypanel.Actions {
	worker := func(fn func()) func() {
		return func() {
			gen := s.presentation.Load()
			enqueue(func() {
				t.mu.Lock()
				live := t.session == s && t.presented && gen == t.presentation
				t.mu.Unlock()
				if live && t.popoverVisible() {
					fn()
				}
			})
		}
	}
	action := func(a TrayAction) func() { return worker(func() { _ = t.perform(a) }) }
	navigate := func(page string) func() { return action(TrayAction{Kind: TrayNavigate, Page: page}) }
	op := func(op CoreOp) func() {
		return worker(func() {
			phase := t.view().Phase
			canStart := phase == core.PhaseStopped || phase == core.PhaseExited || phase == core.PhaseError
			if (op == CoreStart && canStart) || (op != CoreStart && phase == core.PhaseReady) {
				_ = t.perform(TrayAction{Kind: TrayCore, Op: op})
			}
		})
	}
	return traypanel.Actions{
		OpenMain:         action(TrayAction{Kind: TrayOpen}),
		OpenSettings:     navigate("settings"),
		ToggleQuotaPanel: worker(t.toggleQuotaPanel),
		Close:            worker(t.dismiss),
		Quit:             action(TrayAction{Kind: TrayQuit}),
		CopyURL:          worker(func() { copyURL := t.prepareCopy(); go copyURL() }),
		Refresh:          action(TrayAction{Kind: TrayRefresh}),
		StartCore:        op(CoreStart),
		StopCore:         op(CoreStop),
		RestartCore:      op(CoreRestart),
		OpenFailures:     navigate("failedToday"),
		OpenPrivacy: worker(func() {
			_ = t.perform(TrayAction{Kind: TrayNavigate, Page: t.privacyNavigationPage()})
		}),
		OpenRawAccess:          action(TrayAction{Kind: TrayRawAccess}),
		OpenACPActivity:        navigate(acpActivityPage),
		OpenACPChanges:         navigate("acpChanges"),
		OpenCredentialApproval: func(id string) { worker(func() { t.hide(); t.a.FocusCredentialApproval(id) })() },
		DenyCredentialApproval: func(id string) { worker(func() { t.hide(); t.a.denyCurrentCredentialApproval(id) })() },
		RevokeRawGrant:         func(id string) { worker(func() { t.revokeGrant(id) })() },
	}
}

func (t *trayController) present() {
	t.mu.Lock()
	w, s := t.popover, t.session
	if w == nil || s == nil {
		t.mu.Unlock()
		return
	}
	t.presentation++
	gen := t.presentation
	s.presentation.Store(gen)
	t.presented, t.handoff = true, false
	t.copyFeedback, t.copyError = false, false
	t.mu.Unlock()
	s.reset()
	t.pushNative()
	var pid int
	t.onMain(func() { pid = t.frontmostOtherApp() })
	t.mu.Lock()
	t.returnTo = pid
	t.mu.Unlock()
	w.Show()
	t.requestRefresh(false, ifOlderThan(planRefreshVisible))
	t.refreshGrants(true)
}

// A hide queued before a reopen can reach the worker after Show.
func (t *trayController) onPopoverHidden(w *shell.Surface) {
	if w.IsVisible() {
		return
	}
	t.mu.Lock()
	if w != t.popover || !t.presented {
		t.mu.Unlock()
		return
	}
	t.popoverHiddenAt = t.now()
	t.presented, t.handoff, t.returnTo = false, false, 0
	t.invalidateGrantRowsLocked()
	t.mu.Unlock()
	t.a.reclaim.Hidden(PopoverLabel)
	t.pushNative()
}

func (t *trayController) onPopoverPlacementError(w *shell.Surface) {
	if w.IsVisible() {
		return
	}
	t.mu.Lock()
	current := w == t.popover
	t.mu.Unlock()
	if current {
		t.onPopoverHidden(w)
		t.a.ShowMain()
	}
}
