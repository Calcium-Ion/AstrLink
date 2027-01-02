package service

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

type settings struct {
	TransportSettings
	enabled, discovery, auto, confirm, box, forgetPending, allowInput bool
	approved                                                          []store.LANNetwork
}

type Service struct {
	inputLimits                   inputLimits // protected by change, retained across reconnects
	cfg                           Config
	lifecycle                     sync.Mutex
	ports                         map[netip.Addr]uint16
	change                        sync.Mutex // serialize staging, Core merges and membership changes
	mu                            sync.RWMutex
	host                          *store.Store
	openErr                       error
	removeFile                    func(string) error
	forgetMarked                  bool // independent of the authenticated DB flag
	net                           *network
	pair                          *pairAttempt
	settings                      settings
	peers                         map[string]PeerView
	keyGen, revision, boxRevision uint64
	boxDigest                     string
	latest                        *connect.SyncPackage
	export                        *pendingExport
	proposal                      *pendingProposal
	syncActivity                  syncActivity // guarded by change
	queue                         map[string]intent
	cancellations                 map[string]string
	lifetime                      context.Context
	shutdown                      context.CancelFunc
	jobs                          sync.WaitGroup
	updateMu                      sync.Mutex
	delivery                      sync.Mutex
	events                        chan struct{}
	observerMu                    sync.Mutex
	observer                      func(ConnectSnapshot)
	operations                    map[string]*operation
}

func initialSettings(cfg Config) settings {
	return settings{
		TransportSettings: TransportSettings{LAN: len(cfg.AllowedLAN) > 0, Tailscale: cfg.Tailscale, RelayMode: "official"},
		auto:              true, box: true, discovery: cfg.Discovery,
	}
}

func New(cfg Config) (*Service, error) {
	if err := configureStore(&cfg); err != nil {
		return nil, err
	}
	if cfg.Clock.Now == nil {
		cfg.Clock.Now = time.Now
	}
	if cfg.Clock.Wait == nil {
		cfg.Clock.Wait = transport.Wait
	}
	cfg.setTimingDefaults()
	cfg.AllowedLAN = slices.Clone(cfg.AllowedLAN)
	if cfg.RelayURL != "" && relayclient.ValidateURL(cfg.RelayURL) != nil {
		// A malformed deployment override disables only the official route.
		cfg.RelayURL = ""
	}
	life, cancel := context.WithCancel(context.Background())
	s := &Service{
		lifetime: life, shutdown: cancel, events: make(chan struct{}, 1),
		cfg: cfg, host: cfg.Store, ports: make(map[netip.Addr]uint16), removeFile: os.Remove,
		peers:      make(map[string]PeerView),
		queue:      make(map[string]intent),
		operations: make(map[string]*operation),
		settings:   initialSettings(cfg),
	}
	if cfg.Directory != "" {
		if err := s.loadForgetMarker(); err != nil {
			cancel()
			return nil, safe(err)
		}
	}
	if cfg.Store != nil {
		if err := s.loadSettings(life); err != nil {
			cancel()
			return nil, safe(err)
		}
	}
	s.jobs.Go(s.emitSnapshots)
	return s, nil
}

// No raw network, persistence, updater or Core error crosses a UI/RPC boundary.
func safe(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, connect.InvalidFrame):
		return connect.InvalidFrame
	case errors.Is(err, relayclient.ErrUnavailable):
		return connect.RelayUnavailable
	case errors.Is(err, relayclient.ErrRoomTaken):
		return connect.RelayRoomTaken
	case errors.Is(err, relayclient.ErrRateLimited):
		return connect.RateLimited
	}
	switch err {
	case connect.VerifyFailed, connect.NotAllowed, connect.Busy, connect.Revoked,
		connect.StaleGeneration, connect.StaleRevision, connect.Expired, connect.UnsupportedInstall,
		connect.IdentityChanged, connect.RateLimited, connect.RelayUnavailable, connect.RelayRoomTaken,
		context.Canceled, context.DeadlineExceeded, store.ErrReviewRequired, store.ErrKeystoreLocked, transport.ErrOffline, relayclient.ErrConflict, relayclient.ErrTooLarge:
		return err
	}
	return connect.VerifyFailed
}

func wireError(err error) connect.ErrorCode {
	if e, ok := safe(err).(connect.ErrorCode); ok {
		return e
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.Expired
	}
	return connect.VerifyFailed
}

type network struct {
	localID             string
	allowInput          atomic.Bool
	inputs              inputState
	revoked, forked     atomic.Bool
	deliveringRekey     atomic.Bool
	lastBoxID, lastETag string
	lastBoxGen          uint64 // manifest generation used to verify the mailbox, guarded by change
	auto, confirm       atomic.Bool
	*Service
	ctx             context.Context
	cancel          context.CancelFunc
	options         settings   // protected by mu once published
	interfaceMu     sync.Mutex // serialize scans, port reuse and listener changes
	watching        atomic.Bool
	routeMu         sync.Mutex // serialize peer route read-modify-write
	presence        map[string]map[string]peerPresence
	primaryStatus   chan struct{}
	topologyChanged chan struct{}
	manager         *transport.SessionManager
	tunnel          *relayclient.TunnelClient
	box             RelayBoxClient
	bindings        []transport.Binding
	listeners       []*transport.Listener
	registered      chan struct{}
	registration    sync.Once
	refresh         chan struct{}
	localChanges    chan struct{}
	vaultLocked     atomic.Bool
	vaultWake       chan struct{}
	monitorWake     chan struct{}
	retryNow        context.CancelFunc // protected by mu, set only during registration backoff
	waking          map[string]chan struct{}
	reconciling     map[string]bool
	wakeSlots       chan struct{}
	pollHints       chan struct{}
	workers         sync.WaitGroup
	slots           chan struct{}
	mu              sync.Mutex
	rotation        sync.Mutex
	pendingMerge    *mergeDelivery // protected by rotation
	known           map[netip.AddrPort]time.Time
	wrongPeers      map[wrongPeerKey]time.Time
	wrongPeerEpoch  uint64
	calls           map[string]chan struct{}
	streams         map[*transport.Session]*stream
	catching        map[string]bool
	compared        map[string]meshCheck
}

func (s *Service) acquire(parent context.Context) (*network, context.Context, func(), error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := s.net
	if n == nil || n.ctx.Err() != nil {
		return nil, nil, nil, connect.NotAllowed
	}
	n.workers.Add(1)
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(n.ctx, cancel)
	return n, ctx, func() { stop(); cancel(); n.workers.Done() }, nil
}

func (n *network) run(f func()) {
	n.workers.Go(f)
}

func (n *network) signal() {
	select {
	case n.refresh <- struct{}{}:
	default:
	}
}

// NotifyLocalChange coalesces successful desktop configuration writes.
// Core remains authoritative about whether there is anything to export.
func (s *Service) NotifyLocalChange() {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if n := s.net; n != nil && n.auto.Load() && n.cfg.Sync != nil {
		select {
		case n.localChanges <- struct{}{}:
		default:
		}
	}
}

func (s *Service) stop() {
	s.mu.Lock()
	n := s.net
	s.net = nil
	s.mu.Unlock()
	if n == nil {
		return
	}
	n.stop()
}

func (n *network) stop() {
	n.cancel()
	for _, l := range n.currentListeners() {
		l.Close()
	}
	n.manager.SetRelay(false)
	n.manager.DropAll()
	n.workers.Wait()
}

func (s *Service) Close() {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.shutdown()
	s.stop()
	s.jobs.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Directory != "" && s.host != nil {
		_ = s.host.Close()
		s.host = nil
	}
}

func (s *Service) start(ctx context.Context, opt settings, resume bool) error {
	// A locked vault or a disappearing interface must never keep the relay
	// running after the user switches to direct only.
	if !opt.Relay && s.net != nil && s.settings.Relay {
		s.stop()
	}
	state, err := s.host.Snapshot(ctx)
	if err != nil {
		return safe(err)
	}
	defer state.GroupKeys.Clear()
	n := &network{
		Service: s, options: opt, localID: state.Device.Identity.DeviceID(),
		presence:      make(map[string]map[string]peerPresence),
		primaryStatus: make(chan struct{}, 1), topologyChanged: make(chan struct{}, 1),
		vaultWake: make(chan struct{}, 1), monitorWake: make(chan struct{}, 1),
		waking: make(map[string]chan struct{}), wakeSlots: make(chan struct{}, maxSyncFanOut),
		reconciling:  make(map[string]bool),
		localChanges: make(chan struct{}, 1), registered: make(chan struct{}), refresh: make(chan struct{}, 1), known: make(map[netip.AddrPort]time.Time),
		streams: make(map[*transport.Session]*stream), catching: make(map[string]bool), compared: make(map[string]meshCheck), calls: make(map[string]chan struct{}), slots: make(chan struct{}, 32),
	}
	me, _ := state.Manifest.Member(n.localID)
	n.allowInput.Store(opt.allowInput && me.Role == connect.Primary)
	n.auto.Store(opt.auto)
	n.confirm.Store(opt.confirm)
	if opt.Relay {
		raw := s.cfg.RelayURL
		if opt.RelayMode == "custom" {
			raw = opt.CustomRelayURL
		} else {
			n.tunnel = s.cfg.Tunnel
			n.box = s.cfg.Box
		}
		if n.tunnel == nil {
			if raw == "" {
				return connect.RelayUnavailable
			}
			n.tunnel, err = relayclient.NewTunnelClient(raw, relayclient.WithProxy(s.cfg.Proxy))
			if err != nil {
				return connect.InvalidFrame
			}
		}
		if n.box == nil && opt.box {
			n.box, err = relayclient.NewBoxClient(raw, relayclient.WithProxy(s.cfg.Proxy))
			if err != nil {
				return connect.InvalidFrame
			}
		}
		if !opt.box {
			n.box = nil
		}
		if n.box != nil {
			n.pollHints = make(chan struct{}, 1)
		}
	}
	all, err := n.detect(opt)
	if err != nil && !opt.Relay {
		return safe(err)
	}
	s.stop()
	n.ctx, n.cancel = context.WithCancel(context.Background())
	n.manager = transport.NewSessionManager(n.ctx, s.host, s.cfg.Clock, n.box)
	n.manager.SetRelay(opt.Relay)
	activated := false
	defer func() {
		if !activated {
			n.stop()
		}
	}()
	var listenErr error
	for _, b := range all {
		l, err := n.openListener(b, opt)
		if err != nil {
			listenErr = err
			continue
		}
		n.listeners = append(n.listeners, l)
		n.bindings = append(n.bindings, b)
	}
	if listenErr != nil && len(n.listeners) == 0 && !opt.Relay {
		return safe(listenErr)
	}
	if state.Manifest.Generation != 0 {
		if err = n.recoverSync(ctx, state); err != nil {
			return safe(err)
		}
		// The issuing mode determines whether a merge needs publication.
		// A direct-only restart must still withhold an unconfirmed beacon.
		rows, err := s.host.PendingRekeys(ctx)
		if err != nil {
			return safe(err)
		}
		for i := range rows {
			if rows[i].Reconciliation && rows[i].KeyGen == state.Manifest.KeyGen {
				n.awaitPublication(rows[i].KeyGen-1, rows[i].KeyGen)
				break
			}
		}
		clear(rows)
	}
	cancellations, err := s.host.PendingCancellations(ctx)
	if err != nil {
		return safe(err)
	}
	s.mu.Lock()
	s.cancellations = cancellations
	s.mu.Unlock()
	if err := n.reconcileReceipt(ctx); err != nil {
		return safe(err)
	}
	poll := state.Manifest.Generation != 0 && n.box != nil
	if poll && !resume {
		_ = n.poll(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	opt.allowInput = n.allowInput.Load()
	// Commit consent only after cancellable activation has succeeded.
	// Resuming an existing installation never needs to rewrite consent.
	if !resume {
		opt.enabled = true
		if err = s.commitActivation(ctx, opt); err != nil {
			return safe(err)
		}
	}
	activated = true
	s.mu.Lock()
	s.settings = opt
	s.net = n
	s.mu.Unlock()
	s.notify()
	for _, l := range n.listeners {
		n.run(func() { n.listen(l) })
	}
	if poll && resume {
		// A captive portal must not hold lifecycle or the startup RPC gate.
		// Disable cancels this request and joins the worker.
		n.run(func() { _ = n.poll(n.ctx) })
	}
	if n.pollHints != nil {
		n.run(n.pollOnHint)
		n.run(n.pollFallback)
	}
	n.run(n.routes)
	n.run(n.monitor)
	n.run(n.statusLoop)
	n.run(n.localChangeLoop)
	if opt.LAN || opt.Tailscale {
		n.startWatcher()
		if n.tunnel == nil && state.Manifest.Generation != 0 {
			n.wakeMonitor()
		}
	}
	return nil
}

func (s *Service) enable(ctx context.Context, mode string) error {
	if mode == "resume" {
		return s.Resume(ctx)
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if mode != "direct_only" && mode != "relay" {
		return connect.InvalidFrame
	}
	if s.lifetime.Err() != nil {
		return context.Canceled
	}
	if s.forgetMarked {
		return store.ErrReviewRequired
	}
	if err := s.open(ctx); err != nil {
		return err
	}
	opt := s.currentSettings()
	if opt.forgetPending {
		return store.ErrReviewRequired
	}
	opt.Relay = mode == "relay"
	if len(s.cfg.AllowedLAN) == 0 && (opt.Relay || s.cfg.LANOnFirstDirect) {
		saved, err := s.host.LocalSettings(ctx)
		if err != nil {
			return safe(err)
		}
		if saved == nil {
			approved, err := transport.CurrentLAN(s.cfg.Interfaces)
			if !opt.Relay && err != nil {
				return safe(err)
			}
			opt.LAN = !opt.Relay || err == nil && len(approved) != 0
			opt.approved = approved
		}
	}
	// Enable selects the transport. Only UpdateSettings changes the
	// chosen relay endpoint, including across direct-only intervals.
	if opt.Relay {
		switch opt.RelayMode {
		case "":
			opt.RelayMode = "official"
		case "official", "custom":
		default:
			return connect.InvalidFrame
		}
	}
	return s.start(ctx, opt, false)
}

// Activity belongs to the local installation, including while paused.
func (s *Service) clearActivities(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.lifetime.Err() != nil {
		return context.Canceled
	}
	if err := s.openExisting(ctx); err != nil {
		return err
	}
	if s.host == nil {
		return connect.NotAllowed
	}
	return s.host.ClearEvents(ctx)
}

func (s *Service) currentSettings() settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

func (s *Service) disable(ctx context.Context, forget bool) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.lifetime.Err() != nil {
		return context.Canceled
	}
	defer s.notify()
	// A Disable can race the very first Resume or follow a canceled start.
	// Always consult the installation, even if memory says it is disabled.
	if err := s.openExisting(ctx); err != nil {
		if forget && errors.Is(err, store.ErrReviewRequired) {
			s.stop()
			return s.finishForget(ctx, true)
		}
		return err
	}
	if s.host != nil {
		opt := s.currentSettings()
		opt.enabled = false
		opt.forgetPending = opt.forgetPending || forget
		if forget {
			opt.allowInput = false
		}
		if err := s.host.SaveSettings(ctx, opt.persistent(), nil, nil); err != nil {
			s.stop()
			if forget && errors.Is(err, store.ErrReviewRequired) {
				return s.finishForget(ctx, true)
			}
			return safe(err)
		}
		s.mu.Lock()
		// A concurrent demotion can only revoke input consent.
		opt.allowInput = opt.allowInput && s.settings.allowInput
		s.settings = opt
		s.mu.Unlock()
	}
	if forget && s.net != nil {
		s.net.allowInput.Store(false)
		s.net.invalidateInputs(nil)
		s.net.leaveGroup(ctx)
	}
	s.stop()
	if !forget {
		return nil
	}
	return s.finishForget(ctx, false)
}

// All writers have stopped. A verified departure is retried using the
// original group ID. Only a confirmed Disable(true) may recover from an
// unverifiable installation by clearing Core's own pin without a group ID.
func (s *Service) finishForget(ctx context.Context, review bool) error {
	if err := s.markForget(); err != nil {
		return safe(err)
	}
	if s.cfg.Sync != nil {
		switch {
		case review:
			if err := s.cfg.Sync.ClearGroup(ctx); err != nil {
				return safe(err)
			}
		case s.host != nil:
			state, err := s.host.Snapshot(ctx)
			state.GroupKeys.Clear()
			if err != nil {
				return safe(err)
			}
			if id := state.Manifest.GroupID; id != "" {
				if err := s.cfg.Sync.ResetGroup(ctx, id, ""); err != nil {
					return safe(err)
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settings.enabled = false
	s.settings.forgetPending = true
	if err := s.forget(ctx); err != nil {
		return err
	}
	s.settings = initialSettings(s.cfg)
	s.inputLimits = inputLimits{}
	s.forgetMarked = false
	s.openErr = nil
	s.latest = nil
	s.export = nil
	s.proposal = nil
	s.syncActivity = syncActivity{}
	s.revision = 0
	s.boxRevision = 0
	s.boxDigest = ""
	s.keyGen = 0
	clear(s.ports)

	clear(s.peers)
	clear(s.queue)
	clear(s.cancellations)
	return nil
}

func (s *Service) patch(ctx context.Context, p ConnectSettingsPatch) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.lifetime.Err() != nil {
		return context.Canceled
	}
	if s.forgetMarked {
		return store.ErrReviewRequired
	}
	if s.host == nil && s.cfg.Directory != "" {
		if err := s.open(ctx); err != nil {
			return err
		}
	}
	opt := s.currentSettings()
	if opt.forgetPending {
		return store.ErrReviewRequired
	}
	if p.LAN != nil {
		opt.approved = nil
		if *p.LAN && len(s.cfg.AllowedLAN) == 0 {
			var err error
			opt.approved, err = transport.CurrentLAN(s.cfg.Interfaces)
			if err != nil {
				return safe(err)
			}
		}
	}
	for _, v := range []struct {
		dst *bool
		src *bool
	}{
		{&opt.LAN, p.LAN}, {&opt.Tailscale, p.Tailscale}, {&opt.Relay, p.Relay}, {&opt.discovery, p.Discovery},
		{&opt.auto, p.AutoSyncOnSave}, {&opt.box, p.SyncBoxEnabled}, {&opt.confirm, p.LocalConfirmBeforeSync},
	} {
		if v.src != nil {
			*v.dst = *v.src
		}
	}
	if p.RelayMode != nil {
		opt.RelayMode = *p.RelayMode
	}
	if p.CustomRelayURL != nil {
		opt.CustomRelayURL = *p.CustomRelayURL
	}
	if opt.RelayMode != "custom" && opt.RelayMode != "official" ||
		opt.RelayMode == "custom" && opt.CustomRelayURL == "" ||
		opt.CustomRelayURL != "" && relayclient.ValidateURL(opt.CustomRelayURL) != nil {
		return connect.InvalidFrame
	}
	if s.host == nil && (p.LocalScope != nil || p.LocalAllowRemoteUpdate != nil || p.LocalAllowRemoteInputApproval != nil && *p.LocalAllowRemoteInputApproval) {
		return connect.NotAllowed
	}
	// Disable relay traffic even if the keystore has become unavailable.
	stoppedRelay := s.net != nil && s.settings.Relay && !opt.Relay
	if stoppedRelay {
		s.stop()
	}
	s.change.Lock()
	// Demotion can revoke consent while a settings patch is being prepared.
	opt.allowInput = s.settings.allowInput
	if p.LocalAllowRemoteInputApproval != nil {
		opt.allowInput = *p.LocalAllowRemoteInputApproval
	}
	if s.host != nil {
		err := s.saveWithScope(ctx, "", p.LocalScope, func() error {
			return s.host.SaveSettings(ctx, opt.persistent(), p.LocalScope, p.LocalAllowRemoteUpdate)
		})
		if err != nil {
			s.change.Unlock()
			return safe(err)
		}
	}
	before := s.settings
	restart := stoppedRelay || s.net != nil && (before.Relay != opt.Relay || before.RelayMode != opt.RelayMode ||
		before.CustomRelayURL != opt.CustomRelayURL || before.box != opt.box)
	directChanged := before.LAN != opt.LAN || before.Tailscale != opt.Tailscale ||
		before.discovery != opt.discovery || !slices.Equal(before.approved, opt.approved)
	if !restart {
		s.mu.Lock()
		s.settings = opt
		if pair := s.pair; p.LocalConfirmBeforeSync != nil && pair != nil && pair.joining && pair.view.Code != "" && !pair.decided {
			pair.confirmChosen = true
		}
		if n := s.net; n != nil {
			n.mu.Lock()
			n.options = opt
			n.mu.Unlock()
			n.confirm.Store(opt.confirm)
			n.auto.Store(opt.auto)
			n.allowInput.Store(opt.allowInput)
			if !opt.allowInput {
				n.cancelIncomingInput(nil)
			}
		}
		s.mu.Unlock()
	}
	s.change.Unlock()
	if restart {
		return s.start(ctx, opt, false)
	}
	if n := s.net; n != nil {
		if before.allowInput != opt.allowInput {
			n.broadcastInputStatus()
		}
		if directChanged {
			n.refreshInterfaces()
			if opt.LAN || opt.Tailscale {
				n.startWatcher()
			}
			n.signal()
		}
		// A standalone input toggle needs only pinned live status updates.
		if p.LocalAllowRemoteInputApproval == nil || p != (ConnectSettingsPatch{LocalAllowRemoteInputApproval: p.LocalAllowRemoteInputApproval}) {
			n.refreshPeers()
		}
	}
	s.notify()
	return nil
}

func (o settings) persistent() store.LocalSettings {
	return store.LocalSettings{
		LocalAllowRemoteInputApproval: o.allowInput, Enabled: o.enabled, ForgetPending: o.forgetPending, ApprovedLAN: o.approved,
		LAN: o.LAN, Tailscale: o.Tailscale, Relay: o.Relay, RelayMode: o.RelayMode, CustomRelayURL: o.CustomRelayURL,
		Discovery: o.discovery, AutoSyncOnSave: o.auto, LocalConfirmBeforeSync: o.confirm, SyncBoxEnabled: o.box,
	}
}

func (s *Service) loadSettings(ctx context.Context) error {
	v, err := s.host.LocalSettings(ctx)
	if err != nil || v == nil {
		return err
	}
	s.settings = settings{
		allowInput: v.LocalAllowRemoteInputApproval, enabled: v.Enabled, forgetPending: v.ForgetPending, approved: v.ApprovedLAN,
		TransportSettings: TransportSettings{LAN: v.LAN, Tailscale: v.Tailscale, Relay: v.Relay, RelayMode: v.RelayMode, CustomRelayURL: v.CustomRelayURL},
		discovery:         v.Discovery, auto: v.AutoSyncOnSave, confirm: v.LocalConfirmBeforeSync, box: v.SyncBoxEnabled,
	}
	return nil
}

// OnSnapshotChanged replaces the UI subscription. Passing nil detaches it.
// The callback receives only the same redacted values as GetSnapshot.
func (s *Service) OnSnapshotChanged(fn func(ConnectSnapshot)) {
	s.observerMu.Lock()
	s.observer = fn
	s.observerMu.Unlock()
	s.notify()
}

// Activity is best-effort and must never cause an operation to be retried.
// A background update can outlive its network. Use the store that owned
// the claim, and never hold Service.mu during the transaction.
func (n *network) recordActivity(host *store.Store, kind store.EventKind) {
	if host != nil && kind != "" && host.Record(n.lifetime, kind) == nil {
		n.notify()
	}
}

func (s *Service) notify() {
	select {
	case s.events <- struct{}{}:
	default:
	}
}

func (s *Service) emitSnapshots() {
	for {
		select {
		case <-s.lifetime.Done():
			return
		case <-s.events:
			s.observerMu.Lock()
			fn := s.observer
			s.observerMu.Unlock()
			if fn != nil {
				if v, err := s.snapshot(s.lifetime); err == nil {
					fn(v)
				}
			}
		}
	}
}
