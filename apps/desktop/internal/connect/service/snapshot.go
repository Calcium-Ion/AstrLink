package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type TransportSettings struct {
	LAN            bool   `json:"lan"`
	Tailscale      bool   `json:"tailscale"`
	Relay          bool   `json:"relay"`
	RelayMode      string `json:"relay_mode"`
	CustomRelayURL string `json:"custom_relay_url"`
}

type ConnectSettingsPatch struct {
	LocalAllowRemoteInputApproval *bool              `json:"local_allow_remote_input_approval,omitempty"`
	LAN                           *bool              `json:"lan,omitempty"`
	Tailscale                     *bool              `json:"tailscale,omitempty"`
	Relay                         *bool              `json:"relay,omitempty"`
	RelayMode                     *string            `json:"relay_mode,omitempty"`
	CustomRelayURL                *string            `json:"custom_relay_url,omitempty"`
	Discovery                     *bool              `json:"discovery,omitempty"`
	AutoSyncOnSave                *bool              `json:"auto_sync_on_save,omitempty"`
	SyncBoxEnabled                *bool              `json:"sync_box_enabled,omitempty"`
	LocalAllowRemoteUpdate        *bool              `json:"local_allow_remote_update,omitempty"`
	LocalConfirmBeforeSync        *bool              `json:"local_confirm_before_sync,omitempty"`
	LocalScope                    *connect.SyncScope `json:"local_scope,omitempty"`
}

type RouteLatencies struct {
	LAN       *int64 `json:"lan_ms"`
	Tailscale *int64 `json:"tailscale_ms"`
	Relay     *int64 `json:"relay_ms"`
}

type PeerView struct {
	UpdateOperationID  string `json:"update_operation_id,omitempty"`
	syncedKeyGen       uint64
	consentKnown       bool
	updateObserved     bool                      // saw live progress, not just a recovered mailbox intent
	DeviceID           string                    `json:"device_id"`
	Fingerprint        string                    `json:"fingerprint"`
	Name               string                    `json:"name"`
	Platform           string                    `json:"platform"`
	Arch               string                    `json:"arch"`
	Version            string                    `json:"version"`
	Channel            connect.Channel           `json:"channel"`
	Role               connect.Role              `json:"role"`
	Online             bool                      `json:"online"`
	ActiveRoute        transport.Route           `json:"active_route"`
	PreferredRoute     string                    `json:"preferred_route"`
	Routes             RouteLatencies            `json:"routes"`
	InstallCapability  connect.InstallCapability `json:"install_capability"`
	BusyRequests       int                       `json:"busy_requests"`
	AllowRemoteUpdate  bool                      `json:"allow_remote_update"`
	SyncedRevision     uint64                    `json:"synced_revision"`
	Scope              connect.SyncScope         `json:"scope"`
	UpdateState        connect.OperationStatus   `json:"update_state"`
	UpdateTarget       string                    `json:"update_target"`
	QueuedUpdateTarget string                    `json:"queued_update_target"`
	LastSeenAt         *time.Time                `json:"last_seen_at"`
}

type SyncProposal struct {
	ProposalID string  `json:"proposal_id"`
	Revision   uint64  `json:"revision"`
	Preview    Preview `json:"preview"`
}

type Activity struct {
	Kind store.EventKind `json:"kind"`
	At   time.Time       `json:"at"`
}

type ConnectSnapshot struct {
	LocalAllowRemoteInputApproval bool              `json:"local_allow_remote_input_approval"`
	Enabled                       bool              `json:"enabled"`
	Paused                        bool              `json:"paused"`
	ForgetPending                 bool              `json:"forget_pending"`
	ReviewRequired                bool              `json:"review_required"`
	KeystoreLocked                bool              `json:"keystore_locked"`
	LocalKeyFileFallback          bool              `json:"local_key_file_fallback"`
	LocalDeviceID                 string            `json:"local_device_id"`
	LocalFingerprint              string            `json:"local_fingerprint"`
	LocalDeviceName               string            `json:"local_device_name"`
	LocalRole                     connect.Role      `json:"local_role"`
	LocalChannel                  connect.Channel   `json:"local_channel"`
	LocalVersion                  string            `json:"local_version"`
	GroupID                       string            `json:"group_id"`
	GroupGeneration               uint64            `json:"group_generation"`
	KeyGen                        uint64            `json:"key_gen"`
	SyncRevision                  uint64            `json:"sync_revision"`
	AutoSyncOnSave                bool              `json:"auto_sync_on_save"`
	SyncBoxEnabled                bool              `json:"sync_box_enabled"`
	SyncBoxRevision               uint64            `json:"sync_box_revision"`
	LocalAllowRemoteUpdate        bool              `json:"local_allow_remote_update"`
	LocalConfirmBeforeSync        bool              `json:"local_confirm_before_sync"`
	LocalScope                    connect.SyncScope `json:"local_scope"`
	Transports                    TransportSettings `json:"transports"`
	Peers                         []PeerView        `json:"peers"`
	PendingSyncProposals          []SyncProposal    `json:"pending_sync_proposals"`
	PendingPair                   *PairJoinView     `json:"pending_pair"`
	Activities                    []Activity        `json:"activities"`
}

func localMember(ctx context.Context, host *store.Store, state store.State) (group.Member, bool, error) {
	defer state.GroupKeys.Clear()
	me, err := state.Manifest.Member(state.Device.Identity.DeviceID())
	if err != nil {
		return me, false, err
	}
	p, err := host.Peer(ctx, me.DeviceID)
	if err != nil {
		return me, false, err
	}
	if p.ScopeOverride != nil {
		me.Scope = *p.ScopeOverride
	}
	return me, p.AllowRemoteUpdate, nil
}

func (s *Service) snapshot(ctx context.Context) (ConnectSnapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v := ConnectSnapshot{Enabled: s.net != nil, Transports: s.settings.TransportSettings, LocalConfirmBeforeSync: s.settings.confirm,
		AutoSyncOnSave: s.settings.auto, SyncBoxEnabled: s.settings.box && s.settings.Relay,
		Peers: []PeerView{}, Activities: []Activity{}, PendingSyncProposals: []SyncProposal{}}
	if s.host != nil {
		v.LocalKeyFileFallback = s.host.UsingLocalFile()
	} else if vault, ok := s.cfg.Vault.(interface{ UsingLocalFile(string) bool }); ok {
		v.LocalKeyFileFallback = vault.UsingLocalFile(store.VaultAccount(s.cfg.Directory))
	}
	if s.settings.forgetPending || s.forgetMarked {
		v.Paused = true
		v.ForgetPending = true
	}
	if s.net != nil && (s.net.revoked.Load() || s.net.forked.Load()) {
		v.Paused = true
		v.ReviewRequired = true
	}
	if u := s.cfg.Updater; u != nil {
		v.LocalVersion = u.CurrentVersion()
		v.LocalChannel = u.Channel()
	}
	if v.ForgetPending {
		// An incomplete deletion may have no readable identity or vault.
		return v, nil
	}
	if s.pair != nil {
		p := s.pair.view
		v.PendingPair = &p
	}
	if s.host == nil {
		v.KeystoreLocked = errors.Is(s.openErr, store.ErrKeystoreLocked)
		v.ReviewRequired = errors.Is(s.openErr, store.ErrReviewRequired)
		v.Paused = s.openErr != nil
		return v, nil
	}
	state, local, events, err := s.host.View(ctx)
	if err != nil {
		v.KeystoreLocked = errors.Is(err, store.ErrKeystoreLocked)
		if v.KeystoreLocked && s.net != nil && !s.net.vaultLocked.Swap(true) {
			s.net.invalidateInputs(nil)
			s.net.signal()
		}
		v.ReviewRequired = errors.Is(err, store.ErrReviewRequired)
		v.Paused = true
		if v.KeystoreLocked || v.ReviewRequired {
			return v, nil
		}
		return v, safe(err)
	}
	defer state.GroupKeys.Clear()
	if s.net != nil {
		s.net.wakeVault()
	}
	v.LocalDeviceID = state.Device.Identity.DeviceID()
	v.LocalDeviceName = state.Device.Name
	v.LocalFingerprint = state.Device.Identity.Public().Fingerprint()
	m := state.Manifest
	v.GroupID = m.GroupID
	v.GroupGeneration = m.Generation
	v.KeyGen = m.KeyGen
	if m.Generation == 0 {
		return v, nil
	}
	me, err := m.Member(v.LocalDeviceID)
	if err != nil {
		return v, safe(err)
	}
	v.LocalDeviceName = me.Name
	v.LocalRole = me.Role
	v.LocalAllowRemoteInputApproval = group.CanApproveInput(me.Role, s.settings.allowInput)
	v.LocalScope = me.Scope
	if local.ScopeOverride != nil {
		v.LocalScope = *local.ScopeOverride
	}
	v.LocalAllowRemoteUpdate = local.AllowRemoteUpdate
	if s.keyGen == m.KeyGen {
		v.SyncRevision = s.revision
		v.SyncBoxRevision = s.boxRevision
		if s.proposal != nil {
			proposal := s.proposal.SyncProposal
			proposal.Preview.ApprovalDigest = ""
			v.PendingSyncProposals = append(v.PendingSyncProposals, proposal)
		}
	}
	var reported map[string]uint64
	if s.net != nil && me.Role != connect.Primary {
		reported = s.net.reportedPresence(m)
	}
	for _, member := range m.Members {
		if member.DeviceID == v.LocalDeviceID {
			continue
		}
		p := s.peers[member.DeviceID]
		// Peer revisions are only comparable within a key generation.
		if p.syncedKeyGen != m.KeyGen {
			p.SyncedRevision = 0
		}
		p.DeviceID = member.DeviceID
		p.Fingerprint = member.Identity.Fingerprint()
		p.Name = member.Name
		p.Role = member.Role
		p.Scope = member.Scope
		if p.PreferredRoute == "" {
			p.PreferredRoute = "auto"
		}
		if !p.consentKnown {
			p.AllowRemoteUpdate = group.DefaultRemoteUpdate(member.Role)
		}
		if p.LastSeenAt != nil {
			t := *p.LastSeenAt
			p.LastSeenAt = &t
		}
		if n := s.net; n != nil {
			if active := n.manager.Active(p.DeviceID); active != nil && !active.MigrationOnly && active.KeyGen == m.KeyGen {
				p.Online = true
				p.ActiveRoute = active.Route
			} else if rev, ok := reported[p.DeviceID]; ok {
				p.Online = true
				p.SyncedRevision = max(p.SyncedRevision, rev)
			}
			ms := func(r transport.Route) *int64 {
				d := n.manager.Latency(p.DeviceID, r)
				if d <= 0 {
					return nil
				}
				v := d.Milliseconds()
				return &v
			}
			p.Routes = RouteLatencies{ms(transport.LAN), ms(transport.Tailscale), ms(transport.Relay)}
		}
		if q, ok := s.queue[p.DeviceID]; ok && q.Expires > s.cfg.Clock.Now().Unix() {
			p.QueuedUpdateTarget = q.Target
			p.UpdateOperationID = q.OperationID
		}
		if op := s.cancellations[p.DeviceID]; op != "" {
			if p.UpdateOperationID != op || p.UpdateState == "" {
				p.UpdateState = connect.OperationPending
			}
			p.UpdateOperationID = op
			p.QueuedUpdateTarget = ""
		}
		v.Peers = append(v.Peers, p)
	}
	for _, event := range events {
		v.Activities = append(v.Activities, Activity{event.Kind, event.At})
	}
	return v, nil
}

func (s *Service) seen(peer crypto.PublicDevice, h connect.SessionHelloRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.peers[peer.DeviceID]
	p.Platform = h.Platform
	p.Arch = h.Arch
	p.Channel = h.Channel
	p.Version = h.Version
	p.InstallCapability = h.Capability
	p.recordRevision(h.KeyGen, h.SyncRevision)
	p.BusyRequests = 0
	if h.Busy {
		p.BusyRequests = 1
	}
	t := s.cfg.Clock.Now().UTC()
	p.LastSeenAt = &t
	s.peers[peer.DeviceID] = p
	s.notify()
}

func (p *PeerView) recordRevision(gen, revision uint64) {
	// A response already in flight may predate an applied-status push.
	if p.syncedKeyGen != gen || revision > p.SyncedRevision {
		p.syncedKeyGen, p.SyncedRevision = gen, revision
	}
}

func (s *Service) seenRevision(id string, gen, revision uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.peers[id]
	p.recordRevision(gen, revision)
	s.peers[id] = p
}
