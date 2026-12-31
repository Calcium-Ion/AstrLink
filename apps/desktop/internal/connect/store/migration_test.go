package store

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

func groupPipe(t *testing.T, server, client *Store, success bool) *crypto.Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	pin := snapshot(t, server).Device.Identity.DeviceID()
	state := snapshot(t, client)
	defer state.GroupKeys.Clear()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	type result struct {
		session *crypto.Session
		err     error
	}
	done := make(chan result, 1)
	startTestWorker(t, func() {
		session, err := server.AcceptGroup(ctx, left)
		done <- result{session, err}
	})
	peer, err := crypto.DialGroup(ctx, right, state.Device, pin, state.GroupKey, state.Manifest.Admit)
	select {
	case got := <-done:
		if !success {
			if got.err == nil || err == nil {
				t.Fatal("unexpected admission")
			}
			return nil
		}
		if err != nil || got.err != nil || peer.MigrationOnly != got.session.MigrationOnly {
			t.Fatal("group handshake", err, got.err)
		}
		clear(peer.Binding[:])
		clear(got.session.Binding[:])
		return got.session
	case <-ctx.Done():
		t.Fatal("handshake stalled")
	}
	return nil
}

func TestDirectOfflineMigration(t *testing.T) {
	ctx := t.Context()
	dir, v := t.TempDir(), &testVault{}
	a, err := Open(ctx, dir, "host", v)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	b, removed, late := newStore(t), newStore(t), newStore(t)
	addPeer(t, a, b)
	addPeer(t, a, removed)
	addPeer(t, a, late)
	old := snapshot(t, b)
	if _, err := a.Remove(ctx, snapshot(t, removed).Device.Identity.DeviceID()); err != nil {
		t.Fatal(err)
	}
	// This test uses no relay. Drop the unrelated upload job and restart.
	if err := a.MarkRekeyUploaded(ctx, 2); err != nil {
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
	var sealed []byte
	verifier := crypto.NewMigrationKnock(old.GroupKey, time.Time{})
	if err := a.db.QueryRow("SELECT credential FROM migration_window").Scan(&sealed); err != nil || bytes.Contains(sealed, verifier.Key[:]) || bytes.Contains(sealed, old.GroupKey[:]) {
		t.Fatal("unsealed credential", err)
	}
	groupPipe(t, a, removed, false)
	session := groupPipe(t, a, b, true)
	if !session.MigrationOnly {
		t.Fatal("old credential admitted normally")
	}
	for _, m := range []connect.Method{connect.SessionHello, connect.StatusGet, connect.SyncHead, connect.SyncPull, connect.SyncPush, connect.UpdatePlan, connect.UpdateStart, connect.UpdateStatus, connect.UpdateCancel, connect.GroupLeave} {
		if err := a.AuthorizeSession(ctx, session, m); err != connect.NotAllowed {
			t.Fatal("migration method", m, err)
		}
	}
	for _, m := range []connect.Method{connect.GroupManifestSync, connect.GroupRekey} {
		if err := a.AuthorizeSession(ctx, session, m); err != nil {
			t.Fatal(m, err)
		}
	}
	page, beacon, err := a.MigrationCatchUp(ctx, session, old.Manifest.Generation)
	if err != nil || beacon == nil || len(page.Chain) != 2 {
		t.Fatal("catch-up", err)
	}
	if err := b.ApplyManifestPage(ctx, page); err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRekey(ctx, *beacon); err != nil {
		t.Fatal(err)
	}
	active := groupPipe(t, a, b, true)
	if active.MigrationOnly || a.AuthorizeSession(ctx, active, connect.StatusGet) != nil {
		t.Fatal("current credential restricted")
	}
	now := time.Now().Add(MigrationLifetime)
	a.now = func() time.Time { return now }
	if err := a.AuthorizeSession(ctx, session, connect.GroupRekey); err != connect.Expired {
		t.Fatal("existing session expired", err)
	}
	groupPipe(t, a, late, false)
	if _, err := a.Rekey(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.AuthorizeSession(ctx, active, connect.StatusGet); err != connect.StaleGeneration {
		t.Fatal("stale established session", err)
	}
	groupPipe(t, a, late, false)
}

func TestCurrentMemberPullCannotPublish(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	session := groupPipe(t, a, b, true)
	addPeer(t, a, newStore(t))
	for _, role := range []connect.Role{connect.Follower, connect.Restricted} {
		if role == connect.Restricted {
			if _, err := a.SetRole(ctx, session.Peer.DeviceID, role, connect.SyncScope{Services: true}); err != nil {
				t.Fatal(err)
			}
		}
		from := snapshot(t, b).Manifest.Generation
		if err := a.AuthorizeSession(ctx, session, connect.GroupManifestSync); err != nil {
			t.Fatal(role, err)
		}
		page, err := a.PullManifest(ctx, session, connect.GroupManifestSyncRequest{FromGeneration: from})
		if err != nil || page.NextGeneration != from+1 || len(page.Chain) != 1 {
			t.Fatal("history pull", role, err)
		}
		if err := b.ApplyManifestPage(ctx, page); err != nil {
			t.Fatal(err)
		}
		head := snapshot(t, b).Manifest
		if err := a.CommitAuthorizedManifest(ctx, session.Peer, head.Generation, head); err != connect.NotAllowed {
			t.Fatal("non-primary push", role, err)
		}
	}
	if _, err := a.Remove(ctx, session.Peer.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PullManifest(ctx, session, connect.GroupManifestSyncRequest{FromGeneration: 2}); err == nil {
		t.Fatal("removed peer read history")
	}
}

func TestCrossKeyForkReplayExpiry(t *testing.T) {
	ctx := t.Context()
	issuer, editor := newStore(t), newStore(t)
	if err := issuer.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, issuer, editor)
	promotion, err := issuer.SetRole(ctx, snapshot(t, editor).Device.Identity.DeviceID(), connect.Primary, connect.SyncScope{Services: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := editor.ApplyRekey(ctx, promotion); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, issuer)
	defer before.GroupKeys.Clear()
	edit, err := editor.SetRole(ctx, before.Device.Identity.DeviceID(), connect.Primary, connect.SyncScope{Policies: true})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	now := start
	issuer.now = func() time.Time { return now }
	if _, err := issuer.Rekey(ctx); err != nil {
		t.Fatal(err)
	}
	now = start.Add(time.Hour)
	merged, err := issuer.Reconcile(ctx, edit.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	session := groupPipe(t, issuer, editor, true)
	if !session.MigrationOnly || session.MigrationDepth != 2 || issuer.AuthorizeSession(ctx, session, connect.StatusGet) != connect.NotAllowed {
		t.Fatal("replay session admitted to ordinary RPCs")
	}
	page, b, err := issuer.MigrationCatchUp(ctx, session, edit.Manifest.Generation)
	if err != nil || len(page.Chain) != 1 || b == nil || b.Manifest.Digest() != merged.Manifest.Digest() {
		t.Fatal("missing fork replay", err)
	}
	// An active connection and a fresh handshake must both honor the
	// original expiry, one hour before the newer migration window closes.
	now = start.Add(MigrationLifetime)
	if _, _, err := issuer.MigrationCatchUp(ctx, session, edit.Manifest.Generation); err != connect.Expired {
		t.Fatal("replay extended original deadline", err)
	}
	groupPipe(t, issuer, editor, false)
}
