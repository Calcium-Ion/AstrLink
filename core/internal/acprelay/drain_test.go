package acprelay

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
)

func TestPendingWorkIncludesTurnsAndChanges(t *testing.T) {
	now := time.Unix(100, 0)
	r := emptyRelay(t)
	r.admission = drain.New(func() time.Time { return now })
	r.changes = map[string]*roleChange{
		"a": {ChangeView: ChangeView{Status: "pending_approval"}, expires: time.Now().Add(time.Minute)},
		"b": {ChangeView: ChangeView{Status: "applied"}, expires: time.Now().Add(time.Minute)},
	}
	turn := r.addTurn(&connection{relay: r}, "1", "session", "", "task")
	if n := r.PendingWork(); n != 2 {
		t.Fatal(n)
	}
	r.finish(turn, "completed")
	if n := r.PendingWork(); n != 1 {
		t.Fatal(n)
	}
	now = now.Add(time.Minute)
	r.changes["a"].expires = time.Time{}
	if n := r.PendingWork(); n != 0 {
		t.Fatal(n)
	}
	s, err := (drain.Coordinator{Gate: r.admission}).IdleStatus(t.Context())
	if err != nil || s.IdleSeconds != 0 {
		t.Fatal(s, err)
	}
}

func TestStdioHoldsAdmissionAndRejectsNewConnections(t *testing.T) {
	r := fixtureRelay(t)
	enableAgent(t, r, "oi", true)
	gate := drain.Coordinator{Gate: r.admission}
	h := hello{Mode: "stdio", Agent: "oi", Directory: t.TempDir()}
	lease, err := gate.AcquireDrainLease(t.Context(), time.Minute, 0)
	if err != nil || lease.Decision != contract.DrainAcquired {
		t.Fatal(lease, err)
	}
	if conn, _, _, err := dial(r.path, h); err == nil || !strings.Contains(err.Error(), "gateway_draining") {
		if conn != nil {
			conn.Close()
		}
		t.Fatal(err)
	}
	gate.ReleaseDrainLease(lease.Status.LeaseID)
	conn, _, _, err := dial(r.path, h)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if result, err := gate.AcquireDrainLease(t.Context(), time.Minute, 0); err != nil || result.Decision != contract.DrainBusy {
		t.Fatal(result, err)
	}
}

func TestDrainingPromptRefreshesExpiredWriteDeadline(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	_ = server.SetWriteDeadline(time.Now().Add(-31 * time.Second))
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		if err := rejectDrainingPrompt(server, nil); err != nil {
			done <- err
			return
		}
		done <- rejectDrainingPrompt(server, json.RawMessage("42"))
	}()
	var msg message
	if err := json.NewDecoder(client).Decode(&msg); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || string(msg.ID) != "42" || msg.Error == nil || msg.Error.Message != "gateway_draining" {
		t.Fatal(msg, err)
	}
}
