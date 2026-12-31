package service

import (
	"context"
	"sync"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/updates"
)

// CoordinatorAdapter bridges P0's blocking coordinator to Connect.
// P0 always resolves the release locally. Never change channel preferences
// or pass peer-provided release metadata to the installer.
type CoordinatorAdapter struct {
	manager *updates.Manager
	mu      sync.Mutex
	active  string
	cancel  context.CancelFunc
	last    connect.UpdateStatusResponse
}

// NewCoordinatorAdapter shares the release manager and its single P0 coordinator.
func NewCoordinatorAdapter(manager *updates.Manager) *CoordinatorAdapter {
	return &CoordinatorAdapter{manager: manager}
}

var _ Updater = (*CoordinatorAdapter)(nil)

func (a *CoordinatorAdapter) Capability() connect.InstallCapability {
	return connect.InstallCapability(a.manager.Coordinator().Plan().Mode)
}

func (a *CoordinatorAdapter) CurrentVersion() string { return a.manager.Snapshot().CurrentVersion }
func (a *CoordinatorAdapter) Channel() connect.Channel {
	return connect.Channel(a.manager.Snapshot().Preferences.Channel)
}

func (a *CoordinatorAdapter) Plan(ctx context.Context, target connect.UpdatePlanRequest) (connect.UpdatePlanResponse, error) {
	if err := ctx.Err(); err != nil {
		return connect.UpdatePlanResponse{}, err
	}
	v, err := a.manager.ResolveRemoteVersion(ctx, string(target.Channel), target.TargetVersion)
	if updates.IsBusy(err) {
		return connect.UpdatePlanResponse{}, connect.Busy
	}
	if err != nil || !validVersion(v) {
		return connect.UpdatePlanResponse{}, connect.UnsupportedInstall
	}
	return connect.UpdatePlanResponse{TargetVersion: v, Capability: a.Capability()}, nil
}

func (a *CoordinatorAdapter) RequestRemoteUpdate(ctx context.Context, req connect.UpdateStartRequest) (connect.UpdateStartResponse, error) {
	return a.start(ctx, req, func(f func()) { go f() })
}

func (a *CoordinatorAdapter) start(ctx context.Context, req connect.UpdateStartRequest, launch func(func())) (connect.UpdateStartResponse, error) {
	if req.Validate() != nil || !validVersion(req.TargetVersion) {
		return connect.UpdateStartResponse{}, connect.InvalidFrame
	}
	a.mu.Lock()
	if a.active != "" {
		a.mu.Unlock()
		return connect.UpdateStartResponse{}, connect.Busy
	}
	work, cancel := context.WithCancel(ctx)
	a.active = req.OperationID
	a.cancel = cancel
	a.mu.Unlock()
	job, err := a.manager.Coordinator().BeginRemoteVersion(work, req.OperationID, req.TargetVersion)
	if err != nil {
		cancel()
		a.mu.Lock()
		a.active = ""
		a.cancel = nil
		a.mu.Unlock()
		if updates.IsBusy(err) {
			return connect.UpdateStartResponse{}, connect.Busy
		}
		return connect.UpdateStartResponse{}, connect.UnsupportedInstall
	}
	launch(func() {
		defer cancel()
		result, err := job()
		status := updateState(result.State)
		if err != nil && status != connect.OperationCanceled {
			status = connect.OperationFailed
		}
		a.mu.Lock()
		a.last = connect.UpdateStatusResponse{OperationID: req.OperationID, Status: status}
		a.active = ""
		a.cancel = nil
		a.mu.Unlock()
	})
	return connect.UpdateStartResponse{OperationID: req.OperationID, Status: connect.OperationPending}, nil
}

func (a *CoordinatorAdapter) LastResult() (connect.UpdateStatusResponse, error) {
	r, err := a.manager.LastResult()
	if err != nil || r == nil || r.Source != updates.SourceRemote || !connect.ValidOperationID(r.OperationID) {
		return connect.UpdateStatusResponse{}, connect.NotAllowed
	}
	switch r.Status {
	case "succeeded", "failed", "rolled_back", "recovery_required", "canceled":
	default:
		return connect.UpdateStatusResponse{}, connect.NotAllowed
	}
	return connect.UpdateStatusResponse{OperationID: r.OperationID, Status: updateState(r.Status)}, nil
}

func updateState(state string) connect.OperationStatus {
	switch state {
	case "committed", "installing":
		return connect.OperationRestarting
	case "waiting_idle", "running", "checking":
		return connect.OperationWaiting
	case "up_to_date":
		return connect.OperationSucceeded
	case "downloading":
		return connect.OperationDownloading
	case "ready", "verifying":
		return connect.OperationVerifying
	}
	if s := connect.OperationStatus(state); s.Valid() {
		return s
	}
	return connect.OperationFailed
}

func (a *CoordinatorAdapter) Status(id string) (connect.UpdateStatusResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !connect.ValidOperationID(id) {
		return connect.UpdateStatusResponse{}, connect.InvalidFrame
	}
	if a.last.OperationID == id {
		return a.last, nil
	}
	st := a.manager.Coordinator().Status()
	status := connect.OperationPending
	if st.OperationID == id && st.Source == updates.SourceRemote {
		// The manager may outlive a reconstructed adapter.
		status = updateState(st.State)
	} else if a.active != id {
		return connect.UpdateStatusResponse{}, connect.NotAllowed
	}
	return connect.UpdateStatusResponse{OperationID: id, Status: status}, nil
}

func (a *CoordinatorAdapter) Cancel(id string) (connect.UpdateCancelResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !connect.ValidOperationID(id) || a.active != id {
		return connect.UpdateCancelResponse{}, connect.NotAllowed
	}
	coord := a.manager.Coordinator()
	if !coord.Cancel(id) && coord.Status().OperationID == id {
		return connect.UpdateCancelResponse{}, connect.Busy
	}
	a.cancel()
	return connect.UpdateCancelResponse{OperationID: id, Status: connect.OperationCanceled}, nil
}
