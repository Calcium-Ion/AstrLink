package clientconfig

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"

	"github.com/QuantumNous/astrlink/core/contract"
)

// SetupGateway exposes only the current machine's addresses, and only while
// Core actually listens on every interface. The session itself stays local.
type SetupGateway interface {
	Gateway
	NetworkAddresses(ctx context.Context) []contract.NetworkAddress
}

var errAddressUnavailable = errors.New("network address unavailable, reopen the dialog and choose an address")

func hasAddress(addresses []contract.NetworkAddress, ip string) bool {
	return slices.ContainsFunc(addresses, func(a contract.NetworkAddress) bool { return a.IP == ip })
}

// clientOrigin only changes the host written to a config. Both the scheme
// and port come from the validated local session, never from the renderer.
func clientOrigin(local, ip string, addresses []contract.NetworkAddress) (string, error) {
	if ip == "" {
		return local, nil
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.IsGlobalUnicast() || addr.Is4In6() || addr.Zone() != "" || !hasAddress(addresses, ip) {
		return "", errAddressUnavailable
	}
	u, err := url.Parse(local)
	if err != nil || local == "" {
		return "", errSessionChanged
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	return "http://" + net.JoinHostPort(ip, port), nil
}

// NetworkIP recovers the per-place choice from the recorded base URL,
// independent of the protocol suffix and the current network.
func (r *Record) NetworkIP() string {
	if r == nil {
		return ""
	}
	u, err := url.Parse(r.BaseURL)
	if err != nil || u.Scheme != "http" {
		return ""
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || ip.IsLoopback() {
		return ""
	}
	return ip.String()
}
