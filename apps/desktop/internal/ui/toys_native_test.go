package ui

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/toys"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

type memoEndpoint struct {
	ctx    context.Context
	caller bridge.Caller
	out    chan []byte
}

func (e *memoEndpoint) Context() context.Context { return e.ctx }
func (e *memoEndpoint) Caller() bridge.Caller    { return e.caller }
func (e *memoEndpoint) Send(b []byte) error      { e.out <- b; return nil }

func TestToysRouterContract(t *testing.T) {
	router := bridge.NewRouter()
	_, a, _ := windowModelWithRouter(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}, router)
	if err := router.Bind(a.Services()...); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	r := toys.New(ctx, toys.Deps{ConfigDir: dir})
	a.toys.Store(r)
	defer func() { cancel(); r.Wait() }()
	today := time.Now().Format(time.DateOnly)
	raw := `{"day":"` + today + `","client":"codex","quiet":true,"pats":4,"replies":5}`
	call := func(id uint64, label, method string, args ...string) bridge.Envelope {
		ep := &memoEndpoint{ctx: ctx, caller: bridge.Caller{WindowID: id, Epoch: 1, Label: label}, out: make(chan []byte, 1)}
		router.Attach(ep)
		defer router.Detach(ep.caller)
		router.Receive(ep, `{"v":1,"kind":"ready","document":"d"}`)
		value, _ := json.Marshal(append([]string{}, args...))
		router.Receive(ep, `{"v":1,"kind":"call","document":"d","id":"1","method":"Toys.`+method+`","args":`+string(value)+`}`)
		var reply bridge.Envelope
		select {
		case b := <-ep.out:
			if err := json.Unmarshal(b, &reply); err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("no router response")
		}
		return reply
	}
	for i, method := range []string{"ToysSnapshot", "ToysHit"} {
		if reply := call(uint64(i+1), host.MainLabel, method, raw); reply.Code != bridge.ErrCodeUnknownMethod {
			t.Fatal(reply)
		}
	}
	if reply := call(3, "trajectory-inspector-1", "ImportLegacyPetMemo", raw); reply.Code != bridge.ErrCodeUnauthorized {
		t.Fatal(reply)
	}
	for i, arg := range []string{"invalid", raw, raw} {
		reply := call(uint64(4+i), host.MainLabel, "ImportLegacyPetMemo", arg)
		if reply.Kind != bridge.KindResult || string(reply.Value) != []string{"false", "true", "false"}[i] {
			t.Fatal(reply)
		}
	}
	for i, method := range []string{"GetPetVisibility", "ResumeDesktopPet"} {
		if reply := call(uint64(7+2*i), "trajectory-inspector-1", method); reply.Code != bridge.ErrCodeUnauthorized {
			t.Fatal(reply)
		}
		reply := call(uint64(8+2*i), host.MainLabel, method)
		if reply.Kind != bridge.KindResult || string(reply.Value) != `{"hidden_until":0,"fullscreen":false}` {
			t.Fatal(method, reply)
		}
	}
	memo, err := toys.LoadMemo(dir, today)
	if err != nil || !memo.Imported || memo.Pats != 4 || memo.Replies != 5 || !memo.Quiet {
		t.Fatal(memo, err)
	}
}

func TestImportLegacyPetMemoBeforeStartToys(t *testing.T) {
	t.Setenv("DISPLAY", ":999")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_SESSION_TYPE", "x11")
	m, a, run := windowModel(t, core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop,
		WindowCapabilities: desktop.WindowCapabilities{Place: true, Transparent: true},
		Displays:           []core.DisplayInfo{{Main: true, Scale: 1, Frame: core.Bounds{Size: core.Size{Width: 1280, Height: 720}}}}})
	configureStartupToys(t, a.h, false, true)
	run(a.h.Start)
	t.Cleanup(a.h.Shutdown)
	t.Cleanup(shell.Current().Finish)
	if a.h.MainWindow() == nil || a.toys.Load() != nil {
		t.Fatal("expected foreground window before pet startup")
	}
	ctx := bridge.ContextWithCaller(t.Context(), bridge.Caller{Label: host.MainLabel})
	// Global pointer samples and local clicks must use the same clock.
	// Otherwise an early sample can make the right click look stale.
	m.Clock.SetWallTime(time.Now())
	today := m.Clock.WallTime().Format(time.DateOnly)
	raw := `{"day":"` + today + `","client":"codex","quiet":true,"pats":4,"replies":5,"spot":{"x":0.25,"y":0.5}}`
	if ok, err := (Toys{a}).ImportLegacyPetMemo(ctx, raw); !ok || err != nil {
		t.Fatal(ok, err)
	}
	memo, err := toys.LoadMemo(a.h.Directories().Config, today)
	if err != nil || !memo.Imported || !memo.Quiet || memo.Pats != 4 || memo.Replies != 5 {
		t.Fatal(memo, err)
	}
	run(func() {
		a.startToys(shell.Context(), m.Clock.WallTime)
		a.toys.Load().Apply()
	})
	panel := m.Surface("id:toy-root")
	body := panel.Find("id:toy-hit-body").Bounds()
	if x := body.Origin.X + body.Size.Width/2; x != 320 {
		t.Fatalf("pet missed imported position: %+v", body)
	}
	panel.RightClick("id:toy-hit-body")
	if !panel.Find("id:toy-menu-quiet").Props.Checked {
		t.Fatal("pet missed imported quiet preference")
	}
}

func TestNativePetNavigation(t *testing.T) {
	for kind, page := range map[scene.ActionKind]string{scene.ActionOpenMain: "", scene.ActionOpenSettings: "desktopToys", scene.ActionOpenRecords: "records"} {
		t.Run(string(kind), func(t *testing.T) {
			m, a, run, _ := startupModel(t, true, true)
			run(func() { a.toyNavigate(kind) })
			readyAndFocused(t, m, "index:0")
			got := (Tray{a}).TakeTrayNavigation()
			if page == "" && got != nil || page != "" && (got == nil || *got != page) {
				t.Fatalf("navigation = %v", got)
			}
		})
	}
}
