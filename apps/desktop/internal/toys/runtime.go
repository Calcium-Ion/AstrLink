package toys

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/view"
)

type Prefs = scene.Prefs
type Today = scene.Today

type system interface {
	available() bool
	geometry(checkFullscreen bool) (geometry, bool)
	openProbe(context.Context) (probe, <-chan time.Time)
}

type probe interface {
	pointer() (point, bool, bool)
	idleSeconds() (float64, bool)
	close()
}

type Deps struct {
	Prefs             func() Prefs
	Activity          func(context.Context, string) (json.RawMessage, bool)
	Today             func(context.Context) (*Today, bool)
	Navigate          func(scene.ActionKind)
	VisibilityChanged func(scene.PetVisibility)
	ConfigDir         string
	Debug             bool
	Now               func() time.Time
}

// One worker serializes opening, closing and disk writes. It can wait for
// the graph. The graph never waits for this worker or a platform call.
type Runtime struct {
	ctx        context.Context
	sys        system
	deps       Deps
	jobs       chan func()
	done       chan struct{}
	generation uint64
	live       *panel
	visibility scene.PetVisibility
}

func New(ctx context.Context, deps Deps) *Runtime {
	return newRuntime(ctx, desktopSystem{}, deps)
}

func newRuntime(ctx context.Context, sys system, deps Deps) *Runtime {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	r := &Runtime{ctx: ctx, sys: sys, deps: deps, jobs: make(chan func()), done: make(chan struct{})}
	go r.run()
	return r
}

func (r *Runtime) run() {
	defer close(r.done)
	defer r.stop()
	for {
		var closed <-chan struct{}
		if r.live != nil {
			closed = r.live.ctx.Done()
		}
		select {
		case <-r.ctx.Done():
			return
		case <-closed:
			r.stop()
		case job := <-r.jobs:
			job()
		}
	}
}

// Wait joins the final memo write even when shell callbacks have stopped.
func (r *Runtime) Wait() { <-r.done }

func (r *Runtime) do(fn func()) bool {
	done := make(chan struct{})
	select {
	case <-r.ctx.Done():
		return false
	case r.jobs <- func() { defer close(done); fn() }:
		<-done
		return true
	}
}

// Available gates both preload and the native runtime.
func Available() bool { return desktopSystem{}.available() }

func (r *Runtime) Apply() { r.do(r.reconcile) }

func (r *Runtime) PrefsChanged() {
	r.do(func() {
		if p := r.live; p != nil {
			p.preferences(r.deps.Prefs())
		}
	})
}

func (r *Runtime) reconcile() {
	prefs := r.deps.Prefs()
	if !prefs.On().Pet || !r.sys.available() || r.ctx.Err() != nil {
		r.stop()
		return
	}
	if p := r.live; p != nil {
		if p.ctx.Err() == nil && !p.window.IsDestroyed() {
			p.preferences(prefs)
			return
		}
		r.stop()
	}
	screens, ok := r.sys.geometry(prefs.Pet.HideOnFullscreen)
	if !ok {
		return
	}
	homes := r.loadHomes()
	at, ok := homeScreen(screens.screens, homePoint(homes))
	if !ok {
		return
	}
	memo, err := LoadMemo(r.deps.ConfigDir, r.deps.Now().Format(time.DateOnly))
	if err != nil {
		log.Printf("astrlink: load pet memo: %v", err)
		return
	}
	prefs.Quiet = memo.Quiet
	r.generation++
	ctx, cancel := context.WithCancel(r.ctx)
	p := &panel{r: r, ctx: ctx, cancel: cancel, generation: r.generation, screen: at, dock: screens.dock}
	frame := windowFrame(at.frame)
	w := shell.NewNativeOverlay(PetLabel, shell.NativeOverlayOptions{Bounds: frame, AlwaysOnTop: true, PointerEvents: desktop.WindowPointerNone},
		func(cx *core.Scope, enqueue func(func())) core.Node {
			return p.mount(cx, enqueue, prefs, memo)
		})
	if w == nil || w.IsDestroyed() || p.cx == nil {
		cancel()
		return
	}
	p.window = w
	p.surface.Store(w)
	r.live = p
	w.OnPlacementError(func(err error) {
		log.Printf("astrlink: place desktop pet: %v", err)
		p.post(p.disable)
	})
	w.OnReadyToShow(p.syncVisibility)
	p.workers.Go(func() { p.poll(screens, homes) })
	p.workers.Go(p.feed)
}

func (r *Runtime) stop() {
	if p := r.live; p != nil {
		r.live = nil
		// Route through the still-live scope before Close disposes it.
		p.post(p.disable)
		p.cancel()
		p.window.Hide()
		p.window.Close()
		p.workers.Wait()
		p.save()
		r.publishVisibility(scene.PetVisibility{})
	}
}

func (r *Runtime) Visibility() (v scene.PetVisibility) {
	r.do(func() { v = r.visibility })
	return v
}

func (r *Runtime) Resume() (v scene.PetVisibility) {
	r.do(func() {
		if p := r.live; p != nil && p.post(func() { p.input(scene.Input{Resume: true}) }) {
			p.applyVisibility()
		}
		v = r.visibility
	})
	return v
}

func (r *Runtime) publishVisibility(v scene.PetVisibility) {
	if r.visibility != v {
		r.visibility = v
		if r.deps.VisibilityChanged != nil {
			r.deps.VisibilityChanged(v)
		}
	}
}

func (p *panel) syncVisibility() { p.r.do(p.applyVisibility) }

// The lifecycle worker checks the latest state, including on first show.
// An old callback must never bring back a disabled or replaced panel.
func (p *panel) applyVisibility() {
	if p.r.live != p || p.ctx.Err() != nil || p.closing() {
		return
	}
	var v scene.PetVisibility
	if hidden := p.hidden.Load(); hidden != nil {
		v = *hidden
	}
	if show := !v.Hidden(); p.shown != show {
		p.shown = show
		if p.shown {
			preventActivation(p.window)
			p.window.ShowInactive()
			styleWindow(p.window)
			frontRegardless(p.window)
		} else {
			p.window.Hide()
		}
	}
	p.r.publishVisibility(v)
}

func (p *panel) save() {
	if snapshot := p.latest.Load(); snapshot != nil {
		m := *snapshot
		// A platform close can dispose the scope during the import write.
		// Never overwrite the durable import marker with the pre-import memo.
		if p.pendingImport != nil && !m.Imported {
			var ok bool
			m, ok = MergeLegacyMemo(m, p.pendingImport, p.r.deps.Now().Format(time.DateOnly))
			if !ok {
				return
			}
		}
		if err := SaveMemo(p.r.deps.ConfigDir, m); err != nil {
			log.Printf("astrlink: save pet memo: %v", err)
		}
	}
}

// ImportLegacyMemoFile is for callers that have exclusive access to the
// memo before the pet runtime starts or while its panel is disabled.
func ImportLegacyMemoFile(configDir, raw, today string) (bool, error) {
	if configDir == "" {
		return false, os.ErrNotExist
	}
	m, err := LoadMemo(configDir, today)
	if err != nil {
		return false, err
	}
	merged, valid := MergeLegacyMemo(m, []byte(raw), today)
	if !valid {
		return false, nil
	}
	if err := SaveMemo(configDir, merged); err != nil {
		return false, err
	}
	return true, nil
}

// ImportLegacyPetMemo serializes the import with toggles and scheduled
// saves. Merge against the live memo so unsaved pats and replies survive.
func (r *Runtime) ImportLegacyPetMemo(raw string) (ok bool, err error) {
	if !r.do(func() {
		today := r.deps.Now().Format(time.DateOnly)
		p := r.live
		if p == nil {
			ok, err = ImportLegacyMemoFile(r.deps.ConfigDir, raw, today)
			return
		}
		m := *p.latest.Load()
		data := []byte(raw)
		if r.deps.ConfigDir == "" {
			return
		}
		merged, valid := MergeLegacyMemo(m, data, today)
		if !valid {
			return
		}
		if err = SaveMemo(r.deps.ConfigDir, merged); err != nil {
			return
		}
		ok = true
		// Keep JSON parsing off the graph. Rebase only if the simulation
		// changed the memo during the atomic write.
		for {
			applied := false
			if !p.post(func() {
				if reflect.DeepEqual(*p.latest.Load(), m) {
					p.input(scene.Input{Memo: &merged})
					applied = true
				}
			}) {
				// Scope is disposed so the graph will not overwrite latest.
				// Publish the persisted memo immediately so concurrent imports
				// before onClosed never observe Imported=false a second time.
				snapshot := merged
				p.latest.Store(&snapshot)
				p.pendingImport = data
				return
			}
			if applied {
				return
			}
			m = *p.latest.Load()
			merged, valid = MergeLegacyMemo(m, data, r.deps.Now().Format(time.DateOnly))
			if !valid {
				return
			}
		}
	}) {
		return false, r.ctx.Err()
	}
	return
}

// Only the graph reads or mutates simulation state. latest is a detached
// shutdown snapshot, also available after the scope has been disposed.
type panel struct {
	r               *Runtime
	generation      uint64
	ctx             context.Context
	cancel          context.CancelFunc
	workers         sync.WaitGroup
	window          *shell.Surface
	surface         atomic.Pointer[shell.Surface]
	latest          atomic.Pointer[scene.Memo]
	activity        atomic.Pointer[json.RawMessage]
	hidden          atomic.Pointer[scene.PetVisibility] // nil while visible
	checkFullscreen atomic.Bool
	shown           bool   // lifecycle worker only
	pendingImport   []byte // lifecycle worker only

	cx              *core.Scope
	enqueue         func(func())
	engine          *scene.PetEngine
	signal          *core.Signal[scene.Frame]
	frame           scene.Frame
	screen          screen
	dock            *rect
	quiet           bool
	lastLocal       time.Time
	press, lastMove scene.Point
	lastPointer     *scene.Pointer
}

func (p *panel) mount(cx *core.Scope, enqueue func(func()), prefs Prefs, memo scene.Memo) core.Node {
	p.cx, p.enqueue = cx, enqueue
	p.engine = scene.NewEngine()
	p.signal = core.NewSignalFunc(cx, scene.Frame{}, func(a, b scene.Frame) bool { return a.RenderKey == b.RenderKey })
	cx.Cleanup(p.cancel)
	g := p.geometry()
	p.input(scene.Input{Prefs: &prefs, Memo: &memo, Geometry: &g})
	cx.Effect(func() {
		// shell.watchOverlay disables input and closes on compositor loss.
		caps := desktop.Capabilities(cx)
		if !desktop.Transparent(cx) || !caps.Transparent || !caps.Place {
			p.disable()
			return
		}
		if dpr := float64(cx.Env().PixelRatio()); dpr > 0 && dpr != p.frame.Geometry.DPR {
			g := p.geometry()
			p.input(scene.Input{Geometry: &g})
		}
	})
	root := view.Mount(cx, p.signal.Get, p.input)
	last := cx.Now()
	var animate func()
	animate = func() {
		if p.ctx.Err() != nil {
			return
		}
		now := cx.Now()
		// Step clamps elapsed time to 200 ms and integrates in <= 1/30 s slices.
		p.step(now.Sub(last))
		last = now
		cx.AfterFunc(p.frame.NextDelay, animate)
	}
	cx.AfterFunc(p.frame.NextDelay, animate)
	cx.Post(func() {
		if p.ctx.Err() == nil && !p.closing() && desktop.Transparent(cx) {
			p.pointerMode(p.frame.PointerMode)
		}
	})
	return root
}

func (p *panel) geometry() scene.Geometry {
	return sceneGeometry(p.screen, p.dock, platformMinTop, float64(p.cx.Env().PixelRatio()))
}

func (p *panel) closing() bool {
	w := p.surface.Load()
	return w != nil && w.IsClosing()
}

func (p *panel) disable() {
	p.pointerMode(scene.PointerNone)
	p.cancel()
}

func (p *panel) pointerMode(mode scene.PointerMode) {
	events := desktop.WindowPointerNone
	switch mode {
	case scene.PointerPainted:
		events = desktop.WindowPointerPainted
	case scene.PointerAuto:
		events = desktop.WindowPointerAuto
	}
	if w := p.surface.Load(); w != nil {
		w.SetPointerEvents(events)
		return
	}
	desktop.SetWindowPointerEvents(p.cx, events)
}

func (p *panel) input(in scene.Input) {
	if p.ctx.Err() != nil || p.closing() && in.Memo == nil || in.Generation != 0 && in.Generation != p.generation {
		return
	}
	in.Generation = p.generation
	if in.At.IsZero() {
		in.At = p.cx.WallTime()
	}
	if g := in.Gesture; g != nil {
		if in.At.Before(p.lastLocal) {
			return
		}
		p.lastLocal = in.At
		p.lastPointer = nil
		switch g.Kind {
		case scene.GestureDown:
			p.press, p.lastMove = g.Position, g.Position
		case scene.GestureMove:
			p.lastMove = g.Position
			p.interpolateDragStart(g.Position, in.At)
		}
	}
	if in.Memo != nil {
		p.quiet = in.Memo.Quiet
	}
	if in.Prefs != nil {
		p.checkFullscreen.Store(in.Prefs.Pet.HideOnFullscreen)
	}
	p.engine.Apply(in)
	p.step(0)
}

// The scene anchors a grab at the first move beyond five points. When
// events coalesce, supply that crossing before the actual cursor position
// so a fast first move can't anchor the grab far outside the pet.
func (p *panel) interpolateDragStart(pos scene.Point, at time.Time) {
	if !p.frame.HoldActive || p.frame.CarryActive || !p.frame.Pose.GrabEnabled {
		return
	}
	const crossing = 6
	dx, dy := pos.X-p.press.X, pos.Y-p.press.Y
	if d := math.Hypot(dx, dy); d > crossing {
		start := scene.Point{X: p.press.X + crossing*dx/d, Y: p.press.Y + crossing*dy/d}
		p.engine.Apply(scene.Input{Generation: p.generation, At: at,
			Gesture: &scene.Gesture{Kind: scene.GestureMove, Position: start}})
	}
}

func (p *panel) step(dt time.Duration) {
	f, actions := p.engine.Step(dt, p.cx.WallTime())
	if f.Visibility != p.frame.Visibility {
		if f.Visibility.Hidden() {
			visibility := f.Visibility
			p.hidden.Store(&visibility)
		} else {
			p.hidden.Store(nil)
		}
		p.pointerMode(f.PointerMode)
		if p.surface.Load() != nil {
			p.enqueue(p.syncVisibility)
		}
	}
	p.signal.Set(f) // Signal equality compares only RenderKey.
	p.frame = f
	if snapshot := p.engine.TakeMemoSnapshot(); snapshot != nil {
		p.latest.Store(snapshot)
	}
	for _, a := range actions {
		switch a.Kind {
		case scene.ActionSetPointerMode:
			if !f.Visibility.Hidden() {
				p.pointerMode(a.PointerMode)
			}
		case scene.ActionSetQuiet:
			// The engine applies quiet before returning the action. Keep it
			// across locale-only and settings changes.
			p.quiet = a.Quiet
		case scene.ActionSaveMemo:
			p.enqueue(func() {
				p.r.do(func() {
					if p.r.live == p {
						p.save()
					}
				})
			})
		case scene.ActionOpenMain, scene.ActionOpenSettings, scene.ActionOpenRecords:
			p.enqueue(func() {
				if p.ctx.Err() == nil && p.r.deps.Navigate != nil {
					p.r.deps.Navigate(a.Kind)
				}
			})
		}
	}
}

// A single outstanding sample per producer bounds the queue without
// dropping button transitions. Disposing the owner releases waiting workers.
func (p *panel) post(fn func()) bool {
	if p.ctx.Err() != nil {
		return false
	}
	done := make(chan struct{})
	p.cx.Post(func() {
		defer close(done)
		if p.ctx.Err() == nil {
			fn()
		}
	})
	select {
	case <-done:
		return p.ctx.Err() == nil
	case <-p.ctx.Done():
		return false
	}
}

func (p *panel) preferences(prefs Prefs) {
	now := p.r.deps.Now()
	p.post(func() {
		prefs.Quiet = p.quiet
		p.input(scene.Input{Generation: p.generation, At: now, Prefs: &prefs})
	})
}

type feedState struct {
	today     *Today
	todayAt   time.Time
	todayDate string
}

func (s *feedState) rollover(now time.Time) {
	if date := now.In(time.Local).Format(time.DateOnly); date != s.todayDate {
		*s = feedState{todayDate: date}
	}
}

func (r *Runtime) readFeed(parent context.Context, state *feedState) *scene.Reading {
	if r.debugOverrides().Sample {
		return &scene.Reading{Sample: true}
	}
	if r.deps.Activity == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	now := r.deps.Now()
	state.rollover(now)
	since := now.Add(-feedWindowMinutes * time.Minute).UTC().Format("2006-01-02T15:04:05.000Z07:00")
	data, ok := r.deps.Activity(ctx, since)
	if !ok {
		return nil
	}
	prepared := scene.PrepareActivity(data)
	now = r.deps.Now()
	state.rollover(now)
	if r.deps.Today != nil && (state.todayAt.IsZero() || now.Sub(state.todayAt) >= tokensInterval) {
		if today, ok := r.deps.Today(ctx); ok && today != nil {
			state.today = today
		}
		state.todayAt = now
	}
	// A summary request can itself straddle midnight.
	state.rollover(r.deps.Now())
	return &scene.Reading{Activity: data, Prepared: prepared, Today: state.today}
}

func (p *panel) feed() {
	t := time.NewTicker(feedInterval)
	defer t.Stop()
	var state feedState
	for p.ctx.Err() == nil {
		if reading := p.r.readFeed(p.ctx, &state); reading != nil {
			p.activity.Store(&reading.Activity)
			date := state.todayDate
			p.post(func() {
				now := p.cx.WallTime()
				if reading.Today != nil && now.In(time.Local).Format(time.DateOnly) != date {
					reading.Today = nil
				}
				p.input(scene.Input{Generation: p.generation, At: now, Reading: reading})
			})
		}
		select {
		case <-p.ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *panel) poll(g geometry, homes map[string]point) {
	probe, ticks := p.r.sys.openProbe(p.ctx)
	defer probe.close()
	debug := p.r.debugOverrides()
	var down bool
	for n := 1; ; n++ {
		select {
		case <-p.ctx.Done():
			return
		case _, open := <-ticks:
			if !open {
				return
			}
		}
		if n%150 == 0 {
			debug = p.r.debugOverrides()
		}
		refresh := n%30 == 0
		if !refresh && p.hidden.Load() != nil {
			continue
		}
		var idle *scene.Idle
		if refresh {
			if next, ok := p.r.sys.geometry(p.checkFullscreen.Load()); ok {
				g = next
			}
			seconds, available := probe.idleSeconds()
			short, long := awayWaits(debug.AwayAfter)
			var activity json.RawMessage
			if a := p.activity.Load(); a != nil {
				activity = *a
			}
			away := awayAfter(short, long, aiQuietSeconds(activity, p.r.deps.Now()))
			idle = &scene.Idle{Available: available, IdleDuration: time.Duration(seconds * float64(time.Second)), AwayAfter: time.Duration(away * float64(time.Second))}
		}
		now := p.r.deps.Now()
		at, ok, pressed := probe.pointer()
		ptr := scene.Pointer{Source: scene.PointerGlobal, Global: scene.Point{X: at.x, Y: at.y}, Down: pressed, Lost: !ok}
		if pressed != down {
			ptr.Edge = scene.EdgeUp
			if pressed {
				ptr.Edge = scene.EdgeDown
			}
			down = pressed
		}
		in := scene.Input{Generation: p.generation, At: now, Idle: idle, Pointer: &ptr}
		var moved *screen
		var carried bool
		if !p.post(func() { moved, carried = p.sample(in, g, homePoint(homes), refresh) }) {
			return
		}
		if moved != nil {
			p.window.SetBounds(windowFrame(moved.frame))
			if carried {
				homes[PetLabel] = moved.frame.middle()
				p.r.saveHomes(homes)
			}
		}
	}
}

// Resolve the destination on the graph, against the current grab. The poll
// worker completes SetBounds before it takes another global reading.
func (p *panel) sample(in scene.Input, g geometry, home *point, refresh bool) (*screen, bool) {
	if in.Generation != p.generation || p.closing() {
		return nil, false
	}
	if in.At.IsZero() {
		in.At = p.cx.WallTime()
	}
	var ptr scene.Pointer
	if in.At.Before(p.lastLocal) {
		in.Pointer = nil
	} else if in.Pointer != nil {
		ptr = *in.Pointer
		// Advance the monotonic pointer watermark on every accepted probe,
		// including stationary samples and physical releases, so stale local
		// or global events can neither rewind a drag nor reactivate capture.
		p.lastLocal = in.At
	}
	at := point{ptr.Global.X, ptr.Global.Y}
	// A global sample can continue a local press, never initiate one.
	dragging := in.Pointer != nil && !ptr.Lost && ptr.Down && p.frame.HoldActive
	if dragging && !p.frame.CarryActive && p.frame.Pose.GrabEnabled {
		// Promote a fast first drag crossing onto another display before
		// evaluating monitor handoff so CarryActive is already true.
		s := p.screen
		local := scene.Point{X: (at.x - s.frame.x) / s.scale, Y: (at.y - s.frame.y) / s.scale}
		if d := math.Hypot(local.X-p.press.X, local.Y-p.press.Y); d > 5 {
			if d > 6 {
				p.interpolateDragStart(local, in.At)
			} else {
				p.engine.Apply(scene.Input{Generation: p.generation, At: in.At,
					Gesture: &scene.Gesture{Kind: scene.GestureMove, Position: local}})
			}
			p.step(0)
		}
	}
	var moved *screen
	if dragging && p.frame.CarryActive {
		if to, ok := carriedTo(g.screens, p.screen.frame, at); ok {
			shift := carriedShift(at, p.screen.frame, p.screen.scale, to.frame, to.scale)
			in.Carry = &scene.Carry{DX: shift.x, DY: shift.y}
			moved = &to
		}
	} else if refresh && !p.frame.HoldActive {
		if to, ok := homeScreen(g.screens, home); ok {
			p.screen.fullscreen = to.fullscreen
			if to != p.screen {
				moved = &to
			}
		}
	}
	if moved != nil {
		p.screen = *moved
	}
	if moved != nil || refresh && !p.frame.HoldActive {
		p.dock = g.dock
		geo := p.geometry()
		in.Geometry = &geo
	}
	if in.Pointer != nil {
		s := p.screen
		ptr.Local = scene.Point{X: (at.x - s.frame.x) / s.scale, Y: (at.y - s.frame.y) / s.scale}
		ptr.Outside = !s.frame.holds(at)
		in.Pointer = &ptr
		if dragging && (in.Carry != nil || ptr.Local != p.lastMove) {
			in.Gesture = &scene.Gesture{Kind: scene.GestureMove, Position: ptr.Local}
		}
		// Skip stationary probes, but always observe physical release
		// during a hold, even if the probe missed the down edge.
		if ptr.Edge == scene.EdgeNone && !p.frame.HoldActive && p.lastPointer != nil && *p.lastPointer == ptr {
			in.Pointer = nil
		} else {
			p.lastPointer = &ptr
		}
	}
	if in.Pointer != nil || in.Geometry != nil || in.Idle != nil {
		p.input(in)
	}
	return moved, in.Carry != nil
}

func homePoint(homes map[string]point) *point {
	if h, ok := homes[PetLabel]; ok {
		return &h
	}
	return nil
}

func (r *Runtime) loadHomes() map[string]point {
	homes := map[string]point{}
	if path := r.homesPath(); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var kept map[string][2]float64
			if json.Unmarshal(data, &kept) == nil {
				for k, v := range kept {
					homes[k] = point{v[0], v[1]}
				}
			}
		}
	}
	return homes
}

// InitializationScript tells every page whether the pet can come out, so
// the pets page shows only where she can.
func InitializationScript(available bool) string {
	if available {
		return "window.__ASTRLINK_DESKTOP_TOYS__ = true;"
	}
	return "window.__ASTRLINK_DESKTOP_TOYS__ = false;"
}

// debugOverrides are toys-debug.json's: {"sample": true, "away_after": 20}.
type debugOverrides struct {
	Sample    bool     `json:"sample"`
	AwayAfter *float64 `json:"away_after"`
}

func (r *Runtime) debugOverrides() debugOverrides {
	var d debugOverrides
	if !r.deps.Debug || r.deps.ConfigDir == "" {
		return d
	}
	if data, err := os.ReadFile(filepath.Join(r.deps.ConfigDir, "toys-debug.json")); err == nil {
		if json.Unmarshal(data, &d) != nil {
			d = debugOverrides{}
		}
	}
	return d
}

func (r *Runtime) homesPath() string {
	if r.deps.ConfigDir == "" {
		return ""
	}
	return filepath.Join(r.deps.ConfigDir, homesFile)
}

func (r *Runtime) saveHomes(homes map[string]point) {
	path := r.homesPath()
	if path == "" {
		return
	}
	kept := make(map[string][2]float64, len(homes))
	for label, p := range homes {
		kept[label] = [2]float64{p.x, p.y}
	}
	data, err := json.Marshal(kept)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = os.WriteFile(path, data, 0o644)
		}
	}
	if err != nil {
		log.Printf("astrlink: desktop toys: unable to keep the pets' screens: %v", err)
	}
}
