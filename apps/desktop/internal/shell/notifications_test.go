package shell

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

func TestNotificationActionsCloseAndBadge(t *testing.T) {
	m, a, _ := testApp(t)
	events := make(chan NotificationActionEvent, 1)
	a.OnNotificationAction(func(e NotificationActionEvent) { events <- e })
	notify := func(id string) {
		t.Helper()
		if err := worker(m, func() error {
			return Notify(t.Context(), NotificationOptions{
				ID: id, Title: "Permission", Actions: []NotificationAction{
					{ID: "open", Title: "Review"},
					{ID: "deny", Title: "Deny", Destructive: true},
				},
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	notify("first")
	notify("second")
	CloseNotification("")
	m.Settle()
	if len(m.Notifications) != 2 {
		t.Fatal(m.Notifications)
	}
	actions := m.Notifications[0].Actions
	if len(actions) != 2 || actions[0].ID != "open" || actions[0].Title != "Review" || actions[0].Destructive ||
		actions[1].ID != "deny" || actions[1].Title != "Deny" || !actions[1].Destructive {
		t.Fatal(actions)
	}
	CloseNotification("second")
	m.Settle()
	if len(m.Notifications) != 1 || m.Notifications[0].ID != "first" {
		t.Fatal(m.Notifications)
	}
	m.ChooseNotificationAction("first", "deny", "")
	m.WaitUntil(time.Second, func() bool { return len(events) > 0 })
	if got := <-events; got != (NotificationActionEvent{NotificationID: "first", ActionID: "deny"}) {
		t.Fatal(got)
	}
	for _, count := range []int{3, 0, 1, -2} {
		SetBadge(count)
		m.Settle()
		if m.Badge != max(count, 0) {
			t.Fatalf("SetBadge(%d) = %d", count, m.Badge)
		}
	}
}

func TestBadgeReplaysToDeferredAndRecreatedMainWindow(t *testing.T) {
	m, a, _ := testAppOn(t, core.OSWindows)
	// NSGo merges badges into one model value. Also record which scopes
	// actually received the command.
	counts := map[*core.Scope]int{}
	a.setBadge = func(cx *core.Scope, count int) {
		counts[cx] = count
		cx.SetBadge(count)
	}
	SetBadge(3)
	m.Settle()
	if counts[a.scope] != 3 || m.Badge != 3 {
		t.Fatal("missing initial application badge")
	}
	main, _ := testWindow(t, m, "main")
	if counts[main.window.Scope()] != 3 {
		t.Fatal("deferred window did not receive pending badge")
	}
	SetBadge(5)
	m.Settle()
	if counts[a.scope] != 5 || counts[main.window.Scope()] != 5 {
		t.Fatal("badge update missed application or window")
	}
	worker(m, func() bool { main.Destroy(); return true })
	fresh, _ := testWindow(t, m, "main")
	if counts[fresh.window.Scope()] != 5 {
		t.Fatal("recreated window did not receive pending badge")
	}
	SetBadge(0)
	m.Settle()
	if counts[a.scope] != 0 || counts[fresh.window.Scope()] != 0 || m.Badge != 0 {
		t.Fatal("clearing missed application or window")
	}
}

func TestShutdownRetractsOnlyRegisteredNotifications(t *testing.T) {
	m, a, _ := testApp(t)
	a.CloseNotificationsOnShutdown("fixed")
	for _, id := range []string{"fixed", "dynamic", "keep"} {
		if err := worker(m, func() error {
			return Notify(t.Context(), NotificationOptions{ID: id, Title: id, CloseOnShutdown: id == "dynamic"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	a.beginShutdown()
	m.Settle()
	if len(m.Notifications) != 1 || m.Notifications[0].ID != "keep" {
		t.Fatal(m.Notifications)
	}
}
