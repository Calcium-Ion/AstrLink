package store

import (
	"bytes"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

type testVault struct {
	data             []byte
	locked, readOnly bool
}

func (v *testVault) Get(string) ([]byte, error) {
	if v.locked {
		return nil, errors.New("sensitive backend detail")
	}
	if v.data == nil {
		return nil, keystore.ErrNotFound
	}
	return bytes.Clone(v.data), nil
}
func (v *testVault) Set(_ string, data []byte) error {
	if v.locked || v.readOnly {
		return errors.New("sensitive backend detail")
	}
	v.data = bytes.Clone(data)
	return nil
}

func (v *testVault) Delete(string) error {
	if v.locked || v.readOnly {
		return ErrKeystoreLocked
	}
	if v.data == nil {
		return keystore.ErrNotFound
	}
	clear(v.data)
	v.data = nil
	return nil
}

func TestSystemVaultNamespaces(t *testing.T) {
	for _, tc := range []struct {
		isolated        bool
		current, legacy string
	}{
		{false, "com.astrlink.desktop.connect", "astrlink-connect"},
		{true, "com.astrlink.desktop.connect.dev", "astrlink-connect-dev"},
	} {
		vault := SystemVault(tc.isolated)
		if vault.current != keystore.SystemVault(tc.current) || vault.legacy != keystore.SystemVault(tc.legacy) {
			t.Fatal("incorrect vault namespace")
		}
	}
}

func TestLegacyKeychainMigration(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	current, legacy := new(testVault), new(testVault)
	vault := &migratingVault{current, legacy}
	if _, err := vault.Get("missing"); !errors.Is(err, keystore.ErrNotFound) {
		t.Fatal("missing key")
	}
	old, err := Open(ctx, dir, "local", legacy)
	if err != nil {
		t.Fatal(err)
	}
	id := snapshot(t, old).Device.Identity.DeviceID()
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	current.readOnly = true
	if _, err := Open(ctx, dir, "local", vault); err != ErrKeystoreLocked || legacy.data == nil {
		t.Fatal("lost legacy entry on denied copy")
	}
	current.readOnly = false
	upgraded, err := Open(ctx, dir, "local", vault)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	if current.data == nil || legacy.data != nil || snapshot(t, upgraded).Device.Identity.DeviceID() != id {
		t.Fatal("migration did not preserve the installation")
	}
	legacy.locked = true
	if snapshot(t, upgraded).Device.Identity.DeviceID() != id {
		t.Fatal("fallback repeated after migration")
	}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), t.TempDir(), "local", &testVault{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func snapshot(t *testing.T, s *Store) State {
	t.Helper()
	state, err := s.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestLockedAndAtomicFailure(t *testing.T) {
	ctx := t.Context()
	v := &testVault{locked: true}
	dir := t.TempDir()
	if _, err := Open(ctx, dir, "local", v); err != ErrKeystoreLocked {
		t.Fatal("read lock", err)
	}
	v.locked, v.readOnly = false, true
	if _, err := Open(ctx, dir, "local", v); err != ErrKeystoreLocked {
		t.Fatal("write lock", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("denied initial vault access left a database or fallback file", err)
	}
	v.readOnly = false
	s, err := Open(ctx, dir, "local", v)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v.readOnly = true
	if err := s.CreateGroup(ctx); err != ErrKeystoreLocked {
		t.Fatal(err)
	}
	if snapshot(t, s).Manifest.Generation != 0 {
		t.Fatal("partial manifest")
	}
	if events, err := s.Events(ctx); err != nil || len(events) != 0 {
		t.Fatal("partial event", err)
	}
	v.locked = true
	if _, err := s.Snapshot(ctx); err != ErrKeystoreLocked {
		t.Fatal("used cached keys", err)
	}
	v.locked = false
	v.data = nil
	if _, err := s.Snapshot(ctx); err != ErrReviewRequired {
		t.Fatal("regenerated missing keys", err)
	}
}

func TestInstallationRollback(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	v := &testVault{}
	open := func() *Store {
		s, err := Open(ctx, dir, "host", v)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	original := snapshot(t, s)
	record, err := s.readVault()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "connect.db")
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{record.Current.Identity[:], record.Current.Encap[:], record.Current.GroupKey[:], v.data} {
		if bytes.Contains(old, secret) {
			t.Fatal("plaintext in database")
		}
	}
	s = open()
	again := snapshot(t, s)
	if original.Device.Identity.DeviceID() != again.Device.Identity.DeviceID() || !bytes.Equal(original.Device.Encap.Public(), again.Device.Encap.Public()) || original.GroupKey != again.GroupKey {
		t.Fatal("keys did not survive reopen")
	}
	if err := s.SetLocalScopeOverride(ctx, &connect.SyncScope{Policies: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, dir, "host", v); err != ErrReviewRequired {
		t.Fatal("restored database was trusted", err)
	}
}

func TestPauseAllRelations(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	id := snapshot(t, s).Device.Identity.DeviceID()
	if _, err := s.db.Exec("UPDATE local_state SET installation_epoch=zeroblob(32)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Snapshot(ctx); err != ErrReviewRequired {
		t.Fatal(err)
	}
	if _, err := s.Peer(ctx, id); err != ErrReviewRequired {
		t.Fatal(err)
	}
	if _, _, _, err := s.BeginOperation(ctx, NewOperationID(), []byte("start")); err != ErrReviewRequired {
		t.Fatal(err)
	}
	if _, err := s.Remove(ctx, id); err != ErrReviewRequired {
		t.Fatal(err)
	}
}

func TestPendingOperationsExcludeExpiredClaims(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	id := NewOperationID()
	_, claim, created, err := s.BeginOperation(ctx, id, []byte("request"))
	if err != nil || !created {
		t.Fatal("missing claim", err)
	}
	now = now.Add(7*24*time.Hour - time.Nanosecond)
	if pending, err := s.PendingOperations(ctx); err != nil || pending[id] != claim {
		t.Fatal("missing live claim", err)
	}
	for _, advance := range []time.Duration{time.Nanosecond, time.Hour} {
		now = now.Add(advance)
		if pending, err := s.PendingOperations(ctx); err != nil || len(pending) != 0 {
			t.Fatal("expired claim would block startup", err)
		}
	}
}

func TestOperationClaimsAndRetention(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	id := NewOperationID()
	if parsed, err := ParseOperationID(id.String()); err != nil || parsed != id {
		t.Fatal(err)
	}
	if _, err := ParseOperationID("bad"); err == nil {
		t.Fatal("bad ID")
	}
	type result struct {
		claim   ClaimID
		created bool
		err     error
	}
	done := make(chan result, 10)
	request := []byte("canonical request")
	for range cap(done) {
		startTestWorker(t, func() {
			_, claim, created, err := s.BeginOperation(ctx, id, request)
			done <- result{claim, created, err}
		})
	}
	var claim ClaimID
	created := 0
	for range cap(done) {
		r := <-done
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.created {
			claim = r.claim
			created++
		}
	}
	if created != 1 {
		t.Fatal("claim count", created)
	}
	if _, _, _, err := s.BeginOperation(ctx, id, []byte("changed")); err != ErrContentMismatch {
		t.Fatal(err)
	}
	if err := s.FinishOperation(ctx, id, claim, Succeeded); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishOperation(ctx, id, claim, Failed); err != connect.NotAllowed {
		t.Fatal(err)
	}
	now = now.Add(7*24*time.Hour - time.Nanosecond)
	if status, _, created, err := s.BeginOperation(ctx, id, request); err != nil || created || status != Succeeded {
		t.Fatal(status, created, err)
	}
	now = now.Add(time.Nanosecond)
	if status, _, created, err := s.BeginOperation(ctx, id, request); err != nil || !created || status != Pending {
		t.Fatal(status, created, err)
	}
	if err := s.FinishOperation(ctx, id, claim, Succeeded); err != connect.NotAllowed {
		t.Fatal("stale completion", err)
	}
}

func TestClearEvents(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	kinds := []EventKind{SessionOpened, SyncApplied, SyncPending, SyncFailed, UpdateStarted, UpdateSucceeded, UpdateFailed}
	for _, kind := range kinds {
		if err := s.Record(ctx, kind); err != nil {
			t.Fatal(kind, err)
		}
	}
	if err := s.Record(ctx, "sync.unknown"); err != connect.InvalidFrame {
		t.Fatal("invalid event accepted", err)
	}
	events, err := s.Events(ctx)
	if err != nil || len(events) != len(kinds) {
		t.Fatal("missing activity", err)
	}
	for i, kind := range kinds {
		if events[len(events)-1-i].Kind != kind {
			t.Fatal("wrong kind", kind)
		}
	}
	for range 2 {
		if err := s.ClearEvents(ctx); err != nil {
			t.Fatal(err)
		}
		if events, err := s.Events(ctx); err != nil || len(events) != 0 {
			t.Fatal("activity remains", err)
		}
	}
}

func TestEventsAreBoundedAndRedacted(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	if err := s.Record(ctx, "private request value"); err != connect.InvalidFrame {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1000)
 INSERT INTO events(kind,created_at) SELECT 'session.opened',? FROM n`, now.UnixNano()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if err := s.Record(ctx, SessionRejected); err != nil {
		t.Fatal(err)
	}
	events, err := s.Events(ctx)
	if err != nil || len(events) != 1000 || events[0].Kind != SessionRejected {
		t.Fatal("row bound", len(events), err)
	}
	now = now.Add(30*24*time.Hour - time.Hour)
	events, err = s.Events(ctx)
	if err != nil || len(events) != 1 || events[0].Kind != SessionRejected {
		t.Fatal("age bound", len(events), err)
	}
}

func addPeer(t *testing.T, s, peer *Store) {
	t.Helper()
	a, b := snapshot(t, s), snapshot(t, peer)
	next, err := a.Manifest.Add(a.Device.Identity, group.Member{PublicDevice: b.Device.Public(), Role: connect.Follower, Scope: group.DefaultScope(connect.Follower)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CommitManifest(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	if err := peer.Join(t.Context(), next, crypto.GroupKeys{GroupKey: a.GroupKey}, a.Device.Identity.DeviceID()); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitManifest(t.Context(), next); err != connect.StaleGeneration {
		t.Fatal(err)
	}
}

func TestGroupTransactionAndSyncRollback(t *testing.T) {
	ctx := t.Context()
	s, removed, offline := newStore(t), newStore(t), newStore(t)
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, s, removed)
	addPeer(t, s, offline)
	state := snapshot(t, s)
	removedID := snapshot(t, removed).Device.Identity.DeviceID()
	survivor := snapshot(t, offline).Device.Identity.DeviceID()
	p, err := s.Peer(ctx, survivor)
	if err != nil || !p.AllowRemoteUpdate {
		t.Fatal(err)
	}
	p.AllowRemoteUpdate = false
	p.Routes = []netip.AddrPort{netip.MustParseAddrPort("192.168.0.1:1122")}
	p.LastHandshake = time.Now()
	p.ScopeOverride = &connect.SyncScope{Policies: true}
	if err := s.UpdatePeerRoutes(ctx, survivor, p.Routes, p.LastHandshake); err != nil {
		t.Fatal(err)
	}
	box, err := crypto.DeriveReadBoxSecrets(state.GroupKey, state.Manifest.GroupID, 1)
	if err != nil {
		t.Fatal(err)
	}
	h := crypto.SyncHeader{SuiteVersion: 1, MailboxID: box.MailboxID, KeyGen: 1, SyncRevision: 10}
	sealed, err := crypto.SealSyncPackage(box.SyncPayloadKey, &h, []byte("data"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := crypto.SignSyncPackage(state.Device.Identity, h, sealed)
	if err != nil {
		t.Fatal(err)
	}
	future := h
	future.SyncRevision++
	if _, err := s.AcceptSync(ctx, future, sealed, sig); err != connect.VerifyFailed {
		t.Fatal(err)
	}
	if data, err := s.AcceptSync(ctx, h, sealed, sig); err != nil || string(data) != "data" {
		t.Fatal(err)
	}
	if err := s.CommitSyncApplied(ctx, 1, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptSync(ctx, h, sealed, sig); err != connect.StaleRevision {
		t.Fatal("replay", err)
	}
	older := h
	older.SyncRevision--
	oldSig, err := crypto.SignSyncPackage(state.Device.Identity, older, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptSync(ctx, older, sealed, oldSig); err != connect.StaleRevision {
		t.Fatal(err)
	}
	beacon, err := s.Remove(ctx, removedID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcceptSync(ctx, h, sealed, sig); err != connect.StaleGeneration {
		t.Fatal(err)
	}
	if _, err := s.Peer(ctx, removedID); err != connect.NotAllowed {
		t.Fatal("route retained", err)
	}
	got, err := s.Peer(ctx, survivor)
	if err != nil || !got.AllowRemoteUpdate || len(got.Routes) != 1 || got.Routes[0] != p.Routes[0] || !p.LastHandshake.Equal(got.LastHandshake) || got.ScopeOverride != nil {
		t.Fatal("local settings lost", err)
	}
	if err := offline.ApplyRekey(ctx, beacon); err != nil {
		t.Fatal(err)
	}
	after := snapshot(t, offline)
	if after.GroupKey == state.GroupKey || after.GroupKey != snapshot(t, s).GroupKey || after.Manifest.KeyGen != 2 {
		t.Fatal("keys did not rotate")
	}
	if err := offline.ApplyRekey(ctx, beacon); err != connect.StaleGeneration {
		t.Fatal("beacon replay", err)
	}
}

func TestAuthorizeUsesLiveMembershipAndLocalPolicy(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	current := snapshot(t, a)
	primary := current.Device.Public()
	follower := snapshot(t, b).Device.Public()
	if err := a.Authorize(ctx, follower, connect.SyncPull); err != nil {
		t.Fatal(err)
	}
	for _, method := range []connect.Method{connect.SyncPush, connect.GroupRekey, connect.UpdateStart, "other"} {
		if err := a.Authorize(ctx, follower, method); err != connect.NotAllowed {
			t.Fatal(method, err)
		}
	}
	if err := b.Authorize(ctx, primary, connect.UpdateStart); err != nil {
		t.Fatal(err)
	}
	p, err := b.Peer(ctx, follower.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	p.AllowRemoteUpdate = false
	p.ScopeOverride = &connect.SyncScope{Policies: true}
	if err := b.SetLocalRemoteUpdateConsent(ctx, &p.AllowRemoteUpdate); err != nil {
		t.Fatal(err)
	}
	if err := b.Authorize(ctx, primary, connect.UpdateStart); err != connect.NotAllowed {
		t.Fatal("ignored update switch", err)
	}
	if err := b.Authorize(ctx, primary, connect.SyncPush); err != nil {
		t.Fatal(err)
	}
	promoted, err := current.Manifest.SetRole(current.Device.Identity, follower.DeviceID, connect.Primary, group.DefaultScope(connect.Primary))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CommitManifest(ctx, promoted); err != connect.StaleGeneration {
		t.Fatal(err)
	}
	if _, err := a.SetRole(ctx, follower.DeviceID, connect.Primary, group.DefaultScope(connect.Primary)); err != nil {
		t.Fatal(err)
	}
	if err := a.Authorize(ctx, follower, connect.SyncPush); err != nil {
		t.Fatal("ignored role change", err)
	}
	if _, err := a.Remove(ctx, follower.DeviceID); err != nil {
		t.Fatal(err)
	}
	if err := a.Authorize(ctx, follower, connect.SyncPull); err != connect.Revoked {
		t.Fatal("ignored revocation", err)
	}
	if _, err := b.db.Exec("UPDATE peers SET allow_remote_update=1 WHERE device_id=?", follower.DeviceID); err != nil {
		t.Fatal(err)
	}
	if err := b.Authorize(ctx, primary, connect.UpdatePlan); err != ErrReviewRequired {
		t.Fatal("untrusted policy", err)
	}
}

func startTestWorker(t *testing.T, run func()) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() { defer close(done); run() }()
}
