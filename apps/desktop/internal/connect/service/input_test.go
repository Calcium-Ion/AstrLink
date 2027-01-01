package service

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
)

type testRemoteReview struct {
	ctx                 context.Context
	req                 connect.InputRequestBody
	id, name, role, pin string
	answer              func(connect.InputAnswerBody) error
}

type inputWindow struct {
	opened   chan testRemoteReview
	reserved chan testRemoteReview
	hold     <-chan struct{}
}

func newInputWindow() *inputWindow { return &inputWindow{opened: make(chan testRemoteReview, 8)} }

func (h *inputWindow) ReserveRemoteInput(ctx context.Context, req connect.InputRequestBody, view credentialbroker.BrokerApproval, answer func(connect.InputAnswerBody) error) (func(), bool) {
	r := testRemoteReview{ctx, req, view.RemoteDeviceID, view.RemoteDeviceName, view.RemoteDeviceRole, view.RemoteFingerprint, answer}
	if h.reserved != nil {
		h.reserved <- r
	}
	if h.hold != nil {
		select {
		case <-h.hold:
		case <-ctx.Done():
			return nil, false
		}
	}
	return func() {
		select {
		case h.opened <- r:
		case <-ctx.Done():
		}
	}, false
}

func (h *inputWindow) next(t *testing.T, ctx context.Context, done <-chan struct{}) testRemoteReview {
	t.Helper()
	select {
	case r := <-h.opened:
		return r
	case <-done:
		t.Fatal("all approvers exited before presentation")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	return testRemoteReview{}
}

func (r testRemoteReview) reply(decision string) connect.InputAnswerBody {
	a := connect.InputAnswerBody{RequestID: r.req.RequestID, KeyGen: r.req.KeyGen, Decision: decision}
	if decision == "allow" {
		a.Manual = &connect.InputManual{Secret: []byte("test-key")}
	}
	return a
}

func inputView() credentialbroker.BrokerApproval {
	return credentialbroker.BrokerApproval{Host: "api.example.com", Resource: "/v1", Reason: "Read reports", Scheme: "bearer", Sources: []string{"manual"}, Expires: time.Now().Add(time.Minute).UnixMilli()}
}

func inputContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func waitInput(t *testing.T, ctx context.Context, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("input did not finish", ctx.Err())
	}
}

func inputConsent(t *testing.T, d *device, on bool) {
	t.Helper()
	n := d.s.net
	snap, err := d.UpdateSettings(t.Context(), ConnectSettingsPatch{LocalAllowRemoteInputApproval: &on})
	must(t, err)
	if n != d.s.net || n.allowInput.Load() != on || snap.LocalAllowRemoteInputApproval != on {
		t.Fatal("input setting restarted network or did not apply")
	}
}

func TestInputRC2StatusSameStream(t *testing.T) { testStatusTier(t, statusRC2) }

func TestInputStatusAndPolicy(t *testing.T) {
	ctx := inputContext(t)
	h := newInputWindow()
	cfg := Config{Clock: isolatedClock(), RemoteInputHandler: h}
	a, b := joined(t, cfg, connect.Follower)
	ungrouped := newDevice(t, cfg, "third")
	for _, d := range []*device{b, ungrouped} {
		if _, err := d.UpdateSettings(ctx, ConnectSettingsPatch{LocalAllowRemoteInputApproval: new(true)}); err != connect.NotAllowed {
			t.Fatal("unauthorized setting", err)
		}
	}
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	n := b.s.net
	s := n.manager.Active(a.id)
	peer := a.s.net.manager.Active(b.id)
	for _, caps := range [][]string{nil, {connect.CapRoutesV1}, {connect.CapInputV1}} {
		v, err := a.s.net.statusReply(ctx, peer.Session, connect.StatusGetRequest{Capabilities: caps})
		must(t, err)
		if v.AcceptsRemoteInput != (len(caps) > 0 && caps[0] == connect.CapInputV1) {
			t.Fatal("unexpected capability disclosure")
		}
	}
	seq := n.inputs.sequence.Add(1)
	count, done := b.s.ForwardPrivateInput(ctx, inputView(), func(credentialbroker.BrokerAnswer) error { return nil })
	if count != 1 {
		t.Fatal("missing current status negotiation")
	}
	r := h.next(t, ctx, done)
	inputConsent(t, a, false)
	waitInput(t, ctx, r.ctx.Done())
	waitInput(t, ctx, done)
	st := checkpoint(t, b)
	defer st.GroupKeys.Clear()
	n.trackInput(s, st.Manifest, seq, true)
	if n.manager.Active(a.id) != s || !s.Healthy() {
		t.Fatal("setting closed stream")
	}
	if count, _ := b.s.ForwardPrivateInput(ctx, inputView(), func(credentialbroker.BrokerAnswer) error { return nil }); count != 0 {
		t.Fatal("late response undid opt-out")
	}
	if err := r.answer(r.reply("deny")); err == nil {
		t.Fatal("revoked window submitted")
	}
}

func TestInputEncryptedDecisions(t *testing.T) {
	ctx := inputContext(t)
	box := new(memoryBox)
	cfg := offlineRelayConfig(t, box)
	h := newInputWindow()
	cfg.RemoteInputHandler = h
	a, b := joined(t, cfg, connect.Follower)
	// Keep the mailbox enabled, with the normal initial sync export disabled.
	// Any PUT measured here would therefore come from the review flow.
	for _, d := range []*device{a, b} {
		_, err := d.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
		must(t, err)
	}
	a.enable(t, "relay")
	b.enable(t, "relay")
	inputConsent(t, a, true)
	linkRoute(t, ctx, b, a, transport.Relay)
	origin := b.snapshot(t)
	for _, decision := range []string{"allow", "deny", "dismiss"} {
		committed := make(chan credentialbroker.BrokerAnswer, 2)
		count, done := b.s.ForwardPrivateInput(ctx, inputView(), func(a credentialbroker.BrokerAnswer) error { committed <- a; return nil })
		if count != 1 {
			t.Fatal("expected one approver", count)
		}
		r := h.next(t, ctx, done)
		if r.id != b.id || r.role != "follower" || r.pin != origin.LocalFingerprint || r.name != origin.LocalDeviceName {
			t.Fatal("wrong device metadata")
		}
		if decision == "allow" {
			extra := r.req
			extra.RequestID = store.NewOperationID().String()
			if _, err := b.s.net.callPeer(ctx, a.id, b.s.net.manager.Active(a.id), connect.InputRequest, extra); err != connect.Busy {
				t.Fatal("second window", err)
			}
		}
		ack := r.reply(decision)
		must(t, r.answer(ack))
		waitInput(t, ctx, done)
		waitInput(t, ctx, r.ctx.Done())
		if ack.Manual != nil && !bytes.Equal(ack.Manual.Secret, make([]byte, len("test-key"))) {
			t.Fatal("wire secret retained")
		}
		select {
		case got := <-committed:
			if decision == "dismiss" || decision == "allow" && (got.Source != "manual" || got.Secret != "test-key") || decision == "deny" && got.Source != "deny" {
				t.Fatal("wrong decision")
			}
		default:
			if decision != "dismiss" {
				t.Fatal("lost decision")
			}
		}
		if err := r.answer(r.reply("deny")); err == nil {
			t.Fatal("accepted second answer")
		}
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	if box.writes != 0 {
		t.Fatal("private input touched mailbox", box.writes)
	}
}

func TestInputLateAckPinnedCancel(t *testing.T) {
	ctx := inputContext(t)
	release := make(chan struct{})
	h := newInputWindow()
	h.hold = release
	h.reserved = make(chan testRemoteReview, 1)
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	s := b.s.net.manager.Active(a.id)
	review, cancel := context.WithCancel(ctx)
	_, done := b.s.ForwardPrivateInput(review, inputView(), func(credentialbroker.BrokerAnswer) error { t.Error("unexpected decision"); return nil })
	var r testRemoteReview
	select {
	case r = <-h.reserved:
	case <-h.opened:
		t.Fatal("presented before request ACK")
	case <-done:
		t.Fatal("request ended before reservation")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	waitInput(t, ctx, done)
	if r.ctx.Err() != nil || s != b.s.net.manager.Active(a.id) {
		t.Fatal("cancellation interrupted in-flight ACK")
	}
	close(release)
	waitInput(t, ctx, r.ctx.Done())
	if s != b.s.net.manager.Active(a.id) || !s.Healthy() {
		t.Fatal("lost shared stream")
	}
	_, err := b.s.net.callPeer(ctx, a.id, s, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
}

func TestInputFirstPrimaryWins(t *testing.T) {
	for _, decision := range []string{"allow", "deny", "dismiss"} {
		t.Run(decision, func(t *testing.T) {
			ctx := inputContext(t)
			first, last := newInputWindow(), newInputWindow()
			cfg := Config{Clock: isolatedClock(), RemoteInputHandler: first}
			a, b := joined(t, cfg, connect.Follower)
			cfg.RemoteInputHandler = last
			c := newDevice(t, cfg, "charlie")
			state, peer := checkpoint(t, a), checkpoint(t, c)
			defer state.GroupKeys.Clear()
			defer peer.GroupKeys.Clear()
			history, err := a.s.host.ActiveHistory(ctx, state.Manifest.KeyGen)
			must(t, err)
			m, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: peer.Device.Public(), Role: connect.Primary, Scope: group.DefaultScope(connect.Primary)})
			must(t, err)
			must(t, a.s.host.CommitManifest(ctx, m))
			must(t, b.s.host.CommitManifest(ctx, m))
			must(t, c.s.host.Join(ctx, m, state.GroupKeys, a.id, history...))
			c.enable(t, "direct_only")
			inputConsent(t, a, true)
			inputConsent(t, c, true)
			linkMesh(t, ctx, b, a)
			linkMesh(t, ctx, b, c)
			var commits atomic.Int32
			count, done := b.s.ForwardPrivateInput(ctx, inputView(), func(credentialbroker.BrokerAnswer) error { commits.Add(1); return nil })
			if count != 2 {
				t.Fatal("approvers", count)
			}
			x, y := first.next(t, ctx, done), last.next(t, ctx, done)
			if x.req.RequestID == y.req.RequestID {
				t.Fatal("shared peer request ID")
			}
			spoof := y.reply("deny")
			reply, err := a.s.net.callPeer(ctx, b.id, a.s.net.manager.Active(b.id), connect.InputAnswer, spoof)
			must(t, err)
			if reply.(*connect.InputAck).Accepted || commits.Load() != 0 {
				t.Fatal("cross-peer spoof")
			}
			must(t, x.answer(x.reply(decision)))
			if decision == "dismiss" {
				if commits.Load() != 0 || y.ctx.Err() != nil {
					t.Fatal("dismiss canceled sibling")
				}
				must(t, y.answer(y.reply("allow")))
			} else {
				waitInput(t, ctx, y.ctx.Done())
				if err := y.answer(y.reply("deny")); err == nil {
					t.Fatal("loser still active")
				}
			}
			waitInput(t, ctx, done)
			if commits.Load() != 1 {
				t.Fatal("non-atomic decision")
			}
		})
	}
}

func TestInputRestrictedAndDemotion(t *testing.T) {
	ctx := inputContext(t)
	h := newInputWindow()
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	decide := func(credentialbroker.BrokerAnswer) error { t.Error("unexpected commit"); return nil }
	_, done := b.s.ForwardPrivateInput(ctx, inputView(), decide)
	r := h.next(t, ctx, done)
	v, err := a.SetDeviceRole(ctx, b.id, string(connect.Restricted), nil)
	must(t, err)
	if v.KeyGen != r.req.KeyGen {
		t.Fatal("expected same-key change")
	}
	waitInput(t, ctx, r.ctx.Done())
	waitInput(t, ctx, done)
	if err := r.answer(r.reply("allow")); err == nil {
		t.Fatal("demoted request committed")
	}
	if _, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalAllowRemoteInputApproval: new(true)}); err != connect.NotAllowed {
		t.Fatal("restricted opt-in", err)
	}
	for _, pair := range [][2]*device{{a, b}, {b, a}} {
		from, to := pair[0], pair[1]
		if count, _ := from.s.ForwardPrivateInput(ctx, inputView(), decide); count != 0 {
			t.Fatal("restricted eligible")
		}
		s := from.s.net.manager.Active(to.id)
		if s == nil {
			t.Fatal("same-key session dropped")
		}
		if _, err := from.s.net.callPeer(ctx, to.id, s, connect.InputRequest, r.req); err != connect.NotAllowed {
			t.Fatal("restricted input", err)
		}
	}
}

func TestInputBurstAndReplay(t *testing.T) {
	ctx := inputContext(t)
	h := newInputWindow()
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	var prior connect.InputRequestBody
	plan := &agentinput.Request{Kind: agentinput.Terminal, Program: "/usr/bin/tool", Reason: "Connect"}
	for step := range 6 {
		id := "step" + strconv.Itoa(step)
		plan.Fields = append(plan.Fields, agentinput.Field{ID: id, Label: id, Type: "secret"})
		plan.Prompts = append(plan.Prompts, agentinput.PromptSpec{Field: id, Via: agentinput.Stdin, Match: id + ":"})
		plan.Destinations = append(plan.Destinations, agentinput.Destination{Kind: agentinput.Prompt, Position: step + 1})
	}
	plan.Prompt = &plan.Prompts[0]
	for step := range 6 {
		v := inputView()
		v.Input = plan.ReviewStep(step)
		v.Fields = v.Input.Fields
		v.Host, v.RemoteResource, v.Scheme = plan.Program, "Linux", "fields"
		_, done := b.s.ForwardPrivateInput(ctx, v, func(a credentialbroker.BrokerAnswer) error {
			if !a.TrustProgram || len(a.Values) != 1 || a.Values[0] != "test" {
				t.Error("lost terminal binding")
			}
			return nil
		})
		r := h.next(t, ctx, done)
		if r.req.View.Command.PromptCount != 6 || r.req.View.Command.Destinations[0].Position != step+1 {
			t.Fatal("wrong terminal step")
		}
		ans := r.reply("allow")
		ans.Manual = &connect.InputManual{TrustProgram: true, Values: [][]byte{[]byte("test")}}
		must(t, r.answer(ans))
		waitInput(t, ctx, done)
		prior = r.req
		if step == 0 {
			b.s.net.manager.Drop(b.s.net.manager.Active(a.id))
			linkMesh(t, ctx, b, a)
			if _, err := b.s.net.callPeer(ctx, a.id, b.s.net.manager.Active(a.id), connect.InputRequest, prior); err != connect.NotAllowed {
				t.Fatal("replay after reconnect", err)
			}
		}
	}
	prior.RequestID = store.NewOperationID().String()
	if _, err := b.s.net.callPeer(ctx, a.id, b.s.net.manager.Active(a.id), connect.InputRequest, prior); err != connect.RateLimited {
		t.Fatal("seventh request", err)
	}
}

func TestInputGlobalRateBudget(t *testing.T) {
	var limits inputLimits
	now := time.Now()
	for i := range 13 {
		b := &inputBinding{peer: store.NewOperationID().String(), id: store.NewOperationID().String(), deadline: now.Add(time.Minute)}
		err := limits.admit(b, now)
		if i < 12 {
			must(t, err)
			continue
		}
		if err != connect.RateLimited || len(limits.peers) != 12 {
			t.Fatal("global budget or rejected peer retained")
		}
		must(t, limits.admit(b, now.Add(5*time.Second)))
	}
}

func TestInputTrustBoundary(t *testing.T) {
	for _, event := range []string{"disconnect", "rekey", "fork", "vault", "opt-out"} {
		t.Run(event, func(t *testing.T) {
			ctx := inputContext(t)
			h := newInputWindow()
			a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Primary)
			inputConsent(t, a, true)
			linkMesh(t, ctx, b, a)
			count, done := b.s.ForwardPrivateInput(ctx, inputView(), func(credentialbroker.BrokerAnswer) error { t.Error("accepted stale input"); return nil })
			if count != 1 {
				t.Fatal("expected primary to primary approval")
			}
			r := h.next(t, ctx, done)
			switch event {
			case "disconnect":
				b.s.net.manager.Drop(b.s.net.manager.Active(a.id))
			case "rekey":
				_, err := b.SetDeviceRole(ctx, a.id, string(connect.Follower), nil)
				must(t, err)
				if a.snapshot(t).LocalAllowRemoteInputApproval || a.s.net.allowInput.Load() {
					t.Fatal("demoted approver retained consent")
				}
			case "fork":
				a.s.net.pauseFork()
			case "vault":
				a.s.net.pauseLockedVault()
			case "opt-out":
				inputConsent(t, a, false)
			}
			waitInput(t, ctx, r.ctx.Done())
			waitInput(t, ctx, done)
			late := r.reply("allow")
			if r.answer(late) == nil || !bytes.Equal(late.Manual.Secret, make([]byte, len("test-key"))) {
				t.Fatal("late answer escaped")
			}
		})
	}
}

func TestInputReservationAckFailure(t *testing.T) {
	ctx := inputContext(t)
	h := newInputWindow()
	h.reserved = make(chan testRemoteReview, 1)
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	state := checkpoint(t, b)
	defer state.GroupKeys.Clear()
	n := a.s.net
	for _, written := range []bool{false, true} {
		req, ok, err := credentialbroker.ExportRemoteInput(inputView(), store.NewOperationID().String(), state.Manifest.KeyGen, state.Manifest.Digest())
		if err != nil || !ok {
			t.Fatal("export failed", err)
		}
		st := &stream{n: n, s: n.manager.Active(b.id)}
		ack, err := n.presentInput(st, req)
		if err != nil || !ack.Accepted || st.afterInputAck == nil || len(h.opened) != 0 || len(h.reserved) != 1 {
			t.Fatal("request not reserved exclusively before ACK", err)
		}
		r := <-h.reserved
		st.afterInputAck(written)
		if !written {
			waitInput(t, ctx, r.ctx.Done())
			if len(h.opened) != 0 {
				t.Fatal("failed ACK opened window")
			}
		} else if len(h.opened) != 1 || (<-h.opened).ctx != r.ctx {
			t.Fatal("incorrect presentation after ACK")
		}
	}
}

func TestInputDenyLockTimeoutRetry(t *testing.T) {
	// One attempt must exhaust the 10-second per-peer call wait while the
	// one-minute approval remains live.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	h := newInputWindow()
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	decisions := make(chan string, 2)
	_, done := b.s.ForwardPrivateInput(ctx, inputView(), func(v credentialbroker.BrokerAnswer) error {
		decisions <- v.Source
		return nil
	})
	r := h.next(t, ctx, done)
	unlock, err := a.s.net.lockCall(ctx, b.id)
	must(t, err)
	err = r.answer(r.reply("deny"))
	unlock()
	if err != context.DeadlineExceeded || r.ctx.Err() != nil {
		t.Fatal("per-peer timeout retired a live review", err, r.ctx.Err())
	}
	select {
	case <-done:
		t.Fatal("origin stopped waiting after a failed send")
	case <-decisions:
		t.Fatal("decision committed before retry")
	default:
	}
	must(t, r.answer(r.reply("deny")))
	waitInput(t, ctx, done)
	waitInput(t, ctx, r.ctx.Done())
	if len(decisions) != 1 || <-decisions != "deny" {
		t.Fatal("retry did not deliver exactly one denial")
	}
}

func TestInputExpiryDuringAckPreservesStream(t *testing.T) {
	ctx := inputContext(t)
	h := newInputWindow()
	h.reserved = make(chan testRemoteReview, 1)
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	linkMesh(t, ctx, b, a)
	s := b.s.net.manager.Active(a.id)
	peer := a.s.net.manager.Active(b.id)
	n := a.s.net
	n.mu.Lock()
	st := n.streams[peer]
	n.mu.Unlock()

	// Let the request cross the wire but hold the reply writer until the
	// actual approval deadline has passed on both sides.
	st.write.Lock()
	release := sync.OnceFunc(st.write.Unlock)
	defer release()
	v := inputView()
	v.Expires = time.Now().Add(time.Second).UnixMilli()
	_, done := b.s.ForwardPrivateInput(ctx, v, func(credentialbroker.BrokerAnswer) error {
		t.Error("expired request received a decision")
		return nil
	})
	select {
	case r := <-h.reserved:
		waitInput(t, ctx, r.ctx.Done())
		if r.ctx.Err() != context.DeadlineExceeded {
			t.Fatal("approval terminated before expiry", r.ctx.Err())
		}
	case <-done:
		t.Fatal("request ended before reservation")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	release()
	waitInput(t, ctx, done)
	_, err := b.s.net.callPeer(ctx, a.id, s, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	if s != b.s.net.manager.Active(a.id) || !s.Healthy() || peer != a.s.net.manager.Active(b.id) || !peer.Healthy() {
		t.Fatal("approval expiry replaced the shared session")
	}
	select {
	case <-h.opened:
		t.Fatal("late ACK opened an expired review")
	default:
	}
}

func TestInputLimitsForgetAndEviction(t *testing.T) {
	ctx := t.Context()
	s := installation(t, Config{Directory: t.TempDir(), DeviceName: "local", Vault: new(testVault)})
	now := time.Now()
	admit := func(peer, id string, after time.Duration) error {
		return s.inputLimits.admit(&inputBinding{peer: peer, id: id, deadline: now.Add(2 * time.Minute)}, now.Add(after))
	}
	for i := range 6 {
		must(t, admit("first", strconv.Itoa(i), 0))
	}
	must(t, admit("second", "other", 59*time.Second))
	if len(s.inputLimits.peers) != 2 {
		t.Fatal("evicted a partially depleted peer")
	}
	must(t, admit("third", "new", time.Minute))
	if _, found := s.inputLimits.peers["first"]; found || len(s.inputLimits.peers) != 2 {
		t.Fatal("full idle bucket retained or active budget lost")
	}
	if err := admit("first", "0", time.Minute); err != connect.NotAllowed {
		t.Fatal("bucket eviction lost replay protection", err)
	}
	_, err := s.Bridge().Disable(ctx, true)
	must(t, err)
	if len(s.inputLimits.peers) != 0 || len(s.inputLimits.seen) != 0 || s.inputLimits.global != (inputBucket{}) {
		t.Fatal("Forget retained input limits")
	}
	must(t, admit("first", "0", time.Minute))
}

// Fail before the first byte of a frame. The shared stream is still usable.
type inputDeadlineConn struct {
	net.Conn
	fail atomic.Bool
}

func (c *inputDeadlineConn) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() && c.fail.Swap(false) {
		return context.DeadlineExceeded
	}
	return c.Conn.SetWriteDeadline(deadline)
}

func TestInputDenyWriteSetupRetry(t *testing.T) {
	ctx := inputContext(t)
	h := newInputWindow()
	a, b := joined(t, Config{Clock: isolatedClock(), RemoteInputHandler: h}, connect.Follower)
	inputConsent(t, a, true)
	client, server := net.Pipe()
	wire := &inputDeadlineConn{Conn: server}
	remote := a.s.net
	remote.run(func() { remote.serve(wire, transport.LAN) })
	n := b.s.net
	s, err := n.manager.Dial(ctx, a.id, []transport.Candidate{{
		Route: transport.LAN, Dial: func(context.Context) (net.Conn, error) { return client, nil },
	}}, "")
	must(t, err)
	_, err = n.callPeer(ctx, a.id, s, connect.StatusGet, connect.StatusGetRequest{})
	must(t, err)
	decisions := make(chan string, 2)
	_, done := b.s.ForwardPrivateInput(ctx, inputView(), func(v credentialbroker.BrokerAnswer) error {
		decisions <- v.Source
		return nil
	})
	r := h.next(t, ctx, done)
	wire.fail.Store(true)
	if err := r.answer(r.reply("deny")); err == nil || r.ctx.Err() != nil || len(decisions) != 0 {
		t.Fatal("write setup failure lost the pending review", err)
	}
	must(t, r.answer(r.reply("deny")))
	waitInput(t, ctx, done)
	if len(decisions) != 1 || <-decisions != "deny" || n.manager.Active(a.id) != s || !s.Healthy() {
		t.Fatal("retry did not deliver one denial on the original session")
	}
}
