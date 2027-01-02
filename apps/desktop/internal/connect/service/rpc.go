package service

import (
	"context"
	"errors"
	"net"
	"runtime"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

func message(method connect.Method, body any) (connect.Message, error) {
	b, err := connect.CanonicalJSON(body)
	if err != nil {
		return connect.Message{}, connect.InvalidFrame
	}
	return connect.Message{Version: connect.ProtocolVersion, Method: method, Body: b}, nil
}

// Dispatch is for already authenticated streams. MigrationCatchUp's final
// compact beacon travels as a separate group.rekey frame in serve.
func (s *Service) Dispatch(ctx context.Context, session *crypto.Session, msg connect.Message) (connect.Message, error) {
	n, ctx, done, err := s.acquire(ctx)
	if err != nil {
		return connect.Message{}, err
	}
	defer done()
	reply, _, err := n.dispatch(ctx, session, msg)
	return reply, safe(err)
}

func (n *network) dispatch(ctx context.Context, session *crypto.Session, msg connect.Message) (connect.Message, *group.RekeyBeacon, error) {
	return n.dispatchStream(ctx, session, msg, nil)
}

func (n *network) dispatchStream(ctx context.Context, session *crypto.Session, msg connect.Message, st *stream) (connect.Message, *group.RekeyBeacon, error) {
	var empty connect.Message
	var winner *group.GroupManifest
	if st != nil {
		// A page can authorize only the very next request on this stream.
		winner, st.winner = st.winner, nil
	}
	req, err := msg.DecodeRequest()
	if err != nil && msg.Method == connect.GroupManifestSync {
		// W1 defines the signed page as the only wire shape carrying manifests.
		// An unsolicited single-step page is a push, never a history pull.
		req, err = msg.DecodeResponse()
	}
	if err != nil {
		return empty, nil, err
	}
	if answer, ok := req.(*connect.InputAnswerBody); ok {
		defer answer.Manual.Clear()
	}
	method := msg.Method
	page, isPage := req.(*connect.GroupManifestSyncResponse)
	proof := st != nil && isPage && st.isWinnerPage(page)
	if proof {
		// A forwarded winner, like the following rekey, requires a primary.
		method = connect.GroupRekey
	}
	if err := n.host.AuthorizeSession(ctx, session, method); err != nil {
		return empty, nil, err
	}
	var result any
	var beacon *group.RekeyBeacon
	if session.MigrationOnly {
		// The stale member may only pull. Never accept a mutation from an old key.
		v, ok := req.(*connect.GroupManifestSyncRequest)
		if !ok {
			return empty, nil, connect.NotAllowed
		}
		if n.deliveringRekey.Load() {
			return empty, nil, connect.Busy
		}
		result, beacon, err = n.host.MigrationCatchUp(ctx, session, v.FromGeneration)
	} else if method == connect.InputRequest || method == connect.InputAnswer || method == connect.InputCancel {
		if st == nil || st.s.Session != session {
			return empty, nil, connect.NotAllowed
		}
		result, err = n.handleInput(st, req)
	} else if proof {
		result, err = st.acceptWinner(ctx, page)
	} else {
		result, err = n.handle(ctx, session, req, winner)
	}
	if err != nil {
		return empty, nil, err
	}
	reply, err := message(msg.Method, result)
	if err != nil {
		return empty, nil, err
	}
	if _, err := reply.DecodeResponse(); err != nil {
		return empty, nil, err
	}
	return reply, beacon, nil
}

func (n *network) hello(ctx context.Context) (connect.SessionHelloRequest, error) {
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return connect.SessionHelloRequest{}, err
	}
	return n.helloFrom(ctx, state)
}

func (n *network) helloFrom(ctx context.Context, state store.State) (connect.SessionHelloRequest, error) {
	defer state.GroupKeys.Clear()
	m := state.Manifest
	h := connect.SessionHelloRequest{SuiteVersion: connect.SuiteVersion, Generation: m.Generation, ManifestDigest: m.Digest(), KeyGen: m.KeyGen, SyncRevision: n.currentRevision(m.KeyGen),
		Platform: runtime.GOOS, Arch: runtime.GOARCH, Version: "dev", Channel: connect.Stable, Capability: connect.ManualOnly}
	if u := n.cfg.Updater; u != nil {
		h.Version = u.CurrentVersion()
		h.Channel = u.Channel()
		h.Capability = u.Capability()
	}
	if b := n.cfg.Sync; b != nil {
		me, _, err := localMember(ctx, n.host, state)
		if err != nil {
			return h, err
		}
		status, err := b.Status(ctx, m.GroupID, me.Scope)
		h.Busy = err == nil && status.BusyRequests > 0
	}
	return h, h.Validate()
}

func (n *network) statusReply(ctx context.Context, session *crypto.Session, req connect.StatusGetRequest) (connect.StatusGetResponse, error) {
	var reply connect.StatusGetResponse
	seq := n.inputs.sequence.Add(1)
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return reply, err
	}
	m := state.Manifest
	if m.KeyGen != session.KeyGen {
		return reply, connect.StaleGeneration
	}
	me, err := m.Member(state.Device.Identity.DeviceID())
	if err != nil {
		return reply, err
	}
	id := session.Peer.DeviceID
	supportsInput := slices.Contains(req.Capabilities, connect.CapInputV1)
	if active := n.manager.Active(id); active != nil && active.Session == session {
		n.trackInput(active, m, seq, supportsInput && req.AcceptsRemoteInput)
	}
	reply.AcceptsRemoteInput = supportsInput && group.CanApproveInput(me.Role, n.allowInput.Load())
	if me.Role == connect.Primary && req.SyncRevision > 0 {
		n.seenRevision(id, session.KeyGen, req.SyncRevision)
		n.notify()
	}
	n.learnDirect(ctx, session, req.DirectAddrs)
	reply.SessionHelloRequest, err = n.helloFrom(ctx, state)
	if err != nil {
		return reply, err
	}
	if slices.Contains(req.Capabilities, connect.CapRoutesV1) {
		reply.DirectAddrs = n.directAddrs()
	}
	if slices.Contains(req.Capabilities, connect.CapPresenceV1) {
		if me.Role == connect.Primary {
			reply.OnlinePeers = n.onlinePeers(m, id)
		} else if peer, err := m.Member(id); err == nil && peer.Role == connect.Primary && len(m.Members) > 2 {
			// A primary can prompt a fresh pull on topology changes. Only
			// followers answer this hint, so the exchange stops here.
			if active := n.manager.Active(id); active != nil && active.Session == session {
				n.queueStatus(active)
			}
		}
	}
	return reply, nil
}

func (n *network) handle(ctx context.Context, session *crypto.Session, req any, winner *group.GroupManifest) (any, error) {
	switch v := req.(type) {
	case *connect.SessionHelloRequest:
		n.seen(session.Peer, *v)
		return n.hello(ctx)
	case *connect.StatusGetRequest:
		return n.statusReply(ctx, session, *v)
	case *connect.GroupManifestSyncRequest:
		return n.host.PullManifest(ctx, session, *v)
	case *connect.GroupManifestSyncResponse:
		if len(v.Chain) != 1 || v.HasMore {
			return nil, connect.InvalidFrame
		}
		var next group.GroupManifest
		data, err := connect.CanonicalJSON(v.Chain[0])
		if err != nil || connect.DecodeStrict(data, &next) != nil {
			return nil, connect.InvalidFrame
		}
		n.change.Lock()
		defer n.change.Unlock()
		if err := n.host.CommitAuthorizedManifest(ctx, session.Peer, v.FromGeneration, next); err != nil {
			// VerifyNext can flag a same-generation mismatch before checking the
			// signature. Only a verified, unmergeable pair can pause this host.
			if errors.Is(err, group.ErrForkDetected) && errors.Is(n.host.CheckFork(ctx, next), group.ErrForkDetected) {
				n.pauseFork()
			}
			return nil, err
		}
		n.manifestChanged(next)
		n.notify()
		n.wakeMonitor()
		n.hintPoll()
		return connect.GroupManifestSyncResponse{FromGeneration: next.Generation, NextGeneration: next.Generation, Chain: []connect.Manifest{}}, nil
	case *connect.GroupRekeyRequest:
		n.change.Lock()
		defer n.change.Unlock()
		if winner != nil {
			if len(v.Chain) != 0 || v.Manifest.KeyGen != session.KeyGen+2 || v.Manifest.Previous != winner.Digest() {
				return nil, connect.VerifyFailed
			}
		} else if v.Signature.SignerDeviceID != session.Peer.DeviceID {
			// An authenticated primary may forward the mailbox winner.
			// ApplyRekey verifies the original signer against our checkpoint,
			// or both signed branches for a two-key reconciliation.
			cur, err := n.host.Snapshot(ctx)
			defer cur.GroupKeys.Clear()
			if err != nil {
				return nil, err
			}
			m := cur.Manifest
			direct := v.Manifest.KeyGen == m.KeyGen+1 && v.Manifest.Previous == m.Digest()
			crossed := v.Manifest.KeyGen == m.KeyGen+2 && len(v.Chain) == 1 && v.Chain[0].Generation == m.Generation
			if v.Manifest.Generation != m.Generation+1 || !direct && !crossed {
				return nil, connect.NotAllowed
			}
		}
		if err := n.applyPeerRekey(ctx, v, winner); err != nil {
			return nil, err
		}
		return connect.GroupRekeyResponse{Generation: v.Manifest.Generation}, nil
	case *connect.SyncHeadRequest:
		return n.head(ctx, session.Peer.DeviceID, v.Mailbox)
	case *connect.SyncPullRequest:
		return n.packageFor(ctx, *v)
	case *connect.SyncPushRequest:
		n.change.Lock()
		defer n.change.Unlock()
		if err := n.receive(ctx, connect.SyncPackage(*v)); err != nil {
			return nil, err
		}
		return connect.SyncPushResponse{KeyGen: v.Header.KeyGen, SyncRevision: max(v.Header.SyncRevision, n.currentRevision(v.Header.KeyGen))}, nil
	case *connect.UpdatePlanRequest, *connect.UpdateStatusRequest:
		return n.update(ctx, session, v)
	case *connect.UpdateStartRequest, *connect.UpdateCancelRequest:
		reply, err := n.update(ctx, session, v)
		if err == nil {
			n.hintPoll()
		}
		return reply, err
	case *connect.GroupLeaveRequest:
		if err := n.leave(ctx, session.Peer.DeviceID); err != nil {
			return nil, err
		}
		return connect.GroupLeaveResponse{Accepted: true}, nil
	}
	return nil, connect.NotAllowed
}

func (n *network) applyPeerRekey(ctx context.Context, v *connect.GroupRekeyRequest, winner *group.GroupManifest) error {
	data, err := connect.CanonicalJSON(v)
	var b group.RekeyBeacon
	if err != nil || connect.DecodeStrict(data, &b) != nil {
		return connect.InvalidFrame
	}
	if winner != nil {
		err = n.host.ApplyReconciliation(ctx, *winner, b)
	} else {
		err = n.host.ApplyRekey(ctx, b)
	}
	if err != nil {
		// ApplyReconciliation authenticates the complete compact beacon
		// before reporting a conflict with the verified sibling.
		if errors.Is(err, store.ErrRekeyConflict) || winner != nil && errors.Is(err, group.ErrForkDetected) {
			n.pauseFork()
		}
		return err
	}
	n.changed(b.Manifest)
	n.hintPoll()
	return nil
}

func (n *network) serve(raw net.Conn, r transport.Route) {
	n.serveOn(raw, r, nil)
}

// Serialize the last check and promotion with refreshInterfaces and DropLocal.
// An off/on toggle may have reused the same IP and port on a new listener.
func (n *network) admitInbound(s *transport.Session, l *transport.Listener) bool {
	if l != nil {
		n.interfaceMu.Lock()
		defer n.interfaceMu.Unlock()
		if !slices.Contains(n.currentListeners(), l) || !n.present(l.Binding) {
			return false
		}
	}
	if s.MigrationOnly {
		return true
	}
	s.MarkHealthy()
	return n.manager.Activate(s)
}

func (n *network) serveOn(raw net.Conn, r transport.Route, l *transport.Listener) {
	s, err := n.manager.Accept(n.ctx, raw, r)
	if err != nil {
		if n.ctx.Err() == nil && !errors.Is(err, crypto.ErrPeerAborted) {
			_ = n.host.Record(n.ctx, store.SessionRejected)
			n.notify()
		}
		return
	}
	defer n.manager.Drop(s)
	_ = s.SetReadDeadline(time.Now().Add(r.AttemptTimeout()))
	first, err := connect.ReadMessage(s)
	if err != nil || !n.admitInbound(s, l) {
		clear(first.Body)
		return
	}
	if s.MigrationOnly {
		st := stream{n: n, s: s}
		for {
			if end, err := st.respondTo(first); end || err != nil {
				return
			}
			_ = s.SetReadDeadline(time.Now().Add(transport.AttemptTimeout))
			first, err = connect.ReadMessage(s)
			if err != nil {
				return
			}
		}
	}
	st := n.stream(s, &first)
	n.remember(s)
	<-st.done
}

func (st *stream) respondTo(msg connect.Message) (bool, error) {
	defer clear(msg.Body)
	n, s := st.n, st.s
	reply, beacon, dispatchErr := n.dispatchStream(n.ctx, s.Session, msg, st)
	// A sibling pull can race a rotation on the retiring stream. Reject
	// stale requests without prompting the peer to drop the stream before
	// the signed transition arrives.
	if !s.MigrationOnly && errors.Is(dispatchErr, connect.StaleGeneration) && n.deliveringRekey.Load() {
		dispatchErr = connect.Busy
	}
	if s.MigrationOnly && s.MigrationDepth == 1 && msg.Method == connect.GroupManifestSync && errors.Is(dispatchErr, connect.StaleGeneration) {
		reply, beacon, dispatchErr = n.migrationFork(s, msg)
	}
	// A stale-generation reply or accepted departure ends this epoch.
	// The peer's EOF can arrive before the final Write returns.
	stale := !s.MigrationOnly && errors.Is(dispatchErr, connect.StaleGeneration)
	if stale || dispatchErr == nil && msg.Method == connect.GroupLeave {
		s.MarkRetiring()
	}
	err := st.writeRPC(func() error {
		if dispatchErr != nil {
			return connect.WriteJSON(s, connect.MaxControlFrame, connect.ErrorResponse{Version: connect.ProtocolVersion, Method: msg.Method, Code: wireError(dispatchErr)})
		}
		if err := connect.WriteMessage(s, reply); err != nil || beacon == nil {
			return err
		}
		next, err := message(connect.GroupRekey, beacon)
		if err != nil {
			return err
		}
		return connect.WriteMessage(s, next)
	})
	if after := st.afterInputAck; after != nil {
		st.afterInputAck = nil
		after(dispatchErr == nil && err == nil)
	}
	if err != nil || beacon != nil {
		return beacon != nil, err
	}
	if dispatchErr != nil {
		return stale, nil
	}
	if msg.Method == connect.SyncPull {
		if v, e := reply.DecodeResponse(); e == nil {
			_ = n.ackPublished(n.ctx, connect.SyncPackage(*v.(*connect.SyncPullResponse)), nil)
		}
	}
	if msg.Method == connect.SessionHello {
		req, _ := msg.DecodeRequest()
		n.observe(s, *req.(*connect.SessionHelloRequest))
		n.queueStatus(s)
	}
	return msg.Method == connect.GroupRekey || msg.Method == connect.GroupLeave, nil
}
