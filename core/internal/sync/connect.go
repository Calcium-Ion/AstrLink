package sync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

var (
	ErrConnectGroup  = errors.New("Connect group does not match the pinned group")
	ErrApprovalStale = errors.New("Connect preview is no longer current")
	ErrExportStale   = errors.New("Connect export is no longer pending")
	ErrDraining      = errors.New("gateway update in progress")
	ErrConnectDigest = errors.New("Connect document does not match the approved digest or revision")
)

// Metadata and each entity kind have separate sealed rows. A restricted
// device need never open a previously enabled secret group, even for status.
type connectCheckpoint struct {
	GroupID  string
	Pending  *pendingExport
	LastAck  *exportReceipt
	Unpushed map[string]int
	// Counted tracks edits already reflected in Revision, even when a
	// narrow pull has not consumed them in Through.
	Counted             map[string]int
	Revision            int64
	Through             map[string]int
	Scope               contract.SyncScope
	Generated           time.Time
	LastAppliedAt       *time.Time
	LastAppliedRevision int64
	SourceTag           string
	LastDigest          string
	LastScope           contract.SyncScope
}

func loadCheckpoint(ctx context.Context, tx storage.ConnectSyncTx) (connectCheckpoint, error) {
	cp := connectCheckpoint{Through: map[string]int{}, Unpushed: map[string]int{}}
	data, err := tx.ConnectBaseline(ctx, "status")
	if errors.Is(err, secretstore.ErrNotFound) {
		return cp, nil
	}
	if err != nil {
		return cp, err
	}
	defer clear(data)
	if json.Unmarshal(data, &cp) != nil || cp.Revision < 0 || cp.Through == nil || cp.Unpushed == nil {
		return cp, storage.ErrInvalidRecord
	}
	return cp, nil
}

// A pending export reserves a revision, but never consumes any writes.
func (cp connectCheckpoint) progress(counts map[string]int, scope contract.SyncScope) (int, int64) {
	n, rev := 0, cp.Revision
	changed := false
	if cp.Pending != nil {
		rev = max(rev, cp.Pending.Revision)
	}
	for kind := range inScope(scope) {
		n += max(counts[kind]-cp.Through[kind], 0) + cp.Unpushed[kind]
		through := max(cp.Through[kind], cp.Counted[kind])
		if cp.Pending != nil {
			n += cp.Pending.Unlogged[kind]
			through = max(through, cp.Pending.Through[kind])
		}
		if counts[kind] > through {
			changed = true
		}
	}
	if changed && rev < math.MaxInt64 {
		rev++
	}
	return n, rev
}

type connectSession struct {
	tx    storage.ConnectSyncTx
	rows  localSync
	state storage.SyncStateRecord
	cp    connectCheckpoint
}

// Check group and scope inside the snapshot, before loading any per-kind
// baseline, decrypting local credentials or decoding incoming entities.
func openConnect(ctx context.Context, tx storage.ConnectSyncTx, groupID string, scope contract.SyncScope) (*connectSession, error) {
	if !contract.ValidConnectGroupID(groupID) || scope.Validate() != nil {
		return nil, storage.ErrInvalidArgument
	}
	state, err := tx.SyncState(ctx)
	if err != nil {
		return nil, err
	}
	if state.Config.Remote.Kind == contract.SyncRemoteConnect {
		allowed := inScope(state.Config.Scope)
		for kind := range inScope(scope) {
			if !allowed[kind] {
				return nil, storage.ErrInvalidArgument
			}
		}
	}
	cp, err := loadCheckpoint(ctx, tx)
	if err != nil {
		return nil, err
	}
	if cp.GroupID != groupID {
		// An older unbound checkpoint must be explicitly reset too.
		if cp.GroupID != "" || cp.Revision != 0 {
			return nil, ErrConnectGroup
		}
		cp.GroupID = groupID
		cp.Scope = scope
	}
	return &connectSession{tx: tx, state: state, cp: cp}, nil
}

func (engine *Engine) ConnectSyncStatus(ctx context.Context, groupID string) (contract.ConnectSyncStatus, error) {
	return engine.ConnectSyncStatusForScope(ctx, groupID, nil)
}

// ConnectSyncStatusForScope counts edits in exactly the device scope used for
// export and apply. Older hosts omit it and get the configured scope.
func (engine *Engine) ConnectSyncStatusForScope(ctx context.Context, groupID string, requested *contract.SyncScope) (contract.ConnectSyncStatus, error) {
	var status contract.ConnectSyncStatus
	var selected contract.SyncScope
	if requested != nil {
		selected = *requested
	}
	err := engine.store.WithConnectSync(ctx, true, func(tx storage.ConnectSyncTx) error {
		s, err := openConnect(ctx, tx, groupID, selected)
		if err != nil {
			return err
		}
		counts, err := tx.ChangeCounts(ctx)
		if err != nil {
			return err
		}
		cp, config := s.cp, s.state.Config
		scope := cp.Scope
		if cp.Revision == 0 {
			scope = contract.DefaultSyncConfig().Scope
			if cp.Pending != nil {
				scope = cp.Pending.Scope
			}
		}
		if config.Remote.Kind == contract.SyncRemoteConnect {
			scope = config.Scope
		}
		if requested != nil {
			scope = selected
		}
		pending, revision := cp.progress(counts, scope)
		status = contract.ConnectSyncStatus{GroupID: groupID, LocalRevision: revision, PendingChanges: pending,
			LastAppliedAt: cp.LastAppliedAt, LastAppliedRevision: cp.LastAppliedRevision, ActiveRemoteKind: config.Remote.Kind,
			WebDAVOrS3AutoActive: ready(s.state) && config.Trigger.Mode != contract.SyncTriggerManual &&
				(config.Remote.Kind == contract.SyncRemoteWebDAV || config.Remote.Kind == contract.SyncRemoteS3)}
		return nil
	})
	return status, err
}

func (engine *Engine) withGroup(ctx context.Context, groupID string, scope contract.SyncScope, readOnly bool, fn func(*connectSession) error) error {
	return engine.connectRun(ctx, scope, readOnly, func(tx storage.ConnectSyncTx, rows localSync) error {
		s, err := openConnect(ctx, tx, groupID, scope)
		if err != nil {
			return err
		}
		s.rows = rows
		return fn(s)
	})
}

// SetConnectSyncScope records an explicit local device edit. Check the pin
// without reading any entities under the proposed (potentially wider) scope.
// Status, export and imports still enforce the persisted policy in openConnect.
func (engine *Engine) SetConnectSyncScope(ctx context.Context, groupID string, scope contract.SyncScope) error {
	if scope.Validate() != nil {
		return storage.ErrInvalidArgument
	}
	return engine.withGroup(ctx, groupID, contract.SyncScope{}, false, func(s *connectSession) error {
		if s.state.Config.Remote.Kind != contract.SyncRemoteConnect || s.state.Config.Scope == scope {
			return nil
		}
		return s.tx.SetConnectScope(ctx, scope)
	})
}

// ClearConnectSyncGroup forgets the local pin and its Connect ancestors on
// explicit host recovery when the desktop cannot authenticate its manifest.
// It cannot bind a replacement group. Repeating the operation is harmless.
func (engine *Engine) ClearConnectSyncGroup(ctx context.Context) error {
	return engine.connectRun(ctx, contract.SyncScope{}, false, func(tx storage.ConnectSyncTx, _ localSync) error {
		return tx.ResetConnectBaselines(ctx)
	})
}

// ResetConnectSyncGroup requires the previous pin, preventing an out-of-date
// host request from switching an installation that has already moved on.
func (engine *Engine) ResetConnectSyncGroup(ctx context.Context, req contract.ConnectSyncResetRequest) error {
	if req.GroupID == req.PreviousGroupID ||
		req.GroupID != "" && !contract.ValidConnectGroupID(req.GroupID) ||
		req.PreviousGroupID != "" && !contract.ValidConnectGroupID(req.PreviousGroupID) {
		return storage.ErrInvalidArgument
	}
	return engine.connectRun(ctx, contract.SyncScope{}, false, func(tx storage.ConnectSyncTx, _ localSync) error {
		old, err := loadCheckpoint(ctx, tx)
		if err != nil {
			return err
		}
		// Forget can be retried after an interrupted cleanup, including when
		// a device never acknowledged or applied a document.
		if req.GroupID == "" && old.GroupID == "" && old.Revision == 0 {
			return nil
		}
		if old.GroupID != req.PreviousGroupID {
			return ErrConnectGroup
		}
		if err = tx.ResetConnectBaselines(ctx); err != nil {
			return err
		}
		if req.GroupID == "" {
			return nil
		}
		cp := connectCheckpoint{GroupID: req.GroupID, Through: map[string]int{}, Unpushed: map[string]int{}}
		return cp.saveStatus(ctx, tx)
	})
}

// connectRun shares admission and exclusion with scheduled and manual sync.
// Key notifications are delivered only after a successful SQLite commit.
func (engine *Engine) connectRun(ctx context.Context, scope contract.SyncScope, readOnly bool, fn func(storage.ConnectSyncTx, localSync) error) error {
	if !engine.admission.Begin() {
		return ErrDraining
	}
	defer engine.admission.End()
	if err := scope.Validate(); err != nil {
		return fmt.Errorf("%w: %v", storage.ErrInvalidArgument, err)
	}
	engine.runMu.Lock()
	if engine.running {
		engine.runMu.Unlock()
		return storage.ErrConflict
	}
	engine.running = true
	notify := engine.onServiceKeyChanged
	engine.runMu.Unlock()
	defer func() {
		engine.runMu.Lock()
		engine.running = false
		engine.runMu.Unlock()
	}()
	type keyChange struct {
		service contract.ServiceID
		key     string
	}
	var changes []keyChange
	err := engine.store.WithConnectSync(ctx, readOnly, func(tx storage.ConnectSyncTx) error {
		rows := localSync{store: tx, now: engine.now, connect: true, onServiceKeyChanged: func(id contract.ServiceID, key string) {
			changes = append(changes, keyChange{id, key})
		}}
		return fn(tx, rows)
	})
	if err == nil && notify != nil {
		for _, change := range changes {
			notify(change.service, change.key)
		}
	}
	return err
}

type connectSnapshot struct {
	base, local  Document
	firstContact map[string]bool
	counts       map[string]int
	revision     int64
}

// A sealed per-kind baseline keeps the shared ancestor and the winning
// local deletions separate. ResetConnectBaselines removes both atomically.
// No deletion is imported from the WebDAV/S3 tombstone table.
type connectKindBaseline struct {
	Document
	GroupID    string               `json:"group_id"`
	ChangeID   int64                `json:"change_id"`
	Tombstones map[string]time.Time `json:"local_tombstones,omitempty"`
}

func (s *connectSession) snapshot(ctx context.Context, scope contract.SyncScope) (connectSnapshot, error) {
	tx, cp, rows, state := s.tx, s.cp, s.rows, s.state
	snap := connectSnapshot{firstContact: map[string]bool{}}
	counts, err := tx.ChangeCounts(ctx)
	if err != nil {
		return snap, err
	}
	snap.counts = counts
	_, snap.revision = cp.progress(counts, scope)
	state.Config.Scope = scope
	base := NewDocument(state.DeviceID, cp.Revision, cp.Generated)
	kinds := inScope(scope)
	rows.changeIDs = make(map[string]int64)
	for kind := range kinds {
		data, err := tx.ConnectBaseline(ctx, kind)
		if errors.Is(err, secretstore.ErrNotFound) {
			snap.firstContact[kind] = true
			continue
		}
		if err != nil {
			return snap, err
		}
		defer clear(data)
		var part connectKindBaseline
		if json.Unmarshal(data, &part) != nil || part.Version < legacyPackageVersion || part.Version > PackageVersion || part.Entities == nil {
			return snap, storage.ErrInvalidRecord
		}
		if part.GroupID != "" && part.GroupID != cp.GroupID {
			return snap, ErrConnectGroup
		}
		rows.changeIDs[kind] = part.ChangeID
		if part.GroupID == "" {
			// Pre-isolation baselines were plain Documents under a pinned
			// checkpoint. Only their own explicit deletions are attributable.
			part.Tombstones = map[string]time.Time{}
			for id, e := range part.Entities[kind] {
				if e.Deleted {
					part.Tombstones[id] = e.UpdatedAt
				}
			}
		}
		for id, deletedAt := range part.Tombstones {
			rows.tombstones = append(rows.tombstones, storage.Tombstone{Kind: kind, SyncID: id, DeletedAt: deletedAt})
		}
		base.Entities[kind] = part.Entities[kind]
		if kind == KindService {
			base.Order = part.Order
		}
	}
	snap.base = base
	local, err := rows.localDocument(ctx, state, base, rows.now().UTC())
	if err != nil {
		return snap, err
	}
	for kind := range kinds {
		// An empty selected kind is distinct from one the sender excluded.
		if local.Entities[kind] == nil {
			local.Entities[kind] = map[string]Entity{}
		}
		for id, e := range local.Entities[kind] {
			if e.Deleted && e.UpdatedAt.Before(local.Generated.Add(-tombstoneRetention)) {
				delete(local.Entities[kind], id)
				continue
			}
			if prior, ok := base.Get(kind, id); ok && !differs(&prior, &e) && (!e.Deleted || !e.UpdatedAt.After(prior.UpdatedAt)) {
				// Imports are stamped by SQLite locally. Keep the actual
				// author's time when forwarding an unchanged entity.
				local.Put(kind, id, prior)
			}
		}
	}
	snap.local = local
	return snap, nil
}

func (s *connectSession) commit(ctx context.Context, scope contract.SyncScope, doc, shared Document, changeID int64) error {
	tx, cp := s.tx, &s.cp
	cutoff := s.rows.now().UTC().Add(-tombstoneRetention)
	cp.Revision, cp.Generated = doc.Revision, doc.Generated
	cp.Pending = nil
	for kind := range inScope(scope) {
		part := connectKindBaseline{
			Document: NewDocument(doc.DeviceID, doc.Revision, doc.Generated),
			GroupID:  cp.GroupID, ChangeID: changeID, Tombstones: map[string]time.Time{},
		}
		part.Entities[kind] = shared.Entities[kind]
		if kind == KindService {
			part.Order = shared.Order
		}
		for id, entity := range doc.Entities[kind] {
			if entity.Deleted && !entity.UpdatedAt.Before(cutoff) {
				part.Tombstones[id] = entity.UpdatedAt
			}
		}
		data, err := json.Marshal(part)
		if err != nil {
			return err
		}
		defer clear(data)
		if err := tx.PutConnectBaseline(ctx, kind, data, doc.Revision); err != nil {
			return err
		}
	}
	return cp.saveStatus(ctx, tx)
}

func (cp *connectCheckpoint) saveStatus(ctx context.Context, tx storage.ConnectSyncTx) error {
	data, err := json.Marshal(cp)
	if err != nil {
		return err
	}
	return tx.PutConnectBaseline(ctx, "status", data, cp.Revision)
}

func contentDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// Only the desktop authenticates signed packages and checks group watermarks.
func (engine *Engine) PreviewConnectDocument(ctx context.Context, groupID string, scope contract.SyncScope, docJSON []byte) (contract.ConnectSyncPreview, error) {
	var preview contract.ConnectSyncPreview
	err := engine.withGroup(ctx, groupID, scope, true, func(s *connectSession) error {
		data, err := contract.CanonicalConnectDocument(docJSON)
		if err != nil {
			return storage.ErrInvalidArgument
		}
		defer clear(data)
		plan, err := s.planConnect(ctx, scope, data)
		if err != nil {
			return err
		}
		if err := plan.checkDeletions(ctx, s.tx); err != nil {
			return err
		}
		preview = plan.preview
		return nil
	})
	return preview, err
}

func (engine *Engine) ApplyConnectDocument(ctx context.Context, req contract.ConnectSyncApplyRequest) (contract.ConnectSyncApplyResult, error) {
	var result contract.ConnectSyncApplyResult
	err := engine.withGroup(ctx, req.GroupID, req.Scope, false, func(s *connectSession) error {
		data, err := contract.CanonicalConnectDocument(req.DocumentJSON)
		if err != nil {
			return storage.ErrInvalidArgument
		}
		defer clear(data)
		if req.ExpectedDigest != contentDigest(data) {
			return ErrConnectDigest
		}
		if strings.TrimSpace(req.SourceTag) == "" || len(req.SourceTag) > 256 || req.RemoteRevision < 1 || req.ConfirmationMode && req.ExpectedApprovalDigest == "" {
			return storage.ErrInvalidArgument
		}
		cp := &s.cp
		// A lost response must not acknowledge edits made since the first
		// commit or re-run deletion checks against a newly connected account.
		if cp.LastDigest == req.ExpectedDigest && cp.LastScope == req.Scope && cp.SourceTag == req.SourceTag {
			if cp.LastAppliedRevision != req.RemoteRevision {
				return ErrConnectDigest
			}
			result = contract.ConnectSyncApplyResult{Applied: true, LocalRevision: cp.Revision, RemoteRevision: req.RemoteRevision, Conflicts: []contract.SyncConflictNotice{}}
			return nil
		}
		plan, err := s.planConnect(ctx, req.Scope, data)
		if err != nil {
			return err
		}
		if plan.remote.Revision != req.RemoteRevision {
			return ErrConnectDigest
		}
		if req.ExpectedApprovalDigest != "" && req.ExpectedApprovalDigest != plan.preview.ApprovalDigest {
			return ErrApprovalStale
		}
		if err := plan.checkDeletions(ctx, s.tx); err != nil {
			return err
		}
		if err := s.rows.apply(ctx, plan.local, plan.merged, plan.scope); err != nil {
			return err
		}
		now := engine.now().UTC()
		cp.Scope = req.Scope
		cp.LastAppliedRevision, cp.LastAppliedAt, cp.SourceTag = req.RemoteRevision, &now, req.SourceTag
		cp.LastDigest, cp.LastScope = req.ExpectedDigest, req.Scope
		cp.Counted = make(map[string]int)
		applied := inScope(plan.scope)
		for kind := range inScope(plan.enabled) {
			if !applied[kind] {
				if plan.counts[kind] > cp.Through[kind] {
					cp.Counted[kind] = plan.counts[kind]
				}
				continue
			}
			cp.Through[kind] = plan.counts[kind]
			if n := divergence(plan.remote, plan.merged, kind); n > 0 {
				cp.Unpushed[kind] = n
			} else {
				delete(cp.Unpushed, kind)
			}
		}
		// A pull shares only what the sender published. Local winners must
		// remain publishable, including changes no longer present in the log.
		if err := s.commit(ctx, plan.scope, plan.merged, plan.remote, s.tx.ChangeLogHead()); err != nil {
			return err
		}
		result = contract.ConnectSyncApplyResult{Applied: true, LocalRevision: cp.Revision, RemoteRevision: req.RemoteRevision, Summary: plan.preview.Summary, Conflicts: plan.preview.Conflicts}
		return nil
	})
	if err != nil {
		return contract.ConnectSyncApplyResult{}, err
	}
	return result, nil
}
