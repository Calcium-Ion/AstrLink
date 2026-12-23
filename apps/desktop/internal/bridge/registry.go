package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	jsonv2 "encoding/json/v2"
)

// registry is populated only by the host's explicit Bind and HandleFunc calls.
// Registration is atomic, so a conflict never leaves half a service reachable.
type registry struct {
	mu      sync.RWMutex
	methods map[string]*method
}

type method struct {
	fn          reflect.Value
	withContext bool
	params      []reflect.Type
	result      reflect.Type
	hasError    bool
	replyBytes  int
}

var (
	contextType = reflect.TypeFor[context.Context]()
	errorType   = reflect.TypeFor[error]()
	assetType   = reflect.TypeFor[func(context.Context, PluginAssetRequest) (PluginAssetResponse, error)]()
)

func (r *registry) Bind(services ...any) error {
	batch := make(map[string]*method)
	for _, svc := range services {
		v := reflect.ValueOf(svc)
		if !v.IsValid() || v.Kind() == reflect.Pointer && v.IsNil() {
			return errors.New("bridge: nil service")
		}
		t := v.Type()
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Name() == "" || v.NumMethod() == 0 {
			return fmt.Errorf("bridge: %v must be a named service with exported methods", t)
		}
		for i := range v.NumMethod() {
			name := v.Type().Method(i).Name
			fn := v.Method(i)
			key := t.Name() + "." + name
			// This transport operation has a single wire name outside the
			// frozen service API.
			if name == "PluginAsset" && fn.Type() == assetType {
				key = MethodPluginAsset
			}
			m, err := newMethod(fn)
			if err != nil {
				return fmt.Errorf("bridge: %s: %w", key, err)
			}
			m.replyBytes = serviceReplyBytes(key)
			if batch[key] != nil {
				return fmt.Errorf("bridge: duplicate method %s", key)
			}
			batch[key] = m
		}
	}
	return r.register(batch)
}

// Mirror control.BodyLimit without importing control (which imports bridge).
// Allow for the escaped document and request IDs and the rest of the header.
// Plugin assets are strings, so their JSON can be larger than the Core body.
func serviceReplyBytes(name string) int {
	const header = 2 << 10
	if controlMethod(name) {
		return 0
	}
	switch name {
	case "Services.ListServices":
		// The service combines multiple separately bounded Core pages.
		return MaxEnvelopeBytes
	case "Records.GetRequestAuditContent", "Records.GetRequestConversationContent", "Records.GetRequestContextTexts":
		return 96<<20 + header
	case "Records.GetRequestSession", "AgentTools.RelayDetail", MethodPluginAsset:
		return 64<<20 + header
	default:
		return 8<<20 + header
	}
}

// These operations have fixed, small replies and do no Core I/O. In
// particular Stop must be able to cancel the calls occupying the queue.
func controlMethod(name string) bool {
	return name == MethodWindowControl || name == MethodWindowDragRegions || name == "Services.CancelServiceTest"
}

func (r *registry) HandleFunc(name string, fn any) error {
	if name == "" || strings.TrimSpace(name) != name {
		return errors.New("bridge: invalid method name")
	}
	m, err := newMethod(reflect.ValueOf(fn))
	if err != nil {
		return fmt.Errorf("bridge: %s: %w", name, err)
	}
	// Custom handlers have no service body limit.
	if !controlMethod(name) {
		m.replyBytes = MaxEnvelopeBytes
	}
	return r.register(map[string]*method{name: m})
}

func (r *registry) register(batch map[string]*method) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range batch {
		if r.methods[name] != nil {
			return fmt.Errorf("bridge: duplicate method %s", name)
		}
	}
	if r.methods == nil {
		r.methods = make(map[string]*method)
	}
	maps.Copy(r.methods, batch)
	return nil
}

// Methods returns a sorted snapshot of the registered wire names.
func (r *registry) Methods() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Sorted(maps.Keys(r.methods))
}

func (r *registry) lookup(name string) *method {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.methods[name]
}

func newMethod(fn reflect.Value) (*method, error) {
	if fn.Kind() != reflect.Func || fn.IsNil() {
		return nil, errors.New("expected a non-nil function")
	}
	t := fn.Type()
	m := &method{fn: fn}
	for i := range t.NumIn() {
		arg := t.In(i)
		if i == 0 && arg == contextType {
			m.withContext = true
			continue
		}
		if !wireType(arg) {
			return nil, fmt.Errorf("unsupported argument %v", arg)
		}
		m.params = append(m.params, arg)
	}
	n := t.NumOut()
	if n > 0 && t.Out(n-1) == errorType {
		m.hasError = true
		n--
	}
	if n > 1 || n == 1 && !wireType(t.Out(0)) {
		return nil, errors.New("expected at most one JSON result and an optional error")
	}
	if n == 1 {
		m.result = t.Out(0)
	}
	return m, nil
}

func wireType(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Chan, reflect.Func, reflect.UnsafePointer, reflect.Complex64, reflect.Complex128:
		return false
	case reflect.Interface:
		return t.NumMethod() == 0
	default:
		return true
	}
}

func (m *method) invoke(ctx context.Context, args []json.RawMessage) (any, error) {
	variadic := m.fn.Type().IsVariadic()
	if !variadic && len(args) > len(m.params) {
		return nil, errInvalidArgs
	}
	in := make([]reflect.Value, 0, len(args)+1)
	if m.withContext {
		in = append(in, reflect.ValueOf(ctx))
	}
	for i, t := range m.params {
		end := i + 1
		if variadic && i == len(m.params)-1 {
			t = t.Elem()
			end = len(args)
		}
		for j := i; j < end; j++ {
			v := reflect.New(t)
			// Omitted optional arguments retain their Go zero value.
			if j < len(args) && jsonv2.Unmarshal(args[j], v.Interface(), jsonOptions) != nil {
				return nil, errInvalidArgs
			}
			in = append(in, v.Elem())
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := m.fn.Call(in)
	if m.hasError && !out[len(out)-1].IsNil() {
		return nil, out[len(out)-1].Interface().(error)
	}
	if m.result != nil {
		return out[0].Interface(), nil
	}
	return nil, nil
}
