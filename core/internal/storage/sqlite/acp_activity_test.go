package sqlite

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestACPCallsPersistSealedPerInstanceAndInStartOrder(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "acp-history.sqlite")
	// Upgrade from the last schema that predates ACP activity.
	writeSchemaFixture(t, path, 65)
	store := openUnseededTestStore(t, path)
	now := time.Now().UTC()
	first := storage.ACPCall{ID: "first", State: "running", Started: now, Summary: []byte("preview"), Detail: []byte("private task preview")}
	second := storage.ACPCall{ID: "second", State: "failed", Started: now, Ended: &now, Summary: []byte("failed"), Detail: []byte("failed call")}
	for _, call := range []storage.ACPCall{first, second} {
		if err := store.SaveACPCall(ctx, "default", call); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveACPCall(ctx, "dev", first); err != nil {
		t.Fatal(err)
	}
	first.State, first.Ended = "completed", &now
	first.Detail = []byte("private command title")
	if err := store.SaveACPCall(ctx, "default", first); err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := store.db.QueryRowContext(ctx, `SELECT detail FROM acp_relay_calls WHERE instance='default' AND id='first'`).Scan(&sealed); err != nil || bytes.Contains(sealed, first.Detail) {
		t.Fatalf("unsealed or missing activity: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = openUnseededTestStore(t, path)
	defer store.Close()
	if n, failed, err := store.RecoverACPCalls(ctx, "default"); err != nil || n != 2 || failed != 1 {
		t.Fatalf("recover: %d %d %v", n, failed, err)
	}
	calls, err := store.ListACPCalls(ctx, "default", "", false, 5)
	if err != nil || len(calls) != 2 || calls[0].ID != "second" || calls[1].State != "completed" || !bytes.Equal(calls[1].Summary, first.Summary) || len(calls[1].Detail) != 0 {
		t.Fatalf("restored calls: %+v %v", calls, err)
	}
	full, err := store.GetACPCall(ctx, "default", "first")
	if err != nil || !bytes.Equal(full.Detail, first.Detail) {
		t.Fatalf("get full call: %v", err)
	}
	other, err := store.ListACPCalls(ctx, "dev", "", false, 5)
	if err != nil || len(other) != 1 || other[0].State != "running" {
		t.Fatalf("cross-instance update: %+v %v", other, err)
	}
	if _, err := store.keys.openColumn(acpCallsTable, "dev/first", sealed); err == nil {
		t.Fatal("opened another instance's activity")
	}
	if _, err := store.OpenACPConfig(sealed); err == nil {
		t.Fatal("opened activity as launch configuration")
	}
}

func TestACPRequestLinkAndCleanup(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(t, filepath.Join(t.TempDir(), "request-activity.sqlite"))
	defer store.Close()
	now := time.Now().UTC()
	active := storage.ACPCall{ID: "live", State: "running", Started: now, Summary: []byte("preview"), Detail: []byte("live details")}
	done := storage.ACPCall{ID: "done", State: "completed", Started: now, Ended: &now, Summary: []byte("done"), Detail: []byte("private reply")}
	for _, entry := range []storage.ACPCall{active, done} {
		if err := store.SaveACPCall(ctx, "default", entry); err != nil {
			t.Fatal(err)
		}
	}
	id := contract.SessionID("session_acp")
	record := contract.RequestRecord{ID: "request_acp", Status: contract.RequestStatusSucceeded, StartedAt: now, CompletedAt: &now, InputProtocol: contract.ProtocolOpenAIResponses, SessionID: &id, ACPCallID: done.ID, Audit: contract.NotCapturedAuditSummary()}
	if err := store.UpsertRequestRecord(ctx, record); err != nil {
		t.Fatal(err)
	}
	check := func(expected string) {
		t.Helper()
		got, err := store.GetRequestRecord(ctx, record.ID)
		if err != nil || got.ACPCallID != expected {
			t.Fatalf("request link %q: %v", got.ACPCallID, err)
		}
		d, err := store.GetRequestSession(ctx, string(id))
		if err != nil || d.ACPCallID != expected || len(d.Turns) != 1 || d.Turns[0].ACPCallID != expected {
			t.Fatalf("detail link %q: %v", d.ACPCallID, err)
		}
		page, err := store.ListRequestSessions(ctx, storage.RequestSessionListOptions{Limit: 10})
		if err != nil || len(page.Items) != 1 || page.Items[0].ACPCallID != expected {
			t.Fatalf("session links %+v: %v", page.Items, err)
		}
	}
	check("done")
	if err := store.ClearACPCalls(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	check("")
	// A late final request snapshot cannot revive a link after cleanup.
	if err := store.UpsertRequestRecord(ctx, record); err != nil {
		t.Fatal(err)
	}
	check("")
	if _, err := store.GetACPCall(ctx, "default", "live"); err != nil {
		t.Fatal("cleared live call", err)
	}
}
