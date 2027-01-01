package subscription_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accountauth"
	"github.com/QuantumNous/astrlink/core/internal/drain"
)

type quotaTransport struct {
	requests int
	resume   chan struct{}
}

func (q *quotaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q.requests++
	body := `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_after_seconds":3600}}}`
	if r.Method == http.MethodPost {
		defer r.Body.Close()
		select {
		case <-q.resume:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		body = `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestUsageMonitorAdmissionCoversRotationAndPersistence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		upstream := &quotaTransport{resume: make(chan struct{})}
		f := newRiskTestFixture(t, accountauth.OAuthConfig{HTTPClient: &http.Client{Transport: upstream}})
		f.clock.Advance(time.Hour)
		gate := drain.Coordinator{Gate: drain.New(f.clock.Now)}
		f.manager.SetAdmission(gate.Gate)
		persist := make(chan struct{})
		f.manager.SetUsageObservers(func(ctx context.Context, _ contract.SubscriptionAccount, _ contract.SubscriptionUsage) error {
			select {
			case <-persist:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}, nil)
		ctx := t.Context()
		startMonitor := func() func() {
			run, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { defer close(done); f.manager.RunUsageMonitor(run) }()
			stop := func() { cancel(); <-done }
			t.Cleanup(stop)
			return stop
		}
		stop := startMonitor()
		checkBusy := func(wantRequests int) {
			t.Helper()
			synctest.Wait()
			r, err := gate.AcquireDrainLease(t.Context(), time.Minute, 0)
			if err != nil || r.Decision != contract.DrainBusy || r.Status.InFlight == 0 || upstream.requests != wantRequests {
				t.Fatalf("requests=%d lease=%+v err=%v", upstream.requests, r, err)
			}
		}
		checkBusy(1)
		close(upstream.resume)
		checkBusy(2)
		stored, err := f.credentials.Get(ctx, f.id)
		if err != nil || stored.RefreshToken != "new-refresh" {
			t.Fatal("rotation was not saved", err)
		}
		if account, err := f.accounts.GetAccount(ctx, f.id); err != nil || account.LastRefreshAt == nil {
			t.Fatal("rotation metadata missing", err)
		}
		close(persist)
		synctest.Wait()
		stop()

		// Another quota check and refresh are due. Neither the monitor nor a
		// direct token lookup may contact the provider during the lease.
		f.clock.Advance(time.Hour)
		lease, err := gate.AcquireDrainLease(ctx, time.Minute, time.Minute)
		if err != nil || lease.Decision != contract.DrainAcquired {
			t.Fatal(lease, err)
		}
		stop = startMonitor()
		synctest.Wait()
		stop()
		if upstream.requests != 2 {
			t.Fatal("quota tick during drain")
		}
		if _, err := f.manager.AccessToken(ctx, f.id); err == nil {
			t.Fatal("rotation admitted during drain")
		}
		if upstream.requests != 2 {
			t.Fatal("rotated during drain")
		}
		if !gate.ReleaseDrainLease(lease.Status.LeaseID) {
			t.Fatal("release")
		}
	})
}
