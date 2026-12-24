package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func TestExpiringResetCredits(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	first, last := now.Add(time.Minute), now.Add(72*time.Hour)
	details := contract.ResetCreditsDetails{
		Credits: []contract.ResetCreditDetails{
			{ExpiresAt: &last}, {}, {ExpiresAt: &now}, {ExpiresAt: ptr(now.Add(-time.Minute))},
			{ExpiresAt: ptr(last.Add(time.Nanosecond))}, {ExpiresAt: &first},
		},
	}
	for _, tc := range []struct {
		available int
		want      []time.Time
	}{
		{4, []time.Time{first, last}},
		{1, []time.Time{first}},
		{0, nil},
	} {
		details.AvailableCount = tc.available
		if got := expiringResetCredits(details, now); !slices.Equal(got, tc.want) {
			t.Errorf("%d available: got %v, want %v", tc.available, got, tc.want)
		}
	}
}

func TestResetCreditEntersReminderWindowBetweenRefreshes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newFakeCore()
		fake.bodies[control.ServicesPath] = `{"items":[{"id":"svc_work","name":"Work","kind":"codex_subscription","subscription":{"status":"connected"}}]}`
		expires := time.Now().Add(73 * time.Hour)
		fake.bodies[control.ServicesPath+"/svc_work/usage/reset-credits"] = fmt.Sprintf(
			`{"available_count":1,"credits":[{"expires_at":%q}]}`, expires.Format(time.RFC3339))
		var shown int
		r := resetCreditReminders{
			services: control.Services{API: &control.API{Caller: fake}},
			notices:  &notices{},
			show: func(context.Context, shell.NotificationOptions) error {
				shown++
				return nil
			},
		}
		r.poll(t.Context(), prefs.LocaleEn)
		if shown != 0 {
			t.Fatal("notified more than three days before expiry")
		}
		time.Sleep(resetCreditRefreshInterval) // Advance the virtual clock to the next lookup.
		r.poll(t.Context(), prefs.LocaleEn)
		if shown != 1 {
			t.Fatalf("got %d reminders after entering the warning window", shown)
		}
	})
}

func setAvailableResetCredits(t *testing.T, fake *fakeCore, id string, expiries ...time.Time) {
	t.Helper()
	details := contract.ResetCreditsDetails{AvailableCount: len(expiries), Credits: []contract.ResetCreditDetails{}}
	for _, expiry := range expiries {
		details.Credits = append(details.Credits, contract.ResetCreditDetails{ExpiresAt: &expiry})
	}
	data, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	fake.bodies[control.ServicesPath+"/"+id+"/usage/reset-credits"] = string(data)
}

func TestResetCreditRemindersCombineAccountsAndKeepRollingLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(12 * time.Hour) // The first reminder falls between calendar-day boundaries.
		fake := newFakeCore()
		fake.bodies[control.ServicesPath] = `{"items":[
			{"id":"svc_work","name":"Work","kind":"codex_subscription","subscription":{"status":"connected"}},
			{"id":"svc_home","name":"Home","kind":"codex_subscription","subscription":{"status":"connected","risk":{"state":"cooling"}}},
			{"id":"svc_lab","name":"Lab","kind":"codex_subscription","subscription":{"status":"connected"}},
			{"id":"svc_team","name":"Team","kind":"codex_subscription","subscription":{"status":"connected"}},
			{"id":"svc_travel","name":"Travel","kind":"codex_subscription","subscription":{"status":"connected"}},
			{"id":"svc_out","kind":"codex_subscription","subscription":{"status":"disconnected"}},
			{"id":"svc_paused","kind":"codex_subscription","subscription":{"status":"connected","risk":{"state":"suspended"}}},
			{"id":"svc_other","kind":"claude_subscription","subscription":{"status":"connected"}}
		]}`
		now := time.Now().UTC()
		first, later := now.Add(30*time.Hour), now.Add(50*time.Hour)
		for _, id := range []string{"svc_home", "svc_travel", "svc_out", "svc_paused", "svc_other"} {
			setAvailableResetCredits(t, fake, id, later)
		}
		setAvailableResetCredits(t, fake, "svc_team", later, later)
		setAvailableResetCredits(t, fake, "svc_lab", later, later)
		setAvailableResetCredits(t, fake, "svc_work", first, first.In(time.FixedZone("UTC+8", 8*60*60)), later)
		var delivered []shell.NotificationOptions
		r := resetCreditReminders{
			services: control.Services{API: &control.API{Caller: fake}},
			notices:  &notices{},
			path:     filepath.Join(t.TempDir(), noticesFile),
			show: func(_ context.Context, opts shell.NotificationOptions) error {
				delivered = append(delivered, opts)
				return nil
			},
		}
		// A batch already announced by the old per-account notifications.
		if err := r.notices.Record(r.path, datedNotice("reset-credit/svc_work", later)); err != nil {
			t.Fatal(err)
		}
		poll := func() { r.poll(t.Context(), prefs.LocaleZhCN) }
		poll()
		if len(delivered) != 1 || !delivered[0].Silent || delivered[0].ID != resetCreditNotificationID ||
			!strings.Contains(delivered[0].Body, "5 个账户共 8 张") || !strings.Contains(delivered[0].Body, "Work") ||
			!strings.Contains(delivered[0].Body, first.Local().Format("2006-01-02 15:04")) {
			t.Fatalf("first summary: %+v", delivered)
		}

		// A new account and new batches arrive during the quiet interval.
		// One expires, another is spent, and two are still worth announcing.
		fake.bodies[control.ServicesPath] = `{"items":[
			{"id":"svc_work","name":"Work","kind":"codex_subscription","subscription":{"status":"connected"}},
			{"id":"svc_new","name":"New","kind":"codex_subscription","subscription":{"status":"connected"}},
			{"id":"svc_home","name":"Home","kind":"codex_subscription","subscription":{"status":"connected"}}
		]}`
		setAvailableResetCredits(t, fake, "svc_work", first, now.Add(10*time.Hour), later.Add(time.Hour))
		setAvailableResetCredits(t, fake, "svc_new", later)
		setAvailableResetCredits(t, fake, "svc_home", later.Add(2*time.Hour))
		r.notices, r.next = &notices{}, nil // Restart with only the persisted notices.
		poll()
		time.Sleep(24*time.Hour - time.Minute) // Advance the virtual clock.
		poll()
		if len(delivered) != 1 {
			t.Fatalf("a second banner inside 24 hours: %+v", delivered)
		}
		setAvailableResetCredits(t, fake, "svc_home")
		time.Sleep(time.Minute)
		poll()
		if len(delivered) != 2 || delivered[1].ID != delivered[0].ID || !delivered[1].Silent ||
			!strings.Contains(delivered[1].Body, "2 个账户共 2 张") || !strings.Contains(delivered[1].Body, "New") ||
			!strings.Contains(delivered[1].Body, later.Local().Format("2006-01-02 15:04")) {
			t.Fatalf("next summary: %+v", delivered)
		}
		time.Sleep(24 * time.Hour)
		poll()
		if len(delivered) != 2 {
			t.Fatalf("repeated previously announced credits: %+v", delivered)
		}
	})
}

func TestResetCreditRemindersRetryUndeliveredSummaryWithFreshCounts(t *testing.T) {
	fake := newFakeCore()
	fake.bodies[control.ServicesPath] = `{"items":[
		{"id":"svc_work","name":"Work","kind":"codex_subscription","subscription":{"status":"connected"}},
		{"id":"svc_home","name":"Home","kind":"codex_subscription","subscription":{"status":"connected"}}
	]}`
	expiry := time.Now().Add(24 * time.Hour)
	setAvailableResetCredits(t, fake, "svc_work", expiry)
	setAvailableResetCredits(t, fake, "svc_home", expiry)
	var attempts []shell.NotificationOptions
	r := resetCreditReminders{
		services: control.Services{API: &control.API{Caller: fake}},
		notices:  &notices{},
		show: func(_ context.Context, opts shell.NotificationOptions) error {
			attempts = append(attempts, opts)
			if len(attempts) == 1 {
				return errors.New("delivery failed")
			}
			return nil
		},
	}
	r.poll(t.Context(), prefs.LocaleZhCN)
	setAvailableResetCredits(t, fake, "svc_work")
	r.poll(t.Context(), prefs.LocaleZhCN)
	if len(attempts) != 2 || !strings.Contains(attempts[0].Body, "2 个账户共 2 张") ||
		!strings.Contains(attempts[1].Body, "「Home」有 1 张") {
		t.Fatalf("delivery attempts: %+v", attempts)
	}
}
