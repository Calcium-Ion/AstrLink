package shell

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/nsgo-dev/nsgo/core"
)

type NotificationOptions struct {
	ID, Title, Body string
	Silent          bool
	Image           []byte
}

var notificationID atomic.Uint64

func Notify(ctx context.Context, o NotificationOptions) error {
	if o.ID == "" {
		o.ID = "notice-" + strconv.FormatUint(notificationID.Add(1), 10)
	}
	n := core.Notification{ID: o.ID, Title: o.Title, Body: o.Body, Silent: o.Silent, Icon: core.ImageSource{Data: o.Image}}
	shown, err := await(ctx, func(cx *core.Scope, done func(bool, error)) {
		cx.RequestNotificationPermission(func(p core.NotificationPermission) {
			if p != core.NotificationsGranted || ctx.Err() != nil {
				done(false, ctx.Err())
				return
			}
			if err := cx.ShowNotification(n, func(shown bool) { done(shown, nil) }); err != nil {
				done(false, err)
			}
		})
	})
	if err == nil && !shown {
		return errors.New("the system declined the notification")
	}
	return err
}
