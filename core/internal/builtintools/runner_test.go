package builtintools

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

type testSecrets struct{}

func (testSecrets) Get(context.Context, secretstore.Ref) ([]byte, error) {
	return []byte("test-key"), nil
}
func (testSecrets) Put(context.Context, secretstore.Ref, []byte) error { return nil }
func (testSecrets) Delete(context.Context, secretstore.Ref) error      { return nil }

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testClient(t *testing.T, handle func(*http.Request) Object) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Fatal("missing tool credential")
		}
		for name, values := range r.Header {
			if strings.Contains(strings.ToLower(name), "astrlink") || strings.Contains(strings.ToLower(strings.Join(values, " ")), "astrlink") {
				t.Fatal("gateway identity leaked")
			}
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(Text(handle(r))))}, nil
	})}
}
func toolConfig() contract.BuiltinTool {
	return contract.BuiltinTool{Enabled: true, Backend: "external", BaseURL: "https://tools.example/v1", Model: "image-model"}
}
func modelResponse(output ...any) Object {
	return Object{"status": "completed", "output": output, "usage": Object{"input_tokens": float64(3), "output_tokens": float64(2), "total_tokens": float64(5)}}
}
func message(text string) Object {
	return Object{"type": "message", "id": ID("msg_"), "role": "assistant", "status": "completed", "content": []any{Object{"type": "output_text", "text": text, "annotations": []any{}}}}
}
func generatedCall(body Object, args Object) Object {
	return Object{"type": "function_call", "id": ID("fc_"), "call_id": ID("call_"), "name": Map(Array(body["tools"])[0])["name"], "arguments": Text(args), "status": "completed"}
}
func decode(t *testing.T, raw string) Object {
	t.Helper()
	var body Object
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err, raw)
	}
	return body
}

func TestWebSearchCitationTitles(t *testing.T) {
	const address = "https://example.com/reference"
	for _, tc := range []struct {
		name, label, want string
		sources           []Object
	}{
		{"source title", "参考", "Reference", []Object{{"url": address, "title": "Reference"}, {"url": address}}},
		{"missing title", "官方命令参考", "官方命令参考", []Object{{"url": address}}},
		{"null title", "参考", "参考", []Object{{"url": address, "title": nil}}},
		{"non-string title", "参考", "参考", []Object{{"url": address, "title": 42}}},
		{"blank title", " 参考 ", "参考", []Object{{"url": address, "title": "  "}}},
		{"blank label", " ", address, []Object{{"url": address}}},
		{"empty label", "", address, []Object{{"url": address}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prefix = "用 `[` 开始数组。参见🔎 "
			link := "[" + tc.label + "](" + address + ")"
			item := addCitations(message(prefix+link+" 和 [其他](https://example.com/other)"), tc.sources)
			part := Map(Array(item["content"])[0])
			annotations := Array(part["annotations"])
			if len(annotations) != 1 {
				t.Fatalf("got %v, want one citation for the retrieved source", annotations)
			}
			a := Map(annotations[0])
			if a["title"] != tc.want || a["url"] != address || a["type"] != "url_citation" ||
				a["start_index"] != len([]rune(prefix)) || a["end_index"] != len([]rune(prefix+link)) {
				t.Fatalf("got citation %v, want title %q spanning %q", a, tc.want, link)
			}
		})
	}
}

func TestToolDefinitionsStableWithClientNameCollisions(t *testing.T) {
	settings := &contract.BuiltinTools{WebSearch: contract.BuiltinTool{Enabled: true, Backend: "upstream", ServiceID: "service_search", Model: "search"}, ImageGeneration: toolConfig()}
	tools := []any{
		Object{"type": "web_search_preview"}, Object{"type": "image_generation"},
		Object{"type": "function", "name": "tool_web_search"},
		Object{"type": "custom", "name": "tool_web_search_1"},
		Object{"type": "namespace", "name": "client", "tools": []any{Object{"type": "function", "name": "tool_web_search_2"}}},
	}
	input := Object{"model": "main", "input": "hello", "tools": tools, "tool_choice": Object{
		"type": "allowed_tools", "tools": []any{Object{"type": "web_search_preview"}, tools[2]},
	}}
	var previous string
	runner := Runner{Store: &Store{}, Model: func(_ context.Context, body Object) (Object, error) {
		current := Text(body)
		if previous != "" && current != previous {
			t.Fatal("identical client turns produced different upstream requests")
		}
		previous = current
		defs := Array(body["tools"])
		choice := Array(Map(body["tool_choice"])["tools"])
		if Map(defs[0])["name"] != "tool_web_search_3" || Map(defs[1])["name"] != "tool_image_generation" ||
			Map(choice[0])["name"] != Map(defs[0])["name"] || Text(choice[1]) != Text(tools[2]) {
			t.Fatal(defs, choice)
		}
		// These calls belong to the client even though their names look local.
		return modelResponse(Object{"type": "function_call", "name": "tool_web_search", "call_id": "call_client"},
			Object{"type": "function_call", "namespace": "client", "name": "tool_web_search_2", "call_id": "call_namespaced"}), nil
	}}
	for range 2 {
		w := httptest.NewRecorder()
		if err := runner.Run(t.Context(), w, "p", input, settings); err != nil {
			t.Fatal(err)
		}
		resp := decode(t, w.Body.String())
		if Text(resp["tools"]) != Text(tools) || len(Array(resp["output"])) != 2 {
			t.Fatal(resp)
		}
	}
}

func TestSearchLoopAndContinuation(t *testing.T) {
	settings := &contract.BuiltinTools{WebSearch: toolConfig()}
	var requests int
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
		requests++
		if !strings.HasSuffix(r.URL.Path, "/search") {
			t.Fatal(r.URL.Path)
		}
		return Object{"results": []any{Object{"title": "Source", "url": "https://example.com/fact", "content": "Verified fact"}}, "usage": Object{"credits": 1}}
	})}
	store := &Store{}
	runner := Runner{Store: store, Executor: executor}
	rounds := 0
	runner.Model = func(_ context.Context, body Object) (Object, error) {
		rounds++
		if rounds == 1 {
			return modelResponse(generatedCall(body, Object{"action": "search", "query": "test"})), nil
		}
		if !strings.Contains(Text(body["input"]), "Verified fact") {
			t.Fatal("tool output not returned to model")
		}
		return modelResponse(message("See [Source](https://example.com/fact).")), nil
	}
	input := Object{"model": "main", "input": "Search for a fact", "tools": []any{Object{"type": "web_search"}}}
	w := httptest.NewRecorder()
	if err := runner.Run(context.Background(), w, "principal", input, settings); err != nil {
		t.Fatal(err)
	}
	response := decode(t, w.Body.String())
	output := Array(response["output"])
	if requests != 1 || rounds != 2 || len(output) != 2 || Map(output[0])["type"] != "web_search_call" {
		t.Fatal(response, requests, rounds)
	}
	annotations := Array(Map(Array(Map(output[1])["content"])[0])["annotations"])
	if len(annotations) != 1 {
		t.Fatal("missing citations", response)
	}
	if Map(response["usage"])["total_tokens"] != float64(10) {
		t.Fatal("missing accumulated model usage")
	}
	input["previous_response_id"] = response["id"]
	input["input"] = "Explain that result"
	w = httptest.NewRecorder()
	if err := runner.Run(context.Background(), w, "principal", input, settings); err != nil {
		t.Fatal(err)
	}
	if requests != 1 {
		t.Fatal("replayed search")
	}
	if err := runner.Run(context.Background(), httptest.NewRecorder(), "different-principal", input, settings); err == nil {
		t.Fatal("state crossed token boundary")
	}
	// Full replay expands a public hosted-tool item back into its private call/output pair.
	delete(input, "previous_response_id")
	input["input"] = append(output, Object{"role": "user", "content": "Continue"})
	if err := runner.Run(context.Background(), httptest.NewRecorder(), "principal", input, settings); err != nil {
		t.Fatal(err)
	}
}

func TestReplayPreservesParallelToolRounds(t *testing.T) {
	settings := &contract.BuiltinTools{WebSearch: toolConfig()}
	searches := 0
	runner := Runner{Store: &Store{}, Executor: Executor{Secrets: testSecrets{}, Client: testClient(t, func(*http.Request) Object {
		searches++
		return Object{"results": []any{Object{"url": "https://example.com", "content": fmt.Sprintf("result %d", searches)}}}
	})}}
	var requests []Object
	runner.Model = func(_ context.Context, body Object) (Object, error) {
		requests = append(requests, Clone(body))
		search := func(query string) Object {
			return generatedCall(body, Object{"action": "search", "query": query})
		}
		switch len(requests) {
		case 1:
			return modelResponse(search("one"), search("two")), nil
		case 2:
			// No public message separates this round from the previous two calls.
			return modelResponse(search("three")), nil
		default:
			return modelResponse(message("done")), nil
		}
	}
	run := func(previous string, input ...any) Object {
		body := Object{"model": "main", "input": input, "prompt_cache_key": "session", "tools": []any{Object{"type": "web_search"}}}
		if previous != "" {
			body["previous_response_id"] = previous
		}
		w := httptest.NewRecorder()
		if err := runner.Run(t.Context(), w, "p", body, settings); err != nil {
			t.Fatal(err)
		}
		return decode(t, w.Body.String())
	}
	start := Object{"role": "user", "content": "search"}
	next := Object{"role": "user", "content": "explain"}
	first := run("", start)
	output := Array(first["output"])
	if len(requests) != 3 || len(output) != 4 {
		t.Fatalf("model calls = %d, output = %v", len(requests), output)
	}
	want := Array(requests[2]["input"])
	if len(want) != 7 || Map(want[2])["type"] != "function_call" || Map(want[3])["type"] != "function_call_output" {
		t.Fatalf("expected both parallel calls before their results: %v", want)
	}
	run(String(first["id"]), next)
	history := append([]any{start}, output...)
	history = append(history, next)
	run("", history...)
	run("", history...) // the replayed response now owns the item index
	for i, body := range requests[3:] {
		items := Array(body["input"])
		if len(items) != len(want)+2 || Text(items[:len(want)]) != Text(want) {
			t.Fatalf("continuation %d changed the original prefix: %s", i, Text(items))
		}
		if Text(body) != Text(requests[3]) {
			t.Fatalf("continuation %d differed from previous_response_id", i)
		}
	}
	// A single item reference must not recover its omitted sibling's private data.
	run("", Object{"type": "item_reference", "id": Map(output[0])["id"]}, next)
	if got := requests[len(requests)-1]["input"]; Text(got) != Text([]any{want[1], want[3], next}) {
		t.Fatalf("partial replay = %v", got)
	}
	run("", output[0], next, output[1])
	if got := requests[len(requests)-1]["input"]; Text(got) != Text([]any{want[1], want[3], next, want[2], want[4]}) {
		t.Fatalf("tool result moved past an inserted user message: %v", got)
	}
	if searches != 3 {
		t.Fatalf("replay executed additional searches: %d", searches)
	}
}

func TestMixedClientToolAndSSE(t *testing.T) {
	rounds := 0
	executorCalls := 0
	runner := Runner{Store: &Store{}, Executor: Executor{Native: func(context.Context, contract.BuiltinTool, Object) (Object, error) {
		executorCalls++
		return modelResponse(Object{"type": "web_search_call", "id": "ws_remote", "status": "completed", "action": Object{"type": "search", "query": "hello", "sources": []any{}}}, message("Found result")), nil
	}}}
	runner.Model = func(_ context.Context, body Object) (Object, error) {
		rounds++
		return modelResponse(generatedCall(body, Object{"action": "search", "query": "hello"}), Object{"type": "function_call", "id": "fc_client", "call_id": "call_client", "name": "read_file", "arguments": `{"path":"a"}`, "status": "completed"}), nil
	}
	settings := &contract.BuiltinTools{WebSearch: contract.BuiltinTool{Enabled: true, Backend: "upstream", ServiceID: "service_test", Model: "search-model"}}
	input := Object{"model": "main", "input": "Search and read", "stream": true, "tools": []any{Object{"type": "web_search"}, Object{"type": "function", "name": "read_file", "parameters": Object{"type": "object"}}}}
	w := httptest.NewRecorder()
	if err := runner.Run(context.Background(), w, "p", input, settings); err != nil {
		t.Fatal(err)
	}
	if rounds != 1 || executorCalls != 1 || strings.Count(w.Body.String(), "event: response.completed\n") != 1 {
		t.Fatal(w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "read_file") || strings.Contains(w.Body.String(), `"name":"tool_`) {
		t.Fatal("private function leaked or client function disappeared")
	}
	previous := -1
	var response Object
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		event := decode(t, strings.TrimPrefix(line, "data: "))
		if event["type"] == "response.completed" {
			response = Map(event["response"])
		}
		n := int(event["sequence_number"].(float64))
		if n != previous+1 {
			t.Fatal("event sequence", n, previous)
		}
		previous = n
	}
	result := Object{"type": "function_call_output", "call_id": "call_client", "output": "file contents"}
	continuation, err := runner.Store.Prepare("p", Object{"model": "main", "previous_response_id": response["id"], "input": []any{result}})
	if err != nil {
		t.Fatal(err)
	}
	history := append([]any{Object{"role": "user", "content": input["input"]}}, Array(response["output"])...)
	replay, err := runner.Store.Prepare("p", Object{"model": "main", "input": append(history, result)})
	if err != nil || Text(replay.History) != Text(continuation.History) {
		t.Fatalf("mixed tool replay = %v, want %v, error = %v", replay.History, continuation.History, err)
	}
}

func TestToolFailureLimitAndCancellation(t *testing.T) {
	settings := &contract.BuiltinTools{WebSearch: toolConfig()}
	count := 0
	runner := Runner{Store: &Store{}, Executor: Executor{Secrets: testSecrets{}, Client: testClient(t, func(*http.Request) Object { count++; return Object{"results": []any{}} })}, Model: func(_ context.Context, body Object) (Object, error) {
		return modelResponse(generatedCall(body, Object{"action": "search", "query": "again"})), nil
	}}
	input := Object{"model": "main", "input": "Search", "stream": true, "tools": []any{Object{"type": "web_search"}}}
	w := httptest.NewRecorder()
	err := runner.Run(context.Background(), w, "p", input, settings)
	if err == nil || count != 8 || !strings.Contains(w.Body.String(), "event: response.failed") || strings.Contains(w.Body.String(), "event: response.completed") {
		t.Fatal(count, err, w.Body.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := count
	if err := runner.Run(ctx, httptest.NewRecorder(), "p", input, settings); err == nil || count != before {
		t.Fatal("cancelled request executed tool")
	}
}

func TestModelFailureBeforeItsStreamLeavesTheAnswerToTheCaller(t *testing.T) {
	failure := errors.New("model request failed with HTTP 400")
	settings := &contract.BuiltinTools{WebSearch: toolConfig()}
	input := Object{"model": "main", "input": "Search", "stream": true, "tools": []any{Object{"type": "web_search"}}}
	runner := Runner{Store: &Store{}, StreamModel: func(context.Context, Object, func(Object) error) (Object, error) {
		return nil, failure
	}}
	w := httptest.NewRecorder()
	err := runner.Run(context.Background(), w, "p", input, settings)
	var streamed *StreamFailure
	if !errors.Is(err, failure) || errors.As(err, &streamed) || len(w.Header()) != 0 || w.Body.Len() != 0 {
		t.Fatal(err, w.Header(), w.Body.String())
	}
	// Once the model's stream has begun, the failure ends the public one.
	runner.StreamModel = func(_ context.Context, _ Object, emit func(Object) error) (Object, error) {
		if err := emit(Object{"type": "response.created", "response": Object{"status": "in_progress"}}); err != nil {
			return nil, err
		}
		return nil, failure
	}
	w = httptest.NewRecorder()
	err = runner.Run(context.Background(), w, "p", input, settings)
	if !errors.As(err, &streamed) || !strings.HasPrefix(w.Body.String(), "event: response.created\n") || !strings.Contains(w.Body.String(), "event: response.failed\n") {
		t.Fatal(err, w.Body.String())
	}
}

func pngData(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestImageGenerationEditingAndNoRetry(t *testing.T) {
	encoded := pngData(t)
	requests := []string{}
	executor := Executor{Secrets: testSecrets{}, Client: testClient(t, func(r *http.Request) Object {
		requests = append(requests, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/edits") {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			defer r.MultipartForm.RemoveAll()
			if len(r.MultipartForm.File["image[]"]) != 1 {
				t.Fatal("missing reference image")
			}
		}
		return Object{"data": []any{Object{"b64_json": encoded}}}
	})}
	settings := &contract.BuiltinTools{ImageGeneration: toolConfig()}
	round := 0
	runner := Runner{Store: &Store{}, Executor: executor}
	runner.Model = func(_ context.Context, body Object) (Object, error) {
		round++
		if round%2 == 1 {
			return modelResponse(generatedCall(body, Object{"prompt": "Draw a circle"})), nil
		}
		return modelResponse(message("Here is the image.")), nil
	}
	input := Object{"model": "main", "input": "Draw", "tools": []any{Object{"type": "image_generation"}}}
	w := httptest.NewRecorder()
	if err := runner.Run(context.Background(), w, "p", input, settings); err != nil {
		t.Fatal(err)
	}
	response := decode(t, w.Body.String())
	input["previous_response_id"] = response["id"]
	input["input"] = "Make it blue"
	if err := runner.Run(context.Background(), httptest.NewRecorder(), "p", input, settings); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(requests) != "[/v1/images/generations /v1/images/edits]" {
		t.Fatal(requests)
	}
	calls := 0
	executor.Client = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { calls++; return nil, fmt.Errorf("lost response") })}
	if _, err := executor.Execute(context.Background(), toolConfig(), Invocation{Kind: "image_generation", Arguments: Object{"prompt": "draw"}, Options: Object{"type": "image_generation"}}); err == nil || calls != 1 {
		t.Fatal("image request retried", calls, err)
	}
}

func TestProviderImagesBackendUsesOnlyTheProviderHook(t *testing.T) {
	encoded := pngData(t)
	config := contract.BuiltinTool{Enabled: true, Backend: "service_images", ServiceID: "newapi_main", Model: "gpt-image-1"}
	for _, invalid := range []struct {
		kind   string
		config contract.BuiltinTool
	}{
		{"web_search", contract.BuiltinTool{Enabled: true, Backend: "service_images", ServiceID: "newapi_main", Model: "gpt-image-1"}},
		{"image_generation", contract.BuiltinTool{Enabled: true, Backend: "service_images", ServiceID: "newapi_main"}},
		{"image_generation", contract.BuiltinTool{Enabled: true, Backend: "service_images", Model: "gpt-image-1"}},
	} {
		if invalid.config.Validate(invalid.kind) == nil {
			t.Fatalf("%s accepted %+v", invalid.kind, invalid.config)
		}
	}
	requests := []string{}
	executor := Executor{
		Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			t.Fatal("provider Images backend used the external tool client")
			return nil, nil
		})},
		Images: func(_ context.Context, got contract.BuiltinTool, path, contentType string, body io.Reader) (Object, error) {
			if got.ServiceID != config.ServiceID {
				t.Fatalf("provider = %q", got.ServiceID)
			}
			data, _ := io.ReadAll(body)
			if !strings.Contains(string(data), "gpt-image-1") {
				t.Fatalf("image model missing from %s body", path)
			}
			requests = append(requests, path+" "+strings.Split(contentType, ";")[0])
			return Object{"data": []any{Object{"b64_json": encoded}}}, nil
		},
	}
	for _, images := range [][]string{nil, {"data:image/png;base64," + encoded}} {
		result, err := executor.Execute(context.Background(), config, Invocation{Kind: "image_generation", Arguments: Object{"prompt": "draw"}, Options: Object{"type": "image_generation"}, Images: images})
		if err != nil || len(result.Items) != 1 {
			t.Fatal(result, err)
		}
	}
	if fmt.Sprint(requests) != "[/images/generations application/json /images/edits multipart/form-data]" {
		t.Fatal(requests)
	}
}

func TestProviderSearchBackendSendsCodexSearchCommands(t *testing.T) {
	config := contract.BuiltinTool{Enabled: true, Backend: "service_search", ServiceID: "newapi_main", Model: "gpt-5.5"}
	for _, invalid := range []struct {
		kind   string
		config contract.BuiltinTool
	}{
		{"image_generation", contract.BuiltinTool{Enabled: true, Backend: "service_search", ServiceID: "newapi_main", Model: "gpt-5.5"}},
		{"web_search", contract.BuiltinTool{Enabled: true, Backend: "service_search", ServiceID: "newapi_main"}},
		{"web_search", contract.BuiltinTool{Enabled: true, Backend: "service_search", Model: "gpt-5.5"}},
	} {
		if invalid.config.Validate(invalid.kind) == nil {
			t.Fatalf("%s accepted %+v", invalid.kind, invalid.config)
		}
	}
	var bodies []Object
	executor := Executor{
		Client: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			t.Fatal("provider search backend used the external tool client")
			return nil, nil
		})},
		Search: func(_ context.Context, got contract.BuiltinTool, body Object) (Object, error) {
			if got.ServiceID != config.ServiceID {
				t.Fatalf("provider = %q", got.ServiceID)
			}
			bodies = append(bodies, body)
			return Object{"output": "Results [turn0search0]", "results": []any{
				Object{"type": "text_result", "ref_id": "turn0search0", "url": "https://go.dev/doc/", "title": "Go docs"},
				Object{"type": "text_result", "ref_id": "turn0search1", "url": "file:///etc/passwd"},
			}}, nil
		},
	}
	options := Object{"type": "web_search", "search_context_size": "high", "filters": Object{"allowed_domains": []any{"go.dev"}}, "user_location": Object{"type": "approximate", "country": "US"}}
	result, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: Object{"action": "search", "query": "go release notes"}, Options: options})
	if err != nil || len(result.Items) != 1 {
		t.Fatal(result, err)
	}
	// Only public pages become sources, and the model gets each one's URL
	// beside the reference ID the output uses.
	if len(result.Sources) != 1 || result.Sources[0]["url"] != "https://go.dev/doc/" || !strings.Contains(result.Output, `"ref_id":"turn0search0","title":"Go docs","url":"https://go.dev/doc/"`) || !strings.Contains(result.Output, `"output":"Results [turn0search0]"`) {
		t.Fatal(result.Sources, result.Output)
	}
	if action := Map(result.Items[0]["action"]); action["type"] != "search" || action["query"] != "go release notes" {
		t.Fatal(result.Items[0])
	}
	for _, call := range []Object{
		{"action": "open", "url": "https://go.dev/doc/"},
		{"action": "find", "url": "https://go.dev/doc/", "pattern": "generics"},
	} {
		if _, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: call, Options: Object{"type": "web_search"}}); err != nil {
			t.Fatal(call, err)
		}
	}
	want := []string{
		`{"commands":{"search_query":[{"q":"go release notes"}]},"model":"gpt-5.5","settings":{"filters":{"allowed_domains":["go.dev"]},"search_context_size":"high","user_location":{"country":"US","type":"approximate"}}}`,
		`{"commands":{"open":[{"ref_id":"https://go.dev/doc/"}]},"model":"gpt-5.5"}`,
		`{"commands":{"find":[{"pattern":"generics","ref_id":"https://go.dev/doc/"}]},"model":"gpt-5.5"}`,
	}
	ids := map[string]bool{}
	for index, body := range bodies {
		id := String(body["id"])
		if len(id) != 36 || id[14] != '4' || ids[id] {
			t.Fatalf("session ID %q", id)
		}
		ids[id] = true
		delete(body, "id")
		if got := Text(body); index >= len(want) || got != want[index] {
			t.Fatalf("request %d = %s", index, got)
		}
	}
	if len(bodies) != len(want) {
		t.Fatal(len(bodies))
	}
	for _, call := range []Object{
		{"action": "open", "url": "turn0search0"},
		{"action": "find", "url": "https://go.dev/doc/"},
		{"action": "search", "query": " "},
		{"action": "click", "url": "https://go.dev/doc/"},
	} {
		if _, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: call, Options: Object{"type": "web_search"}}); err == nil {
			t.Fatalf("%v was sent", call)
		}
	}
	executor.Search = func(context.Context, contract.BuiltinTool, Object) (Object, error) {
		return Object{"results": []any{}}, nil
	}
	if _, err := executor.Execute(context.Background(), config, Invocation{Kind: "web_search", Arguments: Object{"action": "search", "query": "go"}, Options: Object{"type": "web_search"}}); err == nil {
		t.Fatal("an answer without output was accepted")
	}
}

func TestStateExpiryAndBudget(t *testing.T) {
	now := time.Now()
	store := &Store{Now: func() time.Time { return now }, Limit: 500}
	state := State{History: []any{Object{"role": "user", "content": "hello"}}, Replacements: map[string][]any{"ws_tool_test": {Object{"type": "function_call"}}}, Images: map[string][]string{}}
	if err := store.Put("a", "resp_tool_a", state); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("b", "ws_tool_test"); err == nil {
		t.Fatal("cross-token item access")
	}
	now = now.Add(StateTTL)
	if _, err := store.Get("a", "resp_tool_a"); err == nil {
		t.Fatal("expired state accessible")
	}
	state.History = []any{strings.Repeat("x", 1000)}
	if store.Put("a", "large", state) == nil {
		t.Fatal("oversized state retained")
	}
}

func TestReplayPublicSearchWithoutPrivateState(t *testing.T) {
	const id = "ws_tool_old"
	store := &Store{}
	private := State{Model: "main", ServiceID: "private-provider", Replacements: map[string][]any{id: {Object{"output": "private result"}}}}
	if err := store.Put("owner", "resp_tool_old", private); err != nil {
		t.Fatal(err)
	}
	for _, action := range []Object{
		{"type": "search", "query": "docs", "sources": []any{Object{"type": "url", "url": "https://example.com/docs"}}},
		{"type": "open_page", "url": "https://example.com/docs"},
		{"type": "find_in_page", "url": "https://example.com/docs", "pattern": "install"},
	} {
		item := Object{"type": "web_search_call", "id": id, "status": "completed", "action": action}
		state, err := store.Prepare("reader", Object{"model": "main", "input": []any{item}})
		if err != nil || len(state.History) != 2 || state.ServiceID != "" || len(state.Replacements) != 0 ||
			len(state.Sources) != 1 || state.Sources[0]["url"] != "https://example.com/docs" {
			t.Fatalf("public replay: state=%v err=%v", state, err)
		}
		call, output := Map(state.History[0]), Map(state.History[1])
		again, err := store.Prepare("reader", Object{"model": "main", "input": []any{item}})
		if err != nil || Text(again.History) != Text(state.History) {
			t.Fatalf("public replay changed across turns: %v", err)
		}
		conflict, err := store.Prepare("reader", Object{"model": "main",
			"tools": []any{Object{"type": "function", "name": "tool_web_search"}},
			"input": []any{item, Object{"type": "function_call", "name": "client", "call_id": call["call_id"]}}})
		if err != nil || Map(conflict.History[0])["name"] != "tool_web_search_1" || Map(conflict.History[0])["call_id"] == call["call_id"] {
			t.Fatalf("public replay collided with a client call: %v %v", conflict.History, err)
		}
		args := decode(t, String(call["arguments"]))
		result := decode(t, String(output["output"]))
		if call["type"] != "function_call" || output["type"] != "function_call_output" || String(call["call_id"]) == "" ||
			call["call_id"] != output["call_id"] || result["status"] != "completed" || args["sources"] != nil ||
			Text(result["sources"]) != Text(action["sources"]) {
			t.Fatalf("unexpected replayed pair: %v, %v", call, output)
		}
		wantVerb := map[string]string{"search": "search", "open_page": "open", "find_in_page": "find"}[String(action["type"])]
		if args["action"] != wantVerb {
			t.Fatalf("recovered arguments = %v, want action %q", args, wantVerb)
		}
		for _, key := range []string{"query", "url", "pattern"} {
			if args[key] != action[key] {
				t.Fatalf("recovered argument %s = %v, want %v", key, args[key], action[key])
			}
		}
	}
	for _, item := range []Object{
		{"type": "item_reference", "id": id},
		{"type": "web_search_call", "id": id, "status": "completed"},
		{"type": "web_search_call", "id": id, "status": "in_progress", "action": Object{"type": "search", "query": "docs"}},
		{"type": "image_generation_call", "id": "ig_tool_old", "status": "completed"},
	} {
		if _, err := store.Prepare("reader", Object{"model": "main", "input": []any{item}}); !errors.Is(err, ErrStateUnavailable) {
			t.Fatalf("unresolved item %v: %v", item, err)
		}
	}
}

func TestReplayPublicSearchAfterChangingRoute(t *testing.T) {
	const id = "ws_tool_old"
	const page = "https://example.com/docs"
	item := Object{"type": "web_search_call", "id": id, "status": "completed", "action": Object{"type": "open_page", "url": page}}
	for _, tc := range []struct{ name, oldModel, oldService string }{
		{"model changed", "other-model", "current-provider"},
		{"provider changed", "current-model", "other-provider"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &Store{}
			old := State{Model: tc.oldModel, ServiceID: tc.oldService, Replacements: map[string][]any{
				id: {"private search result"}, "ig_tool_old": {"private image"},
			}}
			if err := store.Put("user", "resp_tool_old", old); err != nil {
				t.Fatal(err)
			}
			active := State{Model: "current-model", ServiceID: "current-provider", Replacements: map[string][]any{"ws_tool_current": {"current result"}}, Sources: []Object{{"url": "https://example.com/current"}}}
			if err := store.Put("user", "resp_tool_current", active); err != nil {
				t.Fatal(err)
			}
			prepare := func(input ...any) (State, error) {
				return store.Prepare("user", Object{"model": active.Model, "previous_response_id": "resp_tool_current", "input": input})
			}
			state, err := prepare(item, Object{"type": "item_reference", "id": "ws_tool_current"})
			if err != nil || len(state.History) != 3 || state.ServiceID != active.ServiceID || state.Model != active.Model ||
				Map(state.History[0])["type"] != "function_call" || state.History[2] != "current result" ||
				len(state.Sources) != 2 || state.Sources[1]["url"] != page || strings.Contains(Text(state), "private") {
				t.Fatalf("replayed state = %+v, error = %v", state, err)
			}
			for _, reference := range []Object{{"id": id, "type": "item_reference"}, {"id": "ig_tool_old", "type": "image_generation_call", "status": "completed"}} {
				if _, err := prepare(reference); err == nil {
					t.Fatalf("accepted private replay %+v", reference)
				}
			}
		})
	}
}

func TestTextStreamsBeforeModelFinishes(t *testing.T) {
	w := httptest.NewRecorder()
	item := message("Hello")
	runner := Runner{Store: &Store{}, StreamModel: func(_ context.Context, _ Object, emit func(Object) error) (Object, error) {
		for _, event := range []Object{
			{"type": "response.output_item.added", "output_index": float64(0), "item": Object{"id": item["id"], "type": "message", "role": "assistant", "status": "in_progress", "content": []any{}}},
			{"type": "response.output_text.delta", "output_index": float64(0), "item_id": item["id"], "content_index": float64(0), "delta": "Hello"},
			{"type": "response.output_item.done", "output_index": float64(0), "item": item},
		} {
			if err := emit(event); err != nil {
				return nil, err
			}
		}
		if !strings.Contains(w.Body.String(), `"delta":"Hello"`) {
			t.Fatal("text buffered until final response")
		}
		return modelResponse(item), nil
	}}
	if err := runner.Run(context.Background(), w, "p", Object{"model": "main", "input": "Hi", "stream": true}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Count(w.Body.String(), `"delta":"Hello"`) != 1 || strings.Count(w.Body.String(), "event: response.output_item.done\n") != 1 {
		t.Fatal("duplicate stream items", w.Body.String())
	}
}
