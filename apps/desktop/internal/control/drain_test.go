package control

import (
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestHostDrainIPC(t *testing.T) {
	core := newFakeCore(t)
	d := Drain{Caller: core}
	check := func(method, path, body string) {
		t.Helper()
		seen := core.seen()
		if len(seen) != 1 || seen[0].method != method || seen[0].path != path || seen[0].auth != "Bearer operator-token" || seen[0].body != body || method == "POST" && (retries(method, path) || seen[0].contentType != "application/json") {
			t.Fatalf("unexpected IPC: %+v", seen)
		}
	}
	core.answer(200, "", `{"in_flight":0,"idle_seconds":65,"draining":false,"lease_id":"","lease_expires_at":null}`)
	status, err := d.IdleStatus(t.Context())
	if err != nil || status.IdleSeconds != 65 || status.Draining {
		t.Fatal(status, err)
	}
	check("GET", "/control/v1/idle-status", "")
	core.answer(200, "", `{"decision":"acquired","status":{"in_flight":0,"idle_seconds":65,"draining":true,"lease_id":"id","lease_expires_at":"2027-01-01T01:00:00Z"}}`)
	result, err := d.AcquireDrainLease(t.Context(), 30*time.Second, time.Minute)
	if err != nil || result.Decision != contract.DrainAcquired || result.Status.LeaseID != "id" {
		t.Fatal(result, err)
	}
	check("POST", "/control/v1/drain-lease", `{"ttl_seconds":30,"min_idle_seconds":60}`)
	core.answer(204, "", "")
	if err := d.ReleaseDrainLease(t.Context(), "id"); err != nil {
		t.Fatal(err)
	}
	check("POST", "/control/v1/drain-lease/release", `{"lease_id":"id"}`)
	core.answer(200, "", `{"decision":"busy","status":{"in_flight":1}}`)
	if r, err := d.AcquireDrainLease(t.Context(), time.Minute, time.Minute); err != nil || r.Decision != contract.DrainBusy {
		t.Fatal(r, err)
	}
	core.answer(403, "", `{"error":{"code":"forbidden"}}`)
	if _, err := d.IdleStatus(t.Context()); err == nil {
		t.Fatal("accepted forbidden read")
	}
	if err := d.ReleaseDrainLease(t.Context(), "id"); err == nil {
		t.Fatal("accepted forbidden release")
	}
	for _, body := range []string{"null", "{}", `{"decision":"acquired","status":{"draining":true}}`, `{"decision":"acquired","status":{"in_flight":1,"lease_id":"id","draining":true,"lease_expires_at":"2027-01-01T01:00:00Z"}}`} {
		core.answer(200, "", body)
		if _, err := d.AcquireDrainLease(t.Context(), time.Minute, time.Minute); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
	core.answer(200, "", "")
	if _, err := d.AcquireDrainLease(t.Context(), time.Second, time.Millisecond); err == nil || len(core.seen()) != 0 {
		t.Fatal("rounded minimum idle down")
	}
	if _, err := d.AcquireDrainLease(t.Context(), time.Minute, 59*time.Second); err == nil || len(core.seen()) != 0 {
		t.Fatal("sent lease request below idle floor")
	}
}
