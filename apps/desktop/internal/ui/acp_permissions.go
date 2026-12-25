package ui

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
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
	turn, id, agent, client, title, reject string
}

func (p acpPermission) key() string { return p.turn + "/" + p.id }

type acpOption struct {
	OptionID, Kind string
}

// A denial must select exactly one reject_once, with no other option
// (including an allow) sharing its ID.
func rejectOnce(options []acpOption) string {
	var reject string
	seen := make(map[string]bool, len(options))
	for _, o := range options {
		if strings.TrimSpace(o.OptionID) == "" || seen[o.OptionID] {
			return ""
		}
		seen[o.OptionID] = true
		if o.Kind == "reject_once" {
			if reject != "" {
				return ""
			}
			reject = o.OptionID
		}
	}
	return reject
}

func acpPermissions(snapshot []byte) ([]acpPermission, error) {
	var relay struct {
		Changes []struct{ ChangeID, Status, Client, Target, Resource, Operation string }
		Turns   []struct {
			ID, AgentName, Client, State string
			Permission                   *struct {
				ID, Title string
				Options   []acpOption
			}
		}
	}
	if err := json.Unmarshal(snapshot, &relay); err != nil {
		return nil, err
	}
	var pending []acpPermission
	for _, turn := range relay.Turns {
		if p := turn.Permission; turn.State == "permission" && p != nil && len(p.Options) > 0 {
			item := acpPermission{turn: turn.ID, id: p.ID, agent: turn.AgentName, client: turn.Client, title: p.Title}
			if turn.ID != "" && p.ID != "" && !strings.HasPrefix(turn.ID, "config-") {
				item.reject = rejectOnce(p.Options)
			}
			pending = append(pending, item)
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
	var announced map[string]string
	for ctx.Err() == nil {
		pending, ok := []acpPermission(nil), true
		if view, _ := manager.View(); view.Phase == core.PhaseReady {
			res, err := control.Send(ctx, manager, control.Request{Method: http.MethodGet, Path: control.ACPRelayPath})
			if err == nil {
				pending, err = acpPermissions(res.Body)
			}
			ok = err == nil
		}
		if ok {
			announced = a.updateACPNotices(ctx, announced, pending)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(acpPermissionPoll):
		}
	}
}

func acpPermissionNotificationID(p acpPermission) string {
	if strings.HasPrefix(p.turn, "config-") {
		return acpPermissionPrefix + p.turn
	}
	return acpPermissionPrefix + p.key()
}

// Each permission owns its delivery context and at most one decision in
// flight. Never derive an option from the notification action itself.
type acpNotice struct {
	permission acpPermission
	cancel     context.CancelFunc
	deliver    func()
	inFlight   bool
}

type acpNotices struct {
	mu   sync.Mutex
	live map[string]*acpNotice
}

// Called with mu held. A late completion must never close a replacement.
func (n *acpNotices) dismiss(id string) {
	if entry := n.live[id]; entry != nil {
		entry.cancel()
		delete(n.live, id)
	}
	shell.CloseNotification(id)
}

func (a *App) updateACPNotices(ctx context.Context, previous map[string]string, pending []acpPermission) map[string]string {
	a.badges.setACP(len(pending))
	if a.tray != nil {
		configs := 0
		for _, item := range pending {
			if strings.HasPrefix(item.turn, "config-") {
				configs++
			}
		}
		a.tray.setACPPending(len(pending)-configs, configs)
	}
	if len(pending) != len(previous) || previous == nil {
		if err := host.ACPPermissions.Broadcast(len(pending)); err != nil {
			log.Printf("astrlink: unable to publish the ACP permission count: %v", err)
		}
	}
	next := make(map[string]string, len(pending))
	n := &a.acpNotices
	n.mu.Lock()
	for _, p := range pending {
		id := acpPermissionNotificationID(p)
		next[p.key()] = id
		if entry := n.live[id]; entry != nil && entry.permission.reject != p.reject {
			// An option that disappeared or changed is no longer actionable.
			n.dismiss(id)
			delete(previous, p.key())
		}
	}
	for key, id := range previous {
		if _, ok := next[key]; !ok {
			n.dismiss(id)
		}
	}
	n.mu.Unlock()
	for _, p := range pending {
		if _, seen := previous[p.key()]; !seen {
			a.announceACPPermission(ctx, p)
		}
	}
	return next
}

func (n *acpNotices) deny(ctx context.Context, caller control.Caller, id string) {
	if caller == nil {
		return
	}
	n.mu.Lock()
	entry := n.live[id]
	if entry == nil || entry.inFlight || entry.permission.reject == "" {
		n.mu.Unlock()
		return
	}
	entry.inFlight = true
	p := entry.permission
	n.mu.Unlock()
	req := control.Request{
		Method: http.MethodPost, Path: control.ACPRelayPath,
		Body: map[string]string{"action": "permission", "turn": p.turn, "permission": p.id, "option": p.reject},
	}
	res, err := caller.Call(ctx, req)
	permanent := false
	if err == nil && !res.OK() {
		err = control.StatusError(req.Method, req.Path, res.Status, res.Body)
		if res.Status == http.StatusConflict {
			// Core uses 409 for both expired permissions and transient
			// backpressure ("connection is busy; retry"). Reconcile against a
			// fresh snapshot before deciding whether to re-present.
			permanent = !acpPermissionStillLive(ctx, caller, p)
		} else if res.Status >= 400 && res.Status < 500 {
			permanent = true
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.live[id] != entry {
		return
	}
	if err == nil || permanent {
		if err != nil && ctx.Err() == nil {
			log.Printf("astrlink: ACP permission request is no longer actionable: %v", err)
		}
		n.dismiss(id)
		return
	}
	entry.inFlight = false
	if ctx.Err() == nil {
		log.Printf("astrlink: unable to deny an ACP permission request: %v", err)
		// NSGo removes the toast when an action is chosen. Re-present
		// the still-live request after a transient failure so the operator
		// can retry.
		go entry.deliver()
	}
}

func acpPermissionStillLive(ctx context.Context, caller control.Caller, target acpPermission) bool {
	res, err := control.Send(ctx, caller, control.Request{Method: http.MethodGet, Path: control.ACPRelayPath})
	if err != nil {
		// Cannot prove the request disappeared; let the operator retry.
		return true
	}
	pending, err := acpPermissions(res.Body)
	if err != nil {
		return true
	}
	for _, item := range pending {
		if item.turn == target.turn && item.id == target.id && item.reject == target.reject {
			return true
		}
	}
	return false
}

func (a *App) mainFocused() bool {
	w := a.h.MainWindow()
	return w != nil && w.IsVisible() && w.IsFocused()
}

func (a *App) announceACPPermission(ctx context.Context, p acpPermission) {
	if a.mainFocused() {
		return
	}
	options := acpPermissionNotification(a.locale(), p)
	n := &a.acpNotices
	n.mu.Lock()
	if n.live == nil {
		n.live = make(map[string]*acpNotice)
	}
	if n.live[options.ID] != nil {
		n.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	entry := &acpNotice{permission: p, cancel: cancel}
	entry.deliver = func() {
		err := a.notifyApproval(ctx, options)
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.live[options.ID] == nil {
			shell.CloseNotification(options.ID)
		} else if n.live[options.ID] == entry && err != nil && ctx.Err() == nil {
			log.Printf("astrlink: unable to announce an ACP permission request: %v", err)
		}
	}
	n.live[options.ID] = entry
	n.mu.Unlock()
	go entry.deliver()
}

func acpPermissionNotification(locale prefs.Locale, p acpPermission) shell.NotificationOptions {
	options := shell.NotificationOptions{
		Actions:         []shell.NotificationAction{reviewAction(locale)},
		ID:              acpPermissionNotificationID(p),
		CloseOnShutdown: true,
		Title:           prefs.T(locale, "host.acpPermission.title", "agent", p.agent),
		Body:            prefs.T(locale, "host.acpPermission.body", "title", p.title, "client", p.client),
	}
	if p.reject != "" {
		options.Actions = append(options.Actions, shell.NotificationAction{
			ID: "deny", Title: prefs.T(locale, "host.notification.deny"), Destructive: true,
		})
	}
	if !mac {
		options.Image = notificationIcon()
	}
	return options
}
