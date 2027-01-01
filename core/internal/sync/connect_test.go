package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/drain"
	"github.com/QuantumNous/astrlink/core/internal/pricing"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

const testGroup = "0123456789abcdef0123456789abcdef"

func ackRequest(export contract.ConnectSyncExport) contract.ConnectSyncAckRequest {
	return contract.ConnectSyncAckRequest{GroupID: export.GroupID, ExportID: export.ExportID, Scope: export.Scope, Revision: export.Revision, ContentDigest: export.ContentDigest, DocumentJSON: export.DocumentJSON}
}

// connectExport represents a successful publication to the other test device.
func connectExport(t *testing.T, d *device, scope contract.SyncScope) contract.ConnectSyncExport {
	t.Helper()
	export, err := d.engine.ExportForConnect(t.Context(), testGroup, scope)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(export.DocumentJSON)
	doc, err := Decode(export.DocumentJSON)
	if err != nil || export.ContentDigest != hex.EncodeToString(sum[:]) || doc.Revision != export.Revision || export.Revision <= 0 || export.Scope != scope {
		t.Fatal("invalid Connect export", err)
	}
	if err := d.engine.AckExportForConnect(t.Context(), ackRequest(export)); err != nil {
		t.Fatal("acknowledge export", err)
	}
	return export
}

func connectRequest(export contract.ConnectSyncExport, scope contract.SyncScope) contract.ConnectSyncApplyRequest {
	return contract.ConnectSyncApplyRequest{GroupID: export.GroupID, Scope: scope, DocumentJSON: export.DocumentJSON, RemoteRevision: export.Revision, ExpectedDigest: export.ContentDigest, SourceTag: "primary"}
}

func connectApply(t *testing.T, d *device, req contract.ConnectSyncApplyRequest) contract.ConnectSyncApplyResult {
	t.Helper()
	ctx := t.Context()
	before, err := d.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := d.engine.PreviewConnectDocument(ctx, testGroup, req.Scope, req.DocumentJSON)
	if err != nil {
		t.Fatal("preview", err)
	}
	after, err := d.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("preview changed status: %+v %+v %v", before, after, err)
	}
	req.ConfirmationMode = true
	req.ExpectedApprovalDigest = preview.ApprovalDigest
	result, err := d.engine.ApplyConnectDocument(ctx, req)
	if err != nil || !result.Applied || result.Summary != preview.Summary || !reflect.DeepEqual(result.Conflicts, preview.Conflicts) {
		t.Fatalf("preview %+v, apply %+v, err %v", preview, result, err)
	}
	status, err := d.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || status.LocalRevision != result.LocalRevision || status.LastAppliedRevision != req.RemoteRevision || status.LastAppliedAt == nil {
		t.Fatalf("status after apply: %+v, %v", status, err)
	}
	return result
}

func connectDB(t *testing.T, d *device) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", d.databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestConnectRoundTripAndTombstones(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	scope := contract.DefaultSyncConfig().Scope
	single, pool := serviceID("a"), serviceID("b")
	newTestService(t, a.store, single, "private-key")
	createMultiKeySyncService(t, a.store, pool)
	token := createAccessToken(t, a.store, "home")
	initial, err := b.store.GetPolicy(ctx, contract.DefaultPrivacyPolicyID)
	if err != nil {
		t.Fatal(err)
	}
	if err := setPolicyEnabled(ctx, a.store, !initial.Policy.Enabled); err != nil {
		t.Fatal(err)
	}
	price := pricing.DefaultConfig(contract.ServiceKindOpenAI)
	price.MonthlyBudgetUSD = "35"
	price.BillingDay = 14
	if err := a.store.SavePricingConfig(ctx, pool, price); err != nil {
		t.Fatal(err)
	}
	order := []contract.ServiceID{pool, single}
	if err := a.store.SyncWriteOrder(ctx, order); err != nil {
		t.Fatal(err)
	}
	pending, err := a.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || pending.PendingChanges == 0 {
		t.Fatal(pending, err)
	}
	export := connectExport(t, a, scope)
	if export.PendingChanges != pending.PendingChanges {
		t.Fatal("export missed changes")
	}
	again := connectExport(t, a, scope)
	if again.ContentDigest != export.ContentDigest || again.PendingChanges != 0 {
		t.Fatal("unstable export")
	}
	req := connectRequest(export, scope)
	preview, err := b.engine.PreviewConnectDocument(ctx, testGroup, scope, req.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	summary := preview.Summary
	if summary.Services != 2 || summary.Credentials != 3 || summary.Policies != 1 || summary.Pricing != 1 || summary.Tokens < 1 || summary.Deletions != 0 || summary.Conflicts != 0 {
		t.Fatal(summary)
	}
	redacted, _ := json.Marshal(preview)
	for _, secret := range []string{"sk-private-key", "sync-secret-first-001", token.Value} {
		if bytes.Contains(redacted, []byte(secret)) || bytes.Contains(redacted, []byte(encodeSecret([]byte(secret)))) {
			t.Fatal("secret in preview")
		}
	}
	db := connectDB(t, b)
	var writes int
	if err := db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM sync_state)+(SELECT COUNT(*) FROM sync_baseline)+(SELECT COUNT(*) FROM sync_tombstone)+(SELECT COUNT(*) FROM services)").Scan(&writes); err != nil || writes != 0 {
		t.Fatal("preview wrote to SQLite", writes, err)
	}
	before, err := b.store.PendingChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var notified []string
	b.engine.SetOnServiceKeyChanged(func(id contract.ServiceID, key string) {
		if id != pool {
			t.Error("wrong pool")
		}
		notified = append(notified, key)
	})
	connectApply(t, b, req)
	slices.Sort(notified)
	if !slices.Equal(notified, []string{"key_first", "key_second"}) {
		t.Fatal(notified)
	}
	if after, err := b.store.PendingChanges(ctx); err != nil || after != before {
		t.Fatal("import leaked into legacy log", after, before, err)
	}
	if got, err := b.store.SyncServiceOrder(ctx); err != nil || !slices.Equal(got, order) {
		t.Fatal(got, err)
	}
	if got, err := b.store.PricingConfig(ctx, pool); err != nil || got.MonthlyBudgetUSD != "35" || got.BillingDay != 14 {
		t.Fatal(got, err)
	}
	if got, err := b.store.GetPolicy(ctx, contract.DefaultPrivacyPolicyID); err != nil || got.Policy.Enabled == initial.Policy.Enabled {
		t.Fatal("policy", err)
	}
	if got, err := b.store.Get(ctx, serviceRef(single)); err != nil || string(got) != "sk-private-key" {
		t.Fatal("credential", err)
	}
	if got := authenticateAccessToken(t, b.store, token.Value); got != token.Token.ID {
		t.Fatal("token mismatch")
	}
	if has, err := b.store.HasBaseline(ctx); err != nil || has {
		t.Fatal("Connect replaced legacy baseline", err)
	}
	if result := connectApply(t, b, req); result.Summary != (contract.ConnectSyncDiffSummary{}) || len(notified) != 2 {
		t.Fatal("repeat import", result)
	}
	// Rotate one key and remove the other, and delete a single-key service and token.
	notified = nil
	rec, err := a.store.GetService(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	rec.Service.HTTP.Keys = rec.Service.HTTP.Keys[:1]
	if _, err := a.store.UpdateService(ctx, rec.Service, storage.CredentialMutation{KeysPresent: true, KeyUpserts: []storage.ServiceKeyCredentialMutation{{KeyID: "key_first", Secret: []byte("rotated")}}}, rec.ETag); err != nil {
		t.Fatal(err)
	}
	rec, err = a.store.GetService(ctx, single)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.DeleteService(ctx, single, rec.ETag); err != nil {
		t.Fatal(err)
	}
	if err := a.store.DeleteAccessToken(ctx, token.Token.ID); err != nil {
		t.Fatal(err)
	}
	next := connectExport(t, a, scope)
	if next.Revision <= export.Revision {
		t.Fatal("revision did not advance")
	}
	doc, err := Decode(next.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := doc.Get(KindService, string(single)); !ok || !e.Deleted {
		t.Fatal("missing tombstone")
	}
	result := connectApply(t, b, connectRequest(next, scope))
	if result.Summary.Deletions < 4 {
		t.Fatal("missing deletions", result)
	}
	slices.Sort(notified)
	if !slices.Equal(notified, []string{"key_first", "key_second"}) {
		t.Fatal(notified)
	}
	if _, err := b.store.GetService(ctx, single); !errors.Is(err, storage.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := b.store.RevealAccessToken(ctx, token.Token.ID); err == nil {
		t.Fatal("token survived deletion")
	}
	if got, err := b.store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(pool, "key_first"))); err != nil || string(got) != "rotated" {
		t.Fatal("key rotation", err)
	}
	if _, err := b.store.Get(ctx, secretstore.Ref(contract.ServiceKeyCredentialRef(pool, "key_second"))); !errors.Is(err, secretstore.ErrNotFound) {
		t.Fatal(err)
	}
	forward, err := Decode(connectExport(t, b, scope).DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := forward.Get(KindService, string(single)); !ok || !e.Deleted {
		t.Fatal("deletion did not propagate")
	}
}

func TestConnectDisabledGroupsNeverOpenedOrStored(t *testing.T) {
	p := newPair(t)
	ctx := t.Context()
	id := serviceID("c")
	createMultiKeySyncService(t, p.first.store, id)
	token := createAccessToken(t, p.first.store, "private")
	full := contract.DefaultSyncConfig().Scope
	narrow := contract.SyncScope{Services: true}
	export := connectExport(t, p.first, full)
	req := connectRequest(export, narrow)
	// A poisoned, disabled group must never reach an entity or secret decoder.
	var doc map[string]any
	if err := json.Unmarshal(req.DocumentJSON, &doc); err != nil {
		t.Fatal(err)
	}
	entities := doc["entities"].(map[string]any)
	entities[KindServiceKeyCredential] = "not even an entity map"
	entities[KindAccessToken] = false
	req.DocumentJSON, _ = json.Marshal(doc)
	req.ExpectedDigest = contentDigest(req.DocumentJSON)
	if _, err := p.second.engine.PreviewConnectDocument(ctx, testGroup, full, req.DocumentJSON); err == nil {
		t.Fatal("accepted malformed enabled group")
	}
	for _, request := range []contract.ConnectSyncApplyRequest{req, connectRequest(export, narrow)} {
		result := connectApply(t, p.second, request)
		if result.Summary.Credentials != 0 || result.Summary.Tokens != 0 {
			t.Fatal(result)
		}
	}
	db := connectDB(t, p.second)
	for _, stmt := range []string{
		"SELECT COUNT(*) FROM service_key_credentials",
		"SELECT COUNT(*) FROM service_credentials",
		"SELECT COUNT(*) FROM local_access_tokens WHERE id='" + string(token.Token.ID) + "'",
		"SELECT COUNT(*) FROM sync_baseline WHERE key LIKE '%credential%' OR key LIKE '%access_token%'",
		"SELECT COUNT(*) FROM sync_tombstone WHERE entity_kind LIKE '%credential%' OR entity_kind='access_token'",
	} {
		var n int
		if err := db.QueryRowContext(ctx, stmt).Scan(&n); err != nil || n != 0 {
			t.Fatal("disabled rows in SQLite", stmt, n, err)
		}
	}
	r, err := p.second.store.GetService(ctx, id)
	if err != nil || r.Service.HTTP.Keys[0].CredentialRef != "" {
		t.Fatal("unbound pool", err)
	}
	export = connectExport(t, p.first, narrow)
	narrowDoc, _ := Decode(export.DocumentJSON)
	if len(narrowDoc.Entities) != 1 || bytes.Contains(export.DocumentJSON, []byte(encodeSecret([]byte(token.Value)))) {
		t.Fatal("disabled groups leaked in export")
	}
	tokensOnly := connectExport(t, p.first, contract.SyncScope{Tokens: true})
	tokenDoc, _ := Decode(tokensOnly.DocumentJSON)
	if len(tokenDoc.Order) > 0 || len(tokenDoc.Entities) != 1 {
		t.Fatal("service order leaked")
	}
	for _, invalid := range []contract.SyncScope{{Credentials: true}, {Pricing: true}} {
		if _, err := p.second.engine.ExportForConnect(ctx, testGroup, invalid); err == nil {
			t.Fatal("accepted invalid export scope")
		}
		if _, err := p.second.engine.PreviewConnectDocument(ctx, testGroup, invalid, req.DocumentJSON); err == nil {
			t.Fatal("accepted invalid preview scope")
		}
		req.Scope = invalid
		if _, err := p.second.engine.ApplyConnectDocument(ctx, req); err == nil {
			t.Fatal("accepted invalid apply scope")
		}
	}
}

func TestConnectDigestAndAtomicRollback(t *testing.T) {
	p := newPair(t)
	ctx := t.Context()
	scope := contract.DefaultSyncConfig().Scope
	before, err := p.second.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil {
		t.Fatal(err)
	}
	id := serviceID("d")
	createMultiKeySyncService(t, p.first.store, id)
	token := createAccessToken(t, p.first.store, "client")
	req := connectRequest(connectExport(t, p.first, scope), scope)
	bad := req
	bad.ExpectedDigest = "invalid"
	if _, err := p.second.engine.ApplyConnectDocument(ctx, bad); !errors.Is(err, ErrConnectDigest) {
		t.Fatal(err)
	}
	bad = req
	bad.RemoteRevision++
	if _, err := p.second.engine.ApplyConnectDocument(ctx, bad); !errors.Is(err, ErrConnectDigest) {
		t.Fatal(err)
	}
	db := connectDB(t, p.second)
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER fail_checkpoint BEFORE INSERT ON sync_baseline WHEN NEW.key='connect/status' BEGIN SELECT RAISE(ABORT,'checkpoint refused'); END`); err != nil {
		t.Fatal(err)
	}
	p.second.engine.SetOnServiceKeyChanged(func(contract.ServiceID, string) { t.Error("notified uncommitted change") })
	if _, err := p.second.engine.ApplyConnectDocument(ctx, req); err == nil {
		t.Fatal("checkpoint failure ignored")
	}
	if _, err := p.second.store.GetService(ctx, id); !errors.Is(err, storage.ErrNotFound) {
		t.Fatal("partial service write", err)
	}
	if _, err := p.second.store.RevealAccessToken(ctx, token.Token.ID); err == nil {
		t.Fatal("partial token write")
	}
	status, err := p.second.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || !reflect.DeepEqual(status, before) {
		t.Fatal(status, err)
	}
}

func TestConnectThreeWayConflictAndProvenance(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	scope := contract.SyncScope{Services: true, Credentials: true}
	id := serviceID("e")
	newTestService(t, a.store, id, "base")
	cfg := p.syncConfig()
	cfg.Trigger = contract.DefaultSyncConfig().Trigger
	if err := b.engine.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := b.store.PutSyncKey(ctx, make([]byte, 32), []byte("salt"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := b.store.PutBaseline(ctx, []byte("separate"), 17); err != nil {
		t.Fatal(err)
	}
	connectApply(t, b, connectRequest(connectExport(t, a, scope), scope))
	for _, d := range []*device{a, b} {
		rec, err := d.store.GetService(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		rec.Service.Name = "local"
		if d == a {
			rec.Service.Name = "remote"
		}
		if _, err := d.store.UpdateService(ctx, rec.Service, storage.CredentialMutation{}, rec.ETag); err != nil {
			t.Fatal(err)
		}
	}
	export := connectExport(t, a, scope)
	doc, _ := Decode(export.DocumentJSON)
	entity, _ := doc.Get(KindService, string(id))
	entity.UpdatedAt = time.Now().Add(time.Hour).UTC()
	doc.Put(KindService, string(id), entity)
	export.DocumentJSON, _ = doc.Encode()
	export.ContentDigest = contentDigest(export.DocumentJSON)
	req := connectRequest(export, scope)
	before, err := b.store.PendingChanges(ctx)
	if err != nil || before == 0 {
		t.Fatal("local edit not tracked", err)
	}
	result := connectApply(t, b, req)
	if result.Summary.Conflicts != 1 || len(result.Conflicts) != 1 || result.Conflicts[0].Resolution != ResolutionRemoteWon || result.Conflicts[0].Name != string(id) {
		t.Fatal(result)
	}
	rec, err := b.store.GetService(ctx, id)
	if err != nil || rec.Service.Name != "remote" {
		t.Fatal("winner", err)
	}
	if after, err := b.store.PendingChanges(ctx); err != nil || after != before {
		t.Fatal("legacy log changed", err)
	}
	if data, rev, err := b.store.Baseline(ctx); err != nil || rev != 17 || string(data) != "separate" {
		t.Fatal("legacy baseline changed", err)
	}
	restarted, err := New(Dependencies{Store: b.store})
	if err != nil {
		t.Fatal(err)
	}
	status, err := restarted.ConnectSyncStatus(ctx, testGroup)
	if err != nil || status.PendingChanges != 0 || !status.WebDAVOrS3AutoActive || status.ActiveRemoteKind != contract.SyncRemoteWebDAV || status.LastAppliedRevision != req.RemoteRevision {
		t.Fatal(status, err)
	}
	if err := b.store.DeleteService(ctx, id, rec.ETag); err != nil {
		t.Fatal(err)
	}
	dirty, err := restarted.ConnectSyncStatus(ctx, testGroup)
	if err != nil || dirty.PendingChanges == 0 {
		t.Fatal("missing pending deletion", dirty, err)
	}
	if _, err := restarted.ApplyConnectDocument(ctx, req); err != nil {
		t.Fatal(err)
	}
	if status, err := restarted.ConnectSyncStatus(ctx, testGroup); err != nil || !reflect.DeepEqual(dirty, status) {
		t.Fatal("retry acknowledged an intervening edit", status, err)
	}
	if _, err := restarted.PreviewConnectDocument(ctx, testGroup, scope, req.DocumentJSON); err != nil {
		t.Fatal(err)
	}
	if tombstones, err := b.store.Tombstones(ctx, time.Time{}); err != nil || len(tombstones) != 0 {
		t.Fatal("preview persisted local deletion", err)
	}
	if err := b.store.ClearChangesThrough(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if status, err := restarted.ConnectSyncStatus(ctx, testGroup); err != nil || !reflect.DeepEqual(dirty, status) {
		t.Fatal("legacy cleanup consumed Connect changes", status, err)
	}
}

type blockingConnectStore struct {
	storage.SyncStore
	entered chan struct{}
	resume  chan struct{}
}

func (s *blockingConnectStore) WithConnectSync(ctx context.Context, readOnly bool, fn func(storage.ConnectSyncTx) error) error {
	return s.SyncStore.WithConnectSync(ctx, readOnly, func(tx storage.ConnectSyncTx) error {
		if err := fn(tx); err != nil {
			return err
		}
		close(s.entered)
		select {
		case <-s.resume:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
}

func TestConnectApplyHoldsDrainAdmission(t *testing.T) {
	p := newPair(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scope := contract.SyncScope{Services: true}
	newTestService(t, p.first.store, serviceID("f"), "drain")
	req := connectRequest(connectExport(t, p.first, scope), scope)
	c := drain.Coordinator{Gate: drain.New(nil)}
	store := &blockingConnectStore{p.second.store, make(chan struct{}), make(chan struct{})}
	engine, err := New(Dependencies{Store: store, Admission: c.Gate})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := engine.ApplyConnectDocument(ctx, req); done <- err }()
	select {
	case <-store.entered:
	case err := <-done:
		t.Fatal("apply returned before commit", err)
	}
	lease, err := c.AcquireDrainLease(ctx, time.Minute, 0)
	if err != nil || lease.Decision != contract.DrainBusy {
		t.Fatal(lease, err)
	}
	if _, err := engine.ExportForConnect(ctx, testGroup, scope); !errors.Is(err, storage.ErrConflict) {
		t.Fatal(err)
	}
	close(store.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lease, err = c.AcquireDrainLease(ctx, time.Minute, 0)
	if err != nil || lease.Decision != contract.DrainAcquired {
		t.Fatal(lease, err)
	}
	defer c.ReleaseDrainLease(lease.Status.LeaseID)
	if _, err := engine.ApplyConnectDocument(ctx, req); !errors.Is(err, ErrDraining) {
		t.Fatal(err)
	}
	if _, err := engine.ExportForConnect(ctx, testGroup, scope); !errors.Is(err, ErrDraining) {
		t.Fatal(err)
	}
}

func TestConnectConfigurationAndIndependentScope(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	d := p.first
	cfg := contract.DefaultSyncConfig()
	cfg.Enabled = true
	cfg.Remote = contract.SyncRemote{Kind: contract.SyncRemoteConnect}
	cfg.Trigger = contract.SyncTriggerSettings{}
	if err := d.engine.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := d.engine.Config(ctx)
	if err != nil || saved.Trigger.Mode != contract.SyncTriggerManual {
		t.Fatal("missing trigger", err)
	}
	status, err := d.engine.Status(ctx)
	if err != nil || !status.Configured || status.PassphraseSet || status.NextRunAt != nil {
		t.Fatal(status, err)
	}
	if due, err := d.engine.due(ctx, true); err != nil || due {
		t.Fatal("legacy scheduler activated", err)
	}
	cfg.Scope.Services = false
	if err := contract.ValidateSyncConfig(cfg); err == nil {
		t.Fatal("invalid Connect config accepted")
	}
	cfg.Scope.Services = true
	connectExport(t, d, cfg.Scope)
	token := createAccessToken(t, d.store, "pending token")
	narrow := contract.SyncScope{Services: true}
	connectExport(t, d, narrow)
	pending, err := d.engine.ConnectSyncStatus(ctx, testGroup)
	if err != nil || pending.PendingChanges != 1 || pending.WebDAVOrS3AutoActive || pending.ActiveRemoteKind != contract.SyncRemoteConnect {
		t.Fatal(pending, err)
	}
	export := connectExport(t, d, cfg.Scope)
	if export.PendingChanges != 1 || !bytes.Contains(export.DocumentJSON, []byte(token.Token.ID)) {
		t.Fatal("narrow export consumed token")
	}
	cfg.Remote = contract.SyncRemote{Kind: contract.SyncRemoteS3, Endpoint: "https://example.org", Path: "bucket"}
	cfg.Trigger = contract.DefaultSyncConfig().Trigger
	for _, manual := range []bool{false, true} {
		if manual {
			cfg.Trigger.Mode = contract.SyncTriggerManual
		}
		if err := d.engine.Configure(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		if !manual {
			beforeKey, err := d.engine.ConnectSyncStatus(ctx, testGroup)
			if err != nil || beforeKey.WebDAVOrS3AutoActive {
				t.Fatal("scheduler ready without key", err)
			}
			if err := d.store.PutSyncKey(ctx, make([]byte, 32), []byte("salt"), []byte("{}")); err != nil {
				t.Fatal(err)
			}
		}
		got, err := d.engine.ConnectSyncStatus(ctx, testGroup)
		if err != nil || got.WebDAVOrS3AutoActive == manual || got.ActiveRemoteKind != contract.SyncRemoteS3 || got.LocalRevision != export.Revision {
			t.Fatal(got, err)
		}
	}
}

func TestConnectIncompleteCredentialGroupPreservesPool(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	scope := contract.SyncScope{Services: true, Credentials: true}
	id := serviceID("h")
	createMultiKeySyncService(t, p.first.store, id)
	export := connectExport(t, p.first, scope)
	connectApply(t, p.second, connectRequest(export, scope))
	p.second.engine.SetOnServiceKeyChanged(func(contract.ServiceID, string) {
		t.Error("incomplete group changed a key")
	})
	doc, err := Decode(export.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	delete(doc.Entities, KindServiceKeyCredential)
	doc.Revision++
	export.Revision = doc.Revision
	export.DocumentJSON, err = doc.Encode()
	if err != nil {
		t.Fatal(err)
	}
	export.ContentDigest = contentDigest(export.DocumentJSON)
	result := connectApply(t, p.second, connectRequest(export, scope))
	if result.Summary.Credentials != 0 || result.Summary.Deletions != 0 {
		t.Fatal(result.Summary)
	}
	for _, key := range []string{"key_first", "key_second"} {
		ref := secretstore.Ref(contract.ServiceKeyCredentialRef(id, key))
		if secret, err := p.second.store.Get(ctx, ref); err != nil || len(secret) == 0 {
			t.Fatal("pooled key lost", err)
		}
	}
}

func TestConnectServiceOnlyPreservesLocalSecrets(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	scope := contract.SyncScope{Services: true}
	id := serviceID("g")
	newTestService(t, a.store, id, "publish")
	connectApply(t, b, connectRequest(connectExport(t, a, scope), scope))
	// A restricted device may still hold its own, non-shared credential.
	if err := b.store.Put(ctx, serviceRef(id), []byte("only-here")); err != nil {
		t.Fatal(err)
	}
	if err := b.store.SyncBindCredentialRefs(ctx); err != nil {
		t.Fatal(err)
	}
	rec, err := a.store.GetService(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	rec.Service.Name = "changed"
	rec, err = a.store.UpdateService(ctx, rec.Service, storage.CredentialMutation{}, rec.ETag)
	if err != nil {
		t.Fatal(err)
	}
	connectApply(t, b, connectRequest(connectExport(t, a, scope), scope))
	got, err := b.store.GetService(ctx, id)
	if err != nil || got.Service.Name != "changed" || got.Service.HTTP.CredentialRef == "" {
		t.Fatal("lost local reference", err)
	}
	if err := a.store.DeleteService(ctx, id, rec.ETag); err != nil {
		t.Fatal(err)
	}
	drop := connectRequest(connectExport(t, a, scope), scope)
	if _, err := b.engine.PreviewConnectDocument(ctx, testGroup, scope, drop.DocumentJSON); !errors.Is(err, storage.ErrConflict) {
		t.Fatal("preview allowed a cascade", err)
	}
	if _, err := b.engine.ApplyConnectDocument(ctx, drop); !errors.Is(err, storage.ErrConflict) {
		t.Fatal("apply allowed a cascade", err)
	}
	if secret, err := b.store.Get(ctx, serviceRef(id)); err != nil || string(secret) != "only-here" {
		t.Fatal("local credential lost", err)
	}
}

func TestConnectStatusUsesEffectiveDeviceScope(t *testing.T) {
	ctx := t.Context()
	d := newPair(t).first
	all := contract.DefaultSyncConfig().Scope
	if err := d.store.UpdateSyncConfig(ctx, contract.SyncConfig{Enabled: true, Scope: all, Remote: contract.SyncRemote{Kind: contract.SyncRemoteConnect}}); err != nil {
		t.Fatal(err)
	}
	connectExport(t, d, all)
	createAccessToken(t, d.store, "local")
	narrow := contract.SyncScope{Services: true}
	for _, step := range []struct {
		scope   contract.SyncScope
		pending bool
	}{{narrow, false}, {all, true}, {all, false}, {narrow, false}} {
		status, err := d.engine.ConnectSyncStatusForScope(ctx, testGroup, &step.scope)
		if err != nil || (status.PendingChanges > 0) != step.pending {
			t.Fatal("unexpected scoped progress", status.PendingChanges, err)
		}
		if step.pending {
			connectExport(t, d, step.scope)
		}
	}
}

func TestConnectDeleteServicePricingConverges(t *testing.T) {
	ctx := t.Context()
	p := newPair(t)
	a, b := p.first, p.second
	scope := contract.DefaultSyncConfig().Scope
	remove, keep := serviceID("a"), serviceID("b")
	for _, id := range []contract.ServiceID{remove, keep} {
		newTestService(t, a.store, id, string(id))
		if err := a.store.SavePricingConfig(ctx, id, pricing.DefaultConfig(contract.ServiceKindOpenAI)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int) {
		t.Helper()
		for name, d := range map[string]*device{"primary": a, "follower": b} {
			rows, err := d.store.SyncEntities(ctx, KindPricingConfig)
			if err != nil || len(rows) != want || want == 1 && rows[0].LocalID != string(keep) {
				t.Fatalf("%s exported %d pricing configs, want %d, err=%v", name, len(rows), want, err)
			}
			var stored int
			if err := connectDB(t, d).QueryRowContext(ctx, "SELECT COUNT(*) FROM pricing_configs").Scan(&stored); err != nil || stored != want {
				t.Fatalf("%s stored %d pricing configs, want %d, err=%v", name, stored, want, err)
			}
		}
	}
	connectApply(t, b, connectRequest(connectExport(t, a, scope), scope))
	check(2)
	rec, err := a.store.GetService(ctx, remove)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.DeleteService(ctx, remove, rec.ETag); err != nil {
		t.Fatal(err)
	}
	export := connectExport(t, a, scope)
	doc, err := Decode(export.DocumentJSON)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := doc.Get(KindPricingConfig, string(remove)); !ok || !e.Deleted || e.UpdatedAt.IsZero() {
		t.Fatal("missing pricing tombstone")
	}
	connectApply(t, b, connectRequest(export, scope))
	check(1)
}
