package connect

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/netip"
	"slices"
	"strings"
	"unicode"
)

type InstallCapability string
type Channel string
type OperationStatus string

const (
	Unattended        InstallCapability = "unattended"
	LocalAuthRequired InstallCapability = "local_auth_required"
	ManualOnly        InstallCapability = "manual_only"

	Stable  Channel = "stable"
	Preview Channel = "preview"

	OperationPending          OperationStatus = "pending"
	OperationWaiting          OperationStatus = "waiting"
	OperationDownloading      OperationStatus = "downloading"
	OperationVerifying        OperationStatus = "verifying"
	OperationRestarting       OperationStatus = "restarting"
	OperationSucceeded        OperationStatus = "succeeded"
	OperationFailed           OperationStatus = "failed"
	OperationCanceled         OperationStatus = "canceled"
	OperationDeferred         OperationStatus = "deferred"
	OperationRecoveryRequired OperationStatus = "recovery_required"
)

func (c InstallCapability) Valid() bool {
	return c == Unattended || c == LocalAuthRequired || c == ManualOnly
}
func (c Channel) Valid() bool { return c == Stable || c == Preview }
func (s OperationStatus) Valid() bool {
	switch s {
	case OperationPending, OperationWaiting, OperationDownloading, OperationVerifying, OperationRestarting, OperationSucceeded, OperationFailed, OperationCanceled, OperationDeferred, OperationRecoveryRequired:
		return true
	}
	return false
}

func valid(ok bool) error {
	if !ok {
		return InvalidFrame
	}
	return nil
}

func validText(v string) bool {
	return v != "" && strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0
}

func validHex(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (s Signature) valid() bool {
	return s.SuiteVersion == SuiteVersion && s.SigAlg == SigAlgHybrid && validHex(s.SignerDeviceID, 64) &&
		len(s.Ed25519Sig) == 64 && len(s.MLDSA65Sig) == 3309
}

// Schema checks are independent of the cryptographic verification against
// the receiving device's trusted predecessor.
func (m Manifest) valid() bool {
	if !validHex(m.GroupID, 32) || m.Generation > math.MaxInt64 || m.KeyGen == 0 || m.KeyGen > m.Generation || m.SuiteVersion != SuiteVersion ||
		!m.Signature.valid() || len(m.Members) == 0 || len(m.Members) > 32 || m.Revoked == nil || len(m.Revoked) > 256 {
		return false
	}
	if m.Generation == 1 {
		if m.Previous != "" || len(m.Members) != 1 || len(m.Revoked) != 0 {
			return false
		}
	} else if !validHex(m.Previous, 64) {
		return false
	}
	ids := make(map[string]bool)
	for _, id := range m.Revoked {
		if !validHex(id, 64) || ids[id] {
			return false
		}
		ids[id] = true
	}
	primary := false
	for _, p := range m.Members {
		sum := sha256.Sum256(p.Identity)
		if !validText(p.Name) || ids[p.DeviceID] || p.DeviceID != hex.EncodeToString(sum[:]) || !p.Role.Valid() || p.Scope.Validate() != nil ||
			p.KEMAlg != KEMAlgHybrid || len(p.Identity) != 1984 || len(p.Encap) != 1216 {
			return false
		}
		ids[p.DeviceID] = true
		primary = primary || p.Role == Primary
	}
	return primary
}

func (h SyncHeader) ValidEncoding() bool {
	return h.Encoding == "" || h.Encoding == SyncEncodingGzip
}

func (h SyncHeader) valid() bool {
	return h.ValidEncoding() && h.SuiteVersion == SuiteVersion && validHex(h.MailboxID, 64) && h.KeyGen > 0 && h.KeyGen <= math.MaxInt64 && h.SyncRevision <= math.MaxInt64
}
func (p SyncPackage) valid() bool {
	return p.Header.valid() && p.Header.SyncRevision > 0 && len(p.Sealed) >= 28 && p.Signature.valid()
}

func (v SessionHelloRequest) Validate() error {
	return valid(v.SuiteVersion == SuiteVersion && v.KeyGen > 0 && v.KeyGen <= v.Generation && v.Generation <= math.MaxInt64 && v.SyncRevision <= math.MaxInt64 &&
		(v.ManifestDigest == "" || validHex(v.ManifestDigest, 64)) && validText(v.Platform) && validText(v.Arch) && validText(v.Version) && v.Channel.Valid() && v.Capability.Valid())
}
func (v SessionHelloResponse) Validate() error { return SessionHelloRequest(v).Validate() }

var (
	tailscaleIPv4 = netip.MustParsePrefix("100.64.0.0/10")
	metadataIPv4  = netip.MustParseAddr("100.100.100.200")
	metadataIPv6  = netip.MustParseAddr("fd00:ec2::254")
)

// ValidDirectIP is shared by wire validation and local interface selection.
// Tailscale IPv6 is a subset of ULA. Interface and subnet policy is local.
func ValidDirectIP(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && ip.Zone() == "" && !ip.Is4In6() &&
		ip != metadataIPv4 && ip != metadataIPv6 && (ip.IsPrivate() || tailscaleIPv4.Contains(ip))
}

func validDirectAddrs(addrs []string) bool {
	if len(addrs) > MaxDirectAddrs {
		return false
	}
	for _, raw := range addrs {
		if len(raw) > 64 {
			return false
		}
		addr, err := netip.ParseAddrPort(raw)
		if err != nil || addr.Port() < 1024 || !ValidDirectIP(addr.Addr()) {
			return false
		}
	}
	return true
}

func (v StatusGetRequest) Validate() error {
	if v.AcceptsRemoteInput && !slices.Contains(v.Capabilities, CapInputV1) || len(v.Capabilities) > 8 || v.SyncRevision > math.MaxInt64 || !validDirectAddrs(v.DirectAddrs) {
		return InvalidFrame
	}
	for i, capability := range v.Capabilities {
		if len(capability) > 32 || (capability != CapRoutesV1 && capability != CapPresenceV1 && capability != CapInputV1) || slices.Contains(v.Capabilities[:i], capability) {
			return InvalidFrame
		}
	}
	return nil
}

func (v StatusGetResponse) Validate() error {
	if v.SessionHelloRequest.Validate() != nil || !validDirectAddrs(v.DirectAddrs) || len(v.OnlinePeers) > 32 {
		return InvalidFrame
	}
	seen := make(map[string]bool, len(v.OnlinePeers))
	for _, peer := range v.OnlinePeers {
		if !validHex(peer.DeviceID, 64) || seen[peer.DeviceID] || peer.SyncRevision > math.MaxInt64 {
			return InvalidFrame
		}
		seen[peer.DeviceID] = true
	}
	return nil
}

func (v GroupManifestSyncRequest) Validate() error {
	return valid(v.FromGeneration > 0 && v.FromGeneration <= math.MaxInt64)
}
func (v GroupManifestSyncResponse) Validate() error {
	if v.FromGeneration == 0 || v.NextGeneration > math.MaxInt64 || v.NextGeneration < v.FromGeneration ||
		v.NextGeneration-v.FromGeneration != uint64(len(v.Chain)) || v.Chain == nil || v.HasMore && len(v.Chain) == 0 {
		return InvalidFrame
	}
	for i, m := range v.Chain {
		if m.Generation != v.FromGeneration+uint64(i)+1 || !m.valid() || i > 0 && m.GroupID != v.Chain[0].GroupID {
			return InvalidFrame
		}
	}
	return nil
}
func (v GroupRekeyRequest) Validate() error {
	m := v.Manifest
	if !m.valid() || m.KeyGen < 2 || !v.Signature.valid() || v.Signature.SignerDeviceID != m.Signature.SignerDeviceID || len(v.Envelopes) != len(m.Members) {
		return InvalidFrame
	}
	for i, e := range v.Envelopes {
		size := 1168
		if m.Members[i].Role == Primary {
			size += 32
		}
		if e.DeviceID != m.Members[i].DeviceID || len(e.Wrapped) != size {
			return InvalidFrame
		}
	}
	for i, step := range v.Chain {
		if !step.valid() || step.GroupID != m.GroupID || step.KeyGen+1 != m.KeyGen || step.Generation+uint64(len(v.Chain)-i) != m.Generation {
			return InvalidFrame
		}
	}
	return nil
}
func (v GroupRekeyResponse) Validate() error {
	return valid(v.Generation >= 2 && v.Generation <= math.MaxInt64)
}
func (v SyncHeadRequest) Validate() error {
	return valid(v.Mailbox == "" || v.Mailbox == MailboxStatus || v.Mailbox == MailboxNotify)
}
func (v SyncHeadResponse) Validate() error {
	return valid(v.SyncHeader.valid() && (v.BoxDigest == "" || v.BoxEnabled && v.SyncRevision > 0 && validHex(v.BoxDigest, 64)))
}
func (v SyncPullRequest) Validate() error {
	return valid(v.KeyGen > 0 && v.KeyGen <= math.MaxInt64 && v.SyncRevision <= math.MaxInt64)
}
func (v SyncPullResponse) Validate() error { return valid(SyncPackage(v).valid()) }
func (v SyncPushRequest) Validate() error  { return valid(SyncPackage(v).valid()) }
func (v SyncPushResponse) Validate() error {
	return valid(v.SyncRevision > 0 && SyncPullRequest(v).Validate() == nil)
}
func (v UpdatePlanRequest) Validate() error {
	return valid(v.Channel.Valid() && (v.TargetVersion == "" || validText(v.TargetVersion)))
}
func (v UpdatePlanResponse) Validate() error {
	return valid(validText(v.TargetVersion) && v.Capability.Valid())
}
func (v UpdateStartRequest) Validate() error {
	return valid(ValidOperationID(v.OperationID) && validText(v.TargetVersion))
}
func (v UpdateStatusRequest) Validate() error { return valid(ValidOperationID(v.OperationID)) }
func (v UpdateCancelRequest) Validate() error { return UpdateStatusRequest(v).Validate() }
func (v UpdateStatusResponse) Validate() error {
	return valid(ValidOperationID(v.OperationID) && v.Status.Valid())
}
func (v UpdateStartResponse) Validate() error  { return UpdateStatusResponse(v).Validate() }
func (v UpdateCancelResponse) Validate() error { return UpdateStatusResponse(v).Validate() }
func (GroupLeaveRequest) Validate() error      { return nil }
func (GroupLeaveResponse) Validate() error     { return nil }
