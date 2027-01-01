package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

func TestHostConnectSyncIPC(t *testing.T) {
	core := newFakeCore(t)
	const gid = "0123456789abcdef0123456789abcdef"
	c := ConnectSync{Caller: core, GroupID: gid}
	ctx := t.Context()
	encoded := func(value any) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	check := func(method, action string, body any) {
		t.Helper()
		calls := core.seen()
		want := ""
		if body != nil {
			want = encoded(body)
		}
		if len(calls) != 1 {
			t.Fatal("unexpected IPC count", len(calls))
		}
		call := calls[0]
		if call.method != method || call.path != "/control/v1/connect-sync/"+action || call.auth != "Bearer operator-token" ||
			call.body != want || method == "POST" && call.contentType != "application/json" {
			t.Fatalf("unexpected %s request", action)
		}
	}
	core.answer(200, "", `{"group_id":"0123456789abcdef0123456789abcdef","local_revision":4,"pending_changes":1,"last_applied_revision":0,"last_applied_at":null,"active_remote_kind":"s3","webdav_or_s3_auto_active":true}`)
	if status, err := c.Status(ctx); err != nil || status.LocalRevision != 4 || !status.WebDAVOrS3AutoActive {
		t.Fatal(status, err)
	}
	check("GET", "status?group_id="+gid, nil)
	scope := contract.SyncScope{Services: true, Policies: true}
	core.answer(204, "", "")
	if err := c.SetScope(ctx, scope); err != nil {
		t.Fatal(err)
	}
	check("POST", "scope", contract.ConnectSyncScopeRequest{GroupID: gid, Scope: scope})
	core.answer(204, "", "")
	if c.SetScope(ctx, contract.SyncScope{Credentials: true}) == nil || len(core.seen()) != 0 {
		t.Fatal("sent an invalid scope")
	}
	doc := json.RawMessage(`{"version":3,"device_id":"device_test","revision":4,"generated_at":"2026-01-01T00:00:00Z","entities":{}}`)
	sum := sha256.Sum256(doc)
	digest := hex.EncodeToString(sum[:])
	export := contract.ConnectSyncExport{GroupID: gid, ExportID: gid, Scope: scope, DocumentJSON: doc, Revision: 4, ContentDigest: digest, PendingChanges: 1}
	core.answer(200, "", encoded(export))
	if got, err := c.Export(ctx, scope); err != nil || encoded(got) != encoded(export) {
		t.Fatal("export", err)
	}
	check("POST", "export", contract.ConnectSyncExportRequest{GroupID: gid, Scope: scope})
	core.answer(204, "", "")
	if err := c.AckExport(ctx, export); err != nil {
		t.Fatal(err)
	}
	check("POST", "ack-export", contract.ConnectSyncAckRequest{GroupID: gid, ExportID: gid, Scope: scope, Revision: 4, ContentDigest: digest, DocumentJSON: doc})
	core.answer(409, "", `{"error":{"code":"export_stale"}}`)
	if err := c.AckExport(ctx, export); err != ErrConnectExportStale {
		t.Fatal("expected stale publication", err)
	}
	check("POST", "ack-export", contract.ConnectSyncAckRequest{GroupID: gid, ExportID: gid, Scope: scope, Revision: 4, ContentDigest: digest, DocumentJSON: doc})
	previous := strings.Repeat("a", 32)
	core.answer(204, "", "")
	if err := c.ResetGroup(ctx, previous); err != nil {
		t.Fatal(err)
	}
	check("POST", "reset-group", contract.ConnectSyncResetRequest{PreviousGroupID: previous, GroupID: gid})
	core.answer(204, "", "")
	unbound := ConnectSync{Caller: core}
	if err := unbound.ResetGroup(ctx, gid); err != nil {
		t.Fatal(err)
	}
	check("POST", "reset-group", contract.ConnectSyncResetRequest{PreviousGroupID: gid})
	if err := unbound.ResetGroup(ctx, ""); err != errConnectRequest {
		t.Fatal("accepted an empty source and destination")
	}
	core.answer(204, "", "")
	if err := c.ClearGroup(ctx); err != errConnectRequest || len(core.seen()) != 0 {
		t.Fatal("bound client sent an unconditional pin clear")
	}
	if err := unbound.ClearGroup(ctx); err != nil {
		t.Fatal(err)
	}
	check("POST", "reset-group", contract.ConnectSyncClearRequest{Clear: true})
	preview := contract.ConnectSyncPreview{ApprovalDigest: digest, Summary: contract.ConnectSyncDiffSummary{Services: 1}, Conflicts: []contract.SyncConflictNotice{}}
	core.answer(200, "", encoded(preview))
	if got, err := c.Preview(ctx, scope, doc); err != nil || got.Summary != preview.Summary {
		t.Fatal(got, err)
	}
	check("POST", "preview", contract.ConnectSyncPreviewRequest{GroupID: gid, Scope: scope, DocumentJSON: doc})
	req := contract.ConnectSyncApplyRequest{GroupID: gid, Scope: scope, DocumentJSON: doc, RemoteRevision: 4, ExpectedDigest: digest, SourceTag: "mesh"}
	core.answer(200, "", encoded(contract.ConnectSyncApplyResult{Applied: true, RemoteRevision: 4, Summary: preview.Summary, Conflicts: preview.Conflicts, LocalRevision: 5}))
	if got, err := c.Apply(ctx, req); err != nil || !got.Applied || got.LocalRevision != 5 {
		t.Fatal(got, err)
	}
	check("POST", "apply", req)
	core.answer(409, "", `{"error":{"code":"approval_stale"}}`)
	if _, err := c.Apply(ctx, req); !errors.Is(err, ErrConnectApprovalStale) {
		t.Fatal("expected a new preview after stale approval")
	}
	check("POST", "apply", req)
	for _, status := range []int{403, 409, 503} {
		core.answer(status, "", `{"error":{"code":"refused"}}`)
		if _, err := c.Apply(ctx, req); err == nil {
			t.Fatal("accepted failure", status)
		}
		check("POST", "apply", req)
	}
	wrong := export
	wrong.Revision++
	core.answer(200, "", encoded(wrong))
	if _, err := c.Export(ctx, scope); err == nil {
		t.Fatal("accepted mismatched embedded revision")
	}
	wrong = export
	wrong.ExportID = ""
	core.answer(200, "", encoded(wrong))
	if _, err := c.Export(ctx, scope); err == nil {
		t.Fatal("accepted empty export ID")
	}
	core.answer(200, "", encoded(contract.ConnectSyncApplyResult{Applied: true, RemoteRevision: 3, LocalRevision: 4, Conflicts: preview.Conflicts}))
	if _, err := c.Apply(ctx, req); err == nil {
		t.Fatal("accepted wrong applied revision")
	}
	core.answer(200, "", encoded(contract.ConnectSyncPreview{Conflicts: preview.Conflicts}))
	if _, err := c.Preview(ctx, scope, doc); err == nil {
		t.Fatal("accepted missing approval digest")
	}
	core.answer(200, "", `{"group_id":"0123456789abcdef0123456789abcdef"}`)
	if _, err := c.Status(ctx); err == nil {
		t.Fatal("accepted missing status fields")
	}
	export.ContentDigest = "wrong"
	core.answer(200, "", encoded(export))
	if _, err := c.Export(ctx, scope); err == nil {
		t.Fatal("accepted wrong digest")
	}
	core.answer(200, "", "null")
	if _, err := c.Status(ctx); err == nil {
		t.Fatal("accepted null status")
	}
	core.answer(200, "", "{}")
	if _, err := c.Preview(ctx, scope, doc); err == nil {
		t.Fatal("accepted missing summary")
	}
	if _, err := c.Apply(ctx, req); err == nil {
		t.Fatal("accepted missing apply result")
	}
}

func TestConnectSyncTimeoutsAndRetries(t *testing.T) {
	for _, op := range []string{"apply", "export", "preview", "ack-export", "reset-group"} {
		path := connectSyncPath + op
		if Timeout("POST", path) != 30*time.Second || retries("POST", path) != (op == "preview") {
			t.Fatal(op)
		}
	}
	path := connectSyncPath + "status?group_id=0123456789abcdef0123456789abcdef"
	if Timeout("GET", path) != 8*time.Second || !retries("GET", path) {
		t.Fatal("status")
	}
}

func TestConnectCanonicalDocumentRoundTrip(t *testing.T) {
	core := newFakeCore(t)
	c := ConnectSync{Caller: core, GroupID: strings.Repeat("b", 32)}
	document := json.RawMessage(`{ "version":3, "device_id": "test<&>", "revision":4, "generated_at":"2026-01-01T00:00:00Z", "entities":{} }`)
	canonical, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(canonical)
	digest := hex.EncodeToString(sum[:])
	body, err := json.Marshal(contract.ConnectSyncExport{GroupID: c.GroupID, ExportID: c.GroupID, Revision: 4, DocumentJSON: document, ContentDigest: digest})
	if err != nil {
		t.Fatal(err)
	}
	core.answer(200, "", string(body))
	export, err := c.Export(t.Context(), contract.SyncScope{})
	if err != nil || string(export.DocumentJSON) != string(canonical) {
		t.Fatal("canonical export", err)
	}
	response, _ := json.Marshal(contract.ConnectSyncApplyResult{Applied: true, RemoteRevision: 4, LocalRevision: 4, Conflicts: []contract.SyncConflictNotice{}})
	core.answer(200, "", string(response))
	req := contract.ConnectSyncApplyRequest{GroupID: c.GroupID, ExpectedDigest: digest, RemoteRevision: 4, SourceTag: "peer", DocumentJSON: document}
	if _, err := c.Apply(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	calls := core.seen()
	var received contract.ConnectSyncApplyRequest
	if len(calls) != 1 || json.Unmarshal([]byte(calls[0].body), &received) != nil || string(received.DocumentJSON) != string(canonical) {
		t.Fatal("nested JSON changed the approved bytes")
	}
}

func TestConnectExportEnvelopeLimit(t *testing.T) {
	core := newFakeCore(t)
	const gid = "0123456789abcdef0123456789abcdef"
	c := ConnectSync{Caller: core, GroupID: gid}
	const prefix = `{"version":3,"device_id":"device","revision":1,"generated_at":"2026-01-01T00:00:00Z","entities":{"service":{"test":"`
	const suffix = `"}}}`
	for _, size := range []int{8 << 20, (8 << 20) + 1} {
		doc := json.RawMessage(prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix)
		sum := sha256.Sum256(doc)
		res, err := json.Marshal(contract.ConnectSyncExport{GroupID: gid, ExportID: gid, Revision: 1, DocumentJSON: doc, ContentDigest: hex.EncodeToString(sum[:])})
		if err != nil {
			t.Fatal(err)
		}
		core.answer(200, "", string(res))
		got, err := c.Export(t.Context(), contract.SyncScope{})
		if size == 8<<20 && (err != nil || len(got.DocumentJSON) != size) || size > 8<<20 && err == nil {
			t.Fatalf("unexpected result for %d document bytes: %v", size, err)
		}
	}
}
