package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type SyncTriggerResult struct {
	DeviceID string `json:"device_id"`
	Revision uint64 `json:"revision"`
	Pending  bool   `json:"pending"`
}

// Multiple primaries can retry interleaved documents at new revisions.
// Keep a bounded history of event identities without retaining plaintext.
type syncEvent struct {
	digest [sha256.Size]byte
	kind   store.EventKind
}

type syncActivity struct {
	recent [32]syncEvent
	next   int
}

// Called under change. This only suppresses duplicate activity entries.
func (n *network) recordSync(kind store.EventKind, digest [sha256.Size]byte) {
	a := &n.syncActivity
	event := syncEvent{digest: digest, kind: kind}
	if slices.Contains(a.recent[:], event) {
		return
	}
	a.recent[a.next] = event
	a.next = (a.next + 1) % len(a.recent)
	n.recordActivity(n.host, kind)
}

type pendingExport struct {
	receipt SyncExport
	header  connect.SyncHeader
	sealed  [32]byte
	acked   bool // guarded by change, shared by all deliveries of this package
}

// The Core baseline follows actual publication. A locally staged Mesh
// package may never make it to a peer, or may be superseded before it does.
func (n *network) ackPublished(ctx context.Context, p connect.SyncPackage, export *pendingExport) error {
	n.change.Lock()
	defer n.change.Unlock()
	if export == nil {
		export = n.export
	}
	return n.ackLocked(ctx, p, export)
}

func (n *network) ackLocked(ctx context.Context, p connect.SyncPackage, e *pendingExport) error {
	if e == nil || e.acked || e.header != p.Header || e.sealed != sha256.Sum256(p.Sealed) {
		return nil
	}
	// Open only this locally signed publication, even if the applied
	// watermark advanced during fan-out. No plaintext lives in the receipt
	// and acknowledging an export never stages or applies a replay.
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	if state.Manifest.KeyGen != e.header.KeyGen || state.Manifest.GroupID != e.receipt.GroupID {
		return connect.StaleGeneration
	}
	h := crypto.SyncHeader(e.header)
	box, err := crypto.DeriveReadBoxSecrets(state.GroupKey, e.receipt.GroupID, h.KeyGen)
	defer box.Clear()
	if err != nil || box.MailboxID != h.MailboxID || crypto.VerifySyncPackage(state.Device.Identity.Public(), h, p.Sealed, p.Signature) != nil {
		return connect.VerifyFailed
	}
	doc, err := crypto.OpenSyncPackage(box.SyncPayloadKey, h, p.Sealed)
	defer clear(doc)
	if err != nil {
		return connect.VerifyFailed
	}
	out := e.receipt
	out.DocumentJSON = doc
	// Core accepts only its current pending baseline. A newer local export
	// or merge can legitimately supersede this receipt before its reply.
	if err := n.cfg.Sync.AckExport(ctx, out); err != nil {
		if !errors.Is(err, connect.StaleRevision) || n.currentRevision(h.KeyGen) <= h.SyncRevision {
			return connect.VerifyFailed
		}
	} else if out.PendingChanges > 0 {
		// Only the first acknowledgement advances the local baseline.
		n.recordSync(store.SyncApplied, sha256.Sum256(doc))
	}
	e.acked = true
	if n.export == e {
		n.export = nil
	}
	return nil
}

type pendingProposal struct {
	ciphertext *connect.SyncPackage
	fromBox    bool
	SyncProposal
	header crypto.SyncHeader
	digest [32]byte
	scope  connect.SyncScope
}

func (s *Service) currentRevision(gen uint64) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.keyGen == gen {
		return s.revision
	}
	return 0
}

// Coalesce events without blocking registration or an inbound RPC on a
// download. A nil channel disables hints when there is no mailbox.
func (n *network) hintPoll() {
	select {
	case n.pollHints <- struct{}{}:
	default:
	}
}

func (n *network) pollFallback() {
	for n.cfg.Clock.Wait(n.ctx, n.cfg.BoxPollInterval) == nil && n.ctx.Err() == nil {
		n.hintPoll()
	}
}

func (n *network) pollOnHint() {
	for {
		select {
		case <-n.ctx.Done():
			return
		case <-n.pollHints:
			if errors.Is(n.poll(n.ctx), store.ErrKeystoreLocked) {
				n.pauseLockedVault()
			}
		}
	}
}

func (n *network) head(ctx context.Context, requester, mode string) (connect.SyncHeadResponse, error) {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return connect.SyncHeadResponse{}, err
	}
	m := state.Manifest
	b, err := crypto.DeriveReadBoxSecrets(state.GroupKey, m.GroupID, m.KeyGen)
	defer b.Clear()
	if err != nil {
		return connect.SyncHeadResponse{}, err
	}
	enabled := n.box != nil && n.pollHints != nil && n.cfg.Sync != nil
	if enabled && mode != connect.MailboxStatus && requester != "" {
		if peer, e := m.Member(requester); e == nil && peer.Role == connect.Primary {
			n.hintPoll()
		}
	}
	head := connect.SyncHeadResponse{
		SyncHeader: connect.SyncHeader{SuiteVersion: connect.SuiteVersion, KeyGen: m.KeyGen, MailboxID: b.MailboxID},
		BoxEnabled: enabled && mode != "",
	}
	n.Service.mu.RLock()
	defer n.Service.mu.RUnlock()
	if n.keyGen == m.KeyGen {
		head.SyncRevision = n.revision
		if head.BoxEnabled && n.revision > 0 && n.boxRevision == n.revision {
			head.BoxDigest = n.boxDigest
		}
	}
	return head, nil
}

// A missing or stale mailbox and an initial Mesh pull can both trigger an
// export independently of the periodic on-save check. Leave such exports
// to an explicit SyncNow while another remote owns the automatic schedule.
func (n *network) allowAutomaticExport(ctx context.Context, state store.State) bool {
	defer state.GroupKeys.Clear()
	me, _, err := localMember(ctx, n.host, state)
	if err != nil || !n.auto.Load() || n.cfg.Sync == nil || me.Role != connect.Primary {
		return false
	}
	status, err := n.cfg.Sync.Status(ctx, state.Manifest.GroupID, me.Scope)
	return err == nil && n.auto.Load() && !status.WebDAVOrS3AutoActive
}

func (n *network) packageFor(ctx context.Context, req connect.SyncPullRequest) (connect.SyncPackage, error) {
	n.change.Lock()
	defer n.change.Unlock()
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return connect.SyncPackage{}, err
	}
	if state.Manifest.KeyGen != req.KeyGen {
		return connect.SyncPackage{}, connect.StaleGeneration
	}
	if n.latest == nil && n.allowAutomaticExport(ctx, state) {
		if _, err := n.publish(ctx, state); err != nil {
			return connect.SyncPackage{}, err
		}
	}
	if n.latest == nil || n.latest.Header.KeyGen != req.KeyGen || n.latest.Header.SyncRevision <= req.SyncRevision {
		return connect.SyncPackage{}, connect.StaleRevision
	}
	return *n.latest, nil
}

func (n *network) seal(ctx context.Context, state store.State, export *pendingExport) (connect.SyncPackage, error) {
	defer state.GroupKeys.Clear()
	var p connect.SyncPackage
	me, _, err := localMember(ctx, n.host, state)
	if err != nil || me.Role != connect.Primary || n.cfg.Sync == nil {
		return p, connect.NotAllowed
	}
	m := state.Manifest
	box, err := crypto.DeriveReadBoxSecrets(state.GroupKey, m.GroupID, m.KeyGen)
	defer box.Clear()
	if err != nil {
		return p, err
	}
	out, err := n.cfg.Sync.Export(ctx, m.GroupID, me.Scope)
	doc := out.DocumentJSON
	defer clear(doc)
	if err != nil || len(doc) > crypto.MaxSyncPlaintextBytes || !json.Valid(doc) {
		return p, connect.InvalidFrame
	}
	sum := sha256.Sum256(doc)
	if out.GroupID != m.GroupID || out.ExportID == "" || out.Revision <= 0 || connect.SyncScope(out.Scope) != me.Scope || out.ContentDigest != hex.EncodeToString(sum[:]) || out.PendingChanges < 0 {
		return p, connect.VerifyFailed
	}
	rev := n.currentRevision(m.KeyGen) + 1
	if rev == 0 || rev > math.MaxInt64 {
		return p, connect.StaleRevision
	}
	h := crypto.SyncHeader{SuiteVersion: connect.SuiteVersion, MailboxID: box.MailboxID, KeyGen: m.KeyGen, SyncRevision: rev}
	p.Sealed, err = crypto.SealSyncPackage(box.SyncPayloadKey, &h, doc)
	if err != nil {
		return p, err
	}
	p.Header = connect.SyncHeader(h)
	p.Signature, err = crypto.SignSyncPackage(state.Device.Identity, h, p.Sealed)
	out.DocumentJSON = nil
	*export = pendingExport{receipt: out, header: p.Header, sealed: sha256.Sum256(p.Sealed)}
	return p, err
}

// Publishing also records the authenticated local watermark. Never advance
// it before a conditional remote write has succeeded.
func (n *network) publish(ctx context.Context, state store.State) (connect.SyncPackage, error) {
	defer state.GroupKeys.Clear()
	return n.publishMerged(ctx, state, [32]byte{})
}

func (n *network) publishMerged(ctx context.Context, state store.State, merged [32]byte) (connect.SyncPackage, error) {
	defer state.GroupKeys.Clear()
	var p connect.SyncPackage
	var export pendingExport
	var tag string
	for attempt := 0; attempt < 4; attempt++ {
		if n.proposal != nil || n.deliveringRekey.Load() {
			return p, connect.Busy
		}
		var err error
		p, err = n.seal(ctx, state, &export)
		if err != nil {
			return p, err
		}
		if n.box == nil {
			if err := validateSyncPush(p); err != nil {
				return p, err
			}
			break
		}
		tag, err = n.writeSnapshot(ctx, state, p, merged)
		if err == nil {
			break
		}
		if !errors.Is(err, relayclient.ErrConflict) || attempt == 3 {
			return p, err
		}
		merged, err = n.rebase(ctx, state)
		if err != nil {
			return p, err
		}
	}
	data, err := n.host.StagePackage(ctx, p, n.box != nil)
	clear(data)
	if err != nil {
		return p, err
	}
	if err := n.host.CommitSyncApplied(ctx, p.Header.KeyGen, p.Header.SyncRevision); err != nil {
		return p, err
	}
	n.export = &export
	n.recordPackage(p, n.box != nil)
	if n.box != nil {
		return p, n.ackUpload(ctx, tag, state.Manifest.Generation)
	}
	return p, nil
}

func (n *network) recordPackage(p connect.SyncPackage, box bool) {
	defer n.notify()
	n.Service.mu.Lock()
	defer n.Service.mu.Unlock()
	n.keyGen = p.Header.KeyGen
	n.revision = p.Header.SyncRevision
	n.latest = &p
	n.proposal = nil
	if box {
		n.recordBoxLocked(p)
	} else if n.boxRevision != n.revision {
		// A newer Mesh revision can require a repair even if the remote
		// mailbox still has the ETag of our previous publication.
		n.lastBoxID, n.lastETag = "", ""
	}
}

// Record only a verified mailbox read or successful conditional write.
// Equal counters alone cannot distinguish independent primary publications.
func (n *network) recordBoxLocked(p connect.SyncPackage) {
	digest := sha256.Sum256(p.Sealed)
	n.boxRevision = p.Header.SyncRevision
	n.boxDigest = hex.EncodeToString(digest[:])
}

func (n *network) receive(ctx context.Context, p connect.SyncPackage) error {
	if n.cfg.Sync == nil {
		return connect.NotAllowed
	}
	if connect.SyncPushRequest(p).Validate() != nil {
		return connect.InvalidFrame
	}
	if p.Header.SyncRevision == n.currentRevision(p.Header.KeyGen) {
		same, err := n.equalRevision(ctx, p, false)
		if err != nil {
			return err
		}
		if same {
			return connect.StaleRevision
		}
		return nil
	}
	return n.stagePackage(ctx, p, store.SyncOrigin{})
}

func (n *network) stagePackage(ctx context.Context, p connect.SyncPackage, origin store.SyncOrigin) error {
	doc, err := n.host.StagePackageWithOrigin(ctx, p, origin)
	defer clear(doc)
	if err != nil {
		return err
	}
	previous := n.proposal
	if err := n.mergePackage(ctx, p, doc, origin.FromBox); err != nil {
		return err
	}
	if n.proposal != nil && n.proposal != previous {
		n.recordSync(store.SyncPending, n.proposal.digest)
	}
	return nil
}

func (n *network) mergePackage(ctx context.Context, p connect.SyncPackage, doc []byte, fromBox bool) error {
	if err := n.merge(ctx, crypto.SyncHeader(p.Header), doc); err != nil {
		return err
	}
	if n.proposal == nil {
		n.recordPackage(p, fromBox)
	} else {
		n.Service.mu.Lock()
		n.proposal.ciphertext = &p
		// A duplicate Mesh delivery of the same staged ciphertext must
		// preserve its verified mailbox origin until approval.
		n.proposal.fromBox = n.proposal.fromBox || fromBox
		n.Service.mu.Unlock()
	}
	return nil
}

func (n *network) merge(ctx context.Context, h crypto.SyncHeader, doc []byte) error {
	if !json.Valid(doc) || n.cfg.Sync == nil {
		return connect.InvalidFrame
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	me, _, err := localMember(ctx, n.host, state)
	if err != nil {
		return err
	}
	if n.confirm.Load() {
		digest := sha256.Sum256(doc)
		if prior := n.proposal; prior != nil && prior.header == h && prior.digest == digest && prior.scope == me.Scope {
			// Core revalidates the approval digest at Apply. A duplicate
			// delivery must not refresh the idle timer or replace the review.
			return nil
		}
		summary, err := n.cfg.Sync.Preview(ctx, state.Manifest.GroupID, me.Scope, doc)
		if err != nil {
			return connect.VerifyFailed
		}
		n.Service.mu.Lock()
		defer n.Service.mu.Unlock()
		n.keyGen = h.KeyGen
		defer n.notify()
		n.proposal = &pendingProposal{
			SyncProposal: SyncProposal{store.NewOperationID().String(), h.SyncRevision, summary},
			header:       h, digest: digest, scope: me.Scope,
		}
		return nil
	}
	return n.apply(ctx, me.Scope, h, doc, state.Manifest.GroupID, "")
}

func (n *network) apply(ctx context.Context, scope connect.SyncScope, h crypto.SyncHeader, doc []byte, groupID, approval string) error {
	// A sibling at the same revision is merged into Core, then published
	// as a successor by the caller. It has no staged watermark to consume.
	sibling := h.SyncRevision == n.currentRevision(h.KeyGen)
	err := n.applyCore(ctx, scope, h, doc, groupID, approval)
	if err == nil && !sibling {
		err = n.host.CommitSyncApplied(ctx, h.KeyGen, h.SyncRevision)
	}
	if err != nil {
		// Stale approval refreshes an existing review. Repeated delivery
		// of a failing package is still a single failure in the log.
		if err != connect.StaleRevision && ctx.Err() == nil {
			n.recordSync(store.SyncFailed, sha256.Sum256(doc))
		}
		return err
	}
	if !sibling {
		n.Service.mu.Lock()
		n.keyGen = h.KeyGen
		n.revision = h.SyncRevision
		n.proposal = nil
		n.Service.mu.Unlock()
		defer n.notifySyncApplied()
	}
	n.recordSync(store.SyncApplied, sha256.Sum256(doc))
	return nil
}

func (n *network) applyCore(ctx context.Context, scope connect.SyncScope, h crypto.SyncHeader, doc []byte, groupID, approval string) error {
	err := n.cfg.Sync.Apply(ctx, scope, doc, "connect", groupID, approval)
	if err == nil {
		return nil
	}
	if (errors.Is(err, ErrStaleApproval) || errors.Is(err, connect.StaleRevision)) && n.proposal != nil {
		preview, e := n.cfg.Sync.Preview(ctx, groupID, scope, doc)
		if e != nil {
			return connect.VerifyFailed
		}
		n.Service.mu.Lock()
		n.proposal.SyncProposal = SyncProposal{store.NewOperationID().String(), h.SyncRevision, preview}
		n.Service.mu.Unlock()
		n.notify()
		return connect.StaleRevision
	}
	return connect.VerifyFailed
}

// Refresh the review from the authenticated ciphertext even when a peer
// is offline or a mailbox conditional GET would return no changes.
// The caller holds change. A scope edit never approves the new preview.
func (n *network) refreshReview(ctx context.Context, target string) (bool, error) {
	p := n.proposal
	if p == nil {
		return false, nil
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return false, err
	}
	me, _, err := localMember(ctx, n.host, state)
	if err != nil || me.Scope == p.scope {
		return false, err
	}
	if target != "" {
		if _, err := state.Manifest.Member(target); err != nil || target == me.DeviceID {
			return false, connect.NotAllowed
		}
	}
	var doc []byte
	if p.header.SyncRevision == n.currentRevision(p.header.KeyGen) {
		if me.Role != connect.Primary || p.ciphertext == nil {
			return false, connect.NotAllowed
		}
		var same bool
		doc, same, err = n.host.OpenApplied(ctx, *p.ciphertext)
		if same {
			clear(doc)
			return false, connect.StaleRevision
		}
	} else {
		var h crypto.SyncHeader
		h, doc, err = n.host.ReadStagedSync(ctx)
		if err == nil && h != p.header {
			err = connect.StaleRevision
		}
	}
	defer clear(doc)
	if err != nil {
		return false, err
	}
	if sha256.Sum256(doc) != p.digest {
		return false, connect.StaleRevision
	}
	summary, err := n.cfg.Sync.Preview(ctx, state.Manifest.GroupID, me.Scope, doc)
	if err != nil {
		return false, connect.VerifyFailed
	}
	n.Service.mu.Lock()
	p.scope = me.Scope
	p.SyncProposal = SyncProposal{store.NewOperationID().String(), p.header.SyncRevision, summary}
	n.Service.mu.Unlock()
	n.notify()
	return true, nil
}

func (n *network) resolve(ctx context.Context, id string, approve bool) error {
	defer n.notify()
	n.change.Lock()
	defer n.change.Unlock()
	p := n.proposal
	if p == nil || p.ProposalID != id {
		return connect.NotAllowed
	}
	if approve {
		if refreshed, err := n.refreshReview(ctx, ""); err != nil {
			return err
		} else if refreshed {
			return connect.StaleRevision
		}
	}
	if p.ciphertext != nil && p.header.SyncRevision == n.currentRevision(p.header.KeyGen) {
		doc, same, err := n.host.OpenApplied(ctx, *p.ciphertext)
		defer clear(doc)
		if err != nil || same || sha256.Sum256(doc) != p.digest {
			return connect.StaleRevision
		}
		state, err := n.host.Snapshot(ctx)
		defer state.GroupKeys.Clear()
		if err != nil {
			return err
		}
		me, _, err := localMember(ctx, n.host, state)
		if err != nil || me.Scope != p.scope || me.Role != connect.Primary {
			return connect.NotAllowed
		}
		if approve {
			if err := n.apply(ctx, me.Scope, p.header, doc, state.Manifest.GroupID, p.Preview.ApprovalDigest); err != nil {
				return err
			}
		}
		n.Service.mu.Lock()
		n.proposal = nil
		n.Service.mu.Unlock()
		_, err = n.publishMerged(ctx, state, sha256.Sum256(p.ciphertext.Sealed))
		return err
	}
	h, doc, err := n.host.ReadStagedSync(ctx)
	defer clear(doc)
	if err != nil || h != p.header || sha256.Sum256(doc) != p.digest {
		return connect.StaleRevision
	}
	if approve {
		state, err := n.host.Snapshot(ctx)
		defer state.GroupKeys.Clear()
		if err != nil {
			return err
		}
		me, _, err := localMember(ctx, n.host, state)
		if err != nil || me.Scope != p.scope {
			return connect.NotAllowed
		}
		if err := n.apply(ctx, p.scope, h, doc, state.Manifest.GroupID, p.Preview.ApprovalDigest); err != nil {
			return err
		}
		if p.ciphertext != nil {
			n.recordPackage(*p.ciphertext, p.fromBox)
		}
		return nil
	}
	// A declined revision has been consumed. Never apply its plaintext or
	// re-present the same encrypted object on the next poll.
	if err := n.host.DeclineSync(ctx, h.KeyGen, h.SyncRevision); err != nil {
		return err
	}
	n.Service.mu.Lock()
	n.proposal = nil
	n.keyGen = h.KeyGen
	n.revision = h.SyncRevision
	n.latest = nil
	n.Service.mu.Unlock()
	n.notify()
	return nil
}

// A restored tag is usable only for the same relay and manifest generation.
func (n *network) tagPrefix(generation uint64) string {
	endpoint := n.cfg.RelayURL
	if opt := n.currentOptions(); opt.RelayMode == "custom" {
		endpoint = opt.CustomRelayURL
	}
	sum := sha256.Sum256([]byte(endpoint + "\x00" + strconv.FormatUint(generation, 10)))
	return hex.EncodeToString(sum[:]) + ":"
}

func (n *network) recoverSync(ctx context.Context, state store.State) error {
	defer state.GroupKeys.Clear()
	n.change.Lock()
	defer n.change.Unlock()
	w, err := n.host.SyncCheckpoint(ctx)
	gen, received, applied := w.KeyGen, w.Received, w.Applied
	if err != nil {
		return err
	}
	n.Service.mu.Lock()
	if n.keyGen != gen || n.revision != applied {
		n.latest = nil
		n.proposal = nil
		n.boxRevision = 0
		n.boxDigest = ""
	}
	n.keyGen = gen
	n.revision = applied
	if w.BoxDigest != "" {
		n.boxRevision = applied
		n.boxDigest = w.BoxDigest
	}
	n.Service.mu.Unlock()
	if tag, ok := strings.CutPrefix(w.CacheTag, n.tagPrefix(state.Manifest.Generation)); ok && n.box != nil && tag != "" {
		b, err := boxFor(state)
		if err != nil {
			return err
		}
		n.lastBoxID, n.lastETag, n.lastBoxGen = b.id, tag, b.generation
	}
	if n.cfg.Sync == nil || received == applied {
		return nil
	}
	p, doc, fromBox, err := n.host.ReadStagedPackage(ctx)
	defer clear(doc)
	if err != nil {
		return err
	}
	return n.mergePackage(ctx, p, doc, fromBox)
}

func (n *network) remoteHead(ctx context.Context, id string, pinned *transport.Session, mode string) (*connect.SyncHeadResponse, error) {
	reply, err := n.callPeer(ctx, id, pinned, connect.SyncHead, connect.SyncHeadRequest{Mailbox: mode})
	if mode != "" && errors.Is(err, connect.InvalidFrame) {
		// Older peers accept only the empty request. An absent capability
		// cannot confirm mailbox delivery.
		reply, err = n.callPeer(ctx, id, pinned, connect.SyncHead, connect.SyncHeadRequest{})
	}
	if err != nil {
		return nil, err
	}
	return reply.(*connect.SyncHeadResponse), nil
}

func (n *network) pull(ctx context.Context, id string) error {
	mode := ""
	if n.box != nil {
		mode = connect.MailboxStatus
	}
	head, err := n.remoteHead(ctx, id, nil, mode)
	if err != nil {
		return err
	}
	local, err := n.head(ctx, "", mode)
	if err != nil {
		return err
	}
	if local.KeyGen != head.KeyGen || local.MailboxID != head.MailboxID {
		return connect.StaleGeneration
	}
	if n.staged(head.KeyGen, head.SyncRevision) {
		return nil
	}
	if head.SyncRevision < local.SyncRevision && head.SyncRevision != 0 {
		return nil
	}
	from := local.SyncRevision
	if head.SyncRevision > from && n.box != nil && head.BoxDigest != "" {
		// Prefer the mailbox on a relay session when the peer already reports
		// a verified mailbox digest for a newer revision, matching catchUp.
		if active := n.manager.Active(id); active != nil && active.Route == transport.Relay {
			_ = n.poll(ctx)
			n.Service.mu.RLock()
			received := n.keyGen == head.KeyGen && (n.revision >= head.SyncRevision ||
				n.proposal != nil && n.proposal.header.SyncRevision >= head.SyncRevision)
			n.Service.mu.RUnlock()
			if received {
				return nil
			}
			from = n.currentRevision(local.KeyGen)
		}
	}
	if head.SyncRevision == from && from > 0 {
		if local.BoxDigest != "" && local.BoxDigest == head.BoxDigest {
			return nil
		}
		from--
	}
	reply, err := n.call(ctx, id, connect.SyncPull, connect.SyncPullRequest{KeyGen: local.KeyGen, SyncRevision: from})
	if err != nil {
		return err
	}
	p := connect.SyncPackage(*reply.(*connect.SyncPullResponse))
	n.change.Lock()
	defer n.change.Unlock()
	if p.Header.SyncRevision == n.currentRevision(p.Header.KeyGen) {
		_, err := n.equalRevision(ctx, p, false)
		return err
	}
	return n.receive(ctx, p)
}

// Validate the complete canonical RPC, including the base64 expansion,
// hybrid signature and outer message envelope.
func validateSyncPush(p connect.SyncPackage) error {
	msg, err := message(connect.SyncPush, p)
	if err != nil {
		return err
	}
	_, err = msg.DecodeRequest()
	return err
}

const maxSyncFanOut = 4

type syncDelivery struct {
	pkg                connect.SyncPackage
	export             *pendingExport
	uploaded, targeted bool
	fits               func() bool
}

func (n *network) fanOutSync(ctx context.Context, peers []string, delivery syncDelivery) error {
	// Mesh packages passed frame validation before staging. A mailbox
	// package can be much larger, so check it once for all push recipients.
	delivery.fits = sync.OnceValue(func() bool { return validateSyncPush(delivery.pkg) == nil })
	results := make([]error, len(peers))
	slots := make(chan struct{}, maxSyncFanOut)
	var workers sync.WaitGroup
	for i, id := range peers {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			workers.Wait()
			return ctx.Err()
		}
		workers.Go(func() {
			defer func() { <-slots }()
			results[i] = n.sendSync(ctx, id, delivery)
			if delivery.uploaded && !delivery.targeted && errors.Is(results[i], transport.ErrOffline) {
				// This also covers a pinned bridge lost during the notification.
				n.wakePeer(id)
			}
		})
	}
	workers.Wait()
	// A successful mailbox broadcast does not depend on every online
	// peer answering. Report undeliverable frames even on a broadcast.
	for _, err := range results {
		if err != nil && (delivery.targeted || !delivery.uploaded || errors.Is(err, connect.InvalidFrame)) {
			return err
		}
	}
	return ctx.Err()
}

func (n *network) sendSync(ctx context.Context, id string, delivery syncDelivery) error {
	p := delivery.pkg
	var pinned *transport.Session
	if delivery.uploaded {
		pinned = n.manager.Active(id)
		if pinned == nil && !delivery.targeted {
			return transport.ErrOffline
		}
		if pinned == nil || pinned.Route == transport.Relay || !delivery.fits() {
			// A targeted request can dial on demand. Only a peer that
			// actually polls the mailbox can accept a hint in lieu of data.
			head, err := n.remoteHead(ctx, id, pinned, connect.MailboxNotify)
			if err != nil {
				return err
			}
			if head.KeyGen != p.Header.KeyGen || head.MailboxID != p.Header.MailboxID {
				return connect.StaleGeneration
			}
			if head.BoxEnabled {
				return nil
			}
			if !delivery.fits() {
				return connect.InvalidFrame
			}
			if pinned == nil {
				pinned = n.manager.Active(id)
				if pinned == nil {
					return transport.ErrOffline
				}
			}
		}
	}
	reply, err := n.callPeer(ctx, id, pinned, connect.SyncPush, p)
	if err == connect.StaleRevision {
		return n.pull(ctx, id)
	}
	if err != nil {
		return err
	}
	ack := reply.(*connect.SyncPushResponse)
	if ack.KeyGen != p.Header.KeyGen || ack.SyncRevision < p.Header.SyncRevision {
		return connect.InvalidFrame
	}
	if !delivery.uploaded {
		if err := n.ackPublished(ctx, p, delivery.export); err != nil {
			return err
		}
	}
	if ack.SyncRevision > p.Header.SyncRevision {
		return n.pull(ctx, id)
	}
	return nil
}

func (n *network) syncNow(ctx context.Context, id string, automatic bool) (SyncTriggerResult, error) {
	res := SyncTriggerResult{DeviceID: id}
	if n.cfg.Sync == nil {
		return res, connect.NotAllowed
	}
	n.change.Lock()
	refreshed, err := n.refreshReview(ctx, id)
	n.change.Unlock()
	if err != nil || refreshed {
		n.Service.mu.RLock()
		res.Pending = n.proposal != nil
		res.Revision = n.revision
		n.Service.mu.RUnlock()
		return res, err
	}
	n.Service.mu.RLock()
	before := n.latest
	n.Service.mu.RUnlock()
	if n.box != nil {
		if err := n.poll(ctx); err != nil && id == "" {
			return res, err
		}
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return res, err
	}
	me, _, err := localMember(ctx, n.host, state)
	if err != nil {
		return res, err
	}
	if id != "" {
		if _, err := state.Manifest.Member(id); err != nil || id == me.DeviceID {
			return res, connect.NotAllowed
		}
	}
	// A bootstrap or repair during the poll may already have published
	// this save. Recheck Core's baseline and the role after reconciliation.
	if automatic && !n.pendingSave(ctx, state.Manifest.GroupID, me) {
		n.Service.mu.RLock()
		published := n.latest != nil && n.latest != before && n.latest.Signature.SignerDeviceID == me.DeviceID
		n.Service.mu.RUnlock()
		if published {
			n.wakeMonitor()
		}
		return res, nil
	}
	if me.Role == connect.Primary {
		n.change.Lock()
		p, e := n.publish(ctx, state)
		delivery := syncDelivery{pkg: p, export: n.export, uploaded: n.box != nil, targeted: id != ""}
		n.change.Unlock()
		if e != nil {
			return res, e
		}
		var peers []string
		for _, member := range state.Manifest.Members {
			if member.DeviceID == me.DeviceID || id != "" && member.DeviceID != id {
				continue
			}
			peers = append(peers, member.DeviceID)
		}
		err = n.fanOutSync(ctx, peers, delivery)
	} else if id != "" || n.box == nil {
		err = transport.ErrOffline
		for _, member := range state.Manifest.Members {
			if member.DeviceID == me.DeviceID || id != "" && member.DeviceID != id {
				continue
			}
			e := n.pull(ctx, member.DeviceID)
			if e == nil {
				err = nil
				break
			}
			if !errors.Is(e, transport.ErrOffline) {
				err = e
			}
		}
	}
	n.Service.mu.RLock()
	res.Revision = n.revision
	res.Pending = n.proposal != nil
	n.Service.mu.RUnlock()
	return res, err
}

// Equal counters do not prove equality. Compare against the authenticated
// received digest. A second primary may have sealed its own child of the
// same revision while offline. Merge that child without lowering the local
// watermark, then publish a successor. Identical bytes remain a replay.
func (n *network) equalRevision(ctx context.Context, p connect.SyncPackage, box bool) (bool, error) {
	doc, same, err := n.host.OpenApplied(ctx, p)
	defer clear(doc)
	if err != nil {
		return false, err
	}
	if same {
		if n.proposal != nil {
			return true, nil
		}
		n.recordPackage(p, box)
		if box {
			return true, n.ackLocked(ctx, p, n.export)
		}
		return true, nil
	}
	// Independent encryptions of an identical Core document can also use
	// different encodings. OpenApplied authenticates both complete headers
	// against this mailbox before we compare the plaintext digests.
	if n.latest != nil && n.latest.Header.KeyGen == p.Header.KeyGen && n.latest.Header.SyncRevision == p.Header.SyncRevision {
		prior, applied, e := n.host.OpenApplied(ctx, *n.latest)
		defer clear(prior)
		if e == nil && applied && sha256.Sum256(prior) == sha256.Sum256(doc) {
			if box {
				n.Service.mu.Lock()
				n.recordBoxLocked(p)
				n.Service.mu.Unlock()
				n.notify()
			}
			return true, nil
		}
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return false, err
	}
	// Reconciling siblings requires publishing a successor. Defer both
	// halves while another remote owns the schedule. Explicit SyncNow
	// still merges the CAS winner in rebase before writing its successor.
	if !n.allowAutomaticExport(ctx, state) {
		if box {
			return false, nil
		}
		return false, connect.Busy
	}
	if err := n.mergeSibling(ctx, state, p, doc); err != nil {
		return false, err
	}
	if n.proposal != nil {
		return false, nil
	}
	_, err = n.publishMerged(ctx, state, sha256.Sum256(p.Sealed))
	return false, err
}

func (n *network) mergeSibling(ctx context.Context, state store.State, p connect.SyncPackage, doc []byte) error {
	defer state.GroupKeys.Clear()
	me, _, err := localMember(ctx, n.host, state)
	if err != nil || me.Role != connect.Primary || n.cfg.Sync == nil || !json.Valid(doc) {
		return connect.StaleRevision
	}
	if n.confirm.Load() {
		previous := n.proposal
		if err := n.merge(ctx, crypto.SyncHeader(p.Header), doc); err != nil {
			return err
		}
		n.proposal.ciphertext = &p
		if n.proposal != previous {
			n.recordSync(store.SyncPending, n.proposal.digest)
		}
		return nil
	}
	return n.apply(ctx, me.Scope, crypto.SyncHeader(p.Header), doc, state.Manifest.GroupID, "")
}

// Every retry rereads the CAS winner. Re-export after Apply so the new
// signature covers Core's actual three-way merge.
func (n *network) rebase(ctx context.Context, state store.State) ([32]byte, error) {
	defer state.GroupKeys.Clear()
	var zero [32]byte
	b, err := boxFor(state)
	if err != nil {
		return zero, err
	}
	obj, err := n.getBox(ctx, b, "")
	if errors.Is(err, relayclient.ErrNotFound) {
		return zero, nil
	}
	if err != nil {
		return zero, err
	}
	o, err := decodeBox(obj.Body)
	if err != nil || o.Package == nil {
		return zero, err
	}
	p := *o.Package
	current := n.currentRevision(state.Manifest.KeyGen)
	if p.Header.SyncRevision > current {
		if err := n.stagePackage(ctx, p, store.SyncOrigin{FromBox: true}); err != nil {
			return zero, err
		}
	} else if p.Header.SyncRevision == current {
		doc, same, err := n.host.OpenApplied(ctx, p)
		defer clear(doc)
		if err != nil {
			return zero, err
		}
		if !same {
			if err := n.mergeSibling(ctx, state, p, doc); err != nil {
				return zero, err
			}
		}
	}
	return sha256.Sum256(p.Sealed), nil
}
