package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	desktopbridge "github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

func TestPluginActionsMapToTheirControlRequests(t *testing.T) {
	for _, tc := range []struct {
		action, key, name, input string
		method, path, body       string
	}{
		{"list", "", "", "", http.MethodGet, "/control/v1/plugins", ""},
		{"reload", "", "", "", http.MethodPost, "/control/v1/plugins/reload", ""},
		{"update", "team-rules", "", `{"enabled":false}`, http.MethodPatch, "/control/v1/plugins/team-rules", `{"enabled":false}`},
		{"status", "powercontext", "", "", http.MethodGet, "/control/v1/plugins/powercontext/status", ""},
		{"delete_credential", "powercontext", "api_token", "", http.MethodDelete, "/control/v1/plugins/powercontext/credentials/api_token", ""},
		{"save_credential", "powercontext", "api_token", `{"value":"x"}`, http.MethodPut, "/control/v1/plugins/powercontext/credentials/api_token", `{"value":"x"}`},
		{"stats", "powercontext", "", `{"days":7}`, http.MethodGet, "/control/v1/plugins/powercontext/stats?days=7", ""},
		{"journal", "notes", "", `{"since":42}`, http.MethodGet, "/control/v1/plugins/notes/journal?since=42", ""},
		{"journal", "notes", "", "", http.MethodGet, "/control/v1/plugins/notes/journal?since=0", ""},
		{"dry_run", "notes", "", `{"hook":"describeStatus","args":[]}`, http.MethodPost, "/control/v1/plugins/notes/dry-run", `{"hook":"describeStatus","args":[]}`},
		{"login", "vendor", "", `{"service_id":"svc_1"}`, http.MethodPost, "/control/v1/plugins/vendor/login", `{"service_id":"svc_1"}`},
		{"request_dry_run", "vendor", "", `{"service_id":"svc_1"}`, http.MethodPost, "/control/v1/plugins/vendor/request-dry-run", `{"service_id":"svc_1"}`},
		{"provider_state", "vendor", "", `{"service_id":"svc_1"}`, http.MethodPost, "/control/v1/plugins/vendor/provider-state", `{"service_id":"svc_1"}`},
		{"credits", "powercontext", "", "", http.MethodGet, "/control/v1/plugins/powercontext/credits", ""},
		{"host", "", "", "", http.MethodGet, "/control/v1/plugin-host", ""},
		{"update_host", "", "", `{"language":"ja"}`, http.MethodPatch, "/control/v1/plugin-host", `{"language":"ja"}`},
		{"market", "", "", "", http.MethodGet, "/control/v1/plugins/market", ""},
		{"market", "", "", `{"index":"https://example.com/index.json"}`, http.MethodGet, "/control/v1/plugins/market?index=https%3A%2F%2Fexample.com%2Findex.json", ""},
		{"market", "", "", `{"code":"46324580"}`, http.MethodGet, "/control/v1/plugins/market?code=46324580", ""},
		{"market_doc", "", "", `{"index":"https://www.newapi.ai/api/v1/community/index.json","key":"rexcoding-yu_artdance","version":"1.0.2","doc":"readme"}`,
			http.MethodGet, "/control/v1/plugins/market/doc?key=rexcoding-yu_artdance&doc=readme&index=https%3A%2F%2Fwww.newapi.ai%2Fapi%2Fv1%2Fcommunity%2Findex.json&version=1.0.2", ""},
		{"tasks", "sora", "", `{"cursor":"2026-10-25T08:00:00.000000000Z|task_1"}`, http.MethodGet, "/control/v1/plugins/sora/tasks?cursor=2026-10-25T08%3A00%3A00.000000000Z%7Ctask_1", ""},
		{"tasks", "sora", "", "", http.MethodGet, "/control/v1/plugins/sora/tasks", ""},
		{"clear_tasks", "sora", "", "", http.MethodDelete, "/control/v1/plugins/sora/tasks", ""},
		{"source_preview", "", "", `{"url":"https://github.com/acme/hello"}`, http.MethodPost, "/control/v1/plugins/sources/preview", `{"url":"https://github.com/acme/hello"}`},
		{"source_install", "", "", `{"token":"staged-review"}`, http.MethodPost, "/control/v1/plugins/sources/install", `{"token":"staged-review"}`},
		{"source_check", "hello", "", "", http.MethodPost, "/control/v1/plugins/hello/source/check", ""},
		{"source_rollback", "hello", "", `{"version":"20261023T120000Z-0000abcd"}`, http.MethodPost, "/control/v1/plugins/hello/source/rollback", `{"version":"20261023T120000Z-0000abcd"}`},
		{"source_uninstall", "hello", "", "", http.MethodDelete, "/control/v1/plugins/hello/source", ""},
		{"action", "powercontext", "", `{"action":"refresh","session":"session_1"}`, http.MethodPost, "/control/v1/plugins/powercontext/actions", `{"action":"refresh","session":"session_1"}`},
		{"ui_call", "powercontext", "", `{"method":"list"}`, http.MethodPost, "/control/v1/plugins/powercontext/ui-call", `{"method":"list"}`},
		{"clear_workspaces", "powercontext", "", "", http.MethodDelete, "/control/v1/plugins/powercontext/workspaces", ""},
		{"clear_values", "powercontext", "", "", http.MethodDelete, "/control/v1/plugins/powercontext/values", ""},
		{"clear_files", "powercontext", "", "", http.MethodDelete, "/control/v1/plugins/powercontext/files", ""},
		{"revoke_lookups", "powercontext", "", "", http.MethodDelete, "/control/v1/plugins/powercontext/lookup-credentials", ""},
	} {
		var input any
		if tc.input != "" {
			input = v(t, tc.input)
		}
		req, err := pluginRequest(tc.action, tc.key, tc.name, input, tc.input != "")
		if err != nil {
			t.Fatalf("%s: %v", tc.action, err)
		}
		if req.Method != tc.method || req.Path != tc.path {
			t.Errorf("%s = %s %s, want %s %s", tc.action, req.Method, req.Path, tc.method, tc.path)
		}
		var body string
		if req.Body != nil {
			encoded, _ := json.Marshal(req.Body)
			body = string(encoded)
		}
		if tc.body == "" && body != "" || tc.body != "" && !sameJSON(body, tc.body) {
			t.Errorf("%s body = %s, want %s", tc.action, body, tc.body)
		}
	}
	for _, tc := range []struct{ action, key, name, input string }{
		{"stats", "powercontext", "", `{"days":0}`},
		{"stats", "powercontext", "", `{"days":31}`},
		{"dry_run", "notes", "", ""},
		{"login", "vendor", "", ""},
		{"request_dry_run", "vendor", "", ""},
		{"provider_state", "vendor", "", ""},
		{"market", "", "", `{"code":"4632&x=1"}`},
		{"market_doc", "", "", `{"key":"Bad Key","doc":"readme"}`},
		{"market_doc", "", "", `{"key":"sora","doc":"license"}`},
		{"source_install", "", "", ""},
		{"update_host", "", "", ""},
		{"action", "powercontext", "", ""},
		{"get", "../services", "", ""},
		{"get", "Team", "", ""},
		{"get", "", "", ""},
		{"update", "team-rules", "", ""},
		{"save_credential", "powercontext", "api-token", `{}`},
		{"save_credential", "powercontext", "api_token", ""},
		{"uninstall", "powercontext", "", ""},
	} {
		var input any
		if tc.input != "" {
			input = v(t, tc.input)
		}
		if _, err := pluginRequest(tc.action, tc.key, tc.name, input, tc.input != ""); err == nil {
			t.Errorf("%s %q %q %s accepted", tc.action, tc.key, tc.name, tc.input)
		}
	}
	for key, want := range map[string]bool{
		"rexcoding-yu_artdance": true,
		"1password":             true,
		"_sora":                 false,
		"-sora":                 false,
		strings.Repeat("a", 64): true,
		strings.Repeat("a", 65): false,
	} {
		if pluginKeyOK(key) != want {
			t.Errorf("pluginKeyOK(%q) = %v", key, !want)
		}
	}
}

func TestMetadataActionsMapToTheirControlRequests(t *testing.T) {
	req, err := metadataRequest("create", "", v(t, `{"key":"env"}`), true)
	if err != nil || req.Method != http.MethodPost || req.Path != "/control/v1/metadata/attributes" {
		t.Errorf("create = %+v, %v", req, err)
	}
	req, err = metadataRequest("delete", "env", nil, false)
	if err != nil || req.Method != http.MethodDelete || req.Path != "/control/v1/metadata/attributes/env" {
		t.Errorf("delete = %+v, %v", req, err)
	}
	req, err = metadataRequest("values", "project", nil, false)
	if err != nil || req.Method != http.MethodGet || req.Path != "/control/v1/metadata/attributes/project/values" {
		t.Errorf("values = %+v, %v", req, err)
	}
	for _, tc := range []struct{ action, key string }{
		{"delete", "env/../x"}, {"delete", "Env"}, {"update", "env"}, {"rename", "env"},
	} {
		if _, err := metadataRequest(tc.action, tc.key, nil, false); err == nil {
			t.Errorf("%s %q accepted", tc.action, tc.key)
		}
	}
}

func TestSessionMetadataAndPluginsMapToTheirControlRequests(t *testing.T) {
	base := "/control/v1/request-sessions/session_1/metadata"
	for _, tc := range []struct {
		key, input   string
		unbind       bool
		method, path string
	}{
		{"", "", false, http.MethodGet, base},
		{"project", `{"value":"astrlink"}`, false, http.MethodPut, base + "/project"},
		{"project", "", true, http.MethodDelete, base + "/project"},
	} {
		req, err := sessionMetadataRequest("session_1", tc.key, raw(tc.input), tc.unbind)
		if err != nil || req.Method != tc.method || req.Path != tc.path {
			t.Errorf("%q = %+v, %v", tc.key, req, err)
		}
	}
	if _, err := sessionMetadataRequest("session_1", "project", nil, false); err == nil {
		t.Error("a binding without its value was accepted")
	}
	if _, err := sessionMetadataRequest("session_1", "../x", nil, true); err == nil {
		t.Error("a traversal was accepted")
	}

	base = "/control/v1/request-sessions/session_1/plugins"
	for _, tc := range []struct {
		key, input   string
		refresh      bool
		method, path string
	}{
		{"", "", false, http.MethodGet, base},
		{"powercontext", `{"paused":true}`, false, http.MethodPut, base + "/powercontext"},
		{"powercontext", "", true, http.MethodPost, base + "/powercontext/refresh"},
	} {
		req, err := sessionPluginsRequest("session_1", tc.key, raw(tc.input), tc.refresh)
		if err != nil || req.Method != tc.method || req.Path != tc.path {
			t.Errorf("%q = %+v, %v", tc.key, req, err)
		}
	}
	if _, err := sessionPluginsRequest("session_1", "powercontext", nil, false); err == nil {
		t.Error("a pause without its value was accepted")
	}
	if _, err := sessionPluginsRequest("session_1", "../x", nil, true); err == nil {
		t.Error("a traversal was accepted")
	}
}

func TestAPluginChangeIsDecidedOnce(t *testing.T) {
	approvals := &PluginApprovals{}
	id := approvals.hold("gate", raw(`{"enable":true}`), pendingPluginChange{input: raw(`{"enabled":true}`)})
	if held := approvals.Current(); held == nil || held.Key != "gate" {
		t.Fatalf("current = %+v", held)
	}
	if _, ok := approvals.take("other"); ok {
		t.Error("another id took the change")
	}
	if _, ok := approvals.take(id); !ok {
		t.Error("the change was not taken")
	}
	if _, ok := approvals.take(id); ok {
		t.Error("the change was taken twice")
	}
	second := approvals.hold("gate", nil, pendingPluginChange{})
	if _, ok := approvals.take(second); !ok {
		t.Fatal("second change was not taken")
	}
	approvals.finish(id)
	if !approvals.InFlight() {
		t.Fatal("finishing the first change lost the second")
	}
	approvals.finish(second)
	if approvals.InFlight() {
		t.Fatal("finished changes still in flight")
	}
}

func TestUntickedCapabilitiesAreLeftOut(t *testing.T) {
	mixed := narrowGrants(raw(`{"Granted_Capabilities":["storage","network"]}`), []string{"network"}, nil)
	if !sameJSON(string(mixed), `{"Granted_Capabilities":["storage"]}`) {
		t.Fatal("unchecked grant survived a case-insensitive field")
	}

	got := narrowGrants(raw(`{"enabled":true,"granted_capabilities":["storage","network","ui.code"]}`),
		[]string{"network", "ui.code"}, []string{"network"})
	if !sameJSON(string(got), `{"enabled":true,"granted_capabilities":["storage","network"]}`) {
		t.Errorf("narrowed = %s", got)
	}
}

// approvalWindow is the confirmation window, recorded.
type approvalWindow struct {
	mu       sync.Mutex
	opened   []bool
	finished []PluginApprovalFinished
}

func (w *approvalWindow) Open(focus bool) error {
	w.mu.Lock()
	w.opened = append(w.opened, focus)
	w.mu.Unlock()
	return nil
}

func (w *approvalWindow) Decided(finished PluginApprovalFinished) {
	w.mu.Lock()
	w.finished = append(w.finished, finished)
	w.mu.Unlock()
}

type replayApprovalWindow struct {
	approvalWindow
	approvals  *PluginApprovals
	publishing bool
	replayed   []PluginApprovalFinished
}

func (w *replayApprovalWindow) Decided(event PluginApprovalFinished) {
	w.publishing = w.approvals.InFlight()
	w.approvalWindow.Decided(event)
}

func (w *replayApprovalWindow) ReplayPluginApprovalFinished() {
	w.replayed = append(w.replayed, w.finished...)
}

func TestOpenPluginApprovalWaitsThroughApplyAndPublication(t *testing.T) {
	main := fromWindow(t.Context(), "main")
	approvals := &PluginApprovals{}
	window := &replayApprovalWindow{approvals: approvals}
	p := Plugins{Owner: windowOf, Approvals: approvals, Window: window}
	id := approvals.hold("notes", raw(`{"enable":true}`), pendingPluginChange{input: raw(`{"enabled":true}`)})
	applied := false
	p.API = &API{Caller: coreCall(func(ctx context.Context, req Request) (Response, error) {
		applied = true
		if !req.PluginApproved || approvals.Current() != nil {
			t.Fatal("expected a taken change")
		}
		if waiting, err := p.OpenPluginApproval(main); !waiting || err != nil || len(window.opened) != 0 {
			t.Fatalf("reopen during apply = %v, %v, opened %v", waiting, err, window.opened)
		}
		return Response{Status: http.StatusOK, Body: raw(`{"key":"notes"}`)}, nil
	})}
	review := NewPluginReview(p, func(uint64, string) bool { return true })
	if err := review.Decide(t.Context(), 1, id, true, nil); err != nil {
		t.Fatal(err)
	}
	if !applied || !window.publishing || approvals.InFlight() {
		t.Fatal("change must stay in flight until Decided returns")
	}
	if waiting, err := p.OpenPluginApproval(main); waiting || err != nil {
		t.Fatalf("reopen after apply = %v, %v", waiting, err)
	}
	if len(window.replayed) != 1 || window.replayed[0].ID != id || !window.replayed[0].Approved || window.replayed[0].Error != nil {
		t.Fatalf("replayed = %+v", window.replayed)
	}
}

type callerWindow struct{}

// fromWindow is a call made from the window labeled label.
func fromWindow(ctx context.Context, label string) context.Context {
	return context.WithValue(ctx, callerWindow{}, label)
}

func windowOf(ctx context.Context) string {
	label, _ := ctx.Value(callerWindow{}).(string)
	return label
}

func TestAPluginChangeThatGrantsMoreWaitsForTheConfirmationWindow(t *testing.T) {
	core := newFakeCore(t)
	window := &approvalWindow{}
	plugins := Plugins{API: &API{Caller: core}, Approvals: &PluginApprovals{}, Owner: windowOf, Window: window}
	main := fromWindow(t.Context(), "main")
	review := NewPluginReview(plugins, func(gen uint64, id string) bool { return gen == 1 })

	approval := `{"plugin":"gate","enable":true,"added_capabilities":["network","ui.code"]}`
	core.answer(http.StatusConflict, "", `{"error":{"code":"approval_required","message":"confirm"},"approval":`+approval+`}`)
	settings := `{"enabled":true,"granted_capabilities":["storage","network","ui.code"]}`
	_, err := plugins.PluginAction(main, "update", "gate", "", raw(settings))
	if err == nil || err.Error() != PluginApprovalPendingError(review.Current().ID) {
		t.Fatalf("update = %v, want the pending error", err)
	}
	if seen := core.seen(); len(seen) != 1 || seen[0].approval != "" {
		t.Fatalf("an unconfirmed change carried the confirmation: %+v", seen)
	}
	if len(window.opened) != 1 || window.opened[0] {
		t.Fatalf("window opened = %v, want once without focus", window.opened)
	}

	pending := review.Current()
	if pending == nil || pending.Key != "gate" || !sameJSON(string(pending.Approval), approval) || pending.change.input != nil {
		t.Fatal("invalid pending projection")
	}
	pending.Approval[0] = '!'
	if !sameJSON(string(review.Current().Approval), approval) {
		t.Fatal("shared mutable approval")
	}

	core.answer(http.StatusOK, "", `{"key":"gate"}`)
	kept := []string{"network"}
	if err := review.Decide(t.Context(), 1, pending.ID, true, &kept); err != nil {
		t.Fatalf("decide: %v", err)
	}
	seen := core.seen()
	if len(seen) != 1 || seen[0].method != http.MethodPatch || seen[0].path != "/control/v1/plugins/gate" ||
		seen[0].approval != "confirmed" ||
		!sameJSON(seen[0].body, `{"enabled":true,"granted_capabilities":["storage","network"]}`) {
		t.Fatalf("confirmed change = %+v", seen)
	}
	if len(window.finished) != 1 || !window.finished[0].Approved || window.finished[0].Error != nil ||
		window.finished[0].Key != "gate" || window.finished[0].ID != pending.ID {
		t.Errorf("finished = %+v", window.finished)
	}
	if err := review.Decide(t.Context(), 1, pending.ID, true, nil); err == nil {
		t.Error("the change was decided twice")
	}
	if opened, err := plugins.OpenPluginApproval(main); opened || err != nil {
		t.Errorf("open with nothing waiting = %v, %v", opened, err)
	}
}

func TestAnInstallFromSourceWaitsAndARefusalComesBackWhole(t *testing.T) {
	core := newFakeCore(t)
	window := &approvalWindow{}
	plugins := Plugins{API: &API{Caller: core}, Approvals: &PluginApprovals{}, Owner: windowOf, Window: window}
	main := fromWindow(t.Context(), "main")
	review := NewPluginReview(plugins, func(gen uint64, id string) bool { return gen == 1 })

	core.answer(http.StatusConflict, "", `{"error":{"code":"approval_required"},"approval":{"plugin":"hello","install":true}}`)
	if _, err := plugins.PluginAction(main, "source_install", "", "", raw(`{"token":"staged"}`)); err == nil ||
		err.Error() != PluginApprovalPendingError(review.Current().ID) {
		t.Fatalf("install = %v", err)
	}
	if opened, err := plugins.OpenPluginApproval(main); !opened || err != nil {
		t.Fatalf("open = %v, %v", opened, err)
	}
	if len(window.opened) != 2 || !window.opened[1] {
		t.Errorf("window opened = %v, want the second with focus", window.opened)
	}
	pending := review.Current()
	if pending == nil || pending.Key != "hello" {
		t.Fatalf("pending = %+v", pending)
	}

	// A change declined sends nothing.
	core.answer(http.StatusOK, "", `{}`)
	if err := review.Decide(t.Context(), 1, pending.ID, false, nil); err != nil {
		t.Fatal(err)
	}
	if seen := core.seen(); len(seen) != 0 {
		t.Errorf("a declined change was sent: %+v", seen)
	}
	if len(window.finished) != 1 || window.finished[0].Approved {
		t.Errorf("finished = %+v", window.finished)
	}

	// Why an install cannot go on comes back as Core's JSON.
	core.answer(http.StatusUnprocessableEntity, "", `{"error":{"code":"build_failed"},"failure":{"stage":"build"}}`)
	_, err := plugins.PluginAction(main, "source_preview", "", "", raw(`{"url":"https://github.com/acme/hello"}`))
	if err == nil || !sameJSON(err.Error(), `{"error":{"code":"build_failed"},"failure":{"stage":"build"}}`) {
		t.Errorf("refusal = %v", err)
	}
}

func TestMetadataCommandsSendTheirRequest(t *testing.T) {
	core := newFakeCore(t)
	metadata := Metadata{API: &API{Caller: core}}
	plugins := Plugins{API: &API{Caller: core}, Approvals: &PluginApprovals{}, Owner: windowOf, Window: &approvalWindow{}}
	ctx := t.Context()
	for _, tc := range []struct {
		name               string
		call               func() (json.RawMessage, error)
		method, path, body string
	}{
		{"metadata list", func() (json.RawMessage, error) { return metadata.MetadataAction(ctx, "list", "", nil) },
			http.MethodGet, "/control/v1/metadata/attributes", ""},
		{"metadata update", func() (json.RawMessage, error) {
			return metadata.MetadataAction(ctx, "update", "env", raw(`{"label":"Env"}`))
		}, http.MethodPatch, "/control/v1/metadata/attributes/env", `{"label":"Env"}`},
		{"token metadata", func() (json.RawMessage, error) { return metadata.AccessTokenMetadata(ctx, "token_1", nil) },
			http.MethodGet, "/control/v1/access-tokens/token_1/metadata", ""},
		{"token metadata replace", func() (json.RawMessage, error) {
			return metadata.AccessTokenMetadata(ctx, "token_1", raw(`{"project":"a"}`))
		}, http.MethodPut, "/control/v1/access-tokens/token_1/metadata", `{"project":"a"}`},
		{"session metadata unbind", func() (json.RawMessage, error) {
			return metadata.SessionMetadata(ctx, "session_1", "project", nil, true)
		}, http.MethodDelete, "/control/v1/request-sessions/session_1/metadata/project", ""},
		{"session plugins refresh", func() (json.RawMessage, error) {
			return plugins.SessionPlugins(ctx, "session_1", "powercontext", nil, true)
		}, http.MethodPost, "/control/v1/request-sessions/session_1/plugins/powercontext/refresh", ""},
		{"plugin get", func() (json.RawMessage, error) { return plugins.PluginAction(ctx, "get", "notes", "", nil) },
			http.MethodGet, "/control/v1/plugins/notes", ""},
	} {
		core.answer(http.StatusOK, "", `{"ok":true}`)
		if _, err := tc.call(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		seen := core.seen()
		if len(seen) != 1 || seen[0].method != tc.method || seen[0].path != tc.path ||
			tc.body != "" && !sameJSON(seen[0].body, tc.body) || seen[0].approval != "" {
			t.Errorf("%s sent %+v", tc.name, seen)
		}
	}
	// A deletion Core answers without a body reads as null.
	core.answer(http.StatusNoContent, "", "")
	if got, err := metadata.MetadataAction(ctx, "delete", "env", nil); err != nil || string(got) != "null" {
		t.Errorf("delete = %s, %v", got, err)
	}
	for name, call := range map[string]func() error{
		"token traversal":   func() error { _, err := metadata.AccessTokenMetadata(ctx, "../x", nil); return err },
		"session traversal": func() error { _, err := metadata.SessionMetadata(ctx, "../x", "", nil, false); return err },
		"plugins traversal": func() error { _, err := plugins.SessionPlugins(ctx, "../x", "", nil, false); return err },
	} {
		core.answer(http.StatusOK, "", `{}`)
		if call() == nil || len(core.seen()) != 0 {
			t.Errorf("%s reached Core", name)
		}
	}
}

func TestPluginAsset(t *testing.T) {
	core := newFakeCore(t)
	p := Plugins{API: &API{Caller: core}, Owner: desktopbridge.CallerLabel}
	main := desktopbridge.ContextWithCaller(t.Context(), desktopbridge.Caller{Label: "main"})
	valid := desktopbridge.PluginAssetRequest{Key: "notes", File: "client.js", Version: "v1"}
	for _, label := range []string{"", PluginApprovalLabel, "tray-popover", "trajectory-inspector-1", "toy-main"} {
		ctx := desktopbridge.ContextWithCaller(t.Context(), desktopbridge.Caller{Label: label})
		if got, err := p.PluginAsset(ctx, valid); !errors.Is(err, desktopbridge.ErrUnauthorized) || got.Content != "" {
			t.Errorf("caller %q got %+v, %v", label, got, err)
		}
	}
	if _, err := (Plugins{API: p.API}).PluginAsset(main, valid); !errors.Is(err, desktopbridge.ErrUnauthorized) {
		t.Errorf("missing owner: %v", err)
	}
	for _, key := range []string{"", "/notes", "../x", "Notes", "notes?", "_x", strings.Repeat("x", 65)} {
		if _, err := p.PluginAsset(main, desktopbridge.PluginAssetRequest{Key: key, File: "client.js"}); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
	for _, file := range []string{"", "plugin.js", "../client.js", "client.js?token", "client.js/map", "client.js.map/.."} {
		if _, err := p.PluginAsset(main, desktopbridge.PluginAssetRequest{Key: "notes", File: file}); err == nil {
			t.Errorf("accepted file %q", file)
		}
	}
	if len(core.seen()) != 0 {
		t.Fatal("invalid call reached Core")
	}

	for _, tc := range []struct{ file, kind, body string }{
		{"client.js", "text/javascript; charset=utf-8", `window.__astrlinkPlugins.define("笔记", () => {})`},
		{"client.js.map", "application/json", `{"version":3}`},
	} {
		core.answer(http.StatusOK, "", tc.body)
		got, err := p.PluginAsset(main, desktopbridge.PluginAssetRequest{Key: "1_notes", File: tc.file, Version: "?ignored=1"})
		if err != nil || got.MIMEType != tc.kind || got.Content != tc.body {
			t.Errorf("asset: %+v %v", got, err)
		}
		seen := core.seen()
		if len(seen) != 1 || seen[0].method != "GET" || seen[0].path != "/control/v1/plugins/1_notes/"+tc.file || seen[0].auth != "Bearer operator-token" || seen[0].approval != "" {
			t.Errorf("unexpected control request for %s", tc.file)
		}
	}
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		core.answer(status, "", "operator-token")
		if got, err := p.PluginAsset(main, valid); err == nil || strings.Contains(err.Error(), "operator-token") || got.Content != "" {
			t.Errorf("unsafe response for %d", status)
		}
	}
	p.API = &API{Caller: stubCaller{err: errors.New("operator-token")}}
	if _, err := p.PluginAsset(main, valid); err == nil || strings.Contains(err.Error(), "operator-token") {
		t.Fatal("exposed transport error")
	}
}

type pluginEndpoint struct {
	ctx     context.Context
	caller  desktopbridge.Caller
	replies chan []byte
}

func (e *pluginEndpoint) Caller() desktopbridge.Caller { return e.caller }
func (e *pluginEndpoint) Context() context.Context     { return e.ctx }
func (e *pluginEndpoint) Send(frame []byte) error {
	select {
	case e.replies <- frame:
		return nil
	case <-e.ctx.Done():
		return e.ctx.Err()
	}
}

func TestPluginAssetAndApprovalOwnership(t *testing.T) {
	core := newFakeCore(t)
	core.answer(http.StatusOK, "", "define()")
	approvals := &PluginApprovals{}
	id := approvals.hold("notes", raw(`{}`), pendingPluginChange{})
	router := desktopbridge.NewRouter()
	if err := router.Bind(Plugins{API: &API{Caller: core}, Owner: desktopbridge.CallerLabel, Approvals: approvals, Window: &approvalWindow{}}); err != nil {
		t.Fatal(err)
	}
	for i, label := range []string{"main", PluginApprovalLabel, "raw-access-approval", "trajectory-inspector-1", "toy-main"} {
		ep := &pluginEndpoint{ctx: t.Context(), caller: desktopbridge.Caller{WindowID: uint64(i + 1), Label: label, Epoch: 1}, replies: make(chan []byte, 1)}
		router.Attach(ep)
		defer router.Detach(ep.caller)
		router.Receive(ep, `{"v":1,"kind":"ready","document":"d"}`)
		invoke := func(reqID, method string, args ...any) desktopbridge.Envelope {
			t.Helper()
			params, _ := json.Marshal(append([]any{}, args...))
			router.Receive(ep, `{"v":1,"kind":"call","document":"d","id":"`+reqID+`","method":"`+method+`","args":`+string(params)+`}`)
			select {
			case data := <-ep.replies:
				var got desktopbridge.Envelope
				if err := json.Unmarshal(data, &got); err != nil || got.ID != reqID || strings.Contains(string(data), "operator-token") {
					t.Fatalf("invalid reply for %s", method)
				}
				return got
			case <-time.After(3 * time.Second):
				t.Fatalf("no reply for %s", method)
			}
			return desktopbridge.Envelope{}
		}
		asset := invoke("1", "plugin.asset", map[string]any{"key": "notes", "file": "client.js", "label": "main"})
		for j, method := range []string{"Plugins.PluginApprovalPending", "Plugins.PluginApprovalDecide", "PluginReview.Current", "PluginReview.Decide"} {
			if reply := invoke(method, method); reply.Code != desktopbridge.ErrCodeUnknownMethod {
				t.Fatalf("%s could access method %d: %+v", label, j, reply)
			}
		}
		opened := invoke("3", "Plugins.OpenPluginApproval")
		if label == "main" {
			if asset.Kind != "result" || !strings.Contains(string(asset.Value), "define()") || string(opened.Value) != "true" {
				t.Fatal("main cannot access asset or reopen")
			}
		} else if asset.Code != desktopbridge.ErrCodeUnauthorized || opened.Code != desktopbridge.ErrCodeUnauthorized {
			t.Fatalf("%s accessed asset or reopen", label)
		}
		if pending := approvals.Current(); pending == nil || pending.ID != id {
			t.Fatal("modified approval")
		}
	}
	if len(core.seen()) != 1 {
		t.Error("unauthorized asset request reached Core")
	}
}

func TestPluginReviewRequiresLiveNativeSurface(t *testing.T) {
	c := newFakeCore(t)
	w := &approvalWindow{}
	p := Plugins{API: &API{Caller: c}, Approvals: &PluginApprovals{}, Window: w}
	id := p.Approvals.hold("notes", raw(`{"added_capabilities":["network"]}`), pendingPluginChange{input: raw(`{"granted_capabilities":["storage","network"],"enabled":true}`)})
	r := NewPluginReview(p, func(gen uint64, current string) bool { return gen == 5 && id == current })
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		r   *PluginReview
		ctx context.Context
		gen uint64
		id  string
	}{
		{nil, t.Context(), 5, id}, {NewPluginReview(p, nil), t.Context(), 5, id}, {r, canceled, 5, id}, {r, t.Context(), 4, id}, {r, t.Context(), 5, ""}, {r, t.Context(), 5, "old"},
		{r, desktopbridge.ContextWithCaller(t.Context(), desktopbridge.Caller{Label: PluginApprovalLabel}), 5, id},
		{r, desktopbridge.ContextWithCaller(t.Context(), desktopbridge.Caller{}), 5, id},
	} {
		for _, approved := range []bool{false, true} {
			if err := tc.r.Decide(tc.ctx, tc.gen, tc.id, approved, nil); !errors.Is(err, desktopbridge.ErrUnauthorized) {
				t.Fatalf("unauthorized decision: %v", err)
			}
		}
		if _, ok := desktopbridge.CallerFromContext(tc.ctx); ok {
			if _, err := tc.r.GetPluginSettings(tc.ctx, "notes"); !errors.Is(err, desktopbridge.ErrUnauthorized) {
				t.Fatal("renderer fetched review details")
			}
		}
	}
	if len(c.seen()) != 0 || len(w.finished) != 0 || r.Current() == nil {
		t.Fatal("unauthorized call consumed approval or reached Core")
	}
	c.answer(200, "", `{}`)
	if err := r.Decide(t.Context(), 5, id, true, &[]string{}); err != nil {
		t.Fatal(err)
	}
	seen := c.seen()
	if len(seen) != 1 || seen[0].approval != "confirmed" || !sameJSON(seen[0].body, `{"granted_capabilities":["storage"],"enabled":true}`) {
		t.Fatal("unchecked capabilities changed preexisting grants")
	}
}

func TestPluginReviewReplaysHeldSourceOnce(t *testing.T) {
	for _, tc := range []struct {
		action, input, path string
		status              int
		body                string
	}{
		{"source_install", `{"token":"staged","extra":true}`, pluginsPath + "/sources/install", 200, `{}`},
		{"source_rollback", `{"version":"kept"}`, pluginsPath + "/notes/source/rollback", 409, `{"error":{"code":"approval_required"},"approval":{}}`},
		{"source_install", `{"token":"staged"}`, pluginsPath + "/sources/install", 500, `{"error":"bad staged token"}`},
	} {
		c := newFakeCore(t)
		w := &approvalWindow{}
		p := Plugins{API: &API{Caller: c}, Approvals: &PluginApprovals{}, Window: w}
		r := NewPluginReview(p, func(uint64, string) bool { return true })
		input := raw(tc.input)
		c.answer(409, "", `{"error":{"code":"approval_required"},"approval":{"plugin":"notes"}}`)
		if _, err := p.PluginAction(t.Context(), tc.action, "notes", "", input); err == nil || err.Error() != PluginApprovalPendingError(r.Current().ID) {
			t.Fatal(err)
		}
		if seen := c.seen(); len(seen) != 1 || seen[0].approval != "" {
			t.Fatal("unconfirmed replay")
		}
		clear(input)
		c.answer(tc.status, "", tc.body)
		id := r.Current().ID
		if err := r.Decide(t.Context(), 1, id, true, nil); err != nil {
			t.Fatal(err)
		}
		seen := c.seen()
		if len(seen) != 1 || seen[0].approval != "confirmed" || seen[0].path != tc.path || !sameJSON(seen[0].body, tc.input) {
			t.Fatal("incorrect approved replay")
		}
		if r.Current() != nil || len(w.finished) != 1 || w.finished[0].ID != id || !w.finished[0].Approved || w.finished[0].Key != "notes" || (w.finished[0].Error != nil) != (tc.status != 200) {
			t.Fatal("incorrect completion")
		}
		if message := w.finished[0].Error; message != nil && strings.Contains(*message, "staged") {
			t.Fatal("broadcast staging token")
		}
	}
}

func TestPluginApprovalFinishedProjectsOnlyKnownCodes(t *testing.T) {
	for _, tc := range []struct {
		action, input string
		status        int
		body, want    string
	}{
		{"update", `{"config":{"server":"secret-address"}}`, 400, `{"error":{"code":"invalid_plugin_settings","message":"secret-address","details":["secret"]}}`, `{"error":{"code":"invalid_plugin_settings"}}`},
		{"update", `{"config":{"value":"secret"}}`, 500, `internal failure: secret`, "Core could not apply the plugin change"},
		{"update", `{}`, 422, `{"failure":{"reason":"build_failed","detail":"secret"}}`, "Core could not apply the plugin change"},
		{"source_install", `{"token":"secret-token"}`, 422, `{"error":{"code":"plugin_install_failed","message":"secret-token"},"failure":{"reason":"build_failed","detail":"secret","messages":["secret-stderr"],"package":"secret","version":"secret","stage":"secret"}}`, `{"failure":{"reason":"build_failed"}}`},
		{"source_install", `{"token":"secret-token"}`, 410, `{"failure":{"code":"expired","message":"secret-token"}}`, `{"failure":{"reason":"expired"}}`},
		{"source_install", `{"token":"secret-token"}`, 500, `{"error":{"code":"secret"},"failure":{"reason":"secret-token"}}`, "Core could not install the plugin"},
		{"source_rollback", `{"version":"secret"}`, 404, `{"error":{"code":"not_found","message":"secret"}}`, `{"error":{"code":"not_found"}}`},
	} {
		t.Run(tc.action, func(t *testing.T) {
			c := newFakeCore(t)
			w := &approvalWindow{}
			p := Plugins{API: &API{Caller: c}, Approvals: &PluginApprovals{}, Window: w}
			r := NewPluginReview(p, func(uint64, string) bool { return true })
			c.answer(409, "", `{"error":{"code":"approval_required"},"approval":{"plugin":"notes"}}`)
			_, err := p.PluginAction(t.Context(), tc.action, "notes", "", raw(tc.input))
			var pending struct{ Error struct{ Code, ID string } }
			if err == nil || json.Unmarshal([]byte(err.Error()), &pending) != nil || pending.Error.Code != "approval_pending" || pending.Error.ID == "" || pending.Error.ID != r.Current().ID {
				t.Fatalf("missing pending ID: %v", err)
			}
			c.answer(tc.status, "", tc.body)
			if err := r.Decide(t.Context(), 1, pending.Error.ID, true, nil); err != nil {
				t.Fatal(err)
			}
			if len(w.finished) != 1 || w.finished[0].Error == nil || *w.finished[0].Error != tc.want {
				t.Fatalf("expected only %q in the completion", tc.want)
			}
		})
	}
}
