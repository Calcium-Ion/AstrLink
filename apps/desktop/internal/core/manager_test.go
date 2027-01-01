package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// testWait bounds how long a test waits for an outcome that should
// arrive at once; reaching it fails the test rather than hanging it.
const testWait = 5 * time.Second

type fakeSessions struct {
	mu        sync.Mutex
	published []string
	cleared   int
}

func (f *fakeSessions) publish(locator control.Locator) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.published = append(f.published, locator.GatewayURL+" "+locator.ControlURL+" "+locator.ObserverToken)
}

func (f *fakeSessions) clear() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleared++
}

func newTestManager(t *testing.T) (*Manager, *fakeSessions) {
	t.Helper()
	m := New(Config{DataDirectory: t.TempDir(), Log: func(string) {}})
	sessions := &fakeSessions{}
	m.sessions = sessions
	m.resolveKey = func(string) keystore.ResolvedKey { return keystore.ResolvedKey{Storage: keystore.StorageFile} }
	resources := t.TempDir()
	onnx := linuxONNXRuntimePath(resources)
	if err := os.MkdirAll(filepath.Dir(onnx), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(onnx, []byte("runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.locate = func() (string, string, error) { return "astrlink-core", resources, nil }
	m.attachJob = func(int) (processTree, error) { return nil, nil }
	return m, sessions
}

// fakeChild is a Core process the test drives through its events.
type fakeChild struct {
	pid      int
	events   chan processEvent
	killErr  error
	stdinErr error
	once     sync.Once
	stdin    []byte
	args     []string
}

func (c *fakeChild) Pid() int { return c.pid }

func (c *fakeChild) writeStartup(payload []byte) error {
	c.stdin = append([]byte(nil), payload...)
	return c.stdinErr
}

func (c *fakeChild) Kill() error {
	if c.killErr != nil {
		return c.killErr
	}
	c.terminate("astrlink-core exited after signal 9")
	return nil
}

func (c *fakeChild) terminate(how string) {
	c.once.Do(func() {
		c.events <- processEvent{kind: processTerminated, text: how}
		close(c.events)
	})
}

func (m *Manager) setReadyForTest(generation uint64, ready Ready) {
	m.lock()
	defer m.publishAndUnlock()
	m.s.generation = generation
	m.s.phase = PhaseReady
	m.s.ready = &ready
	m.s.controlToken = "local-test-token"
}

func TestViewGenerationAcrossCoalescedRestart(t *testing.T) {
	m, _ := newTestManager(t)
	ready := mustReady(t, "http://127.0.0.1:43210")
	m.setReadyForTest(1, ready)
	before, changed := m.View()
	m.lock()
	m.s.phase = PhaseStopped
	m.publishAndUnlock()
	m.setReadyForTest(2, ready)
	select {
	case <-changed:
	default:
		t.Fatal("restart did not wake watcher")
	}
	after, _ := m.View()
	if before.Phase != PhaseReady || after.Phase != PhaseReady || before.Generation != 1 || after.Generation != 2 {
		t.Fatalf("coalesced views: %+v -> %+v", before, after)
	}
	first, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(after)
	if err != nil || string(first) != string(second) {
		t.Fatalf("generation changed the serialized view: %s -> %s (%v)", first, second, err)
	}
}

func mustReady(t *testing.T, controlURL string) Ready {
	t.Helper()
	ready, err := parseReady(readyLine(controlURL))
	if err != nil {
		t.Fatal(err)
	}
	return ready
}

func TestTerminationClearsStaleHandshakeAndDistinguishesRequestedStop(t *testing.T) {
	m, _ := newTestManager(t)
	ready := mustReady(t, "http://127.0.0.1:43210")
	version := versionOf(ready)
	capabilities := alphaCapabilities()
	m.lock()
	m.s.generation, m.s.phase, m.s.pid = 7, PhaseReady, 42
	m.s.ready, m.s.health, m.s.version, m.s.capabilities = &ready, &Health{Status: "ok"}, &version, &capabilities
	m.s.controlToken, m.s.observerToken = "control-token", "observer-token"
	m.publishAndUnlock()

	m.handleTerminated(7, "astrlink-core exited with code 1")
	snapshot := m.Snapshot()
	if snapshot.Phase != PhaseExited || snapshot.PID != nil || snapshot.Ready != nil || snapshot.Health != nil ||
		snapshot.Version != nil || snapshot.Capabilities != nil || snapshot.LastError == nil {
		t.Fatalf("snapshot after exit: %+v", snapshot)
	}
	m.lock()
	tokens := m.s.controlToken + m.s.observerToken
	m.s.generation, m.s.phase, m.s.pid = 8, PhaseStopping, 43
	m.publishAndUnlock()
	if tokens != "" {
		t.Fatal("tokens survived the exit")
	}
	m.handleTerminated(8, "astrlink-core exited after signal 9")
	if snapshot := m.Snapshot(); snapshot.Phase != PhaseStopped || snapshot.LastError != nil {
		t.Fatalf("snapshot after a requested stop: %+v", snapshot)
	}
}

func TestSnapshotReportsTheListenScopeTheRunningCoreStartedWith(t *testing.T) {
	m, _ := newTestManager(t)
	if m.Snapshot().InferenceListenActive != nil {
		t.Fatal("a stopped Core has no active listen scope")
	}
	saved := prefs.Default(prefs.DefaultInferencePort)
	saved.InferenceListen = prefs.ListenAllInterfaces
	m.Configure(saved)
	// Saving the preference alone changes nothing until Core restarts.
	if m.Snapshot().InferenceListenActive != nil {
		t.Fatal("the saved scope leaked into the snapshot")
	}
	m.lock()
	launch := loopbackLaunch(8317)
	m.s.startedLaunch = &launch
	m.publishAndUnlock()
	if active := m.Snapshot().InferenceListenActive; active == nil || *active != prefs.ListenLoopback {
		t.Fatalf("active scope %v", active)
	}
	m.lock()
	m.s.clearHandshake()
	m.publishAndUnlock()
	if m.Snapshot().InferenceListenActive != nil {
		t.Fatal("a cleared handshake keeps the active scope")
	}
}

func TestRestartPendingTracksEveryLaunchSettingUntilTheNextStart(t *testing.T) {
	m, _ := newTestManager(t)
	saved := prefs.Default(prefs.DefaultInferencePort)
	m.Configure(saved)
	if m.Snapshot().RestartPending {
		t.Fatal("a stopped Core picks up the saved settings when it starts")
	}
	m.lock()
	started := m.s.launchSettings()
	m.s.startedLaunch = &started
	m.publishAndUnlock()
	changes := []func(*prefs.Preferences){
		func(p *prefs.Preferences) { p.InferencePort++ },
		func(p *prefs.Preferences) { p.InferenceListen = prefs.ListenAllInterfaces },
		func(p *prefs.Preferences) { p.MaxConcurrentInspections++ },
		func(p *prefs.Preferences) { p.ResponseStartTimeoutSeconds++ },
		func(p *prefs.Preferences) { p.MaxRequestBodyMiB++ },
		func(p *prefs.Preferences) { p.UseSystemProxy = !p.UseSystemProxy },
	}
	for i, change := range changes {
		edited := saved
		change(&edited)
		m.Configure(edited)
		if !m.Snapshot().RestartPending {
			t.Fatalf("change %d does not wait for a restart", i)
		}
		m.Configure(saved)
		if m.Snapshot().RestartPending {
			t.Fatalf("reverting change %d still waits for a restart", i)
		}
	}
	// Desktop-only preferences apply in place.
	edited := saved
	edited.CoreAutoRecover = !saved.CoreAutoRecover
	m.Configure(edited)
	if m.Snapshot().RestartPending {
		t.Fatal("auto recovery does not need a restart")
	}
	edited = saved
	edited.MaxRequestBodyMiB++
	m.Configure(edited)
	m.lock()
	m.s.clearHandshake()
	m.publishAndUnlock()
	if m.Snapshot().RestartPending {
		t.Fatal("a stopped Core has nothing to restart")
	}
}

func TestFallbackNoticeTracksTheStartedPortAndClearsOnStop(t *testing.T) {
	m, _ := newTestManager(t)
	ready := mustReady(t, "http://127.0.0.1:43210")
	m.lock()
	launch := loopbackLaunch(9000)
	m.s.startedLaunch, m.s.ready = &launch, &ready
	m.publishAndUnlock()
	// Saving new preferences must not rewrite the reason for this run's
	// fallback.
	saved := prefs.Default(prefs.DefaultInferencePort)
	saved.MaxRequestBodyMiB = 64
	m.Configure(saved)
	fallback := m.Snapshot().InferencePortFallback
	if fallback == nil || *fallback != (InferencePortFallback{RequestedPort: 9000, ActivePort: 8317}) {
		t.Fatalf("fallback %+v", fallback)
	}
	m.lock()
	m.s.clearHandshake()
	launch = loopbackLaunch(8317)
	m.publishAndUnlock()
	if m.Snapshot().InferencePortFallback != nil {
		t.Fatal("a stopped Core reports a fallback")
	}
	m.lock()
	m.s.startedLaunch, m.s.ready = &launch, &ready
	m.publishAndUnlock()
	if m.Snapshot().InferencePortFallback != nil {
		t.Fatal("the saved port is not a fallback")
	}
}

func TestAChangedViewIsPublishedExactlyOnce(t *testing.T) {
	m, _ := newTestManager(t)
	view, changed := m.View()
	if view.Phase != PhaseStopped {
		t.Fatalf("initial view %+v", view)
	}
	// Reading does not count as a change.
	m.Snapshot()
	select {
	case <-changed:
		t.Fatal("a read published a change")
	default:
	}
	m.lock()
	m.s.phase = PhaseSpawning
	select {
	case <-changed:
		t.Fatal("a change is visible while the lock is held")
	default:
	}
	m.publishAndUnlock()
	<-changed
	view, changed = m.View()
	if view.Phase != PhaseSpawning || view.InferenceURL != nil {
		t.Fatalf("view %+v", view)
	}
	ready, err := parseReady(strings.Replace(readyLine("http://127.0.0.1:43117"), "8317", "8324", 2))
	if err != nil {
		t.Fatal(err)
	}
	m.lock()
	m.s.phase = PhaseReady
	m.s.ready = &ready
	launch := loopbackLaunch(8317)
	m.s.startedLaunch = &launch
	m.publishAndUnlock()
	<-changed
	view, _ = m.View()
	if view.Phase != PhaseReady || view.InferenceURL == nil || *view.InferenceURL != "http://localhost:8324" ||
		view.InferencePortFallback == nil || *view.InferencePortFallback != (InferencePortFallback{RequestedPort: 8317, ActivePort: 8324}) {
		t.Fatalf("view %+v", view)
	}
}

func TestARawKeyVerdictReachesTheTrayOnlyWhenItChanges(t *testing.T) {
	m, _ := newTestManager(t)
	m.lock()
	m.s.phase = PhaseReady
	m.publishAndUnlock()
	_, changed := m.View()
	if !m.NoteRawKeyReplaced(true) {
		t.Fatal("the first verdict is a change")
	}
	<-changed
	view, changed := m.View()
	if !view.RawKeyReplaced {
		t.Fatal("the verdict did not reach the view")
	}
	if m.NoteRawKeyReplaced(true) {
		t.Fatal("the same verdict is no change")
	}
	select {
	case <-changed:
		t.Fatal("the same verdict published a change")
	default:
	}
	if !m.NoteRawKeyReplaced(false) {
		t.Fatal("a cleared verdict is a change")
	}
}

func TestHandshakeFailureCannotOverrideInactivePhases(t *testing.T) {
	for _, phase := range []Phase{PhaseStopping, PhaseStopped, PhaseExited, PhaseError} {
		m, _ := newTestManager(t)
		m.lock()
		m.s.generation, m.s.phase, m.s.pid = 7, phase, 123
		m.publishAndUnlock()
		m.failGenerationAndStop(7, "late handshake failure")
		snapshot := m.Snapshot()
		if snapshot.Phase != phase || snapshot.PID == nil || *snapshot.PID != 123 || snapshot.LastError != nil {
			t.Fatalf("%s: %+v", phase, snapshot)
		}
	}
}

func TestProcessMonitorConsumesTerminationWhileHandshakeIsInFlight(t *testing.T) {
	m, _ := newTestManager(t)
	// A server that never answers holds the handshake in its first health
	// request, which must not block process events.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	m.lock()
	m.s.generation, m.s.phase, m.s.pid = 7, PhaseWaitingForReady, 123
	m.publishAndUnlock()
	events := make(chan processEvent, 2)
	events <- processEvent{kind: processStdout, text: readyLine(server.URL)}
	events <- processEvent{kind: processTerminated, text: "astrlink-core exited with code 0"}
	close(events)
	done := make(chan struct{})
	go func() {
		m.monitor(7, events)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testWait):
		t.Fatal("the process monitor was blocked by the control handshake")
	}
	if snapshot := m.Snapshot(); snapshot.Phase != PhaseExited || snapshot.PID != nil {
		t.Fatalf("snapshot %+v", snapshot)
	}
}

func TestCommandErrorFinishesAStoppingGeneration(t *testing.T) {
	m, _ := newTestManager(t)
	m.lock()
	m.s.generation, m.s.phase, m.s.pid = 7, PhaseStopping, 123
	m.publishAndUnlock()
	m.handleProcessError(7, "pipe closed")
	if snapshot := m.Snapshot(); snapshot.Phase != PhaseStopped || snapshot.PID != nil || snapshot.LastError != nil {
		t.Fatalf("snapshot %+v", snapshot)
	}
}

func TestStopWaitDoesNotWakeItselfOrOnUnrelatedUpdates(t *testing.T) {
	m, _ := newTestManager(t)
	m.lock()
	m.s.generation, m.s.phase = 7, PhaseStopping
	m.publishAndUnlock()
	changed := m.stateChanged
	m.Snapshot()
	m.View()
	m.NoteRawKeyReplaced(true)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := m.waitUntilStopped(ctx, 7, time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait returned before cancellation: %v", err)
	}
	select {
	case <-changed:
		t.Fatal("a read or unrelated update woke the stop wait")
	default:
	}
	m.handleTerminated(7, "exited")
	select {
	case <-changed:
	default:
		t.Fatal("termination failed to wake the stop wait")
	}
}

func TestStopRetriesFailedKillWithOriginalChild(t *testing.T) {
	m, _ := newTestManager(t)
	process := &fakeChild{pid: 42, events: make(chan processEvent, 1), killErr: errors.New("access denied")}
	m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
		return process, process.events, nil
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	if err := m.StopAndWait(t.Context()); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("first stop: %v", err)
	}
	if s := m.Snapshot(); s.Phase != PhaseError || s.PID == nil || *s.PID != 42 {
		t.Fatalf("lost original process: %+v", s)
	}
	process.killErr = nil
	if err := m.StopAndWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := m.Snapshot(); s.Phase != PhaseStopped || s.PID != nil {
		t.Fatalf("retry did not reap the process: %+v", s)
	}
}

// lostWaitChild separates a successful kill request from actual exit after
// the original Wait has failed and closed the process event stream.
type lostWaitChild struct {
	*fakeChild
	kills     int
	exited    chan struct{}
	waitFails int
}

func (c *lostWaitChild) Kill() error {
	c.kills++
	return c.killErr
}

func (c *lostWaitChild) waitForExit() (string, error) {
	if c.waitFails > 0 {
		c.waitFails--
		return "", errors.New("transient wait error")
	}
	<-c.exited
	return "astrlink-core exited after signal 9", nil
}

func TestStopRetryObservesExitAfterProcessError(t *testing.T) {
	for _, waitFailsDuring := range []Phase{PhaseError, PhaseStopping} {
		t.Run(string(waitFailsDuring), func(t *testing.T) {
			testStopRetryAfterLostWait(t, waitFailsDuring, 0)
		})
	}
	t.Run("transient_wait_error_during_stopping", func(t *testing.T) {
		testStopRetryAfterLostWait(t, PhaseStopping, 2)
	})
}

func testStopRetryAfterLostWait(t *testing.T, waitFailsDuring Phase, transientWaitFails int) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := newTestManager(t)
		process := &lostWaitChild{
			fakeChild: &fakeChild{pid: 42, events: make(chan processEvent, 1), killErr: errors.New("access denied")},
			exited:    make(chan struct{}),
			waitFails: transientWaitFails,
		}
		m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
			return process, process.events, nil
		}
		if err := m.Start(); err != nil {
			t.Fatal(err)
		}
		if err := m.StopAndWait(t.Context()); err == nil || !strings.Contains(err.Error(), "access denied") {
			t.Fatalf("first stop: %v", err)
		}
		failWait := func() {
			process.events <- processEvent{kind: processError, text: "wait failed"}
			close(process.events)
			synctest.Wait()
		}
		if waitFailsDuring == PhaseError {
			failWait()
		}
		if s := m.Snapshot(); s.Phase != PhaseError || s.PID == nil || *s.PID != 42 {
			t.Fatalf("lost original process: %+v", s)
		}
		if err := m.Start(); err == nil {
			t.Fatal("started another Core before the first exited")
		}

		process.killErr = nil
		stopped := make(chan error, 1)
		go func() { stopped <- m.StopAndWait(t.Context()) }()
		synctest.Wait()
		if waitFailsDuring == PhaseStopping {
			failWait()
		}
		if s := m.Snapshot(); s.Phase != PhaseStopping || s.PID == nil || *s.PID != 42 {
			t.Fatalf("retry did not wait for exit: %+v", s)
		}
		select {
		case err := <-stopped:
			t.Fatalf("stop retry returned before exit: %v", err)
		default:
		}
		close(process.exited)
		if err := <-stopped; err != nil {
			t.Fatalf("stop retry: %v", err)
		}
		if s := m.Snapshot(); s.Phase != PhaseStopped || s.PID != nil || s.LastError != nil || process.kills != 2 {
			t.Fatalf("after retry: %+v, kills=%d", s, process.kills)
		}

		next := &fakeChild{pid: 43, events: make(chan processEvent, 1)}
		m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
			return next, next.events, nil
		}
		if err := m.Start(); err != nil {
			t.Fatalf("restart: %v", err)
		}
		if s := m.Snapshot(); s.Phase != PhaseWaitingForReady || s.PID == nil || *s.PID != 43 {
			t.Fatalf("replacement Core: %+v", s)
		}
		if err := m.StopAndWait(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestShutdownBlocksStartsBeforeAndAfterKeyResolution(t *testing.T) {
	m, _ := newTestManager(t)
	resolving, resume := make(chan struct{}), make(chan struct{})
	reads := 0
	m.resolveKey = func(string) keystore.ResolvedKey {
		reads++
		if reads == 1 {
			close(resolving)
			<-resume
		}
		return keystore.ResolvedKey{}
	}
	m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
		t.Error("spawned after shutdown began")
		return nil, nil, errors.New("unexpected spawn")
	}
	done := make(chan error, 1)
	go func() { done <- m.Start() }()
	select {
	case <-resolving:
	case err := <-done:
		t.Fatalf("start skipped key resolution: %v", err)
	case <-time.After(testWait):
		t.Fatal("key resolution did not start")
	}
	release, _, err := m.BeginUpdate()
	if err != nil {
		t.Fatal(err)
	}
	m.BeginShutdown()
	release()
	if err := m.StopAndWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(resume)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "shutting down") {
			t.Fatalf("in-flight start: %v", err)
		}
	case <-time.After(testWait):
		t.Fatal("start did not finish")
	}
	if err := m.Restart(t.Context()); err == nil || !strings.Contains(err.Error(), "shutting down") || reads != 1 {
		t.Fatalf("restart after shutdown: %v, key reads: %d", err, reads)
	}
}

func TestShutdownCancelsPendingRecoveryAndRefusesRescheduling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := newTestManager(t)
		m.s.started = true
		m.resolveKey = func(string) keystore.ResolvedKey {
			t.Error("recovery reached the keychain during shutdown")
			return keystore.ResolvedKey{}
		}
		m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
			return nil, nil, errors.New("unexpected recovery")
		}
		m.handleTerminated(0, "unexpected exit")
		if view, _ := m.View(); !view.RecoveryScheduled {
			t.Fatal("exit did not schedule recovery")
		}
		m.BeginShutdown()
		m.scheduleRecovery()
		if view, _ := m.View(); view.RecoveryScheduled {
			t.Fatal("recovery remained scheduled during shutdown")
		}
		<-time.After(recoveryDelay(1))
		synctest.Wait()
		if view, _ := m.View(); view.Generation != 0 || view.RecoveryScheduled || view.RecoveryAttempt != 1 {
			t.Fatalf("timer restarted recovery after shutdown: %+v", view)
		}
	})
}

func TestStopWaitReportsTimeoutAndKeepsPIDBlockingRestart(t *testing.T) {
	m, _ := newTestManager(t)
	m.lock()
	m.s.generation, m.s.phase, m.s.pid = 7, PhaseStopping, 123
	m.publishAndUnlock()
	err := m.waitUntilStopped(context.Background(), 7, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "PID 123") {
		t.Fatalf("got %v", err)
	}
	if snapshot := m.Snapshot(); snapshot.Phase != PhaseError || snapshot.PID == nil || *snapshot.PID != 123 {
		t.Fatalf("snapshot %+v", snapshot)
	}
	if err := m.Start(); err == nil {
		t.Fatal("a remaining PID must block a restart")
	}
}

func TestStopAndWaitHandlesStoppedAndUnrecoverableStates(t *testing.T) {
	m, _ := newTestManager(t)
	if err := m.StopAndWait(context.Background()); err != nil {
		t.Fatalf("an already stopped manager should stop cleanly: %v", err)
	}
	m.lock()
	m.s.generation, m.s.phase, m.s.pid = 8, PhaseError, 99
	m.s.lastError = "manually terminate PID 99 before retrying"
	m.publishAndUnlock()
	if err := m.StopAndWait(context.Background()); err == nil || !strings.Contains(err.Error(), "PID 99") {
		t.Fatalf("a missing process handle must remain unrecoverable: %v", err)
	}
}

func TestUpdateGuardIsExclusiveAndReleases(t *testing.T) {
	m, _ := newTestManager(t)
	release, running, err := m.BeginUpdate()
	if err != nil || running {
		t.Fatalf("BeginUpdate: %v running=%v", err, running)
	}
	if _, _, err := m.BeginUpdate(); err == nil {
		t.Fatal("a second update must be refused")
	}
	if err := m.Start(); err == nil || err.Error() != "Application update in progress" {
		t.Fatalf("a start during an update: %v", err)
	}
	release()
	release()
	release, _, err = m.BeginUpdate()
	if err != nil {
		t.Fatalf("the guard did not release: %v", err)
	}
	release()
}

func TestServiceTestCancellationIsSingleUseAndScoped(t *testing.T) {
	m, _ := newTestManager(t)
	cancelled := 0
	release, err := m.RegisterServiceTest("main", "service_a", "test-1", func() { cancelled++ })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.RegisterServiceTest("main", "service_a", "test-1", func() {}); err == nil || err.Error() != control.ServiceTestAlreadyRunning {
		t.Fatalf("a duplicate registration: %v", err)
	}
	if m.CancelServiceTest("other-window", "service_a", "test-1") || m.CancelServiceTest("main", "service_b", "test-1") {
		t.Fatal("another owner or service cancelled the test")
	}
	if !m.CancelServiceTest("main", "service_a", "test-1") || cancelled != 1 {
		t.Fatal("the owner could not cancel its test")
	}
	if m.CancelServiceTest("main", "service_a", "test-1") || cancelled != 1 {
		t.Fatal("a cancellation is single use")
	}

	// A stale registration does not release a newer test with its key.
	newer, err := m.RegisterServiceTest("main", "service_a", "test-1", func() { cancelled++ })
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !m.CancelServiceTest("main", "service_a", "test-1") || cancelled != 2 {
		t.Fatal("the stale release removed the newer test")
	}
	newer()
}

// fakeCore serves the handshake and records the control calls it gets.
type fakeCore struct {
	server   *httptest.Server
	mu       sync.Mutex
	calls    []string
	shutdown chan struct{}
}

func newFakeCore(t *testing.T) *fakeCore {
	t.Helper()
	core := &fakeCore{shutdown: make(chan struct{}, 1)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /control/v1/health", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(Health{Status: "ok"})
	})
	mux.HandleFunc("GET /control/v1/version", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(Version{CoreVersion: "0.1.0-dev", ControlAPIVersion: "v1", ProtocolContractVersion: "v1", BuildCommit: "unknown"})
	})
	mux.HandleFunc("GET /control/v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(alphaCapabilities())
	})
	mux.HandleFunc("POST /control/v1/shutdown", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		core.shutdown <- struct{}{}
	})
	mux.HandleFunc("/control/v1/", func(w http.ResponseWriter, r *http.Request) {
		core.mu.Lock()
		core.calls = append(core.calls, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("Authorization"))
		core.mu.Unlock()
		w.Write([]byte(`{"ok":true}`))
	})
	core.server = httptest.NewServer(mux)
	t.Cleanup(core.server.Close)
	return core
}

func waitForPhase(t *testing.T, m *Manager, want Phase) View {
	t.Helper()
	deadline := time.After(testWait)
	for {
		view, changed := m.View()
		if view.Phase == want {
			return view
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("Core stayed %s, want %s (last error %v)", view.Phase, want, view.LastError)
		}
	}
}

func TestStartHandshakeCallAndGracefulStop(t *testing.T) {
	m, sessions := newTestManager(t)
	core := newFakeCore(t)
	var process *fakeChild
	m.spawn = func(spec spawnSpec) (child, <-chan processEvent, error) {
		process = &fakeChild{pid: 4321, events: make(chan processEvent, 4), args: spec.args}
		process.events <- processEvent{kind: processStdout, text: strings.Replace(readyLine(core.server.URL), "http://localhost:8317", "http://127.0.0.1:8317", 1)}
		return process, process.events, nil
	}
	if _, err := m.Call(context.Background(), control.Request{Method: http.MethodGet, Path: "/control/v1/services"}); err == nil ||
		err.Error() != prefs.T(prefs.LocaleEn, "host.sidecar.notReady") {
		t.Fatalf("a call before ready: %v", err)
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(); err == nil {
		t.Fatal("a second start must be refused while Core runs")
	}
	view := waitForPhase(t, m, PhaseReady)
	if view.CoreVersion == nil || *view.CoreVersion != "0.1.0-dev" {
		t.Fatalf("view %+v", view)
	}
	lines := strings.Split(strings.TrimSuffix(string(process.stdin), "\n"), "\n")
	if len(lines) != 3 || len(lines[0]) != 64 || lines[1] != "" || len(lines[2]) != 64 || lines[0] == lines[2] {
		t.Fatalf("stdin lines %q", lines)
	}
	for _, arg := range process.args {
		if strings.Contains(arg, lines[0]) || strings.Contains(arg, lines[2]) {
			t.Fatal("a token reached the arguments")
		}
	}
	// The session carries the observer token and the client gateway address.
	if len(sessions.published) != 1 || !strings.HasSuffix(sessions.published[0], " "+lines[2]) ||
		!strings.HasPrefix(sessions.published[0], "http://127.0.0.1:8317 ") {
		t.Fatalf("published sessions %q", sessions.published)
	}

	if _, err := control.Send(context.Background(), m, control.Request{Method: http.MethodGet, Path: "/control/v1/services?limit=200"}); err != nil {
		t.Fatal(err)
	}
	core.mu.Lock()
	calls := core.calls
	core.mu.Unlock()
	if len(calls) != 1 || calls[0] != "GET /control/v1/services?limit=200 Bearer "+lines[0] {
		t.Fatalf("calls %q", calls)
	}

	stopped := make(chan error, 1)
	go func() { stopped <- m.StopAndWait(context.Background()) }()
	select {
	case <-core.shutdown:
		process.terminate("astrlink-core exited with code 0")
	case err := <-stopped:
		t.Fatalf("the stop returned before Core was asked to shut down: %v", err)
	case <-time.After(testWait):
		t.Fatal("Core was never asked to shut down")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testWait):
		t.Fatal("the stop did not finish")
	}
	if snapshot := m.Snapshot(); snapshot.Phase != PhaseStopped || snapshot.PID != nil || snapshot.LastError != nil {
		t.Fatalf("snapshot %+v", snapshot)
	}
}

type unreadableTree struct {
	fakeTree
	queryErr error
}

func (tree *unreadableTree) Running() (uint32, error) {
	if tree.queryErr != nil {
		return 0, tree.queryErr
	}
	return tree.fakeTree.Running()
}

func TestJobAttachedBeforeStartupAndRetainedOnQueryFailure(t *testing.T) {
	m, _ := newTestManager(t)
	process := &fakeChild{pid: 42, events: make(chan processEvent, 1)}
	m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
		return process, process.events, nil
	}
	unreadable := errors.New("query failed")
	tree := &unreadableTree{queryErr: unreadable}
	m.attachJob = func(pid int) (processTree, error) {
		if pid != process.pid || process.stdin != nil {
			t.Fatal("startup payload was released before job assignment")
		}
		return tree, nil
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	if len(process.stdin) == 0 {
		t.Fatal("missing startup payload after job assignment")
	}
	if err := m.WaitForProcessTreeExit(t.Context(), 0); !errors.Is(err, unreadable) || tree.closed {
		t.Fatalf("unreadable active job was ignored or released: %v", err)
	}
	if err := m.StopAndWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.WaitForProcessTreeExit(t.Context(), 0); !errors.Is(err, unreadable) {
		t.Fatalf("an unreadable job was treated as empty: %v", err)
	}
	if !tree.terminated || tree.closed {
		t.Fatal("lost the unreadable job handle")
	}
	tree.queryErr = nil
	tree.set(1)
	if err := m.WaitForProcessTreeExit(t.Context(), 0); err == nil || tree.closed {
		t.Fatal("lost a running helper after a transient query error")
	}
	tree.set(0)
	if err := m.WaitForProcessTreeExit(t.Context(), 0); err != nil || !tree.closed {
		t.Fatalf("empty job not released: %v", err)
	}
}

func TestStartFailuresKillTheProcessAndRecordWhy(t *testing.T) {
	tests := []struct {
		name                                   string
		spawnErr, stdinErr, killErr, attachErr error
		wantError                              string
	}{
		{name: "spawn", spawnErr: errors.New("no such file"), wantError: "unable to spawn astrlink-core: no such file"},
		{name: "stdin", stdinErr: errors.New("broken pipe"), wantError: "unable to deliver local control token to astrlink-core: broken pipe; astrlink-core termination request succeeded"},
		{name: "stdin with a failed kill", stdinErr: errors.New("broken pipe"), killErr: errors.New("access denied"), wantError: "manually terminate PID 77"},
		{name: "job object", attachErr: errors.New("denied"), wantError: "unable to assign astrlink-core PID 77 to the desktop Job Object: denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newTestManager(t)
			tree := &fakeTree{}
			m.attachJob = func(int) (processTree, error) {
				if tt.attachErr != nil {
					return nil, tt.attachErr
				}
				return tree, nil
			}
			process := &fakeChild{pid: 77, events: make(chan processEvent, 1), stdinErr: tt.stdinErr, killErr: tt.killErr}
			m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
				if tt.spawnErr != nil {
					return nil, nil, tt.spawnErr
				}
				return process, process.events, nil
			}
			err := m.Start()
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("got %v, want %q", err, tt.wantError)
			}
			snapshot := m.Snapshot()
			if snapshot.Phase != PhaseError || (snapshot.PID != nil) != (tt.killErr != nil) {
				t.Fatalf("snapshot %+v", snapshot)
			}
			if tt.attachErr != nil && process.stdin != nil {
				t.Fatal("startup payload sent despite failed assignment")
			}
			if tt.killErr != nil {
				process.killErr = nil
				if err := m.StopAndWait(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if tt.stdinErr != nil && (!tree.terminated || !tree.closed) {
				t.Fatal("stdin failure leaked the attached job")
			}
		})
	}
}

func TestAnInvalidReadyLineStopsTheGeneration(t *testing.T) {
	m, _ := newTestManager(t)
	m.Configure(func() prefs.Preferences {
		p := prefs.Default(prefs.DefaultInferencePort)
		p.CoreAutoRecover = false
		return p
	}())
	var process *fakeChild
	m.spawn = func(spawnSpec) (child, <-chan processEvent, error) {
		process = &fakeChild{pid: 9, events: make(chan processEvent, 4)}
		process.events <- processEvent{kind: processStdout, text: `{"event":"started"}`}
		return process, process.events, nil
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	view := waitForPhase(t, m, PhaseExited)
	if view.LastError == nil || !strings.Contains(*view.LastError, "unexpected astrlink-core event") {
		t.Fatalf("view %+v", view)
	}
}

func TestExpiredDrainLeaseDoesNotForceStop(t *testing.T) {
	m, _ := newTestManager(t)
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/control/v1/shutdown" || r.Header.Get("If-Match") != `"expired"` || r.Header.Get("Authorization") != "Bearer local-test-token" {
			t.Error("missing lease or host token")
		}
		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer refused.Close()
	m.setReadyForTest(1, mustReady(t, refused.URL))
	child := &fakeChild{pid: 123, events: make(chan processEvent, 1)}
	m.lock()
	m.s.child = child
	m.unlock()
	if err := m.StopDrained(t.Context(), "expired"); !errors.Is(err, control.ErrDrainLeaseLost) {
		t.Fatal("stale lease accepted")
	}
	if view, _ := m.View(); view.Phase != PhaseReady {
		t.Fatalf("Core left %s", view.Phase)
	}
	select {
	case <-child.events:
		t.Fatal("gateway was killed")
	default:
	}
}

func TestDrainedShutdownWithLostReplyReconcilesTerminatedChild(t *testing.T) {
	m, _ := newTestManager(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-Match") != `"lease"` {
			t.Error("missing lease")
		}
		m.lock()
		m.s.phase, m.s.child, m.s.pid = PhaseStopped, nil, 0
		m.publishAndUnlock()
		panic(http.ErrAbortHandler) // exit before the client sees 202
	}))
	defer server.Close()
	m.setReadyForTest(1, mustReady(t, server.URL))
	m.lock()
	m.s.child = &fakeChild{pid: 123, events: make(chan processEvent, 1)}
	m.unlock()
	err := m.StopDrained(t.Context(), "lease")
	var accepted *acceptedStopError
	if !control.IsTransportError(err) || !errors.As(err, &accepted) || !accepted.StoppedAfterAcceptance() {
		t.Fatalf("lost reply must restore the stopped generation: %v", err)
	}
}

func TestAcceptedShutdownReconcilesGeneration(t *testing.T) {
	if stopTimeout <= 5*time.Second {
		t.Fatal("stop deadline shorter than Core grace period")
	}
	for _, tc := range []struct {
		name       string
		generation uint64
		phase      Phase
		stopped    bool
	}{
		{"exited", 1, PhaseExited, true}, {"superseded", 2, PhaseReady, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestManager(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				m.lock()
				m.s.generation = tc.generation
				m.s.phase = tc.phase
				if tc.stopped {
					m.s.child = nil
					m.s.pid = 0
				}
				m.publishAndUnlock()
				w.WriteHeader(http.StatusAccepted)
			}))
			defer server.Close()
			m.setReadyForTest(1, mustReady(t, server.URL))
			m.lock()
			m.s.child = &fakeChild{pid: 123, events: make(chan processEvent, 1)}
			m.unlock()
			err := m.StopDrained(t.Context(), "lease")
			var accepted *acceptedStopError
			if !errors.As(err, &accepted) || accepted.StoppedAfterAcceptance() != tc.stopped {
				t.Fatal(err)
			}
		})
	}
}

func TestDrainedStopTimeoutRequiresRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _ := newTestManager(t)
		m.lock()
		m.s.generation = 1
		m.s.phase = PhaseStopping
		m.s.child = &fakeChild{pid: 123, events: make(chan processEvent, 1)}
		m.unlock()
		start := time.Now()
		err := m.waitForDrainedStop(t.Context(), 1)
		var accepted *acceptedStopError
		if !errors.As(err, &accepted) || accepted.StoppedAfterAcceptance() || time.Since(start) != stopTimeout {
			t.Fatal(err)
		}
	})
}
