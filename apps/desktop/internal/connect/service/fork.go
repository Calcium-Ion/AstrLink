package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func divergent(m group.GroupManifest, h connect.SessionHelloRequest) bool {
	return h.Generation == m.Generation && h.ManifestDigest != "" && h.ManifestDigest != m.Digest()
}

func primaryPeers(state store.State, id string) bool {
	defer state.GroupKeys.Clear()
	me, err := state.Manifest.Member(state.Device.Identity.DeviceID())
	peer, e := state.Manifest.Member(id)
	return err == nil && e == nil && me.Role == connect.Primary && peer.Role == connect.Primary && state.Manifest.Generation >= 2
}

func forkPage(m group.GroupManifest) (connect.GroupManifestSyncResponse, error) {
	var step connect.Manifest
	data, err := connect.CanonicalJSON(m)
	if err != nil || connect.DecodeStrict(data, &step) != nil {
		return connect.GroupManifestSyncResponse{}, connect.InvalidFrame
	}
	page := connect.GroupManifestSyncResponse{FromGeneration: m.Generation - 1, NextGeneration: m.Generation, Chain: []connect.Manifest{step}}
	return page, page.Validate()
}

func readSibling(v any, generation uint64) (group.GroupManifest, error) {
	var sibling group.GroupManifest
	page, ok := v.(*connect.GroupManifestSyncResponse)
	if !ok || page.FromGeneration != generation-1 || page.NextGeneration != generation || len(page.Chain) != 1 || page.HasMore {
		return sibling, connect.StaleGeneration
	}
	data, err := connect.CanonicalJSON(page.Chain[0])
	if err != nil || connect.DecodeStrict(data, &sibling) != nil {
		return sibling, connect.InvalidFrame
	}
	return sibling, nil
}

func (st *stream) isWinnerPage(page *connect.GroupManifestSyncResponse) bool {
	return len(page.Chain) == 1 && page.Chain[0].KeyGen == st.s.KeyGen+1
}

// Verify the sibling without changing the local checkpoint. The next compact
// rekey must authenticate the exact deterministic merge in one transaction.
func (st *stream) acceptWinner(ctx context.Context, page *connect.GroupManifestSyncResponse) (connect.GroupManifestSyncResponse, error) {
	var empty connect.GroupManifestSyncResponse
	winner, err := readSibling(page, page.NextGeneration)
	if err != nil {
		return empty, err
	}
	if err := st.n.host.CheckFork(ctx, winner); err != nil {
		if errors.Is(err, group.ErrForkDetected) {
			st.n.pauseFork()
		}
		return empty, err
	}
	st.winner = &winner
	return connect.GroupManifestSyncResponse{FromGeneration: winner.Generation, NextGeneration: winner.Generation, Chain: []connect.Manifest{}}, nil
}

func (n *network) pauseFork() {
	n.forked.Store(true)
	n.notify()
	n.cancel()
}

// Both primaries verify the signed siblings. At equal keys the higher digest
// initiates so the canonical peer can accept a compact beacon. Across keys,
// only the primary already holding the winning key can rotate it.
func (n *network) reconcileFork(ctx context.Context, id string, state store.State, h connect.SessionHelloRequest) error {
	defer state.GroupKeys.Clear()
	m := state.Manifest
	if !primaryPeers(state, id) || h.KeyGen > m.KeyGen || m.KeyGen-h.KeyGen > 1 {
		return nil
	}
	v, err := n.call(ctx, id, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: m.Generation - 1})
	if err != nil {
		return err
	}
	sibling, err := readSibling(v, m.Generation)
	if err != nil {
		return err
	}
	if sibling.Digest() != h.ManifestDigest || sibling.KeyGen != h.KeyGen {
		return connect.VerifyFailed
	}
	if m.KeyGen == sibling.KeyGen {
		if err := n.host.CheckFork(ctx, sibling); err != nil || m.Digest() < h.ManifestDigest {
			return err
		}
	}
	_, err = n.issueMerge(ctx, m, sibling, nil)
	return err
}

func (n *network) issueMerge(ctx context.Context, m, sibling group.GroupManifest, migration *transport.Session) (group.RekeyBeacon, error) {
	return n.rotate(ctx, true, func(current group.GroupManifest) (group.RekeyBeacon, error) {
		if current.Digest() != m.Digest() {
			return group.RekeyBeacon{}, connect.StaleGeneration
		}
		if migration != nil {
			if err := n.host.AuthorizeSession(ctx, migration.Session, connect.GroupManifestSync); err != nil {
				return group.RekeyBeacon{}, err
			}
		}
		if n.box == nil {
			return n.host.ReconcileDirect(ctx, sibling)
		}
		return n.host.Reconcile(ctx, sibling)
	})
}

// A previous-key connection never exchanges hello or status. A pull at the
// rekey's own manifest generation can indicate a concurrent scope edit.
// The current primary requests one signed page over the authenticated
// migration stream. Unsolicited pushes remain forbidden on these streams.
func (n *network) migrationFork(s *transport.Session, msg connect.Message) (connect.Message, *group.RekeyBeacon, error) {
	var empty connect.Message
	ctx := n.ctx
	req, err := msg.DecodeRequest()
	if err != nil {
		return empty, nil, err
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return empty, nil, err
	}
	m := state.Manifest
	if req.(*connect.GroupManifestSyncRequest).FromGeneration != m.Generation || m.KeyGen != s.KeyGen || !primaryPeers(state, s.Peer.DeviceID) {
		return empty, nil, connect.StaleGeneration
	}
	if err := n.host.AuthorizeSession(ctx, s.Session, connect.GroupManifestSync); err != nil {
		return empty, nil, err
	}
	_ = s.SetDeadline(time.Now().Add(30 * time.Second))
	v, err := exchange(s, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: m.Generation - 1})
	if err != nil {
		return empty, nil, err
	}
	sibling, err := readSibling(v, m.Generation)
	if err != nil || sibling.KeyGen+1 != m.KeyGen {
		return empty, nil, connect.StaleGeneration
	}
	// Send the winner separately so even a full group can use a compact beacon.
	page, err := forkPage(m)
	if err != nil {
		return empty, nil, err
	}
	reply, err := message(connect.GroupManifestSync, page)
	if err != nil {
		return empty, nil, err
	}
	merged, err := n.issueMerge(ctx, m, sibling, s)
	if err != nil {
		if errors.Is(err, group.ErrForkDetected) {
			_ = connect.WriteMessage(s, reply)
			n.pauseFork()
		}
		return empty, nil, err
	}
	return reply, &merged, nil
}

func (n *network) receiveMigrationFork(ctx context.Context, s *transport.Session, from uint64, v any) error {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	m := state.Manifest
	if !s.MigrationOnly || m.Generation != from || m.KeyGen != s.KeyGen || m.Admit(s.Peer) != nil || !primaryPeers(state, s.Peer.DeviceID) {
		return connect.NotAllowed
	}
	if req, ok := v.(*connect.GroupManifestSyncRequest); ok {
		if req.FromGeneration+1 != from {
			return connect.NotAllowed
		}
		page, err := n.host.ManifestPage(ctx, req.FromGeneration)
		if err != nil {
			return err
		}
		if len(page.Chain) != 1 || page.HasMore || page.NextGeneration != from {
			return connect.StaleGeneration
		}
		v, err = exchange(s, connect.GroupManifestSync, page)
		if err != nil {
			return err
		}
	}
	winner, err := readSibling(v, from)
	if err != nil || winner.KeyGen != m.KeyGen+1 {
		return connect.StaleGeneration
	}
	if err := n.host.CheckFork(ctx, winner); err != nil {
		if errors.Is(err, group.ErrForkDetected) {
			n.pauseFork()
		}
		return err
	}
	msg, err := connect.ReadMessage(s)
	if err != nil || msg.Method != connect.GroupRekey {
		return connect.InvalidFrame
	}
	// The authenticated primary may have adopted a different primary's
	// mailbox winner. ApplyReconciliation checks that signer's authority
	// on both branches as well as both signatures.
	var beacon group.RekeyBeacon
	if _, err := msg.DecodeRequest(); err != nil || connect.DecodeStrict(msg.Body, &beacon) != nil {
		return connect.VerifyFailed
	}
	n.change.Lock()
	defer n.change.Unlock()
	if err := n.host.ApplyReconciliation(ctx, winner, beacon); err != nil {
		return err
	}
	n.changed(beacon.Manifest)
	return nil
}

// poll holds change. A prior direct attempt may already have published the
// merged rekey. Adopt that exact result before considering a fresh rotation.
func (n *network) mailboxFork(ctx context.Context, winner group.RekeyBeacon) (bool, error) {
	box, err := n.host.ForkMailbox(ctx, winner)
	defer box.Clear()
	if err != nil {
		if errors.Is(err, group.ErrForkDetected) {
			n.pauseFork()
		}
		return false, err
	}
	// The compact peer encoding may omit this signed intermediate manifest.
	// Prepare its standalone page before committing either kind of merge.
	page, err := forkPage(winner.Manifest)
	if err != nil {
		return false, err
	}
	obj, err := n.getBox(ctx, mailbox{id: box.MailboxID, read: encode(box.ReadToken[:])}, "")
	if err != nil && !errors.Is(err, relayclient.ErrNotFound) {
		return false, err
	}
	var merged group.RekeyBeacon
	var published *group.RekeyBeacon
	if err == nil {
		if _, err := decodeBox(obj.Body); err != nil {
			if connect.DecodeBoxStrict(obj.Body, &merged) != nil {
				return false, connect.InvalidFrame
			}
			peer, err := merged.ForPeer()
			if err != nil {
				return false, err
			}
			published = &peer
		}
	}

	n.deliveringRekey.Store(true)
	if published != nil {
		err = n.host.ApplyReconciliation(ctx, winner.Manifest, merged)
	} else {
		merged, err = n.host.ReconcileMailbox(ctx, winner)
	}
	if err != nil {
		n.deliveringRekey.Store(false)
		if errors.Is(err, group.ErrForkDetected) {
			n.pauseFork()
		}
		return false, err
	}
	// Keep the original sessions until poll releases change. Only a newly
	// issued merge needs to wait for the next upload.
	delivery := n.awaitPublication(winner.Manifest.KeyGen-1, merged.Manifest.KeyGen)
	delivery.winnerPage = &page
	delivery.confirmed = published
	n.resetGroup(merged.Manifest, false)
	return true, nil
}
