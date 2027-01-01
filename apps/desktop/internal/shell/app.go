// Package shell owns the NSGo graph, native surfaces and desktop services.
package shell

import (
	"context"
	"encoding/json"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

// There is one NSGo application per process. The pointer is only published
// after its immutable service handles have been captured on the graph.
var current atomic.Pointer[App]

const shutdownTimeout = 12 * time.Second

type App struct {
	Dispatcher
	scope            *core.Scope
	profile          buildinfo.Profile
	router           bridge.Router
	assets           fs.FS
	secrets          core.Secrets
	login            bool
	locale, language string
	cancel           context.CancelFunc
	callbacks        callbacks
	started, stopped chan struct{}
	probeOnce        sync.Once
	probeSlot        chan struct{}
	shutdown         sync.Once
	shutdownTimeout  time.Duration
	observers        sync.WaitGroup
	stop             func()
	relaunch         *exec.Cmd

	// Graph only.
	windows         map[string]*Surface
	hotkeys         map[*core.Scope]struct{}
	nextID          uint64
	badgeCount      int
	setBadge        func(*core.Scope, int)
	shutdownNotices map[string]bool
}

func Current() *App { return current.Load() }

func Context() context.Context {
	if a := Current(); a != nil {
		return a.ctx
	}
	return context.Background()
}

func New(scope *core.Scope, p buildinfo.Profile, assets fs.FS, router bridge.Router) *App {
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		Dispatcher:      Dispatcher{ctx: ctx, post: scope.Post},
		scope:           scope,
		profile:         p,
		assets:          assets,
		router:          router,
		secrets:         scope.Secrets(),
		login:           desktop.LaunchedAtLogin(scope),
		locale:          scope.Env().Locale(),
		language:        scope.Env().Language(),
		cancel:          cancel,
		callbacks:       callbacks{wake: make(chan struct{}, 1)},
		started:         make(chan struct{}),
		stopped:         make(chan struct{}),
		shutdownTimeout: shutdownTimeout,
		windows:         make(map[string]*Surface),
		hotkeys:         make(map[*core.Scope]struct{}),
		setBadge:        (*core.Scope).SetBadge,
		shutdownNotices: make(map[string]bool),
	}
	desktop.SetShutdownMode(scope, desktop.ShutdownOnExplicit)
	desktop.OnQuitRequest(scope, func(q *desktop.QuitRequest) {
		a.beginShutdown()
		if !q.Forced() {
			done := q.Defer()
			go func() { <-a.stopped; done(true) }()
		}
	})
	scope.OnQuit(func(context.Context) { a.beginShutdown() })
	current.Store(a)
	return a
}

// Start is called once from the application callback. Even if registration
// failed the quit and cleanup paths stay the same.
func (a *App) Start(start, stop func()) {
	a.stop = stop
	go func() {
		if start != nil && a.ctx.Err() == nil {
			start()
		}
		close(a.started)
		a.callbacks.run(a.ctx)
	}()
}

// Observe starts a native observer during startup. Its receiver must
// unregister and return when the application context is canceled.
func (a *App) Observe(watch func(context.Context)) {
	a.observers.Go(func() { watch(a.ctx) })
}

// WatchTermination routes supervisor stops through the same deferred quit as
// the tray. The signal channel also buffers a stop during native startup.
func (a *App) WatchTermination(signals <-chan os.Signal) {
	a.Observe(func(ctx context.Context) {
		select {
		case <-ctx.Done():
		case <-signals:
			Quit()
		}
	})
}

func (a *App) beginShutdown() {
	a.shutdown.Do(func() {
		// Dispose bindings on the graph before cancellation blocks Do.
		for owner := range a.hotkeys {
			owner.Dispose()
		}
		clear(a.hotkeys)
		// Dispatcher.Post drops work after cancellation. Retract outstanding
		// approval notices here while the graph is still available.
		for id := range a.shutdownNotices {
			a.scope.CloseNotification(id)
		}
		clear(a.shutdownNotices)
		a.cancel()
		for _, w := range a.windows {
			w.detachForClose()
		}
		// One deadline covers startup, the host stop hook and all observers.
		// Only the waiter releases quit and Finish, even if cleanup finishes
		// after the deadline.
		cleaned := make(chan struct{})
		deadline := time.After(a.shutdownTimeout)
		go func() {
			<-a.started
			if a.stop != nil {
				a.stop()
			}
			a.observers.Wait()
			close(cleaned)
		}()
		go func() {
			select {
			case <-cleaned:
			case <-deadline:
				log.Printf("astrlink: desktop shutdown timed out after %s waiting for startup, host cleanup or observers; continuing quit", a.shutdownTimeout)
			}
			close(a.stopped)
		}()
	})
}

// Finish runs after nsgo.Run releases the single-instance lock. Forced quits
// get the same bounded Core cleanup as a deferred ordinary quit.
func (a *App) Finish() {
	a.beginShutdown()
	<-a.stopped
	if !current.CompareAndSwap(a, nil) {
		return
	}
	if cmd := a.relaunch; cmd != nil {
		if err := cmd.Start(); err != nil {
			log.Printf("astrlink: unable to restart updated desktop: %v", err)
			return
		}
		_ = cmd.Process.Release()
	}
}

func Quit() {
	if a := Current(); a != nil {
		a.Post(func() { desktop.RequestQuit(a.scope) })
	}
}

func Relaunch() {
	a := Current()
	// RequestRestart calls Restart after the quit-request deferral completes.
	a.Post(func() { desktop.RequestRestart(a.scope) })
}

func RelaunchAppImage(file string, args, env []string) {
	a := Current()
	cmd := exec.Command(file, args...)
	// Linux packages restart through the new launcher. AppRun may have
	// changed to a directory inside the old image's temporary mount.
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = "/", env, os.Stdout, os.Stderr
	a.Post(func() { a.relaunch = cmd; desktop.RequestQuit(a.scope) })
}

// LaunchData includes the sender PID to distinguish first-launch arguments
// from subsequent launches. NSGo routes URL scheme arguments separately.
func LaunchData(args []string) ([]byte, error) {
	return json.Marshal(launch{os.Getpid(), args})
}

type launch struct {
	PID  int
	Args []string
}

func (a *App) OnLaunch(reopen func(), second func([]string), link func(string), notification func(string)) {
	desktop.OnReopen(a.scope, func() { a.callbacks.add(reopen) })
	desktop.OnOpenLinks(a.scope, func(links []string) {
		for _, l := range links {
			a.callbacks.add(func() { link(l) })
		}
	})
	desktop.OnLaunchData(a.scope, func(data []byte) {
		var l launch
		if json.Unmarshal(data, &l) == nil && l.PID != os.Getpid() {
			a.callbacks.add(func() { second(l.Args) })
		}
	})
	a.scope.OnNotificationPress(func(id string) { a.callbacks.add(func() { notification(id) }) })
}

func (a *App) OnNotificationAction(fn func(NotificationActionEvent)) {
	a.scope.OnNotificationAction(func(response core.NotificationResponse) {
		a.callbacks.add(func() {
			fn(NotificationActionEvent{NotificationID: response.NotificationID, ActionID: response.ActionID})
		})
	})
}

func OpenedAtLogin() bool { return Current().login }

func SetDockVisible(on bool) { a := Current(); a.Post(func() { desktop.SetDockVisible(a.scope, on) }) }

func OnResume(fn func()) func() {
	a := Current()
	var stop func()
	_ = a.Do(a.ctx, func() error {
		last := desktop.SystemWakes(a.scope)
		stop = a.scope.Effect(func() {
			if n := desktop.SystemWakes(a.scope); n != last {
				last = n
				a.callbacks.add(fn)
			}
		})
		return nil
	})
	return func() {
		if stop != nil {
			a.Post(stop)
		}
	}
}

func Secrets(service string) core.Secrets {
	var s core.Secrets
	if a := Current(); a != nil {
		s = a.secrets
	}
	s.Service = service
	return s
}

func PreferredLanguages() []string {
	languages := preferredLanguages()
	if a := Current(); a != nil {
		for _, v := range []string{a.language, a.locale} {
			if v != "" && !slices.Contains(languages, v) {
				languages = append(languages, v)
			}
		}
	}
	return languages
}

func Region() string {
	if v := region(); v != "" {
		return v
	}
	if a := Current(); a != nil {
		return a.locale
	}
	return ""
}

// Enqueue runs fn on the application's ordered callback worker so timers and
// background hooks serialize with tray clicks and window lifecycle callbacks.
func Enqueue(fn func()) {
	Current().Enqueue(fn)
}

// Enqueue binds a callback to this application's lifetime, even when it
// arrives after shutdown and another application has become current.
func (a *App) Enqueue(fn func()) {
	if a != nil && fn != nil && a.ctx.Err() == nil {
		a.callbacks.add(fn)
	}
}
