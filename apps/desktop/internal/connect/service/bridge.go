package service

import (
	"context"
	"strings"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

// Bridge deliberately does not embed Service or expose the store or transports.
type Bridge struct{ s *Service }

func (s *Service) Bridge() *Bridge { return &Bridge{s} }

// Manual refresh requests fresh peer status. Passive UI events and command
// results use snapshot directly so a status response cannot trigger a loop.
func (b *Bridge) GetSnapshot(ctx context.Context) (ConnectSnapshot, error) {
	v, err := b.s.snapshot(ctx)
	if err == nil && v.Enabled && !v.Paused && len(v.Peers) != 0 {
		b.s.mu.RLock()
		if n := b.s.net; n != nil {
			n.refreshPeers()
		}
		b.s.mu.RUnlock()
	}
	return v, err
}

func (b *Bridge) result(ctx context.Context, err error) (ConnectSnapshot, error) {
	if err != nil {
		return ConnectSnapshot{}, safe(err)
	}
	b.s.notify()
	return b.s.snapshot(ctx)
}

func (b *Bridge) Enable(ctx context.Context, mode string) (ConnectSnapshot, error) {
	return b.result(ctx, b.s.enable(ctx, mode))
}

func (b *Bridge) Disable(ctx context.Context, clearPairing bool) (ConnectSnapshot, error) {
	return b.result(ctx, b.s.disable(ctx, clearPairing))
}

func (b *Bridge) ClearActivities(ctx context.Context) (ConnectSnapshot, error) {
	return b.result(ctx, b.s.clearActivities(ctx))
}

func (b *Bridge) UpdateSettings(ctx context.Context, patch ConnectSettingsPatch) (ConnectSnapshot, error) {
	return b.result(ctx, b.s.patch(ctx, patch))
}

func withNetwork[T any](ctx context.Context, s *Service, fn func(*network, context.Context) (T, error)) (T, error) {
	n, ctx, done, err := s.acquire(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	defer done()
	v, err := fn(n, ctx)
	return v, safe(err)
}

func (b *Bridge) change(ctx context.Context, fn func(*network, context.Context) error) (ConnectSnapshot, error) {
	_, err := withNetwork(ctx, b.s, func(n *network, ctx context.Context) (struct{}, error) { return struct{}{}, fn(n, ctx) })
	return b.result(ctx, err)
}

func (b *Bridge) RenameDevice(ctx context.Context, deviceID, name string) (ConnectSnapshot, error) {
	name = strings.TrimSpace(name)
	if deviceID == "" || !crypto.ValidDeviceName(name) {
		return ConnectSnapshot{}, connect.InvalidFrame
	}
	return b.change(ctx, func(n *network, c context.Context) error {
		return n.mutate(c, func(group.GroupManifest) (group.RekeyBeacon, error) {
			return n.host.Rename(c, deviceID, name)
		})
	})
}

func (b *Bridge) SetDeviceRole(ctx context.Context, deviceID, role string, scope *connect.SyncScope) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error { return n.setRole(c, deviceID, connect.Role(role), scope) })
}

func (b *Bridge) SetDeviceScope(ctx context.Context, deviceID string, scope connect.SyncScope) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error {
		if scope.Validate() != nil {
			return connect.InvalidFrame
		}
		state, err := n.host.Snapshot(c)
		defer state.GroupKeys.Clear()
		if err != nil {
			return err
		}
		if deviceID == state.Device.Identity.DeviceID() {
			n.change.Lock()
			defer n.change.Unlock()
			err := n.saveWithScope(c, deviceID, &scope, func() error {
				return n.host.SetLocalScopeOverride(c, &scope)
			})
			if err == nil {
				n.refreshPeers()
			}
			return err
		}
		return n.mutate(c, func(m group.GroupManifest) (group.RekeyBeacon, error) {
			member, err := m.Member(deviceID)
			if err != nil {
				return group.RekeyBeacon{}, err
			}
			return n.host.SetRole(c, deviceID, member.Role, scope)
		})
	})
}

func (b *Bridge) SetDeviceRoutePreference(ctx context.Context, deviceID, route string) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error {
		if route != "auto" && !transport.Route(route).Valid() {
			return connect.InvalidFrame
		}
		state, err := n.host.Snapshot(c)
		defer state.GroupKeys.Clear()
		if err != nil {
			return err
		}
		if _, err := state.Manifest.Member(deviceID); err != nil || deviceID == state.Device.Identity.DeviceID() {
			return connect.NotAllowed
		}
		n.Service.mu.Lock()
		p := n.peers[deviceID]
		p.PreferredRoute = route
		n.peers[deviceID] = p
		n.mu.Lock()
		if st := n.streams[n.manager.Active(deviceID)]; st != nil && st.stopProbes != nil {
			st.stopProbes()
		}
		n.wrongPeerEpoch++
		for key := range n.wrongPeers {
			if key.peer == deviceID {
				delete(n.wrongPeers, key)
			}
		}
		n.mu.Unlock()
		// Serialize the active-session check and drop with probe promotion.
		n.manager.ResetCooldown(deviceID)
		if s := n.manager.Active(deviceID); s != nil && route != "auto" && string(s.Route) != route {
			n.manager.Drop(s)
		}
		n.Service.mu.Unlock()
		n.wakePeer(deviceID)
		return nil
	})
}

func (b *Bridge) StartPairInvite(ctx context.Context, role string, scope connect.SyncScope) (PairInviteView, error) {
	return withNetwork(ctx, b.s, func(n *network, c context.Context) (PairInviteView, error) {
		return n.invite(c, connect.Role(role), scope)
	})
}

func (b *Bridge) CancelPair(ctx context.Context) (ConnectSnapshot, error) {
	return b.result(ctx, b.s.decide(ctx, false))
}

func (b *Bridge) ConfirmPair(ctx context.Context, accept bool) (ConnectSnapshot, error) {
	return b.result(ctx, b.s.decide(ctx, accept))
}

func (b *Bridge) JoinWithPairURI(ctx context.Context, uri string) (PairJoinView, error) {
	return withNetwork(ctx, b.s, func(n *network, c context.Context) (PairJoinView, error) { return n.join(c, uri) })
}

func (b *Bridge) RemoveDevice(ctx context.Context, deviceID string) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error {
		return n.mutate(c, func(group.GroupManifest) (group.RekeyBeacon, error) { return n.host.Remove(c, deviceID) })
	})
}

func (b *Bridge) ManualRekey(ctx context.Context) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error {
		return n.mutate(c, func(group.GroupManifest) (group.RekeyBeacon, error) { return n.host.Rekey(c) })
	})
}

func (b *Bridge) SyncNow(ctx context.Context, deviceID string) (SyncTriggerResult, error) {
	return withNetwork(ctx, b.s, func(n *network, c context.Context) (SyncTriggerResult, error) { return n.syncNow(c, deviceID, false) })
}

func (b *Bridge) ResolveSyncProposal(ctx context.Context, proposalID string, approve bool) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error { return n.resolve(c, proposalID, approve) })
}

func (b *Bridge) PlanBatchUpdate(ctx context.Context, strategy string, deviceIDs []string) (BatchUpdatePlan, error) {
	return withNetwork(ctx, b.s, func(n *network, c context.Context) (BatchUpdatePlan, error) {
		return n.batch(c, strategy, deviceIDs, false, false)
	})
}

func (b *Bridge) StartBatchUpdate(ctx context.Context, strategy string, deviceIDs []string, queueOffline bool) (BatchUpdateResult, error) {
	return withNetwork(ctx, b.s, func(n *network, c context.Context) (BatchUpdateResult, error) {
		plan, err := n.batch(c, strategy, deviceIDs, true, queueOffline)
		return BatchUpdateResult(plan), err
	})
}

func (b *Bridge) CancelRemoteUpdate(ctx context.Context, deviceID, operationID string) (ConnectSnapshot, error) {
	return b.change(ctx, func(n *network, c context.Context) error { return n.cancelRemote(c, deviceID, operationID) })
}
