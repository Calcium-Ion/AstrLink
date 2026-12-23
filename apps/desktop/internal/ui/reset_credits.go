package ui

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

const (
	// Match the expiry window and detail refresh used by the provider list.
	resetCreditWarningWindow   = 72 * time.Hour
	resetCreditRefreshInterval = 3 * time.Hour
	// Discover new accounts and retry failed reads between refreshes.
	resetCreditScanInterval       = 15 * time.Minute
	resetCreditReminderInterval   = 24 * time.Hour
	resetCreditNotificationPrefix = "astrlink-reset-credits-"
	resetCreditNotificationID     = resetCreditNotificationPrefix + "summary"
)

type resetCreditReminders struct {
	services control.Services
	notices  *notices
	path     string
	next     map[contract.ServiceID]time.Time
	show     func(context.Context, shell.NotificationOptions) error
}

type accountResetCredits struct {
	id      contract.ServiceID
	name    string
	details contract.ResetCreditsDetails
}

type resetCreditSummary struct {
	accounts    int
	earliest    time.Time
	accountName string   // Account with the earliest expiry.
	creditKeys  []string // One per credit. Credits with the same deadline on an account share a key.
}

// watchResetCredits runs even after the hidden main window is released.
func (a *App) watchResetCredits(ctx context.Context) {
	manager := a.h.CoreManager()
	reminders := resetCreditReminders{
		services: control.Services{API: &control.API{Caller: manager}},
		notices:  &a.notices,
		path:     a.noticesPath(),
		show: func(ctx context.Context, options shell.NotificationOptions) error {
			return shell.Notify(ctx, options)
		},
	}
	resumed := make(chan struct{}, 1)
	off := shell.OnResume(func() {
		select {
		case resumed <- struct{}{}:
		default:
		}
	})
	defer off()
	for ctx.Err() == nil {
		view, changed := manager.View()
		if view.Phase == core.PhaseReady {
			reminders.poll(ctx, a.locale())
			changed = nil // Other Core activity does not trigger a credit lookup.
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-resumed:
		case <-time.After(resetCreditScanInterval):
		}
	}
}

func (r *resetCreditReminders) poll(ctx context.Context, locale prefs.Locale) {
	if r.notices.HasUnexpired(r.path, resetCreditNotificationID, time.Now()) {
		return
	}
	summary := r.collect(ctx)
	if len(summary.creditKeys) == 0 || ctx.Err() != nil {
		return
	}
	if err := r.show(ctx, resetCreditNotification(locale, summary)); err != nil {
		if ctx.Err() == nil {
			log.Printf("astrlink: unable to show the reset credit reminder: %v", err)
		}
		return
	}
	// Keep the rolling limit and the batches it covered in the same write.
	quietUntil := time.Now().Add(resetCreditReminderInterval)
	keys := append(slices.Compact(summary.creditKeys), datedNotice(resetCreditNotificationID, quietUntil))
	if err := r.notices.Record(r.path, keys...); err != nil {
		log.Printf("astrlink: unable to keep the reset credit reminder: %v", err)
	}
}

func (r *resetCreditReminders) collect(ctx context.Context) resetCreditSummary {
	page, err := r.services.ListServices(ctx)
	if err != nil {
		return resetCreditSummary{}
	}
	next := make(map[contract.ServiceID]time.Time)
	var checked []accountResetCredits
	for _, item := range page.Items {
		if ctx.Err() != nil {
			return resetCreditSummary{}
		}
		var service contract.Service
		if json.Unmarshal(item, &service) != nil || service.Kind != contract.ServiceKindCodexSubscription {
			continue
		}
		account := service.Subscription
		if account == nil || account.Status != contract.SubscriptionStatusConnected ||
			(account.Risk != nil && account.Risk.State == contract.SubscriptionRiskSuspended) {
			continue
		}
		if due := r.next[service.ID]; time.Now().Before(due) {
			next[service.ID] = due
			continue
		}
		credits := accountResetCredits{id: service.ID, name: service.Name}
		raw, err := r.services.GetServiceResetCredits(ctx, string(service.ID))
		if err == nil {
			err = json.Unmarshal(raw, &credits.details)
		}
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("astrlink: reset credit reminder for %s: %v", service.ID, err)
			}
			continue
		}
		checked = append(checked, credits)
	}

	// A credit may expire while another account is being read.
	now := time.Now().UTC()
	var summary resetCreditSummary
	for _, account := range checked {
		before := len(summary.creditKeys)
		for _, expiry := range expiringResetCredits(account.details, now) {
			key := datedNotice("reset-credit/"+string(account.id), expiry)
			if r.notices.Seen(r.path, key) {
				continue
			}
			summary.creditKeys = append(summary.creditKeys, key)
			if summary.earliest.IsZero() || expiry.Before(summary.earliest) {
				summary.earliest, summary.accountName = expiry, account.name
			}
		}
		if len(summary.creditKeys) > before {
			summary.accounts++
		} else {
			// A failed delivery retries with fresh data on the next scan.
			// Accounts with nothing to announce keep their normal cadence.
			next[account.id] = now.Add(resetCreditRefreshInterval)
		}
	}
	r.next = next
	return summary
}

func expiringResetCredits(details contract.ResetCreditsDetails, now time.Time) []time.Time {
	if details.AvailableCount <= 0 {
		return nil
	}
	var expiries []time.Time
	cutoff := now.Add(resetCreditWarningWindow)
	for _, credit := range details.Credits {
		if at := credit.ExpiresAt; at != nil && at.After(now) && !at.After(cutoff) {
			expiries = append(expiries, at.UTC())
		}
	}
	slices.SortFunc(expiries, time.Time.Compare)
	return expiries[:min(len(expiries), details.AvailableCount)]
}

func resetCreditNotification(locale prefs.Locale, summary resetCreditSummary) shell.NotificationOptions {
	count := len(summary.creditKeys)
	bodyKey := "host.resetCredits.body_other"
	if summary.accounts > 1 {
		bodyKey = "host.resetCredits.bodyAccounts"
	} else if count == 1 {
		bodyKey = "host.resetCredits.body_one"
	}
	options := shell.NotificationOptions{
		ID:    resetCreditNotificationID,
		Title: prefs.T(locale, "host.resetCredits.title"),
		Body: prefs.T(locale, bodyKey, "count", strconv.Itoa(count), "accounts", strconv.Itoa(summary.accounts),
			"time", summary.earliest.Local().Format("2006-01-02 15:04"), "name", summary.accountName),
		Silent: true,
	}
	if !mac {
		options.Image = notificationIcon()
	}
	return options
}
