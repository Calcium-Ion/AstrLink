package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func installation(t *testing.T, cfg Config) *Service {
	t.Helper()
	s, err := New(cfg)
	must(t, err)
	t.Cleanup(s.Close)
	return s
}

type lockableVault struct {
	testVault
	locked bool
}

func (v *lockableVault) Get(name string) ([]byte, error) {
	if v.locked {
		return nil, store.ErrKeystoreLocked
	}
	return v.testVault.Get(name)
}

func TestRetryLockedInstallation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
	}{{"disabled", false}, {"relay", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			vault := new(lockableVault)
			cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
			s := installation(t, cfg)
			endpoint := "wss://relay.example.test"
			_, err := s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{RelayMode: new("custom"), CustomRelayURL: &endpoint})
			must(t, err)
			before, err := s.Bridge().Enable(ctx, "relay")
			must(t, err)
			if !tc.enabled {
				_, err = s.Bridge().Disable(ctx, false)
				must(t, err)
			}
			s.Close()
			vault.locked = true
			cold := installation(t, cfg)
			if !errors.Is(cold.Resume(ctx), store.ErrKeystoreLocked) {
				t.Fatal("missing locked pause")
			}
			vault.locked = false
			snap, err := cold.Bridge().Enable(ctx, "resume")
			must(t, err)
			if snap.Enabled != tc.enabled || (cold.net != nil) != tc.enabled || snap.KeystoreLocked || snap.LocalDeviceID != before.LocalDeviceID || snap.Transports != before.Transports || snap.Transports.CustomRelayURL != endpoint {
				t.Fatal("retry changed consent, mode, identity or relay")
			}
		})
	}
}

type stalledMailbox struct {
	memoryBox
	entered chan struct{}
	stopped chan struct{}
	closed  atomic.Bool
}

func (b *stalledMailbox) CloseIdleConnections() { b.closed.Store(true) }

func (b *stalledMailbox) Get(ctx context.Context, _, _, _ string) (relayclient.Object, error) {
	close(b.entered)
	<-ctx.Done()
	close(b.stopped)
	return relayclient.Object{}, ctx.Err()
}

func TestResumeDoesNotBlockOnMailbox(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	box := &stalledMailbox{entered: make(chan struct{}), stopped: make(chan struct{})}
	cfg := offlineRelayConfig(t, box)
	cfg.Directory, cfg.DeviceName, cfg.Vault = t.TempDir(), "local", new(testVault)
	first := installation(t, cfg)
	_, err := first.Bridge().Enable(ctx, "relay")
	must(t, err)
	must(t, first.host.CreateGroup(ctx))
	first.Close()
	s := installation(t, cfg)
	done := make(chan error, 1)
	go func() { done <- s.Resume(ctx) }()
	select {
	case err := <-done:
		must(t, err)
	case <-ctx.Done():
		t.Fatal("resume waited for a network reply")
	}
	select {
	case <-box.entered:
	case <-ctx.Done():
		t.Fatal("resume never polled the relay")
	}
	snap, err := s.Bridge().GetSnapshot(ctx)
	must(t, err)
	if !snap.Enabled {
		t.Fatal("missing resumed state")
	}
	disabled := make(chan error, 1)
	go func() { _, err := s.Bridge().Disable(ctx, false); disabled <- err }()
	select {
	case err := <-disabled:
		must(t, err)
	case <-ctx.Done():
		t.Fatal("disable blocked by startup poll")
	}
	select {
	case <-box.stopped:
	default:
		t.Fatal("disable did not join the startup poll")
	}
}

func TestCanceledActivationAndEarlyDisable(t *testing.T) {
	ctx := t.Context()
	box := &stalledMailbox{entered: make(chan struct{}), stopped: make(chan struct{})}
	cfg := offlineRelayConfig(t, box)
	cfg.Directory, cfg.DeviceName, cfg.Vault = t.TempDir(), "local", new(testVault)
	first := installation(t, cfg)
	_, err := first.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	must(t, first.host.CreateGroup(ctx))
	_, err = first.Bridge().Disable(ctx, false)
	must(t, err)
	attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := first.Bridge().Enable(attempt, "relay"); done <- err }()
	select {
	case <-box.entered:
		cancel()
	case err := <-done:
		t.Fatal("early activation result", err)
	case <-attempt.Done():
		t.Fatal("activation stalled before poll")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("expected canceled activation", err)
	}
	if !box.closed.Load() {
		t.Fatal("activation returned before mailbox shutdown")
	}
	first.Close()
	cold := installation(t, cfg)
	must(t, cold.Resume(ctx))
	if cold.net != nil || cold.settings.enabled || cold.settings.Relay {
		t.Fatal("canceled activation persisted")
	}
	_, err = cold.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	cold.Close()
	// Before startup loads the installation, the in-memory enabled flag is false.
	early := installation(t, cfg)
	_, err = early.Bridge().Disable(ctx, false)
	must(t, err)
	early.Close()
	final := installation(t, cfg)
	must(t, final.Resume(ctx))
	if final.net != nil || final.settings.enabled || final.host == nil {
		t.Fatal("early disable not persisted")
	}
}

// Fail the second Set in SaveSettings, after the prepared vault record
// and the SQLite commit, optionally through the rollback attempt too.
type finalizationVault struct {
	testVault
	writes     int
	failAt     int
	stayLocked bool
}

func (v *finalizationVault) Set(key string, data []byte) error {
	v.writes++
	if v.failAt != 0 && (v.writes == v.failAt || v.writes > v.failAt && v.stayLocked) {
		return store.ErrKeystoreLocked
	}
	return v.testVault.Set(key, data)
}

func TestActivationVaultFinalizationFailure(t *testing.T) {
	for _, name := range []string{"transient", "locked-through-restart"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			vault := &finalizationVault{stayLocked: name == "locked-through-restart"}
			cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
			s := installation(t, cfg)
			before, err := s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
			must(t, err)
			vault.failAt = vault.writes + 2
			if _, err := s.Bridge().Enable(ctx, "direct_only"); !errors.Is(err, store.ErrKeystoreLocked) || s.net != nil {
				t.Fatal("activation succeeded despite failed finalization", err)
			}
			s.Close()
			vault.failAt = 0
			cold := installation(t, cfg)
			must(t, cold.Resume(ctx))
			after, err := cold.Bridge().GetSnapshot(ctx)
			must(t, err)
			saved, err := cold.host.LocalSettings(ctx)
			must(t, err)
			if after.Enabled || after.LocalDeviceID != before.LocalDeviceID || after.AutoSyncOnSave || cold.net != nil || saved == nil || saved.Enabled {
				t.Fatal("failed activation persisted consent or lost settings")
			}
			_, err = cold.Bridge().Enable(ctx, "direct_only")
			must(t, err)
			cold.Close()
			next := installation(t, cfg)
			must(t, next.Resume(ctx))
			if next.net == nil {
				t.Fatal("recovery blocked a subsequent successful activation")
			}
		})
	}
}

type transientDeleteVault struct {
	testVault
	attempts int
}

func (v *transientDeleteVault) Delete(account string) error {
	v.attempts++
	if v.attempts == 1 {
		return store.ErrKeystoreLocked
	}
	return v.testVault.Delete(account)
}

func TestFailedForgetInvalidatesDelayedUpdate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	u := &heldUpdater{new(testUpdates), make(chan context.Context, 1), make(chan struct{}), make(chan struct{})}
	s := installation(t, Config{Directory: t.TempDir(), DeviceName: "target", Vault: new(transientDeleteVault), Updater: u, Clock: isolatedClock()})
	_, err := s.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	must(t, s.host.CreateGroup(ctx))
	state, err := s.host.Snapshot(ctx)
	must(t, err)
	defer state.GroupKeys.Clear()
	primary := checkpoint(t, newDevice(t, Config{}, "primary"))
	defer primary.GroupKeys.Clear()
	m, err := state.Manifest.Add(state.Device.Identity, group.Member{
		PublicDevice: primary.Device.Public(), Role: connect.Primary, Scope: group.DefaultScope(connect.Primary),
	})
	must(t, err)
	must(t, s.host.CommitManifest(ctx, m))
	n := s.net
	id := store.NewOperationID().String()
	auth := &crypto.Session{Peer: primary.Device.Public(), KeyGen: m.KeyGen}
	msg, err := message(connect.UpdateStart, connect.UpdateStartRequest{OperationID: id, TargetVersion: "2.0.0"})
	must(t, err)
	reply := make(chan error, 1)
	go func() {
		_, err := s.Dispatch(ctx, auth, msg)
		reply <- err
	}()
	select {
	case <-u.entered:
	case err := <-reply:
		t.Fatal("admission returned early", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	s.mu.RLock()
	op := s.operations[id]
	s.mu.RUnlock()
	if op == nil || op.host != s.host {
		t.Fatal("claim did not retain the admitting store")
	}
	if _, err := s.Bridge().Disable(ctx, true); !errors.Is(err, store.ErrKeystoreLocked) {
		t.Fatal("expected vault cleanup failure after detaching the store", err)
	}
	if s.host != nil || len(s.operations) != 0 {
		t.Fatal("failed cleanup left a detached claim live")
	}
	close(u.release)
	select {
	case <-u.done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Admission holds updateMu until it has handled the delayed result.
	s.updateMu.Lock()
	s.updateMu.Unlock()
	must(t, n.finishUpdate(id, op, connect.OperationSucceeded))
	if _, err := s.Bridge().Disable(ctx, true); err != nil {
		t.Fatal("could not retry cleanup", err)
	}
	_, err = s.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	must(t, n.finishUpdate(id, op, connect.OperationFailed))
	events, err := s.host.Events(ctx)
	must(t, err)
	if len(events) != 0 || len(s.operations) != 0 {
		t.Fatal("old job reached the new installation")
	}
}

func TestForgetRetriesVaultAfterRestart(t *testing.T) {
	ctx := t.Context()
	vault := new(transientDeleteVault)
	cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
	s := installation(t, cfg)
	before, err := s.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	must(t, s.host.CreateGroup(ctx))
	if _, err = s.Bridge().Disable(ctx, true); !errors.Is(err, store.ErrKeystoreLocked) {
		t.Fatal("missing vault deletion error", err)
	}
	s.Close()
	path := filepath.Join(cfg.Directory, "connect.db")
	marker := filepath.Join(cfg.Directory, forgetPendingFile)
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatal("missing independent cleanup marker")
	}
	cold := installation(t, cfg)
	checkPending := func() {
		t.Helper()
		snap, err := cold.Bridge().GetSnapshot(ctx)
		must(t, err)
		if !snap.ForgetPending || !snap.Paused || snap.ReviewRequired || snap.KeystoreLocked || snap.Enabled || snap.LocalDeviceID != "" {
			t.Fatal("missing retryable cleanup state")
		}
		if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) || vault.data == nil || vault.attempts != 1 {
			t.Fatal("pending cleanup opened another installation or lost the vault entry")
		}
	}
	checkPending()
	must(t, cold.Resume(ctx))
	checkPending()
	if _, err = cold.Bridge().Enable(ctx, "direct_only"); !errors.Is(err, store.ErrReviewRequired) {
		t.Fatal("activation bypassed pending cleanup")
	}
	if _, err = cold.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{}); !errors.Is(err, store.ErrReviewRequired) {
		t.Fatal("settings bypassed pending cleanup")
	}
	checkPending()
	clean, err := cold.Bridge().Disable(ctx, true)
	must(t, err)
	if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) || vault.data != nil || vault.attempts != 2 || clean.ForgetPending || clean.Paused {
		t.Fatal("unfinished vault cleanup")
	}
	after, err := cold.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	if !after.Enabled || after.LocalDeviceID == before.LocalDeviceID || after.GroupID != "" {
		t.Fatal("failed to activate a new installation")
	}
}

type unavailableClear struct {
	*testSync
	calls int
}

func (c *unavailableClear) ClearGroup(context.Context) error {
	c.calls++
	if c.calls == 1 {
		return connect.Busy
	}
	return nil
}

func TestReviewForgetRetriesCoreClear(t *testing.T) {
	ctx := t.Context()
	vault := new(testVault)
	core := new(unavailableClear)
	cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault, Sync: core}
	s := installation(t, cfg)
	_, err := s.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	s.Close()
	vault.data = []byte("invalid")
	s = installation(t, cfg)
	if _, err = s.Bridge().Disable(ctx, true); !errors.Is(err, connect.Busy) {
		t.Fatal("missed Core reset failure", err)
	}
	s.Close()
	if _, err = os.Stat(filepath.Join(cfg.Directory, "connect.db")); err != nil || vault.data == nil {
		t.Fatal("cleanup deleted local state before Core reset")
	}
	cold := installation(t, cfg)
	must(t, cold.Resume(ctx))
	snap, err := cold.Bridge().GetSnapshot(ctx)
	must(t, err)
	if !snap.ForgetPending || !snap.Paused || core.calls != 1 {
		t.Fatal("marker lost or used as authorization to clear Core")
	}
	clean, err := cold.Bridge().Disable(ctx, true)
	must(t, err)
	if core.calls != 2 || clean.ForgetPending || clean.ReviewRequired || vault.data != nil {
		t.Fatal("review recovery failed")
	}
}

func TestForgetRetriesLockedDatabase(t *testing.T) {
	ctx := t.Context()
	vault := new(testVault)
	cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
	s := installation(t, cfg)
	before, err := s.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	must(t, s.host.CreateGroup(ctx))
	path := filepath.Join(cfg.Directory, "connect.db")
	s.removeFile = func(file string) error {
		if file == path {
			return os.ErrPermission
		}
		return os.Remove(file)
	}
	if _, err = s.Bridge().Disable(ctx, true); !errors.Is(err, connect.VerifyFailed) {
		t.Fatal("missed database removal failure", err)
	}
	failed, err := s.Bridge().GetSnapshot(ctx)
	must(t, err)
	if vault.data == nil || s.host != nil || failed.Enabled || !failed.Paused || !failed.ForgetPending || failed.ReviewRequired {
		t.Fatal("failed deletion stranded the installation")
	}
	s.Close()
	retry := installation(t, cfg)
	must(t, retry.openExisting(ctx))
	if !retry.settings.forgetPending || retry.settings.enabled {
		t.Fatal("cleanup intent not persisted")
	}
	clean, err := retry.Bridge().Disable(ctx, true)
	must(t, err)
	if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) || vault.data != nil || clean.Paused || clean.ForgetPending || clean.LocalDeviceID != "" {
		t.Fatal("cleanup retry left an installation")
	}
	after, err := retry.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	if after.LocalDeviceID == before.LocalDeviceID || after.GroupID != "" {
		t.Fatal("forgotten installation restored")
	}
}

func TestExplicitForgetAfterReviewRequired(t *testing.T) {
	for _, name := range []string{"missing", "invalid", "already-open"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			vault := new(testVault)
			cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
			s := installation(t, cfg)
			_, err := s.Bridge().Enable(ctx, "direct_only")
			must(t, err)
			_, err = s.Bridge().Disable(ctx, false)
			must(t, err)
			if name != "already-open" {
				s.Close()
				s = installation(t, cfg)
			}
			if name == "missing" {
				vault.data = nil
			} else {
				vault.data = []byte("invalid")
			}
			if name != "already-open" && !errors.Is(s.Resume(ctx), store.ErrReviewRequired) {
				t.Fatal("orphan installation did not pause")
			}
			if _, err = s.Bridge().Disable(ctx, false); !errors.Is(err, store.ErrReviewRequired) {
				t.Fatal("ordinary pause bypassed review")
			}
			path := filepath.Join(cfg.Directory, "connect.db")
			if _, err = os.Stat(path); err != nil {
				t.Fatal("implicitly cleared orphaned database")
			}
			clean, err := s.Bridge().Disable(ctx, true)
			must(t, err)
			if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) || vault.data != nil || clean.Paused || clean.ReviewRequired || clean.ForgetPending {
				t.Fatal("explicit cleanup failed")
			}
			_, err = s.Bridge().Enable(ctx, "direct_only")
			must(t, err)
		})
	}
}

type unavailableReset struct {
	*testSync
	calls int
	group string
}

func (u *unavailableReset) ResetGroup(_ context.Context, from, to string) error {
	if from != u.group || to != "" {
		return connect.InvalidFrame
	}
	u.calls++
	if u.calls == 1 {
		return connect.Busy
	}
	return nil
}

func TestForgetSurvivesCoreOutage(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "retry"
		if restart {
			name = "restart"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			core := new(unavailableReset)
			vault := new(testVault)
			cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault, Sync: core}
			s := installation(t, cfg)
			_, err := s.Bridge().Enable(ctx, "direct_only")
			must(t, err)
			must(t, s.host.CreateGroup(ctx))
			before, err := s.Bridge().GetSnapshot(ctx)
			must(t, err)
			core.group = before.GroupID
			s.net.revoked.Store(true)
			s.net.cancel()
			if _, err = s.Bridge().Disable(ctx, true); !errors.Is(err, connect.Busy) {
				t.Fatal("expected transient reset failure", err)
			}
			snap, err := s.Bridge().GetSnapshot(ctx)
			must(t, err)
			policy, err := s.host.LocalSettings(ctx)
			must(t, err)
			if snap.Enabled || !snap.Paused || snap.ReviewRequired || !snap.ForgetPending || !policy.ForgetPending || policy.Enabled {
				t.Fatal("missing durable cleanup intent")
			}
			if _, err = s.Bridge().Enable(ctx, "direct_only"); !errors.Is(err, store.ErrReviewRequired) {
				t.Fatal("restarted a departed identity")
			}
			if restart {
				s.Close()
				s = installation(t, cfg)
				must(t, s.Resume(ctx))
			} else {
				_, err = s.Bridge().Disable(ctx, true)
				must(t, err)
			}
			snap, err = s.Bridge().GetSnapshot(ctx)
			must(t, err)
			if core.calls != 2 || snap.Enabled || snap.Paused || snap.GroupID != "" || snap.LocalDeviceID != "" || vault.data != nil {
				t.Fatal("cleanup incomplete")
			}
		})
	}
}

func TestPersistLANConsentAndRefresh(t *testing.T) {
	ctx := t.Context()
	current := netip.MustParsePrefix("192.168.10.12/24")
	nic := "wifi"
	list := func() ([]transport.Interface, error) {
		return []transport.Interface{{NIC: net.Interface{Name: nic, Flags: net.FlagUp}, Prefixes: []netip.Prefix{current}}}, nil
	}
	cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: new(testVault), Interfaces: list}
	first := installation(t, cfg)
	_, err := first.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(true)})
	must(t, err)
	// Simulate an enabled installation moving to another subnet before
	// restart. No socket should be opened on the unfamiliar address.
	saved, err := first.host.LocalSettings(ctx)
	must(t, err)
	saved.Enabled = true
	must(t, first.host.SaveSettings(ctx, *saved, nil, nil))
	first.Close()
	current = netip.MustParsePrefix("192.168.11.40/24")
	s := installation(t, cfg)
	must(t, s.Resume(ctx))
	if s.net == nil || len(s.net.currentListeners()) != 0 {
		t.Fatal("new network automatically approved")
	}
	_, err = s.Bridge().Disable(ctx, false)
	must(t, err)
	check := func(n int) {
		t.Helper()
		grants, err := s.host.LocalSettings(ctx)
		must(t, err)
		found, err := transport.Detect(list, nil, false, grants.ApprovedLAN...)
		must(t, err)
		if len(found) != n {
			t.Fatal("unexpected LAN binding count", len(found))
		}
	}
	current = netip.MustParsePrefix("192.168.10.40/24")
	check(1)
	nic = "unknown"
	check(0)
	nic = "wifi"
	current = netip.MustParsePrefix("192.168.11.40/24")
	check(0)
	_, err = s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(false)})
	must(t, err)
	check(0)
	_, err = s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(true)})
	must(t, err)
	check(1)
	current = netip.MustParsePrefix("192.168.10.12/24")
	check(0)
}

type countingVault struct {
	testVault
	reads     atomic.Int32
	locked    atomic.Bool
	denyWrite bool
}

func (v *countingVault) Get(key string) ([]byte, error) {
	v.reads.Add(1)
	if v.locked.Load() {
		return nil, store.ErrKeystoreLocked
	}
	return v.testVault.Get(key)
}

func (v *countingVault) Set(key string, data []byte) error {
	if v.denyWrite {
		return store.ErrKeystoreLocked
	}
	return v.testVault.Set(key, data)
}

func TestFirstEnableDeniedLeavesNoInstallation(t *testing.T) {
	for _, denyWrite := range []bool{false, true} {
		vault := &countingVault{denyWrite: denyWrite}
		vault.locked.Store(!denyWrite)
		cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
		s := installation(t, cfg)
		if _, err := s.Bridge().Enable(t.Context(), "direct_only"); !errors.Is(err, store.ErrKeystoreLocked) {
			t.Fatal(err)
		}
		s.Close()
		if _, err := os.Stat(filepath.Join(cfg.Directory, "connect.db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("orphan database", err)
		}
		vault.reads.Store(0)
		cold := installation(t, cfg)
		must(t, cold.Resume(t.Context()))
		if vault.reads.Load() != 0 {
			t.Fatal("prompted the vault on a fresh startup")
		}
	}
}

func TestSnapshotReadsVaultOnce(t *testing.T) {
	vault := new(countingVault)
	s := installation(t, Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault})
	_, err := s.Bridge().UpdateSettings(t.Context(), ConnectSettingsPatch{})
	must(t, err)
	must(t, s.host.CreateGroup(t.Context()))
	vault.reads.Store(0)
	snap, err := s.Bridge().GetSnapshot(t.Context())
	must(t, err)
	if vault.reads.Load() != 1 || len(snap.Activities) != 1 || snap.LocalRole != connect.Primary {
		t.Fatal("inconsistent view or extra vault calls")
	}
}

func TestCandidateRoutesReadVaultOnce(t *testing.T) {
	ctx := t.Context()
	vault := new(countingVault)
	s := installation(t, Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault})
	_, err := s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{})
	must(t, err)
	must(t, s.host.CreateGroup(ctx))
	state, err := s.host.Snapshot(ctx)
	must(t, err)
	defer state.GroupKeys.Clear()
	b, c := newDevice(t, Config{}, "B"), newDevice(t, Config{}, "C")
	for _, d := range []*device{b, c} {
		peer := checkpoint(t, d)
		state.Manifest, err = state.Manifest.Add(state.Device.Identity, group.Member{
			PublicDevice: peer.Device.Public(), Role: connect.Follower, Scope: group.DefaultScope(connect.Follower),
		})
		must(t, err)
		must(t, s.host.CommitManifest(ctx, state.Manifest))
	}
	addr := netip.MustParseAddrPort("192.168.7.2:2345")
	must(t, s.host.UpdatePeerRoutes(ctx, b.id, []netip.AddrPort{addr}, time.Time{}))
	n := &network{
		Service: s, localID: state.Device.Identity.DeviceID(), ctx: ctx,
		manager:  transport.NewSessionManager(ctx, s.host, s.cfg.Clock, nil),
		bindings: []transport.Binding{{Route: transport.LAN, Prefix: netip.MustParsePrefix("192.168.7.1/24")}},
		known:    map[netip.AddrPort]time.Time{addr: time.Now().Add(time.Minute)},
	}
	check := func(id string, want int) []transport.Candidate {
		t.Helper()
		vault.reads.Store(0)
		list, err := n.candidates(ctx, state, id, false)
		must(t, err)
		if got := vault.reads.Load(); got != 1 || len(list) != want {
			t.Fatalf("got %d vault reads and %d candidates, want one read and %d candidates", got, len(list), want)
		}
		return list
	}
	check(c.id, 1) // Offline B's persisted route does not reserve the beacon.
	peer := &crypto.Session{Peer: checkpoint(t, c).Device.Public()}
	n.learnDirect(ctx, peer, []string{addr.String()})
	late := check(c.id, 1)[0].OnWrongPeer
	late()
	check(c.id, 0)
	check(b.id, 1)
	other := netip.MustParseAddrPort("192.168.7.3:3456")
	n.learnDirect(ctx, peer, []string{other.String()})
	check(c.id, 1) // Merging stale routes cannot clear the earlier mismatch.
	n.learnDirect(ctx, peer, []string{addr.String()})
	late() // The callback predates the new authenticated advertisement.
	check(c.id, 2)
}

type wakeBox struct {
	*memoryBox
	read chan struct{}
}

func (b *wakeBox) Get(ctx context.Context, id, token, etag string) (relayclient.Object, error) {
	obj, err := b.memoryBox.Get(ctx, id, token, etag)
	select {
	case b.read <- struct{}{}:
	default:
	}
	return obj, err
}

func TestActiveVaultUnlockRestartsRoutesAndMonitor(t *testing.T) {
	for _, trigger := range []string{"tick", "snapshot", "resume"} {
		t.Run(trigger, func(t *testing.T) { testVaultUnlock(t, trigger) })
	}
}

func testVaultUnlock(t *testing.T, trigger string) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	requests := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	tunnel, err := relayclient.NewTunnelClient("ws"+strings.TrimPrefix(srv.URL, "http"), relayclient.WithLoopbackForTest(nil))
	must(t, err)
	clock, tick := monitorClock(t)
	wait := clock.Wait
	retries := make(chan chan struct{})
	clock.Wait = func(ctx context.Context, d time.Duration) error {
		if d != vaultRetryInterval {
			return wait(ctx, d)
		}
		resume := make(chan struct{})
		select {
		case retries <- resume:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-resume:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	vault := new(countingVault)
	box := &wakeBox{new(memoryBox), make(chan struct{}, 1)}
	core := &testSync{doc: "{}"}
	s := installation(t, Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault, Clock: clock, Box: box, Tunnel: tunnel, Sync: core})
	_, err = s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{})
	must(t, err)
	core.host = s.host
	must(t, s.host.CreateGroup(ctx))
	snap, err := s.Bridge().Enable(ctx, "relay")
	must(t, err)
	if snap.SyncBoxRevision != 1 {
		t.Fatal("no initial sync")
	}
	select {
	case <-requests:
	case <-ctx.Done():
		t.Fatal("no registration")
	}
	vault.locked.Store(true)
	tick()
	for i := 0; i < 2; i++ {
		select {
		case resume := <-retries:
			snap, err = s.Bridge().GetSnapshot(ctx)
			must(t, err)
			if !snap.Paused || !snap.KeystoreLocked {
				t.Fatal("missing pause")
			}
			tick()
			if i == 0 {
				close(resume)
				continue
			}
			select {
			case <-box.read:
			default:
			}
			vault.locked.Store(false)
			switch trigger {
			case "snapshot":
				_, err = s.Bridge().GetSnapshot(ctx)
				must(t, err)
			case "resume":
				_, err = s.Bridge().Enable(ctx, "resume")
				must(t, err)
			default:
				close(resume)
			}
		case <-ctx.Done():
			t.Fatal("registration did not retry")
		}
	}
	select {
	case <-requests:
	case <-ctx.Done():
		t.Fatal("registration did not resume")
	}
	// No periodic status or mailbox tick is needed, including when the
	// vault itself recovers on its retry clock.
	select {
	case <-box.read:
	case <-ctx.Done():
		t.Fatal("unlock did not wake mailbox reconciliation")
	}
	box.mu.Lock()
	before := box.conditional
	box.mu.Unlock()
	tick()
	box.mu.Lock()
	after := box.conditional
	box.mu.Unlock()
	if before == 0 || after != before {
		t.Fatal("expected one conditional unlock poll and no status-tick poll")
	}
	snap, err = s.Bridge().GetSnapshot(ctx)
	must(t, err)
	if !snap.Enabled || snap.Paused || snap.SyncBoxRevision != 1 {
		t.Fatal("sync did not recover")
	}
}
