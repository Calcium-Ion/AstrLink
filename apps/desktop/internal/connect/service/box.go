package service

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"reflect"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

// Box objects consist exclusively of signed ciphertexts. A migration beacon
// replaces the entire object and uses W1's separate, larger history budget.
type boxObject struct {
	Package *connect.SyncPackage  `json:"package,omitempty"`
	Intents []connect.SyncPackage `json:"intents,omitempty"`
}

type mailbox struct {
	id, read, write string
	generation      uint64
}

func (mailbox) String() string   { return "[redacted]" }
func (mailbox) GoString() string { return "[redacted]" }
func encode(b []byte) string     { return base64.RawURLEncoding.EncodeToString(b) }
func boxFor(state store.State) (mailbox, error) {
	defer state.GroupKeys.Clear()
	m := state.Manifest
	r, err := crypto.DeriveReadBoxSecrets(state.GroupKey, m.GroupID, m.KeyGen)
	defer r.Clear()
	if err != nil {
		return mailbox{}, err
	}
	box := mailbox{id: r.MailboxID, read: encode(r.ReadToken[:]), generation: m.Generation}
	if state.GroupKeys.Valid(connect.Primary) {
		token, err := crypto.DeriveWriteToken(state.GroupWriteSecret, m.GroupID, m.KeyGen)
		defer clear(token[:])
		if err != nil {
			return mailbox{}, err
		}
		box.write = encode(token[:])
	}
	return box, nil
}

func (n *network) getBox(ctx context.Context, b mailbox, etag string) (relayclient.Object, error) {
	var o relayclient.Object
	err := n.manager.RelayWork(ctx, func(ctx context.Context) error {
		var e error
		o, e = n.box.Get(ctx, b.id, b.read, etag)
		return e
	})
	return o, err
}

func (n *network) putBox(ctx context.Context, b mailbox, etag string, payload any) error {
	_, err := n.putObject(ctx, b, etag, payload)
	return err
}

// Only a standalone snapshot can use its PUT tag for the next poll. An
// envelope may contain other primaries' intents we have yet to process.
func (n *network) putObject(ctx context.Context, b mailbox, etag string, payload any) (string, error) {
	if b.write == "" {
		return "", connect.NotAllowed
	}
	// Keep ordinary sync objects byte-identical to Mesh packages.
	o, ok := payload.(boxObject)
	snapshot := ok && len(o.Intents) == 0 && o.Package != nil
	if snapshot {
		if o.Package.Header.MailboxID != b.id {
			return "", connect.StaleGeneration
		}
		payload = o.Package
	}
	body, err := connect.CanonicalJSON(payload)
	defer clear(body)
	if err != nil || len(body) > connect.MaxBoxBytes {
		return "", relayclient.ErrTooLarge
	}
	opts := relayclient.PutOptions{IfMatch: etag}
	if etag == "" {
		opts.ReadTokenHash = relayclient.ReadTokenHash(b.read)
	}
	var tag string
	err = n.manager.RelayWork(ctx, func(ctx context.Context) error {
		var e error
		tag, e = n.box.Put(ctx, b.id, b.write, body, opts)
		return e
	})
	if err != nil || !snapshot {
		return "", err
	}
	// The CAS confirms an empty intent list. Another primary may have
	// canceled a queued update since our last poll. Apply the deletion
	// before a cached PUT tag can turn the next GET into a 304.
	n.reconcileIntents(nil)
	return tag, nil
}

// The caller holds change across PUT, the local commit and the Core receipt.
// A failed acknowledgement must still be retried by reading the full object.
// Keep the writer's tag on this network only. A new endpoint or cold start
// must recover the actual ciphertext before a primary can serve Mesh pulls.
func (n *network) ackUpload(ctx context.Context, tag string, generation uint64) error {
	n.lastBoxID, n.lastETag = "", ""
	if err := n.ackLocked(ctx, *n.latest, n.export); err != nil {
		return err
	}
	if tag != "" {
		n.lastBoxID, n.lastETag, n.lastBoxGen = n.latest.Header.MailboxID, tag, generation
	}
	return nil
}

func decodeBox(body []byte) (boxObject, error) {
	var o boxObject
	if connect.DecodeBoxStrict(body, &o) != nil {
		var p connect.SyncPackage
		if connect.DecodeBoxStrict(body, &p) != nil {
			return boxObject{}, connect.InvalidFrame
		}
		o = boxObject{Package: &p}
	}
	if len(o.Intents) > group.MaxMembers {
		return boxObject{}, connect.InvalidFrame
	}
	if o.Package != nil && connect.SyncPushRequest(*o.Package).Validate() != nil {
		return boxObject{}, connect.InvalidFrame
	}
	return o, nil
}

// The caller serializes rotations. Commit the CAS result under change, then
// release it before waiting for peer acknowledgements on the old sessions.
func (n *network) upload(ctx context.Context) error {
	n.change.Lock()
	confirmed, err := n.flushRekeys(ctx)
	n.change.Unlock()
	if confirmed != nil {
		n.pendingMerge.confirmed = confirmed
		n.sendConfirmedMerge()
	}
	return err
}

func (n *network) flushRekeys(ctx context.Context) (*group.RekeyBeacon, error) {
	pending, err := n.host.PendingRekeys(ctx)
	defer clear(pending)
	if err != nil {
		return nil, err
	}
	var first error
	var confirmed *group.RekeyBeacon
	for _, row := range pending {
		if ctx.Err() != nil {
			return confirmed, ctx.Err()
		}
		winner, err := n.uploadOne(ctx, row)
		clear(row.WriteToken[:])
		waiting := n.pendingMerge != nil && n.pendingMerge.target == row.KeyGen
		if err == nil && winner != nil {
			err = n.host.AdoptPublishedRekey(ctx, row.Beacon, *winner)
			if err == nil {
				// Old sessions can still carry the winner. Any session on
				// the superseded key must be retired, even at the same KeyGen.
				if waiting {
					n.manager.Invalidate(n.pendingMerge.from, winner.Manifest.Revoked)
				} else {
					n.manager.DropAll()
				}
				n.lastBoxID, n.lastETag = "", ""
				n.resetGroup(winner.Manifest, true)
				n.signal()
			}
		} else if err == nil {
			err = n.host.MarkRekeyUploaded(ctx, row.KeyGen)
			winner = &row.Beacon
		}
		if errors.Is(err, group.ErrForkDetected) {
			n.pauseFork()
			return nil, err
		}
		if err == nil && waiting {
			peer, e := winner.ForPeer()
			if e != nil {
				return nil, e
			}
			confirmed = &peer
		}
		if first == nil {
			first = err
		}
	}
	return confirmed, first
}

// A rekey permanently retires its source mailbox. The write token also
// permits GET. Inspect the object bound to each ETag, including after the
// last failed PUT, so a retry can never replace another issuer's beacon.
func (n *network) uploadOne(ctx context.Context, row store.PendingRekey) (*group.RekeyBeacon, error) {
	token := encode(row.WriteToken[:])
	clear(row.WriteToken[:])
	body, err := connect.CanonicalJSON(row.Beacon)
	if err != nil {
		return nil, err
	}
	var winner *group.RekeyBeacon
	err = n.manager.RelayWork(ctx, func(ctx context.Context) error {
		for attempts := 0; ; attempts++ {
			obj, err := n.box.Get(ctx, row.MailboxID, token, "")
			opts := relayclient.PutOptions{IfMatch: obj.ETag}
			if errors.Is(err, relayclient.ErrNotFound) && row.ReadTokenHash != "" {
				opts = relayclient.PutOptions{ReadTokenHash: row.ReadTokenHash}
			} else if err != nil {
				return err
			} else if _, err := decodeBox(obj.Body); err != nil {
				var existing group.RekeyBeacon
				if connect.DecodeBoxStrict(obj.Body, &existing) != nil {
					return connect.InvalidFrame
				}
				if !reflect.DeepEqual(existing, row.Beacon) {
					winner = &existing
				}
				return nil
			}
			if attempts == 3 {
				return relayclient.ErrConflict
			}
			_, err = n.box.Put(ctx, row.MailboxID, token, body, opts)
			if !errors.Is(err, relayclient.ErrConflict) {
				return err
			}
		}
	})
	return winner, err
}

func (n *network) poll(ctx context.Context) error {
	n.rotation.Lock()
	defer n.rotation.Unlock()
	return n.pollLocked(ctx)
}

func (n *network) pollLocked(ctx context.Context) error {
	if n.forked.Load() {
		return group.ErrForkDetected
	}
	if n.revoked.Load() {
		return connect.Revoked
	}
	if n.box == nil {
		return connect.NotAllowed
	}
	var uploadErr error
	retries := 0
	for i := range 32 {
		if i == 0 || n.pendingMerge != nil {
			uploadErr = n.upload(ctx)
			if errors.Is(uploadErr, group.ErrForkDetected) || errors.Is(uploadErr, connect.InvalidFrame) ||
				errors.Is(uploadErr, connect.VerifyFailed) || n.pendingMerge != nil {
				return uploadErr
			}
		}
		n.change.Lock()
		repoll, err := n.pollCurrent(ctx)
		n.change.Unlock()
		n.sendConfirmedMerge()
		if errors.Is(err, relayclient.ErrConflict) && retries < 3 {
			retries++
			continue
		}
		if err != nil {
			return err
		}
		if !repoll {
			return uploadErr
		}
	}
	return connect.StaleGeneration
}

func (n *network) pollCurrent(ctx context.Context) (bool, error) {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil || state.Manifest.Generation == 0 {
		return false, err
	}
	return n.pollOne(ctx, state)
}

func (n *network) pollOne(ctx context.Context, state store.State) (bool, error) {
	defer state.GroupKeys.Clear()
	b, err := boxFor(state)
	if err != nil {
		return false, err
	}
	etag := ""
	// A same-key membership change can make a previously opaque intent
	// verifiable without changing the mailbox ID or its contents.
	if n.lastBoxID == b.id && n.lastBoxGen == b.generation {
		etag = n.lastETag
	}
	obj, err := n.getBox(ctx, b, etag)
	if errors.Is(err, relayclient.ErrNotModified) {
		return false, nil
	}
	n.lastBoxID = ""
	n.lastETag = ""
	if errors.Is(err, relayclient.ErrNotFound) {
		if b.write == "" {
			return false, nil
		}
		if n.cfg.Sync != nil {
			if !n.auto.Load() {
				return false, nil
			}
			if n.latest != nil && n.latest.Header.KeyGen == state.Manifest.KeyGen {
				return false, n.repairSnapshot(ctx, b, "", nil)
			}
			if !n.allowAutomaticExport(ctx, state) {
				return false, nil
			}
			_, err = n.publish(ctx, state)
			return false, err
		}
		return false, n.putBox(ctx, b, "", boxObject{})
	}
	if err != nil {
		return false, err
	}
	o, err := decodeBox(obj.Body)
	if err != nil {
		var beacon group.RekeyBeacon
		if connect.DecodeBoxStrict(obj.Body, &beacon) != nil {
			return false, connect.InvalidFrame
		}
		if err := n.host.ApplyRekey(ctx, beacon); err != nil {
			if errors.Is(err, store.ErrRekeyConflict) {
				n.pauseFork()
				return false, err
			}
			if errors.Is(err, group.ErrForkDetected) && beacon.Manifest.Generation == state.Manifest.Generation && beacon.Manifest.KeyGen == state.Manifest.KeyGen+1 {
				return n.mailboxFork(ctx, beacon)
			}
			// Stop the retired installation only when the signed chain actually
			// removes this local member. A relay cannot authenticate a revocation.
			if errors.Is(err, connect.Revoked) && signedRemoval(state, beacon) {
				n.revoked.Store(true)
				n.notify()
				n.cancel()
			}
			return false, err
		}
		n.changed(beacon.Manifest)
		return true, nil
	}
	// A target can wake up and read its intent before a session exists.
	// Prune canceled and completed intents even when sync is disabled or
	// stalled. Only a target reply retires the durable cancellation.
	// Re-read after CAS to use the new ETag.
	if b.write != "" && len(o.Intents) > 0 {
		keep := n.pruneIntents(state, o.Intents, nil)
		if len(keep) != len(o.Intents) {
			o.Intents = keep
			return true, n.putBox(ctx, b, obj.ETag, o)
		}
	}
	var repairRevision uint64
	cacheETag := true
	if p := o.Package; p != nil && n.cfg.Sync != nil {
		h := p.Header
		if h.MailboxID != b.id || h.KeyGen != state.Manifest.KeyGen {
			return false, connect.VerifyFailed
		}
		switch current := n.currentRevision(h.KeyGen); {
		case h.SyncRevision > current:
			origin := store.SyncOrigin{FromBox: true}
			// Re-read mailboxes with intents after restart to recover delivery state.
			if len(o.Intents) == 0 && obj.ETag != "" && b.write == "" {
				origin.CacheTag = n.tagPrefix(b.generation) + obj.ETag
			}
			if err := n.stagePackage(ctx, *p, origin); err != nil {
				return false, err
			}
		case h.SyncRevision == current:
			// A deferred sibling must be revisited when the automatic
			// schedule changes, even if the mailbox itself is unchanged.
			cacheETag, err = n.equalRevision(ctx, *p, true)
			if err != nil {
				return false, err
			}
			if n.currentRevision(h.KeyGen) > h.SyncRevision {
				// A sibling merge published a successor. Its CAS may have
				// seen newer intents than this GET.
				return true, nil
			}
		default:
			// A primary can have published newer Mesh state while relay was
			// disabled. Never import an older document. Its independent signed
			// intents still need processing before we repair the mailbox.
			if b.write == "" {
				return false, connect.StaleRevision
			}
			repairRevision = current
		}
	}
	if repairRevision == 0 && cacheETag {
		n.lastBoxID, n.lastETag, n.lastBoxGen = b.id, obj.ETag, b.generation
	}
	if b.write != "" {
		n.restoreIntents(state, o.Intents)
	}
	for _, p := range o.Intents {
		if !n.consumeIntent(ctx, state, p) {
			n.lastETag = ""
		}
	}
	if repairRevision != 0 && n.auto.Load() {
		if n.latest == nil || n.latest.Header.KeyGen != state.Manifest.KeyGen || n.latest.Header.SyncRevision != repairRevision {
			// After restart only the authenticated watermark survives. Export
			// a fresh successor through the usual CAS and Core receipt path.
			if !n.allowAutomaticExport(ctx, state) {
				return false, nil
			}
			_, err := n.publish(ctx, state)
			return false, err
		}
		// Compare against exactly the object we inspected. A conflict restarts
		// pollOne, so a concurrent intent or newer primary publication wins.
		return false, n.repairSnapshot(ctx, b, obj.ETag, n.pruneIntents(state, o.Intents, nil))
	}
	return false, nil
}

func (n *network) repairSnapshot(ctx context.Context, b mailbox, etag string, intents []connect.SyncPackage) error {
	tag, err := n.putObject(ctx, b, etag, boxObject{Package: n.latest, Intents: intents})
	if err != nil {
		return err
	}
	n.Service.mu.Lock()
	n.recordBoxLocked(*n.latest)
	n.Service.mu.Unlock()
	n.notify()
	return n.ackUpload(ctx, tag, b.generation)
}

// Re-read before CAS to preserve intents from other primaries. An unmerged
// newer package or a beacon always wins over the pending write.
func (n *network) writeSnapshot(ctx context.Context, state store.State, p connect.SyncPackage, merged [32]byte) (string, error) {
	defer state.GroupKeys.Clear()
	b, err := boxFor(state)
	if err != nil {
		return "", err
	}
	if p.Header.KeyGen != state.Manifest.KeyGen || p.Header.MailboxID != b.id {
		return "", connect.StaleGeneration
	}
	obj, err := n.getBox(ctx, b, "")
	var o boxObject
	if err == nil {
		o, err = decodeBox(obj.Body)
		if err != nil {
			return "", err
		}
		if o.Package != nil {
			prev := o.Package
			if prev.Header.KeyGen != p.Header.KeyGen || prev.Header.MailboxID != p.Header.MailboxID || prev.Header.SyncRevision >= p.Header.SyncRevision {
				return "", relayclient.ErrConflict
			}
			if prev.Header.SyncRevision+1 == p.Header.SyncRevision && sha256.Sum256(prev.Sealed) != merged && (n.latest == nil || sha256.Sum256(prev.Sealed) != sha256.Sum256(n.latest.Sealed)) {
				return "", relayclient.ErrConflict
			}
		}
	} else if !errors.Is(err, relayclient.ErrNotFound) {
		return "", err
	}
	o.Package = &p
	o.Intents = n.pruneIntents(state, o.Intents, nil)
	return n.putObject(ctx, b, obj.ETag, o)
}

// Retry a failed mailbox deletion on the next poll or CAS. Match the
// operation as well as the peer so a later update is never removed.
func (n *network) retiredIntent(q intent) bool {
	n.Service.mu.RLock()
	defer n.Service.mu.RUnlock()
	p := n.peers[q.DeviceID]
	return n.cancellations[q.DeviceID] == q.OperationID ||
		p.UpdateOperationID == q.OperationID && terminalUpdate(p.UpdateState)
}

// A primary can read the mailbox before it has learned a new member.
// Preserve opaque entries verbatim, even when rewriting another intent.
func (n *network) pruneIntents(state store.State, list []connect.SyncPackage, remove func(intent, string) bool) []connect.SyncPackage {
	defer state.GroupKeys.Clear()
	now := n.cfg.Clock.Now()
	keep := list[:0]
	for _, p := range list {
		q, verified := n.verifyIntent(state, p)
		if verified && q.Expires <= now.Unix() {
			continue
		}
		if verified && q.valid(now) {
			if n.retiredIntent(q) || remove != nil && remove(q, p.Signature.SignerDeviceID) {
				continue
			}
		}
		keep = append(keep, p)
	}
	return keep
}

func intentKey(state store.State) ([32]byte, error) {
	defer state.GroupKeys.Clear()
	key, err := hkdf.Key(sha256.New, state.GroupKey[:], []byte(state.Manifest.GroupID), "astrlink/connect-update-intent/v1", 32)
	defer clear(key)
	if err != nil {
		return [32]byte{}, connect.VerifyFailed
	}
	return [32]byte(key), nil
}

func sealIntent(state store.State, q intent) (connect.SyncPackage, error) {
	defer state.GroupKeys.Clear()
	var p connect.SyncPackage
	b, err := boxFor(state)
	if err != nil || b.write == "" {
		return p, connect.NotAllowed
	}
	h := crypto.SyncHeader{SuiteVersion: connect.SuiteVersion, MailboxID: b.id, KeyGen: state.Manifest.KeyGen, SyncRevision: uint64(q.Expires)}
	k, err := intentKey(state)
	defer clear(k[:])
	if err != nil {
		return p, err
	}
	data, err := connect.CanonicalJSON(q)
	defer clear(data)
	if err != nil {
		return p, err
	}
	p.Sealed, err = crypto.SealSyncPackage(k, &h, data)
	if err != nil {
		return p, err
	}
	p.Header = connect.SyncHeader(h)
	p.Signature, err = crypto.SignSyncPackage(state.Device.Identity, h, p.Sealed)
	return p, err
}

func (n *network) openIntent(state store.State, p connect.SyncPackage) (intent, bool) {
	defer state.GroupKeys.Clear()
	q, verified := n.verifyIntent(state, p)
	return q, verified && q.valid(n.cfg.Clock.Now())
}

// Authenticate the signed expiration before deciding whether to prune it.
// Delivery and restoration also require a live intent via openIntent.
func (n *network) verifyIntent(state store.State, p connect.SyncPackage) (intent, bool) {
	defer state.GroupKeys.Clear()
	signer, err := state.Manifest.Member(p.Signature.SignerDeviceID)
	if err != nil || signer.Role != connect.Primary || connect.SyncPushRequest(p).Validate() != nil ||
		crypto.VerifySyncPackage(signer.Identity, crypto.SyncHeader(p.Header), p.Sealed, p.Signature) != nil {
		return intent{}, false
	}
	q, ok := decryptIntent(state, p)
	if !ok {
		return intent{}, false
	}
	_, err = state.Manifest.Member(q.DeviceID)
	return q, err == nil
}

// Group authentication alone can identify a conflicting target. Acting on
// the request or removing it also requires the primary's signature above.
func decryptIntent(state store.State, p connect.SyncPackage) (intent, bool) {
	defer state.GroupKeys.Clear()
	var q intent
	b, err := boxFor(state)
	h := crypto.SyncHeader(p.Header)
	if err != nil || h.KeyGen != state.Manifest.KeyGen || h.MailboxID != b.id {
		return q, false
	}
	k, err := intentKey(state)
	defer clear(k[:])
	if err != nil {
		return q, false
	}
	data, err := crypto.OpenSyncPackage(k, h, p.Sealed)
	defer clear(data)
	if err != nil || connect.DecodeStrict(data, &q) != nil || q.Expires <= 0 || uint64(q.Expires) != h.SyncRevision {
		return intent{}, false
	}
	return q, true
}

func (n *network) restoreIntents(state store.State, list []connect.SyncPackage) {
	defer state.GroupKeys.Clear()
	local := state.Device.Identity.DeviceID()
	visible := make(map[string]intent)
	for _, p := range list {
		q, ok := n.openIntent(state, p)
		if !ok || q.DeviceID == local {
			continue
		}
		q.owner = p.Signature.SignerDeviceID
		q.inBox = true
		visible[q.DeviceID] = q
	}
	n.reconcileIntents(visible)
}

func (n *network) reconcileIntents(visible map[string]intent) {
	n.Service.mu.Lock()
	defer n.Service.mu.Unlock()
	// Absence from the mailbox only cancels an intent that was there.
	// A local Mesh queue survives enabling the mailbox for the first time.
	for id, q := range n.queue {
		if _, ok := visible[id]; !ok && q.inBox {
			delete(n.queue, id)
		}
	}
	for id, q := range visible {
		if n.cancellations[id] == q.OperationID {
			continue
		}
		if !q.Active {
			n.queue[id] = q
			continue
		}
		delete(n.queue, id)
		peer := n.peers[id]
		if peer.UpdateOperationID != q.OperationID {
			peer.UpdateOperationID = q.OperationID
			peer.UpdateTarget = q.Target
			peer.UpdateState = connect.OperationPending
			peer.updateObserved = false
			n.peers[id] = peer
		}
	}
	n.notify()
}

func (n *network) writeIntent(ctx context.Context, q intent, remove bool) error {
	n.change.Lock()
	defer n.change.Unlock()
	return n.writeIntentLocked(ctx, q, remove)
}

func (n *network) writeIntentLocked(ctx context.Context, q intent, remove bool) error {
	if remove {
		// Even a failed deletion changes which intents are locally valid.
		// A 304 on the next poll would hide the still-published intent.
		n.lastETag = ""
	}
	for range 4 {
		err := n.casIntent(ctx, q, remove)
		if !errors.Is(err, relayclient.ErrConflict) {
			return err
		}
	}
	return relayclient.ErrConflict
}

func (n *network) casIntent(ctx context.Context, q intent, remove bool) error {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	b, err := boxFor(state)
	if err != nil || b.write == "" {
		return connect.NotAllowed
	}
	obj, err := n.getBox(ctx, b, "")
	var o boxObject
	if err == nil {
		o, err = decodeBox(obj.Body)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, relayclient.ErrNotFound) {
		return err
	}
	keep := n.pruneIntents(state, o.Intents, func(old intent, owner string) bool {
		return old.DeviceID == q.DeviceID && (old.OperationID == q.OperationID || !remove && owner == n.localID)
	})
	if remove && len(keep) == len(o.Intents) {
		return nil
	}
	if !remove {
		// A new primary may have published before its membership reached us.
		// Recheck all preserved requests on every CAS attempt, even when
		// the signer is still unknown. Never trust an unverified owner ID.
		now := n.cfg.Clock.Now()
		for _, p := range keep {
			old, ok := decryptIntent(state, p)
			if ok && old.DeviceID == q.DeviceID && old.OperationID != q.OperationID && old.valid(now) && !n.retiredIntent(old) {
				return connect.Busy
			}
		}
		p, err := sealIntent(state, q)
		if err != nil {
			return err
		}
		keep = append(keep, p)
	}
	if len(keep) > group.MaxMembers {
		return connect.Busy
	}
	o.Intents = keep
	return n.putBox(ctx, b, obj.ETag, o)
}

func signedRemoval(state store.State, b group.RekeyBeacon) bool {
	defer state.GroupKeys.Clear()
	m := state.Manifest
	if b.Manifest.KeyGen != m.KeyGen+1 {
		return false
	}
	for _, next := range b.Chain {
		if next.Generation <= m.Generation {
			continue
		}
		if m.VerifyNext(next) != nil {
			return false
		}
		m = next
	}
	if m.VerifyNext(b.Manifest) != nil {
		return false
	}
	_, err := b.Manifest.Member(state.Device.Identity.DeviceID())
	return err == connect.Revoked
}
