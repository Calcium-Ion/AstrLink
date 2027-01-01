package controlapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accesstoken"
	"github.com/QuantumNous/astrlink/core/internal/modelmeta"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
)

func TestModelMetadataFollowsRoutingAndPriceBindings(t *testing.T) {
	ctx := context.Background()
	store, err := openControlTestStore(t, ctx, filepath.Join(t.TempDir(), "metadata.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tokens := &fakeAccessTokenManager{}
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("test", "test"), Dependencies{AccessTokenManager: tokens, ServiceStore: store, RequestRecords: store, ControlToken: testControlToken, PricingStore: store, PricingManager: pricing.NewManager(store, nil)})
	if err != nil {
		t.Fatal(err)
	}
	tools, noTools := true, false
	err = store.SavePricingCatalog(ctx, pricing.Catalog{
		Version: "v1", MetadataVersion: 2, ActivatedAt: time.Now().UTC(),
		Prices: []pricing.Price{{Provider: "moonshotai", Model: "kimi-k3", Expression: `tier("standard",p * 1 + c * 4)`}},
		Models: []modelmeta.Model{
			{Provider: "moonshotai", Model: "kimi-k3", Reasoning: true, ReasoningLevels: []string{"low", "high", "max"}, Input: []string{}},
			{Provider: "moonshotai", Model: "kimi-k2.7-code", ToolCall: &noTools, Reasoning: true, ReasoningLevels: []string{}, Input: []string{"text"}},
			{Provider: "openai", Model: "gpt-5.6", ToolCall: &tools, InputTokens: 922000, Reasoning: true, ReasoningLevels: []string{"none", "high"}, ContextTokens: 1050000, Input: []string{"text", "image"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	service := createServiceForTest(t, handler, `{"name":"Kimi","kind":"kimi_coding","http":{"base_url":"https://api.kimi.ai/coding","auth":{"scheme":"none"}},"models":["kimi-for-coding","kimi-k3"],"capabilities":[{"protocol":"anthropic.messages","mode":"native","streaming":true},{"protocol":"openai.responses","mode":"native","streaming":false}]}`)
	config := `{"provider":"moonshotai","bindings":{"kimi-for-coding":{"provider":"moonshotai","model":"kimi-k2.7-code"}},"billing_day":1,"time_zone":"UTC"}`
	if r := accessTokenRequest(t, handler, "PUT", PricingPath+"/services/"+string(service.ID), "application/json", config); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	settings, err := store.GetRoutingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.ModelRedirects = []contract.ModelRedirect{{From: "pi-coder", To: "kimi-for-coding", Enabled: true}}
	if err = store.UpdateRoutingSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]string{
		// The service's price binding names the official model.
		"kimi-for-coding": `"model":"kimi-k2.7-code"`,
		"pi-coder":        `"model":"kimi-k2.7-code"`,
		"kimi-k3":         `"reasoning_levels":["low","high","max"]`,
		// No service serves it, so its name finds the official model.
		"gpt-5.6": `"context_tokens":1050000`,
	} {
		r := accessTokenRequest(t, handler, "GET", ModelMetadataPath+"?model="+model, "", "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), want) {
			t.Fatalf("%s: %d %s", model, r.Code, r.Body)
		}
	}
	if r := accessTokenRequest(t, handler, "GET", ModelMetadataPath+"?model=gpt-4o", "", ""); r.Code != 404 {
		t.Fatalf("unknown model %d %s", r.Code, r.Body)
	}
	if r := accessTokenRequest(t, handler, "GET", ModelMetadataPath, "", ""); r.Code != 400 {
		t.Fatalf("missing model %d %s", r.Code, r.Body)
	}
	// Two services publish the same public name with different price bindings.
	other := createServiceForTest(t, handler, `{"name":"Other","kind":"openai_compatible","http":{"base_url":"https://example.com/v1","auth":{"scheme":"none"}},"models":["kimi-for-coding"],"capabilities":[{"protocol":"openai.responses","mode":"native","streaming":true}]}`)
	if r := accessTokenRequest(t, handler, "PUT", PricingPath+"/services/"+string(other.ID), "application/json", `{"provider":"openai","bindings":{"kimi-for-coding":{"provider":"openai","model":"gpt-5.6"}},"billing_day":1,"time_zone":"UTC"}`); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	order, err := store.GetServiceOrder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateServiceOrder(ctx, contract.ServiceOrder{ServiceIDs: []contract.ServiceID{service.ID, other.ID}}, order.ETag); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id      contract.AccessTokenID
		allowed []contract.ServiceID
		want    string
		input   []string
	}{
		{"token_first", []contract.ServiceID{service.ID}, "kimi-k2.7-code", nil},
		{"token_second", []contract.ServiceID{other.ID}, "gpt-5.6", []string{"text", "image"}},
		{"token_both", []contract.ServiceID{service.ID, other.ID}, "gpt-5.6", []string{"text", "image"}},
		{"token_empty", []contract.ServiceID{}, "", nil},
	} {
		tokens.tokens = append(tokens.tokens, accesstoken.Token{ID: tc.id, Services: contract.AccessTokenServices{Scope: contract.AccessTokenServicesSelected, ServiceIDs: tc.allowed}})
		input, _ := json.Marshal(map[string]any{"token_id": tc.id, "models": []string{"pi-coder", "unknown"}})
		r := accessTokenRequest(t, handler, "POST", ModelMetadataPath+"/resolve", "application/json", string(input))
		var entries map[string]modelmeta.Model
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &entries) != nil || entries["pi-coder"].Model != tc.want {
			t.Fatalf("scoped metadata: %d %s", r.Code, r.Body)
		}
		if !slices.Equal(entries["pi-coder"].Input, tc.input) {
			t.Fatalf("input for %s = %v, want %v", tc.id, entries["pi-coder"].Input, tc.input)
		}
		if _, ok := entries["unknown"]; ok {
			t.Fatal("invented unknown model")
		}
	}
	// The same redirect reaches different official models depending on
	// protocol, streaming and token scope. Unserved names cannot bypass it.
	for _, tc := range []struct {
		token     contract.AccessTokenID
		protocol  contract.ProtocolID
		streaming bool
		want      string
		wantTools bool
	}{
		{"token_both", "anthropic.messages", true, "kimi-k2.7-code", false},
		{"token_both", "openai.responses", false, "kimi-k2.7-code", false},
		{"token_both", "openai.responses", true, "gpt-5.6", true},
		{"token_second", "openai.responses", false, "gpt-5.6", true},
		{"token_first", "openai.responses", true, "", false},
		{"token_second", "anthropic.messages", true, "", false},
		{"token_empty", "openai.responses", true, "", false},
	} {
		query := contract.ModelMetadataQuery{TokenID: tc.token, Protocol: tc.protocol, Streaming: tc.streaming, Models: []string{"pi-coder", "gpt-5.6"}}
		input, _ := json.Marshal(query)
		r := accessTokenRequest(t, handler, "POST", ModelMetadataPath+"/resolve", "application/json", string(input))
		var entries map[string]routedModel
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &entries) != nil {
			t.Fatalf("%s: %d %s", input, r.Code, r.Body)
		}
		model, ok := entries["pi-coder"]
		if _, unexpected := entries["gpt-5.6"]; unexpected || ok != (tc.want != "") || model.Model.Model != tc.want ||
			(ok && (model.Streaming == nil || *model.Streaming != (tc.protocol == "anthropic.messages" || tc.wantTools) || model.ToolCall == nil || *model.ToolCall != tc.wantTools)) ||
			(tc.wantTools && (model.InputTokens != 922000 || !slices.Equal(model.Input, []string{"text", "image"}))) {
			t.Fatalf("%s: %s", input, r.Body)
		}
	}
	for _, query := range []string{
		`{"token_id":"token_both","protocol":"openai.images","models":["pi-coder"]}`,
		`{"token_id":"token_both","streaming":true,"models":["pi-coder"]}`,
	} {
		if r := accessTokenRequest(t, handler, "POST", ModelMetadataPath+"/resolve", "application/json", query); r.Code != 400 {
			t.Fatalf("bad route %s: %d", query, r.Code)
		}
	}
	if r := accessTokenRequest(t, handler, "POST", ModelMetadataPath+"/resolve", "application/json", `{"token_id":"token_missing","models":["pi-coder"]}`); r.Code != 404 {
		t.Fatalf("unknown token: %d", r.Code)
	}

}

func TestModelMetadataResolvesGroupedIDsForMagpieAndUnboundModels(t *testing.T) {
	ctx := context.Background()
	store, err := openControlTestStore(t, ctx, filepath.Join(t.TempDir(), "grouped-metadata.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tokens := &fakeAccessTokenManager{}
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("test", "test"), Dependencies{
		AccessTokenManager: tokens,
		ServiceStore:       store,
		RequestRecords:     store,
		ControlToken:       testControlToken,
		PricingStore:       store,
		PricingManager:     pricing.NewManager(store, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	err = store.SavePricingCatalog(ctx, pricing.Catalog{
		Version:     "v1",
		ActivatedAt: time.Now().UTC(),
		Prices:      []pricing.Price{{Provider: "anthropic", Model: "claude-sonnet-5", Expression: `tier("standard",p * 3 + c * 15)`}},
		Models: []modelmeta.Model{
			{
				Provider:        "anthropic",
				Model:           "claude-sonnet-5",
				Reasoning:       true,
				ReasoningLevels: []string{"none", "low", "medium", "high"},
				ContextTokens:   200000,
				OutputTokens:    64000,
				Input:           []string{"text", "image"},
			},
			{
				Provider:        "openai",
				Model:           "gpt-5.6",
				Reasoning:       true,
				ReasoningLevels: []string{"none", "high"},
				ContextTokens:   1050000,
				OutputTokens:    128000,
				Input:           []string{"text", "image"},
			},
			{
				Provider:        "deepseek",
				Model:           "deepseek-chat",
				Reasoning:       false,
				ReasoningLevels: []string{},
				ContextTokens:   128000,
				OutputTokens:    8192,
				Input:           []string{"text"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Magpie service with no custom pricing config yet: DefaultConfig("magpie")
	// has Provider == "" and Bindings == {}, so grouped IDs resolve via the
	// bare catalog model name.
	magpie := createServiceForTest(t, handler, `{
		"name":"Magpie",
		"kind":"magpie",
		"http":{"base_url":"http://127.0.0.1:3425","auth":{"scheme":"bearer"}},
		"models":["auto/claude-sonnet-5","auto/deepseek-chat"],
		"capabilities":[
			{"protocol":"anthropic.messages","mode":"native","streaming":true},
			{"protocol":"openai.chat","mode":"native","streaming":true},
			{"protocol":"openai.responses","mode":"native","streaming":true}
		]
	}`)

	for _, tc := range []struct {
		query        string
		wantProvider string
		wantModel    string
		wantContext  int64
		wantOutput   int64
		wantInput    []string
	}{
		// Served by Magpie without any custom pricing config.
		{"auto%2Fclaude-sonnet-5", "anthropic", "claude-sonnet-5", 200000, 64000, []string{"text", "image"}},
		{"auto%2Fdeepseek-chat", "deepseek", "deepseek-chat", 128000, 8192, []string{"text"}},
		// Not listed on any service: falls back to unbound catalog resolution.
		{"auto%2Fgpt-5.6", "openai", "gpt-5.6", 1050000, 128000, []string{"text", "image"}},
	} {
		r := accessTokenRequest(t, handler, "GET", ModelMetadataPath+"?model="+tc.query, "", "")
		var got modelmeta.Model
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil {
			t.Fatalf("%s: %d %s", tc.query, r.Code, r.Body)
		}
		if got.Provider != tc.wantProvider || got.Model != tc.wantModel ||
			got.ContextTokens != tc.wantContext || got.OutputTokens != tc.wantOutput ||
			!slices.Equal(got.Input, tc.wantInput) {
			t.Fatalf("%s: got %+v", tc.query, got)
		}
	}

	if r := accessTokenRequest(t, handler, "GET", ModelMetadataPath+"?model=auto%2Fno-such-model", "", ""); r.Code != 404 {
		t.Fatalf("unknown grouped model: %d %s", r.Code, r.Body)
	}

	// Token-scoped resolve also preserves input modalities for grouped models
	// routed through Magpie.
	tokens.tokens = append(tokens.tokens, accesstoken.Token{
		ID:       "token_magpie",
		Services: contract.AccessTokenServices{Scope: contract.AccessTokenServicesSelected, ServiceIDs: []contract.ServiceID{magpie.ID}},
	})
	payload, _ := json.Marshal(map[string]any{
		"token_id": "token_magpie",
		"models":   []string{"auto/claude-sonnet-5", "auto/deepseek-chat", "auto/no-such-model"},
	})
	r := accessTokenRequest(t, handler, "POST", ModelMetadataPath+"/resolve", "application/json", string(payload))
	var entries map[string]modelmeta.Model
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &entries) != nil {
		t.Fatalf("resolve grouped models: %d %s", r.Code, r.Body)
	}
	if !slices.Equal(entries["auto/claude-sonnet-5"].Input, []string{"text", "image"}) {
		t.Fatalf("auto/claude-sonnet-5 input = %v, want [text image]", entries["auto/claude-sonnet-5"].Input)
	}
	if !slices.Equal(entries["auto/deepseek-chat"].Input, []string{"text"}) {
		t.Fatalf("auto/deepseek-chat input = %v, want [text]", entries["auto/deepseek-chat"].Input)
	}
	if _, ok := entries["auto/no-such-model"]; ok {
		t.Fatalf("invented unknown grouped model: %+v", entries["auto/no-such-model"])
	}
}
