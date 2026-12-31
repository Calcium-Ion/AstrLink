// Package transport owns Connect management sockets and authenticated routes.
package transport

import (
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

type Route string

const (
	LAN       Route = "lan"
	Tailscale Route = "tailscale"
	Relay     Route = "relay"
)

func (r Route) Valid() bool { return r == LAN || r == Tailscale || r == Relay }

var ts4 = netip.MustParsePrefix("100.64.0.0/10")
var ts6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
var metadata4 = netip.MustParseAddr("100.100.100.200")
var metadata6 = netip.MustParseAddr("fd00:ec2::254")

func isTail(ip netip.Addr) bool { return ts4.Contains(ip) || ts6.Contains(ip) }

// Classify is only a routing filter. All peers must complete group authentication.
func Classify(ip netip.Addr) (Route, error) {
	if !ip.IsValid() || ip.Zone() != "" || ip.Is4In6() || ip.IsLoopback() || !ip.IsGlobalUnicast() || ip == metadata6 || ip == metadata4 {
		return "", connect.NotAllowed
	}
	if isTail(ip) {
		return Tailscale, nil
	}
	if ip.IsPrivate() {
		return LAN, nil
	}
	return "", connect.NotAllowed
}

type Interface struct {
	NIC      net.Interface
	Prefixes []netip.Prefix
}

type Interfaces func() ([]Interface, error)

func SystemInterfaces() ([]Interface, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, connect.NotAllowed
	}
	var out []Interface
	for _, nic := range all {
		if !usable(nic) {
			continue
		}
		addr, err := nic.Addrs()
		if err != nil {
			continue
		}
		item := Interface{NIC: nic}
		for _, a := range addr {
			if p, e := netip.ParsePrefix(a.String()); e == nil {
				item.Prefixes = append(item.Prefixes, p)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

type Binding struct {
	NIC    net.Interface
	Prefix netip.Prefix
	Route  Route
}

func usable(nic net.Interface) bool {
	return nic.Flags&net.FlagUp != 0 && nic.Flags&net.FlagLoopback == 0
}

// CurrentLAN is called only on explicit consent. Detect never extends it.
func CurrentLAN(list Interfaces) ([]store.LANNetwork, error) {
	if list == nil {
		list = SystemInterfaces
	}
	all, err := list()
	if err != nil {
		return nil, connect.NotAllowed
	}
	var result []store.LANNetwork
	for _, item := range all {
		if !usable(item.NIC) || item.NIC.Name == "" {
			continue
		}
		for _, p := range item.Prefixes {
			route, _ := Classify(p.Addr())
			if route != LAN || p.Bits() <= 0 {
				continue
			}
			network := store.LANNetwork{Interface: item.NIC.Name, Prefix: p.Masked()}
			if !slices.Contains(result, network) {
				result = append(result, network)
			}
		}
	}
	return result, nil
}

func Detect(list Interfaces, allowedLAN []netip.Addr, tailscale bool, approved ...store.LANNetwork) ([]Binding, error) {

	for _, ip := range allowedLAN {
		if r, _ := Classify(ip); r != LAN {
			return nil, connect.NotAllowed
		}
	}
	if list == nil {
		list = SystemInterfaces
	}
	interfaces, err := list()
	if err != nil {
		return nil, connect.NotAllowed
	}
	var result []Binding
	seen := make(map[netip.Addr]bool)
	for _, nic := range interfaces {
		if !usable(nic.NIC) {
			continue
		}
		name := strings.ToLower(nic.NIC.Name)
		ts := strings.HasPrefix(name, "tailscale") || strings.HasPrefix(name, "utun") && nic.NIC.Flags&net.FlagPointToPoint != 0
		for _, p := range nic.Prefixes {
			ip := p.Addr()
			route, err := Classify(ip)
			if !p.IsValid() || err != nil {
				continue
			}
			if route == Tailscale {
				if !tailscale || !ts {
					continue
				}
			} else if p.Bits() == 0 || !slices.Contains(allowedLAN, ip) && !slices.Contains(approved, store.LANNetwork{Interface: nic.NIC.Name, Prefix: p.Masked()}) {
				continue
			}
			if seen[ip] {
				continue
			}
			seen[ip] = true
			result = append(result, Binding{nic.NIC, p, route})
		}
	}
	slices.SortStableFunc(result, func(a, b Binding) int {
		if a.Route != b.Route {
			return rank(a.Route) - rank(b.Route)
		}
		if a.Route == LAN {
			return slices.Index(allowedLAN, a.Prefix.Addr()) - slices.Index(allowedLAN, b.Prefix.Addr())
		}
		return a.Prefix.Addr().Compare(b.Prefix.Addr())
	})
	return result[:min(len(result), MaxCandidates)], nil
}
