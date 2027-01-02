package service

import (
	"context"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type statusTier uint8

const (
	statusCurrent statusTier = iota
	statusRC2
	statusRC1
)

// The per-peer call lock protects the negotiated tier for this stream.
// Typed rejections leave framing synchronized. Retry only on this epoch.
func (st *stream) getStatus(ctx context.Context, role connect.Role) (any, error) {
	n, s := st.n, st.s
	for {
		var req connect.StatusGetRequest
		if st.statusTier != statusRC1 {
			req.Capabilities = []string{connect.CapRoutesV1, connect.CapPresenceV1}
			req.DirectAddrs = n.directAddrs()
			req.SyncRevision = n.currentRevision(s.KeyGen)
		}
		if st.statusTier == statusCurrent {
			req.Capabilities = append(req.Capabilities, connect.CapInputV1)
			req.AcceptsRemoteInput = group.CanApproveInput(role, n.allowInput.Load())
		}
		seq := n.inputs.sequence.Add(1)
		v, err := st.call(ctx, connect.StatusGet, req)
		if err == connect.InvalidFrame && st.statusTier < statusRC1 {
			st.statusTier++
			continue
		}
		if err != nil {
			return nil, err
		}
		reply := v.(*connect.StatusGetResponse)
		n.seen(s.Peer, reply.SessionHelloRequest)
		if st.statusTier != statusRC1 {
			if st.statusTier != statusCurrent {
				reply.AcceptsRemoteInput = false
			}
			n.receiveStatus(ctx, s, reply, seq)
		}
		return v, nil
	}
}

// Input consent changes also matter in two-device and all-primary groups.
func (n *network) broadcastInputStatus() {
	n.mu.Lock()
	var sessions []*transport.Session
	for s := range n.streams {
		if s.Healthy() && !s.MigrationOnly && n.manager.Active(s.Peer.DeviceID) == s {
			sessions = append(sessions, s)
		}
	}
	n.mu.Unlock()
	for _, s := range sessions {
		n.queueStatus(s)
	}
}

type peerPresence struct {
	epoch, keyGen, syncRevision uint64
	observedAt                  time.Time
}

func (n *network) onlinePeers(m group.GroupManifest, requester string) []connect.PeerPresence {
	n.Service.mu.RLock()
	defer n.Service.mu.RUnlock()
	var peers []connect.PeerPresence
	for _, member := range m.Members {
		id := member.DeviceID
		if id == requester {
			continue
		}
		active := n.manager.Active(id)
		if active == nil || active.MigrationOnly || active.KeyGen != m.KeyGen {
			continue
		}
		report := connect.PeerPresence{DeviceID: id}
		if p := n.peers[id]; p.syncedKeyGen == m.KeyGen {
			report.SyncRevision = p.SyncedRevision
		}
		peers = append(peers, report)
	}
	return peers
}

// Consult the local manifest again after the round trip. A role in a
// remote status, or an old session that survived a rekey, grants no trust.
func (n *network) receiveStatus(ctx context.Context, s *transport.Session, reply *connect.StatusGetResponse, seq uint64) {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	m := state.Manifest
	if err != nil || s.MigrationOnly || reply.KeyGen != s.KeyGen || m.KeyGen != s.KeyGen || m.Admit(s.Peer) != nil || n.manager.Active(s.Peer.DeviceID) != s {
		return
	}
	id := s.Peer.DeviceID
	n.trackInput(s, m, seq, reply.AcceptsRemoteInput)
	n.learnDirect(ctx, s.Session, reply.DirectAddrs)
	local := state.Device.Identity.DeviceID()
	me, err := m.Member(local)
	primary, _ := m.Member(id)
	if err != nil || me.Role == connect.Primary || primary.Role != connect.Primary {
		return
	}
	now := n.cfg.Clock.Now()
	reports := make(map[string]peerPresence, len(reply.OnlinePeers))
	for _, report := range reply.OnlinePeers {
		if _, err := m.Member(report.DeviceID); err != nil || report.DeviceID == local || report.DeviceID == id {
			continue
		}
		reports[report.DeviceID] = peerPresence{epoch: s.Epoch, keyGen: s.KeyGen, syncRevision: report.SyncRevision, observedAt: now}
	}
	n.mu.Lock()
	if n.manager.Active(id) == s {
		// Each reply is a complete list, including an omitted empty list.
		if len(reports) == 0 {
			delete(n.presence, id)
		} else {
			n.presence[id] = reports
		}
	}
	n.mu.Unlock()
	n.notify()
}

// Only a live primary's report for this session and generation is usable.
// Keep indirect observations separate from direct routing and peer state.
func (n *network) reportedPresence(m group.GroupManifest) map[string]uint64 {
	now := n.cfg.Clock.Now()
	maxAge := 2*n.cfg.StatusInterval + 30*time.Second
	n.mu.Lock()
	defer n.mu.Unlock()
	online := make(map[string]uint64)
	for primary, reports := range n.presence {
		active := n.manager.Active(primary)
		member, err := m.Member(primary)
		if err != nil || member.Role != connect.Primary || active == nil || active.MigrationOnly || active.KeyGen != m.KeyGen {
			delete(n.presence, primary)
			continue
		}
		for id, p := range reports {
			if _, err := m.Member(id); err != nil || active.Epoch != p.epoch || p.keyGen != m.KeyGen || now.Sub(p.observedAt) > maxAge {
				delete(reports, id)
				continue
			}
			online[id] = max(online[id], p.syncRevision)
		}
		if len(reports) == 0 {
			delete(n.presence, primary)
		}
	}
	return online
}

func (n *network) notifySyncApplied() {
	n.notify()
	select {
	case n.primaryStatus <- struct{}{}:
	default:
	}
}

func (n *network) notifyTopology() {
	select {
	case n.topologyChanged <- struct{}{}:
	default:
	}
}

// Coalesce bursts while allowing a trailing update after an in-flight call.
// Each batch is bounded by the manifest size and uses only pinned sessions.
func (n *network) statusLoop() {
	for {
		toPrimaries := true
		select {
		case <-n.ctx.Done():
			return
		case <-n.primaryStatus:
		case <-n.topologyChanged:
			toPrimaries = false
		}
		n.sendStatus(toPrimaries)
	}
}

func (n *network) sendStatus(toPrimaries bool) {
	state, err := n.host.Snapshot(n.ctx)
	state.GroupKeys.Clear()
	if err != nil {
		return
	}
	m := state.Manifest
	local := state.Device.Identity.DeviceID()
	me, err := m.Member(local)
	if err != nil || !toPrimaries && (me.Role != connect.Primary || len(m.Members) < 3) {
		return
	}
	for _, peer := range m.Members {
		// Primary topology hints go to followers. Applied revisions go to primaries.
		if peer.DeviceID == local || (peer.Role == connect.Primary) != toPrimaries {
			continue
		}
		active := n.manager.Active(peer.DeviceID)
		if active == nil || active.MigrationOnly || active.KeyGen != m.KeyGen || !active.Healthy() {
			continue
		}
		n.queueStatus(active)
	}
}

// One worker per active stream, with one trailing wake. A slow peer cannot
// hold up an applied-revision notification to a different primary.
func (n *network) queueStatus(active *transport.Session) {
	n.mu.Lock()
	st := n.streams[active]
	if st == nil || n.ctx.Err() != nil {
		n.mu.Unlock()
		return
	}
	if st.sendingStatus {
		st.statusPending = true
		n.mu.Unlock()
		return
	}
	st.sendingStatus = true
	n.mu.Unlock()
	n.run(func() {
		for {
			n.pinnedStatus(active)
			n.mu.Lock()
			if !st.statusPending || n.streams[active] != st || n.ctx.Err() != nil {
				st.sendingStatus = false
				n.mu.Unlock()
				return
			}
			st.statusPending = false
			n.mu.Unlock()
		}
	})
}
