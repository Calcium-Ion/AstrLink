package ui

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

const (
	acpPermissionPrefix = "astrlink-acp-permission-"
	acpPermissionPoll   = 3 * time.Second
	// acpActivityPage opens ACP Link on its activity.
	acpActivityPage = "acpActivity"
)

// acpPermission is a request a delegated agent waits on. Only AstrLink can
// answer it: an editor's own sessions carry no options, as the editor
// answers them.
type acpPermission struct {
	turn, id, agent, client, title string
}

func (p acpPermission) key() string { return p.turn + "/" + p.id }

func acpPermissions(snapshot []byte) ([]acpPermission, error) {
	var relay struct {
		Changes []struct{ ChangeID, Status, Client, Target, Resource, Operation string }
		Turns   []struct {
			ID, AgentName, Client, State string
			Permission                   *struct {
				ID, Title string
				Options   []json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(snapshot, &relay); err != nil {
		return nil, err
	}
	var pending []acpPermission
	for _, turn := range relay.Turns {
		if p := turn.Permission; turn.State == "permission" && p != nil && len(p.Options) > 0 {
			pending = append(pending, acpPermission{turn.ID, p.ID, turn.AgentName, turn.Client, p.Title})
		}
	}
	for _, c := range relay.Changes {
		if c.Status == "pending_approval" {
			pending = append(pending, acpPermission{turn: "config-" + c.ChangeID, id: c.ChangeID, agent: "ACP Link", client: c.Client, title: c.Resource + " " + c.Operation + " " + c.Target})
		}
	}
	return pending, nil
}

// watchACPPermissions keeps every window's count of the permission requests
// waiting in ACP Link and announces each new one, unless the main window
// has the focus.
func (a *App) watchACPPermissions(ctx context.Context) {
	manager := a.h.CoreManager()
	if manager == nil {
		return
	}
	announced := map[string]bool{}
	count := -1
	for ctx.Err() == nil {
		pending, ok := []acpPermission(nil), true
		if view, _ := manager.View(); view.Phase == core.PhaseReady {
			res, err := control.Send(ctx, manager, control.Request{Method: http.MethodGet, Path: "/control/v1/acp-relay"})
			if err == nil {
				pending, err = acpPermissions(res.Body)
			}
			ok = err == nil
		}
		if ok {
			if len(pending) != count {
				count = len(pending)
				if err := host.ACPPermissions.Broadcast(count); err != nil {
					log.Printf("astrlink: unable to publish the ACP permission count: %v", err)
				}
			}
			next := make(map[string]bool, len(pending))
			for _, p := range pending {
				next[p.key()] = true
				if !announced[p.key()] {
					a.announceACPPermission(ctx, p)
				}
			}
			announced = next
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(acpPermissionPoll):
		}
	}
}

func (a *App) mainFocused() bool {
	w := a.h.MainWindow()
	return w != nil && w.IsVisible() && w.IsFocused()
}

func (a *App) announceACPPermission(ctx context.Context, p acpPermission) {
	if a.mainFocused() {
		return
	}
	if err := shell.Notify(ctx, acpPermissionNotification(a.locale(), p)); err != nil && ctx.Err() == nil {
		log.Printf("astrlink: unable to announce an ACP permission request: %v", err)
	}
}

func acpPermissionNotification(locale prefs.Locale, p acpPermission) shell.NotificationOptions {
	options := shell.NotificationOptions{
		ID:    acpPermissionPrefix + p.turn,
		Title: prefs.T(locale, "host.acpPermission.title", "agent", p.agent),
		Body:  prefs.T(locale, "host.acpPermission.body", "title", p.title, "client", p.client),
	}
	if !mac {
		options.Image = notificationIcon()
	}
	return options
}
