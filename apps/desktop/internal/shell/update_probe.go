package shell

import (
	"context"
	"crypto/rand"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

// One outstanding challenge belongs to one WebView document. Replacement,
// navigation or a late reply cannot acknowledge a different document.
type updateProbe struct {
	id      string
	replies chan bool
}

func (e *endpoint) replyToUpdateProbe(req bridge.WindowControlRequest) bool {
	if e.update == nil || e.update.id != req.Probe || req.Dirty == nil {
		return false
	}
	p := e.update
	e.update = nil
	p.replies <- *req.Dirty
	return true
}

func WebViewsReadyForUpdate(ctx context.Context) bool {
	a := Current()
	return a != nil && a.probeWebViews(ctx)
}

// LockUpdateEditors collects a fresh acknowledgement after each document
// has disabled user input. Undo partial locks even if a reply is lost.
func LockUpdateEditors(ctx context.Context) (func(), bool) {
	a := Current()
	if a == nil {
		return nil, false
	}
	return a.lockUpdateEditors(ctx)
}

func (a *App) lockUpdateEditors(ctx context.Context) (func(), bool) {
	id := rand.Text()
	release := func() { _ = a.router.Broadcast(bridge.EventWindowUpdateUnlock, id) }
	if !a.checkWebViews(ctx, bridge.EventWindowUpdateLock, id) {
		release()
		return nil, false
	}
	return release, true
}

func (a *App) probeWebViews(ctx context.Context) bool {
	return a.checkWebViews(ctx, bridge.EventWindowUpdateProbe, rand.Text())
}

// Only one caller may challenge a document at a time. Wait off the graph
// and honor the caller's deadline while queued behind an unresponsive page.
func (a *App) checkWebViews(ctx context.Context, event, id string) bool {
	a.probeOnce.Do(func() { a.probeSlot = make(chan struct{}, 1) })
	select {
	case a.probeSlot <- struct{}{}:
		defer func() { <-a.probeSlot }()
	case <-ctx.Done():
		return false
	case <-a.ctx.Done():
		return false
	}
	var probe *updateProbe
	pages := map[string]*endpoint{}
	if err := a.Do(ctx, func() error {
		probe = &updateProbe{id: id, replies: make(chan bool, len(a.windows))}
		for label, s := range a.windows {
			if s.native {
				continue
			}
			e := s.page
			if e == nil || !e.ready || s.IsClosing() || e.ctx.Err() != nil {
				return errCaller
			}
			e.update = probe
			pages[label] = e
			if err := a.router.Emit(e.caller, event, probe.id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return false
	}
	for range pages {
		select {
		case dirty := <-probe.replies:
			if dirty {
				return false
			}
		case <-ctx.Done():
			return false
		case <-a.ctx.Done():
			return false
		}
	}
	return a.Do(ctx, func() error {
		for label, s := range a.windows {
			if !s.native && (s.page == nil || pages[label] != s.page || s.IsClosing() || s.page.ctx.Err() != nil) {
				return errCaller
			}
		}
		return nil
	}) == nil
}
