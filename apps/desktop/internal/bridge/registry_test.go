package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type pluginService struct{}

func (pluginService) PluginAsset(ctx context.Context, req PluginAssetRequest) (PluginAssetResponse, error) {
	if CallerLabel(ctx) != "main" {
		return PluginAssetResponse{}, ErrUnauthorized
	}
	return PluginAssetResponse{Content: req.Key}, nil
}

func (pluginService) hidden() {}

type otherPluginService struct{ pluginService }

func TestServiceRegistration(t *testing.T) {
	var r registry
	if err := r.Bind(&pluginService{}); err != nil {
		t.Fatal(err)
	}
	asset := r.lookup(MethodPluginAsset)
	if asset == nil || r.lookup("pluginService.PluginAsset") != nil || r.lookup("pluginService.hidden") != nil || len(r.methods) != 1 {
		t.Fatal("unexpected method exposure")
	}
	for _, svc := range []any{nil, (*pluginService)(nil), 42, struct{}{}, pluginService{}, otherPluginService{}} {
		if err := r.Bind(svc); err == nil {
			t.Errorf("accepted %T", svc)
		}
	}
	for _, fn := range []any{nil, (func())(nil), 0, func() (int, int) { return 0, 0 }, func(chan int) {}, func(string, context.Context) {}, func() func() { return nil }} {
		if err := r.HandleFunc("test", fn); err == nil {
			t.Errorf("accepted %T", fn)
		}
	}
	if err := r.HandleFunc(MethodPluginAsset, func() {}); err == nil || len(r.methods) != 1 {
		t.Fatal("conflict overwrote or partially registered a service")
	}
}

func TestMethodShapes(t *testing.T) {
	ctx := ContextWithCaller(t.Context(), Caller{Label: "main"})
	called := 0
	check := func(ctx context.Context) {
		called++
		if CallerLabel(ctx) != "main" {
			t.Error("missing native caller")
		}
	}
	for _, fn := range []any{
		func() { called++ }, func() error { called++; return nil }, func() int { called++; return 42 }, func() (int, error) { called++; return 42, nil },
		func(ctx context.Context) { check(ctx) }, func(ctx context.Context) error { check(ctx); return nil },
		func(ctx context.Context) int { check(ctx); return 42 }, func(ctx context.Context) (int, error) { check(ctx); return 42, nil },
	} {
		var r registry
		if err := r.HandleFunc("test", fn); err != nil {
			t.Fatal(err)
		}
		m := r.lookup("test")
		got, err := m.invoke(ctx, nil)
		if err != nil || (m.result != nil && got != 42) || (m.result == nil && got != nil) {
			t.Errorf("%T returned %v %v", fn, got, err)
		}
	}
	if called != 8 {
		t.Errorf("got %d calls", called)
	}
}

func TestPositionalArguments(t *testing.T) {
	var r registry
	err := r.HandleFunc("test", func(n int, s *string, rest ...int) (int, error) {
		if s != nil {
			return 0, errors.New("want null")
		}
		for _, v := range rest {
			n += v
		}
		return n, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m := r.lookup("test")
	for _, tc := range []struct {
		args string
		want int
		err  bool
	}{
		{"[1]", 1, false}, {"[1,null,2,3]", 6, false}, {`["secret"]`, 0, true}, {"[1,false]", 0, true}, {"[1,null,{}]", 0, true},
	} {
		var args []json.RawMessage
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatal(err)
		}
		got, err := m.invoke(t.Context(), args)
		if tc.err && !errors.Is(err, errInvalidArgs) || !tc.err && (err != nil || got != tc.want) {
			t.Errorf("%s: %v %v", tc.args, got, err)
		}
	}
}

// Check source signatures without linking the native UI into a bridge test or
// introducing an import cycle with control. Context and error stay on the Go
// side. All other arguments and the return value must match the typed client.
func TestServiceSignatures(t *testing.T) {
	client := readSource(t, "../../src/native-host/bindings.ts")
	binding := regexp.MustCompile(`(?ms)^  \w+\(\s*([^()]*)\)\s*:\s*Promise<([^{}]+?)>\s*\{\s*return (?:rpc\.)?call\(\s*"(\w+\.\w+)"`)
	signatures := map[string]string{}
	for _, m := range binding.FindAllStringSubmatch(string(client), -1) {
		var args []string
		for arg := range strings.SplitSeq(m[1], ",") {
			// The abort signal stays in the renderer, like context.Context in Go.
			if m[3] == "Services.TestService" && strings.TrimSpace(arg) == "signal?: AbortSignal" {
				continue
			}
			if _, typ, ok := strings.Cut(arg, ":"); ok {
				typ = strings.TrimSpace(typ)
				// The service validates these string unions on receipt.
				if strings.HasPrefix(m[3], "Connect.") {
					switch typ {
					case "ConnectMode", "ConnectRole", "ConnectRoutePreference", "BatchStrategyWire":
						typ = "string"
					}
				}
				args = append(args, typ)
			}
		}
		signatures[m[3]] = "(" + strings.Join(args, ", ") + ") => " + m[2]
	}
	if len(signatures) != 188 {
		t.Fatalf("read %d method signatures", len(signatures))
	}
	for _, dir := range []string{"../..", "../host", "../ui", "../control", "../raw", "../updates"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			src, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range src.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv == nil || !fn.Name.IsExported() {
					continue
				}
				method := strings.TrimPrefix(types.ExprString(fn.Recv.List[0].Type), "*") + "." + fn.Name.Name
				expected, ok := signatures[method]
				if !ok {
					continue
				}
				params := fieldTypes(fn.Type.Params)
				if len(params) > 0 && params[0] == "context.Context" {
					params = params[1:]
				}
				for i, name := range params {
					params[i] = clientType(name)
				}
				results := fieldTypes(fn.Type.Results)
				if n := len(results); n > 0 && results[n-1] == "error" {
					results = results[:n-1]
				}
				ret := "void"
				if len(results) == 1 {
					ret = clientType(results[0])
				}
				got := "(" + strings.Join(params, ", ") + ") => " + ret
				if len(results) > 1 || got != expected {
					t.Errorf("%s: Go %s, client %s", method, got, expected)
				}
				delete(signatures, method)
			}
		}
	}
	for name := range signatures {
		t.Errorf("missing Go method %s", name)
	}
}

func fieldTypes(fields *ast.FieldList) []string {
	var names []string
	if fields != nil {
		for _, field := range fields.List {
			for range max(1, len(field.Names)) {
				names = append(names, types.ExprString(field.Type))
			}
		}
	}
	return names
}

func clientType(name string) string {
	switch name {
	case "bool":
		return "boolean"
	case "float64", "int", "int64", "uint64", "uint32":
		return "number"
	// Custom MarshalJSON types are opaque in the original client.
	case "json.RawMessage", "any", "cc.Client", "cc.BatchOutcome", "imports.Notice":
		return "unknown"
	}
	if elem, ok := strings.CutPrefix(name, "*"); ok {
		return clientType(elem) + " | null"
	}
	if elem, ok := strings.CutPrefix(name, "[]"); ok {
		return clientType(elem) + "[]"
	}
	if elem, ok := strings.CutPrefix(name, "map[string]"); ok {
		return "Record<string, " + clientType(elem) + ">"
	}
	return name[strings.LastIndexByte(name, '.')+1:]
}
