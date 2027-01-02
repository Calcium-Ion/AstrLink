package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func (n *network) changed(m group.GroupManifest) {
	n.resetGroup(m, false)
	n.manager.Invalidate(m.KeyGen, m.Revoked)
	n.signal()
	n.wakeMonitor()
}

func (n *network) resetGroup(m group.GroupManifest, replaceKey bool) {
	n.manifestChanged(m)
	n.Service.mu.Lock()
	// A replacement can reuse the generation number of a losing fork.
	if replaceKey {
		for id, peer := range n.peers {
			peer.SyncedRevision = 0
			n.peers[id] = peer
		}
	}
	if replaceKey || n.keyGen != m.KeyGen {
		n.mu.Lock()
		clear(n.presence)
		clear(n.wrongPeers)
		n.wrongPeerEpoch++
		n.mu.Unlock()
		n.latest = nil
		n.export = nil
		n.proposal = nil
		n.keyGen = m.KeyGen
		n.revision = 0
		n.boxRevision = 0
		n.boxDigest = ""
	}
	for _, id := range m.Revoked {
		delete(n.peers, id)
		delete(n.queue, id)
		delete(n.cancellations, id)
	}
	n.Service.mu.Unlock()

	n.notify()
}

func (n *network) announce(ctx context.Context) {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return
	}
	m := state.Manifest
	if m.Generation < 2 || m.Signature.SignerDeviceID != state.Device.Identity.DeviceID() {
		return
	}
	page, err := n.host.ManifestPage(ctx, m.Generation-1)
	if err != nil || len(page.Chain) != 1 {
		return
	}
	for _, member := range m.Members {
		if active := n.manager.Active(member.DeviceID); active != nil {
			_, _ = n.call(ctx, member.DeviceID, connect.GroupManifestSync, page)
		}
	}
}

func (n *network) leave(ctx context.Context, id string) error {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	me, err := state.Manifest.Member(state.Device.Identity.DeviceID())
	if err != nil {
		return err
	}
	if me.Role != connect.Primary {
		return n.host.UpdatePeerRoutes(ctx, id, nil, time.Time{})
	}
	return n.mutate(ctx, func(_ group.GroupManifest) (group.RekeyBeacon, error) { return n.host.Remove(ctx, id) })
}

// A mailbox merge is provisional until its outbox entry wins the CAS or
// is replaced by the authenticated winner. Keep the original sessions even
// when the local checkpoint crosses two key generations.
type mergeDelivery struct {
	from, target uint64
	winnerPage   *connect.GroupManifestSyncResponse
	confirmed    *group.RekeyBeacon
}

func (n *network) awaitPublication(from, target uint64) *mergeDelivery {
	n.deliveringRekey.Store(true)
	n.pendingMerge = &mergeDelivery{from: from, target: target}
	return n.pendingMerge
}

// Both a successful upload and an already published mailbox winner reach
// this point under rotation, without holding change during the peer RPCs.
func (n *network) sendConfirmedMerge() {
	delivery := n.pendingMerge
	if delivery == nil || delivery.confirmed == nil {
		return
	}
	var page *connect.GroupManifestSyncResponse
	if len(delivery.confirmed.Chain) == 0 {
		page = delivery.winnerPage
	}
	n.sendRekey(*delivery.confirmed, delivery.from, page)
	n.pendingMerge = nil
	n.deliveringRekey.Store(false)
	n.wakeMonitor()
}

type groupMutation func(group.GroupManifest) (group.RekeyBeacon, error)

func (n *network) mutate(ctx context.Context, fn groupMutation) error {
	_, err := n.rotate(ctx, false, fn)
	return err
}

func (n *network) rotate(ctx context.Context, reconcile bool, fn groupMutation) (group.RekeyBeacon, error) {
	n.rotation.Lock()
	defer n.rotation.Unlock()
	var empty group.RekeyBeacon
	n.change.Lock()
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		n.change.Unlock()
		return empty, err
	}
	me, err := state.Manifest.Member(state.Device.Identity.DeviceID())
	if err != nil || me.Role != connect.Primary {
		n.change.Unlock()
		return empty, connect.NotAllowed
	}
	n.deliveringRekey.Store(true)
	b, err := fn(state.Manifest)
	if err != nil || b.Manifest.Generation == 0 || b.Manifest.KeyGen == state.Manifest.KeyGen {
		if err == nil && b.Manifest.Generation != 0 {
			n.manifestChanged(b.Manifest)
		}
		n.deliveringRekey.Store(n.pendingMerge != nil)
		n.change.Unlock()
		if err == nil && b.Manifest.Generation != 0 {
			n.notify()
			n.announce(ctx)
		}
		return b, err
	}
	n.resetGroup(b.Manifest, false)
	n.change.Unlock()
	if reconcile && n.box != nil {
		delivery := n.awaitPublication(state.Manifest.KeyGen, b.Manifest.KeyGen)
		err := n.pollLocked(ctx)
		if delivery.confirmed == nil {
			if err == nil {
				err = connect.Busy
			}
			return empty, err
		}
		return *delivery.confirmed, nil
	}
	n.sendRekey(b, state.Manifest.KeyGen, nil)
	n.deliveringRekey.Store(n.pendingMerge != nil)
	n.wakeMonitor()
	if n.box != nil {
		_ = n.pollLocked(ctx)
	}
	return b, nil
}

func (n *network) sendRekey(b group.RekeyBeacon, from uint64, page *connect.GroupManifestSyncResponse) {
	// Hold the previous route until each reachable survivor has returned
	// its authenticated generation acknowledgement. Never hold change while
	// waiting on an RPC which may itself need the store.
	var sends sync.WaitGroup
	for _, member := range b.Manifest.Members {
		id := member.DeviceID
		if active := n.manager.Active(id); active == nil || active.MigrationOnly || active.KeyGen != from {
			continue
		}
		sends.Go(func() {
			delivery, cancel := context.WithTimeout(n.ctx, 35*time.Second)
			defer cancel()
			unlock, err := n.lockCall(delivery, id)
			if err != nil {
				return
			}
			defer unlock()
			active := n.manager.Active(id)
			if active == nil || active.MigrationOnly || active.KeyGen != from || !active.Begin() {
				return
			}
			defer active.End()
			st := n.stream(active, nil)
			if page != nil {
				v, err := st.call(delivery, connect.GroupManifestSync, page)
				ack, ok := v.(*connect.GroupManifestSyncResponse)
				if err != nil || !ok || ack.HasMore || len(ack.Chain) != 0 || ack.NextGeneration != page.NextGeneration {
					n.manager.Drop(active)
					return
				}
			}
			v, err := st.call(delivery, connect.GroupRekey, b)
			if err != nil || v.(*connect.GroupRekeyResponse).Generation != b.Manifest.Generation {
				n.manager.Drop(active)
			}
		})
	}
	sends.Wait()
	n.manager.Invalidate(b.Manifest.KeyGen, b.Manifest.Revoked)
	n.signal()
}

func (n *network) setRole(ctx context.Context, id string, role connect.Role, scope *connect.SyncScope) error {
	if !role.Valid() || scope != nil && scope.Validate() != nil {
		return connect.InvalidFrame
	}
	err := n.mutate(ctx, func(m group.GroupManifest) (group.RekeyBeacon, error) {
		if _, err := m.Member(id); err != nil {
			return group.RekeyBeacon{}, err
		}
		selected := group.DefaultScope(role)
		if scope != nil {
			selected = *scope
		}
		var beacon group.RekeyBeacon
		err := n.saveWithScope(ctx, id, &selected, func() error {
			var err error
			beacon, err = n.host.SetRole(ctx, id, role, selected)
			return err
		})
		return beacon, err
	})
	if err == nil {
		// A role change can alter relay neighbors. Scope-only edits on
		// other devices already have an ordered manifest announcement.
		n.refreshPeers()
	}
	return err
}

// saveWithScope runs under change, before any local mutation. An empty target
// is the local settings page. Editing a peer never changes this Core's policy.
func (s *Service) saveWithScope(ctx context.Context, target string, scope *connect.SyncScope, save func() error) error {
	if scope == nil || s.cfg.Sync == nil {
		return save()
	}
	if scope.Validate() != nil {
		return connect.InvalidFrame
	}
	state, err := s.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	id := state.Device.Identity.DeviceID()
	if target != "" && target != id {
		return save()
	}
	me, _, err := localMember(ctx, s.host, state)
	if err != nil {
		return err
	}
	gid := state.Manifest.GroupID
	if err := s.cfg.Sync.SetScope(ctx, gid, *scope); err != nil {
		return err
	}
	if err := save(); err != nil {
		// A vault error can follow the SQL commit. Reconcile to the actual
		// authenticated local scope, even if the caller has canceled.
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), transport.AttemptTimeout)
		defer cancel()
		current, readErr := s.host.Snapshot(recovery)
		defer current.GroupKeys.Clear()
		if readErr == nil && current.Manifest.GroupID == gid {
			if actual, _, e := localMember(recovery, s.host, current); e == nil {
				me = actual
			}
		}
		if me.Scope != *scope {
			if e := s.cfg.Sync.SetScope(recovery, gid, me.Scope); e != nil {
				return e
			}
		}
		return err
	}
	return nil
}

func (n *network) leaveGroup(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, transport.AttemptTimeout)
	defer cancel()
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return
	}
	var leaves sync.WaitGroup
	for _, member := range state.Manifest.Members {
		if member.DeviceID != state.Device.Identity.DeviceID() {
			leaves.Go(func() { _, _ = n.call(ctx, member.DeviceID, connect.GroupLeave, connect.GroupLeaveRequest{}) })
		}
	}
	leaves.Wait()
}
