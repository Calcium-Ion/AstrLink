package sync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"math"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/storage"
)

type exportReceipt struct {
	ExportID      string
	Revision      int64
	Scope         contract.SyncScope
	ContentDigest string
}

// No document or secret is staged while publication is in flight.
type pendingExport struct {
	exportReceipt
	ChangeID  int64
	Generated time.Time
	Through   map[string]int
	// First publication can include imported entities with no local writes.
	Unlogged map[string]int `json:",omitempty"`
}

// A legacy scheduler may have cleared the delete event already. Preserve
// the deletion of a known ancestor for peers that no longer have a base.
func (snap connectSnapshot) exportDocument(revision int64, generated time.Time) Document {
	doc := snap.local
	doc.Entities = maps.Clone(doc.Entities)
	doc.Revision, doc.Generated = revision, generated
	for kind, entities := range snap.base.Entities {
		var copied bool
		for id, e := range entities {
			if _, ok := doc.Get(kind, id); ok || e.Deleted {
				continue
			}
			if !copied {
				doc.Entities[kind] = maps.Clone(doc.Entities[kind])
				copied = true
			}
			doc.Put(kind, id, Entity{Deleted: true, UpdatedAt: generated})
		}
	}
	return doc
}

// ExportForConnect prepares a publication. Only AckExportForConnect moves
// the shared ancestor. A later prepare can supersede a failed upload.
func (engine *Engine) ExportForConnect(ctx context.Context, groupID string, scope contract.SyncScope) (contract.ConnectSyncExport, error) {
	var result contract.ConnectSyncExport
	err := engine.withGroup(ctx, groupID, scope, false, func(s *connectSession) error {
		snap, err := s.snapshot(ctx, scope)
		if err != nil {
			return err
		}
		cp := &s.cp
		prior := cp.Pending
		revision, generated := snap.revision, snap.local.Generated
		if revision == cp.Revision {
			if revision == 0 || scope != cp.Scope || connectDiff(snap.base, snap.local) != (contract.ConnectSyncDiffSummary{}) {
				if revision == math.MaxInt64 {
					return storage.ErrConflict
				}
				revision++
			} else {
				generated = cp.Generated
			}
		}
		if prior != nil && prior.Scope == scope && prior.Revision == revision {
			generated = prior.Generated
		}
		doc := snap.exportDocument(revision, generated)
		data, err := doc.Encode()
		if err != nil {
			return err
		}
		digest := contentDigest(data)
		if prior == nil || prior.ContentDigest != digest || prior.Scope != scope {
			if prior != nil && revision <= prior.Revision {
				if prior.Revision == math.MaxInt64 {
					return storage.ErrConflict
				}
				revision = prior.Revision + 1
				generated = snap.local.Generated
				// Refresh synthetic deletion times for a superseding receipt.
				doc = snap.exportDocument(revision, generated)
				clear(data)
				data, err = doc.Encode()
				if err != nil {
					return err
				}
				digest = contentDigest(data)
			}
			var id [16]byte
			rand.Read(id[:])
			through := make(map[string]int)
			unlogged := make(map[string]int)
			for kind := range inScope(scope) {
				through[kind] = snap.counts[kind]
				// Count at least one change per first-publication entity,
				// without counting the same local writes twice.
				if n := len(doc.Entities[kind]) - through[kind]; cp.Revision == 0 && n > 0 {
					unlogged[kind] = n
				}
			}
			cp.Pending = &pendingExport{
				exportReceipt: exportReceipt{hex.EncodeToString(id[:]), revision, scope, digest},
				ChangeID:      s.tx.ChangeLogHead(),
				Generated:     generated,
				Through:       through,
				Unlogged:      unlogged,
			}
			if err := cp.saveStatus(ctx, s.tx); err != nil {
				return err
			}
		}
		pending, _ := cp.progress(snap.counts, scope)
		result = contract.ConnectSyncExport{GroupID: groupID, ExportID: cp.Pending.ExportID, Revision: revision, DocumentJSON: data, ContentDigest: digest, Scope: scope, PendingChanges: pending}
		return nil
	})
	if err != nil {
		return contract.ConnectSyncExport{}, err
	}
	return result, nil
}

func (engine *Engine) AckExportForConnect(ctx context.Context, req contract.ConnectSyncAckRequest) error {
	return engine.withGroup(ctx, req.GroupID, req.Scope, false, func(s *connectSession) error {
		receipt := exportReceipt{req.ExportID, req.Revision, req.Scope, req.ContentDigest}
		cp := &s.cp
		if cp.LastAck != nil && *cp.LastAck == receipt {
			return nil
		}
		pending := cp.Pending
		if pending == nil || pending.exportReceipt != receipt {
			return ErrExportStale
		}
		var data []byte
		var err error
		if len(req.DocumentJSON) > 0 {
			data, err = contract.CanonicalConnectDocument(req.DocumentJSON)
			if err != nil {
				return storage.ErrInvalidArgument
			}
		} else {
			// A receipt alone suffices while the exact document is reproducible.
			// If edits intervened, require the host to echo the published bytes.
			snap, errSnapshot := s.snapshot(ctx, req.Scope)
			if errSnapshot != nil {
				return errSnapshot
			}
			doc := snap.exportDocument(req.Revision, pending.Generated)
			data, err = doc.Encode()
			if err != nil {
				return err
			}
		}
		defer clear(data)
		if contentDigest(data) != pending.ContentDigest {
			return ErrExportStale
		}
		doc, err := Decode(data)
		if err != nil || doc.Revision != pending.Revision || doc.DeviceID != s.state.DeviceID {
			return ErrConnectDigest
		}
		for kind := range inScope(req.Scope) {
			cp.Through[kind] = pending.Through[kind]
			delete(cp.Counted, kind)
			delete(cp.Unpushed, kind)
		}
		cp.Scope = req.Scope
		cp.LastAck = &receipt
		return s.commit(ctx, req.Scope, doc, doc, pending.ChangeID)
	})
}
