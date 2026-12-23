package shell

import (
	"encoding/json"
	"errors"
	"log"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

func Preload(label string) string {
	name, _ := json.Marshal(label)
	return "window.__ASTRLINK_NATIVE__ = true;\nwindow.__ASTRLINK_WINDOW_LABEL__ = " + string(name) + ";\n"
}

func (s *Surface) mount(cx *core.Scope) core.Node {
	a := s.app
	origin := a.profile.FrontendOrigin()
	if origin == buildinfo.AppOrigin {
		if err := cx.ServeSchemeRequest(buildinfo.AppScheme, a.asset); err != nil {
			log.Printf("astrlink: register app assets: %v", err)
			return nil
		}
	}
	cx.ProvideAccess(pageAccess{origin})
	// NSGo can restrict network navigation by hostname only. Keep the exact
	// scheme and port check on both sides of the preload/IPC boundary.
	quoted, _ := json.Marshal(origin)
	script := s.options.Preload
	if prefix := Preload(s.Label); !strings.HasPrefix(script, prefix) {
		script = prefix + script
	}
	script = `if (window === window.top && location.protocol + "//" + location.host === ` + string(quoted) + ") {\n" + script + "\n}"
	return core.WebView{
		TestID:                          "desktop-page",
		Ref:                             s.view,
		Source:                          core.WebSrc(a.profile.FrontendURL("/")),
		Style:                           core.Style{FlexGrow: 1},
		InjectedJavaScriptBeforeContent: script,
		MessageOrigins:                  []string{origin},
		OnMessageFrom:                   s.receive,
		OnLoadStart: func(core.WebNavigation) {
			setDragRegions(s.view, nil)
			s.attach()
		},
		OnError: func(err error) {
			// NSGo automatically recovers a crashed renderer once. Do not start a
			// second reload loop. Retire pending calls before its replacement loads.
			if errors.Is(err, core.ErrWebProcessGone) {
				s.detach()
			}
			log.Printf("astrlink: WebView failed in %s (renderer exited: %t)", s.Label, errors.Is(err, core.ErrWebProcessGone))
		},
	}
}

func (s *Surface) receive(m core.WebMessage) {
	if s.IsDestroyed() || m.Origin != s.app.profile.FrontendOrigin() {
		return
	}
	if s.page == nil {
		s.attach()
	}
	e := s.page
	s.app.router.Receive(e, m.Data)
	if !e.ready && len(m.Data) <= bridge.InlineLimitBytes {
		var hello struct {
			Version  int    `json:"v"`
			Kind     string `json:"kind"`
			Document string `json:"document"`
		}
		if json.Unmarshal([]byte(m.Data), &hello) == nil && hello.Version == bridge.ProtocolVersion &&
			hello.Kind == bridge.KindReady && hello.Document != "" {
			e.ready = true
			s.signalReady()
			_ = s.app.router.Emit(e.caller, bridge.EventWindowFocus, s.state.focused)
			_ = s.app.router.Emit(e.caller, bridge.EventWindowResized, struct{}{})
		}
	}
}

func (s *Surface) signalReady() {
	// WebKitGTK defers its first navigation until the widget is mapped.
	// Waiting for a handshake before showing it would deadlock. A login-hidden
	// main window has no presentation request, so it stays hidden.
	needsMap := s.app.scope.Env().OS() == core.OSLinux
	if !s.shown && s.ready != nil && (needsMap || s.page != nil && s.page.ready) {
		s.shown = true
		fn := s.ready
		s.ready = nil
		s.app.callbacks.add(func() {
			if !s.IsDestroyed() {
				fn()
			}
		})
	}
}

func (s *Surface) OnReadyToShow(fn func()) { s.do(func() { s.ready = fn; s.signalReady() }) }

// ReloadAll is called from the dev supervisor worker.
func ReloadAll() bool {
	a := Current()
	if a == nil {
		return false
	}
	reloaded := false
	_ = a.Do(a.ctx, func() error {
		for _, s := range a.windows {
			s.detach()
			s.view.Reload()
			reloaded = true
		}
		return nil
	})
	return reloaded
}
