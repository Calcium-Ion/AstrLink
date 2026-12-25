package shell

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
)

type NotificationAction struct {
	ID, Title   string
	Destructive bool
}

type NotificationActionEvent struct {
	NotificationID, ActionID string
}

type NotificationOptions struct {
	Actions         []NotificationAction
	ID, Title, Body string
	Silent          bool
	CloseOnShutdown bool
	Image           []byte
}

var notificationID atomic.Uint64

func Notify(ctx context.Context, o NotificationOptions) error {
	if o.ID == "" {
		o.ID = "notice-" + strconv.FormatUint(notificationID.Add(1), 10)
	}
	n := core.Notification{ID: o.ID, Title: o.Title, Body: o.Body, Silent: o.Silent, Icon: core.ImageSource{Data: o.Image}}
	for _, action := range o.Actions {
		n.Actions = append(n.Actions, core.NotificationAction{
			ID: action.ID, Title: action.Title, Destructive: action.Destructive,
		})
	}
	a := Current()
	if a == nil {
		return errors.New("desktop unavailable")
	}
	shown, err := await(ctx, func(cx *core.Scope, done func(bool, error)) {
		cx.RequestNotificationPermission(func(p core.NotificationPermission) {
			if p != core.NotificationsGranted || ctx.Err() != nil || a.ctx.Err() != nil {
				done(false, ctx.Err())
				return
			}
			if o.CloseOnShutdown {
				a.shutdownNotices[n.ID] = true
			}
			if err := cx.ShowNotification(n, func(shown bool) {
				// await may have returned on cancellation before native delivery.
				// A replacement with the same ID still owns its notification.
				if shown && o.CloseOnShutdown && !a.shutdownNotices[n.ID] {
					cx.CloseNotification(n.ID)
				}
				done(shown, nil)
			}); err != nil {
				done(false, err)
			}
		})
	})
	if err == nil && !shown {
		return errors.New("the system declined the notification")
	}
	return err
}

// CloseNotificationsOnShutdown registers known IDs on the graph during setup.
// Dynamic notices register themselves with CloseOnShutdown when submitted.
func (a *App) CloseNotificationsOnShutdown(ids ...string) {
	for _, id := range ids {
		a.shutdownNotices[id] = true
	}
}

func CloseNotification(id string) {
	if a := Current(); a != nil && id != "" {
		a.Post(func() {
			delete(a.shutdownNotices, id)
			a.scope.CloseNotification(id)
		})
	}
}

func SetBadge(count int) {
	if a := Current(); a != nil {
		a.Post(func() {
			a.badgeCount = max(0, count)
			a.setBadge(a.scope, a.badgeCount)
			// Windows uses the visible window's taskbar button. The app's
			// hidden root HWND has no button of its own.
			if main := a.windows["main"]; main != nil && main.window != nil && !main.IsDestroyed() {
				a.setBadge(main.window.Scope(), a.badgeCount)
			}
		})
	}
}
