package shell

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

type probeRouter struct {
	bridge.Router
	emit   func(bridge.Caller, string)
	unlock func(string)
}

func (r probeRouter) Emit(c bridge.Caller, event string, payload any) error {
	if event != bridge.EventWindowUpdateProbe && event != bridge.EventWindowUpdateLock {
		return errCaller
	}
	r.emit(c, payload.(string))
	return nil
}

func (r probeRouter) Broadcast(event string, payload any) error {
	if event != bridge.EventWindowUpdateUnlock {
		return errCaller
	}
	r.unlock(payload.(string))
	return nil
}

func TestUpdateProbeRequiresEveryDocument(t *testing.T) {
	for _, scenario := range []string{"clean", "dirty", "loading", "unresponsive", "stale", "replacement"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a := &App{Dispatcher: Dispatcher{ctx: t.Context(), post: func(fn func()) { fn() }}, windows: map[string]*Surface{}}
			for _, label := range []string{"main", "other"} {
				a.windows[label] = &Surface{Label: label, app: a, page: &endpoint{caller: bridge.Caller{Label: label}, ctx: t.Context(), ready: label == "main" || scenario != "loading"}}
			}
			a.router = probeRouter{emit: func(c bridge.Caller, probe string) {
				s := a.windows[c.Label]
				if c.Label == "other" && scenario == "unresponsive" {
					cancel()
					return
				}
				req := bridge.WindowControlRequest{Action: bridge.WindowControlUpdateProbe, Probe: probe, Dirty: new(c.Label == "other" && scenario == "dirty")}
				if scenario == "stale" {
					req.Probe = "old"
					cancel()
				}
				if s.page.replyToUpdateProbe(req) != (scenario != "stale") {
					t.Error("invalid acknowledgment")
				}
				if s.page.replyToUpdateProbe(req) {
					t.Error("duplicate reply accepted")
				}
				if scenario == "replacement" {
					s.page = &endpoint{ready: true, ctx: ctx}
				}
			}}
			if a.probeWebViews(ctx) != (scenario == "clean") {
				t.Fatal(scenario)
			}
		})
	}
}

func TestConcurrentWindowProbesQueueAndCanCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		e := &endpoint{ctx: ctx, ready: true}
		a := &App{Dispatcher: Dispatcher{ctx: ctx, post: func(fn func()) { fn() }}, windows: map[string]*Surface{}}
		a.windows["main"] = &Surface{Label: "main", app: a, page: e}
		sent := make(chan string, 2)
		a.router = probeRouter{emit: func(_ bridge.Caller, id string) { sent <- id }}
		poll := func(ctx context.Context) <-chan bool {
			result := make(chan bool, 1)
			go func() { result <- a.probeWebViews(ctx) }()
			synctest.Wait()
			return result
		}
		first := poll(ctx)
		second := poll(ctx)
		other, stop := context.WithCancel(ctx)
		third := poll(other)
		stop()
		if <-third || len(sent) != 1 {
			t.Fatal("a queued caller replaced the pending challenge")
		}
		for _, result := range []<-chan bool{first, second} {
			synctest.Wait()
			if len(sent) != 1 || !e.replyToUpdateProbe(bridge.WindowControlRequest{Probe: <-sent, Dirty: new(false)}) || !<-result {
				t.Fatal("lost or overwritten probe")
			}
		}
	})
}

func TestEditorLockReleasesPartialAndCompleteReservations(t *testing.T) {
	for _, dirty := range []bool{true, false} {
		e := &endpoint{ctx: t.Context(), ready: true}
		a := &App{Dispatcher: Dispatcher{ctx: t.Context(), post: func(fn func()) { fn() }}, windows: map[string]*Surface{}}
		a.windows["main"] = &Surface{Label: "main", app: a, page: e}
		var locked, unlocked string
		a.router = probeRouter{emit: func(_ bridge.Caller, id string) {
			locked = id
			e.replyToUpdateProbe(bridge.WindowControlRequest{Probe: id, Dirty: &dirty})
		}, unlock: func(id string) { unlocked = id }}
		release, ok := a.lockUpdateEditors(t.Context())
		if ok == dirty || locked == "" {
			t.Fatal("invalid reservation")
		}
		if ok {
			if unlocked != "" {
				t.Fatal("unlocked before commit")
			}
			release()
		}
		if unlocked != locked {
			t.Fatal("leaked editor lock")
		}
	}
}
