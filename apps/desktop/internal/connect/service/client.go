package service

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func (n *network) remember(s *transport.Session) {
	if s == nil {
		return
	}
	n.routeMu.Lock()
	defer n.routeMu.Unlock()
	id := s.Peer.DeviceID
	p, err := n.host.Peer(n.ctx, id)
	if err != nil {
		return
	}
	if s.Outbound && s.Route != transport.Relay {
		if remote, ok := s.RemoteAddr().(*net.TCPAddr); ok {
			a := remote.AddrPort()
			if transport.ValidateCandidates([]netip.AddrPort{a}) == nil {
				p.Routes = slices.DeleteFunc(p.Routes, func(v netip.AddrPort) bool { return v == a })
				p.Routes = append([]netip.AddrPort{a}, p.Routes...)
				p.Routes = p.Routes[:min(len(p.Routes), store.MaxPeerRoutes)]
			}
		}
	}
	_ = n.host.UpdatePeerRoutes(n.ctx, id, p.Routes, n.cfg.Clock.Now())
	_ = n.host.Record(n.ctx, store.SessionOpened)
}

func readReply(s *transport.Session, method connect.Method) (any, error) {
	data, err := connect.ReadFrame(s, connect.MaxSyncFrame)
	if err != nil {
		return nil, transport.ErrOffline
	}
	var msg connect.Message
	if connect.DecodeStrict(data, &msg) != nil {
		if e, err := connect.DecodeError(data); err == nil && e.Method == method {
			return nil, e.Code
		}
		return nil, connect.InvalidFrame
	}
	if msg.Method != method || msg.Validate(len(data)) != nil {
		return nil, connect.InvalidFrame
	}
	if method == connect.GroupManifestSync {
		// During migration the newer primary can request exactly the signed
		// sibling of its own rekey. No general RPC dispatcher runs on this path.
		if request, err := msg.DecodeRequest(); err == nil {
			return request, nil
		}
	}
	return msg.DecodeResponse()
}

func exchange(s *transport.Session, method connect.Method, req any) (any, error) {
	msg, err := message(method, req)
	if err != nil {
		return nil, err
	}
	if _, err := msg.DecodeRequest(); err != nil {
		if method != connect.GroupManifestSync {
			return nil, err
		}
		if _, err := msg.DecodeResponse(); err != nil {
			return nil, err
		}
	}
	if err := connect.WriteMessage(s, msg); err != nil {
		if err == connect.InvalidFrame {
			return nil, err
		}
		return nil, transport.ErrOffline
	}
	return readReply(s, method)
}

func (n *network) lockCall(ctx context.Context, id string) (func(), error) {
	n.mu.Lock()
	lock := n.calls[id]
	if lock == nil {
		lock = make(chan struct{}, 1)
		n.calls[id] = lock
	}
	n.mu.Unlock()
	select {
	case lock <- struct{}{}:
		return func() { <-lock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (n *network) call(ctx context.Context, id string, method connect.Method, req any) (any, error) {
	return n.callPeer(ctx, id, nil, method, req)
}

// A pinned call is best-effort delivery on the selected live session. Never
// redial it or let a direct push fail over to a relay after a mailbox upload.
func (n *network) callPeer(ctx context.Context, id string, pinned *transport.Session, method connect.Method, req any) (any, error) {
	unlock, err := n.lockCall(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return n.callPeerLocked(ctx, id, pinned, method, req)
}

// The caller holds lockCall(id), including across any route promotion.
func (n *network) callPeerLocked(ctx context.Context, id string, pinned *transport.Session, method connect.Method, req any) (any, error) {
	if n.deliveringRekey.Load() {
		return nil, connect.Busy
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return nil, err
	}
	if _, err := state.Manifest.Member(id); err != nil {
		return nil, err
	}
	if id == state.Device.Identity.DeviceID() {
		return nil, connect.NotAllowed
	}
	var failed transport.Route
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s := n.manager.Active(id)
		fresh := s == nil || s.KeyGen != state.Manifest.KeyGen
		if pinned != nil && (fresh || s != pinned) {
			return nil, transport.ErrOffline
		}
		if fresh {
			list, err := n.candidates(ctx, state, id, method != connect.StatusGet)
			if err != nil {
				return nil, err
			}
			if failed != "" {
				if slices.ContainsFunc(list, func(c transport.Candidate) bool { return c.Route != failed }) {
					list = slices.DeleteFunc(list, func(c transport.Candidate) bool { return c.Route == failed })
				}
			}
			n.Service.mu.RLock()
			pref := transport.Route(n.peers[id].PreferredRoute)
			n.Service.mu.RUnlock()
			s, err = n.manager.Dial(ctx, id, list, pref)
			if err != nil {
				return nil, err
			}
			if s.Outbound {
				n.remember(s)
			}
		}
		if !s.Begin() {
			continue
		}
		stop := context.AfterFunc(ctx, func() { s.NetConn().Close() })

		var reply any
		if s.MigrationOnly {
			_ = s.SetDeadline(time.Now().Add(30 * time.Second))
			err = n.migrate(ctx, s, state.Manifest.Generation)
		} else {
			reply, err = n.request(ctx, s, s.Outbound && !s.Healthy(), method, req)
		}

		stopped := stop()
		s.End()
		// A rejected local frame or a typed RPC error leaves the stream in
		// sync. The stream reader retires malformed wire traffic itself.
		if !stopped || s.MigrationOnly || err == transport.ErrOffline || err == connect.StaleGeneration {
			n.manager.Drop(s)
		}
		if !stopped || ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.MigrationOnly && err == nil {
			state.GroupKeys.Clear()
			state, err = n.host.Snapshot(ctx)
			if err != nil {
				return nil, err
			}
			continue
		}
		if err == transport.ErrOffline {
			failed = s.Route
			continue
		}
		return reply, err
	}
	return nil, transport.ErrOffline
}

func (n *network) request(ctx context.Context, s *transport.Session, fresh bool, method connect.Method, req any) (any, error) {
	st := n.stream(s, nil)
	if fresh && method != connect.SessionHello && method != connect.GroupRekey {
		hello, err := n.hello(ctx)
		if err != nil {
			return nil, err
		}
		v, err := st.call(ctx, connect.SessionHello, hello)
		if err != nil {
			return nil, err
		}
		h := connect.SessionHelloRequest(*v.(*connect.SessionHelloResponse))
		s.MarkHealthy()
		n.seen(s.Peer, h)
		n.observe(s, h)
		if method != connect.StatusGet && s.Route == transport.Relay && len(n.currentBindings()) != 0 {
			// A sync or update can be the first RPC after pairing.
			n.queueStatus(s)
		}
	}
	if method == connect.StatusGet {
		req = connect.StatusGetRequest{}
		if !st.legacyStatus {
			req = connect.StatusGetRequest{
				Capabilities: []string{connect.CapRoutesV1, connect.CapPresenceV1},
				DirectAddrs:  n.directAddrs(), SyncRevision: n.currentRevision(s.KeyGen),
			}
		}
	}
	v, err := st.call(ctx, method, req)
	if method == connect.StatusGet && err == connect.InvalidFrame && !st.legacyStatus {
		// rc.1 rejects extensions before dispatch but keeps the stream in
		// sync. Retry on this exact epoch and forget the result on EOF.
		st.legacyStatus = true
		v, err = st.call(ctx, method, connect.StatusGetRequest{})
	}
	if err != nil {
		return nil, err
	}
	switch r := v.(type) {
	case *connect.SessionHelloResponse:
		s.MarkHealthy()
		n.observe(s, connect.SessionHelloRequest(*r))
		n.seen(s.Peer, connect.SessionHelloRequest(*r))
	case *connect.StatusGetResponse:
		n.seen(s.Peer, r.SessionHelloRequest)
		if !st.legacyStatus {
			n.receiveStatus(ctx, s, r)
		}
	}
	return v, nil
}

func (n *network) migrate(ctx context.Context, s *transport.Session, from uint64) error {
	for {
		v, err := exchange(s, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: from})
		if err != nil {
			return err
		}
		page, ok := v.(*connect.GroupManifestSyncResponse)
		if !ok || page.FromGeneration+1 == from {
			// A reverse pull starts a fork merge. A signed page at our
			// generation replays a merge committed on a lost connection.
			return n.receiveMigrationFork(ctx, s, from, v)
		}
		if page.FromGeneration != from {
			return connect.StaleGeneration
		}
		if err := n.applyPage(ctx, *page); err != nil {
			return err
		}
		if !page.HasMore {
			break
		}
		from = page.NextGeneration
	}
	msg, err := connect.ReadMessage(s)
	if err != nil || msg.Method != connect.GroupRekey {
		return connect.InvalidFrame
	}
	req, err := msg.DecodeRequest()
	if err != nil {
		return err
	}
	n.change.Lock()
	defer n.change.Unlock()
	return n.applyPeerRekey(ctx, req.(*connect.GroupRekeyRequest), nil)
}

func (n *network) applyPage(ctx context.Context, p connect.GroupManifestSyncResponse) error {
	n.change.Lock()
	defer n.change.Unlock()
	if err := n.host.ApplyManifestPage(ctx, p); err != nil {
		return err
	}
	n.notify()
	if len(p.Chain) != 0 {
		n.wakeMonitor()
		n.hintPoll()
	}
	return nil
}

func (n *network) pullHistory(ctx context.Context, id string) error {
	for {
		state, err := n.host.Snapshot(ctx)
		state.GroupKeys.Clear()
		if err != nil {
			return err
		}
		from := state.Manifest.Generation
		v, err := n.call(ctx, id, connect.GroupManifestSync, connect.GroupManifestSyncRequest{FromGeneration: from})
		if err != nil {
			return err
		}
		page := v.(*connect.GroupManifestSyncResponse)
		if page.FromGeneration != from {
			return connect.StaleGeneration
		}
		if err := n.applyPage(ctx, *page); err != nil {
			return err
		}
		if !page.HasMore {
			return nil
		}
	}
}
