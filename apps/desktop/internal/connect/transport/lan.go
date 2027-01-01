package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

const MaxCandidates = store.MaxPeerRoutes

func ValidateCandidates(addrs []netip.AddrPort) error {
	if len(addrs) > MaxCandidates {
		return connect.InvalidFrame
	}
	for _, a := range addrs {
		if !a.IsValid() || a.Port() < 1024 {
			return connect.InvalidFrame
		}
		if _, err := Classify(a.Addr()); err != nil {
			return err
		}
	}
	return nil
}

func (b Binding) Allows(a netip.AddrPort) bool {
	if ValidateCandidates([]netip.AddrPort{a}) != nil {
		return false
	}
	return b.allowsSource(a.Addr())
}

func (b Binding) allowsSource(ip netip.Addr) bool {
	r, err := Classify(ip)
	if err != nil {
		return false
	}
	return r == b.Route && b.Prefix.Addr().Is4() == ip.Is4() && (r == Tailscale || b.Prefix.Contains(ip))
}

func (b Binding) Dial(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
	if !b.Allows(a) {
		return nil, connect.NotAllowed
	}
	dial := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(b.Prefix.Addr(), 0)), Timeout: 3 * time.Second}
	c, err := dial.DialContext(ctx, "tcp", a.String())
	if err != nil {
		return nil, ErrOffline
	}
	return c, nil
}

type Listener struct {
	listener *net.TCPListener
	Binding  Binding
	ctx      context.Context
	cancel   context.CancelFunc
}

// Listen uses a dedicated port. Port zero asks the OS for an ephemeral port.
// Recheck membership in the allowlist at bind time, including NIC provenance.
func Listen(ctx context.Context, b Binding, port uint16, list Interfaces, allowedLAN []netip.Addr, approved ...store.LANNetwork) (*Listener, error) {
	if port != 0 && port < 1024 {
		return nil, connect.InvalidFrame
	}
	all, err := Detect(list, allowedLAN, b.Route == Tailscale, approved...)
	if err != nil || !b.Present(all) {
		return nil, connect.NotAllowed
	}
	addr := net.TCPAddrFromAddrPort(netip.AddrPortFrom(b.Prefix.Addr(), port))
	l, err := net.ListenTCP("tcp", addr)
	if err != nil {
		return nil, ErrOffline
	}
	life, cancel := context.WithCancel(ctx)
	context.AfterFunc(life, func() { l.Close() })
	return &Listener{l, b, life, cancel}, nil
}

func (b Binding) Present(all []Binding) bool {
	for _, other := range all {
		if b.Route == other.Route && b.Prefix == other.Prefix && b.NIC.Index == other.NIC.Index && b.NIC.Name == other.NIC.Name {
			return true
		}
	}
	return false
}

// A dial may finish authenticating after its listener has been removed.
// Retain the lifetime of that exact listener through session promotion.
type listenerConn struct {
	net.Conn
	life context.Context
}

func (l *Listener) Dial(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
	if l.ctx.Err() != nil {
		return nil, connect.NotAllowed
	}
	conn, err := l.Binding.Dial(ctx, a)
	if err != nil {
		return nil, err
	}
	return &listenerConn{Conn: conn, life: l.ctx}, nil
}

func (l *Listener) Address() netip.AddrPort { return l.listener.Addr().(*net.TCPAddr).AddrPort() }
func (l *Listener) Close() error            { l.cancel(); return l.listener.Close() }

// retryTransient backs off while a network interface is temporarily
// unavailable. Closing a listener interrupts both the socket and the wait.
func retryTransient(ctx context.Context, delay time.Duration, try func() error) error {
	for ctx.Err() == nil {
		if err := try(); !errors.Is(err, ErrOffline) {
			return err
		}
		if err := Wait(ctx, delay); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (l *Listener) Accept() (net.Conn, error) {
	for {
		var c *net.TCPConn
		err := retryTransient(l.ctx, 100*time.Millisecond, func() error {
			var err error
			c, err = l.listener.AcceptTCP()
			if err != nil && !errors.Is(err, net.ErrClosed) {
				return ErrOffline
			}
			return err
		})
		if err != nil {
			return nil, net.ErrClosed
		}
		if l.Binding.allowsSource(c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()) {
			return c, nil
		}
		c.Close()
	}
}
