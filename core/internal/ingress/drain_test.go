package ingress

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

func TestDrainCoversSSEAndWebSocketLifetime(t *testing.T) {
	now := time.Unix(1234, 0)
	c := drain.Coordinator{Gate: drain.New(func() time.Time { return now })}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, finished := make(chan struct{}), make(chan struct{})
	h := NewWithDependencies(Dependencies{
		Admission: c.Gate,
		Resolver: resolverFunc(func(context.Context, endpoint.ResolveRequest) (endpoint.Resolved, error) {
			return endpoint.Resolved{Endpoint: validEndpoint(contract.ProtocolOpenAIResponses, true)}, nil
		}),
		Forwarder: forwarderFunc(func(w http.ResponseWriter, r *http.Request, _ transport.Target) error {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {}\n\n"))
			close(started)
			<-r.Context().Done()
			return r.Context().Err()
		}),
	})
	wsDone := make(chan struct{})
	client := dialResponses(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(wsDone)
		h.ServeHTTP(w, r)
	}), nil)
	rec := httptest.NewRecorder()
	go func() {
		defer close(finished)
		h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(`{"input":"hi","stream":true}`)))
	}()
	select {
	case <-started:
	case <-finished:
		t.Fatalf("stream rejected %s", rec.Body.String())
	case <-wsDone:
		t.Fatal("socket closed early")
	}
	assertBusy := func(count int) {
		t.Helper()
		r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0)
		if err != nil || r.Decision != contract.DrainBusy || r.Status.InFlight != count {
			t.Fatal(r, err)
		}
	}
	assertBusy(2)
	cancel()
	<-finished
	assertBusy(1)
	_ = client.Close()
	<-wsDone
	r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0)
	if err != nil || r.Decision != contract.DrainAcquired {
		t.Fatal(r, err)
	}
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		req := httptest.NewRequest(method, "/v1/responses", nil)
		if method == http.MethodGet {
			req.Header.Set("Connection", "Upgrade")
			req.Header.Set("Upgrade", "websocket")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 503 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), `"code":"gateway_draining"`) || !strings.Contains(w.Body.String(), `"retryable":true`) {
			t.Fatalf("drain response %d %s", w.Code, w.Body.String())
		}
	}
	now = now.Add(time.Minute)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/control/v1/idle-status", nil))
	if w.Code != 404 {
		t.Fatalf("control route on inference listener or expired lease still active: %d", w.Code)
	}
}

type heldRefresh struct {
	*recordingSubscriptionRisk
	entered chan struct{}
	release chan struct{}
}

func (r heldRefresh) RefreshRejectedSubscriptionToken(ctx context.Context, _ contract.ServiceID, _ string) error {
	close(r.entered)
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestDetachedRefreshOwnsAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := drain.Coordinator{Gate: drain.New(nil)}
		r := heldRefresh{newRecordingSubscriptionRisk(), make(chan struct{}), make(chan struct{})}
		h := &Handler{admission: g.Gate, subscriptionRisk: r}
		h.applySubscriptionRisk(t.Context(), riskCodexCandidate("service_refresh", "https://example.test"), subscriptionRiskSignal{unauthorized: true}, http.Header{"Authorization": {"Bearer token"}})
		if result, err := g.AcquireDrainLease(t.Context(), time.Minute, 0); err != nil || result.Decision != contract.DrainBusy {
			t.Error(result, err)
		}
		synctest.Wait()
		select {
		case <-r.entered:
		default:
			t.Error("detached refresh never started")
		}
		close(r.release)
		synctest.Wait()
		if result, err := g.AcquireDrainLease(t.Context(), time.Minute, 0); err != nil || result.Decision != contract.DrainAcquired {
			t.Fatal(result, err)
		}
	})
}
