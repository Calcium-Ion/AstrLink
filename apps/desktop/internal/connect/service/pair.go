package service

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/pairing"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type PairInviteView struct {
	URI       string            `json:"uri"`
	Role      connect.Role      `json:"role"`
	Scope     connect.SyncScope `json:"scope"`
	ExpiresAt time.Time         `json:"expires_at"`
}

func (PairInviteView) String() string   { return "[pairing invite]" }
func (PairInviteView) GoString() string { return "[pairing invite]" }

type PairJoinView struct {
	PeerName  string            `json:"peer_name"`
	Role      connect.Role      `json:"role"`
	Scope     connect.SyncScope `json:"scope"`
	Code      string            `json:"code"`
	ExpiresAt time.Time         `json:"expires_at"`
}

type pairAttempt struct {
	ctx                             context.Context
	cancel                          context.CancelFunc
	peerID                          string
	local                           netip.Addr
	view                            PairJoinView
	ready, done                     chan struct{}
	decision                        chan bool
	decided, joining, confirmChosen bool
	err                             error
}

// The full 128-bit W1 room remains in the ticket and proof transcript.
// Only a relay-compatible 60-bit rendezvous alias goes on the wire.
func roomAlias(room string) string {
	sum := sha256.Sum256([]byte("astrlink/connect-room/v1/" + room))
	return base32.StdEncoding.EncodeToString(sum[:])[:12]
}

func (n *network) beginPair(joining bool) (*pairAttempt, error) {
	s := n.Service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pair != nil || s.net != n {
		return nil, connect.Busy
	}
	ctx, cancel := context.WithTimeout(n.ctx, pairing.Lifetime)
	p := &pairAttempt{joining: joining, ctx: ctx, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), decision: make(chan bool, 1)}
	p.view.ExpiresAt = s.cfg.Clock.Now().Add(pairing.Lifetime)
	s.pair = p
	s.notify()
	return p, nil
}

func (n *network) finishPair(p *pairAttempt, err error) {
	p.cancel()
	s := n.Service
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pair == p {
		s.pair = nil
	}
	p.err = safe(err)
	close(p.done)
	s.notify()
}

// The signed membership change can commit even if the final pairing
// receipt is lost. Invalidate reviews at commit, before either peer waits.
func (n *network) commitPair(commit func() error) error {
	n.change.Lock()
	defer n.change.Unlock()
	if err := commit(); err != nil {
		return err
	}
	n.invalidateInputs(nil)
	state, err := n.host.Snapshot(n.ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return err
	}
	n.updateInputRole(state.Manifest)
	n.broadcastInputStatus()
	return nil
}

func (n *network) confirmPair(p *pairAttempt) pairing.Confirm {
	return func(ctx context.Context, c pairing.Confirmation) bool {
		n.Service.mu.Lock()
		p.peerID = c.Peer.DeviceID
		p.view.PeerName = c.Peer.Name
		p.view.Role = c.Role
		p.view.Scope = c.Scope
		p.view.Code = c.Code
		close(p.ready)
		n.notify()
		n.Service.mu.Unlock()
		select {
		case ok := <-p.decision:
			return ok
		case <-ctx.Done():
			return false
		}
	}
}

func (n *network) invite(ctx context.Context, role connect.Role, scope connect.SyncScope) (PairInviteView, error) {
	var empty PairInviteView
	if !role.Valid() || scope.Validate() != nil {
		return empty, connect.InvalidFrame
	}
	bindings := n.currentBindings()
	if n.tunnel == nil && len(bindings) == 0 {
		return empty, transport.ErrOffline
	}
	p, err := n.beginPair(false)
	if err != nil {
		return empty, err
	}
	started := false
	defer func() {
		if !started {
			n.finishPair(p, context.Canceled)
		}
	}()
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return empty, err
	}
	var addr netip.AddrPort
	var l *transport.Listener
	if n.tunnel == nil {
		opt := n.currentOptions()
		l, err = transport.Listen(p.ctx, bindings[0], 0, n.cfg.Interfaces, n.allowedLAN(opt), opt.approved...)
		if err != nil {
			return empty, err
		}
		addr = l.Address()
		n.Service.mu.Lock()
		p.local = addr.Addr()
		n.Service.mu.Unlock()
	}
	var inv *pairing.Invite
	var ticket pairing.Ticket
	var uri string
	var room *relayclient.Reservation
	defer func() {
		if !started {
			if inv != nil {
				inv.Cancel()
			}
			if room != nil {
				room.Close()
			}
			if l != nil {
				l.Close()
			}
		}
	}()
	err = n.host.PrepareInvite(ctx, func(host *store.Store) error {
		var err error
		inv, err = pairing.NewInvite(ctx, host, role, scope, addr)
		if err != nil {
			return err
		}
		uri, err = inv.URI()
		if err != nil {
			return err
		}
		ticket, err = pairing.ParseURI(uri)
		if err != nil {
			return err
		}
		if l == nil {
			stop := context.AfterFunc(ctx, p.cancel)
			room, err = n.tunnel.Reserve(p.ctx, roomAlias(ticket.Room), 0)
			if !stop() || ctx.Err() != nil {
				return context.Canceled
			}
			if err != nil {
				return err
			}
			// A retry after a wrong secret must never extend this deadline.
			ttl := room.ExpiresIn()
			limit := time.AfterFunc(ttl, p.cancel)
			context.AfterFunc(p.ctx, func() { limit.Stop() })
			deadline := n.cfg.Clock.Now().Add(ttl)
			n.Service.mu.Lock()
			if deadline.Before(p.view.ExpiresAt) {
				p.view.ExpiresAt = deadline
			}
			n.Service.mu.Unlock()
		}
		return p.ctx.Err()
	})
	if err != nil {
		return empty, err
	}
	if state.Manifest.Generation == 0 {
		n.signal()
		if n.box != nil {
			_ = n.poll(ctx)
		}
	}
	n.Service.mu.Lock()
	p.view.Role = role
	p.view.Scope = scope
	expires := p.view.ExpiresAt
	n.Service.mu.Unlock()
	started = true
	n.notify()
	n.run(func() {
		defer inv.Cancel()
		if l != nil {
			defer l.Close()
		}
		for {
			var raw net.Conn
			var e error
			if l != nil {
				raw, e = l.Accept()
			} else {
				raw, e = room.Wait()
			}
			if e == nil {
				e = inv.AcceptWithGuard(p.ctx, raw, n.confirmPair(p), n.commitPair)
			}
			if errors.Is(e, pairing.ErrInvalidSecret) {
				if l != nil {
					continue
				}
				room, e = n.tunnel.Reserve(p.ctx, roomAlias(ticket.Room), 0)
				if e == nil {
					continue
				}
			}
			if e == nil {
				n.signal()
				if l != nil {
					n.completeDirectPair(p, l, ticket)
				}
				n.announce(p.ctx)
			}
			n.finishPair(p, e)
			return
		}
	})
	return PairInviteView{uri, role, scope, expires}, nil
}

func (n *network) join(ctx context.Context, uri string) (PairJoinView, error) {
	var empty PairJoinView
	ticket, err := pairing.ParseURI(uri)
	if err != nil {
		return empty, err
	}
	if ticket.Room != "" && n.tunnel == nil {
		return empty, connect.NotAllowed
	}
	p, err := n.beginPair(true)
	if err != nil {
		return empty, err
	}
	n.run(func() {
		var raw net.Conn
		var e error
		if ticket.Room != "" {
			raw, e = n.tunnel.Join(p.ctx, roomAlias(ticket.Room))
		} else if c, ok := n.direct(ticket.Addr); ok {
			raw, e = c.Dial(p.ctx)
		} else {
			e = connect.NotAllowed
		}
		if e == nil {
			tokens, err := pairing.JoinWithGuard(p.ctx, n.host, ticket, raw, n.confirmPair(p), n.commitPair)
			tokens.Clear()
			e = err
		}
		if e == nil {
			n.signal()
			if ticket.Addr.IsValid() {
				n.completeDirectPair(p, nil, ticket)
			}
			if n.box != nil {
				_ = n.poll(p.ctx)
			} else if n.cfg.Sync != nil {
				_ = n.pull(p.ctx, ticket.Fingerprint)
			}
		}
		n.finishPair(p, e)
	})
	select {
	case <-ctx.Done():
		p.cancel()
		return empty, ctx.Err()
	case <-p.done:
		return empty, p.err
	case <-p.ready:
		n.Service.mu.RLock()
		defer n.Service.mu.RUnlock()
		return p.view, nil
	}
}

func (s *Service) sendDecision(ctx context.Context, accept bool) (*pairAttempt, error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pair
	if !accept {
		if p != nil {
			p.cancel()
		}
		return p, nil
	}
	if p == nil || s.net == nil || p.ctx.Err() != nil {
		return nil, connect.Expired
	}
	if p.view.Code == "" || p.decided {
		return nil, connect.NotAllowed
	}
	// The join callback is still blocked. Commit the safe default before
	// admitting membership, including for clients that never send a patch.
	if p.joining && p.view.Role == connect.Restricted && !p.confirmChosen && !s.settings.confirm {
		opt := s.settings
		opt.confirm = true
		if err := s.host.SaveSettings(ctx, opt.persistent(), nil, nil); err != nil {
			return nil, err
		}
		s.settings = opt
		s.net.confirm.Store(true)
	}
	p.decided = true
	p.decision <- true
	return p, nil
}

func (s *Service) decide(ctx context.Context, accept bool) error {
	p, err := s.sendDecision(ctx, accept)
	if err != nil || p == nil {
		return err
	}
	select {
	case <-ctx.Done():
		p.cancel()
		return ctx.Err()
	case <-p.done:
		if !accept {
			return nil
		}
		return p.err
	}
}

// On a direct invite the ticket port is temporary. Exchange just the two
// management ports on a short, freshly authenticated connection to that
// same invitation listener. Never accept an advertised host or a list of
// third-party destinations. Losing this hint cannot undo a committed join.
func (n *network) completeDirectPair(p *pairAttempt, l *transport.Listener, t pairing.Ticket) {
	ctx, cancel := context.WithTimeout(p.ctx, transport.AttemptTimeout)
	defer cancel()
	var s *crypto.Session
	if l != nil {
		stop := context.AfterFunc(ctx, func() { l.Close() })
		defer stop()
		raw, err := l.Accept()
		if err != nil {
			return
		}
		s, err = n.host.AcceptGroup(ctx, raw)
		if err != nil {
			return
		}
	} else {
		candidate, ok := n.direct(t.Addr)
		if !ok {
			return
		}
		state, err := n.host.Snapshot(ctx)
		defer state.GroupKeys.Clear()
		if err != nil {
			return
		}
		raw, err := candidate.Dial(ctx)
		if err != nil {
			return
		}
		s, err = crypto.DialGroup(ctx, raw, state.Device, t.Fingerprint, state.GroupKey, state.Manifest.Admit)
		if err != nil {
			return
		}
		s.KeyGen = state.Manifest.KeyGen
	}
	defer s.NetConn().Close()
	if s.MigrationOnly || s.Peer.DeviceID != p.peerID || n.host.AuthorizeSession(ctx, s, connect.SessionHello) != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { s.NetConn().Close() })
	defer stop()
	local := s.LocalAddr().(*net.TCPAddr).AddrPort().Addr()
	remote := s.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()
	type hint struct {
		Port uint16 `json:"port"`
	}
	for _, listener := range n.currentListeners() {
		if listener.Address().Addr() != local {
			continue
		}
		if connect.WriteJSON(s, connect.MaxControlFrame, hint{listener.Address().Port()}) != nil {
			return
		}
		var peer hint
		if connect.ReadJSON(s, connect.MaxControlFrame, &peer) != nil {
			return
		}
		addr := netip.AddrPortFrom(remote, peer.Port)
		if !listener.Binding.Allows(addr) {
			return
		}
		_ = n.host.UpdatePeerRoutes(ctx, s.Peer.DeviceID, []netip.AddrPort{addr}, n.cfg.Clock.Now())
		return
	}
}
