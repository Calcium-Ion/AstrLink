package sync

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func peerRequest(t *testing.T, group string, scope contract.SyncScope, doc Document) contract.ConnectSyncApplyRequest {
	t.Helper()
	data, err := doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return contract.ConnectSyncApplyRequest{GroupID: group, Scope: scope, DocumentJSON: data, RemoteRevision: doc.Revision, SourceTag: "peer", ExpectedDigest: contentDigest(data)}
}

func TestConnectScopeExpansionKeepsPeerCredentials(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	full := contract.DefaultSyncConfig().Scope
	narrow := contract.SyncScope{Services: true}
	id, pool := serviceID("a"), serviceID("b")
	newTestService(t, a.store, id, "shared")
	createMultiKeySyncService(t, a.store, pool)
	token := createAccessToken(t, a.store, "private")
	connectApply(t, b, connectRequest(connectExport(t, a, full), narrow))
	connectApply(t, a, connectRequest(connectExport(t, b, narrow), full))
	// No credential was ever shared with B. Its first full publication
	// contains selected, empty credential maps, with no deletion notices.
	firstFull := connectExport(t, b, full)
	doc, err := Decode(firstFull.DocumentJSON)
	if err != nil || doc.Entities[KindServiceCredential] == nil || len(doc.Entities[KindServiceCredential]) != 0 {
		t.Fatal("expected an empty credential group", err)
	}
	result := connectApply(t, a, connectRequest(firstFull, full))
	if result.Summary.Deletions != 0 || result.Summary.Credentials != 0 {
		t.Fatal("empty group deleted shared data", result.Summary)
	}
	if got := authenticateAccessToken(t, a.store, token.Value); got != token.Token.ID {
		t.Fatal("token lost")
	}
	connectApply(t, b, connectRequest(connectExport(t, a, full), full))
	for _, d := range []*device{a, b} {
		if key, err := d.store.Get(ctx, serviceRef(id)); err != nil || string(key) != "sk-shared" {
			t.Fatal("missing single key", err)
		}
		for _, key := range []string{"key_first", "key_second"} {
			if secret, err := d.store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(pool, key))); err != nil || len(secret) == 0 {
				t.Fatal("missing pooled key", err)
			}
		}
	}
}

func TestConnectGroupTombstonesIgnoreClockSkew(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true, Credentials: true}
	next := strings.Repeat("c", 32)
	oldID, newID, localID := string(serviceID("a")), string(serviceID("b")), serviceID("c")
	now := time.Now().UTC()
	d.clock = now
	old := NewDocument("old-peer", 7, now.Add(5*time.Minute))
	old.Put(KindService, oldID, Entity{Deleted: true, UpdatedAt: old.Generated})
	connectApply(t, d, peerRequest(t, testGroup, scope, old))
	newTestService(t, d.store, localID, "old-group")
	rec, err := d.store.GetService(ctx, localID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.store.DeleteService(ctx, localID, rec.ETag); err != nil {
		t.Fatal(err)
	}
	db := connectDB(t, d)
	if _, err := db.ExecContext(ctx, "UPDATE config_change_log SET changed_at=? WHERE entity_id=?", old.Generated.Format("2006-01-02T15:04:05.000000000Z"), localID); err != nil {
		t.Fatal(err)
	}
	if err := d.engine.ResetConnectSyncGroup(ctx, contract.ConnectSyncResetRequest{PreviousGroupID: testGroup, GroupID: next}); err != nil {
		t.Fatal(err)
	}
	first, err := d.engine.ExportForConnect(ctx, next, scope)
	if err != nil {
		t.Fatal(err)
	}
	if doc, err := Decode(first.DocumentJSON); err != nil || len(doc.Entities[KindService]) != 0 {
		t.Fatal("first export leaked a previous group's deletions", err)
	}
	incoming := NewDocument("new-peer", 8, now.Add(-5*time.Minute))
	incoming.Put(KindService, newID, Entity{Deleted: true, UpdatedAt: incoming.Generated})
	for _, kind := range CredentialKinds() {
		incoming.Entities[kind] = map[string]Entity{}
	}
	incoming.Put(KindServiceCredential, newID, Entity{Deleted: true, UpdatedAt: incoming.Generated})
	incoming.Put(KindServiceKeyCredential, newID+"/key_first", Entity{Deleted: true, UpdatedAt: incoming.Generated})
	if _, err := d.engine.ApplyConnectDocument(ctx, peerRequest(t, next, scope, incoming)); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(Dependencies{Store: d.store})
	if err != nil {
		t.Fatal(err)
	}
	export, err := restarted.ExportForConnect(ctx, next, scope)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Decode(export.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{oldID, string(localID)} {
		if _, ok := doc.Get(KindService, id); ok {
			t.Error("old group deletion escaped reset", id)
		}
	}
	for kind, id := range map[string]string{KindService: newID, KindServiceCredential: newID, KindServiceKeyCredential: newID + "/key_first"} {
		if e, ok := doc.Get(kind, id); !ok || !e.Deleted || !e.UpdatedAt.Equal(incoming.Generated) {
			t.Error("lost same-group deletion predating reset", kind)
		}
	}
}

func TestConnectSubscriptionAccountSwitchDisconnects(t *testing.T) {
	for _, creds := range []bool{false, true} {
		t.Run(map[bool]string{false: "services", true: "credentials"}[creds], func(t *testing.T) {
			ctx := t.Context()
			d := newRemote(t).install(0)
			scope := contract.SyncScope{Services: true, Credentials: creds}
			id := serviceID("s")
			now := time.Now().UTC()
			expires := now.Add(time.Hour)
			ref := "local://subscription/" + string(id)
			provider := contract.SubscriptionProviderOpenAICodex
			account := contract.SubscriptionAccount{ID: id, Provider: provider, DisplayName: "connected", Capabilities: provider.Capabilities(),
				Status: contract.SubscriptionStatusConnected, CredentialRef: ref, ProviderAccountID: "account-a", PlanType: "pro", CreatedAt: now, UpdatedAt: now,
				TokenExpiresAt: &expires, LastRefreshAt: &now, LastError: &contract.SubscriptionError{Code: "limited", Message: "limited"},
				Risk: &contract.SubscriptionRisk{State: contract.SubscriptionRiskSuspended, Code: contract.RiskCodeForbidden, ObservedAt: now}}
			if err := d.store.PutSubscriptionAccount(ctx, account); err != nil {
				t.Fatal(err)
			}
			if err := d.store.Put(ctx, secretstore.Ref(ref), []byte("original-login")); err != nil {
				t.Fatal(err)
			}
			doc, err := Decode(connectExport(t, d, scope).DocumentJSON)
			if err != nil {
				t.Fatal(err)
			}
			e, _ := doc.Get(KindService, string(id))
			var service contract.Service
			if err := json.Unmarshal(e.Document, &service); err != nil {
				t.Fatal(err)
			}
			service.Subscription.ProviderAccountID = "account-b"
			e.Document, err = json.Marshal(service)
			if err != nil {
				t.Fatal(err)
			}
			doc.Put(KindService, string(id), e)
			doc.Revision++
			connectApply(t, d, peerRequest(t, testGroup, scope, doc))
			// A subsequent credential-enabled rebind cannot revive account A.
			if err := d.store.SyncBindCredentialRefs(ctx); err != nil {
				t.Fatal(err)
			}
			rec, err := d.store.GetService(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			sub := rec.Service.Subscription
			if sub.ProviderAccountID != "account-b" || sub.Status != contract.SubscriptionStatusDisconnected || sub.CredentialRef != "" || sub.PlanType != "" || sub.TokenExpiresAt != nil || sub.LastRefreshAt != nil || sub.LastError != nil || sub.Risk != nil {
				t.Fatal("new account inherited the previous login")
			}
			if value, err := d.store.Get(ctx, secretstore.Ref(ref)); err != nil || string(value) != "original-login" {
				t.Fatal("sync changed a device-local credential", err)
			}
		})
	}
}

func TestConnectConvergenceClearsUnpushed(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true}
	id := serviceID("a")
	newTestService(t, d.store, id, "initial")
	doc, err := Decode(connectExport(t, d, scope).DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := d.store.GetService(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	rec.Service.Name = "local"
	if _, err := d.store.UpdateService(ctx, rec.Service, storage.CredentialMutation{}, rec.ETag); err != nil {
		t.Fatal(err)
	}
	change := func(name string, at time.Time, revision int64) {
		e, _ := doc.Get(KindService, string(id))
		var service contract.Service
		if err := json.Unmarshal(e.Document, &service); err != nil {
			t.Fatal(err)
		}
		service.Name = name
		e.Document, err = json.Marshal(service)
		if err != nil {
			t.Fatal(err)
		}
		e.UpdatedAt = at
		doc.Revision = revision
		doc.Put(KindService, string(id), e)
		connectApply(t, d, peerRequest(t, testGroup, scope, doc))
	}
	change("peer-old", time.Unix(1, 0).UTC(), 40)
	if status, err := d.engine.ConnectSyncStatus(ctx, testGroup); err != nil || status.PendingChanges != 1 || status.LocalRevision <= 40 {
		t.Fatal(status, err)
	}
	change("peer-new", time.Now().Add(time.Hour).UTC(), 41)
	if rec, err := d.store.GetService(ctx, id); err != nil || rec.Service.Name != "peer-new" {
		t.Fatal("newer peer did not win", err)
	}
	status, err := d.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || status.PendingChanges != 0 || status.LocalRevision != status.LastAppliedRevision || status.LastAppliedRevision != 41 {
		t.Fatal("converged pull is still dirty", status, err)
	}
}

func TestConnectNarrowPullKeepsEnabledTokenChanges(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true, Tokens: true}
	narrow := contract.SyncScope{Services: true}
	cfg := contract.SyncConfig{Enabled: true, Scope: scope, Remote: contract.SyncRemote{Kind: contract.SyncRemoteConnect}}
	if err := d.engine.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	connectExport(t, d, scope)
	token := createAccessToken(t, d.store, "pending")
	pull := func(rev int64) {
		doc := NewDocument("peer", rev, d.clock)
		doc.Entities[KindService] = map[string]Entity{}
		result, err := d.engine.ApplyConnectDocument(ctx, peerRequest(t, testGroup, narrow, doc))
		if err != nil {
			t.Fatal(err)
		}
		status, err := d.engine.ConnectSyncStatus(ctx, testGroup)
		if err != nil || status.PendingChanges < 1 || status.LastAppliedRevision != rev || result.LocalRevision <= rev || status.LocalRevision != result.LocalRevision {
			t.Errorf("narrow pull consumed pending token at %d, result %d, status %+v, err %v", rev, result.LocalRevision, status, err)
		}
		effective, err := d.engine.ConnectSyncStatusForScope(ctx, testGroup, &narrow)
		if err != nil || effective.PendingChanges != 0 || effective.LocalRevision != result.LocalRevision {
			t.Error("excluded token triggered a scoped export", err)
		}
	}
	pull(50)
	// A wider pull retains the local token as unpublished divergence.
	doc := NewDocument("peer", 60, d.clock)
	doc.Entities[KindAccessToken] = map[string]Entity{}
	connectApply(t, d, peerRequest(t, testGroup, scope, doc))
	pull(70)
	if got := authenticateAccessToken(t, d.store, token.Value); got != token.Token.ID {
		t.Fatal("lost token")
	}
}

func TestConnectPendingFirstExportAfterReset(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true}
	connectExport(t, d, scope)
	group := strings.Repeat("d", 32)
	if err := d.engine.ResetConnectSyncGroup(ctx, contract.ConnectSyncResetRequest{PreviousGroupID: testGroup, GroupID: group}); err != nil {
		t.Fatal(err)
	}
	newTestService(t, d.store, serviceID("a"), "pending")
	prepared, err := d.engine.ExportForConnect(ctx, group, scope)
	if err != nil {
		t.Fatal(err)
	}
	status, err := d.engine.ConnectSyncStatus(ctx, group)
	if err != nil || status.PendingChanges == 0 || status.PendingChanges != prepared.PendingChanges || status.LocalRevision != prepared.Revision {
		t.Fatal(status, err)
	}
}

func TestConnectPendingImportedServiceAfterReset(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	d := p.second
	scope := contract.SyncScope{Services: true}
	id := serviceID("a")
	newTestService(t, p.first.store, id, "imported")
	if err := d.store.ClearChangesThrough(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	connectApply(t, d, connectRequest(connectExport(t, p.first, scope), scope))
	group := strings.Repeat("e", 32)
	if err := d.engine.ResetConnectSyncGroup(ctx, contract.ConnectSyncResetRequest{PreviousGroupID: testGroup, GroupID: group}); err != nil {
		t.Fatal(err)
	}
	if n, err := d.store.PendingChanges(ctx); err != nil || n != 0 {
		t.Fatal("expected empty change log after import", n, err)
	}
	export, err := d.engine.ExportForConnect(ctx, group, scope)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Decode(export.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	if service, ok := doc.Get(KindService, string(id)); !ok || service.Deleted {
		t.Fatal("first publication omitted imported service")
	}
	status, err := d.engine.ConnectSyncStatus(ctx, group)
	if err != nil || status.PendingChanges != 1 || export.PendingChanges != status.PendingChanges {
		t.Fatal("unacknowledged first publication", status.PendingChanges, export.PendingChanges, err)
	}
	if err := d.engine.AckExportForConnect(ctx, ackRequest(export)); err != nil {
		t.Fatal(err)
	}
	status, err = d.engine.ConnectSyncStatus(ctx, group)
	if err != nil || status.PendingChanges != 0 || status.LocalRevision != export.Revision {
		t.Fatal("acknowledged publication still pending", status, err)
	}
}
