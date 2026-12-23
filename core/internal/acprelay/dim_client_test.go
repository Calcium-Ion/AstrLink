package acprelay

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"

	"github.com/QuantumNous/astrlink/core/contract"
)

const dimInit = `{"agentInfo":{"name":"dimcode","version":"0.6.0-beta.0"},"agentCapabilities":{"providers":{}}}`
const dimOptions = `{"sessionId":"s","configOptions":[{"type":"select","id":"model","category":"model","currentValue":"m","options":[{"value":"m"}]},{"type":"select","id":"effort","category":"thought_level","currentValue":"high","options":[{"value":"high"},{"value":"low"}]}]}`
const dimList = `{"providers":[{"providerId":"local-chat","current":{"apiType":"openai","baseUrl":"` + fixtureGateway + `/v1"}}]}`

func dimFixture(t *testing.T) *clientHook {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(filepath.Join(home, "dim"), "acp")
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home}
	_, hook := configureClient(cmd, "dimagent", fixtureGateway, nil)
	if hook == nil || hook.single || hook.dim == nil {
		t.Fatal("missing Dim hook")
	}
	t.Cleanup(hook.close)
	path := hook.dim.databasePath("0.6.0-beta.0")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE providers(provider_id TEXT PRIMARY KEY,record TEXT);
		CREATE TABLE provider_models(provider_id TEXT,model_id TEXT);
		INSERT INTO provider_models VALUES('local-chat','m');
		CREATE TABLE timeline_events(session_id TEXT,branch_id TEXT,kind TEXT,sequence INTEGER,body TEXT);
		INSERT INTO providers VALUES('local-chat','{"driverKind":"openai-compatible","baseUrl":"` + fixtureGateway + `/v1","auth":{"type":"api_key","headerName":"Authorization","prefix":"Bearer "},"credentialAuthority":"static","credential":"test-secret","enabled":true,"headers":{"X-Extra":"keep"}}');
		INSERT INTO timeline_events VALUES('s','main','context/configured',1,'{"record":{"event":{"data":{"settings":{"providerId":"local-chat","modelId":"m"}}}}}');
		INSERT INTO timeline_events VALUES('s','main','context/configured',2,'{"record":{"event":{"data":{"settings":{"providerId":"ephemeral","modelId":"m","metadata":{"scopedRouteProvider":"local-chat","startup":{"connection":{"baseUrl":"` + fixtureGateway + `/v1","headerNames":["authorization","x-extra","x-astrlink-acp-call-id","x-astrlink-acp-call-proof"]}}}}}}}}');
		INSERT INTO timeline_events VALUES('s','main','input/message',3,'{}');
	`)
	if err != nil {
		t.Fatal(err)
	}
	return hook
}

type dimInput func(message)

func (send dimInput) Write(raw []byte) (int, error) {
	var m message
	if err := json.Unmarshal(raw, &m); err != nil {
		return 0, err
	}
	send(m)
	return len(raw), nil
}

func dimReply(m message, result string) frame {
	reply := message{Version: "2.0", ID: m.ID, Result: json.RawMessage(result)}
	raw, _ := json.Marshal(reply)
	return frame{m: reply, raw: raw}
}

func dimFailure(m message, code string) frame {
	raw := fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32001,"data":{"nativeAppError":%q}}}`, m.ID, code)
	var reply message
	_ = json.Unmarshal(raw, &reply)
	return frame{m: reply, raw: raw}
}

func TestDimReusedSession(t *testing.T) {
	h := dimFixture(t)
	r := emptyRelay(t)
	c := &connection{relay: r, hook: h, hello: hello{Mode: "stdio", Agent: "dimagent"}}
	agent := make(chan frame, 3)
	var visible bytes.Buffer
	var routes []dimRoute
	var changes []string
	conflict := true
	send := dimInput(func(m message) {
		switch m.Method {
		case "providers/list":
			agent <- frame{m: message{Method: "session/update"}, raw: []byte("progress")}
			agent <- dimReply(m, dimList)
		case "providers/set":
			var route dimRoute
			if err := json.Unmarshal(m.Params, &route); err != nil {
				t.Fatal(err)
			}
			routes = append(routes, route)
			agent <- dimReply(m, "{}")
		case "session/set_config_option":
			if ojson.GetBytes(m.Params, "sessionId").Str != "s" {
				t.Fatal("wrong session")
			}
			key := ojson.GetBytes(m.Params, "configId").Str
			changes = append(changes, key+"="+ojson.GetBytes(m.Params, "value").Str)
			switch {
			case conflict:
				conflict = false
				agent <- dimFailure(m, "provider_route_conflict")
			case key == "model":
				agent <- dimReply(m, strings.Replace(dimOptions, `"currentValue":"high"`, `"currentValue":"low"`, 1))
			default:
				agent <- dimReply(m, dimOptions)
			}
		default:
			t.Fatalf("unexpected private request %s", m.Method)
		}
	})
	receive := h.bindDim(t.Context(), send, agent, func(f frame) error { _, err := visible.Write(f.raw); return err })
	for _, setup := range []struct{ method, result string }{{"initialize", dimInit}, {"session/new", dimOptions}} {
		m := message{ID: json.RawMessage("1"), Method: setup.method}
		if h.beforeSend(m) != nil || receive(dimReply(m, setup.result)) != nil {
			t.Fatal("setup failed")
		}
	}
	visible.Reset()
	prompt := message{ID: json.RawMessage("2"), Method: "session/prompt", Params: json.RawMessage(`{"sessionId":"s","prompt":[{"type":"text","text":"same"}]}`)}
	var previous callTag
	for range 2 {
		turn := r.addTurn(c, "2", "s", "", "same")
		if err := h.beforeSend(prompt); err != nil {
			t.Fatal(err)
		}
		if len(routes) != 2 || visible.String() != "progress" {
			t.Fatal("missing restoration or control frame exposed to editor")
		}
		for _, route := range routes {
			if route.ProviderID != "local-chat" || route.Headers["Authorization"] != "Bearer test-secret" || route.Headers["X-Extra"] != "keep" {
				t.Fatal("lost original connection settings")
			}
		}
		tag := callTag{routes[0].Headers[contract.ACPCallIDHeader], routes[0].Headers[contract.ACPCallProofHeader]}
		if tag.ID != turn.ID || previous.ID == tag.ID || previous.Proof == tag.Proof || !r.ValidACPCall(tag.ID, tag.Proof) || len(routes[1].Headers) != 2 {
			t.Fatal("bad per-turn ID or inherited headers")
		}
		previous = tag
		r.finish(turn, "completed")
		if r.ValidACPCall(tag.ID, tag.Proof) {
			t.Fatal("stale proof")
		}
		visible.Reset()
		routes = nil
	}
	if !slices.Equal(changes, []string{"model=m", "model=m", "effort=high", "model=m", "effort=high"}) {
		t.Fatalf("unexpected configuration changes %v", changes)
	}
	changes = nil
	fork := message{ID: json.RawMessage("3"), Method: "session/fork", Params: json.RawMessage(`{"sessionId":"s"}`)}
	if h.beforeSend(fork) != nil || len(routes) != 0 || !slices.Equal(changes, []string{"model=m", "effort=high"}) || h.dim.sessions["s"].tagged {
		t.Fatal("source did not return to the untagged connection before fork")
	}
}

func TestDimRecoversOnlyExpiredBinding(t *testing.T) {
	h := dimFixture(t)
	agent := make(chan frame, 1)
	var methods []string
	var delivered int
	setup := message{Version: "2.0", ID: json.RawMessage("17"), Method: "session/resume", Params: json.RawMessage(`{"sessionId":"s","cwd":"/workspace"}`)}
	send := dimInput(func(m message) {
		methods = append(methods, m.Method)
		switch m.Method {
		case "providers/list":
			agent <- dimReply(m, dimList)
		case "session/set_config_option":
			agent <- dimReply(m, dimOptions)
		case "session/resume":
			if string(m.ID) != "17" || !bytes.Equal(m.Params, setup.Params) {
				t.Fatal("changed resume")
			}
		default:
			t.Fatal(m.Method)
		}
	})
	receive := h.bindDim(t.Context(), send, agent, func(frame) error { delivered++; return nil })
	h.dim.initialized(json.RawMessage(dimInit))
	if h.beforeSend(setup) != nil || receive(dimFailure(setup, "provider_route_unavailable")) != nil || delivered != 0 || !slices.Equal(methods, []string{"providers/list", "session/set_config_option", "session/resume"}) {
		t.Fatal("expired binding not restored")
	}
	if receive(dimFailure(setup, "provider_route_unavailable")) != nil || delivered != 1 || len(methods) != 3 {
		t.Fatal("repeated failed resume")
	}
}

func TestDimUnverifiedProviderIsUntouched(t *testing.T) {
	h := dimFixture(t)
	d := h.dim
	d.initialized(json.RawMessage(dimInit))
	var list struct{ Providers []dimProvider }
	if err := json.Unmarshal([]byte(dimList), &list); err != nil {
		t.Fatal(err)
	}
	p := list.Providers[0]
	for _, field := range []string{"id", "host", "path", "protocol", "duplicate"} {
		item := p
		var providers []dimProvider
		switch field {
		case "id":
			item.ProviderID = "external"
		case "host":
			item.Current.BaseURL = "https://other.invalid/v1"
		case "path":
			item.Current.BaseURL = fixtureGateway + "/other"
		case "protocol":
			item.Current.APIType = "anthropic"
		case "duplicate":
			providers = append(providers, p)
		}
		if _, model := d.route(t.Context(), "s", append(providers, item), false); model != "" {
			t.Errorf("accepted mismatched %s", field)
		}
	}
	for _, init := range []string{`{"agentInfo":{"name":"dimcode","version":"0.5.50"},"agentCapabilities":{}}`, strings.Replace(dimInit, "dimcode", "different", 1)} {
		d.initialized(json.RawMessage(init))
		if d.path != "" {
			t.Fatal("enabled without Rust provider capability")
		}
	}
	d.initialized(json.RawMessage(dimInit))
	if h.beforeSend(message{Method: "providers/set"}) != nil || d.path != "" {
		t.Fatal("overrode editor route")
	}
}

func TestDimLaunchAndDiscovery(t *testing.T) {
	for _, name := range dimCommands {
		locate := func(command string) string {
			if command == name {
				return filepath.Join("bin", name)
			}
			return ""
		}
		route := Route{Managed: true, ClientID: "dimagent"}
		launch, ok := route.resolve(locate, nil)
		if !ok || launch.Command != locate(name) || !slices.Equal(launch.Args, []string{"acp"}) {
			t.Fatal(name)
		}
		if !slices.ContainsFunc(discover(locate, newAdapterStore(t.TempDir())), func(c Candidate) bool {
			return c.ID == "dimagent" && c.Available && c.ClientCommand == name && c.Path == locate(name)
		}) {
			t.Fatalf("not discovered: %s", name)
		}
	}
	if dimCommand(func(name string) string { return name }) != "dim" {
		t.Fatal("changed preferred installation")
	}
	home := t.TempDir()
	d := dimClient{home: home}
	for version, dir := range map[string]string{"0.6.0-beta.0": ".dimcode", "0.1.0-alpha.39": ".dimcode-alpha", "0.1.0-nightly.5": ".dimcode-nightly"} {
		if d.databasePath(version) != filepath.Join(home, dir, "rust", "dimcode.sqlite") {
			t.Fatal(version)
		}
	}
	cmd := exec.Command("node", filepath.Join(home, "dimcode.mjs"), "acp")
	cmd.Env = []string{"DIMCODE_HOME=" + home}
	tag := launchTag("run", nil)
	if got, h := configureClient(cmd, "dimagent", fixtureGateway, tag); h == nil || !h.single || got != tag || h.dim.databasePath("0.6.0-beta.0") != filepath.Join(home, "rust", "dimcode.sqlite") {
		t.Fatal("npm launch with explicit Dim home")
	}
	for _, args := range [][]string{{"acp", "--model-config", "other"}, {"--home", "other", "acp"}, {"acp", "--server", "remote"}} {
		if _, hook := configureClient(exec.Command("dim", args...), "dimagent", fixtureGateway, nil); hook != nil {
			t.Fatal(args)
		}
	}
}

func TestDimPreservesOnlySupportedSettings(t *testing.T) {
	for kind, protocol := range map[string]string{"openai-responses": "openai-responses", "anthropic": "anthropic", "openai-compatible": "openai"} {
		rec := dimRecord{Enabled: true, DriverKind: kind, BaseURL: fixtureGateway, Credential: "test"}
		rec.Auth.Type = "bearer"
		route := dimRoute{APIType: protocol, BaseURL: fixtureGateway}
		if !rec.apply(&route) || route.Headers["Authorization"] != "Bearer test" || !route.canRestore([]string{"authorization"}) || route.canRestore([]string{"x-unrelated"}) {
			t.Fatal("unexpected auth on " + kind)
		}
		for _, headers := range []map[string]string{{"x-astrlink-acp-call-id": "prior"}, {"authorization": "different"}, {"X-Extra": "invalid\r\nheader"}} {
			rec.Headers = headers
			if rec.apply(&route) {
				t.Fatal("accepted conflicting or invalid headers")
			}
		}
		rec.Headers = nil
		rec.CredentialAuthority = "oauth"
		if rec.apply(&route) {
			t.Fatal("replaced non-static auth")
		}
	}
}
