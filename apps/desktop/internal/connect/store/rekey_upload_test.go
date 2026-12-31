package store

import (
	"testing"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

func TestCrossKeyForkAdoptionIsAtomic(t *testing.T) {
	ctx := t.Context()
	dir, vault := t.TempDir(), new(testVault)
	issuer, err := Open(ctx, dir, "issuer", vault)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if issuer != nil {
			issuer.Close()
		}
	})
	editor := newStore(t)
	if err := issuer.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	initial, peer := snapshot(t, issuer), snapshot(t, editor)
	defer initial.GroupKeys.Clear()
	defer peer.GroupKeys.Clear()
	parent, err := initial.Manifest.Add(initial.Device.Identity, group.Member{PublicDevice: peer.Device.Public(), Role: connect.Primary})
	if err != nil {
		t.Fatal(err)
	}
	if err := issuer.CommitManifest(ctx, parent); err != nil {
		t.Fatal(err)
	}
	if err := editor.Join(ctx, parent, initial.GroupKeys, initial.Device.Identity.DeviceID(), initial.Manifest); err != nil {
		t.Fatal(err)
	}
	edit, err := editor.SetRole(ctx, initial.Device.Identity.DeviceID(), connect.Primary, connect.SyncScope{Policies: true})
	if err != nil {
		t.Fatal(err)
	}
	rotation, err := issuer.Rekey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := issuer.MarkRekeyUploaded(ctx, rotation.Manifest.KeyGen); err != nil {
		t.Fatal(err)
	}
	_, err = issuer.Reconcile(ctx, edit.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	local := snapshot(t, issuer)
	defer local.GroupKeys.Clear()
	published, keys, err := parent.Reconcile(edit.Manifest, rotation.Manifest, peer.Device.Identity, rotation.Manifest)
	defer keys.Clear()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := issuer.PendingRekeys(ctx)
	defer clear(rows)
	if err != nil || len(rows) != 1 {
		t.Fatal("expected one queued merge", err)
	}
	// Refuse the vault preparation after SQL has staged every replacement.
	vault.readOnly = true
	if err := issuer.AdoptPublishedRekey(ctx, rows[0].Beacon, published); err != ErrKeystoreLocked {
		t.Fatal("vault write failure", err)
	}
	vault.readOnly = false
	check := func(host *Store, want State, count int) {
		t.Helper()
		pending, err := host.PendingRekeys(ctx)
		defer clear(pending)
		if err != nil || len(pending) != count {
			t.Fatal("wrong outbox after transaction", err)
		}
		state := snapshot(t, host)
		defer state.GroupKeys.Clear()
		defer want.GroupKeys.Clear()
		if state.GroupKeys != want.GroupKeys || state.Manifest.Digest() != want.Manifest.Digest() {
			t.Fatal("inconsistent vault or manifest")
		}
		chain, err := host.ActiveHistory(ctx, want.Manifest.KeyGen)
		if err != nil || len(chain) != 1 || chain[0].Digest() != want.Manifest.Digest() {
			t.Fatal("inconsistent history", err)
		}
		session := groupPipe(t, host, editor, true)
		_, b, err := host.MigrationCatchUp(ctx, session, edit.Manifest.Generation)
		if err != nil || b == nil || b.Manifest.Digest() != want.Manifest.Digest() {
			t.Fatal("inconsistent migration response", err)
		}
	}
	check(issuer, local, 1)
	if err := issuer.AdoptPublishedRekey(ctx, rows[0].Beacon, published); err != nil {
		t.Fatal(err)
	}
	if err := issuer.Close(); err != nil {
		t.Fatal(err)
	}
	issuer, err = Open(ctx, dir, "issuer", vault)
	if err != nil {
		t.Fatal(err)
	}
	check(issuer, State{Manifest: published.Manifest, GroupKeys: keys}, 0)
}
