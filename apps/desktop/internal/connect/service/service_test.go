package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

type testVault struct{ data []byte }

func (v *testVault) Get(string) ([]byte, error) {
	if v.data == nil {
		return nil, keystore.ErrNotFound
	}
	return bytes.Clone(v.data), nil
}

func (v *testVault) Set(_ string, data []byte) error { v.data = bytes.Clone(data); return nil }

type testSync struct {
	host    *store.Store
	mu      sync.Mutex
	doc     string
	applied int
	scope   connect.SyncScope
}

func (c *testSync) Status(context.Context, string, connect.SyncScope) (SyncStatus, error) {
	return SyncStatus{}, nil
}
func (c *testSync) Export(ctx context.Context, _ string, scope connect.SyncScope) (SyncExport, error) {
	st, err := c.host.Snapshot(ctx)
	defer st.GroupKeys.Clear()
	if err != nil {
		return SyncExport{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	sum := sha256.Sum256([]byte(c.doc))
	return SyncExport{GroupID: st.Manifest.GroupID, ExportID: "core-export", Revision: 17, Scope: contract.SyncScope(scope), ContentDigest: hex.EncodeToString(sum[:]), DocumentJSON: json.RawMessage(c.doc), PendingChanges: 3}, nil
}

func (c *testSync) SetScope(context.Context, string, connect.SyncScope) error { return nil }
func (c *testSync) ClearGroup(context.Context) error                          { return nil }
func (c *testSync) ResetGroup(context.Context, string, string) error          { return nil }
func (c *testSync) AckExport(context.Context, SyncExport) error               { return nil }
func (c *testSync) Preview(context.Context, string, connect.SyncScope, json.RawMessage) (Preview, error) {
	return Preview{ConnectSyncDiffSummary: contract.ConnectSyncDiffSummary{Services: 1}}, nil
}

func (c *testSync) Apply(_ context.Context, s connect.SyncScope, data json.RawMessage, tag, groupID, digest string) error {
	if tag != "connect" {
		return errors.New("unexpected sync source")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.doc = string(data)
	c.applied++
	c.scope = s
	return nil
}

func (c *testSync) set(data string) { c.mu.Lock(); defer c.mu.Unlock(); c.doc = data }
func (c *testSync) check(t *testing.T, doc string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.doc != doc || c.applied == 0 {
		t.Fatal("missing synced document")
	}
}

type testUpdates struct {
	mu     sync.Mutex
	starts int
	last   connect.UpdateStatusResponse
}

func (*testUpdates) Channel() connect.Channel              { return connect.Stable }
func (*testUpdates) CurrentVersion() string                { return "1.0.0" }
func (*testUpdates) Capability() connect.InstallCapability { return connect.Unattended }
func (*testUpdates) Plan(context.Context, connect.UpdatePlanRequest) (connect.UpdatePlanResponse, error) {
	return connect.UpdatePlanResponse{TargetVersion: "2.0.0", Capability: connect.Unattended}, nil
}

func (u *testUpdates) RequestRemoteUpdate(_ context.Context, req connect.UpdateStartRequest) (connect.UpdateStartResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.starts++
	u.last = connect.UpdateStatusResponse{OperationID: req.OperationID, Status: connect.OperationWaiting}
	return connect.UpdateStartResponse(u.last), nil
}

func (u *testUpdates) Status(id string) (connect.UpdateStatusResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last.OperationID != id {
		return connect.UpdateStatusResponse{}, connect.NotAllowed
	}
	return u.last, nil
}

func (u *testUpdates) Cancel(id string) (connect.UpdateCancelResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last.OperationID != id {
		return connect.UpdateCancelResponse{}, connect.NotAllowed
	}
	u.last.Status = connect.OperationCanceled
	return connect.UpdateCancelResponse(u.last), nil
}

type device struct {
	*Bridge
	core    *testSync
	updater *testUpdates
	id      string
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newDevice(t *testing.T, cfg Config, name string) *device {
	t.Helper()
	host, err := store.Open(t.Context(), t.TempDir(), name, &testVault{})
	must(t, err)
	t.Cleanup(func() {
		if err := host.Close(); err != nil {
			t.Error(err)
		}
	})
	core := &testSync{host: host, doc: `{"doc":"` + name + `"}`}
	updater := &testUpdates{}
	cfg.Store = host
	cfg.Sync = core
	cfg.Updater = updater
	s, err := New(cfg)
	must(t, err)
	t.Cleanup(s.Close)
	snap, err := s.Bridge().GetSnapshot(t.Context())
	must(t, err)
	if snap.Enabled || s.net != nil {
		t.Fatal("started before enable")
	}
	return &device{s.Bridge(), core, updater, snap.LocalDeviceID}
}

func (d *device) enable(t *testing.T, mode string) {
	t.Helper()
	v, err := d.Enable(t.Context(), mode)
	must(t, err)
	if !v.Enabled {
		t.Fatal("not enabled")
	}
}

func (d *device) snapshot(t *testing.T) ConnectSnapshot {
	t.Helper()
	// Inspect the current state without requesting a manual peer refresh.
	v, err := d.s.snapshot(t.Context())
	must(t, err)
	return v
}

func (d *device) link(t *testing.T, other *device) {
	t.Helper()
	addr := other.s.net.listeners[0].Address()
	must(t, d.s.host.UpdatePeerRoutes(t.Context(), other.id, []netip.AddrPort{addr}, time.Time{}))
}

func optionalLAN(t *testing.T) netip.Addr {
	t.Helper()
	list, err := transport.SystemInterfaces()
	must(t, err)
	for _, item := range list {
		for _, p := range item.Prefixes {
			if r, _ := transport.Classify(p.Addr()); r == transport.LAN && p.Addr().Is4() {
				return p.Addr()
			}
		}
	}
	return netip.Addr{}
}

func testLAN(t *testing.T) netip.Addr {
	t.Helper()
	ip := optionalLAN(t)
	if !ip.IsValid() {
		t.Skip("private LAN interface unavailable")
	}
	return ip
}

func pair(t *testing.T, a, b *device, role connect.Role) {
	t.Helper()
	pairWithChoice(t, a, b, role, nil)
}

func pairWithChoice(t *testing.T, a, b *device, role connect.Role, confirm *bool) {
	t.Helper()
	var confirmations sync.WaitGroup
	defer confirmations.Wait()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	invite, err := a.StartPairInvite(ctx, string(role), group.DefaultScope(role))
	must(t, err)
	a.s.mu.RLock()
	attempt := a.s.pair
	a.s.mu.RUnlock()
	join, err := b.JoinWithPairURI(ctx, invite.URI)
	must(t, err)
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-attempt.done:
		t.Fatal("invite ended early")
	case <-attempt.ready:
	}
	view := a.snapshot(t).PendingPair
	if view == nil || len(join.Code) != 6 || join.Code != view.Code || join.Role != role {
		t.Fatal("confirmation mismatch")
	}
	if confirm != nil {
		_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: confirm})
		must(t, err)
	}
	results := make(chan error, 2)
	for _, d := range []*device{a, b} {
		confirmations.Go(func() {
			_, err := d.ConfirmPair(ctx, true)
			results <- err
		})
	}
	for range 2 {
		select {
		case err := <-results:
			must(t, err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if b.snapshot(t).LocalRole != role {
		t.Fatal("grant missing")
	}
}

func (v *testVault) Delete(string) error { clear(v.data); v.data = nil; return nil }

func TestManagedIdentityLifecycle(t *testing.T) {
	ctx := t.Context()
	vault := new(testVault)
	s, err := New(Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault})
	must(t, err)
	defer s.Close()
	b := s.Bridge()
	snap, err := b.GetSnapshot(ctx)
	must(t, err)
	if snap.Enabled || snap.LocalDeviceID != "" || vault.data != nil {
		t.Fatal("initialization before consent")
	}
	snap, err = b.Enable(ctx, "direct_only")
	must(t, err)
	id := snap.LocalDeviceID
	if id == "" || vault.data == nil {
		t.Fatal("no identity")
	}
	must(t, s.host.CreateGroup(ctx))
	_, err = b.Disable(ctx, false)
	must(t, err)
	snap, err = b.Enable(ctx, "direct_only")
	must(t, err)
	if snap.LocalDeviceID != id || snap.GroupID == "" {
		t.Fatal("pairing lost")
	}
	snap, err = b.Disable(ctx, true)
	must(t, err)
	if snap.GroupID != "" || snap.Enabled || vault.data != nil {
		t.Fatal("forget failed")
	}
	snap, err = b.Enable(ctx, "direct_only")
	must(t, err)
	if snap.LocalDeviceID == id || snap.GroupID != "" {
		t.Fatal("old identity recovered")
	}
}

func TestResumeRequiresPersistedConsent(t *testing.T) {
	ctx := t.Context()
	vault := new(testVault)
	cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: vault}
	start := func() *Service {
		t.Helper()
		s, err := New(cfg)
		must(t, err)
		t.Cleanup(s.Close)
		must(t, s.Resume(ctx))
		return s
	}
	s := start()
	if s.host != nil || s.net != nil || vault.data != nil {
		t.Fatal("fresh resume initialized installation")
	}
	first, err := s.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	_, err = s.Bridge().UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
	must(t, err)
	s.Close()

	original := vault.data
	for _, locked := range []bool{true, false} {
		if locked {
			cfg.Vault = &lockedVault{}
		} else {
			cfg.Vault = vault
			vault.data = []byte("invalid")
		}
		paused, err := New(cfg)
		must(t, err)
		t.Cleanup(paused.Close)
		if paused.Resume(ctx) == nil {
			t.Fatal("invalid vault resumed")
		}
		snap, err := paused.Bridge().GetSnapshot(ctx)
		must(t, err)
		if !snap.Paused || snap.Enabled || snap.KeystoreLocked != locked || snap.ReviewRequired == locked {
			t.Fatal("missing startup pause reason")
		}
		paused.Close()
	}
	vault.data = original
	s = start()
	resumed, err := s.Bridge().GetSnapshot(ctx)
	must(t, err)
	if !resumed.Enabled || resumed.LocalDeviceID != first.LocalDeviceID || resumed.Transports.Relay || resumed.AutoSyncOnSave {
		t.Fatal("wrong resumed state")
	}
	_, err = s.Bridge().Disable(ctx, false)
	must(t, err)
	s.Close()
	paused := start()
	v, err := paused.Bridge().GetSnapshot(ctx)
	must(t, err)
	if v.Enabled || v.LocalDeviceID != first.LocalDeviceID {
		t.Fatal("disable did not persist")
	}
}

type lockedVault struct{ testVault }

func (lockedVault) Get(string) ([]byte, error) { return nil, context.Canceled }

func TestJoinFirstImportConsent(t *testing.T) {
	cfg := Config{AllowedLAN: []netip.Addr{testLAN(t)}, Clock: isolatedClock()}
	for _, tc := range []struct {
		name   string
		choice *bool
		review bool
	}{{"restricted default", nil, true}, {"explicit automatic", new(false), false}} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := newDevice(t, cfg, "publisher"), newDevice(t, cfg, "joiner")
			a.enable(t, "direct_only")
			b.enable(t, "direct_only")
			pairWithChoice(t, a, b, connect.Restricted, tc.choice)
			snap := b.snapshot(t)
			saved, err := b.s.host.LocalSettings(t.Context())
			must(t, err)
			if saved == nil || saved.LocalConfirmBeforeSync != tc.review || snap.LocalConfirmBeforeSync != tc.review {
				t.Fatal("join preference not saved")
			}
			if tc.review {
				if len(snap.PendingSyncProposals) != 1 || snap.SyncRevision != 0 || b.core.applied != 0 {
					t.Fatal("first import bypassed review")
				}
				_, err = b.ResolveSyncProposal(t.Context(), snap.PendingSyncProposals[0].ProposalID, true)
				must(t, err)
			}
			b.core.check(t, `{"doc":"publisher"}`)
		})
	}
}
