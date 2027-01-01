package clients

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
)

type networkGateway struct {
	metadataSnippetGateway
	addresses  []contract.NetworkAddress
	catalogURL string
	onCatalog  func()
}

func (g *networkGateway) NetworkAddresses(context.Context) []contract.NetworkAddress {
	return g.addresses
}
func (*networkGateway) ResolveModels(context.Context, contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	return nil, nil
}
func (g *networkGateway) CodexModels(_ context.Context, _, url string, _ []string) (cc.Catalog, error) {
	g.catalogURL = url
	if g.onCatalog != nil {
		g.onCatalog()
	}
	return cc.Catalog{}, nil
}

func TestClientNetworkAddressesStaySeparateFromTheSessionAndEachOther(t *testing.T) {
	const local = "http://localhost:18317"
	const v4 = "192.168.1.20"
	const v6 = "fd00::12"
	home := scratchHome(t)
	homes := &agents.Homes{Host: home.Dir()}
	g := &networkGateway{metadataSnippetGateway: metadataSnippetGateway{inferenceURL: local},
		addresses: []contract.NetworkAddress{{Interface: "en0", IP: v4}, {Interface: "utun0", IP: v6}}}
	for _, target := range VSCodeCopilot.Targets() {
		mkdir(t, VSCodeCopilot.Dir(home, target))
	}
	m := &cc.Models{Model: some("a"), Models: []string{"a", "b", "c"}, ModelProtocols: map[string]string{"a": "openai.responses", "b": "openai.chat", "c": "anthropic.messages"}}
	items := []cc.ApplyItem{
		{Client: VSCodeCopilot, Target: some("stable"), Action: cc.ActionWrite, Models: m, NetworkIP: v4},
		{Client: VSCodeCopilot, Target: some("insiders"), Action: cc.ActionWrite, Models: m},
		{Client: Codex, Action: cc.ActionWrite, Models: &cc.Models{Model: some("a")}, NetworkIP: v6},
	}
	id := some("token_01")
	preview, err := cc.PreviewChanges(t.Context(), g, homes, id, place(Codex), nil, cc.ActionWrite, items[2].Models, local, v6)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(preview)
	if err != nil || !strings.Contains(string(raw), "http://[fd00::12]:18317/v1") || strings.Contains(string(raw), token) || g.catalogURL != local {
		t.Fatalf("wrong preview or catalog session: %v, %s", err, g.catalogURL)
	}
	g.catalogURL = ""
	outcome, err := cc.Apply(t.Context(), g, homes, id, local, items, false)
	if err != nil || len(outcome.Results) != len(items) || g.catalogURL != local {
		t.Fatalf("apply: %+v %v, catalog %q", outcome, err, g.catalogURL)
	}
	for _, res := range outcome.Results {
		if !res.OK {
			t.Fatalf("write %s: %v", res.Client, res.Error)
		}
	}
	check := func(port string) {
		t.Helper()
		statuses, err := cc.StatusOf(home, []cc.Client{VSCodeCopilot, Codex}, "http://localhost:"+port, tokens(), g.addresses...)
		if err != nil {
			t.Fatal(err)
		}
		for i, host := range []string{v4, "localhost", "[fd00::12]"} {
			status := statuses[i]
			if status.State != cc.Configured || status.NetworkIP != items[i].NetworkIP {
				t.Fatalf("%s: %+v", host, status)
			}
			text, _ := readFile(t, status.Paths[0])
			paths := []string{"/v1/responses", "/v1/chat/completions", "/v1/messages"}
			if status.Client.ID() == "codex" {
				paths = []string{"/v1"}
			}
			for _, path := range paths {
				if strings.Count(text, "http://"+host+":"+port+path) != 1 {
					t.Errorf("wrong endpoint for %s %s", host, path)
				}
			}
		}
	}
	check("18317")
	// Same-port restart, then a real port change.
	for _, port := range []string{"18317", "19100"} {
		if err := cc.Sync(home, "http://localhost:"+port, tokens(), g.addresses...); err != nil {
			t.Fatal(err)
		}
		check(port)
	}
	// A different active interface, and then loopback only, cannot silently
	// switch the shared file. The local edition still follows the new port.
	before, _ := readFile(t, vscodeFile(home))
	for _, active := range [][]contract.NetworkAddress{g.addresses[1:], nil} {
		if err := cc.Sync(home, local, tokens(), active...); err != nil {
			t.Fatal(err)
		}
		statuses, err := cc.StatusOf(home, []cc.Client{VSCodeCopilot}, local, tokens(), active...)
		if err != nil {
			t.Fatal(err)
		}
		if statuses[0].NetworkIP != v4 || statuses[0].State != cc.Outdated || !slices.Contains(statuses[0].Notes, "network_unavailable") || statuses[1].State != cc.Configured {
			t.Fatalf("unavailable: %+v", statuses)
		}
		if after, _ := readFile(t, vscodeFile(home)); after != before {
			t.Fatal("unavailable address was overwritten")
		}
	}
	g.addresses = nil
	items[0].NetworkIP = ""
	outcome, err = cc.Apply(t.Context(), g, homes, id, local, items[:1], false)
	if err != nil || len(outcome.Results) != 1 || !outcome.Results[0].OK {
		t.Fatalf("choose local: %+v %v", outcome, err)
	}
	if after, _ := readFile(t, vscodeFile(home)); strings.Count(after, local) != 3 || strings.Contains(after, v4) {
		t.Fatal("explicit switch to local did not update every model")
	}
}

func TestClientNetworkWriteRechecksCurrentAddressesBeforeChangingAnyFile(t *testing.T) {
	home := scratchHome(t)
	homes := &agents.Homes{Host: home.Dir()}
	g := &networkGateway{metadataSnippetGateway: metadataSnippetGateway{inferenceURL: origin},
		addresses: []contract.NetworkAddress{{IP: "10.1.2.3"}}}
	id := some("token_01")
	items := []cc.ApplyItem{
		{Client: Claude, Action: cc.ActionWrite, Models: &cc.Models{}},
		{Client: Codex, Action: cc.ActionWrite, Models: &cc.Models{Model: some("a")}},
	}
	for _, ip := range []string{"http://10.1.2.3:18317", "10.1.2.3:8000", "10.1.2.3/v1", "10.1.2.4", "localhost", "127.0.0.1", "::1", "0.0.0.0", "fd00::1%en0"} {
		items[1].NetworkIP = ip
		if _, err := cc.Apply(t.Context(), g, homes, id, origin, items, true); err == nil {
			t.Errorf("accepted %q", ip)
		}
		if _, err := cc.PreviewChanges(t.Context(), g, homes, id, place(Codex), nil, cc.ActionWrite, items[1].Models, origin, ip); err == nil {
			t.Errorf("preview accepted %q", ip)
		}
	}
	items[1].NetworkIP = "10.1.2.3"
	if _, err := cc.Apply(t.Context(), g, homes, id, "http://localhost:18318", items, false); err == nil {
		t.Fatal("accepted stale local session")
	}
	if _, err := cc.Apply(t.Context(), g, homes, id, "http://10.1.2.3:18317", items, false); err == nil {
		t.Fatal("accepted network IP as the local session")
	}
	codexPath := Codex.ConfigPaths(home, "", nil)[0]
	g.onCatalog = func() { g.addresses = nil }
	if _, err := cc.Apply(t.Context(), g, homes, id, origin, items, true); err == nil {
		t.Fatal("wrote a stale address after model discovery")
	}
	g.onCatalog = nil
	g.addresses = []contract.NetworkAddress{{IP: "10.1.2.3"}}
	writeFile(t, codexPath, "model_provider = \"another\"\n")
	first, err := cc.Apply(t.Context(), g, homes, id, origin, items, false)
	if err != nil || len(first.Items) != 1 {
		t.Fatalf("expected confirmation: %+v %v", first, err)
	}
	g.addresses = nil
	if _, err := cc.Apply(t.Context(), g, homes, id, origin, items, true); err == nil {
		t.Fatal("confirmed a stale address")
	}
	if _, exists := readFile(t, Claude.ConfigPaths(home, "", nil)[0]); exists {
		t.Fatal("local item written before validating batch")
	}
	if got, _ := readFile(t, codexPath); got != "model_provider = \"another\"\n" {
		t.Fatal("changed Codex config")
	}
}

func TestNetworkModelListsRecognizeOnlyRecordedEntries(t *testing.T) {
	const ip = "192.168.1.20"
	const lan = "http://" + ip + ":18317"
	for _, client := range []cc.Client{Droid, TraeCLI} {
		t.Run(client.ID(), func(t *testing.T) {
			home := scratchHome(t)
			path := client.ConfigPaths(home, "", nil)[0]
			// One provider shares the IP, a second shares the token.
			user := `{"customModels":[{"model":"mine","baseUrl":"` + lan + `/v1","apiKey":"` + otherToken + `"},{"model":"other","baseUrl":"http://10.0.0.5:18317/v1","apiKey":"` + token + `"}]}`
			if client.ID() == "trae_cli" {
				user = `[[models]]
name = "mine"
[models.open_ai]
base_url = "` + lan + `/v1"
api_key = "` + otherToken + `"
[[models]]
name = "other"
[models.open_ai]
base_url = "http://10.0.0.5:18317/v1"
api_key = "` + token + `"
`
			}
			writeFile(t, path, user)
			chosen := listed(models("model", "alpha"), "alpha", "beta")
			chosen.Origin = lan
			chosen.Protocols = map[string]string{"beta": "anthropic.messages"}
			for range 2 {
				if ask := writeAt(t, home, client, chosen, false); ask != nil {
					t.Fatal("unexpected conflict")
				}
				statuses, err := cc.StatusOf(home, []cc.Client{client}, origin, tokens(), contract.NetworkAddress{IP: ip})
				if err != nil || statuses[0].State != cc.Configured || !slices.Equal(statuses[0].Models.Models, []string{"alpha", "beta"}) {
					t.Fatalf("readback: %+v %v", statuses, err)
				}
			}
			if err := cc.Sync(home, "http://localhost:9000", tokens(), contract.NetworkAddress{IP: ip}); err != nil {
				t.Fatal(err)
			}
			got, _ := readFile(t, path)
			if strings.Count(got, ip+":9000") != 2 || strings.Count(got, lan) != 1 {
				t.Fatal("incorrect port sync or duplicate entries")
			}
			removeAt(t, home, client)
			got, _ = readFile(t, path)
			if client.ID() == "droid" {
				sameJSON(t, got, user)
			} else if got != user {
				t.Fatal("TRAE user entries changed")
			}
		})
	}
}

type routeGateway struct {
	networkGateway
	queries []contract.ModelMetadataQuery
	fail    bool
}

func (*routeGateway) ListAccessTokens(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"items":[{"id":"token_01","name":"One","hint":"astr_…AAA0"},{"id":"token_02","name":"Two","hint":"astr_…BBB0"}]}`), nil
}

func (g *routeGateway) ResolveModels(_ context.Context, q contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	g.queries = append(g.queries, q)
	var entry string
	switch {
	case g.fail:
		return nil, errors.New("metadata unavailable")
	case q.TokenID == "token_02":
		entry = `{"model":"two","tool_call":true,"context_tokens":64000}`
	case q.Streaming:
		entry = `{"context_tokens":32000,"tool_call":true,"output_tokens":4000}`
	case q.Protocol == contract.ProtocolOpenAIResponses:
		entry = `{"model":"reasoner","reasoning":true,"reasoning_levels":["none","high"],"tool_call":true,"input_tokens":27000,"context_tokens":30000,"output_tokens":2500}`
	default:
		entry = `{"model":"plain","tool_call":false,"temperature":false,"input":["text"],"output":["text"],"cost":{"input":1,"output":2.5,"cache_read":0,"context_over_200k":{"input":2,"output":4}}}`
	}
	return map[string]json.RawMessage{"shared": json.RawMessage(entry)}, nil
}

func TestSetupResolvesTheSelectedRouteForEachWriter(t *testing.T) {
	home := scratchHome(t)
	homes := &agents.Homes{Host: home.Dir()}
	copilotInstalled(t, home)
	mkdir(t, OpenCode.Dir(home, ""))
	mkdir(t, VSCodeCopilot.Dir(home, "stable"))
	mkdir(t, home.PiAgentDir())
	g := &routeGateway{}
	g.inferenceURL = origin
	tokenID := some("token_01")
	chat := &cc.Models{Model: some("shared")}
	responses := &cc.Models{Model: chat.Model, ModelProtocols: map[string]string{"shared": "openai.responses"}}
	batch := []cc.ApplyItem{
		{Client: OpenCode, Action: cc.ActionWrite, Models: chat},
		{Client: CopilotCLI, Action: cc.ActionWrite, Models: responses},
		{Client: VSCodeCopilot, Target: some("stable"), Action: cc.ActionWrite, Models: chat},
		{Client: Pi, Action: cc.ActionWrite, Models: &cc.Models{Model: chat.Model, DefaultProtocol: "openai.chat"}},
	}
	preview, err := cc.PreviewChanges(t.Context(), g, homes, tokenID, place(CopilotCLI), nil, cc.ActionWrite, responses, origin, "")
	if err != nil || len(preview.Files) == 0 {
		t.Fatalf("preview %v, %v", preview, err)
	}
	previewText := strings.Builder{}
	for _, line := range preview.Files[0].Lines {
		previewText.WriteString(line.Text)
	}
	if !strings.Contains(previewText.String(), "reasoning_effort") || strings.Contains(previewText.String(), token) {
		t.Fatal("wrong model or unmasked preview")
	}
	want := []contract.ModelMetadataQuery{
		{TokenID: "token_01", Models: []string{"shared"}, Protocol: "openai.chat"},
		{TokenID: "token_01", Models: []string{"shared"}, Protocol: "openai.responses"},
		{TokenID: "token_01", Models: []string{"shared"}, Protocol: "openai.chat", Streaming: true},
	}
	for range 2 {
		g.queries = nil
		out, err := cc.Apply(t.Context(), g, homes, tokenID, origin, batch, false)
		if err != nil || len(out.Results) != len(batch) || !reflect.DeepEqual(g.queries, want) {
			t.Fatalf("batch: %+v, %v, queries: %+v", out, err, g.queries)
		}
		for _, res := range out.Results {
			if !res.OK {
				t.Fatalf("write %s: %v", res.Client, res.Error)
			}
		}
	}
	oc, _ := readFile(t, OpenCode.ConfigPaths(home, "", nil)[0])
	plain := at(jsonc(t, oc), "provider", "astrlink", "models", "shared")
	if at(plain, "tool_call") != false || at(plain, "temperature") != false || at(plain, "reasoning") != nil ||
		at(plain, "cost", "output") != decode(t, "2.5") || at(plain, "cost", "context_over_200k", "input") != decode(t, "2.0") ||
		at(item(at(item(vscodeRead(t, home), 0), "models"), 0), "toolCalling") != false {
		t.Fatalf("chat capabilities: %v", plain)
	}
	reasoner := item(at(copilotRead(t, home, "providers.json"), "models"), 0)
	if at(reasoner, "id") != "shared" || at(reasoner, "modelId") != "reasoner" || at(reasoner, "maxPromptTokens") != number(27000) ||
		at(reasoner, "capabilities", "supports", "toolCalls") != true || !reflect.DeepEqual(at(reasoner, "capabilities", "supports", "reasoning_effort"), []any{"none", "high"}) {
		t.Fatalf("responses: %v", reasoner)
	}
	pi := readJSON(t, Pi.ConfigPaths(home, "", nil)[0])
	if at(item(at(pi, "providers", "astrlink", "models"), 0), "contextWindow") != number(32000) {
		t.Fatal("Pi used the non-streaming route")
	}
	files, err := cc.SnippetFiles(t.Context(), g, home.Dir(), "token_02", CopilotCLI, responses, origin, false)
	if err != nil || len(files) != 2 || at(item(at(decode(t, files[0].Contents), "models"), 0), "modelId") != "two" {
		t.Fatalf("second token: %v", err)
	}
	g.fail = true
	if _, err = cc.Apply(t.Context(), g, homes, tokenID, origin, batch, false); err == nil {
		t.Fatal("lookup failure should not replace capable models with unknown defaults")
	}
	if after, _ := readFile(t, OpenCode.ConfigPaths(home, "", nil)[0]); after != oc {
		t.Fatal("config changed on lookup failure")
	}
}
