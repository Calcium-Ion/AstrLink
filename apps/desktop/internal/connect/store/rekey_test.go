package store

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

func TestOfflineCatchUpAndDurableOutbox(t *testing.T) {
	ctx := t.Context()
	v := &testVault{}
	dir := t.TempDir()
	a, err := Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	offline := newStore(t)
	addPeer(t, a, offline)
	checkpoint := snapshot(t, offline)
	addPeer(t, a, newStore(t))
	removed := newStore(t)
	addPeer(t, a, removed)
	old := snapshot(t, a)
	b, err := a.Remove(ctx, snapshot(t, removed).Device.Identity.DeviceID())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a, err = Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	history, err := a.ManifestHistory(ctx, checkpoint.Manifest.Generation)
	if err != nil || len(history) != 3 || checkpoint.Manifest.VerifyChain(history) != nil {
		t.Fatal("history gap", err)
	}
	rows, err := a.PendingRekeys(ctx)
	if err != nil || len(rows) != 1 || rows[0].Beacon.PeerSignature == nil {
		t.Fatal("lost migration", err)
	}
	direct, err := rows[0].Beacon.ForPeer()
	if err != nil || !reflect.DeepEqual(direct, b) {
		t.Fatal("peer delivery", err)
	}
	box, err := crypto.DeriveReadBoxSecrets(old.GroupKey, old.Manifest.GroupID, 1)
	if err != nil {
		t.Fatal(err)
	}
	token, err := crypto.DeriveWriteToken(old.GroupWriteSecret, old.Manifest.GroupID, 1)
	if err != nil || token != rows[0].WriteToken || rows[0].MailboxID != box.MailboxID {
		t.Fatal("lost upload credentials", err)
	}
	var sealed []byte
	if err := a.db.QueryRow("SELECT credential FROM pending_rekeys").Scan(&sealed); err != nil || bytes.Contains(sealed, token[:]) {
		t.Fatal("plaintext token", err)
	}
	if err := offline.ApplyRekey(ctx, rows[0].Beacon); err != nil {
		t.Fatal(err)
	}
	if snapshot(t, offline).GroupKey != snapshot(t, a).GroupKey {
		t.Fatal("failed migration")
	}
	if err := a.MarkRekeyUploaded(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if rows, err := a.PendingRekeys(ctx); err != nil || len(rows) != 0 {
		t.Fatal(err)
	}
}

func TestRekeyOnEveryAuthorityChange(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	id := snapshot(t, b).Device.Identity.DeviceID()
	for _, role := range []connect.Role{connect.Primary, connect.Primary, connect.Follower} {
		old := snapshot(t, a)
		var beacon group.RekeyBeacon
		var err error
		if old.Manifest.KeyGen == 2 {
			beacon, err = a.Rekey(ctx)
		} else {
			beacon, err = a.SetRole(ctx, id, role, group.DefaultScope(role))
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := b.ApplyRekey(ctx, beacon); err != nil {
			t.Fatal(err)
		}
		now, other := snapshot(t, a), snapshot(t, b)
		if now.GroupKey == old.GroupKey || now.GroupWriteSecret == old.GroupWriteSecret || other.GroupKey != now.GroupKey || !other.Valid(role) {
			t.Fatal("rotation or recipient secrets")
		}
		slots, err := b.readVault()
		if err != nil || slots.Prepared != (vaultRecord{}) || slots.Current.GroupWriteSecret != other.GroupWriteSecret {
			t.Fatal("retained old secret", err)
		}
	}
	history, err := a.ManifestHistory(ctx, 0)
	if err != nil || len(history) != 2 || history[0].KeyGen != 3 || history[1].KeyGen != 4 {
		t.Fatal("history retention", err)
	}
}

func TestConcurrentPrimaryFork(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	pub := snapshot(t, b).Device.Public()
	promotion, err := a.SetRole(ctx, pub.DeviceID, connect.Primary, group.DefaultScope(connect.Primary))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRekey(ctx, promotion); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, newStore(t))
	addPeer(t, b, newStore(t))
	left, right := snapshot(t, a), snapshot(t, b)
	if err := a.CommitManifest(ctx, right.Manifest); err != group.ErrForkDetected {
		t.Fatal("undetected signed fork", err)
	}
	beacon, err := a.Reconcile(ctx, right.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyReconciliation(ctx, left.Manifest, beacon); err != nil {
		t.Fatal(err)
	}
	merged, peer := snapshot(t, a), snapshot(t, b)
	if len(merged.Manifest.Members) != 4 || !reflect.DeepEqual(merged.Manifest, peer.Manifest) || merged.GroupKeys != peer.GroupKeys || merged.GroupKey == left.GroupKey {
		t.Fatal("branches did not converge")
	}
	next, err := peer.Manifest.SetRole(peer.Device.Identity, pub.DeviceID, connect.Primary, connect.SyncScope{Policies: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CommitAuthorizedManifest(ctx, pub, 1, next); err != connect.StaleGeneration {
		t.Fatal(err)
	}
	if err := a.CommitAuthorizedManifest(ctx, pub, peer.Manifest.Generation, next); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileCannotSkipMailboxGeneration(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	promotion, err := a.SetRole(ctx, snapshot(t, b).Device.Identity.DeviceID(), connect.Primary, group.DefaultScope(connect.Primary))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRekey(ctx, promotion); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, newStore(t))
	left := snapshot(t, a)
	right, err := b.Rekey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Reconcile(ctx, right.Manifest); err != connect.StaleGeneration {
		t.Fatal("issued from stale mailbox", err)
	}
	rows, err := a.PendingRekeys(ctx)
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(snapshot(t, a).Manifest, left.Manifest) {
		t.Fatal("stale transaction committed", err)
	}
	merged, err := b.Reconcile(ctx, left.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.ApplyRekey(ctx, merged); err != nil {
		t.Fatal(err)
	}
	if snapshot(t, a).GroupKeys != snapshot(t, b).GroupKeys {
		t.Fatal("newer issuer did not converge")
	}
}

func TestLargeGroupPaginatedCatchUp(t *testing.T) {
	ctx := t.Context()
	a, offline := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, offline)
	anchor := snapshot(t, offline)
	var remove string
	for range 9 {
		peer := newStore(t)
		addPeer(t, a, peer)
		remove = snapshot(t, peer).Device.Identity.DeviceID()
	}
	before := snapshot(t, a)
	m := before.Manifest
	if err := a.transact(ctx, nil, true, func(tx *transaction) error {
		for i := range 26 {
			var err error
			m, err = m.SetRole(before.Device.Identity, before.Device.Identity.DeviceID(), connect.Primary, connect.SyncScope{Services: i%2 == 0})
			if err != nil {
				return err
			}
			if err := tx.install(m, before.GroupKeys, MembershipChanged); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	beacon, err := a.Remove(ctx, remove)
	if err != nil || !beacon.FitsPeerFrame() || len(beacon.Chain) != 0 {
		t.Fatal("peer beacon", err)
	}
	if err := offline.ApplyRekey(ctx, beacon); err != connect.StaleGeneration {
		t.Fatal("skipped missing history", err)
	}
	rows, err := a.PendingRekeys(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal("missing outbox", err)
	}
	raw, err := connect.CanonicalJSON(rows[0].Beacon)
	if err != nil || len(raw) <= connect.MaxSyncFrame || len(raw) > connect.MaxBoxBytes {
		t.Fatal("mailbox size", len(raw), err)
	}
	keys, err := anchor.Manifest.OpenRekey(rows[0].Beacon, anchor.Device)
	if err != nil || keys.GroupKey != snapshot(t, a).GroupKey {
		t.Fatal("mailbox migration", err)
	}
	from := anchor.Manifest.Generation
	for n := 1; ; n++ {
		page, err := a.ManifestPage(ctx, from)
		if err != nil || page.NextGeneration <= from || !pageFits(page) {
			t.Fatal("page", n, err)
		}
		body, err := connect.CanonicalJSON(page)
		if err != nil {
			t.Fatal(err)
		}
		var wire bytes.Buffer
		if err := connect.WriteMessage(&wire, connect.Message{Version: connect.ProtocolVersion, Method: connect.GroupManifestSync, Body: body}); err != nil || wire.Len() > connect.MaxSyncFrame {
			t.Fatal("page frame", err)
		}
		message, err := connect.ReadMessage(&wire)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := message.DecodeResponse()
		if err != nil {
			t.Fatal("page response", err)
		}
		page = *decoded.(*connect.GroupManifestSyncResponse)
		if n == 1 {
			page.Chain[len(page.Chain)-1].Signature.Ed25519Sig[0] ^= 1
			if err := offline.ApplyManifestPage(ctx, page); err == nil || snapshot(t, offline).Manifest.Generation != from {
				t.Fatal("unauthenticated partial page")
			}
			page.Chain[len(page.Chain)-1].Signature.Ed25519Sig[0] ^= 1
		}
		if err := offline.ApplyManifestPage(ctx, page); err != nil {
			t.Fatal(err)
		}
		from = page.NextGeneration
		if !page.HasMore {
			if n < 2 || from != m.Generation {
				t.Fatal("missing pages")
			}
			break
		}
	}
	if err := offline.ApplyRekey(ctx, beacon); err != nil {
		t.Fatal(err)
	}
	next, err := a.Rekey(ctx)
	if err != nil || !next.FitsPeerFrame() {
		t.Fatal("proactive rekey", err)
	}
	if err := offline.ApplyRekey(ctx, next); err != nil {
		t.Fatal(err)
	}
	if snapshot(t, offline).GroupKey != snapshot(t, a).GroupKey {
		t.Fatal("did not converge")
	}
}

func TestSelfDemotionErasesWriteAuthority(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	leader := snapshot(t, a).Device.Identity.DeviceID()
	promotion, err := a.SetRole(ctx, snapshot(t, b).Device.Identity.DeviceID(), connect.Primary, group.DefaultScope(connect.Primary))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRekey(ctx, promotion); err != nil {
		t.Fatal(err)
	}
	demotion, err := a.SetRole(ctx, leader, connect.Restricted, group.DefaultScope(connect.Restricted))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRekey(ctx, demotion); err != nil {
		t.Fatal(err)
	}
	if snapshot(t, a).GroupWriteSecret != (crypto.GroupWriteSecret{}) || !snapshot(t, b).Valid(connect.Primary) {
		t.Fatal("self-demotion retained authority")
	}
}

func TestRejectVaultRoleMismatch(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	before, joiner := snapshot(t, a), snapshot(t, b)
	next, err := before.Manifest.Add(before.Device.Identity, group.Member{PublicDevice: joiner.Device.Public(), Role: connect.Follower})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Join(ctx, next, before.GroupKeys, before.Device.Identity.DeviceID()); err != connect.VerifyFailed {
		t.Fatal("installed write secret on follower", err)
	}
	slots, err := a.readVault()
	if err != nil {
		t.Fatal(err)
	}
	clear(slots.Current.GroupWriteSecret[:])
	if err := a.writeVault(slots.Current, vaultRecord{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Snapshot(ctx); err != ErrReviewRequired {
		t.Fatal("loaded primary without write secret", err)
	}
}

func TestCompleteMailboxHistoryAcrossCapacityRotation(t *testing.T) {
	ctx := t.Context()
	a, offline := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, offline)
	for range 9 {
		addPeer(t, a, newStore(t))
	}
	if snapshot(t, offline).Manifest.Generation != 2 {
		t.Fatal("offline anchor")
	}
	state := snapshot(t, a)
	m := state.Manifest
	id := state.Device.Identity.DeviceID()
	rotations := 0
	for i := range 35 {
		scope := connect.SyncScope{Services: i%2 == 0}
		next, err := m.SetRole(state.Device.Identity, id, connect.Primary, scope)
		if err != nil {
			t.Fatal(err)
		}
		err = a.CommitManifest(ctx, next)
		if err == ErrRekeyRequired {
			joiner := snapshot(t, newStore(t)).Device.Public()
			grant, err := m.Add(state.Device.Identity, group.Member{PublicDevice: joiner, Role: connect.Follower})
			if err != nil {
				t.Fatal(err)
			}
			if err := a.CommitPairing(ctx, grant, joiner.DeviceID); err != ErrRekeyRequired {
				t.Fatal("oversized grant", err)
			}
			if !reflect.DeepEqual(snapshot(t, a).Manifest, m) {
				t.Fatal("capacity rejection committed an edit")
			}
			rotated, err := a.SetRole(ctx, id, connect.Primary, scope)
			if err != nil || rotated.Manifest.KeyGen != m.KeyGen+1 || rotated.Manifest.Generation != m.Generation+1 {
				t.Fatal("automatic rotation", err)
			}
			rotations++
			next = rotated.Manifest
		} else if err != nil {
			t.Fatal(err)
		}
		m = next
	}
	if rotations == 0 || len(m.Members) != 11 || m.Generation != 46 {
		t.Fatal("history budget was not exercised")
	}
	if _, err := a.Rekey(ctx); err != nil {
		t.Fatal(err)
	}
	boxes, err := a.PendingRekeys(ctx)
	if err != nil || len(boxes) != rotations+1 {
		t.Fatal("missing rotations", err)
	}
	for _, box := range boxes {
		data, err := connect.CanonicalJSON(box.Beacon)
		if err != nil || len(data) > connect.MaxBoxBytes {
			t.Fatal("mailbox too large", err)
		}
		if err := offline.ApplyRekey(ctx, box.Beacon); err != nil {
			t.Fatal("mailbox-only migration", box.KeyGen, err)
		}
	}
	got, want := snapshot(t, offline), snapshot(t, a)
	if got.GroupKey != want.GroupKey || !reflect.DeepEqual(got.Manifest, want.Manifest) {
		t.Fatal("offline device stranded")
	}
}

func TestSecondaryServesCompactMigrationFromLargeMailbox(t *testing.T) {
	ctx := t.Context()
	a, b, offline := newStore(t), newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	addPeer(t, a, offline)
	promote, err := a.SetRole(ctx, snapshot(t, b).Device.Identity.DeviceID(), connect.Primary, group.DefaultScope(connect.Primary))
	if err != nil {
		t.Fatal(err)
	}
	for _, peer := range []*Store{b, offline} {
		if err := peer.ApplyRekey(ctx, promote); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.MarkRekeyUploaded(ctx, promote.Manifest.KeyGen); err != nil {
		t.Fatal(err)
	}
	id := snapshot(t, a).Device.Identity.DeviceID()
	for i := range 24 {
		if _, err := a.SetRole(ctx, id, connect.Primary, connect.SyncScope{Services: i%2 == 0}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Rekey(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := a.PendingRekeys(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal("mailbox", err)
	}
	box := rows[0].Beacon
	data, err := connect.CanonicalJSON(box)
	if err != nil || len(data) <= connect.MaxSyncFrame || box.PeerSignature == nil {
		t.Fatal("expected large delivery", err)
	}
	box.PeerSignature.Ed25519Sig[0] ^= 1
	if err := b.ApplyRekey(ctx, box); err != connect.VerifyFailed {
		t.Fatal("tampered peer signature", err)
	}
	box.PeerSignature.Ed25519Sig[0] ^= 1
	if err := b.ApplyRekey(ctx, box); err != nil {
		t.Fatal(err)
	}
	session := groupPipe(t, b, offline, true)
	if !session.MigrationOnly {
		t.Fatal("old key granted normal session")
	}
	from := snapshot(t, offline).Manifest.Generation
	for {
		page, compact, err := b.MigrationCatchUp(ctx, session, from)
		if err != nil {
			t.Fatal(err)
		}
		if err := offline.ApplyManifestPage(ctx, page); err != nil {
			t.Fatal(err)
		}
		if page.HasMore {
			from = page.NextGeneration
			continue
		}
		if compact == nil || len(compact.Chain) != 0 || !compact.FitsPeerFrame() {
			t.Fatal("missing compact peer beacon")
		}
		if err := offline.ApplyRekey(ctx, *compact); err != nil {
			t.Fatal(err)
		}
		break
	}
	if snapshot(t, offline).GroupKey != snapshot(t, a).GroupKey || groupPipe(t, b, offline, true).MigrationOnly {
		t.Fatal("secondary migration failed")
	}
}

func TestApplyRekeyRejectsIncompleteFrame(t *testing.T) {
	ctx := t.Context()
	host := newStore(t)
	if err := host.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, host)
	defer before.GroupKeys.Clear()
	for _, body := range []string{`{"manifest":{}}`, `{"manifest":{"key_gen":1}}`, `{"manifest":{"key_gen":2}}`} {
		var b group.RekeyBeacon
		if err := connect.DecodeBoxStrict([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		if err := host.ApplyRekey(ctx, b); err != connect.InvalidFrame {
			t.Fatal("incomplete rekey classified as a generation change", err)
		}
	}
	after := snapshot(t, host)
	defer after.GroupKeys.Clear()
	if before.Manifest.Digest() != after.Manifest.Digest() || before.GroupKeys != after.GroupKeys {
		t.Fatal("incomplete rekey changed the checkpoint")
	}
}

func TestRenameCheckpoint(t *testing.T) {
	ctx := t.Context()
	open := func(dir string, v *testVault) *Store {
		t.Helper()
		s, err := Open(ctx, dir, "original", v)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ad, bd := t.TempDir(), t.TempDir()
	av, bv := new(testVault), new(testVault)
	a, b := open(ad, av), open(bd, bv)
	defer func() { a.Close(); b.Close() }()
	restart := func(s *Store, dir string, v *testVault, want string) *Store {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = open(dir, v)
		if got := snapshot(t, s).Device.Name; got != want {
			t.Fatalf("reopened as %q, want %q", got, want)
		}
		return s
	}
	aid, bid := snapshot(t, a).Device.Identity.DeviceID(), snapshot(t, b).Device.Identity.DeviceID()
	if _, err := a.Rename(ctx, bid, "Other"); err != connect.NotAllowed {
		t.Fatal(err)
	}
	if _, err := a.Rename(ctx, aid, ""); err != connect.InvalidFrame {
		t.Fatal(err)
	}
	if beacon, err := a.Rename(ctx, aid, "Solo"); err != nil || beacon.Manifest.Generation != 0 {
		t.Fatal(err)
	}
	a = restart(a, ad, av, "Solo")
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	if _, err := b.Rename(ctx, bid, "original"); err != connect.NotAllowed {
		t.Fatal("follower no-op rename", err)
	}
	if _, err := a.Rename(ctx, aid, "Home"); err != nil {
		t.Fatal(err)
	}
	a = restart(a, ad, av, "Home")
	if _, err := a.Rename(ctx, bid, "Work"); err != nil {
		t.Fatal(err)
	}
	if beacon, err := a.Rename(ctx, bid, "Work"); err != nil || beacon.Manifest.Generation != 0 {
		t.Fatal("no-op", err)
	}
	a = restart(a, ad, av, "Home")
	page, err := a.ManifestPage(ctx, snapshot(t, b).Manifest.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyManifestPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	b = restart(b, bd, bv, "Work")
	// Keep b offline while edits fill the history. The rename crossing
	// the limit must arrive with the new key, including after a restart.
	for range 8 {
		addPeer(t, a, newStore(t))
	}
	var name string
	for i := range MaxHistoryPerKey {
		name = []string{"Laptop", "Studio"}[i%2]
		beacon, err := a.Rename(ctx, bid, name)
		if err != nil {
			t.Fatal(err)
		}
		if beacon.Manifest.KeyGen > 1 {
			break
		}
	}
	a = restart(a, ad, av, "Home")
	rows, err := a.PendingRekeys(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatal("pending rekey", err)
	}
	if err := b.ApplyRekey(ctx, rows[0].Beacon); err != nil {
		t.Fatal(err)
	}
	b = restart(b, bd, bv, name)
	if snapshot(t, b).Manifest.Digest() != snapshot(t, a).Manifest.Digest() {
		t.Fatal("manifest mismatch")
	}
}
