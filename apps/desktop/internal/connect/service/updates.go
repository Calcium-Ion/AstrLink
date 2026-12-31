package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"golang.org/x/mod/semver"
)

type operation struct {
	claim  store.ClaimID
	status connect.OperationStatus
}

func version(v string) string    { return "v" + strings.TrimPrefix(v, "v") }
func validVersion(v string) bool { return len(v) <= 96 && semver.IsValid(version(v)) }

func (n *network) update(ctx context.Context, s *crypto.Session, req any) (any, error) {
	u := n.cfg.Updater
	if u == nil {
		return nil, connect.UnsupportedInstall
	}
	switch v := req.(type) {
	case *connect.UpdatePlanRequest:
		p, err := u.Plan(ctx, *v)
		if errors.Is(err, connect.Busy) {
			return nil, connect.Busy
		}
		if err != nil || p.Validate() != nil || !validVersion(p.TargetVersion) {
			return nil, connect.UnsupportedInstall
		}
		return p, nil
	case *connect.UpdateStartRequest:
		if !validVersion(v.TargetVersion) {
			return nil, connect.InvalidFrame
		}
		if u.Capability() != connect.Unattended || semver.Compare(version(v.TargetVersion), version(u.CurrentVersion())) < 0 {
			return nil, connect.UnsupportedInstall
		}
		if !n.updateMu.TryLock() {
			return nil, connect.Busy
		}
		status, claim, created, err := n.host.AuthorizeAndBeginOperation(ctx, s, *v)
		if err != nil {
			n.updateMu.Unlock()
			return nil, err
		}
		id := v.OperationID
		if !created {
			defer n.updateMu.Unlock()
			st := connect.OperationStatus(status)
			if status == store.Cancelled {
				st = connect.OperationCanceled
			}
			if status == store.Pending {
				n.Service.mu.Lock()
				op := n.operations[id]
				op.claim = claim
				n.operations[id] = op
				n.Service.mu.Unlock()
				if op.status.Valid() {
					st = op.status
				}
			}
			return connect.UpdateStartResponse{OperationID: id, Status: st}, nil
		}
		n.Service.mu.Lock()
		n.operations[id] = operation{claim, connect.OperationPending}
		n.Service.mu.Unlock()
		// Admission can involve a release lookup. A disconnected stream may
		// leave without delaying a transport reload or canceling the claimed job.
		req := *v
		done := make(chan answer, 1)
		n.jobs.Go(func() {
			value, err := n.startUpdate(req, claim)
			n.updateMu.Unlock()
			done <- answer{value, err}
		})
		select {
		case result := <-done:
			return result.value, result.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case *connect.UpdateStatusRequest:
		durable, found := n.recoverOperation(ctx, v.OperationID)
		if found && durable != connect.OperationPending {
			return connect.UpdateStatusResponse{OperationID: v.OperationID, Status: durable}, nil
		}
		r, err := u.Status(v.OperationID)
		if errors.Is(err, connect.Busy) {
			return nil, connect.Busy
		}
		if err != nil && found {
			return connect.UpdateStatusResponse{OperationID: v.OperationID, Status: durable}, nil
		}
		if err != nil || r.OperationID != v.OperationID || r.Validate() != nil {
			return nil, connect.NotAllowed
		}
		n.finishUpdate(r.OperationID, r.Status)
		return r, nil
	case *connect.UpdateCancelRequest:
		status, found := n.recoverOperation(ctx, v.OperationID)
		if !found {
			id, err := store.ParseOperationID(v.OperationID)
			if err != nil {
				return nil, err
			}
			if err := n.host.CancelUnclaimed(ctx, s, id); err != nil {
				return nil, err
			}
			status = connect.OperationCanceled
		}
		if terminalUpdate(status) {
			return connect.UpdateCancelResponse{OperationID: v.OperationID, Status: status}, nil
		}
		r, err := u.Cancel(v.OperationID)
		if errors.Is(err, connect.Busy) {
			return nil, connect.Busy
		}
		if err != nil || r.OperationID != v.OperationID || r.Validate() != nil {
			return nil, connect.NotAllowed
		}
		n.finishUpdate(r.OperationID, r.Status)
		return r, nil
	}
	return nil, connect.InvalidFrame
}

func (n *network) startUpdate(req connect.UpdateStartRequest, claim store.ClaimID) (any, error) {
	id := req.OperationID
	u := n.cfg.Updater
	// A successful start belongs to the host lifetime, independent of the
	// requesting stream. Disconnects cannot start a second copy.
	var r connect.UpdateStartResponse
	var err error
	if a, ok := u.(*CoordinatorAdapter); ok {
		r, err = a.start(n.lifetime, req, func(job func()) {
			n.jobs.Go(func() {
				job()
				n.updateMu.Lock()
				defer n.updateMu.Unlock()
				if latest, e := a.Status(id); e == nil {
					n.finishUpdate(id, latest.Status)
				}
			})
		})
	} else {
		r, err = u.RequestRemoteUpdate(n.lifetime, req)
	}
	if errors.Is(err, connect.Busy) {
		oid, _ := store.ParseOperationID(id)
		n.Service.mu.Lock()
		defer n.Service.mu.Unlock()
		if n.operations[id].claim != claim {
			return nil, connect.Busy
		}
		if err := n.host.ReleaseUnstartedOperation(context.WithoutCancel(n.lifetime), oid, claim); err != nil {
			return nil, err
		}
		delete(n.operations, id)
		return nil, connect.Busy
	}
	if err != nil || r.OperationID != id || r.Validate() != nil {
		n.finishUpdate(id, connect.OperationFailed)
		return nil, connect.UnsupportedInstall
	}
	n.finishUpdate(id, r.Status)
	return r, nil
}

func (n *network) recoverOperation(ctx context.Context, id string) (connect.OperationStatus, bool) {
	oid, err := store.ParseOperationID(id)
	if err != nil {
		return "", false
	}
	status, claim, err := n.host.Operation(ctx, oid)
	if err != nil {
		return "", false
	}
	if status == store.Cancelled {
		return connect.OperationCanceled, true
	}
	if status == store.Pending {
		n.Service.mu.Lock()
		op := n.operations[id]
		op.claim = claim
		n.operations[id] = op
		n.Service.mu.Unlock()
	}
	return connect.OperationStatus(status), true
}

func (n *network) reconcileReceipt(ctx context.Context) error {
	// Transport reloads can overlap a live admission. Cold startup has no
	// such owner and runs after P0 has verified any pending installation.
	if n.cfg.Updater == nil || !n.updateMu.TryLock() {
		return nil
	}
	defer n.updateMu.Unlock()
	pending, err := n.host.PendingOperations(ctx)
	if err != nil || len(pending) == 0 {
		return err
	}
	var receipt connect.UpdateStatusResponse
	if u, ok := n.cfg.Updater.(interface {
		LastResult() (connect.UpdateStatusResponse, error)
	}); ok {
		if r, err := u.LastResult(); err == nil && r.Validate() == nil && terminalUpdate(r.Status) {
			receipt = r
		}
	}
	for oid, claim := range pending {
		id := oid.String()
		status := receipt.Status
		if receipt.OperationID != id {
			live, err := n.cfg.Updater.Status(id)
			switch {
			case errors.Is(err, connect.NotAllowed):
				// A crash between claiming and handing off to P0 left no owner.
				status = connect.OperationFailed
			case err == nil && live.OperationID == id && live.Validate() == nil && terminalUpdate(live.Status):
				status = live.Status
			default:
				continue
			}
		}
		n.Service.mu.Lock()
		n.operations[id] = operation{claim, status}
		n.Service.mu.Unlock()
		if err := n.finishUpdate(id, status); err != nil {
			return err
		}
	}
	return nil
}

func (n *network) finishUpdate(id string, status connect.OperationStatus) error {
	n.Service.mu.Lock()
	defer n.Service.mu.Unlock()
	op, ok := n.operations[id]
	if !ok || op.claim == (store.ClaimID{}) {
		return nil
	}
	defer n.notify()
	op.status = status
	var final store.Status
	switch status {
	case connect.OperationSucceeded:
		final = store.Succeeded
	case connect.OperationCanceled:
		final = store.Cancelled
	case connect.OperationFailed, connect.OperationDeferred, connect.OperationRecoveryRequired:
		final = store.Status(status)
	}
	if final != "" {
		oid, _ := store.ParseOperationID(id)
		if err := n.host.FinishOperation(context.WithoutCancel(n.ctx), oid, op.claim, final); err != nil {
			n.operations[id] = op
			return err
		}
		delete(n.operations, id)
		return nil
	}
	n.operations[id] = op
	return nil
}

type BatchItem struct {
	DeviceID      string                    `json:"device_id"`
	OperationID   string                    `json:"operation_id"`
	TargetVersion string                    `json:"target_version"`
	Capability    connect.InstallCapability `json:"install_capability"`
	State         string                    `json:"state"`
	Queued        bool                      `json:"queued"`
	Error         connect.ErrorCode         `json:"error,omitempty"`
}

type BatchUpdatePlan struct {
	Strategy string      `json:"strategy"`
	Devices  []BatchItem `json:"devices"`
}

type BatchUpdateResult BatchUpdatePlan

type intent struct {
	// Local queue metadata is excluded from the signed wire payload.
	owner       string
	inBox       bool
	Active      bool   `json:"active,omitempty"`
	DeviceID    string `json:"device_id"`
	OperationID string `json:"operation_id"`
	Strategy    string `json:"strategy"`
	Target      string `json:"target"`
	Expires     int64  `json:"expires"`
}

const intentTTL = 24 * time.Hour

func strategyChannel(strategy string, local connect.Channel) (connect.Channel, bool) {
	switch strategy {
	case "native", "match", "per_device", "device_channel", "same_version":
		return local, true
	case "stable", "latest_stable":
		return connect.Stable, true
	case "preview", "latest_preview":
		return connect.Preview, true
	default:
		return "", false
	}
}

func (q intent) valid(now time.Time) bool {
	_, ok := strategyChannel(q.Strategy, connect.Stable)
	return ok && connect.ValidOperationID(q.OperationID) && q.Expires > now.Unix() && q.Expires <= now.Add(intentTTL+5*time.Minute).Unix() &&
		(q.Target == q.Strategy && q.Strategy != "same_version" && q.Strategy != "match" || validVersion(q.Target))
}

func (n *network) consumeIntent(ctx context.Context, state store.State, p connect.SyncPackage) bool {
	defer state.GroupKeys.Clear()
	q, ok := n.openIntent(state, p)
	if !ok || q.Active || q.DeviceID != state.Device.Identity.DeviceID() || n.cfg.Updater == nil {
		return true
	}
	signer, err := state.Manifest.Member(p.Signature.SignerDeviceID)
	if err != nil {
		return true
	}
	auth := &crypto.Session{Peer: signer.PublicDevice, KeyGen: state.Manifest.KeyGen}
	if n.host.AuthorizeSession(ctx, auth, connect.UpdatePlan) != nil {
		return true
	}
	channel, _ := strategyChannel(q.Strategy, n.cfg.Updater.Channel())
	target := q.Target
	if target == q.Strategy {
		plan, err := n.cfg.Updater.Plan(ctx, connect.UpdatePlanRequest{Channel: channel})
		if err != nil || plan.Validate() != nil {
			return false
		}
		target = plan.TargetVersion
	}
	if !q.valid(n.cfg.Clock.Now()) {
		return true
	}
	_, err = n.update(ctx, auth, &connect.UpdateStartRequest{OperationID: q.OperationID, TargetVersion: target})
	return !errors.Is(err, connect.Busy)
}

func (n *network) batch(ctx context.Context, strategy string, ids []string, start, queue bool) (BatchUpdatePlan, error) {
	defer n.notify()
	out := BatchUpdatePlan{Strategy: strategy, Devices: []BatchItem{}}
	if _, ok := strategyChannel(strategy, connect.Stable); !ok || len(ids) == 0 || len(ids) > group.MaxMembers {
		return out, connect.InvalidFrame
	}
	state, err := n.host.Snapshot(ctx)
	defer state.GroupKeys.Clear()
	if err != nil {
		return out, err
	}
	me, err := state.Manifest.Member(state.Device.Identity.DeviceID())
	if err != nil || me.Role != connect.Primary {
		return out, connect.NotAllowed
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if _, err := state.Manifest.Member(id); err != nil || id == me.DeviceID || seen[id] {
			return out, connect.NotAllowed
		}
		seen[id] = true
	}
	for _, id := range ids {
		q := intent{owner: me.DeviceID, DeviceID: id, Strategy: strategy, Target: strategy}
		if strategy == "same_version" || strategy == "match" {
			if n.cfg.Updater == nil || !validVersion(n.cfg.Updater.CurrentVersion()) {
				return out, connect.UnsupportedInstall
			}
			q.Target = n.cfg.Updater.CurrentVersion()
		}
		if start {
			q.OperationID = store.NewOperationID().String()
			q.Expires = n.cfg.Clock.Now().Add(intentTTL).Unix()
		}
		if start && n.pendingCancel(id) != "" {
			out.Devices = append(out.Devices, BatchItem{DeviceID: id, Error: connect.Busy})
			continue
		}
		item, err := n.sendUpdate(ctx, q, start)
		if errors.Is(err, transport.ErrOffline) && start && queue {
			err = n.queueOffline(ctx, q)
			if err == nil {
				item.State = "queued"
				item.Queued = true
				item.TargetVersion = q.Target
			}
		}
		if err != nil {
			item.Error = wireError(err)
		}
		out.Devices = append(out.Devices, item)
	}
	return out, nil
}

func (n *network) queueOffline(ctx context.Context, q intent) error {
	// Do not expose a deliverable intent until its mailbox CAS succeeds.
	n.delivery.Lock()
	defer n.delivery.Unlock()
	if n.pendingCancel(q.DeviceID) != "" {
		return connect.Busy
	}
	if n.box != nil {
		// Keep the CAS and its local queue entry in the same order as
		// snapshot writes and mailbox reconciliation.
		n.change.Lock()
		defer n.change.Unlock()
		if err := n.writeIntentLocked(ctx, q, false); err != nil {
			return err
		}
		q.inBox = true
	}
	n.Service.mu.Lock()
	n.queue[q.DeviceID] = q
	n.Service.mu.Unlock()
	return nil
}

func (n *network) sendUpdate(ctx context.Context, q intent, start bool) (BatchItem, error) {
	id := q.DeviceID
	item := BatchItem{DeviceID: id, OperationID: q.OperationID}
	v, err := n.call(ctx, id, connect.StatusGet, connect.StatusGetRequest{})
	if err != nil {
		return item, err
	}
	status := v.(*connect.StatusGetResponse)
	channel, _ := strategyChannel(q.Strategy, status.Channel)
	req := connect.UpdatePlanRequest{Channel: channel}
	if q.Strategy == "same_version" || q.Strategy == "match" {
		req.TargetVersion = q.Target
	}
	v, err = n.call(ctx, id, connect.UpdatePlan, req)
	if err == nil || err == connect.NotAllowed {
		n.Service.mu.Lock()
		peer := n.peers[id]
		peer.consentKnown = true
		peer.AllowRemoteUpdate = err == nil
		n.peers[id] = peer
		n.Service.mu.Unlock()
	}
	if err != nil {
		return item, err
	}
	plan := v.(*connect.UpdatePlanResponse)
	item.TargetVersion = plan.TargetVersion
	item.Capability = plan.Capability
	if req.TargetVersion != "" && version(plan.TargetVersion) != version(req.TargetVersion) {
		return item, connect.UnsupportedInstall
	}
	if !validVersion(item.TargetVersion) || semver.Compare(version(item.TargetVersion), version(status.Version)) < 0 {
		return item, connect.UnsupportedInstall
	}
	if !start {
		return item, nil
	}
	if !q.valid(n.cfg.Clock.Now()) {
		return item, connect.Expired
	}
	if plan.Capability != connect.Unattended {
		return item, connect.UnsupportedInstall
	}
	v, err = n.call(ctx, id, connect.UpdateStart, connect.UpdateStartRequest{OperationID: q.OperationID, TargetVersion: item.TargetVersion})
	if err != nil {
		return item, err
	}
	r := v.(*connect.UpdateStartResponse)
	if r.OperationID != q.OperationID {
		return item, connect.InvalidFrame
	}
	item.State = string(r.Status)
	n.Service.mu.Lock()
	peer := n.peers[id]
	peer.UpdateOperationID = q.OperationID
	peer.UpdateState = r.Status
	peer.UpdateTarget = item.TargetVersion
	n.peers[id] = peer
	n.Service.mu.Unlock()
	if n.box != nil {
		q.Target = item.TargetVersion
		q.Active = true
		_ = n.writeIntent(ctx, q, false)
	}
	n.notify()
	return item, nil
}

func (n *network) deliver(ctx context.Context, id string) {
	n.delivery.Lock()
	defer n.delivery.Unlock()
	if op := n.pendingCancel(id); op != "" {
		_ = n.sendCancellation(ctx, id, op)
		return
	}
	// A reconnect racing a snapshot CAS must see the reconciled queue.
	// Release change before making any peer RPC.
	n.change.Lock()
	n.Service.mu.Lock()
	q, ok := n.queue[id]
	if ok && !q.valid(n.cfg.Clock.Now()) {
		delete(n.queue, id)
		ok = false
	}
	n.Service.mu.Unlock()
	n.change.Unlock()
	if !ok {
		return
	}
	if q.owner != "" {
		state, err := n.host.Snapshot(ctx)
		defer state.GroupKeys.Clear()
		if err != nil || state.Device.Identity.DeviceID() != q.owner {
			return
		}
	}
	if _, err := n.sendUpdate(ctx, q, true); err != nil {
		return
	}
	n.notify()
	n.Service.mu.Lock()
	if n.queue[id] == q {
		delete(n.queue, id)
	}
	n.Service.mu.Unlock()
}

func terminalUpdate(status connect.OperationStatus) bool {
	switch status {
	case connect.OperationSucceeded, connect.OperationCanceled, connect.OperationFailed, connect.OperationRecoveryRequired, connect.OperationDeferred:
		return true
	}
	return false
}

func (n *network) pendingCancel(id string) string {
	n.Service.mu.RLock()
	defer n.Service.mu.RUnlock()
	return n.cancellations[id]
}

func (n *network) cancelRemote(ctx context.Context, id, op string) error {
	n.delivery.Lock()
	defer n.delivery.Unlock()
	// The target may already be installing an intent that is still in the
	// mailbox. Persist the retry before removing its last visible reference.
	if err := n.host.QueueCancellation(ctx, id, op); err != nil {
		return err
	}
	n.Service.mu.Lock()
	n.cancellations[id] = op
	if n.queue[id].OperationID == op {
		delete(n.queue, id)
	}
	n.Service.mu.Unlock()
	n.notify()
	return n.sendCancellation(ctx, id, op)
}

// Called under delivery. A failed RPC leaves the durable operation visible
// and suppresses any local retry of update.start for this peer.
func (n *network) sendCancellation(ctx context.Context, id, op string) error {
	// A temporary mailbox failure must not block a direct cancellation.
	// Keep the retry until both the mailbox and target are reconciled.
	var cleanupErr error
	if n.box != nil {
		cleanupErr = n.writeIntent(ctx, intent{DeviceID: id, OperationID: op}, true)
	}
	var status connect.OperationStatus
	v, err := n.call(ctx, id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: op})
	if err == nil {
		r := v.(*connect.UpdateStatusResponse)
		if r.OperationID != op {
			return connect.InvalidFrame
		}
		status = r.Status
	} else if !errors.Is(err, connect.NotAllowed) {
		return err
	}
	if !terminalUpdate(status) {
		v, err = n.call(ctx, id, connect.UpdateCancel, connect.UpdateCancelRequest{OperationID: op})
		if err != nil {
			return err
		}
		result := v.(*connect.UpdateCancelResponse)
		if result.OperationID != op {
			return connect.InvalidFrame
		}
		status = result.Status
		if !terminalUpdate(status) {
			return connect.Busy
		}
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	if err := n.host.AckCancellation(ctx, id, op); err != nil {
		return err
	}
	n.Service.mu.Lock()
	delete(n.cancellations, id)
	p := n.peers[id]
	p.UpdateOperationID = op
	p.UpdateState = status
	n.peers[id] = p
	n.Service.mu.Unlock()
	n.notify()
	return nil
}

// W1 hello carries capability, while operation progress has its own RPC.
func (n *network) refreshUpdate(ctx context.Context, id string) {
	n.Service.mu.RLock()
	p := n.peers[id]
	n.Service.mu.RUnlock()
	switch p.UpdateState {
	case connect.OperationPending, connect.OperationWaiting, connect.OperationDownloading, connect.OperationVerifying, connect.OperationRestarting:
	default:
		return
	}
	if !connect.ValidOperationID(p.UpdateOperationID) {
		return
	}
	res, err := n.call(ctx, id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: p.UpdateOperationID})
	if err != nil {
		return
	}
	status := res.(*connect.UpdateStatusResponse)
	if status.OperationID != p.UpdateOperationID {
		return
	}
	n.Service.mu.Lock()
	defer n.Service.mu.Unlock()
	current := n.peers[id]
	if current.UpdateOperationID == p.UpdateOperationID && current.UpdateState == p.UpdateState {
		current.UpdateState = status.Status
		n.notify()
		n.peers[id] = current
	}
}
