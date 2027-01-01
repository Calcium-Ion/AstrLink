package pairing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net"
	"reflect"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

const acknowledgementTimeout = 15 * time.Second

// Confirm runs locally on each host after proof succeeds. The UI must compare
// the codes, return true only on explicit consent and honor cancellation.
type Confirm func(context.Context, Confirmation) bool

type Confirmation struct {
	Peer  crypto.PublicDevice
	Role  connect.Role
	Scope connect.SyncScope
	Code  string
}

type proposal struct {
	Role  connect.Role      `json:"role"`
	Scope connect.SyncScope `json:"scope"`
}

type transcript struct {
	Version  int                 `json:"version"`
	Exporter [32]byte            `json:"exporter"`
	Room     string              `json:"room"`
	Address  string              `json:"address"`
	Inviter  crypto.PublicDevice `json:"inviter"`
	Joiner   crypto.PublicDevice `json:"joiner"`
	Proposal proposal            `json:"proposal"`
}

func (t Ticket) bind(binding [32]byte, inviter, joiner crypto.PublicDevice, p proposal) ([]byte, string, error) {
	defer clear(t.secret[:])
	defer clear(binding[:])
	tr := transcript{Version: connect.ProtocolVersion, Exporter: binding, Room: t.Room, Inviter: inviter, Joiner: joiner, Proposal: p}
	defer clear(tr.Exporter[:])
	if t.Addr.IsValid() {
		tr.Address = t.Addr.String()
	}
	data, err := connect.CanonicalJSON(tr)
	if err != nil {
		return nil, "", err
	}
	defer clear(data)
	mac := func(domain string) []byte {
		h := hmac.New(sha256.New, t.secret[:])
		h.Write([]byte(domain))
		h.Write(data)
		return h.Sum(nil)
	}
	value := binary.BigEndian.Uint64(mac("astrlink/connect-pair-code/v1"))
	return mac("astrlink/connect-pair-proof/v1"), fmt.Sprintf("%06d", value%1000000), nil
}

type proof struct {
	MAC []byte `json:"proof"`
}
type receipt struct {
	OK bool `json:"ok"`
}
type confirmationCode struct {
	Code string `json:"code"`
}

// Read concurrently so a disconnect dismisses a pending confirmation on
// either device. Closing the stream always releases the reader before return.
func confirmBoth(ctx context.Context, s *crypto.Session, p proposal, code string, confirm Confirm) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		var remote confirmationCode
		ok := connect.ReadJSON(s, connect.MaxControlFrame, &remote) == nil && hmac.Equal([]byte(remote.Code), []byte(code))
		if !ok {
			cancel()
			s.NetConn().Close()
		}
		done <- ok
	}()
	local := confirm != nil && confirm(ctx, Confirmation{s.Peer, p.Role, p.Scope, code}) && ctx.Err() == nil
	if local {
		local = connect.WriteJSON(s, connect.MaxControlFrame, confirmationCode{code}) == nil
	}
	if !local {
		s.NetConn().Close()
	}
	if remote := <-done; !remote || !local || ctx.Err() != nil {
		return ErrConfirmation
	}
	return nil
}

// CommitGuard lets a host serialize the local membership transaction with
// live authorization checks, without holding a lock across network I/O.
type CommitGuard func(commit func() error) error

func (g CommitGuard) run(commit func() error) error {
	if g == nil {
		return commit()
	}
	return g(commit)
}

// Accept owns the stream and admits only one in-flight candidate. The
// authenticated TLS peer is still untrusted until the proof and both local
// confirmations succeed.
func (i *Invite) Accept(ctx context.Context, raw net.Conn, confirm Confirm) error {
	return i.AcceptWithGuard(ctx, raw, confirm, nil)
}

func (i *Invite) AcceptWithGuard(ctx context.Context, raw net.Conn, confirm Confirm, guard CommitGuard) (err error) {
	defer raw.Close()
	ctx, cancel := context.WithTimeout(ctx, Lifetime)
	defer cancel()
	ticket, err := i.claim(cancel)
	if err != nil {
		return err
	}
	defer clear(ticket.secret[:])
	defer func() { err = i.finish(err) }()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	state, err := i.host.Snapshot(ctx)
	if err != nil {
		return err
	}
	defer state.GroupKeys.Clear()
	if state.Manifest.Generation != i.generation || state.Device.Identity.DeviceID() != ticket.Fingerprint {
		return connect.StaleGeneration
	}
	var pending []group.GroupManifest
	s, err := crypto.Accept(ctx, raw, state.Device, func(peer crypto.PublicDevice) error {
		member, err := state.Manifest.Member(peer.DeviceID)
		if err == connect.Revoked {
			return err
		}
		if err == nil {
			grant, err := i.host.PendingGrant(ctx, peer.DeviceID, i.generation)
			if err != nil {
				return err
			}
			if member.Role != ticket.Role || member.Scope != i.scope || state.Manifest.Admit(peer) != nil {
				return connect.NotAllowed
			}
			pending = []group.GroupManifest{grant}
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer clear(s.Binding[:])
	p := proposal{ticket.Role, i.scope}
	if err := connect.WriteJSON(s, connect.MaxControlFrame, p); err != nil {
		return err
	}
	expected, code, err := ticket.bind(s.Binding, state.Device.Public(), s.Peer, p)
	if err != nil {
		return err
	}
	defer clear(expected)
	var got proof
	if err := connect.ReadJSON(s, connect.MaxControlFrame, &got); err != nil {
		return err
	}
	defer clear(got.MAC)
	if !hmac.Equal(expected, got.MAC) {
		if err := connect.WriteJSON(s, connect.MaxControlFrame, receipt{}); err != nil {
			return err
		}
		return ErrInvalidSecret
	}
	if err := connect.WriteJSON(s, connect.MaxControlFrame, receipt{true}); err != nil {
		return err
	}
	if err := confirmBoth(ctx, s, p, code, confirm); err != nil {
		return err
	}
	member := group.Member{PublicDevice: s.Peer, Role: p.Role, Scope: p.Scope}
	bundle, err := prepare(state, member, pending...)
	if err != nil {
		return err
	}
	defer (*group.BoxTokens)(&bundle.Tokens).Clear()
	// Every joiner stores the immediate predecessor for sibling-fork
	// verification. Primaries also need the active key generation's prefix.
	history := []group.GroupManifest{state.Manifest}
	if len(pending) > 0 || member.Role == connect.Primary {
		history, err = i.host.ActiveHistory(ctx, bundle.Manifest.KeyGen)
		if err != nil {
			return err
		}
		for len(history) > 0 && history[len(history)-1].Generation >= bundle.Manifest.Generation {
			history = history[:len(history)-1]
		}
		if len(history) == 0 || history[len(history)-1].VerifyNext(bundle.Manifest) != nil {
			return connect.StaleGeneration
		}
		if member.Role != connect.Primary {
			history = history[len(history)-1:]
		}
	}
	if len(history) >= store.MaxHistoryPerKey {
		return connect.Busy
	}
	bundle.HistoryCount = len(history)
	if len(pending) > 0 {
		// Include the canonical manifest at the grant generation only
		// when it is the other child of the authenticated parent.
		steps, err := i.host.ManifestHistory(ctx, bundle.Manifest.Generation-1)
		if err != nil {
			return err
		}
		if len(steps) > 0 && reflect.DeepEqual(steps[0], bundle.Manifest) {
			steps = steps[1:]
		}
		path, err := bundle.Manifest.GrantPath(history, steps)
		if err != nil || len(steps) > 2*store.MaxHistoryPerKey || !reflect.DeepEqual(path[len(path)-1], state.Manifest) {
			return connect.StaleGeneration
		}
		bundle.CatchUpCount = len(steps)
		history = append(history, steps...)
	}
	data, err := connect.CanonicalJSON(bundle)
	defer clear(data)
	if err != nil || len(data) > connect.MaxSyncFrame {
		return connect.InvalidFrame
	}
	if err := i.consume(); err != nil {
		return err
	}
	if err := raw.SetDeadline(time.Now().Add(acknowledgementTimeout)); err != nil {
		return err
	}
	if len(pending) > 0 {
		grant, err := i.host.PendingGrant(ctx, member.DeviceID, i.generation)
		if err != nil {
			return err
		}
		if grant.Generation != bundle.Manifest.Generation {
			return connect.StaleGeneration
		}
	} else if err := guard.run(func() error { return i.host.CommitPairing(ctx, bundle.Manifest, member.DeviceID) }); err != nil {
		return err
	}
	if err := connect.WriteFrame(s, connect.MaxSyncFrame, data); err != nil {
		return err
	}
	for _, step := range history {
		if err := connect.WriteJSON(s, connect.MaxSyncFrame, step); err != nil {
			return err
		}
	}
	var installed receipt
	if err := connect.ReadJSON(s, connect.MaxControlFrame, &installed); err != nil {
		return err
	}
	if !installed.OK {
		return connect.VerifyFailed
	}
	return i.host.AcknowledgeJoin(ctx, member.DeviceID, bundle.Manifest.Generation)
}

// Join owns the stream. Dial verifies the exporter's hybrid signatures and
// the pinned device ID before even the first client identity frame is sent.
func Join(ctx context.Context, host *store.Store, t Ticket, raw net.Conn, confirm Confirm) (group.BoxTokens, error) {
	return JoinWithGuard(ctx, host, t, raw, confirm, nil)
}

func JoinWithGuard(ctx context.Context, host *store.Store, t Ticket, raw net.Conn, confirm Confirm, guard CommitGuard) (group.BoxTokens, error) {
	defer raw.Close()
	var empty group.BoxTokens
	if !t.valid() {
		return empty, connect.InvalidFrame
	}
	defer clear(t.secret[:])
	ctx, cancel := context.WithTimeout(ctx, Lifetime)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	state, err := host.Snapshot(ctx)
	if err != nil {
		return empty, err
	}
	defer state.GroupKeys.Clear()
	if state.Manifest.Generation != 0 {
		inviter, err := state.Manifest.Member(t.Fingerprint)
		if err != nil || inviter.Role != connect.Primary {
			return empty, connect.NotAllowed
		}
	}
	s, err := crypto.Dial(ctx, raw, state.Device, t.Fingerprint)
	if err != nil {
		return empty, err
	}
	defer clear(s.Binding[:])
	var p proposal
	if err := connect.ReadJSON(s, connect.MaxControlFrame, &p); err != nil {
		return empty, err
	}
	if p.Role != t.Role || p.Scope.Validate() != nil {
		return empty, connect.InvalidFrame
	}
	mac, code, err := t.bind(s.Binding, s.Peer, state.Device.Public(), p)
	if err != nil {
		return empty, err
	}
	defer clear(mac)
	if err := connect.WriteJSON(s, connect.MaxControlFrame, proof{mac}); err != nil {
		return empty, err
	}
	var verified receipt
	if err := connect.ReadJSON(s, connect.MaxControlFrame, &verified); err != nil {
		return empty, err
	}
	if !verified.OK {
		return empty, ErrInvalidSecret
	}
	if err := confirmBoth(ctx, s, p, code, confirm); err != nil {
		return empty, err
	}
	var bundle delivery
	if err := connect.ReadJSON(s, connect.MaxSyncFrame, &bundle); err != nil {
		return empty, err
	}
	tokens := group.BoxTokens(bundle.Tokens)
	defer tokens.Clear()
	if bundle.HistoryCount < 1 || bundle.HistoryCount >= store.MaxHistoryPerKey || (p.Role != connect.Primary && bundle.HistoryCount != 1) || bundle.CatchUpCount < 0 || bundle.CatchUpCount > 2*store.MaxHistoryPerKey {
		return empty, connect.InvalidFrame
	}
	history := make([]group.GroupManifest, bundle.HistoryCount+bundle.CatchUpCount)
	for j := range history {
		if err := connect.ReadJSON(s, connect.MaxSyncFrame, &history[j]); err != nil {
			return empty, err
		}
	}
	prefix, steps := history[:bundle.HistoryCount], history[bundle.HistoryCount:]
	key, err := bundle.verify(s.Peer, state.Device, p, history...)
	if err != nil {
		return empty, err
	}
	defer key.Clear()
	if err := guard.run(func() error { return host.JoinWithCatchUp(ctx, bundle.Manifest, key, t.Fingerprint, prefix, steps) }); err != nil {
		return empty, err
	}
	if err := connect.WriteJSON(s, connect.MaxControlFrame, receipt{true}); err != nil {
		return empty, err
	}
	result := tokens
	tokens = group.BoxTokens{}
	return result, nil
}
