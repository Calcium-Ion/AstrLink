package bridge

import "errors"

// Replaced by router.go when the transport is available. Fail registration
// and delivery explicitly so an unfinished build cannot report success.
var errRouterUnavailable = errors.New("desktop bridge router not yet wired")

type routerStub struct {
	options routerOptions
}

func NewRouter(opts ...RouterOption) Router {
	return &routerStub{options: newRouterOptions(opts...)}
}

func (*routerStub) Bind(...any) error                   { return errRouterUnavailable }
func (*routerStub) HandleFunc(string, any) error        { return errRouterUnavailable }
func (*routerStub) Attach(Endpoint)                     {}
func (*routerStub) Receive(Endpoint, string)            {}
func (*routerStub) Detach(Caller)                       {}
func (*routerStub) Emit(Caller, string, any) error      { return errRouterUnavailable }
func (*routerStub) EmitLabel(string, string, any) error { return errRouterUnavailable }
func (*routerStub) Broadcast(string, any) error         { return errRouterUnavailable }
