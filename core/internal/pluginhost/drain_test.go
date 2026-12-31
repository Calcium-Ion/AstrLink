package pluginhost

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/plugin"
)

func TestPendingLoginAndScheduledWork(t *testing.T) {
	const src = `export const meta = { apiVersion: 2, key: "cron", name: "Cron", version: "1.0.0", capabilities: ["schedule"], schedules: [{ name: "sync", everyMinutes: 1 }] };export function onSchedule(){}`
	h := extensionHost(t, "cron", src, plugin.Settings{Enabled: true, Capabilities: []string{plugin.CapabilitySchedule}})
	now := time.Unix(500, 0)
	h.now = func() time.Time { return now }
	h.admission = drain.New(h.now)
	c := drain.Coordinator{Gate: h.admission, Pending: func(context.Context) (int, error) { return h.PendingLogins(), nil }}
	h.logins.flows = map[contract.ServiceID]*loginFlow{"provider": {deadline: now.Add(time.Minute), view: LoginView{Step: "device"}}}
	if r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0); err != nil || r.Decision != contract.DrainBusy {
		t.Fatal(r, err)
	}
	now = now.Add(time.Minute)
	if r, err := c.AcquireDrainLease(t.Context(), time.Minute, time.Minute); err != nil || r.Decision == contract.DrainAcquired {
		t.Fatal(r, err)
	}
	s := scheduler{host: h, last: map[string]time.Time{}, running: map[string]bool{}}
	s.tick(t.Context(), now)
	now = now.Add(time.Minute)
	lease, err := c.AcquireDrainLease(t.Context(), time.Minute, time.Minute)
	if err != nil || lease.Decision != contract.DrainAcquired {
		t.Fatal(lease, err)
	}
	s.tick(t.Context(), now)
	s.wait.Wait()
	if !s.last["cron/sync/1"].Before(now) {
		t.Fatal("schedule advanced despite drain")
	}
	c.ReleaseDrainLease(lease.Status.LeaseID)
	s.tick(t.Context(), now)
	s.wait.Wait()
	if !s.last["cron/sync/1"].Equal(now) {
		t.Fatal("due schedule was lost")
	}
}

func TestMaintenanceReservesWorkBeforeDispatch(t *testing.T) {
	now := time.Unix(500, 0)
	h := &Host{admission: drain.New(func() time.Time { return now })}
	c := drain.Coordinator{Gate: h.admission}
	slots := make(chan struct{}, 1)
	if !h.reserveMaintenance(slots) || h.reserveMaintenance(slots) {
		t.Fatal("maintenance capacity was not respected")
	}
	if r, err := c.AcquireDrainLease(t.Context(), time.Minute, 0); err != nil || r.Decision != contract.DrainBusy || r.Status.InFlight != 1 {
		t.Fatal(r, err)
	}
	h.admission.End()
	<-slots
	lease, err := c.AcquireDrainLease(t.Context(), time.Minute, 0)
	if err != nil || lease.Decision != contract.DrainAcquired {
		t.Fatal(lease, err)
	}
	if h.reserveMaintenance(slots) || len(slots) != 0 {
		t.Fatal("draining tick took a slot")
	}
	now = now.Add(time.Minute)
	if !h.reserveMaintenance(slots) {
		t.Fatal("maintenance did not resume")
	}
	h.admission.End()
	<-slots
}
