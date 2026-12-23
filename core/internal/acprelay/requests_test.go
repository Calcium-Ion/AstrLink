package acprelay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
)

const fixtureGateway = "http://127.0.0.1:34561"

func fixtureCmd(t *testing.T, files map[string]string, env ...string) *exec.Cmd {
	t.Helper()
	home := t.TempDir()
	for name, content := range files {
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("unused")
	cmd.Env = append([]string{"HOME=" + home, "USERPROFILE=" + home}, env...)
	cmd.Dir = home
	return cmd
}

func TestACPClientHeaders(t *testing.T) {
	tag := launchTag("run", nil)
	for _, tc := range []struct {
		name, client, key string
		files             map[string]string
		env               []string
	}{
		{"claude", "claude", "ANTHROPIC_CUSTOM_HEADERS", map[string]string{".claude/settings.json": `{"env":{"ANTHROPIC_BASE_URL":"http://localhost:34561"}}`}, []string{"ANTHROPIC_CUSTOM_HEADERS=X-Existing: kept"}},
		{"gemini", "gemini", "GEMINI_CLI_CUSTOM_HEADERS", map[string]string{".gemini/.env": "GOOGLE_GEMINI_BASE_URL=" + fixtureGateway + "\n", ".gemini/settings.json": `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`}, []string{"GEMINI_CLI_CUSTOM_HEADERS=X-Existing: kept"}},
		{"codex-bundled", "codex", "CODEX_CONFIG", map[string]string{".codex/config.toml": "model='gpt-5.4'\n[model_providers.astrlink]\nbase_url = '" + fixtureGateway + "/v1'\n"}, []string{`CODEX_CONFIG={"model":"kept"}`}},
		{"opencode", "opencode", "OPENCODE_CONFIG_CONTENT", map[string]string{".config/opencode/opencode.jsonc": `{"provider":{"astrlink":{"options":{"baseURL":"http://localhost:34561/v1",},}},}`}, []string{`OPENCODE_CONFIG_CONTENT={"provider":{"astrlink":{"options":{"headers":{"X-Existing":"kept"}}}}}`}},
		{"opencode-v2", "opencode", "OPENCODE_CONFIG_CONTENT", nil, []string{`OPENCODE_CONFIG_CONTENT={"providers":{"astrlink":{"settings":{"baseURL":"http://localhost:34561/v1"},"headers":{"X-Existing":"kept"}}}}`}},
		{"grok", "grok_build", "GROK_CONFIG", map[string]string{".grok/config.toml": "[model.\"a.b\"]\nbase_url='" + fixtureGateway + "/v1'\n[model.other]\nbase_url='https://external.invalid'\n"}, []string{`GROK_CONFIG={"model":{"a.b":{"extra_headers":{"X-Existing":"kept"}}}}`}},
		{"copilot", "copilot_cli", "COPILOT_PROVIDERS_CONFIG", map[string]string{".copilot/providers.json": `{"providers":[{"baseUrl":"http://127.0.0.1:34561/v1","headers":{"X-Existing":"kept"}},{"baseUrl":"https://external.invalid"}]}`}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := fixtureCmd(t, tc.files, tc.env...)
			id, hook := configureClient(cmd, tc.client, fixtureGateway, tag)
			defer hook.close()
			if id != tag {
				t.Fatal("did not configure launch")
			}
			value := launchEnv(cmd)[tc.key]
			if tc.client == "copilot_cli" {
				b, err := os.ReadFile(value)
				if err != nil {
					t.Fatal(err)
				}
				hook.close()
				if _, err := os.Stat(value); !os.IsNotExist(err) {
					t.Fatal("temporary registry retained")
				}
				value = string(b)
			}
			for _, s := range []string{tag.ID, tag.Proof, contract.ACPCallIDHeader, contract.ACPCallProofHeader, "kept"} {
				if strings.Count(value, s) != 1 {
					t.Fatalf("expected one scoped override for %s", tc.client)
				}
			}
			for name, original := range tc.files {
				raw, err := os.ReadFile(filepath.Join(cmd.Dir, name))
				if err != nil || string(raw) != original {
					t.Fatal("changed permanent settings")
				}
			}
		})
	}
}

func TestACPUnsupportedLaunchIsUnchanged(t *testing.T) {
	for _, client := range []string{"", "custom", "claude", "gemini", "codex", "copilot_cli", "opencode", "grok_build", "cursor", "antigravity", "oi", "dimagent", "deepseek_harness"} {
		cmd := fixtureCmd(t, nil, "ANTHROPIC_BASE_URL=http://127.0.0.1:34562", "GOOGLE_GEMINI_BASE_URL=https://external.invalid", `OPENCODE_CONFIG_CONTENT={"provider":{"astrlink":{"options":{"baseURL":"http://localhost:34561@external.invalid"}}}}`)
		original := strings.Join(cmd.Env, "\n")
		for _, tag := range []*callTag{launchTag("run", nil), nil} {
			if tagged, hook := configureClient(cmd, client, fixtureGateway, tag); tagged != nil || hook != nil || strings.Join(cmd.Env, "\n") != original {
				t.Errorf("changed unsupported %s launch", client)
			}
		}
	}
}

func TestACPCodexLaunchScopesFlagsToGateway(t *testing.T) {
	cmd := fixtureCmd(t, map[string]string{".codex/config.toml": "model='gpt-5.4'\n[model_providers.astrlink]\nbase_url = '" + fixtureGateway + "/v1'\n[model_providers.other]\nbase_url='https://external.invalid'\n"}, "CODEX_PATH=/example/codex")
	tag := launchTag("run", nil)
	got, hook := configureClient(cmd, "codex", fixtureGateway, tag)
	defer hook.close()
	env := launchEnv(cmd)
	b, err := os.ReadFile(env["CODEX_PATH"])
	if err != nil || got != tag || env["ASTRLINK_ACP_ID"] != tag.ID || env["ASTRLINK_ACP_PROOF"] != tag.Proof || env["ASTRLINK_ACP_CODEX"] != "/example/codex" || !strings.Contains(string(b), "model_providers.astrlink.env_http_headers."+contract.ACPCallIDHeader) || strings.Contains(string(b), tag.Proof) || strings.Contains(string(b), "other") {
		t.Fatalf("invalid Codex header binding: %v", err)
	}
}

func TestACPRelayForwardsOnlyLiveID(t *testing.T) {
	cli := localJobs(t)
	r := cli.relay
	var tags []callTag
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tag := callTag{ID: req.Header.Get(contract.ACPCallIDHeader), Proof: req.Header.Get(contract.ACPCallProofHeader)}
		if !r.ValidACPCall(tag.ID, tag.Proof) || r.ValidACPCall(tag.ID, tag.ID) || tag.ID != r.Snapshot().Turns[0].ID {
			t.Error("agent request did not carry the live activity and its proof")
		}
		r.mu.Lock()
		tags = append(tags, tag)
		r.mu.Unlock()
		w.WriteHeader(200)
	}))
	defer server.Close()
	r.UseGatewayAddress(strings.TrimPrefix(server.URL, "http://"))
	home := t.TempDir()
	r.mu.Lock()
	route := r.routes["oi"]
	route.ClientID = "claude"
	route.Env = map[string]string{"CLAUDE_CONFIG_DIR": home, "ANTHROPIC_BASE_URL": server.URL, "ACP_FIXTURE_GATEWAY": server.URL}
	r.routes["oi"] = route
	r.mu.Unlock()
	for range 2 {
		id := cli.start(true)
		if v := cli.must("wait", id); v.Status != "completed" {
			t.Fatalf("launch failed: %+v", v)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(tags) != 2 || tags[0].ID == tags[1].ID || r.ValidACPCall(tags[0].ID, tags[0].Proof) || r.ValidACPCall(tags[1].ID, tags[1].Proof) {
		t.Fatal("same prompt did not get two independently expiring IDs")
	}
}

func TestACPPiSessionHeadersRotate(t *testing.T) {
	cmd := fixtureCmd(t, nil)
	_, hook := configureClient(cmd, "pi", fixtureGateway, nil)
	if hook == nil {
		t.Fatal("missing Pi extension")
	}
	defer hook.close()
	r := emptyRelay(t)
	c := &connection{hello: hello{Mode: "stdio", Agent: "pi"}, relay: r, hook: hook}
	var previous callTag
	for range 2 {
		turn := r.addTurn(c, "1", "same-session", "", "same task")
		data, err := os.ReadFile(hook.sessionPath(turn.session))
		var headers map[string]string
		if err != nil || json.Unmarshal(data, &headers) != nil {
			t.Fatalf("missing headers: %v", err)
		}
		tag := callTag{headers[contract.ACPCallIDHeader], headers[contract.ACPCallProofHeader]}
		if tag.ID != turn.ID || tag.ID == previous.ID || !r.ValidACPCall(tag.ID, tag.Proof) || r.ValidACPCall(previous.ID, previous.Proof) {
			t.Fatal("incorrect binding")
		}
		if node, err := exec.LookPath("node"); err == nil && runtime.GOOS != "windows" {
			script := `import {pathToFileURL} from 'node:url';
const { default: register } = await import(pathToFileURL(process.env.ASTRLINK_ACP_DIR+'/headers.mjs'));
register({on(name,f){
 if (name!=='before_provider_headers') throw Error('wrong hook');
 for(const [baseUrl,id,want] of [['http://localhost:34561/v1','same-session',true],['http://127.0.0.1:34560/v1','same-session',false],['https://external.invalid','same-session',false],['http://127.0.0.1:34561/v1','other',false]]){
  const headers={'X-Existing':'kept'};
  f({headers},{model:{baseUrl},sessionManager:{getSessionId:()=>id}});
  if(headers['X-Existing']!=='kept'||(want?headers['X-AstrLink-ACP-Call-ID']!==process.argv[1]:Object.keys(headers).length!==1)) throw Error('wrong destination');
 }
}});`
			check := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", script, tag.ID)
			check.Env = cmd.Env
			if output, err := check.CombinedOutput(); err != nil {
				t.Fatalf("Pi extension: %s %v", output, err)
			}
		}
		r.finish(turn, "completed")
		if _, err := os.Stat(hook.sessionPath(turn.session)); !os.IsNotExist(err) || r.ValidACPCall(tag.ID, tag.Proof) {
			t.Fatal("stale turn")
		}
		previous = tag
	}
	a := r.addTurn(c, "1", "overlap", "", "first")
	b := r.addTurn(c, "2", "overlap", "", "second")
	if _, err := os.Stat(hook.sessionPath("overlap")); !os.IsNotExist(err) {
		t.Fatal("overlapping prompts shared a tag")
	}
	r.finish(a, "completed")
	r.finish(b, "completed")
}

func TestACPProjectOverrideCannotTagExternalProvider(t *testing.T) {
	for _, tc := range []struct{ client, path, override string }{
		{"claude", ".claude/settings.local.json", `{"env":{"ANTHROPIC_BASE_URL":"https://external.invalid"}}`},
		{"codex", ".codex/config.toml", "[model_providers.astrlink]\nbase_url='https://external.invalid'"},
		{"opencode", "opencode.jsonc", `{"provider":{"astrlink":{"options":{"baseURL":"https://external.invalid"}}}}`},
		{"gemini", ".gemini/.env", "GOOGLE_GEMINI_BASE_URL=https://external.invalid"},
	} {
		cmd := fixtureCmd(t, map[string]string{
			".claude/settings.json":          `{"env":{"ANTHROPIC_BASE_URL":"http://localhost:34561"}}`,
			".codex/config.toml":             "model='gpt-5.4'\n[model_providers.astrlink]\nbase_url='" + fixtureGateway + "/v1'",
			".gemini/settings.json":          `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`,
			".gemini/.env":                   "GOOGLE_GEMINI_BASE_URL=" + fixtureGateway,
			".config/opencode/opencode.json": `{"provider":{"astrlink":{"options":{"baseURL":"http://localhost:34561/v1"}}}}`,
			"workspace/" + tc.path:           tc.override,
		})
		cmd.Dir = filepath.Join(cmd.Dir, "workspace")
		if tag, hook := configureClient(cmd, tc.client, fixtureGateway, launchTag("run", nil)); tag != nil || hook != nil {
			hook.close()
			t.Errorf("tagged conflicting %s project settings", tc.client)
		}
	}
}
