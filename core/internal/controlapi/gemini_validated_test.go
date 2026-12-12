package controlapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/accesstoken"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/ingress"
	"github.com/QuantumNous/astrlink/core/internal/relaykitbridge"
	"github.com/QuantumNous/astrlink/core/internal/transport"
)

func TestGeminiValidatedRejectionsFollowEveryRouteForTheToken(t *testing.T) {
	ctx := t.Context()
	store, err := openControlTestStore(t, ctx, filepath.Join(t.TempDir(), "gemini.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	tokens := &fakeAccessTokenManager{}
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("test", "test"), Dependencies{
		AccessTokenManager: tokens, ServiceStore: store, RequestRecords: store, ControlToken: testControlToken,
		ConversionEngine: relaykitbridge.NewEngine(),
	})
	if err != nil {
		t.Fatal(err)
	}
	const fields = `"kind":"gemini","http":{"base_url":"https://relay.example","auth":{"scheme":"none"}},
		"model_redirects":[{"from":"provider-alias","to":"neon","enabled":true}],
		"capabilities":[{"protocol":"google.generate_content","mode":"native","streaming":true}]`
	a := createServiceForTest(t, handler, `{"name":"First","models":["neon","shared","stale","conditional","other","echo"],`+fields+`}`)
	b := createServiceForTest(t, handler, `{"name":"Second","models":["neon","shared"],`+fields+`}`)
	c := createServiceForTest(t, handler, `{"name":"Converted","kind":"newapi","http":{"base_url":"https://relay.example","auth":{"scheme":"none"}},
		"models":["converted","native-override"],"model_protocols":[{"model":"native-override","protocol":"google.generate_content"}],
		"capabilities":[{"protocol":"google.generate_content","mode":"native","streaming":true,"convert_to":"openai.chat"}]}`)
	settings := contract.DefaultRoutingSettings()
	settings.ModelRedirects = []contract.ModelRedirect{{From: "public-alias", To: "provider-alias", Enabled: true}}
	if err := store.UpdateRoutingSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	const proto = contract.ProtocolGoogleGenerateContent
	const message = "toolConfig.functionCallingConfig.mode 'VALIDATED' is not supported"
	add := func(service contract.Service, model, body string, start time.Time) {
		t.Helper()
		record, err := store.GetService(ctx, service.ID)
		if err != nil {
			t.Fatal(err)
		}
		revision := record.Service.UpstreamRevision
		if model == "stale" {
			revision = "previous-connection"
		}
		status := http.StatusBadRequest
		public := "some-other-public-name"
		if err := store.InsertRequestRecord(ctx, contract.RequestRecord{
			ID: contract.RequestID(string(service.ID) + "_" + model), StartedAt: start, CompletedAt: &start,
			Status: contract.RequestStatusFailed, InputProtocol: proto, Streaming: true, RequestedModel: &public,
			ServiceID: &service.ID, GeminiToolRoute: revision, HTTPStatus: &status, Audit: contract.NotCapturedAuditSummary(),
			Recovery: &contract.RequestRecovery{UpstreamModel: model},
			Plan: &contract.ExecutionPlan{Type: contract.PlanTypeNative, ServiceID: service.ID, InputProtocol: proto,
				UpstreamProtocol: proto, Streaming: true, ConversionPath: []contract.ConversionEdge{}},
			Error: &contract.ErrorSummary{Category: "upstream", Code: "upstream_http_error", Message: "provider error",
				Upstream: &contract.UpstreamErrorResponse{Status: status, ContentType: "application/json", Body: body}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	const exact = `{"error":{"message":"` + message + `"}}`
	start := c.UpdatedAt.Add(time.Second)
	// A temporarily cooled fallback can still serve later Pi turns.
	handler.modelResolver.(*endpoint.StoreResolver).RecordRateLimit(endpoint.Resolved{
		Service: b, Mode: contract.CapabilityModeNative, UpstreamModel: "neon", UpstreamProtocol: proto,
	}, time.Hour)
	add(a, "neon", `{"error":{"message":"`+message+` (ref: req_123)"}}`, start)
	add(a, "shared", exact, start)
	add(b, "shared", exact, start)
	add(a, "stale", exact, start)
	add(a, "conditional", `{"error":{"message":"`+message+` with streaming arguments"}}`, start)
	add(a, "other", "bad request", start)
	add(a, "echo", `{"error":{"message":"invalid request","detail":"`+message+`"}}`, start)
	// A native connection test can bypass the conversion used by normal turns.
	add(c, "converted", exact, start)
	add(c, "native-override", exact, start)

	for _, tc := range []struct {
		token    contract.AccessTokenID
		services []contract.ServiceID
		want     []string
	}{
		{"first", []contract.ServiceID{a.ID}, []string{"public-alias", "neon", "shared"}},
		{"second", []contract.ServiceID{b.ID}, []string{"shared"}},
		{"both", []contract.ServiceID{a.ID, b.ID}, []string{"shared"}},
		{"converted", []contract.ServiceID{c.ID}, []string{"native-override"}},
		{"empty", []contract.ServiceID{}, []string{}},
	} {
		tokens.tokens = append(tokens.tokens, accesstoken.Token{ID: tc.token, Services: contract.AccessTokenServices{
			Scope: contract.AccessTokenServicesSelected, ServiceIDs: tc.services,
		}})
		input, _ := json.Marshal(map[string]any{"token_id": tc.token, "models": []string{"public-alias", "neon", "shared", "stale", "conditional", "other", "echo", "unknown", "converted", "native-override"}})
		reply := accessTokenRequest(t, handler, http.MethodPost, ModelMetadataPath+"/gemini-validated-rejections", "application/json", string(input))
		var got []string
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &got) != nil || got == nil || !slices.Equal(got, tc.want) {
			t.Errorf("token %s: %d %s, want %v", tc.token, reply.Code, reply.Body.String(), tc.want)
		}
	}
}

func TestGeminiValidatedUsesLatestWireOutcomeOnEligibleConnection(t *testing.T) {
	ctx := t.Context()
	store, err := openControlTestStore(t, ctx, filepath.Join(t.TempDir(), "wire.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("test", "test"), Dependencies{
		ServiceStore: store, RequestRecords: store, ControlToken: testControlToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	const model = "gemini-test"
	service := createServiceForTest(t, handler, `{"name":"Native","kind":"gemini","models":["gemini-test"],"http":{"base_url":"https://native.example","auth":{"scheme":"none"}},"capabilities":[{"protocol":"google.generate_content","mode":"native","streaming":true}]}`)
	// With an explicit model format, the resolver cannot use a delegated-only service.
	createServiceForTest(t, handler, `{"name":"Delegated","kind":"newapi","models":["gemini-test"],"model_protocols":[{"model":"gemini-test","protocol":"google.generate_content"}],"http":{"base_url":"https://delegated.example","auth":{"scheme":"none"}},"capabilities":[{"protocol":"google.generate_content","mode":"delegated","streaming":true}]}`)
	routes, err := handler.modelResolver.(endpoint.CandidateResolver).ResolveCandidates(ctx, endpoint.ResolveRequest{
		Model: model, Protocol: contract.ProtocolGoogleGenerateContent, Streaming: true, AllCandidates: true,
	})
	if err != nil || len(routes) != 1 || routes[0].Service.ID != service.ID {
		t.Fatalf("inference candidates = %v, %v", routes, err)
	}

	const rejection = `[{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"toolConfig.functionCallingConfig.mode 'VALIDATED' is not supported (ref: req_123)"}}]`
	const success = "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"pong\"}]},\"finishReason\":\"STOP\"}]}\n\n"
	var responseBody, wantMode string
	var status, attempts int
	var whileInFlight func()
	gateway := ingress.NewWithDependencies(ingress.Dependencies{
		Resolver: handler.modelResolver, RequestRecords: store,
		Forwarder: transport.New(controlRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			var sent struct {
				Tool struct {
					Calling struct{ Mode string } `json:"functionCallingConfig"`
				} `json:"toolConfig"`
			}
			if err := json.NewDecoder(req.Body).Decode(&sent); err != nil || sent.Tool.Calling.Mode != wantMode || req.URL.Host == "delegated.example" {
				t.Fatalf("forwarded host %s, mode %q, err %v", req.URL.Host, sent.Tool.Calling.Mode, err)
			}
			req.Body.Close()
			attempts++
			if whileInFlight != nil {
				whileInFlight()
			}
			contentType := "application/json"
			if status == http.StatusOK {
				contentType = "text/event-stream"
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{contentType}}, Body: io.NopCloser(strings.NewReader(responseBody))}, nil
		})),
	})
	check := func(want bool) {
		t.Helper()
		rejected, err := handler.geminiValidatedRejections(ctx, []string{model}, &contract.AccessTokenServices{Scope: contract.AccessTokenServicesAll})
		if err != nil || slices.Contains(rejected, model) != want {
			t.Fatalf("rejections = %v, %v; want rejected=%t", rejected, err, want)
		}
	}
	call := func(mode string, code int, body string, rejected bool) {
		t.Helper()
		wantMode, status, responseBody = mode, code, body
		config := ""
		if mode != "" {
			config = `,"toolConfig":{"functionCallingConfig":{"mode":"` + mode + `"}}`
		}
		// The prompt deliberately contains the mode name even in ordinary requests.
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":streamGenerateContent?alt=sse",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ping VALIDATED"}]}],"tools":[{"functionDeclarations":[{"name":"read","description":"read a file"}]}]`+config+`}`))
		req.Header.Set("Content-Type", "application/json")
		writer := httptest.NewRecorder()
		before := attempts
		gateway.ServeHTTP(writer, req)
		if attempts != before+1 || writer.Code != code {
			t.Fatalf("mode %q, attempts=%d, response=%d %s", mode, attempts-before, writer.Code, writer.Body.String())
		}
		check(rejected)
	}
	patch := func(change string) {
		t.Helper()
		record, err := store.GetService(ctx, service.ID)
		if err != nil {
			t.Fatal(err)
		}
		response := serviceRequestForTest(t, handler, http.MethodPatch, ServicesPath+"/"+string(service.ID), "application/merge-patch+json", change, record.ETag)
		if response.Code != http.StatusOK {
			t.Fatal(response.Body.String())
		}
	}
	call("VALIDATED", http.StatusBadRequest, rejection, true)
	call("", http.StatusOK, success, true)
	call("VALIDATED", http.StatusBadRequest, `{"error":{"message":"bad arguments"}}`, true)
	patch(`{"name":"Renamed"}`)
	check(true)
	call("VALIDATED", http.StatusOK, success, false)
	call("AUTO", http.StatusOK, success, false)
	// A relay may return a stale diagnostic even when this call used AUTO.
	call("AUTO", http.StatusBadRequest, rejection, false)
	call("VALIDATED", http.StatusBadRequest, rejection, true)
	patch(`{"http":{"base_url":"https://replacement.example"}}`)
	check(false)
	whileInFlight = func() { patch(`{"http":{"base_url":"https://next.example"}}`) }
	call("VALIDATED", http.StatusBadRequest, rejection, false)
}
