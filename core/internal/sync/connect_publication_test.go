package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

func TestConnectFailedPublicationKeepsLocalProvider(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	scope := contract.SyncScope{Services: true, Credentials: true}
	id := serviceID("p")
	newTestService(t, a.store, id, "unpublished")
	// Prepare an upload which loses a conditional write. No ack follows.
	if _, err := a.engine.ExportForConnect(ctx, testGroup, scope); err != nil {
		t.Fatal(err)
	}
	incoming := connectExport(t, b, scope)
	doc, err := Decode(incoming.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	doc.Revision = 23
	incoming.Revision = doc.Revision
	incoming.DocumentJSON, err = doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	incoming.ContentDigest = contentDigest(incoming.DocumentJSON)
	result, err := a.engine.ApplyConnectDocument(ctx, connectRequest(incoming, scope))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.GetService(ctx, id); err != nil {
		t.Fatalf("unpublished provider lost after pull, summary %+v, %v", result.Summary, err)
	}
	if key, err := a.store.Get(ctx, serviceRef(id)); err != nil || string(key) != "sk-unpublished" {
		t.Fatal("unpublished credential lost", err)
	}
	if result.Summary.Deletions != 0 || len(result.Conflicts) != 0 {
		t.Fatal(result)
	}
	status, err := a.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || status.PendingChanges < 2 || status.LocalRevision <= status.LastAppliedRevision || status.LastAppliedRevision != 23 {
		t.Fatal(status, err)
	}
}

func TestConnectAckConsumesOnlyPublishedEdits(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true, Credentials: true}
	newTestService(t, d.store, serviceID("a"), "one")
	prepare := func() contract.ConnectSyncExport {
		export, err := d.engine.ExportForConnect(ctx, testGroup, scope)
		if err != nil {
			t.Fatal(err)
		}
		return export
	}
	first := prepare()
	if again := prepare(); again.ExportID != first.ExportID || again.ContentDigest != first.ContentDigest || again.PendingChanges != first.PendingChanges {
		t.Fatal("unstable pending export")
	}
	db := connectDB(t, d)
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sync_baseline WHERE key GLOB 'connect/*' AND key!='connect/status'").Scan(&count); err != nil || count != 0 {
		t.Fatal("premature ancestor", count, err)
	}
	if status, err := d.engine.ConnectSyncStatus(ctx, testGroup); err != nil || status.PendingChanges != first.PendingChanges || status.PendingChanges < 2 {
		t.Fatal(status, err)
	}
	for _, mutate := range []func(*contract.ConnectSyncAckRequest){
		func(a *contract.ConnectSyncAckRequest) { a.Revision++ },
		func(a *contract.ConnectSyncAckRequest) { a.ContentDigest = strings.Repeat("a", 64) },
		func(a *contract.ConnectSyncAckRequest) { a.Scope.Credentials = false },
		func(a *contract.ConnectSyncAckRequest) { a.ExportID = "other" },
		func(a *contract.ConnectSyncAckRequest) { a.DocumentJSON = json.RawMessage("{}") },
	} {
		bad := ackRequest(first)
		mutate(&bad)
		if err := d.engine.AckExportForConnect(ctx, bad); !errors.Is(err, ErrExportStale) {
			t.Fatal(err)
		}
	}
	newTestService(t, d.store, serviceID("b"), "two")
	compact := ackRequest(first)
	compact.DocumentJSON = nil
	if err := d.engine.AckExportForConnect(ctx, compact); !errors.Is(err, ErrExportStale) {
		t.Fatal("accepted different snapshot", err)
	}
	for range 2 {
		if err := d.engine.AckExportForConnect(ctx, ackRequest(first)); err != nil {
			t.Fatal(err)
		}
	}
	status, err := d.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || status.PendingChanges != 2 || status.LocalRevision <= first.Revision {
		t.Fatal(status, err)
	}
	second := prepare()
	newTestService(t, d.store, serviceID("c"), "three")
	third := prepare()
	if third.Revision <= second.Revision || third.ExportID == second.ExportID {
		t.Fatal("reused stale receipt")
	}
	if err := d.engine.AckExportForConnect(ctx, ackRequest(second)); !errors.Is(err, ErrExportStale) {
		t.Fatal(err)
	}
	ack := ackRequest(third)
	ack.DocumentJSON = nil
	if err := d.engine.AckExportForConnect(ctx, ack); err != nil {
		t.Fatal(err)
	}
	if status, err = d.engine.ConnectSyncStatus(ctx, testGroup); err != nil || status.PendingChanges != 0 || status.LocalRevision != third.Revision {
		t.Fatal(status, err)
	}
}

func TestConnectLocalWinnerStaysPendingUntilAck(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	scope := contract.SyncScope{Services: true, Credentials: true}
	id := serviceID("w")
	newTestService(t, a.store, id, "base")
	connectApply(t, b, connectRequest(connectExport(t, a, scope), scope))
	for _, d := range []*device{a, b} {
		rec, err := d.store.GetService(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		rec.Service.Name = "local"
		if d == a {
			rec.Service.Name = "peer"
		}
		if _, err := d.store.UpdateService(ctx, rec.Service, storage.CredentialMutation{}, rec.ETag); err != nil {
			t.Fatal(err)
		}
	}
	incoming := connectExport(t, a, scope)
	doc, err := Decode(incoming.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	entity, _ := doc.Get(KindService, string(id))
	entity.UpdatedAt = time.Unix(1, 0).UTC()
	doc.Put(KindService, string(id), entity)
	doc.Revision = 42
	incoming.Revision = 42
	incoming.DocumentJSON, err = doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	incoming.ContentDigest = contentDigest(incoming.DocumentJSON)
	result := connectApply(t, b, connectRequest(incoming, scope))
	if result.LocalRevision <= 42 || len(result.Conflicts) != 1 || result.Conflicts[0].Resolution != ResolutionLocalWon {
		t.Fatal(result)
	}
	if err := b.store.ClearChangesThrough(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	pending, err := b.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || pending.PendingChanges != 1 || pending.LocalRevision <= pending.LastAppliedRevision {
		t.Fatal(pending, err)
	}
	export, err := b.engine.ExportForConnect(ctx, testGroup, scope)
	if err != nil || export.PendingChanges != 1 || !bytes.Contains(export.DocumentJSON, []byte(`"name":"local"`)) {
		t.Fatal("missing local winner", err)
	}
	if status, err := b.engine.ConnectSyncStatus(ctx, testGroup); err != nil || status.PendingChanges != 1 {
		t.Fatal(status, err)
	}
	if err := b.engine.AckExportForConnect(ctx, ackRequest(export)); err != nil {
		t.Fatal(err)
	}
	if status, err := b.engine.ConnectSyncStatus(ctx, testGroup); err != nil || status.PendingChanges != 0 {
		t.Fatal(status, err)
	}
}

func TestConnectApprovalBoundToSnapshotAndCanonicalBytes(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	scope := contract.SyncScope{Services: true}
	newTestService(t, p.first.store, serviceID("a"), "A<&>")
	req := connectRequest(connectExport(t, p.first, scope), scope)
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, req.DocumentJSON, "", "  "); err != nil {
		t.Fatal(err)
	}
	req.DocumentJSON = bytes.ReplaceAll(pretty.Bytes(), []byte(`\u003c`), []byte("<"))
	d := p.second
	preview := func() string {
		value, err := d.engine.PreviewConnectDocument(ctx, testGroup, scope, req.DocumentJSON)
		if err != nil || len(value.ApprovalDigest) != 64 {
			t.Fatal(value.Summary, err)
		}
		return value.ApprovalDigest
	}
	req.ConfirmationMode = true
	if _, err := d.engine.ApplyConnectDocument(ctx, req); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Fatal("accepted unconfirmed request", err)
	}
	req.ExpectedApprovalDigest = preview()
	d.clock = d.clock.Add(time.Hour)
	if preview() != req.ExpectedApprovalDigest {
		t.Fatal("approval depends on read clock")
	}
	newTestService(t, d.store, serviceID("b"), "intervening")
	if _, err := d.engine.ApplyConnectDocument(ctx, req); !errors.Is(err, ErrApprovalStale) {
		t.Fatal(err)
	}
	if _, err := d.store.GetService(ctx, serviceID("a")); !errors.Is(err, storage.ErrNotFound) {
		t.Fatal("stale approval wrote", err)
	}
	req.ExpectedApprovalDigest = preview()
	if _, err := d.engine.ApplyConnectDocument(ctx, req); err != nil {
		t.Fatal(err)
	}
}

func TestConnectGroupTransitionAndRestrictedConfig(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	all := contract.DefaultSyncConfig().Scope
	services := contract.SyncScope{Services: true}
	id := serviceID("d")
	newTestService(t, b.store, id, "local")
	old := connectExport(t, b, all)
	cfg := contract.SyncConfig{Enabled: true, Scope: services, Remote: contract.SyncRemote{Kind: contract.SyncRemoteConnect}}
	if err := b.store.UpdateSyncConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if stored, err := b.engine.Config(ctx); err != nil || stored.Trigger.Mode != contract.SyncTriggerManual {
		t.Fatal("unnormalized config", err)
	}
	for _, scope := range []contract.SyncScope{{Services: true, Credentials: true}, {Tokens: true}, {Policies: true}, {Services: true, Pricing: true}} {
		if _, err := b.engine.ExportForConnect(ctx, testGroup, scope); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Fatal("export widened scope", err)
		}
		if _, err := b.engine.PreviewConnectDocument(ctx, testGroup, scope, old.DocumentJSON); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Fatal("preview widened scope", err)
		}
		if _, err := b.engine.ApplyConnectDocument(ctx, connectRequest(old, scope)); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Fatal("apply widened scope", err)
		}
	}
	if err := b.engine.AckExportForConnect(ctx, ackRequest(old)); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Fatal("ack widened scope", err)
	}
	other := strings.Repeat("e", 32)
	without := connectRequest(connectExport(t, a, services), services)
	without.GroupID = other
	if _, err := b.engine.ConnectSyncStatus(ctx, other); !errors.Is(err, ErrConnectGroup) {
		t.Fatal(err)
	}
	if _, err := b.engine.ExportForConnect(ctx, other, services); !errors.Is(err, ErrConnectGroup) {
		t.Fatal(err)
	}
	if _, err := b.engine.PreviewConnectDocument(ctx, other, services, without.DocumentJSON); !errors.Is(err, ErrConnectGroup) {
		t.Fatal(err)
	}
	if _, err := b.engine.ApplyConnectDocument(ctx, without); !errors.Is(err, ErrConnectGroup) {
		t.Fatal(err)
	}
	change := contract.ConnectSyncResetRequest{PreviousGroupID: strings.Repeat("b", 32), GroupID: other}
	if err := b.engine.ResetConnectSyncGroup(ctx, change); !errors.Is(err, ErrConnectGroup) {
		t.Fatal("stale group transition", err)
	}
	change.PreviousGroupID = testGroup
	if err := b.engine.ResetConnectSyncGroup(ctx, change); err != nil {
		t.Fatal(err)
	}
	if _, err := b.engine.ApplyConnectDocument(ctx, without); err != nil {
		t.Fatal(err)
	}
	if _, err := b.store.GetService(ctx, id); err != nil {
		t.Fatal("group switch deleted local provider", err)
	}
	if _, err := b.engine.ConnectSyncStatus(ctx, testGroup); !errors.Is(err, ErrConnectGroup) {
		t.Fatal(err)
	}
	for range 2 {
		if err := b.engine.ClearConnectSyncGroup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.store.GetService(ctx, id); err != nil {
		t.Fatal("pin recovery deleted a local provider", err)
	}
	if status, err := b.engine.ConnectSyncStatus(ctx, testGroup); err != nil || status.LastAppliedRevision != 0 {
		t.Fatal("pin recovery retained group history", err)
	}
}

func TestConnectPerKindFirstContactAndLegacyBaseline(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	narrow := contract.SyncScope{Services: true}
	wider := contract.SyncScope{Services: true, Policies: true}
	connectApply(t, b, connectRequest(connectExport(t, a, narrow), narrow))
	initial, err := b.store.GetPolicy(ctx, contract.DefaultPrivacyPolicyID)
	if err != nil {
		t.Fatal(err)
	}
	if err := setPolicyEnabled(ctx, a.store, !initial.Policy.Enabled); err != nil {
		t.Fatal(err)
	}
	incoming := connectExport(t, a, wider)
	doc, err := Decode(incoming.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	name := string(contract.DefaultPrivacyPolicyID)
	policy, _ := doc.Get(KindPolicy, name)
	policy.UpdatedAt = time.Unix(1, 0).UTC()
	doc.Put(KindPolicy, name, policy)
	incoming.DocumentJSON, err = doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	incoming.ContentDigest = contentDigest(incoming.DocumentJSON)
	result := connectApply(t, b, connectRequest(incoming, wider))
	if result.Summary.Policies != 1 || len(result.Conflicts) != 0 {
		t.Fatal(result)
	}
	if got, err := b.store.GetPolicy(ctx, contract.DefaultPrivacyPolicyID); err != nil || got.Policy.Enabled == initial.Policy.Enabled {
		t.Fatal("local seed overrode peer", err)
	}
	legacy := p.syncConfig()
	if err := b.engine.Configure(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if err := b.store.PutBaseline(ctx, []byte("legacy"), 9); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []contract.SyncConfig{{Enabled: true, Scope: wider, Remote: contract.SyncRemote{Kind: contract.SyncRemoteConnect}}, legacy} {
		if err := b.engine.Configure(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		if data, revision, err := b.store.Baseline(ctx); err != nil || revision != 9 || string(data) != "legacy" {
			t.Fatal("lost legacy baseline", err)
		}
	}
}

func TestConnectTombstoneRefreshSynthesisAndRetention(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true}
	fresh, missing, expired := serviceID("r"), serviceID("m"), serviceID("z")
	for _, id := range []contract.ServiceID{fresh, missing} {
		newTestService(t, d.store, id, "tracked")
	}
	connectExport(t, d, scope)
	drop := func(id contract.ServiceID) {
		rec, err := d.store.GetService(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.store.DeleteService(ctx, id, rec.ETag); err != nil {
			t.Fatal(err)
		}
	}
	drop(missing)
	if err := d.store.ClearChangesThrough(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	drop(fresh)
	old := d.clock.Add(-time.Hour)
	if err := d.store.PutTombstone(ctx, KindService, string(fresh), old); err != nil {
		t.Fatal(err)
	}
	if err := d.store.PutTombstone(ctx, KindService, string(expired), d.clock.Add(-91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.store.PutTombstone(ctx, KindServiceCredential, string(expired), d.clock.Add(-91*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	legacy, err := d.store.Tombstones(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	// Exercise Connect retention separately from the WebDAV/S3 rows.
	var part connectKindBaseline
	readPart := func(tx storage.ConnectSyncTx) error {
		data, err := tx.ConnectBaseline(ctx, KindService)
		if err != nil {
			return err
		}
		defer clear(data)
		part = connectKindBaseline{}
		return json.Unmarshal(data, &part)
	}
	if err := d.store.WithConnectSync(ctx, false, func(tx storage.ConnectSyncTx) error {
		if err := readPart(tx); err != nil {
			return err
		}
		part.Tombstones = map[string]time.Time{string(fresh): old, string(expired): d.clock.Add(-91 * 24 * time.Hour)}
		data, err := json.Marshal(part)
		if err != nil {
			return err
		}
		return tx.PutConnectBaseline(ctx, KindService, data, part.Revision)
	}); err != nil {
		t.Fatal(err)
	}
	export := connectExport(t, d, scope)
	doc, err := Decode(export.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []contract.ServiceID{fresh, missing} {
		if tomb, ok := doc.Get(KindService, string(id)); !ok || !tomb.Deleted || !tomb.UpdatedAt.After(old) {
			t.Fatal("missing or stale tombstone", id)
		}
	}
	if _, ok := doc.Get(KindService, string(expired)); ok {
		t.Fatal("exported expired deletion")
	}
	tombstones, err := d.store.Tombstones(ctx, time.Time{})
	if err != nil || !reflect.DeepEqual(tombstones, legacy) {
		t.Fatal("Connect changed legacy tombstones", err)
	}
	if err := d.store.WithConnectSync(ctx, true, readPart); err != nil {
		t.Fatal(err)
	}
	if part.GroupID != testGroup || len(part.Tombstones) != 2 || !part.Tombstones[string(fresh)].After(old) || part.Tombstones[string(missing)].IsZero() {
		t.Fatal("wrong Connect deletion history", part.Tombstones)
	}
}

func TestConnectPreservesLocalSubscriptionLifecycle(t *testing.T) {
	for _, credentials := range []bool{false, true} {
		t.Run(map[bool]string{false: "services", true: "with-credentials"}[credentials], func(t *testing.T) {
			ctx := t.Context()
			d := newRemote(t).install(0)
			now := time.Now().UTC()
			expires := now.Add(time.Hour)
			scope := contract.SyncScope{Services: true, Credentials: credentials}
			id, official := serviceID("s"), serviceID("o")
			ref := "local://subscription/" + string(id)
			for _, accountID := range []contract.ServiceID{id, official} {
				provider := contract.SubscriptionProviderClaudeCode
				account := contract.SubscriptionAccount{ID: accountID, Provider: provider, DisplayName: "connected", Capabilities: provider.Capabilities(),
					Status: contract.SubscriptionStatusConnected, CredentialRef: ref, ProviderAccountID: "account", PlanType: "pro", CreatedAt: now, UpdatedAt: now,
					TokenExpiresAt: &expires, LastRefreshAt: &now, LastError: &contract.SubscriptionError{Code: "limited", Message: "limited"},
					Risk: &contract.SubscriptionRisk{State: contract.SubscriptionRiskSuspended, Code: contract.RiskCodeForbidden, ObservedAt: now}}
				if accountID == official {
					account.Mode = contract.SubscriptionModeOfficial
					account.CredentialRef = ""
				}
				if err := d.store.PutSubscriptionAccount(ctx, account); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.store.Put(ctx, secretstore.Ref(ref), []byte("device-only")); err != nil {
				t.Fatal(err)
			}
			before := map[contract.ServiceID]*contract.SubscriptionConnection{}
			for _, sid := range []contract.ServiceID{id, official} {
				rec, err := d.store.GetService(ctx, sid)
				if err != nil {
					t.Fatal(err)
				}
				before[sid] = rec.Service.Subscription
			}
			export := connectExport(t, d, scope)
			if bytes.Contains(export.DocumentJSON, []byte("device-only")) || bytes.Contains(export.DocumentJSON, []byte("last_refresh_at")) || bytes.Contains(export.DocumentJSON, []byte(`"risk"`)) {
				t.Fatal("lifecycle leaked")
			}
			doc, err := Decode(export.DocumentJSON)
			if err != nil {
				t.Fatal(err)
			}
			doc.DeviceID = "peer"
			for _, sid := range []contract.ServiceID{id, official} {
				e, _ := doc.Get(KindService, string(sid))
				var service contract.Service
				if err := json.Unmarshal(e.Document, &service); err != nil {
					t.Fatal(err)
				}
				service.Name = "renamed"
				if sid == official {
					service.Subscription.ProviderAccountID = ""
				}
				e.Document, err = json.Marshal(service)
				if err != nil {
					t.Fatal(err)
				}
				doc.Put(KindService, string(sid), e)
			}
			request := func() contract.ConnectSyncApplyRequest {
				doc.Revision++
				export.Revision = doc.Revision
				export.DocumentJSON, err = doc.Encode()
				if err != nil {
					t.Fatal(err)
				}
				export.ContentDigest = contentDigest(export.DocumentJSON)
				return connectRequest(export, scope)
			}
			connectApply(t, d, request())
			for _, sid := range []contract.ServiceID{id, official} {
				got, err := d.store.GetService(ctx, sid)
				if err != nil || got.Service.Name != "renamed" || !reflect.DeepEqual(before[sid], got.Service.Subscription) {
					t.Fatal("changed local subscription", sid, err)
				}
			}
			doc.Put(KindService, string(id), Entity{Deleted: true, UpdatedAt: now})
			doc.Order = []string{string(official)}
			drop := request()
			if _, err := d.engine.PreviewConnectDocument(ctx, testGroup, scope, drop.DocumentJSON); !errors.Is(err, storage.ErrConflict) {
				t.Fatal("preview allowed OAuth cascade", err)
			}
			if _, err := d.engine.ApplyConnectDocument(ctx, drop); !errors.Is(err, storage.ErrConflict) {
				t.Fatal("apply allowed OAuth cascade", err)
			}
			if secret, err := d.store.Get(ctx, secretstore.Ref(ref)); err != nil || string(secret) != "device-only" {
				t.Fatal("local login lost", err)
			}
		})
	}
}

func TestConnectRequiredMetadataAndProxyValidation(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true, Credentials: true}
	id := serviceID("e")
	newTestService(t, d.store, id, "metadata")
	export := connectExport(t, d, scope)
	for _, field := range []string{"revision", "deleted", "updated_at"} {
		var doc map[string]any
		if err := json.Unmarshal(export.DocumentJSON, &doc); err != nil {
			t.Fatal(err)
		}
		e := doc["entities"].(map[string]any)[KindService].(map[string]any)[string(id)].(map[string]any)
		delete(e, field)
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.engine.PreviewConnectDocument(ctx, testGroup, scope, data); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Fatal("missing field accepted", field, err)
		}
	}
	doc, err := Decode(export.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"username":"name","unexpected":"bad"}`, `{"username":"name"} {}`, strings.Repeat(" ", 4097) + `{"username":"name"}`} {
		doc.Put(KindServiceProxyCredential, string(id), Entity{Secret: encodeSecret([]byte(raw)), UpdatedAt: d.clock})
		data, err := doc.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.engine.PreviewConnectDocument(ctx, testGroup, scope, data); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Fatal("bad proxy accepted", err)
		}
	}
}

func TestConnectReplayDoesNotRecheckDeletionOfRecreatedService(t *testing.T) {
	ctx := t.Context()
	d := newRemote(t).install(0)
	scope := contract.SyncScope{Services: true}
	id := serviceID("u")
	create := func() {
		if _, err := d.store.CreateService(ctx, testService(id, "replayed"), storage.CredentialMutation{}); err != nil {
			t.Fatal(err)
		}
	}
	create()
	export := connectExport(t, d, scope)
	doc := NewDocument("peer", export.Revision+1, time.Now().UTC())
	doc.Put(KindService, string(id), Entity{Deleted: true, UpdatedAt: doc.Generated})
	var err error
	export.DocumentJSON, err = doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	export.ContentDigest = contentDigest(export.DocumentJSON)
	export.Revision = doc.Revision
	drop := connectRequest(export, scope)
	connectApply(t, d, drop)
	create()
	ref := secretstore.Ref("local://subscription/" + string(id))
	if err := d.store.Put(ctx, ref, []byte("new-login")); err != nil {
		t.Fatal(err)
	}
	connectExport(t, d, scope)
	// The original deletion would now be unsafe. A retry only returns the
	// earlier success and cannot run the merge on the recreated service.
	if _, err := d.engine.PreviewConnectDocument(ctx, testGroup, scope, drop.DocumentJSON); !errors.Is(err, storage.ErrConflict) {
		t.Fatal("expected cascade guard on new preview", err)
	}
	result, err := d.engine.ApplyConnectDocument(ctx, drop)
	if err != nil || !result.Applied || result.Summary.Deletions != 0 {
		t.Fatal(result, err)
	}
	if value, err := d.store.Get(ctx, ref); err != nil || string(value) != "new-login" {
		t.Fatal("replay damaged new login", err)
	}
}
