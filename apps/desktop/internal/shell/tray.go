package shell

import (
	"errors"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

type MenuItem = desktop.MenuItem
type TrayOptions struct {
	Icon               []byte
	Template           bool
	Title, Tooltip     string
	Menu               []MenuItem
	Click, Unavailable func()
	DoubleClick        func()
}

type Tray struct {
	app     *App
	tray    *desktop.Tray
	menu    []MenuItem
	anchor  core.Bounds
	visible atomic.Bool
}

func NewTray(o TrayOptions) (*Tray, error) {
	a := Current()
	t := &Tray{app: a, menu: o.Menu}
	err := a.Do(a.ctx, func() error {
		opts := desktop.TrayOptions{Icon: o.Icon, Template: o.Template, Title: o.Title, Tooltip: o.Tooltip}
		if o.Click != nil {
			opts.OnClick = func() {
				t.anchor, _ = t.tray.ClickBounds()
				a.callbacks.add(o.Click)
			}
		}
		if o.Menu != nil {
			opts.Menu = func() []desktop.MenuItem {
				t.anchor, _ = t.tray.ClickBounds()
				return t.menu
			}
		}
		t.tray = desktop.NewTray(a.scope, opts)
		if t.tray == nil {
			return errors.New("no system tray")
		}
		if o.Click != nil {
			secondary(t.tray, opts.OnClick)
		}
		if tr, ok := any(t.tray).(doubleClickTray); ok && o.DoubleClick != nil && a.scope.Env().OS() == core.OSWindows {
			tr.OnDoubleClick(func() { a.callbacks.add(o.DoubleClick) })
		}
		a.scope.Effect(func() {
			visible := t.tray.Visible()
			t.visible.Store(visible)
			if !visible && o.Unavailable != nil {
				a.callbacks.add(o.Unavailable)
			}
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (t *Tray) Visible() bool { return t != nil && t.visible.Load() }

func (t *Tray) Bounds() (r Rectangle) {
	_ = t.app.Do(t.app.ctx, func() error { r = rectangle(t.anchor); return nil })
	return
}

func (t *Tray) SetTitle(v string) { t.app.Post(func() { t.tray.SetTitle(v) }) }

func (t *Tray) SetTooltip(v string) { t.app.Post(func() { t.tray.SetTooltip(v) }) }

func (t *Tray) SetIcon(png []byte, template bool) {
	t.app.Post(func() { t.tray.SetIcon(png, template) })
}

func (t *Tray) SetMenu(menu []MenuItem) { t.app.Post(func() { t.menu = menu }) }

// Tray menu actions must run off the graph, just like primary clicks.
func Action(label string, fn func()) MenuItem {
	return MenuItem{Label: label, OnSelect: func() { Current().callbacks.add(fn) }}
}

func Separator() MenuItem { return MenuItem{Separator: true} }

func anchorWithGap(b core.Bounds, gap int) core.Bounds {
	b.Origin.Y -= core.Points(gap)
	b.Size.Height += 2 * core.Points(gap)
	return b
}

func (t *Tray) hasAnchor() bool {
	return t != nil && t.anchor.Size.Width > 0 && t.anchor.Size.Height > 0
}

// WorkAreaForTray reads the display containing the tray icon's center, or
// the primary display without an anchor. Call only on the NSGo graph.
func WorkAreaForTray(t *Tray) Rectangle {
	a := Current()
	if a == nil {
		return Rectangle{}
	}
	var center Rectangle
	if t.hasAnchor() {
		r := rectangle(t.anchor)
		center = Rectangle{r.X + r.Width/2, r.Y + r.Height/2, 1, 1}
	}
	return Matching(displays(desktop.Monitors(a.scope)), center).WorkArea
}

func (t *Tray) present(s *Surface) {
	s.pendingUnanchoredShow = s.fitContent && !s.fitted && !t.hasAnchor() && desktop.Capabilities(t.app.scope).Place
	if !s.pendingUnanchoredShow && !t.place(s, true) {
		s.window.Show()
	}
}

func (t *Tray) place(s *Surface, show bool) bool {
	if !desktop.Capabilities(t.app.scope).Place {
		return false
	}
	if t.hasAnchor() {
		b := anchorWithGap(t.anchor, s.options.Gap)
		if show {
			return s.window.ShowAt(b, core.PlaceBottom) == nil
		}
		return s.window.MoveTo(b, core.PlaceBottom) == nil
	}
	work := WorkAreaForTray(t)
	if work.Width > 0 {
		r := s.frame
		if s.fitContent {
			size := s.contentSize()
			r.Width, r.Height = points(size.Width), points(size.Height)
		}
		r.X = max(work.X, work.X+(work.Width-r.Width)/2)
		r.Y = max(work.Y, work.Y+(work.Height-r.Height)/2)
		if s.fitContent {
			// Move only. A resize here would compete with NSGo's next fit.
			r.Width, r.Height = 0, 0
		}
		s.window.SetFrame(r.frame(true))
	}
	return false
}
