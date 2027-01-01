// Package pairing implements one-use, locally confirmed device invitations.
// The host supplies an already connected stream. Parsing a ticket never dials
// an address, launches a URL, changes relay settings or fetches content.
package pairing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

const (
	Lifetime    = 5 * time.Minute
	MaxFailures = 3
)

var (
	ErrInvalidSecret = errors.New("pairing proof failed")
	ErrConfirmation  = errors.New("pairing confirmation failed")
	ErrBurned        = errors.New("invite no longer available")
)

// Ticket is kept in native memory only. It is never a web navigation target.
type Ticket struct {
	Room        string
	Addr        netip.AddrPort
	Fingerprint string
	Role        connect.Role
	secret      [16]byte
}

func (Ticket) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }
func (Ticket) String() string               { return "[pairing ticket]" }
func (Ticket) GoString() string             { return "[pairing ticket]" }

func validHex(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validDirect(addr netip.AddrPort) bool {
	ip := addr.Addr()
	return addr.Port() != 0 && ip.Zone() == "" && !ip.Is4In6() && (ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip))
}

func (t Ticket) valid() bool {
	if !t.Role.Valid() || !validHex(t.Fingerprint, 64) || t.secret == ([16]byte{}) {
		return false
	}
	if t.Room != "" {
		return validHex(t.Room, 32) && t.Addr == (netip.AddrPort{})
	}
	return validDirect(t.Addr)
}

func (t Ticket) uri() string {
	route := "room=" + t.Room
	if t.Room == "" {
		route = "addr=" + url.QueryEscape(t.Addr.String())
	}
	return "astrlink://pair?v=1&" + route + "&fp=" + t.Fingerprint + "&s=" + hex.EncodeToString(t.secret[:]) + "&role=" + string(t.Role)
}

func ParseURI(raw string) (Ticket, error) {
	if len(raw) > 512 || !strings.HasPrefix(raw, "astrlink://pair?") || strings.ContainsAny(raw, "#\r\n\t ") {
		return Ticket{}, connect.InvalidFrame
	}
	q, err := url.ParseQuery(strings.TrimPrefix(raw, "astrlink://pair?"))
	if err != nil || len(q) != 5 || q.Get("v") != "1" || !validHex(q.Get("s"), 32) {
		return Ticket{}, connect.InvalidFrame
	}
	for name, values := range q {
		switch name {
		case "v", "room", "addr", "fp", "s", "role":
		default:
			return Ticket{}, connect.InvalidFrame
		}
		if len(values) != 1 || values[0] == "" {
			return Ticket{}, connect.InvalidFrame
		}
	}
	t := Ticket{Room: q.Get("room"), Fingerprint: q.Get("fp"), Role: connect.Role(q.Get("role"))}
	if s := q.Get("addr"); s != "" {
		t.Addr, err = netip.ParseAddrPort(s)
		if err != nil {
			return Ticket{}, connect.InvalidFrame
		}
	}
	if _, err := hex.Decode(t.secret[:], []byte(q.Get("s"))); err != nil || !t.valid() {
		return Ticket{}, connect.InvalidFrame
	}
	return t, nil
}

type Invite struct {
	host       *store.Store
	scope      connect.SyncScope
	generation uint64

	mu       sync.Mutex
	ticket   Ticket
	deadline time.Time
	timer    *time.Timer
	failures int
	active   context.CancelFunc
	terminal error
	done     chan struct{}
}

// NewInvite uses a random relay room unless a LAN or Tailscale address is
// supplied. It captures the generation to prevent stale invitations surviving
// a membership or authority change.
func NewInvite(ctx context.Context, host *store.Store, role connect.Role, scope connect.SyncScope, addr netip.AddrPort) (*Invite, error) {
	if !role.Valid() || scope.Validate() != nil || addr != (netip.AddrPort{}) && !validDirect(addr) {
		return nil, connect.InvalidFrame
	}
	state, err := host.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer state.GroupKeys.Clear()
	id := state.Device.Identity.DeviceID()
	member, err := state.Manifest.Member(id)
	if err != nil || member.Role != connect.Primary {
		return nil, connect.NotAllowed
	}
	t := Ticket{Addr: addr, Fingerprint: id, Role: role}
	if !addr.IsValid() {
		var room [16]byte
		rand.Read(room[:])
		t.Room = hex.EncodeToString(room[:])
	}
	rand.Read(t.secret[:])
	i := &Invite{host: host, scope: scope, generation: state.Manifest.Generation, ticket: t, done: make(chan struct{})}
	i.start()
	return i, nil
}

func (*Invite) String() string               { return "[redacted]" }
func (*Invite) GoString() string             { return "[redacted]" }
func (*Invite) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (i *Invite) start() {
	i.deadline = time.Now().Add(Lifetime)
	i.timer = time.AfterFunc(Lifetime, func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		i.burn(connect.Expired)
	})
}

func (i *Invite) Done() <-chan struct{} { return i.done }

func (i *Invite) URI() (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.check(); err != nil {
		return "", err
	}
	return i.ticket.uri(), nil
}

func (i *Invite) Cancel() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.burn(ErrBurned)
}

// burn and check run under mu. time.Now and deadline retain their monotonic
// readings. A delayed timer cannot extend the invitation past its deadline.
func (i *Invite) burn(reason error) {
	if i.terminal != nil {
		return
	}
	i.terminal = reason
	i.timer.Stop()
	clear(i.ticket.secret[:])
	if i.active != nil {
		i.active()
		i.active = nil
	}
	close(i.done)
}

func (i *Invite) check() error {
	if !time.Now().Before(i.deadline) {
		i.burn(connect.Expired)
	}
	return i.terminal
}

func (i *Invite) claim(cancel context.CancelFunc) (Ticket, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.check(); err != nil {
		return Ticket{}, err
	}
	if i.active != nil {
		return Ticket{}, connect.Busy
	}
	i.active = cancel
	return i.ticket, nil
}

// Only a complete but incorrect secret proof permits another attempt.
// Cancellation, disconnect, failed confirmation and success all consume it.
func (i *Invite) finish(err error) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.terminal != nil {
		return err
	}
	i.active = nil
	if err == ErrInvalidSecret {
		i.failures++
		if i.failures < MaxFailures {
			return err
		}
		i.burn(connect.RateLimited)
		return connect.RateLimited
	}
	i.burn(ErrBurned)
	return err
}

func (i *Invite) consume() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if err := i.check(); err != nil {
		return err
	}
	// Consume exactly once before publishing a signed addition. The parent
	// context still bounds the commit and final delivery.
	i.active = nil
	i.burn(ErrBurned)
	return nil
}
