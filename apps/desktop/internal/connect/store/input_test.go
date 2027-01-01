package store

import (
	"bytes"
	"errors"
	"testing"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

func TestInputConsentCheckpoint(t *testing.T) {
	ctx := t.Context()
	a := newStore(t)
	opt := LocalSettings{LocalAllowRemoteInputApproval: true, Discovery: true}
	if err := a.SaveSettings(ctx, opt, nil, nil); err != connect.NotAllowed {
		t.Fatal("ungrouped consent", err)
	}
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveSettings(ctx, opt, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := a.LocalSettings(ctx); err != nil || !got.LocalAllowRemoteInputApproval {
		t.Fatal(err)
	}
	opt.LocalAllowRemoteInputApproval = false
	raw, err := connect.CanonicalJSON(opt)
	if err != nil || bytes.Contains(raw, []byte("input")) {
		t.Fatal("default setting changed old encoding")
	}
	if _, err := a.db.Exec("UPDATE local_settings SET settings=?", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := a.LocalSettings(ctx); !errors.Is(err, ErrReviewRequired) {
		t.Fatal("undetected tamper", err)
	}
}

func TestInputSessionRolesAndDemotion(t *testing.T) {
	ctx := t.Context()
	a, b := newStore(t), newStore(t)
	if err := a.CreateGroup(ctx); err != nil {
		t.Fatal(err)
	}
	addPeer(t, a, b)
	check := func(receiver, sender *Store, request, answer bool) {
		t.Helper()
		st := snapshot(t, sender)
		defer st.GroupKeys.Clear()
		auth := &crypto.Session{Peer: st.Device.Public(), KeyGen: st.Manifest.KeyGen}
		for method, allowed := range map[connect.Method]bool{connect.InputRequest: request, connect.InputAnswer: answer, connect.InputCancel: request} {
			err := receiver.AuthorizeSession(ctx, auth, method)
			if allowed && err != nil || !allowed && err != connect.NotAllowed {
				t.Fatal(method, allowed, err)
			}
			auth.MigrationOnly = true
			if receiver.AuthorizeSession(ctx, auth, method) != connect.NotAllowed {
				t.Fatal("migration allowed", method)
			}
			auth.MigrationOnly = false
		}
	}
	check(a, b, true, false)
	check(b, a, false, true)
	opt := LocalSettings{LocalAllowRemoteInputApproval: true, Discovery: true}
	if err := b.SaveSettings(ctx, opt, nil, nil); err != connect.NotAllowed {
		t.Fatal("follower consent", err)
	}
	id := snapshot(t, b).Device.Identity.DeviceID()
	for _, role := range []connect.Role{connect.Primary, connect.Restricted, connect.Primary, connect.Follower} {
		beacon, err := a.SetRole(ctx, id, role, group.DefaultScope(role))
		if err != nil {
			t.Fatal(err)
		}
		if err := b.ApplyRekey(ctx, beacon); err != nil {
			t.Fatal(err)
		}
		check(a, b, role != connect.Restricted, role == connect.Primary)
		check(b, a, role == connect.Primary, role != connect.Restricted)
		if role == connect.Primary {
			if err := b.SaveSettings(ctx, opt, nil, nil); err != nil {
				t.Fatal(err)
			}
		} else if v, err := b.LocalSettings(ctx); err != nil || v.LocalAllowRemoteInputApproval || !v.Discovery {
			t.Fatal("invalid demotion policy", err)
		}
	}
}
