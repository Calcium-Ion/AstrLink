package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// Skip disabled groups without copying their bytes into RawMessages or
// decoding any of their entity identifiers, documents or secrets.
type skippedGroup struct{}

func (skippedGroup) UnmarshalJSON([]byte) error { return nil }

// Pointer fields distinguish a valid zero/false from missing or null
// metadata. Only selected groups are ever decoded into this wire form.
type connectEntity struct {
	Revision  *int64          `json:"revision"`
	UpdatedAt *time.Time      `json:"updated_at"`
	Deleted   *bool           `json:"deleted"`
	Document  json.RawMessage `json:"document,omitempty"`
	Secret    string          `json:"secret,omitempty"`
}

type connectGroups struct {
	selected map[string]bool
	rows     map[string]map[string]Entity
}

func (g *connectGroups) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') || g.rows != nil {
		return storage.ErrInvalidArgument
	}
	g.rows = make(map[string]map[string]Entity)
	known := inScope(contract.DefaultSyncConfig().Scope)
	for decoder.More() {
		name, err := decoder.Token()
		kind, ok := name.(string)
		if err != nil || !ok || !known[kind] {
			return storage.ErrInvalidArgument
		}
		delete(known, kind)
		if !g.selected[kind] {
			if err := decoder.Decode(&skippedGroup{}); err != nil {
				return err
			}
			continue
		}
		var rows map[string]connectEntity
		if err := decoder.Decode(&rows); err != nil || rows == nil {
			return storage.ErrInvalidArgument
		}
		entities := make(map[string]Entity, len(rows))
		for id, r := range rows {
			if r.Revision == nil || r.UpdatedAt == nil || r.Deleted == nil {
				return storage.ErrInvalidArgument
			}
			entities[id] = Entity{Revision: *r.Revision, UpdatedAt: *r.UpdatedAt, Deleted: *r.Deleted, Document: r.Document, Secret: r.Secret}
		}
		g.rows[kind] = entities
	}
	_, err := decoder.Token()
	return err
}

func decodeConnect(tx storage.ConnectSyncTx, scope contract.SyncScope, data []byte) (Document, contract.SyncScope, error) {
	var wire struct {
		Version   int             `json:"version"`
		DeviceID  string          `json:"device_id"`
		Revision  int64           `json:"revision"`
		Generated time.Time       `json:"generated_at"`
		Entities  connectGroups   `json:"entities"`
		Order     json.RawMessage `json:"order"`
	}
	wire.Entities.selected = inScope(scope)
	invalid := func() (Document, contract.SyncScope, error) {
		return Document{}, contract.SyncScope{}, storage.ErrInvalidArgument
	}
	if !strictJSON(data, &wire) || wire.Version < legacyPackageVersion || wire.Version > PackageVersion ||
		wire.Revision <= 0 || wire.DeviceID == "" || wire.Entities.rows == nil || wire.Generated.IsZero() {
		return invalid()
	}
	// A sender with a narrower scope must never delete data simply by
	// omitting it. Export includes empty maps for selected, empty groups.
	scope.Services = scope.Services && wire.Entities.rows[KindService] != nil
	// Credentials travel as a unit. In particular, an older sender that
	// omits the entire pool kind has not issued deletions for those keys.
	scope.Credentials = scope.Services && scope.Credentials
	for _, kind := range CredentialKinds() {
		if wire.Entities.rows[kind] == nil {
			scope.Credentials = false
			break
		}
	}
	scope.Policies = scope.Policies && wire.Entities.rows[KindPolicy] != nil
	scope.Pricing = scope.Services && scope.Pricing && wire.Entities.rows[KindPricingConfig] != nil
	scope.Tokens = scope.Tokens && wire.Entities.rows[KindAccessToken] != nil
	doc := NewDocument(wire.DeviceID, wire.Revision, wire.Generated)
	doc.Version = wire.Version
	for kind := range inScope(scope) {
		entities := wire.Entities.rows[kind]
		for id, entity := range entities {
			if !validConnectEntity(tx, kind, id, entity) {
				return invalid()
			}
		}
		doc.Entities[kind] = entities
	}
	if scope.Services && wire.Order != nil {
		if !strictJSON(wire.Order, &doc.Order) {
			return invalid()
		}
		seen := make(map[string]bool)
		for _, id := range doc.Order {
			if e, ok := doc.Get(KindService, id); !ok || e.Deleted || seen[id] {
				return invalid()
			}
			seen[id] = true
		}
	}
	return doc, scope, nil
}

func strictJSON(data []byte, target any) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && decoder.Decode(new(any)) == io.EOF
}

func validConnectEntity(tx storage.ConnectSyncTx, kind, id string, entity Entity) bool {
	switch kind {
	case KindPolicy:
		if id != string(contract.DefaultPrivacyPolicyID) || entity.Deleted {
			return false
		}
	case KindAccessToken:
		if contract.AccessTokenID(id).Validate() != nil {
			return false
		}
	case KindServiceKeyCredential:
		service, key, ok := strings.Cut(id, "/")
		if !ok || contract.ServiceID(service).Validate() != nil || contract.ValidateServiceKeyID(key) != nil {
			return false
		}
	case KindBuiltinToolCredential:
		if !contract.ValidBuiltinToolCredentialID(id) {
			return false
		}
	default:
		if contract.ServiceID(id).Validate() != nil {
			return false
		}
	}
	if entity.Revision < 0 {
		return false
	}
	if entity.Deleted {
		return len(entity.Document) == 0 && entity.Secret == "" && !entity.UpdatedAt.IsZero()
	}
	credential := IsCredentialKind(kind)
	if (credential || kind == KindAccessToken) != (entity.Secret != "") || credential != (len(entity.Document) == 0) {
		return false
	}
	var secret []byte
	if entity.Secret != "" {
		var err error
		secret, err = decodeSecret(entity.Secret)
		if err != nil {
			return false
		}
		defer clear(secret)
		if encodeSecret(secret) != entity.Secret {
			return false
		}
	}
	if !credential && !bytes.HasPrefix(bytes.TrimSpace(entity.Document), []byte("{")) {
		return false
	}
	return tx.ValidateSyncEntity(kind, id, entity.Document, secret) == nil
}

type connectPlan struct {
	connectSnapshot
	enabled contract.SyncScope
	scope   contract.SyncScope
	remote  Document
	merged  Document
	preview contract.ConnectSyncPreview
}

func (s *connectSession) planConnect(ctx context.Context, scope contract.SyncScope, data []byte) (connectPlan, error) {
	var plan connectPlan
	// Include all locally enabled kinds only in revision bookkeeping. A
	// narrow pull must leave edits in omitted kinds available for widening.
	enabled := scope
	if s.state.Config.Remote.Kind == contract.SyncRemoteConnect {
		enabled = s.state.Config.Scope
	}
	remote, scope, err := decodeConnect(s.tx, scope, data)
	if err != nil {
		return plan, err
	}
	s.rows.changed = NewLocallyChanged()
	snap, err := s.snapshot(ctx, scope)
	if err != nil {
		return plan, err
	}
	merged, notices, err := Merge(snap.base, snap.local, remote, MergeOptions{
		FirstContactKinds:     snap.firstContact,
		LocallyChanged:        s.rows.changed,
		KeepTombstones:        true,
		ExplicitRemoteDeletes: true,
	})
	if err != nil {
		return plan, err
	}
	pruneOrphanedBindings(&merged, true)
	order := make([]string, 0, len(merged.Order))
	for _, id := range merged.Order {
		if e, ok := merged.Get(KindService, id); ok && !e.Deleted {
			order = append(order, id)
		}
	}
	merged.Order = order
	summary := connectDiff(snap.local, merged)
	conflicts := make([]contract.SyncConflictNotice, 0, len(notices))
	for _, notice := range notices {
		// Adopting a seeded row on first contact isn't a conflicting edit.
		if notice.Resolution == ResolutionRemoteAdopted || !differs(lookup(snap.local, notice.Kind, notice.Name), lookup(remote, notice.Kind, notice.Name)) {
			continue
		}
		conflicts = append(conflicts, contract.SyncConflictNotice(notice))
	}
	summary.Conflicts = len(conflicts)
	merged.Generated = s.rows.now().UTC()
	merged.Revision = max(s.cp.Revision, remote.Revision)
	dirty := false
	applied := inScope(scope)
	for kind := range inScope(enabled) {
		if applied[kind] {
			// Only the current result matters for a kind we just merged.
			if divergence(remote, merged, kind) > 0 {
				dirty = true
			}
		} else if s.cp.Unpushed[kind] > 0 || snap.counts[kind] > s.cp.Through[kind] {
			dirty = true
		}
	}
	if dirty {
		merged.Revision = max(merged.Revision, snap.revision)
	}
	if dirty && (merged.Revision == remote.Revision || (merged.Revision == s.cp.Revision && summary != (contract.ConnectSyncDiffSummary{}))) {
		if merged.Revision == math.MaxInt64 {
			return plan, storage.ErrConflict
		}
		merged.Revision++
	}
	preview := contract.ConnectSyncPreview{Summary: summary, Conflicts: conflicts}
	preview.ApprovalDigest, err = approvalDigest(s.cp.GroupID, scope, snap, contentDigest(data), preview)
	if err != nil {
		return plan, err
	}
	return connectPlan{connectSnapshot: snap, enabled: enabled, scope: scope, remote: remote, merged: merged, preview: preview}, nil
}

func (plan connectPlan) checkDeletions(ctx context.Context, tx storage.ConnectSyncTx) error {
	for id, entity := range plan.local.Entities[KindService] {
		if next, ok := plan.merged.Get(KindService, id); !entity.Deleted && (!ok || next.Deleted) {
			if err := tx.CheckServiceDeletion(ctx, id, plan.scope); err != nil {
				return err
			}
		}
	}
	return nil
}

// Exclude the read clock and the device ID allocated on the first write.
// Everything that participates in choosing a winner remains in the digest.
func snapshotDigest(doc Document) (string, error) {
	doc.Generated = time.Time{}
	doc.DeviceID = ""
	data, err := doc.Encode()
	if err != nil {
		return "", err
	}
	defer clear(data)
	return contentDigest(data), nil
}

func approvalDigest(groupID string, scope contract.SyncScope, snap connectSnapshot, remoteDigest string, preview contract.ConnectSyncPreview) (string, error) {
	local, err := snapshotDigest(snap.local)
	if err != nil {
		return "", err
	}
	base, err := snapshotDigest(snap.base)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(struct {
		GroupID                 string
		Scope                   contract.SyncScope
		Local, Baseline, Remote string
		Summary                 contract.ConnectSyncDiffSummary
		Conflicts               []contract.SyncConflictNotice
	}{groupID, scope, local, base, remoteDigest, preview.Summary, preview.Conflicts})
	if err != nil {
		return "", err
	}
	return contentDigest(data), nil
}

// A surviving local edit includes a local tombstone or a priority change.
func divergence(remote, merged Document, kind string) int {
	n := 0
	for id, e := range merged.Entities[kind] {
		if differs(lookup(remote, kind, id), &e) {
			n++
		}
	}
	for id, e := range remote.Entities[kind] {
		if _, ok := merged.Get(kind, id); !ok && !e.Deleted {
			n++
		}
	}
	if kind == KindService && n == 0 && !equalStrings(remote.Order, merged.Order) {
		n++
	}
	return n
}

// Count the actual local mutations after merge and orphan pruning. A
// tombstone for a row already absent is not another deletion.
func connectDiff(before, after Document) contract.ConnectSyncDiffSummary {
	var diff contract.ConnectSyncDiffSummary
	for _, kind := range Kinds() {
		n := 0
		for id, next := range after.Entities[kind] {
			if !next.Deleted && differs(lookup(before, kind, id), &next) {
				n++
			}
		}
		for id, prev := range before.Entities[kind] {
			if next, ok := after.Get(kind, id); !prev.Deleted && (!ok || next.Deleted) {
				n++
				diff.Deletions++
			}
		}
		switch kind {
		case KindService:
			if n == 0 && !equalStrings(before.Order, after.Order) {
				n++
			}
			diff.Services = n
		case KindPolicy:
			diff.Policies = n
		case KindPricingConfig:
			diff.Pricing = n
		case KindAccessToken:
			diff.Tokens = n
		default:
			diff.Credentials += n
		}
	}
	return diff
}
