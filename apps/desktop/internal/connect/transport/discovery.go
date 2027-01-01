package transport

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"net"
	"net/netip"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

type beacon struct {
	Version int    `json:"v"`
	Tag     string `json:"group_tag"`
	Port    uint16 `json:"port"`
}

func groupTag(key crypto.GroupSyncKey, now time.Time) string {
	defer clear(key[:])
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte("astrlink/connect-discovery/v1"))
	mac.Write(binary.BigEndian.AppendUint64(nil, uint64(now.Unix()/60)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:12])
}

func parseBeacon(data []byte, key crypto.GroupSyncKey, now time.Time) (uint16, bool) {
	defer clear(key[:])
	var b beacon
	if len(data) > 128 || connect.DecodeStrict(data, &b) != nil || b.Version != 1 || b.Port < 1024 {
		return 0, false
	}
	for _, delta := range []time.Duration{0, -time.Minute, time.Minute} {
		if hmac.Equal([]byte(b.Tag), []byte(groupTag(key, now.Add(delta)))) {
			return b.Port, true
		}
	}
	return 0, false
}

// Discover runs only for an opted-in LAN listener. The multicast receive
// socket joins a single NIC and the sender is pinned to that same NIC.
func (l *Listener) Discover(ctx context.Context, key crypto.GroupSyncKey, now func() time.Time, found func(netip.AddrPort)) error {
	defer clear(key[:])
	if ctx.Err() != nil || l.Binding.Route != LAN || key == (crypto.GroupSyncKey{}) || found == nil {
		return connect.NotAllowed
	}
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(l.ctx, cancel)
	defer stop()
	return retryTransient(ctx, time.Second, func() error { return l.discover(ctx, key, now, found) })
}

func (l *Listener) discover(ctx context.Context, key crypto.GroupSyncKey, now func() time.Time, found func(netip.AddrPort)) error {
	defer clear(key[:])
	self := l.Address()
	nic := &l.Binding.NIC
	network := "udp4"
	dst := &net.UDPAddr{IP: net.ParseIP("239.255.67.41"), Port: 44571}
	if self.Addr().Is6() {
		network = "udp6"
		dst.IP = net.ParseIP("ff12::a571")
		dst.Zone = nic.Name
	}
	rx, err := net.ListenMulticastUDP(network, nic, dst)
	if err != nil {
		return ErrOffline
	}
	defer rx.Close()
	tx, err := net.ListenUDP(network, &net.UDPAddr{IP: self.Addr().AsSlice()})
	if err != nil {
		return ErrOffline
	}
	defer tx.Close()
	if network == "udp4" {
		p := ipv4.NewPacketConn(tx)
		if p.SetMulticastInterface(nic) != nil || p.SetMulticastTTL(1) != nil {
			return ErrOffline
		}
	} else {
		p := ipv6.NewPacketConn(tx)
		if p.SetMulticastInterface(nic) != nil || p.SetMulticastHopLimit(1) != nil {
			return ErrOffline
		}
	}
	stop := context.AfterFunc(ctx, func() { rx.Close(); tx.Close() })
	defer stop()
	var buf [129]byte
	for ctx.Err() == nil {
		data, _ := connect.CanonicalJSON(beacon{1, groupTag(key, now()), self.Port()})
		if _, err := tx.WriteToUDP(data, dst); err != nil {
			return ErrOffline
		}
		if rx.SetReadDeadline(time.Now().Add(15*time.Second)) != nil {
			return ErrOffline
		}
		for ctx.Err() == nil {
			n, src, err := rx.ReadFromUDPAddrPort(buf[:])
			if e, ok := err.(net.Error); ok && e.Timeout() {
				break
			}
			if err != nil {
				return ErrOffline
			}
			port, valid := parseBeacon(buf[:n], key, now())
			peer := netip.AddrPortFrom(src.Addr(), port)
			if valid && peer != self && l.Binding.Allows(peer) {
				found(peer)
			}
		}
	}
	return ctx.Err()
}
