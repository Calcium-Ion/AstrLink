// Package bridge defines the desktop protocol shared by the native host and
// the renderer. Window identity always comes from the native endpoint.
package bridge

import (
	"context"
	"encoding/json"
)

const (
	ProtocolVersion = 1

	KindReady    = "ready"
	KindCall     = "call"
	KindResult   = "result"
	KindError    = "error"
	KindEvent    = "event"
	KindCancel   = "cancel"
	KindChunk    = "chunk"
	KindChunkAck = "chunk_ack"

	InlineLimitBytes = 256 * 1024
	ChunkRawBytes    = 192 * 1024
	MaxEnvelopeBytes = 128 * 1024 * 1024
	maxActiveCalls   = 256

	MethodWindowControl     = "window.control"
	MethodWindowDragRegions = "window.dragRegions"
	MethodPluginAsset       = "plugin.asset"

	EventWindowFocus        = "window:focus"
	EventWindowResized      = "window:resized"
	EventWindowUpdateProbe  = "window:update-probe"
	EventWindowUpdateLock   = "window:update-lock"
	EventWindowUpdateUnlock = "window:update-unlock"
)

const (
	ErrCodeCommandFailed   = "command_failed"
	ErrCodeUnknownMethod   = "unknown_method"
	ErrCodeInvalidEnvelope = "invalid_envelope"
	ErrCodeInvalidArgs     = "invalid_args"
	ErrCodeUnauthorized    = "unauthorized"
	ErrCodeCanceled        = "canceled"
	ErrCodeTooLarge        = "too_large"
	ErrCodeInternal        = "internal"
)

// Envelope is one JSON message. Document correlates a ready handshake and
// subsequent messages with the same page. IDs are scoped to that document.
// Raw values preserve explicit nulls, empty collections and positional args.
type Envelope struct {
	Version  int      `json:"v"`
	Kind     string   `json:"kind"`
	Document string   `json:"document"`
	ID       string   `json:"id,omitempty"`
	IDs      []string `json:"ids,omitzero"` // KindCancel can target multiple calls atomically.

	Method  string            `json:"method,omitempty"`
	Args    []json.RawMessage `json:"args,omitzero"`
	Value   json.RawMessage   `json:"value,omitzero"`
	Code    string            `json:"code,omitempty"`
	Message string            `json:"message,omitempty"`
	Name    string            `json:"name,omitempty"`
	Payload json.RawMessage   `json:"payload,omitzero"`

	// Index zero must be present for the first chunk and its acknowledgement.
	// Size counts decoded envelope bytes. Data is a base64-encoded chunk.
	Index *int   `json:"index,omitzero"`
	Count int    `json:"count,omitzero"`
	Size  int    `json:"size,omitzero"`
	Data  string `json:"data,omitempty"`
}

type WindowControlAction = string

const (
	WindowControlClose          WindowControlAction = "close"
	WindowControlMinimize       WindowControlAction = "minimize"
	WindowControlToggleMaximize WindowControlAction = "toggleMaximize"
	WindowControlIsFocused      WindowControlAction = "isFocused"
	WindowControlIsMaximized    WindowControlAction = "isMaximized"
	WindowControlIsFullscreen   WindowControlAction = "isFullscreen"
	WindowControlUpdateProbe    WindowControlAction = "updateProbe"
)

type WindowControlRequest struct {
	Action string `json:"action"`
	Probe  string `json:"probe,omitempty"`
	Dirty  *bool  `json:"dirty,omitzero"`
}

type WindowControlResponse struct {
	Bool *bool `json:"bool,omitzero"`
}

type DragRegion struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type DragRegionsRequest struct {
	Regions          []DragRegion `json:"regions"`
	ViewportWidth    float64      `json:"viewportWidth"`
	ViewportHeight   float64      `json:"viewportHeight"`
	DevicePixelRatio float64      `json:"devicePixelRatio"`
}

type PluginAssetRequest struct {
	Key     string `json:"key"`
	File    string `json:"file"`
	Version string `json:"version"`
}

type PluginAssetResponse struct {
	Content  string `json:"content"`
	MIMEType string `json:"mimeType"`
}

// Caller identifies one native window generation. A reload or replacement
// invalidates the previous epoch, even if the label is reused.
type Caller struct {
	WindowID uint64
	Label    string
	Epoch    uint64
}

type callerKey struct{}

func ContextWithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

func CallerFromContext(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok
}

func CallerLabel(ctx context.Context) string {
	c, _ := CallerFromContext(ctx)
	return c.Label
}

// Endpoint belongs to one live page. Its context is canceled on teardown.
// Send posts one encoded envelope to that page.
type Endpoint interface {
	Caller() Caller
	Context() context.Context
	Send([]byte) error
}

// Router dispatches only explicitly registered services and built-in methods.
// Detach cancels outstanding calls and prevents delivery to a stale caller.
type Router interface {
	Bind(services ...any) error
	HandleFunc(method string, fn any) error
	Methods() []string
	Attach(ep Endpoint)
	Receive(ep Endpoint, raw string)
	Detach(caller Caller)
	Emit(caller Caller, event string, payload any) error
	EmitLabel(label string, event string, payload any) error
	Broadcast(event string, payload any) error
}

type routerOptions struct {
	maxEnvelopeBytes int
	chunkRawBytes    int
	inlineLimitBytes int
	errorLogger      func(string, ...any)
}

type RouterOption func(*routerOptions)

func newRouterOptions(opts ...RouterOption) routerOptions {
	o := routerOptions{
		maxEnvelopeBytes: MaxEnvelopeBytes,
		chunkRawBytes:    ChunkRawBytes,
		inlineLimitBytes: InlineLimitBytes,
	}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

func WithMaxEnvelopeBytes(n int) RouterOption {
	return func(o *routerOptions) { o.maxEnvelopeBytes = n }
}

func WithChunkRawBytes(n int) RouterOption {
	return func(o *routerOptions) { o.chunkRawBytes = n }
}

func WithInlineLimitBytes(n int) RouterOption {
	return func(o *routerOptions) { o.inlineLimitBytes = n }
}

// WithErrorLogger sets a diagnostic logger. Never log payloads or raw messages.
func WithErrorLogger(logf func(string, ...any)) RouterOption {
	return func(o *routerOptions) { o.errorLogger = logf }
}
