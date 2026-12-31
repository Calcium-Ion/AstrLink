package store

import (
	"bytes"
	"database/sql"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

type flakyVault struct {
	testVault
	writes    int
	failAfter int
}

func (v *flakyVault) Set(name string, data []byte) error {
	v.writes++
	return v.testVault.Set(name, data)
}
func (v *flakyVault) Get(name string) ([]byte, error) {
	if v.failAfter != 0 && v.writes == v.failAfter {
		v.failAfter = 0
		return nil, errors.New("transient failure")
	}
	return v.testVault.Get(name)
}

func TestWindowsDSN(t *testing.T) {
	for _, path := range []string{`C:\My Dir\connect.db`, "C:/My Dir/connect.db"} {
		if !strings.HasPrefix(sqliteDSN(path), "file:///C:/My%20Dir/connect.db?") {
			t.Fatal(sqliteDSN(path))
		}
	}
}

func TestVaultPrepareRecovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	v := &flakyVault{}
	s, err := Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	id := snapshot(t, s).Device.Identity.DeviceID()
	v.failAfter = v.writes + 1
	if err := s.CreateGroup(ctx); err != ErrKeystoreLocked {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before := snapshot(t, s)
	if before.Manifest.Generation != 0 || before.Device.Identity.DeviceID() != id {
		t.Fatal("prepared write was committed")
	}
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	other := newStore(t)
	addPeer(t, s, other)
	otherID := snapshot(t, other).Device.Identity.DeviceID()
	op := NewOperationID()
	if _, _, _, err := s.BeginOperation(ctx, op, []byte("job")); err != nil {
		t.Fatal(err)
	}
	writes := v.writes
	if err := s.Record(ctx, SessionOpened); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdatePeerRoutes(ctx, otherID, []netip.AddrPort{netip.MustParseAddrPort("192.168.0.2:111")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.BeginOperation(ctx, op, []byte("job")); err != nil {
		t.Fatal(err)
	}
	if v.writes != writes {
		t.Fatal("unnecessary keychain write")
	}
	v.failAfter = v.writes + 2
	no := false
	if err := s.SetLocalRemoteUpdateConsent(ctx, &no); err != ErrKeystoreLocked {
		t.Fatal(err)
	}
	p, err := s.Peer(ctx, id)
	if err != nil || p.AllowRemoteUpdate {
		t.Fatal("committed side was not recovered", err)
	}
}

func TestOrphanAndInvalidSeeds(t *testing.T) {
	for _, sql := range []string{"INSERT INTO events(kind,created_at) VALUES ('session.opened',1)", "INSERT INTO operations VALUES (randomblob(16),randomblob(16),X'00','pending',0)"} {
		v := &testVault{}
		dir := t.TempDir()
		s, err := Open(t.Context(), dir, "test", v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("DELETE FROM local_state;" + sql); err != nil {
			t.Fatal(err)
		}
		s.Close()
		v.data = nil
		if _, err := Open(t.Context(), dir, "test", v); err != ErrReviewRequired {
			t.Fatal(err)
		}
	}
	for _, identity := range []bool{false, true} {
		s := newStore(t)
		slots, err := s.readVault()
		if err != nil {
			t.Fatal(err)
		}
		if identity {
			clear(slots.Current.Identity[:])
		} else {
			clear(slots.Current.Encap[:])
		}
		if err := s.writeVault(slots.Current, vaultRecord{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.readVault(); err != ErrReviewRequired {
			t.Fatal("zero seed accepted", err)
		}
	}
}

func TestFieldSpecificConsent(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	me := snapshot(t, b).Device.Identity.DeviceID()
	other := snapshot(t, a).Device.Identity.DeviceID()
	for _, bad := range []string{"127.0.0.1:10", "0.0.0.0:1", "[fe80::1%en0]:80", "[::1]:10", "[::ffff:127.0.0.1]:10"} {
		if err := b.UpdatePeerRoutes(ctx, other, []netip.AddrPort{netip.MustParseAddrPort(bad)}, time.Now()); err != connect.InvalidFrame {
			t.Fatal(err)
		}
	}
	if err := b.UpdatePeerRoutes(ctx, other, make([]netip.AddrPort, MaxPeerRoutes+1), time.Now()); err != connect.InvalidFrame {
		t.Fatal(err)
	}
	setRole := func(r connect.Role) {
		beacon, err := a.SetRole(ctx, me, r, group.DefaultScope(r))
		if err != nil {
			t.Fatal(err)
		}
		if err := b.CommitManifest(ctx, beacon.Manifest); err != nil {
			t.Fatal(err)
		}
	}
	setRole(connect.Restricted)
	if p, err := b.Peer(ctx, me); err != nil || p.AllowRemoteUpdate || p.RemoteUpdateConsent != nil {
		t.Fatal(err)
	}
	yes := true
	if err := b.SetLocalRemoteUpdateConsent(ctx, &yes); err != nil {
		t.Fatal(err)
	}
	if err := b.SetLocalScopeOverride(ctx, &connect.SyncScope{Policies: true}); err != nil {
		t.Fatal(err)
	}
	if err := b.UpdatePeerRoutes(ctx, other, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	setRole(connect.Follower)
	setRole(connect.Restricted)
	p, err := b.Peer(ctx, me)
	if err != nil || !p.AllowRemoteUpdate || p.ScopeOverride == nil || !p.ScopeOverride.Policies {
		t.Fatal("clobbered consent", err)
	}
	if err := b.SetLocalRemoteUpdateConsent(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if p, err := b.Peer(ctx, me); err != nil || p.AllowRemoteUpdate {
		t.Fatal(err)
	}
}

func TestStagedSignedSyncSurvivesRestart(t *testing.T) {
	t.Run("raw", func(t *testing.T) { testStagedRestart(t, []byte("data"), "") })
	t.Run("gzip", func(t *testing.T) {
		testStagedRestart(t, bytes.Repeat([]byte("sync document"), 1000), connect.SyncEncodingGzip)
	})
}

func testStagedRestart(t *testing.T, doc []byte, encoding string) {
	ctx := t.Context()
	dir := t.TempDir()
	v := &testVault{}
	a, err := Open(ctx, dir, "a", v)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	b := newStore(t)
	addPeer(t, a, b)
	cur, peer := snapshot(t, a), snapshot(t, b)
	box, err := crypto.DeriveReadBoxSecrets(peer.GroupKey, cur.Manifest.GroupID, 1)
	if err != nil {
		t.Fatal(err)
	}
	h := crypto.SyncHeader{SuiteVersion: 1, MailboxID: box.MailboxID, KeyGen: 1, SyncRevision: 9}
	defer box.Clear()
	sealed, err := crypto.SealSyncPackage(box.SyncPayloadKey, &h, doc)
	if err != nil || h.Encoding != encoding {
		t.Fatal("unexpected encoding", err)
	}
	sig, err := crypto.SignSyncPackage(peer.Device.Identity, h, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.StageSync(ctx, h, sealed, sig); err != connect.NotAllowed {
		t.Fatal("signed by follower", err)
	}
	sig, err = crypto.SignSyncPackage(cur.Device.Identity, h, sealed)
	if err != nil {
		t.Fatal(err)
	}
	sig.MLDSA65Sig[0] ^= 1
	if _, err := a.StageSync(ctx, h, sealed, sig); err != connect.VerifyFailed {
		t.Fatal(err)
	}
	sig.MLDSA65Sig[0] ^= 1
	if _, err := a.StageSync(ctx, h, sealed, sig); err != nil {
		t.Fatal(err)
	}
	a.Close()
	a, err = Open(ctx, dir, "a", v)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if header, data, err := a.ReadStagedSync(ctx); err != nil || header != h || !bytes.Equal(data, doc) {
		t.Fatal("staged replay", err)
	}
	if encoding != "" {
		update := func(header crypto.SyncHeader) {
			t.Helper()
			data, err := connect.CanonicalJSON(header)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.db.ExecContext(ctx, "UPDATE staged_sync SET header=? WHERE id=1", data); err != nil {
				t.Fatal(err)
			}
		}
		bad := h
		bad.Encoding = ""
		update(bad)
		if _, plain, err := a.ReadStagedSync(ctx); err != connect.VerifyFailed || plain != nil {
			t.Fatal("tampered encoding accepted after restart", err)
		}
		update(h)
		if _, plain, err := a.ReadStagedSync(ctx); err != nil || !bytes.Equal(plain, doc) {
			t.Fatal("valid gzip stage not recoverable", err)
		}
	}
	if err := a.CommitSyncApplied(ctx, 1, 8); err != connect.StaleRevision {
		t.Fatal(err)
	}
	if err := a.CommitSyncApplied(ctx, 1, 9); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ReadStagedSync(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("applied stage retained", err)
	}
	if _, err := a.StageSync(ctx, h, sealed, sig); err != connect.StaleRevision {
		t.Fatal("applied replay", err)
	}
}

func TestUpgradePendingJoinRecoversSignedGrant(t *testing.T) {
	ctx := t.Context()
	v := &testVault{}
	dir := t.TempDir()
	s, err := Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	peer := snapshot(t, newStore(t)).Device.Public()
	state := snapshot(t, s)
	grant, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: peer, Role: connect.Follower})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CommitPairing(ctx, grant, peer.DeviceID); err != nil {
		t.Fatal(err)
	}
	addPeer(t, s, newStore(t))
	head := snapshot(t, s).Manifest
	// Recreate the prior schema and the authenticated, advanced generation.
	if err := s.transact(ctx, nil, true, func(tx *transaction) error {
		if _, err := tx.Exec("ALTER TABLE pending_joins DROP COLUMN signed_grant"); err != nil {
			return err
		}
		_, err := tx.Exec("UPDATE pending_joins SET generation=?", head.Generation)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.PendingGrant(ctx, peer.DeviceID, head.Generation)
	if err != nil || got.Generation != grant.Generation || got.VerifyNext(head) != nil {
		t.Fatal("lost original grant", err)
	}
}

func TestRecoverOperationAfterVaultReadBackFailure(t *testing.T) {
	ctx := t.Context()
	v := &flakyVault{}
	dir := t.TempDir()
	s, err := Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	id := NewOperationID()
	v.failAfter = v.writes + 2
	if _, claim, created, err := s.BeginOperation(ctx, id, []byte("job")); err != ErrKeystoreLocked || created || claim != (ClaimID{}) {
		t.Fatal("expected post-commit read-back failure", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	status, claim, created, err := s.BeginOperation(ctx, id, []byte("job"))
	if err != nil || status != Pending || created || claim == (ClaimID{}) {
		t.Fatal("pending claim was lost", err)
	}
	if err := s.FinishOperation(ctx, id, claim, Succeeded); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizedUpdateClaimRespectsConsent(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	req := connect.UpdateStartRequest{OperationID: NewOperationID().String(), TargetVersion: "v1"}
	session := groupPipe(t, b, a, true)
	if _, _, _, err := a.AuthorizeAndBeginOperation(ctx, groupPipe(t, a, b, true), req); err != connect.NotAllowed {
		t.Fatal("follower issued update", err)
	}
	if _, claim, created, err := b.AuthorizeAndBeginOperation(ctx, session, req); err != nil || !created || claim == (ClaimID{}) {
		t.Fatal("initial claim", err)
	}
	no := false
	if err := b.SetLocalRemoteUpdateConsent(ctx, &no); err != nil {
		t.Fatal(err)
	}
	if _, claim, _, err := b.AuthorizeAndBeginOperation(ctx, session, req); err != connect.NotAllowed || claim != (ClaimID{}) {
		t.Fatal("cached claim after withdrawal", err)
	}
	req.OperationID = NewOperationID().String()
	if _, _, _, err := b.AuthorizeAndBeginOperation(ctx, session, req); err != connect.NotAllowed {
		t.Fatal("new claim after withdrawal", err)
	}
	if err := b.SetLocalRemoteUpdateConsent(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, created, err := b.AuthorizeAndBeginOperation(ctx, session, req); err != nil || !created {
		t.Fatal("denial persisted a claim", err)
	}
	req.TargetVersion = "v2"
	if _, _, _, err := b.AuthorizeAndBeginOperation(ctx, session, req); err != ErrContentMismatch {
		t.Fatal("changed request accepted", err)
	}
	beacon, err := a.Rekey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRekey(ctx, beacon); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := b.AuthorizeAndBeginOperation(ctx, session, req); err != connect.StaleGeneration {
		t.Fatal("stale session claimed update", err)
	}
}

func TestStagedSupersessionAndTamper(t *testing.T) {
	ctx := t.Context()
	s := newStore(t)
	if err := s.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	state := snapshot(t, s)
	box, err := crypto.DeriveReadBoxSecrets(state.GroupKey, state.Manifest.GroupID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer box.Clear()
	stage := func(revision uint64, contents string, corrupt bool) error {
		h := crypto.SyncHeader{SuiteVersion: 1, MailboxID: box.MailboxID, KeyGen: 1, SyncRevision: revision}
		sealed, err := crypto.SealSyncPackage(box.SyncPayloadKey, &h, []byte(contents))
		if err != nil {
			t.Fatal(err)
		}
		sig, err := crypto.SignSyncPackage(state.Device.Identity, h, sealed)
		if err != nil {
			t.Fatal(err)
		}
		if corrupt {
			sig.Ed25519Sig[0] ^= 1
		}
		_, err = s.StageSync(ctx, h, sealed, sig)
		return err
	}
	if err := stage(7, "initial", false); err != nil {
		t.Fatal(err)
	}
	if err := stage(8, "unverified", true); err != connect.VerifyFailed {
		t.Fatal(err)
	}
	if h, p, err := s.ReadStagedSync(ctx); err != nil || h.SyncRevision != 7 || string(p) != "initial" {
		t.Fatal("lost authenticated stage", err)
	}
	if err := stage(9, "new authenticated snapshot", false); err != nil {
		t.Fatal(err)
	}
	if err := stage(9, "conflicting", false); err != connect.StaleRevision {
		t.Fatal(err)
	}
	if err := stage(8, "older", false); err != connect.StaleRevision {
		t.Fatal(err)
	}
	if err := s.CommitSyncApplied(ctx, 1, 7); err != connect.StaleRevision {
		t.Fatal("late commit", err)
	}
	if h, p, err := s.ReadStagedSync(ctx); err != nil || h.SyncRevision != 9 || string(p) != "new authenticated snapshot" {
		t.Fatal("wrong recovered stage", err)
	}
	var sealed []byte
	if err := s.db.QueryRow("SELECT sealed FROM staged_sync").Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("new authenticated snapshot")) {
		t.Fatal("plaintext stage", err)
	}
	sealed[0] ^= 1
	if _, err := s.db.Exec("UPDATE staged_sync SET sealed=?", sealed); err != nil {
		t.Fatal(err)
	}
	if _, p, err := s.ReadStagedSync(ctx); err != connect.VerifyFailed || len(p) != 0 {
		t.Fatal("tampered stage", err)
	}
	if err := stage(10, "recovered", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rekey(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadStagedSync(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("obsolete stage", err)
	}
}
