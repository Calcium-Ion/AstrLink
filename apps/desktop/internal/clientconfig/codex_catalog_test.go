package clientconfig

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

type catalogGateway struct {
	Gateway
	origin   string
	mu       sync.Mutex
	requests [][]string
}

func (g *catalogGateway) Session() (string, string, bool) { return g.origin, "test session", true }
func (g *catalogGateway) RevealAccessToken(_ context.Context, id string) (string, error) {
	return "test-" + id, nil
}
func (g *catalogGateway) ResolveModels(_ context.Context, query contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	if query.Protocol != contract.ProtocolOpenAIResponses || !query.Streaming {
		return nil, errors.New("wrong Codex route")
	}
	id, models := query.TokenID, query.Models
	g.mu.Lock()
	g.requests = append(g.requests, slices.Clone(models))
	g.mu.Unlock()
	level := "high"
	input := `["text","image"]`
	if id == "two" {
		level = "medium"
		input = `["text"]`
	}
	return map[string]json.RawMessage{
		"native":        json.RawMessage(`{"context_tokens":200000,"reasoning":false}`),
		"official":      json.RawMessage(`{"reasoning":true,"reasoning_levels":["` + level + `"],"input":` + input + `}`),
		"missing-field": json.RawMessage(`{"reasoning":true,"reasoning_levels":["low"],"input":["text"]}`),
		"missing-input": json.RawMessage(`{"reasoning":true,"reasoning_levels":["high"],"input":` + input + `}`),
		"null-input":    json.RawMessage(`{"input":["image"]}`),
	}, nil
}

func TestCodexCatalogScopesNativeAndBulkOfficialChoices(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get(contract.CodexUpstreamCatalogHeader) != "1" || r.URL.Query().Get("client_version") == "" {
			t.Error("invalid local discovery request")
		}
		if r.Header.Get("Authorization") == "Bearer test-two" {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-one" {
			t.Error("wrong test credential")
		}
		_, _ = w.Write([]byte(`{
			"native":{"slug":"original","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"high"}],"input_modalities":["text"]},
			"empty":{"slug":"empty","supported_reasoning_levels":[],"input_modalities":[]},
			"missing-field":{"slug":"missing-field","input_modalities":["image"]},
			"missing-input":{"slug":"routed-model","supported_reasoning_levels":[]},
			"null-input":{"slug":"null-input","supported_reasoning_levels":[],"input_modalities":null}
		}`))
	}))
	defer srv.Close()
	g := &catalogGateway{origin: srv.URL}
	cache := CodexCatalogCache{}
	ids := []string{"native", "empty", "official", "missing-field", "missing-input", "null-input", "unknown"}
	lookup := func(token string) Catalog {
		t.Helper()
		details, err := cache.Load(t.Context(), g, token, srv.URL, ids)
		if err != nil {
			t.Fatal(err)
		}
		return details
	}
	first := lookup("one")
	if first["native"].ContextWindow == nil || *first["native"].ContextWindow != 200000 || !slices.Equal(first["native"].CodexReasoning().Levels, []string{"high"}) || first["empty"].CodexReasoning().Levels == nil || len(first["empty"].CodexReasoning().Levels) != 0 || first["unknown"].CodexReasoning().Default != nil || !slices.Equal(first["missing-field"].CodexReasoning().Levels, []string{"low"}) {
		t.Fatalf("wrong choices: %+v", first)
	}
	if r := first["empty"].CodexReasoning().Reasoning; r == nil || *r {
		t.Fatalf("an empty native declaration must read as not adjustable: %+v", first["empty"].CodexReasoning())
	}
	if r := first["native"].CodexReasoning().Reasoning; r == nil || !*r {
		t.Fatalf("a native declaration with levels must read as adjustable: %+v", first["native"].CodexReasoning())
	}
	partial := first["missing-input"]
	if !slices.Equal(first["null-input"].Input, []string{"image"}) {
		t.Fatalf("missing route metadata for a null input declaration: %+v", first["null-input"])
	}
	if !slices.Equal(partial.Input, []string{"text", "image"}) || !partial.ReasoningKnown || partial.HasReasoning || len(partial.CodexReasoning().Levels) != 0 {
		t.Fatalf("filling inputs changed the upstream reasoning declaration: %+v", partial)
	}
	if len(g.requests) != 1 || !slices.Equal(g.requests[0], ids) {
		t.Fatalf("wanted one bulk lookup for missing declarations, got %v", g.requests)
	}
	_ = lookup("one")
	if requests.Load() != 1 || len(g.requests) != 1 {
		t.Fatal("re-fetched same choices during the write")
	}
	other := lookup("two")
	if !slices.Equal(other["missing-input"].Input, []string{"text"}) || !slices.Equal(other["official"].Input, []string{"text"}) {
		t.Fatalf("wrong input modalities for the second token: %+v", other)
	}
	if requests.Load() != 2 || len(other["native"].CodexReasoning().Levels) != 0 || !slices.Equal(other["official"].CodexReasoning().Levels, []string{"medium"}) {
		t.Fatal("capabilities crossed token scopes")
	}
}

type routedCatalogGateway struct {
	catalogGateway
	responsesEnabled atomic.Bool
}

func (g *routedCatalogGateway) ResolveModels(ctx context.Context, query contract.ModelMetadataQuery) (map[string]json.RawMessage, error) {
	if !g.responsesEnabled.Load() {
		return nil, nil
	}
	return g.catalogGateway.ResolveModels(ctx, query)
}

func TestCodexCatalogRefreshesInputsAfterEnablingResponses(t *testing.T) {
	g := &routedCatalogGateway{}
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		if g.responsesEnabled.Load() {
			_, _ = w.Write([]byte(`{"native":{"slug":"native","input_modalities":["image"]}}`))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	g.origin = server.URL
	var cache CodexCatalogCache
	check := func(native, official string) {
		t.Helper()
		details, err := cache.Load(t.Context(), g, "one", g.origin, []string{"native", "official"})
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]string{"native": native, "official": official} {
			info := details[id]
			entry, err := contract.CodexCatalogEntry(id, info.CodexCatalog, nil, 0, info.Input...)
			var model struct {
				Input json.RawMessage `json:"input_modalities"`
			}
			if err != nil || json.Unmarshal(entry, &model) != nil || string(model.Input) != want {
				t.Fatalf("%s inputs = %s, error = %v; want %s", id, model.Input, err, want)
			}
		}
	}
	check(`["text"]`, `["text"]`)
	g.responsesEnabled.Store(true)
	cache.Invalidate()
	check(`["image"]`, `["text","image"]`)
	check(`["image"]`, `["text","image"]`)
	if reads.Load() != 2 {
		t.Fatalf("discovery reads = %d, want one before and one after the patch", reads.Load())
	}
}

func TestCodexCatalogDiscardsDiscoveryInvalidatedInFlight(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte("{}"))
			return
		}
		_, _ = w.Write([]byte(`{"vision":{"slug":"vision","input_modalities":["image"]}}`))
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var cache CodexCatalogCache
	done := make(chan error, 1)
	go func() {
		result, err := cache.Load(ctx, &catalogGateway{origin: server.URL}, "one", server.URL, []string{"vision"})
		if err == nil && result["vision"].CodexCatalog == nil {
			err = errors.New("catalog returned the invalidated declaration")
		}
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("load returned before discovery: %v", err)
	}
	cache.Invalidate()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type twoFileSpec struct{ Spec }
type plainConfigFile struct{}

func (plainConfigFile) Format() format.Format { return format.JSONFormat{} }
func (twoFileSpec) Files() []File             { return []File{plainConfigFile{}, plainConfigFile{}} }

func TestRestoreRollsBackWhenCompanionChangedDuringCommit(t *testing.T) {
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "config.toml"), filepath.Join(dir, "catalog.json")}
	if err := os.WriteFile(paths[0], []byte("written config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[1], []byte("new user edit"), 0600); err != nil {
		t.Fatal(err)
	}
	err := commitFiles(New(twoFileSpec{}), paths, []*string{Some("written config"), Some("written catalog")}, []*string{nil, nil}, false)
	if err == nil {
		t.Fatal("stale restore succeeded")
	}
	for i, want := range []string{"written config", "new user edit"} {
		got, err := os.ReadFile(paths[i])
		if err != nil || string(got) != want {
			t.Fatalf("file %d = %q (%v)", i, got, err)
		}
	}
}

func TestCodexCatalogConcurrentLoadsShareOneDiscoveryRead(t *testing.T) {
	var requests atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		<-release
		_, _ = w.Write([]byte(`{"native":{"slug":"native","supported_reasoning_levels":[{"effort":"high"}]}}`))
	}))
	defer srv.Close()
	g := &catalogGateway{origin: srv.URL}
	cache := CodexCatalogCache{}
	const callers = 8
	errs := make(chan error, callers)
	for range callers {
		go func() {
			details, err := cache.Load(t.Context(), g, "one", srv.URL, []string{"native"})
			if err == nil && !slices.Equal(details["native"].CodexReasoning().Levels, []string{"high"}) {
				err = errors.New("wrong levels")
			}
			errs <- err
		}()
	}
	// A caller blocked behind the read can still give up.
	cancelled, cancel := context.WithCancel(t.Context())
	cancelledDone := make(chan error, 1)
	go func() {
		_, err := cache.Load(cancelled, g, "one", srv.URL, []string{"native"})
		cancelledDone <- err
	}()
	cancel()
	select {
	case err := <-cancelledDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller: %v", err)
		}
	case err := <-errs:
		t.Fatalf("a caller finished before the discovery read was released: %v", err)
	}
	close(release)
	for range callers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("discovery read %d times, want once", n)
	}
}
