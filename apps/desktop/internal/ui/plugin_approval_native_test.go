package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

type pluginTestRouter struct {
	*trayRouter
	finished chan control.PluginApprovalFinished
	failNext atomic.Bool
}

func (r *pluginTestRouter) Broadcast(name string, data any) error {
	if name == "plugin-approval-finished" {
		r.finished <- data.(control.PluginApprovalFinished)
		if r.failNext.Swap(false) {
			return errors.New("delivery failed")
		}
	}
	return r.Router.Broadcast(name, data)
}

type pluginTestCore struct {
	apply      chan control.Request
	release    chan error
	read       chan context.Context
	blockReads bool
}

func (c *pluginTestCore) Call(ctx context.Context, req control.Request) (control.Response, error) {
	if _, ok := bridge.CallerFromContext(ctx); ok {
		return control.Response{}, errors.New("unexpected renderer")
	}
	key := strings.TrimPrefix(req.Path, "/control/v1/plugins/")
	if req.Method == http.MethodGet {
		c.read <- ctx
		if c.blockReads {
			<-ctx.Done()
			return control.Response{}, ctx.Err()
		}
		return control.Response{Status: 200, Body: []byte(`{"key":"` + key + `","notice":"plugin notice"}`)}, nil
	}
	if req.PluginApproved {
		c.apply <- req
		select {
		case err := <-c.release:
			return control.Response{Status: 200, Body: []byte("{}")}, err
		case <-ctx.Done():
			return control.Response{}, ctx.Err()
		}
	}
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"code": "approval_required"}, "approval": map[string]any{
		"plugin": key, "name": key, "enable": true, "added_capabilities": []string{"network", "ui.code"}, "added_origins": []string{strings.Repeat("example.org/", 120)},
	}})
	return control.Response{Status: 409, Body: body}, nil
}

type pluginTestWindow struct {
	pluginApproval
	inactive  bool
	completed chan string
}

func (w pluginTestWindow) Decided(event control.PluginApprovalFinished) {
	w.pluginApproval.Decided(event)
	w.completed <- event.ID
}

func (w pluginTestWindow) Open(focus bool) error { return w.present(focus, w.inactive) }

type pluginFixture struct {
	m      *nsgotest.App
	a      *App
	run    func(func())
	router *pluginTestRouter
	caller *pluginTestCore
	p      control.Plugins
}

func newPluginFixture(t *testing.T, inactive bool) *pluginFixture {
	t.Helper()
	r := &pluginTestRouter{trayRouter: &trayRouter{Router: bridge.NewRouter()}, finished: make(chan control.PluginApprovalFinished, 4)}
	m, a, run := windowModelWithRouter(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}, r)
	c := &pluginTestCore{apply: make(chan control.Request, 4), release: make(chan error, 4), read: make(chan context.Context, 8)}
	p := control.Plugins{API: &control.API{Caller: c}, Approvals: &control.PluginApprovals{}, Window: pluginTestWindow{pluginApproval{a}, inactive, make(chan string, 4)}, Owner: func(context.Context) string { return host.MainLabel }}
	a.SetPluginReview(control.NewPluginReview(p, a.PluginReviewLive))
	return &pluginFixture{m, a, run, r, c, p}
}
func (f *pluginFixture) hold(t *testing.T, key string) string {
	t.Helper()
	f.run(func() {
		_, err := f.p.PluginAction(t.Context(), "update", key, "", []byte(`{"enabled":true,"granted_capabilities":["storage","network","ui.code"]}`))
		if err == nil || err.Error() != control.PluginApprovalPendingError(f.p.Approvals.Current().ID) {
			t.Errorf("hold: %v", err)
		}
	})
	f.m.Settle()
	return f.p.Approvals.Current().ID
}

func (f *pluginFixture) review(t *testing.T) {
	t.Helper()
	f.run(func() {
		if ok, err := f.p.OpenPluginApproval(t.Context()); !ok || err != nil {
			t.Errorf("review: %v", err)
		}
	})
	f.m.Settle()
}

func (f *pluginFixture) checkFinished(t *testing.T, id, key string, approved, failed bool) {
	t.Helper()
	completed := f.p.Window.(pluginTestWindow).completed
	f.m.WaitUntil(time.Second, func() bool { return len(completed) > 0 })
	if <-completed != id || len(f.router.finished) != 1 {
		t.Fatal("missing or duplicate completion")
	}
	f.m.Settle()
	event := <-f.router.finished
	if event.ID != id || event.Key != key || event.Approved != approved || (event.Error != nil) != failed {
		t.Fatalf("unexpected completion %+v", event)
	}
}

func TestPluginApprovalNativeWindow(t *testing.T) {
	f := newPluginFixture(t, true)
	m := f.m
	first := f.hold(t, "first")
	m.WaitUntil(time.Second, func() bool {
		return len(m.Notifications) == 1 && m.Notifications[0].ID == pluginNotificationID(first) && m.Badge == 1
	})
	w := m.Surface("id:plugin.root")
	cfg := w.Config()
	if cfg.Kind != nsgotest.SurfaceWindow || cfg.TitleBar != desktop.TitleBarDefault || cfg.Main || cfg.NoActivate || cfg.HideOnBlur ||
		cfg.Width != 460 || cfg.Height != 600 || cfg.Constraints != (desktop.WindowConstraints{MinWidth: 380, MinHeight: 420}) ||
		len(w.QueryMounted("id:desktop-page")) > 0 || len(w.QueryMounted("id:plugin.root")) != 1 || f.router.attached.Load() != 0 {
		t.Fatalf("unexpected native window %+v", cfg)
	}
	front := func() bool {
		return slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowOrderFront })
	}
	if front() || !slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool {
		return r.Action == nsgotest.WindowSetLevel && r.Level == desktop.WindowLevelFloating
	}) {
		t.Fatal("automatic arrival took focus or failed to float")
	}
	m.WaitUntil(time.Second, func() bool { return w.Exists("id:plugin.words") })
	w.Press("id:plugin.cap.0")
	f.review(t)
	if !front() || w.Find("id:plugin.cap.0").Props.Checked {
		t.Fatal("review lost focus or choices")
	}
	for _, sub := range f.a.approvalSubscribers() {
		sub.preferences(prefs.Preferences{Locale: prefs.LocaleJa, Theme: prefs.ThemeDark})
	}
	m.Settle()
	if w.Find("id:plugin.cap.0").Props.Checked || w.Find("id:plugin.confirm").Props.Label != prefs.T(prefs.LocaleJa, "plugins.approval.confirmEnable") {
		t.Fatal("preference change lost state")
	}
	w.Scroll("id:plugin.scroll", 120)
	if w.Find("id:plugin.scroll").Offset.Y <= 0 {
		t.Fatal("expected scrolling")
	}
	second := f.hold(t, "second")
	if !w.Find("id:plugin.cap.0").Props.Checked || w.Find("id:plugin.scroll").Offset.Y != 0 || len(m.Opened) != 1 || len(m.Notifications) != 0 {
		t.Fatal("focused replacement did not reset in place or sent a notice")
	}
	old := f.a.pluginPresentation.session.gen
	if f.a.PluginReviewLive(old, first) {
		t.Fatal("old id remained live")
	}
	w.Key("Escape")
	m.WaitUntil(time.Second, func() bool { return len(m.Surfaces()) == 0 })
	// OnClosed runs on the ordered callback worker. Check its result there
	// without ever blocking the graph on the presentation mutex.
	cleared := make(chan bool, 1)
	shell.Enqueue(func() {
		f.a.pluginPresentation.Lock()
		cleared <- f.a.pluginPresentation.session == nil
		f.a.pluginPresentation.Unlock()
	})
	m.WaitUntil(time.Second, func() bool { return len(cleared) != 0 })
	if !<-cleared {
		t.Fatal("closed plugin session was retained")
	}
	if f.a.PluginReviewLive(old, second) || len(f.a.approvalSubscribers()) != 0 || f.p.Approvals.Current() == nil || m.Badge != 1 || m.Quits != 0 || len(f.router.finished) != 0 {
		t.Fatal("Escape decided or leaked review")
	}
	f.review(t)
	if f.a.PluginReviewLive(old, second) {
		t.Fatal("stale generation accepted")
	}
	m.Surface("id:plugin.root").Press("id:plugin.deny")
	f.checkFinished(t, second, "second", false, false)
	m.WaitUntil(time.Second, func() bool { return len(m.Surfaces()) == 0 && m.Badge == 0 })
	if len(f.caller.apply) != 0 || f.router.attached.Load() != 0 {
		t.Fatal("deny applied or attached")
	}
}

func TestPluginApprovalCloseReleasesStateBeforeGraphCleanup(t *testing.T) {
	for _, action := range []string{"escape", "decided"} {
		t.Run(action, func(t *testing.T) {
			m, a, run := windowModel(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})
			state := &a.pluginPresentation
			s := &pluginSession{displayedID: "pending"}
			cleaned := false
			run(func() {
				s.window = shell.NewNativeWindow(control.PluginApprovalLabel,
					shell.NativeWindowOptions{Width: 460, Height: 600},
					func(cx *core.Scope, _ func(func())) core.Node {
						cx.Cleanup(func() {
							cleaned = true
							// Fail immediately instead of deadlocking the graph.
							if !state.TryLock() {
								t.Error("presentation lock held during graph cleanup")
								return
							}
							state.Unlock()
						})
						return core.View{}
					})
			})
			state.session, state.presentedID = s, s.displayedID
			p := pluginApproval{a}
			if action == "escape" {
				p.queueClose(s, run)
			} else {
				run(func() { p.Decided(control.PluginApprovalFinished{ID: s.displayedID}) })
			}
			m.WaitUntil(time.Second, func() bool { return cleaned })
		})
	}
}

func TestPluginApprovalNotificationOnly(t *testing.T) {
	f := newPluginFixture(t, false)
	first := f.hold(t, "first")
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == pluginNotificationID(first)
	})
	second := f.hold(t, "second")
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == pluginNotificationID(second)
	})
	if len(f.m.Opened) != 0 || len(f.caller.read) != 0 {
		t.Fatal("Wayland arrival opened a window or read details")
	}
	f.run(func() { f.a.notificationPressed(pluginNotificationID(second)) })
	w := f.m.Surface("id:plugin.root")
	if !slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowOrderFront }) {
		t.Fatal("review did not focus")
	}
	if !w.Close() || f.p.Approvals.Current() == nil {
		t.Fatal("system close decided")
	}
}

func TestPluginApprovalReplacementDuringApply(t *testing.T) {
	f := newPluginFixture(t, true)
	first := f.hold(t, "one")
	w := f.m.Surface("id:plugin.root")
	w.Press("id:plugin.cap.0")
	w.Press("id:plugin.confirm")
	f.m.WaitUntil(time.Second, func() bool { return len(f.caller.apply) > 0 })
	req := <-f.caller.apply
	body := string(req.Body.(json.RawMessage))
	if strings.Contains(body, "network") || !strings.Contains(body, "storage") {
		t.Fatal("wrong grants")
	}
	second := f.hold(t, "two")
	if w.Find("id:plugin.confirm").Props.Disabled || w.Find("id:plugin.deny").Props.Disabled || !w.Find("id:plugin.cap.0").Props.Checked {
		t.Fatal("replacement remained busy")
	}
	f.caller.release <- errors.New("failed to apply")
	f.checkFinished(t, first, "one", true, true)
	// Ensure the older completion cannot affect the newer session.
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Notifications) == 0 || f.m.Notifications[0].ID == pluginNotificationID(second)
	})
	if len(f.m.Surfaces()) != 1 || f.m.Badge != 1 || w.Exists("id:plugin.error") || f.p.Approvals.Current().ID != second {
		t.Fatal("old completion cleared replacement")
	}
	w.Press("id:plugin.confirm")
	f.m.WaitUntil(time.Second, func() bool { return len(f.caller.apply) > 0 })
	w.Key("Escape")
	f.m.WaitUntil(time.Second, func() bool { return len(f.m.Surfaces()) == 0 })
	f.caller.release <- nil
	f.checkFinished(t, second, "two", true, false)
	f.m.WaitUntil(time.Second, func() bool { return f.m.Badge == 0 && len(f.m.Notifications) == 0 })
	if len(f.caller.apply) != 1 || len(f.router.finished) != 0 || f.m.Quits != 0 {
		t.Fatal("duplicate decision or quit")
	}
}

func TestPluginApprovalConcurrentReviewAndDetailCancellation(t *testing.T) {
	f := newPluginFixture(t, false)
	f.caller.blockReads = true
	f.hold(t, "first")
	p := pluginApproval{f.a}
	done := make(chan error, 2)
	go func() { done <- p.present(false, true) }()
	go func() { done <- p.present(true, true) }()
	f.m.WaitUntil(time.Second, func() bool { return len(done) == 2 && len(f.caller.read) > 0 })
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	first := <-f.caller.read
	w := f.m.Surface("id:plugin.root")
	if len(f.m.Opened) != 1 || !slices.ContainsFunc(w.Window(), func(r nsgotest.WindowRequest) bool { return r.Action == nsgotest.WindowOrderFront }) {
		t.Fatal("concurrent review lost focus or duplicated the surface")
	}
	f.hold(t, "replacement")
	f.m.WaitUntil(time.Second, func() bool { return len(f.caller.read) > 0 })
	second := <-f.caller.read
	if first.Err() == nil || second.Err() != nil {
		t.Fatal("wrong read canceled after replacement")
	}
	w.Key("Escape")
	f.m.WaitUntil(time.Second, func() bool { return second.Err() != nil && len(f.m.Surfaces()) == 0 })
}

func TestPluginApprovalQueuedEscapeDoesNotCloseReplacement(t *testing.T) {
	f := newPluginFixture(t, true)
	first := f.hold(t, "notes")
	w := f.m.Surface("id:plugin.root")
	session := f.a.pluginPresentation.session
	var queued func()
	f.m.Post(func() {
		pluginApproval{f.a}.queueClose(session, func(fn func()) { queued = fn })
	})
	f.m.Settle()
	if queued == nil || session.displayedID != first {
		t.Fatal("Escape not queued")
	}
	f.run(func() { session.window.Hide() })
	second := f.hold(t, "notes")
	f.m.WaitUntil(time.Second, func() bool {
		return len(f.m.Notifications) == 1 && f.m.Notifications[0].ID == pluginNotificationID(second)
	})
	f.run(queued)
	f.m.Settle()
	if len(f.m.Surfaces()) != 1 || f.m.Badge != 1 || len(f.m.Notifications) != 1 || f.m.Notifications[0].ID != pluginNotificationID(second) || !f.a.PluginReviewLive(session.gen, second) {
		t.Fatal("queued Escape dismissed the replacement")
	}
	w.Press("id:plugin.deny")
	f.checkFinished(t, second, "notes", false, false)
}

func TestPluginApprovalReplayOnlyRedeliversOutcome(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		ready, failBroadcast bool
	}{
		{"ready after delivery error", true, true},
		{"reopen after delivery error", false, true},
		{"ready after broadcast without listeners", true, false},
		{"reopen after broadcast without listeners", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPluginFixture(t, true)
			id := f.hold(t, "notes")
			// No main page is registered, even when Broadcast succeeds.
			f.router.failNext.Store(tc.failBroadcast)
			f.caller.release <- errors.New("private settings")
			f.m.Surface("id:plugin.root").Press("id:plugin.confirm")
			completed := f.p.Window.(pluginTestWindow).completed
			f.m.WaitUntil(time.Second, func() bool { return len(completed) > 0 && !f.p.Approvals.InFlight() })
			if <-completed != id || len(f.router.finished) != 1 {
				t.Fatal("missing initial broadcast")
			}
			first := <-f.router.finished
			if first.ID != id || first.Error == nil || !first.Approved {
				t.Fatal("missing failed approval")
			}
			f.run(func() {
				if tc.ready {
					f.a.replayPluginApprovalFinished()
				} else if opened, err := f.p.OpenPluginApproval(t.Context()); opened || err != nil {
					t.Errorf("unexpected reopen: %v, %v", opened, err)
				}
			})
			if len(f.router.finished) != 1 || !reflect.DeepEqual(first, <-f.router.finished) || len(f.caller.apply) != 1 || len(completed) != 0 {
				t.Fatal("replay lost the result, duplicated delivery, or repeated the mutation")
			}
		})
	}
}
