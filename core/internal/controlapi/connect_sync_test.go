package controlapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	syncengine "github.com/QuantumNous/astrlink/core/internal/sync"
)

type connectConsole struct{}

func (connectConsole) EndOtherSessions(*http.Request) {}

func TestConnectSyncHostOnly(t *testing.T) {
	deps := Dependencies{Admission: drain.New(nil), ControlToken: testControlToken, ObserverToken: testObserverToken}
	h, err := newHandler(contract.VersionResponse{}, deps)
	if err != nil {
		t.Fatal(err)
	}
	deps.ConsoleSessions = connectConsole{}
	server, err := newHandler(contract.VersionResponse{}, deps)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{ConnectSyncStatusPath, ConnectSyncScopePath, ConnectSyncExportPath, ConnectSyncAckPath, ConnectSyncResetPath, ConnectSyncPreviewPath, ConnectSyncApplyPath} {
		method := "POST"
		if path == ConnectSyncStatusPath {
			method = "GET"
		}
		call := func(h *Handler, set func(*http.Request), want int) {
			t.Helper()
			r := httptest.NewRequest(method, path, nil)
			r.Header.Set("Content-Type", "application/json")
			if set != nil {
				set(r)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != want {
				t.Fatalf("%s %s: want %d got %d", method, path, want, w.Code)
			}
		}
		call(h, nil, 401)
		for _, caller := range roleCallers {
			want := 403
			if caller.name == "operator token" {
				want = 503
			} // admitted, no engine
			call(h, caller.set, want)
			call(server, caller.set, 403)
		}
		w := controlRequest(t, h, "PUT", path, "application/json", "{}", "")
		if w.Code != 405 || w.Header().Get("Allow") != method {
			t.Fatal(path, w.Code)
		}
		if method == "POST" {
			if w := controlRequest(t, h, method, path, "text/plain", "{}", ""); w.Code != 415 {
				t.Fatal(path, w.Code)
			}
		}
	}
}

func TestConnectSyncIPC(t *testing.T) {
	ctx := t.Context()
	gate := drain.New(nil)
	store, err := openControlTestStore(t, ctx, filepath.Join(t.TempDir(), "device.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	engine, err := syncengine.New(syncengine.Dependencies{Store: store, Admission: gate})
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(contract.VersionResponse{}, Dependencies{ControlToken: testControlToken, Admission: gate, ConnectSync: engine})
	if err != nil {
		t.Fatal(err)
	}
	call := func(path string, req any, status int, out any) *httptest.ResponseRecorder {
		t.Helper()
		method := "POST"
		var data []byte
		switch value := req.(type) {
		case nil:
			method = "GET"
		case string:
			data = []byte(value)
		default:
			var err error
			data, err = json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
		}
		w := controlRequest(t, h, method, path, "application/json", string(data), "")
		if w.Code != status {
			t.Fatalf("%s status=%d want %d", path, w.Code, status)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	for _, bad := range []string{`{}`, `null`, `{"scope":null}`, `{"scope":{"pricing":true}}`, `{"scope":{}} {}`, `{"scope":{},"api_key":"hidden-key"}`} {
		call(ConnectSyncScopePath, bad, 400, nil)
		w := call(ConnectSyncExportPath, bad, 400, nil)
		if strings.Contains(w.Body.String(), "hidden-key") {
			t.Fatal("error echoed secret")
		}
	}
	const gid = "0123456789abcdef0123456789abcdef"
	for _, bad := range []string{"null", "{}", `{"pricing":true}`, `{"unknown":true}`, "{} {}"} {
		path := ConnectSyncStatusPath + "?group_id=" + gid + "&scope=" + url.QueryEscape(bad)
		if bad == "{}" {
			path += "&scope=%7B%7D"
		}
		call(path, nil, 400, nil)
	}
	call(ConnectSyncStatusPath+"?group_id="+gid+"&scope="+url.QueryEscape(`{"services":true}`), nil, 200, nil)
	scope := contract.DefaultSyncConfig().Scope
	changeScope := contract.ConnectSyncScopeRequest{GroupID: gid, Scope: contract.SyncScope{Services: true}}
	call(ConnectSyncScopePath, changeScope, 204, nil)
	if cfg, err := engine.Config(ctx); err != nil || cfg.Scope != scope {
		t.Fatal("scope change altered a non-Connect configuration", err)
	}
	var export contract.ConnectSyncExport
	call(ConnectSyncExportPath, contract.ConnectSyncExportRequest{GroupID: gid, Scope: scope}, 200, &export)
	if export.Revision == 0 || len(export.DocumentJSON) == 0 || len(export.ContentDigest) != 64 {
		t.Fatal("incomplete export")
	}
	ack := contract.ConnectSyncAckRequest{GroupID: gid, ExportID: export.ExportID, ContentDigest: export.ContentDigest, Scope: scope, Revision: export.Revision}
	call(ConnectSyncAckPath, ack, 204, nil)
	call(ConnectSyncAckPath, ack, 204, nil)
	var preview contract.ConnectSyncPreview
	w := call(ConnectSyncPreviewPath, contract.ConnectSyncPreviewRequest{GroupID: gid, Scope: scope, DocumentJSON: export.DocumentJSON}, 200, &preview)
	if preview.Summary != (contract.ConnectSyncDiffSummary{}) || strings.Contains(w.Body.String(), "document_json") {
		t.Fatal("unexpected preview")
	}
	req := contract.ConnectSyncApplyRequest{GroupID: gid, Scope: scope, DocumentJSON: export.DocumentJSON, RemoteRevision: export.Revision, SourceTag: "mesh"}
	call(ConnectSyncApplyPath, req, 409, nil)
	req.ExpectedDigest = export.ContentDigest
	req.ConfirmationMode = true
	call(ConnectSyncApplyPath, req, 400, nil)
	req.ExpectedApprovalDigest = strings.Repeat("f", 64)
	var stale errorEnvelope
	call(ConnectSyncApplyPath, req, 409, &stale)
	if stale.Error.Code != "approval_stale" {
		t.Fatal(stale)
	}
	req.ExpectedApprovalDigest = preview.ApprovalDigest
	var applied contract.ConnectSyncApplyResult
	call(ConnectSyncApplyPath, req, 200, &applied)
	var status contract.ConnectSyncStatus
	call(ConnectSyncStatusPath+"?group_id="+gid, nil, 200, &status)
	if !applied.Applied || status.LastAppliedRevision != req.RemoteRevision || status.PendingChanges != 0 {
		t.Fatal(applied, status)
	}
	call(ConnectSyncStatusPath, nil, 400, nil)
	next := "0123456789abcdef0123456789abcdee"
	var mismatch errorEnvelope
	call(ConnectSyncScopePath, contract.ConnectSyncScopeRequest{GroupID: next, Scope: changeScope.Scope}, 409, nil)
	call(ConnectSyncStatusPath+"?group_id="+next, nil, 409, &mismatch)
	if mismatch.Error.Code != "group_mismatch" {
		t.Fatal(mismatch)
	}
	for _, bad := range []string{`{}`, `{"clear":false}`, `{"clear":"true"}`, `{"clear":true,"group_id":""}`, `{"clear":true,"previous_group_id":""}`, `{"clear":true,"unknown":true}`, `{"clear":true,"group_id":null}`, `{"clear":true,"previous_group_id":null}`} {
		call(ConnectSyncResetPath, bad, 400, nil)
	}
	call(ConnectSyncStatusPath+"?group_id="+next, nil, 409, nil)
	call(ConnectSyncResetPath, contract.ConnectSyncResetRequest{PreviousGroupID: gid, GroupID: next}, 204, nil)
	call(ConnectSyncStatusPath+"?group_id="+next, nil, 200, &status)
	call(ConnectSyncResetPath, map[string]string{"previous_group_id": next}, 400, nil)
	call(ConnectSyncResetPath, contract.ConnectSyncResetRequest{PreviousGroupID: gid}, 409, nil)
	call(ConnectSyncResetPath, contract.ConnectSyncResetRequest{PreviousGroupID: next}, 204, nil)
	call(ConnectSyncResetPath, contract.ConnectSyncResetRequest{PreviousGroupID: next}, 204, nil)
	call(ConnectSyncStatusPath+"?group_id="+gid, nil, 200, &status)
	call(ConnectSyncResetPath, contract.ConnectSyncResetRequest{GroupID: next}, 204, nil)
	call(ConnectSyncStatusPath+"?group_id="+gid, nil, 409, nil)
	for range 2 {
		call(ConnectSyncResetPath, contract.ConnectSyncClearRequest{Clear: true}, 204, nil)
	}
	call(ConnectSyncStatusPath+"?group_id="+gid, nil, 200, &status)
	cfg := contract.DefaultSyncConfig()
	cfg.Enabled = true
	cfg.Remote.Kind = contract.SyncRemoteConnect
	cfg.DeviceName = "local"
	if err := engine.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	call(ConnectSyncScopePath, changeScope, 204, nil)
	if saved, err := engine.Config(ctx); err != nil || saved.Scope != changeScope.Scope || saved.DeviceName != cfg.DeviceName || !saved.Enabled {
		t.Fatal("scope edit did not preserve Connect configuration", err)
	}
	call(ConnectSyncExportPath, contract.ConnectSyncExportRequest{GroupID: next, Scope: scope}, 400, nil)
	call(ConnectSyncScopePath, contract.ConnectSyncScopeRequest{GroupID: gid, Scope: scope}, 204, nil)
	call(ConnectSyncStatusPath+"?group_id="+gid+"&scope="+url.QueryEscape(`{"services":true,"credentials":true}`), nil, 200, nil)
	lease, err := (drain.Coordinator{Gate: gate}).AcquireDrainLease(ctx, time.Minute, 0)
	if err != nil || lease.Decision != contract.DrainAcquired {
		t.Fatal(lease, err)
	}
	defer gate.ReleaseDrainLease(lease.Status.LeaseID)
	var failure errorEnvelope
	call(ConnectSyncResetPath, contract.ConnectSyncClearRequest{Clear: true}, 503, nil)
	call(ConnectSyncScopePath, changeScope, 503, nil)
	w = call(ConnectSyncApplyPath, req, 503, &failure)
	if w.Header().Get("Retry-After") == "" || !failure.Error.Retryable || failure.Error.Code != "gateway_draining" {
		t.Fatal(failure)
	}
}

func TestConnectSyncDocumentAndEnvelopeLimits(t *testing.T) {
	ctx := t.Context()
	gate := drain.New(nil)
	store, err := openControlTestStore(t, ctx, filepath.Join(t.TempDir(), "device.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine, err := syncengine.New(syncengine.Dependencies{Store: store, Admission: gate})
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(contract.VersionResponse{}, Dependencies{ControlToken: testControlToken, Admission: gate, ConnectSync: engine})
	if err != nil {
		t.Fatal(err)
	}
	const gid = "0123456789abcdef0123456789abcdef"
	scope := contract.DefaultSyncConfig().Scope
	export, err := engine.ExportForConnect(ctx, gid, scope)
	if err != nil {
		t.Fatal(err)
	}
	// Padding inside the object counts toward the raw document limit but
	// leaves the original canonical digest and approval intact.
	call := func(path string, req any, status int) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(export.DocumentJSON)
		body := strings.Replace(string(b), doc, "{"+strings.Repeat(" ", (8<<20)-len(doc))+doc[1:], 1)
		post := func(data string, want int) *httptest.ResponseRecorder {
			t.Helper()
			w := controlRequest(t, h, http.MethodPost, path, "application/json", data, "")
			if w.Code != want {
				t.Fatalf("%s, body bytes %d: status %d, want %d", path, len(data), w.Code, want)
			}
			return w
		}
		post(strings.Replace(body, `"document_json":{`, `"document_json":{ `, 1), 400)
		post(body+strings.Repeat(" ", 64<<10), 400)
		return post(body, status)
	}
	call(ConnectSyncAckPath, contract.ConnectSyncAckRequest{GroupID: gid, ExportID: export.ExportID, Scope: scope, Revision: export.Revision, ContentDigest: export.ContentDigest, DocumentJSON: export.DocumentJSON}, 204)
	w := call(ConnectSyncPreviewPath, contract.ConnectSyncPreviewRequest{GroupID: gid, Scope: scope, DocumentJSON: export.DocumentJSON}, 200)
	var preview contract.ConnectSyncPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	call(ConnectSyncApplyPath, contract.ConnectSyncApplyRequest{GroupID: gid, Scope: scope, DocumentJSON: export.DocumentJSON, RemoteRevision: export.Revision, SourceTag: "mesh", ExpectedDigest: export.ContentDigest, ConfirmationMode: true, ExpectedApprovalDigest: preview.ApprovalDigest}, 200)
}
