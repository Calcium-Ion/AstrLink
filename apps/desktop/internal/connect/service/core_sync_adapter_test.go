package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
)

type coreCall func(control.Request) control.Response

func (f coreCall) Call(_ context.Context, r control.Request) (control.Response, error) {
	return f(r), nil
}

func TestCoreSyncAdapter(t *testing.T) {
	ctx := t.Context()
	gid := strings.Repeat("a", 32)
	scope := connect.SyncScope{Services: true}
	approval := strings.Repeat("1", 64)
	summary := contract.ConnectSyncDiffSummary{Services: 2, Credentials: 3, Policies: 4, Pricing: 5, Tokens: 6, Deletions: 2, Conflicts: 1}
	doc := json.RawMessage(`{ "version":3, "device_id":"test<&>", "revision":4, "generated_at":"2026-01-01T00:00:00Z", "entities":{} }`)
	original := bytes.Clone(doc)
	data, err := contract.CanonicalConnectDocument(doc)
	must(t, err)
	sum := sha256.Sum256(data)
	idleAvailable := true
	client := NewCoreSyncAdapter(coreCall(func(r control.Request) control.Response {
		path, err := url.Parse(r.Path)
		must(t, err)
		var result any
		switch path.Path {
		case "/control/v1/idle-status":
			if !idleAvailable {
				return control.Response{Status: 503}
			}
			result = contract.IdleStatus{InFlight: 7}
		case "/control/v1/connect-sync/status":
			var requested connect.SyncScope
			if path.Query().Get("group_id") != gid || json.Unmarshal([]byte(path.Query().Get("scope")), &requested) != nil || requested != scope {
				t.Fatal("incorrect scoped status")
			}
			result = contract.ConnectSyncStatus{GroupID: gid, PendingChanges: 3, LocalRevision: 4, ActiveRemoteKind: contract.SyncRemoteS3, WebDAVOrS3AutoActive: true}
		case "/control/v1/connect-sync/preview":
			result = contract.ConnectSyncPreview{ApprovalDigest: approval, Summary: summary, Conflicts: []contract.SyncConflictNotice{{Kind: "service", Name: "test", Resolution: "local", At: time.Now()}}}
		case "/control/v1/connect-sync/apply":
			req := r.Body.(contract.ConnectSyncApplyRequest)
			if !bytes.Equal(req.DocumentJSON, data) || req.ExpectedDigest != hex.EncodeToString(sum[:]) || req.GroupID != gid || req.ExpectedApprovalDigest != approval || !req.ConfirmationMode {
				t.Fatal("noncanonical or unconfirmed apply")
			}
			result = contract.ConnectSyncApplyResult{Applied: true, RemoteRevision: 4, LocalRevision: 5, Conflicts: []contract.SyncConflictNotice{}}
		default:
			t.Fatal("unexpected IPC request")
		}
		raw, err := json.Marshal(result)
		must(t, err)
		return control.Response{Status: 200, Body: raw}
	}))
	status, err := client.Status(ctx, gid, scope)
	must(t, err)
	if !status.WebDAVOrS3AutoActive || status.PendingChanges != 3 || status.BusyRequests != 7 {
		t.Fatal("lost Core status")
	}
	idleAvailable = false
	status, err = client.Status(ctx, gid, scope)
	must(t, err)
	if status.BusyRequests != 0 || status.Revision != 4 {
		t.Fatal("idle failure affected sync")
	}
	preview, err := client.Preview(ctx, gid, scope, doc)
	must(t, err)
	if preview.ConnectSyncDiffSummary != summary || preview.ApprovalDigest != approval {
		t.Fatal("incomplete preview")
	}
	must(t, client.Apply(ctx, scope, doc, "connect", gid, approval))
	if !bytes.Equal(doc, original) {
		t.Fatal("modified input document")
	}
}

type scheduledCore struct{ *testSync }

func (c *scheduledCore) Status(context.Context, string, connect.SyncScope) (SyncStatus, error) {
	return SyncStatus{PendingChanges: 1, BusyRequests: 7, WebDAVOrS3AutoActive: true}, nil
}

func TestAutoSyncSchedule(t *testing.T) {
	ctx := t.Context()
	box := new(memoryBox)
	cfg := offlineRelayConfig(t, box)
	cfg.Clock = isolatedClock()
	a := newDevice(t, cfg, "primary")
	must(t, a.s.host.CreateGroup(ctx))
	clock, tick := monitorClock(t)
	a.s.cfg.Clock.Wait = clock.Wait
	a.s.cfg.Sync = &scheduledCore{a.core}
	a.enable(t, "relay")
	hello, err := a.s.net.hello(ctx)
	must(t, err)
	if !hello.Busy {
		t.Fatal("missing busy indication")
	}
	tick()
	tick()
	if box.writes != 0 || a.snapshot(t).SyncRevision != 0 {
		t.Fatal("competing automatic publication")
	}
	manual, err := a.SyncNow(ctx, "")
	must(t, err)
	if manual.Revision != 1 || box.writes != 1 {
		t.Fatal("explicit sync was suppressed")
	}
	tick()
	if box.writes != 1 {
		t.Fatal("automatic schedule repeated the manual export")
	}
}
