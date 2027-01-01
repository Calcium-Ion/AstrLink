package controlapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
)

func TestDrainLeaseHostOnlyAndApprovalQueue(t *testing.T) {
	now := time.Unix(500, 0)
	gate := drain.New(func() time.Time { return now })
	queued := 1
	h, err := newHandler(contract.VersionResponse{}, Dependencies{
		Admission: gate, ControlToken: testControlToken, ObserverToken: testObserverToken,
		PendingTasks: func(context.Context) (int, error) { return queued, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.rawGrants.now = func() time.Time { return now }
	for _, path := range []string{IdleStatusPath, DrainLeasePath, ReleaseDrainLeasePath} {
		method := http.MethodPost
		if path == IdleStatusPath {
			method = http.MethodGet
		}
		for _, caller := range roleCallers {
			if caller.name == "operator token" {
				continue
			}
			req := httptest.NewRequest(method, path, nil)
			caller.set(req)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 403 {
				t.Fatalf("%s %s = %d", caller.name, path, w.Code)
			}
		}
	}
	call := func(method, path, body string, code int) string {
		t.Helper()
		w := controlRequest(t, h, method, path, "application/json", body, "")
		if w.Code != code {
			t.Fatalf("%s = %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	for _, body := range []string{`{"ttl_seconds":30,"min_idle_seconds":59}`, `{}`, `{"ttl_seconds":10}`, `{"ttl_seconds":121,"min_idle_seconds":0}`, `{"ttl_seconds":1,"min_idle_seconds":-1}`, `{"ttl_seconds":1,"min_idle_seconds":0,"extra":0}`} {
		call("POST", DrainLeasePath, body, 400)
	}
	acquire := func(want contract.DrainDecision) contract.IdleStatus {
		t.Helper()
		var result contract.DrainResult
		body := call("POST", DrainLeasePath, `{"ttl_seconds":30,"min_idle_seconds":60}`, 200)
		if err := json.Unmarshal([]byte(body), &result); err != nil || result.Decision != want {
			t.Fatalf("%s, want %s", body, want)
		}
		return result.Status
	}
	_, _, err = h.rawGrants.create("request_test", "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	if s := acquire(contract.DrainBusy); s.InFlight != 2 {
		t.Fatal(s)
	}
	queued = 0
	if s := acquire(contract.DrainBusy); s.InFlight != 1 {
		t.Fatal(s)
	}
	now = now.Add(rawGrantPendingTTL)
	call("GET", IdleStatusPath, "", 200)
	acquire(contract.DrainNotIdle)
	now = now.Add(time.Minute)
	s := acquire(contract.DrainAcquired)
	if !strings.Contains(call("GET", IdleStatusPath, "", 200), s.LeaseID) {
		t.Fatal("missing current lease")
	}
	if body := call("POST", ReleaseDrainLeasePath, `{"lease_id":""}`, 400); !strings.Contains(body, "invalid_request") {
		t.Fatal(body)
	}
	call("POST", ReleaseDrainLeasePath, `{"lease_id":"stale"}`, 409)
	call("PATCH", RoutingSettingsPath, "{}", 503)
	call("POST", ReleaseDrainLeasePath, `{"lease_id":"`+s.LeaseID+`"}`, 204)
	if !gate.Begin() {
		t.Fatal("release did not reopen admission")
	}
	gate.End()
}

func TestControlWriteHoldsAdmission(t *testing.T) {
	gate := drain.New(nil)
	h, err := newHandler(contract.VersionResponse{}, Dependencies{
		Admission: gate, ControlToken: testControlToken, ACPRelay: func(w http.ResponseWriter, r *http.Request) {
			c := drain.Coordinator{Gate: gate}
			result, err := c.AcquireDrainLease(r.Context(), time.Minute, 0)
			if err != nil || result.Decision != contract.DrainBusy {
				t.Fatal(result, err)
			}
			w.WriteHeader(http.StatusNoContent)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if w := controlRequest(t, h, "POST", "/control/v1/acp-relay", "application/json", "{}", ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
}

func TestShutdownRechecksLeaseBeforeCancelingCore(t *testing.T) {
	now := time.Unix(100, 0)
	c := drain.Coordinator{Gate: drain.New(func() time.Time { return now })}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	h, err := newHandler(contract.VersionResponse{}, Dependencies{Admission: c.Gate, ControlToken: testControlToken, Shutdown: stop})
	if err != nil {
		t.Fatal(err)
	}
	acquire := func() string {
		t.Helper()
		r, err := c.AcquireDrainLease(ctx, time.Minute, 0)
		if err != nil || r.Decision != contract.DrainAcquired {
			t.Fatal(r, err)
		}
		return `"` + r.Status.LeaseID + `"`
	}
	old := acquire()
	now = now.Add(time.Minute)
	if !c.Begin() {
		t.Fatal("expired lease blocked work")
	}
	if w := controlRequest(t, h, "POST", ShutdownPath, "", "", old); w.Code != 412 {
		t.Fatal(w.Code)
	}
	c.End()
	current := acquire()
	if w := controlRequest(t, h, "POST", ShutdownPath, "", "", ""); w.Code != 412 {
		t.Fatal("missing lease bypassed shutdown precondition", w.Code)
	}
	if w := controlRequest(t, h, "POST", ShutdownPath, "", "", old); w.Code != 412 {
		t.Fatal(w.Code)
	}
	if w := controlRequest(t, h, "POST", ShutdownPath, "", "", current); w.Code != 202 {
		t.Fatal(w.Code)
	}
	<-ctx.Done()
	now = now.Add(time.Minute)
	if c.Begin() {
		t.Fatal("admitted work during shutdown")
	}
}
