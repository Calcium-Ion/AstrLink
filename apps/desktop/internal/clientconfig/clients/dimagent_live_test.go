package clients

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

// Stand in for the daemon on its own SQLite connection. The client is
// allowed to inspect the DB, but every mutation must appear on this wire.
type dimRPCFixture struct {
	bytes.Buffer
	t            *testing.T
	db           *sql.DB
	calls        []string
	reject       string
	incompatible bool
}

func (f *dimRPCFixture) SetDeadline(time.Time) error { return nil }
func (f *dimRPCFixture) Close() error                { return nil }

func (f *dimRPCFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *dimRPCFixture) Write(b []byte) (int, error) {
	f.t.Helper()
	var request struct {
		JSONRPC, Method string
		ID              int
		Params          json.RawMessage
	}
	if err := json.Unmarshal(b, &request); err != nil || request.JSONRPC != "2.0" {
		f.t.Fatal("invalid request", err)
	}
	f.calls = append(f.calls, request.Method)
	response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
	var params struct {
		ProviderID, ModelID string
		ExpectedVersion     int64
	}
	if err := json.Unmarshal(request.Params, &params); err != nil {
		f.t.Fatal(err)
	}
	id := params.ProviderID
	if f.reject == request.Method {
		f.reject = ""
		response["error"] = map[string]any{"code": -32001, "message": "private diagnostic " + token}
	} else {
		switch request.Method {
		case "hello":
			methods := []string{"provider.create", "provider.select", "provider.selection", "provider.delete"}
			if f.incompatible {
				methods = methods[:2]
			}
			response["result"] = map[string]any{"protocolVersion": 3, "features": methods, "daemonProfile": map[string]string{"kind": "product"}}
		case "provider.selection":
			var pid, model string
			var version int64
			var sel any
			err := f.db.QueryRow("SELECT provider_id,model_id,version FROM provider_selections WHERE scope='global'").Scan(&pid, &model, &version)
			if err == nil {
				sel = map[string]any{"provider_id": pid, "model_id": model, "version": version}
			} else if err != sql.ErrNoRows {
				f.t.Fatal(err)
			}
			response["result"] = map[string]any{"selection": sel}
		case "provider.create":
			if !slices.ContainsFunc(dimAgentRoutes, func(r dimAgentRoute) bool { return r.uuid == id }) {
				f.t.Fatal("non-UUID provider")
			}
			raw := string(request.Params)
			f.exec(`INSERT INTO providers VALUES(?,1,json_object('kind','custom','version',1,
    'displayName',json_extract(?2,'$.displayName'),'credentialAuthority','static',
    'baseUrl',json_extract(?2,'$.connection.baseUrl'),'network',json('{}'),
    'remoteModels',json('false'),'definitionFingerprint',NULL,
    'headers',json_extract(?2,'$.connection.headers'),'enabled',json('true'),
    'auth',json_extract(?2,'$.connection.auth'),'credential',json_extract(?2,'$.connection.credential.value'),
    'driverKind',json_extract(?2,'$.connection.driverKind')))`, id, raw)
			f.exec(`INSERT INTO provider_models SELECT ?,json_extract(value,'$.modelId'),'default',key,
    json_set(value,'$.metadata',json('{"capabilityOverrideFields":["contextWindow","maxOutputTokens"]}'))
    FROM json_each(?,'$.models')`, id, raw)
			response["result"] = map[string]any{"providerId": id, "version": 1}
		case "provider.select":
			if params.ExpectedVersion != dimAgentQuery[int64](f.t, f.db, `SELECT coalesce(max(version),0) FROM provider_selections WHERE scope='global'`) {
				f.t.Fatal("selection version not checked")
			}
			f.exec("INSERT OR REPLACE INTO provider_selections VALUES('global',?,?,?)", params.ExpectedVersion+1, id, params.ModelID)
			response["result"] = map[string]any{"provider_id": id, "model_id": params.ModelID, "version": params.ExpectedVersion + 1}
		case "provider.delete":
			if params.ExpectedVersion != dimAgentQuery[int64](f.t, f.db, "SELECT version FROM providers WHERE provider_id=?", id) {
				f.t.Fatal("provider version not checked")
			}
			for _, table := range []string{"provider_selections", "provider_models", "providers"} {
				f.exec("DELETE FROM "+table+" WHERE provider_id=?", id)
			}
			response["result"] = struct{}{}
		default:
			f.t.Fatal("unexpected method", request.Method)
		}
	}
	if err := json.NewEncoder(&f.Buffer).Encode(response); err != nil {
		f.t.Fatal(err)
	}
	return len(b), nil
}

func TestDimAgentLiveSetupAndRestore(t *testing.T) {
	_, path, db := dimAgentFixture(t, "rust")
	rpc := &dimRPCFixture{t: t, db: db}
	rpc.exec("INSERT INTO provider_selections VALUES('global',7,'other','original')")
	before := dimAgentSaved(t, path)
	desired := dimAgentDesired(t, "rust")
	if err := dimAgentWriteLive(rpc, path, before, desired); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rpc.calls, []string{"hello", "provider.selection", "provider.create", "provider.select", "provider.selection"}) || !reflect.DeepEqual(dimAgentSaved(t, path), desired) {
		t.Fatal("live setup", rpc.calls)
	}
	if got := dimAgentQuery[string](t, db, "SELECT provider_id FROM provider_selections"); got != dimAgentRoutes[0].uuid {
		t.Fatal(got)
	}
	if dimAgentQuery[string](t, db, "SELECT json_type(entry,'$.capabilities.contextWindow') FROM provider_models") != "integer" {
		t.Fatal("numeric limits serialized as text")
	}
	changed := dimAgentDesired(t, "rust")
	dimAgentProviders(changed)["local-chat"].(map[string]any)["baseUrl"] = "http://127.0.0.1:37488/v1"
	rpc.calls = nil
	if err := dimAgentWriteLive(rpc, path, desired, changed); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rpc.calls, "provider.create") || !reflect.DeepEqual(dimAgentSaved(t, path), changed) {
		t.Fatal("endpoint change lost the selected models")
	}
	if err := dimAgentWriteLive(rpc, path, changed, before); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dimAgentSaved(t, path), before) {
		t.Fatal("did not restore previous selection")
	}
}

func TestDimAgentLiveRejectAndCompensate(t *testing.T) {
	_, path, db := dimAgentFixture(t, "rust")
	rpc := &dimRPCFixture{t: t, db: db, reject: "provider.select"}
	empty := map[string]any{}
	desired := dimAgentDesired(t, "rust")
	err := dimAgentWriteLive(rpc, path, empty, desired)
	if !errors.Is(err, errDimAgentLiveChange) || strings.Contains(err.Error(), token) || !slices.Contains(rpc.calls, "provider.delete") || len(dimAgentSaved(t, path)) != 0 {
		t.Fatal("partial creation or raw diagnostic", err)
	}
	if err := dimAgentWriteLive(rpc, path, empty, desired); err != nil {
		t.Fatal(err)
	}
	changed := dimAgentDesired(t, "rust")
	dimAgentProviders(changed)["local-chat"].(map[string]any)["credential"] = otherToken
	rpc.reject = "provider.create"
	if err := dimAgentWriteLive(rpc, path, desired, changed); err != errDimAgentLiveChange || !reflect.DeepEqual(dimAgentSaved(t, path), desired) {
		t.Fatal("failed replacement lost previous provider", err)
	}
	rpc.exec("INSERT INTO provider_selections VALUES('workspace:project',1,?,'gpt-route')", dimAgentRoutes[0].uuid)
	rpc.calls = nil
	if err := dimAgentWriteLive(rpc, path, desired, empty); err == nil || slices.Contains(rpc.calls, "provider.delete") {
		t.Fatal("deleted workspace-bound provider")
	}
	rpc.calls = nil
	if err := dimAgentWriteLive(rpc, path, changed, empty); err != errDimAgentChanged || slices.Contains(rpc.calls, "provider.delete") {
		t.Fatal("accepted stale snapshot")
	}
}

func TestDimAgentNoWriteOnUnavailableDaemon(t *testing.T) {
	_, path, db := dimAgentFixture(t, "nightly")
	rpc := &dimRPCFixture{t: t, db: db, incompatible: true}
	desired := dimAgentDesired(t, "nightly")
	if err := dimAgentWriteLive(rpc, path, map[string]any{}, desired); err != errDimAgentDaemon || !slices.Equal(rpc.calls, []string{"hello"}) {
		t.Fatal(err, rpc.calls)
	}
	writeFile(t, path+".lock", "")
	lease, err := dimAgentOffline(path)
	if err != nil || lease == nil {
		t.Fatal("no lease", err)
	}
	defer lease.Close()
	next := format.Encode(desired)
	if err := dimAgentWrite(path, nil, &next); err != errDimAgentDaemon {
		t.Fatal("bypassed database lease", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), "daemon.sock"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := dimAgentWrite(path, nil, &next); err != errDimAgentDaemon {
			t.Fatal("accepted invalid socket", err)
		}
	}
	if len(dimAgentSaved(t, path)) != 0 {
		t.Fatal("unexpected offline fallback")
	}
}

func TestDimAgentLiveRecognizesLegacyProviderWithoutDuplicatingIt(t *testing.T) {
	_, path, db := dimAgentFixture(t, "rust")
	rpc := &dimRPCFixture{t: t, db: db}
	route := dimAgentRoutes[0]
	desired := dimAgentDesired(t, "rust")
	raw := format.Encode(desired)
	if err := dimAgentWrite(path, nil, &raw); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"providers", "provider_models", "provider_selections"} {
		rpc.exec("UPDATE "+table+" SET provider_id=? WHERE provider_id=?", route.id, route.uuid)
	}
	if !reflect.DeepEqual(dimAgentSaved(t, path), desired) {
		t.Fatal("lost legacy provider")
	}
	if err := dimAgentWriteLive(rpc, path, desired, desired); err != nil || slices.Contains(rpc.calls, "provider.delete") {
		t.Fatal("rewrote unchanged legacy provider", err)
	}
	updated := dimAgentDesired(t, "rust")
	dimAgentProviders(updated)[route.id].(map[string]any)["credential"] = otherToken
	if err := dimAgentWriteLive(rpc, path, desired, updated); err != nil {
		t.Fatal(err)
	}
	if dimAgentQuery[int](t, db, "SELECT count(*) FROM providers") != 1 || dimAgentQuery[string](t, db, "SELECT provider_id FROM provider_selections") != route.uuid {
		t.Fatal("duplicate or orphaned legacy provider")
	}
	// The next offline operation must address the daemon's physical ID.
	raw = format.Encode(updated)
	if err := dimAgentWrite(path, &raw, nil); err != nil || len(dimAgentSaved(t, path)) != 0 {
		t.Fatal("offline removal", err)
	}
}
