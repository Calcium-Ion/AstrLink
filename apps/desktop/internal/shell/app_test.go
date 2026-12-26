package shell

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

type testRouter struct {
	bridge.Router
	methods  map[string]any
	attached []bridge.Endpoint
	detached []bridge.Caller
	received []string
	events   []event
}
type event struct {
	caller  bridge.Caller
	name    string
	payload any
}

func (r *testRouter) HandleFunc(method string, fn any) error { r.methods[method] = fn; return nil }

func (r *testRouter) Attach(ep bridge.Endpoint) { r.attached = append(r.attached, ep) }

func (r *testRouter) Detach(c bridge.Caller) { r.detached = append(r.detached, c) }

func (r *testRouter) Receive(ep bridge.Endpoint, raw string) {
	r.received = append(r.received, raw)
	// Model the router's notification after validating one known handshake.
	if raw == readyMessage {
		ep.(*endpoint).OnReady("one")
	}
}

func (r *testRouter) Emit(c bridge.Caller, name string, payload any) error {
	r.events = append(r.events, event{c, name, payload})
	return nil
}

func testApp(t *testing.T) (*nsgotest.App, *App, *testRouter) {
	t.Helper()
	return testAppOn(t, core.OSMacOS)
}

func testAppOn(t *testing.T, platform core.OS) (*nsgotest.App, *App, *testRouter) {
	t.Helper()
	r := &testRouter{methods: map[string]any{}}
	var a *App
	model := nsgotest.StartApp(t, func(cx *core.Scope) {
		a = New(cx, buildinfo.Current(), fstest.MapFS{"index.html": {Data: []byte("ok")}}, r)
	}, nsgotest.Environment(core.Environment{OS: platform, Idiom: core.IdiomDesktop, PixelRatio: 2}))
	a.Start(nil, nil)
	t.Cleanup(a.Finish)
	return model, a, r
}

// In the headless NSGo host the test goroutine owns the graph.
func worker[T any](m *nsgotest.App, fn func() T) T {
	done := make(chan T, 1)
	go func() { done <- fn() }()
	var v T
	m.WaitUntil(2*time.Second, func() bool {
		select {
		case v = <-done:
			return true
		default:
			return false
		}
	})
	m.Settle()
	return v
}

func TestDispatcherCancellationDropsQueuedCommands(t *testing.T) {
	queued := make(chan func(), 1)
	d := Dispatcher{ctx: t.Context(), post: func(fn func()) { queued <- fn }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	called := false
	go func() { done <- d.Do(ctx, func() error { called = true; return nil }) }()
	task := <-queued
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	task()
	if called {
		t.Fatal("canceled command ran")
	}
}

func TestQuitWaitsForWorkerCleanupOnce(t *testing.T) {
	var a *App
	var calls atomic.Int32
	stopping := make(chan struct{})
	release := make(chan struct{})
	m := nsgotest.StartApp(t, func(cx *core.Scope) {
		a = New(cx, buildinfo.Current(), nil, &testRouter{})
		a.Start(nil, func() { calls.Add(1); close(stopping); <-release })
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	m.RequestQuit(false)
	select {
	case <-stopping:
	case <-time.After(time.Second):
		t.Fatal("quit missed worker cleanup")
	}
	if a.ctx.Err() == nil {
		t.Error("application work still running")
	}
	select {
	case <-a.stopped:
		t.Error("approved before cleanup")
	default:
	}
	close(release)
	a.Finish()
	m.Settle()
	if calls.Load() != 1 {
		t.Fatalf("shutdown ran %d times", calls.Load())
	}
}

func TestQuitAndFinishBoundAllCleanupStages(t *testing.T) {
	for _, stage := range []string{"startup", "stop", "observer"} {
		t.Run(stage, func(t *testing.T) {
			var a *App
			entered := make(chan struct{})
			release := make(chan struct{})
			returned := make(chan struct{})
			block := func() {
				close(entered)
				<-release
				close(returned)
			}
			defer func() {
				close(release)
				select {
				case <-returned:
				case <-time.After(time.Second):
					t.Error("cleanup did not return after release")
				}
			}()
			m := nsgotest.StartApp(t, func(cx *core.Scope) {
				a = New(cx, buildinfo.Current(), nil, &testRouter{})
				a.shutdownTimeout = 20 * time.Millisecond
				switch stage {
				case "startup":
					a.Start(block, nil)
				case "stop":
					a.Start(nil, block)
				case "observer":
					a.Start(func() { a.Observe(func(context.Context) { block() }) }, nil)
				}
			}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop}))
			if stage == "stop" {
				m.RequestQuit(false)
			}
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("cleanup stage was never reached")
			}
			if stage != "stop" {
				m.RequestQuit(false)
			}
			finished := make(chan struct{})
			go func() {
				a.Finish()
				close(finished)
			}()
			m.WaitUntil(time.Second, func() bool {
				select {
				case <-finished:
					return m.Quits == 1
				default:
					return false
				}
			})
		})
	}
}

func TestLaunchDataIdentifiesFirstLaunch(t *testing.T) {
	args := []string{"--autostart", "--", "x"}
	b, err := LaunchData(args)
	var l launch
	if err != nil || json.Unmarshal(b, &l) != nil || l.PID != os.Getpid() || !slices.Equal(args, l.Args) {
		t.Fatalf("launch = %+v, %v", l, err)
	}
}

func TestTerminationSignalRequestsDeferredQuit(t *testing.T) {
	m, a, _ := testApp(t)
	signals := make(chan os.Signal, 1)
	a.WatchTermination(signals)
	signals <- os.Interrupt
	m.WaitUntil(time.Second, func() bool { return m.Quits == 1 })
	select {
	case <-a.stopped:
	default:
		t.Fatal("signal quit bypassed shutdown")
	}
}

func TestLaunchHandoffAndWakePreserveOrder(t *testing.T) {
	m, a, _ := testApp(t)
	seen := make(chan string, 8)
	m.Post(func() {
		a.OnLaunch(func() { seen <- "reopen" }, func(args []string) { seen <- args[0] }, func(s string) { seen <- s }, func(s string) { seen <- s })
	})
	m.Settle()
	own, _ := LaunchData([]string{"first"})
	next, _ := json.Marshal(launch{PID: os.Getpid() + 1, Args: []string{"next"}})
	m.Launch(nsgotest.Launch{Data: own})
	m.Launch(nsgotest.Launch{Data: next, Links: []string{"astrlink://example"}})
	login, _ := json.Marshal(launch{PID: os.Getpid() + 1, Args: []string{"--nsgo-launched-at-login"}})
	m.Launch(nsgotest.Launch{Data: login})
	m.Launch(nsgotest.Launch{})
	off := worker(m, func() func() { return OnResume(func() { seen <- "wake" }) })
	m.SimulateSystemWake()
	off()
	m.Settle()
	m.SimulateSystemWake()
	a.callbacks.add(func() { seen <- "end" })
	for _, want := range []string{"next", "astrlink://example", "--nsgo-launched-at-login", "reopen", "wake", "end"} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %s", want)
		}
	}
}

func TestPanicCannotStrandDispatcherWorker(t *testing.T) {
	d := Dispatcher{ctx: t.Context(), post: func(fn func()) { fn() }}
	if err := d.Do(t.Context(), func() error { panic("private payload") }); err == nil || err.Error() == "private payload" {
		t.Fatal(err)
	}
}

func TestForcedQuitJoinsNativeObserver(t *testing.T) {
	var a *App
	observing := make(chan struct{})
	released := make(chan struct{})
	m := nsgotest.StartApp(t, func(cx *core.Scope) {
		a = New(cx, buildinfo.Current(), nil, &testRouter{})
		a.Start(func() {
			a.Observe(func(ctx context.Context) {
				close(observing)
				<-ctx.Done()
				close(released)
			})
		}, nil)
	}, nsgotest.Environment(core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop}))
	select {
	case <-observing:
	case <-time.After(time.Second):
		t.Fatal("observer not started")
	}
	m.RequestQuit(true)
	a.Finish()
	select {
	case <-released:
	default:
		t.Fatal("shutdown did not join observer")
	}
}
