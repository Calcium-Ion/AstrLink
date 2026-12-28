package ui

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	desktopcore "github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func TestUninitializedAppHasNoNativeSideEffects(t *testing.T) {
	var a App
	a.start()
	a.ShowMain()
	a.badges.setRaw(1)
	a.badges.setRaw(0)
}

func TestApprovalBadgesAggregateAndClear(t *testing.T) {
	var counts []int
	b := newApprovalBadges(func(n int) { counts = append(counts, n) })
	b.setACP(0)
	b.setRaw(0)
	b.setPlugin(1)
	b.setRaw(2)
	b.setACP(3)
	b.setCredential(1)
	b.setPlugin(1)
	if b.total() != 7 {
		t.Fatal(b.total())
	}
	b.setACP(0)
	b.setPlugin(0)
	b.setRaw(0)
	b.setCredential(0)
	b.setCredential(0)
	if !slices.Equal(counts, []int{0, 1, 3, 6, 7, 4, 3, 1, 0}) {
		t.Fatal(counts)
	}
}

type recordedCalls []control.Request

func (calls *recordedCalls) Call(_ context.Context, req control.Request) (control.Response, error) {
	*calls = append(*calls, req)
	return control.Response{Status: http.StatusOK}, nil
}

func TestACPNotificationDenyAndDismissal(t *testing.T) {
	m, a, run := windowModel(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})
	var calls recordedCalls
	var previous map[string]string
	update := func(pending ...acpPermission) {
		run(func() { previous = a.updateACPNotices(t.Context(), previous, pending) })
		m.Settle()
		if m.Badge != len(pending) {
			t.Fatalf("badge %d for %d pending", m.Badge, len(pending))
		}
	}
	action := func(id, action string) {
		run(func() {
			a.notificationAction(&calls, shell.NotificationActionEvent{NotificationID: id, ActionID: action})
		})
		m.Settle()
	}
	p := acpPermission{turn: "t1", id: "ask1", title: "Run tests", reject: "no"}
	config := acpPermission{turn: "config-42", id: "42", title: "Change"}
	id := acpPermissionNotificationID(p)
	update(p, config)
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 2 })
	for _, n := range m.Notifications {
		if n.ID == acpPermissionNotificationID(config) && len(n.Actions) != 1 {
			t.Fatal(n)
		}
	}
	for _, other := range []string{ApprovalLabel, control.PluginApprovalLabel, acpPermissionPrefix + config.turn, "unknown"} {
		action(other, "deny")
	}
	action(id, "allow")
	if len(calls) != 0 || len(m.Opened) != 0 {
		t.Fatal("unrecognized action submitted a decision or opened a window")
	}
	action(id, "deny")
	action(id, "deny")
	if len(calls) != 1 || calls[0].Method != http.MethodPost || calls[0].Path != control.ACPRelayPath ||
		!maps.Equal(calls[0].Body.(map[string]string), map[string]string{"action": "permission", "turn": "t1", "permission": "ask1", "option": "no"}) {
		t.Fatal(calls)
	}
	if len(m.Notifications) != 1 || m.Notifications[0].ID != acpPermissionPrefix+config.turn {
		t.Fatal(m.Notifications)
	}
	update(p)
	if len(m.Notifications) != 0 {
		t.Fatal("resolved change not dismissed or denial re-announced")
	}
	p.id = "ask2"
	update(p)
	id = acpPermissionNotificationID(p)
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 && m.Notifications[0].ID == id })
	p.id, p.title, p.reject = "ask3", "Next", "reject3"
	update(p)
	next := acpPermissionNotificationID(p)
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 && m.Notifications[0].ID == next })
	action(id, "deny")
	if len(calls) != 1 || len(m.Notifications) != 1 || m.Notifications[0].ID != next || len(m.Notifications[0].Actions) != 2 {
		t.Fatal("delayed denial affected the next permission on the same turn")
	}
	action(next, "deny")
	if len(calls) != 2 || calls[1].Body.(map[string]string)["permission"] != "ask3" {
		t.Fatal("new permission was not independently actionable")
	}
	p.id = "ask4"
	update(p)
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 })
	update()
	action(acpPermissionNotificationID(p), "deny")
	if len(calls) != 2 || len(m.Notifications) != 0 {
		t.Fatal("stale permission remained actionable")
	}
}

func TestApprovalNotificationReviewRoutes(t *testing.T) {
	for _, tt := range []struct{ id, page string }{
		{ApprovalLabel, ""}, {control.PluginApprovalLabel, ""},
		{acpPermissionPrefix + "turn/ask", acpActivityPage}, {acpPermissionPrefix + "config-42", "acpChanges"},
	} {
		t.Run(tt.id, func(t *testing.T) {
			f := newPluginFixture(t, false)
			m, a, run := f.m, f.a, f.run
			var calls recordedCalls
			shell.Current().OnNotificationAction(func(e shell.NotificationActionEvent) { a.notificationAction(&calls, e) })
			id := tt.id
			if id == control.PluginApprovalLabel {
				id = pluginNotificationID(f.hold(t, "notes"))
			} else {
				run(func() {
					if err := shell.Notify(t.Context(), shell.NotificationOptions{ID: id, Title: "Review", Actions: []shell.NotificationAction{reviewAction(prefs.LocaleEn)}}); err != nil {
						t.Error(err)
					}
				})
			}
			m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 })
			m.ChooseNotificationAction(id, "open", "")
			m.WaitUntil(time.Second, func() bool { return len(m.Opened) == 1 })
			if tt.page != "" {
				readyAndFocused(t, m, "index:0")
				if page := (Tray{a}).TakeTrayNavigation(); page == nil || *page != tt.page || a.h.MainWindow() == nil {
					t.Fatalf("expected main window on %s", tt.page)
				}
			} else {
				w := m.Surface("index:0")
				m.WaitUntil(time.Second, func() bool { return ordered(w) })
				if f.router.attached.Load() != 0 || len(w.QueryMounted("id:desktop-page")) != 0 {
					t.Fatal("native review attached a WebView")
				}
				run(func() {
					if w := windowByLabel(tt.id); w == nil || !w.IsFocused() {
						t.Errorf("expected focused %s window", tt.id)
					}
				})
			}
			if len(calls) != 0 || len(f.router.finished) != 0 || len(f.caller.apply) != 0 {
				t.Fatal("review submitted a decision")
			}
		})
	}
}

func TestRawAndPluginNotificationsClearIndependently(t *testing.T) {
	f := newPluginFixture(t, true)
	m, a, run := f.m, f.a, f.run
	id := f.hold(t, "notes")
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 && m.Badge == 1 })
	n := m.Notifications[0]
	if n.ID != pluginNotificationID(id) || n.Title != prefs.T(a.locale(), "host.pluginApproval.notificationTitle") ||
		n.Body != prefs.T(a.locale(), "host.pluginApproval.notificationBody") || len(n.Actions) != 1 || n.Actions[0].ID != "open" {
		t.Fatal(n)
	}
	var watcher coreWatcher
	update := func(view desktopcore.View) {
		step := watcher.observe(view)
		run(func() { a.updateRawApprovals(t.Context(), watcher.pendingRaws, watcher.generation, step) })
		m.Settle()
	}
	view := readyView()
	view.PendingRawAccess = 2
	update(view)
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 2 })
	if m.Badge != 3 || len(m.Notifications) != 2 {
		t.Fatal(m.Badge, m.Notifications)
	}
	view.Phase = desktopcore.PhaseStopping
	update(view)
	if m.Badge != 1 || len(m.Notifications) != 1 || m.Notifications[0].ID != pluginNotificationID(id) {
		t.Fatal(m.Badge, m.Notifications)
	}
	m.Surface("id:plugin.root").Press("id:plugin.deny")
	f.checkFinished(t, id, "notes", false, false)
	m.Settle()
	if m.Badge != 0 || len(m.Notifications) != 0 {
		t.Fatal(m.Badge, m.Notifications)
	}
}

type approvalCaller func(control.Request) (control.Response, error)

func (f approvalCaller) Call(_ context.Context, req control.Request) (control.Response, error) {
	return f(req)
}

func TestACPDenyTransientFailureKeepsTarget(t *testing.T) {
	m, a, run := windowModel(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})
	p := acpPermission{turn: "turn", id: "permission", reject: "no"}
	id := acpPermissionNotificationID(p)
	run(func() { a.updateACPNotices(t.Context(), nil, []acpPermission{p}) })
	m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 })
	var calls recordedCalls
	fail := approvalCaller(func(req control.Request) (control.Response, error) {
		// A simultaneous click must not steal the in-flight target.
		a.acpNotices.deny(t.Context(), &calls, id)
		return control.Response{}, errors.New("temporary failure")
	})
	failed := make(chan struct{})
	shell.Current().OnNotificationAction(func(e shell.NotificationActionEvent) {
		a.notificationAction(fail, e)
		close(failed)
	})
	m.ChooseNotificationAction(id, "deny", "")
	m.WaitUntil(time.Second, func() bool {
		select {
		case <-failed:
			return len(m.Notifications) == 1
		default:
			return false
		}
	})
	if len(calls) != 0 || m.Notifications[0].ID != id {
		t.Fatal("failed denial dismissed notice or accepted a duplicate")
	}
	run(func() { a.acpNotices.deny(t.Context(), &calls, id) })
	m.Settle()
	if len(calls) != 1 || calls[0].Body.(map[string]string)["option"] != p.reject || len(m.Notifications) != 0 {
		t.Fatal("denial retry lost its target")
	}
}

func TestACPDenyConflictReconcilesAgainstLiveSnapshot(t *testing.T) {
	for _, stillLive := range []bool{false, true} {
		name := "expired"
		if stillLive {
			name = "busy_retryable"
		}
		t.Run(name, func(t *testing.T) {
			m, a, run := windowModel(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})
			p := acpPermission{turn: "turn", id: "perm-1", reject: "no"}
			id := acpPermissionNotificationID(p)
			run(func() { a.updateACPNotices(t.Context(), nil, []acpPermission{p}) })
			m.WaitUntil(time.Second, func() bool { return len(m.Notifications) == 1 })
			conflict := approvalCaller(func(req control.Request) (control.Response, error) {
				if req.Method == http.MethodGet {
					if stillLive {
						return control.Response{Status: http.StatusOK, Body: []byte(`{"turns":[{"id":"turn","agentName":"Codex","client":"Pi","state":"permission","permission":{"id":"perm-1","title":"Run","options":[{"optionId":"no","kind":"reject_once"}]}}]}`)}, nil
					}
					return control.Response{Status: http.StatusOK, Body: []byte(`{"turns":[]}`)}, nil
				}
				return control.Response{Status: http.StatusConflict, Body: []byte(`{"error":{"code":"acp_action_failed","message":"conflict"}}`)}, nil
			})
			done := make(chan struct{})
			shell.Current().OnNotificationAction(func(e shell.NotificationActionEvent) {
				a.notificationAction(conflict, e)
				close(done)
			})
			m.ChooseNotificationAction(id, "deny", "")
			m.WaitUntil(time.Second, func() bool {
				select {
				case <-done:
					return !stillLive || len(m.Notifications) == 1
				default:
					return false
				}
			})
			m.Settle()
			if stillLive {
				if len(m.Notifications) != 1 || m.Notifications[0].ID != id {
					t.Fatalf("retryable 409 did not re-present live notification: %+v", m.Notifications)
				}
				var retries recordedCalls
				run(func() { a.acpNotices.deny(t.Context(), &retries, id) })
				if len(retries) != 1 {
					t.Fatal("retryable 409 lost denial target")
				}
			} else {
				if len(m.Notifications) != 0 {
					t.Fatalf("expired 409 resurrected notification: %+v", m.Notifications)
				}
				var retries recordedCalls
				run(func() { a.acpNotices.deny(t.Context(), &retries, id) })
				if len(retries) != 0 {
					t.Fatal("expired 409 left denial target active")
				}
			}
		})
	}
}

func TestApprovalResolutionDoesNotWaitForNativeDelivery(t *testing.T) {
	for _, source := range []string{"acp", "raw", "plugin", "credential"} {
		t.Run(source, func(t *testing.T) {
			f := newPluginFixture(t, true)
			m, a, run := f.m, f.a, f.run
			started := make(chan context.Context, 1)
			release := make(chan struct{})
			delivered := make(chan error, 1)
			a.notifyApproval = func(ctx context.Context, o shell.NotificationOptions) error {
				started <- ctx
				select {
				case <-release:
				case <-t.Context().Done():
					return t.Context().Err()
				}
				// Model a native submission that completes despite cancellation.
				err := shell.Notify(t.Context(), o)
				delivered <- err
				return err
			}
			review, dismiss := context.WithCancel(t.Context())
			defer dismiss()
			var previous map[string]string
			var watcher coreWatcher
			view := readyView()
			update := func(pending bool) {
				switch source {
				case "credential":
					if pending {
						shell.Enqueue(func() {
							a.presentCredentialApproval(review, credentialRequest("late"), credentialbroker.Review{Dismiss: dismiss}, false)
						})
					} else {
						dismiss()
					}
				case "acp":
					var requests []acpPermission
					if pending {
						requests = []acpPermission{{turn: "turn", id: "a", reject: "deny"}}
					}
					previous = a.updateACPNotices(t.Context(), previous, requests)
				case "raw":
					view.PendingRawAccess = 0
					if pending {
						view.PendingRawAccess = 1
					}
					step := watcher.observe(view)
					a.updateRawApprovals(t.Context(), watcher.pendingRaws, watcher.generation, step)
				}
			}
			var pluginID string
			if source == "plugin" {
				pluginID = f.hold(t, "notes")
			} else {
				run(func() { update(true) })
			}
			m.WaitUntil(time.Second, func() bool { return len(started) == 1 && m.Badge == 1 })
			ctx := <-started
			if source == "plugin" {
				m.Surface("id:plugin.root").Press("id:plugin.deny")
				f.checkFinished(t, pluginID, "notes", false, false)
			} else {
				run(func() { update(false) })
				m.WaitUntil(time.Second, func() bool { return m.Badge == 0 })
			}
			m.Settle()
			if ctx.Err() == nil || m.Badge != 0 || a.badges.total() != 0 {
				t.Fatal("pending prompt blocked resolution or was not canceled")
			}
			close(release)
			m.WaitUntil(time.Second, func() bool { return len(delivered) == 1 && len(m.Notifications) == 0 })
			if err := <-delivered; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPluginReviewPreservesChoicesAndOldDecisionLeavesReplacement(t *testing.T) {
	f := newPluginFixture(t, true)
	m, a, run := f.m, f.a, f.run
	first := f.hold(t, "first")
	m.WaitUntil(time.Second, func() bool {
		return len(m.Notifications) == 1 && m.Notifications[0].ID == pluginNotificationID(first)
	})
	w := m.Surface("id:plugin.root")
	w.Press("id:plugin.cap.0")
	run(func() { a.notificationPressed(pluginNotificationID(first)) })
	m.Settle()
	if !ordered(w) || w.Find("id:plugin.cap.0").Props.Checked {
		t.Fatal("review reset choices or failed to focus")
	}
	run(func() { windowByLabel(control.PluginApprovalLabel).Hide() })
	second := f.hold(t, "second")
	m.WaitUntil(time.Second, func() bool {
		return len(m.Notifications) == 1 && m.Notifications[0].ID == pluginNotificationID(second)
	})
	if !w.Find("id:plugin.cap.0").Props.Checked || len(m.Opened) != 1 {
		t.Fatal("replacement did not reset the existing window")
	}
	run(func() { a.PluginApprovalWindow().Decided(control.PluginApprovalFinished{ID: first}) })
	m.Settle()
	if m.Badge != 1 || len(m.Surfaces()) != 1 || len(m.Notifications) != 1 || m.Notifications[0].ID != pluginNotificationID(second) {
		t.Fatal("earlier decision cleared replacement")
	}
	if len(f.router.finished) != 1 || (<-f.router.finished).ID != first {
		t.Fatal("missing earlier completion")
	}
	f.review(t)
	w.Press("id:plugin.deny")
	f.checkFinished(t, second, "second", false, false)
	m.WaitUntil(time.Second, func() bool { return len(m.Surfaces()) == 0 && m.Badge == 0 && len(m.Notifications) == 0 })
}

func TestPluginStaleReviewOpensNothing(t *testing.T) {
	f := newPluginFixture(t, false)
	m, a, run := f.m, f.a, f.run
	a.badges.setPlugin(1)
	id := pluginNotificationID("old")
	run(func() {
		if err := shell.Notify(t.Context(), shell.NotificationOptions{ID: id, Title: "old"}); err != nil {
			t.Error(err)
		}
		a.notificationPressed(id)
		a.notificationPressed(control.PluginApprovalLabel)
	})
	m.Settle()
	if len(m.Opened) != 0 || len(m.Notifications) != 0 || m.Badge != 0 {
		t.Fatal("stale review reopened a confirmation")
	}
}

func TestCoreReadyDismissesPreviousRunApprovals(t *testing.T) {
	m, a, run := windowModel(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop})
	run(func() {
		for _, id := range []string{ApprovalLabel, control.PluginApprovalLabel} {
			if err := shell.Notify(t.Context(), shell.NotificationOptions{ID: id, Title: "old"}); err != nil {
				t.Error(err)
			}
		}
		var watcher coreWatcher
		a.updateRawApprovals(t.Context(), 0, watcher.generation, watcher.observe(readyView()))
	})
	m.Settle()
	if len(m.Notifications) != 0 {
		t.Fatal("stale approval notices survived startup")
	}
}
