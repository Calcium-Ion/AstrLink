package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/service"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/netproxy"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/updates"
)

// Connect is the complete WebView surface. The service, IPC client and updater
// are private to the host. Each call checks the native caller before waiting
// for startup or decoding any pairing material in the service.
type Connect struct {
	ready chan struct{}
	api   *service.Bridge
}

func registerConnectCommands(router bridge.Router, h *host.Host, app *shell.App, verified <-chan *updates.Manager, inputs *inputCoordinator) error {
	c := &Connect{ready: make(chan struct{})}
	if err := router.Bind(c); err != nil {
		return err
	}
	started := make(chan struct{})
	h.OnStarted(func() { close(started) })
	app.Observe(func(ctx context.Context) {
		// The main window and the post-install health check start concurrently.
		// Reconcile remote receipts only once the latter has finished.
		select {
		case <-ctx.Done():
			close(c.ready)
			return
		case <-started:
		}
		var manager *updates.Manager
		select {
		case <-ctx.Done():
			close(c.ready)
			return
		case manager = <-verified:
		}
		cfg := connectConfig(h, manager)
		cfg.RemoteInputHandler = inputs
		s, err := service.New(cfg)
		if err != nil {
			// service.New returns a public error code, never configuration data.
			log.Printf("astrlink: unable to initialize Connect: %v", err)
			close(c.ready)
			return
		}
		defer s.Close()
		h.OnConfigChanged(s.NotifyLocalChange)
		// Locked or inconsistent installations expose their paused state
		// through GetSnapshot without blocking desktop startup.
		s.OnSnapshotChanged(func(snap service.ConnectSnapshot) {
			if main := h.MainWindow(); main != nil {
				_ = host.ConnectSnapshotChanged.Emit(main, snap)
			}
		})
		c.api = s.Bridge()
		inputs.service.Store(s)
		defer inputs.service.Store(nil)
		close(c.ready)
		ready := coreReady(h)
		err = s.Resume(ctx)
		// A staged merge or preview may have reached Core before its
		// handshake. Resume rechecks consent in case the user disabled
		// Connect while Core was starting. Never start Core here.
		if !ready && errors.Is(err, connect.VerifyFailed) {
			for ctx.Err() == nil {
				view, changed := h.CoreManager().View()
				if view.Phase == core.PhaseReady {
					_ = s.Resume(ctx)
					break
				}
				select {
				case <-changed:
				case <-ctx.Done():
					return
				}
			}
		}
		<-ctx.Done()
	})
	return nil
}

func connectConfig(h *host.Host, manager *updates.Manager) service.Config {
	relay := os.Getenv("ASTRLINK_CONNECT_RELAY_URL")
	if relay == "" {
		relay = buildinfo.DefaultConnectRelayURL
	}
	name, _ := os.Hostname()
	if !crypto.ValidDeviceName(name) {
		name = host.PlatformName()
	}
	return service.Config{
		Directory: h.Directories().Data, DeviceName: name,
		Vault: store.PlatformVault(h.Directories().Data, h.Instance().Isolated),
		Proxy: func(req *http.Request) (*url.URL, error) {
			if h.NativePreferences().UseSystemProxy {
				return netproxy.Proxy(req)
			}
			return nil, nil
		},
		RelayURL: relay, LANOnFirstDirect: true, Tailscale: true, Discovery: true,
		Sync: service.NewCoreSyncAdapter(h), Updater: service.NewCoordinatorAdapter(manager),
	}
}

func (c *Connect) current(ctx context.Context) (*service.Bridge, error) {
	if host.CallerLabel(ctx) != host.MainLabel {
		return nil, fmt.Errorf("connect commands are restricted to the main window: %w", bridge.ErrUnauthorized)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ready:
		if c.api == nil {
			return nil, errors.New("connect_unavailable")
		}
		return c.api, nil
	}
}

func (c *Connect) GetSnapshot(ctx context.Context) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.GetSnapshot(ctx)
}

func (c *Connect) Enable(ctx context.Context, mode string) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.Enable(ctx, mode)
}

func (c *Connect) Disable(ctx context.Context, forget bool) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.Disable(ctx, forget)
}

func (c *Connect) ClearActivities(ctx context.Context) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.ClearActivities(ctx)
}

func (c *Connect) UpdateSettings(ctx context.Context, patch service.ConnectSettingsPatch) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.UpdateSettings(ctx, patch)
}

func (c *Connect) RenameDevice(ctx context.Context, deviceID, name string) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.RenameDevice(ctx, deviceID, name)
}

func (c *Connect) SetDeviceRole(ctx context.Context, deviceID string, role string, scope *connect.SyncScope) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.SetDeviceRole(ctx, deviceID, role, scope)
}

func (c *Connect) SetDeviceScope(ctx context.Context, deviceID string, scope connect.SyncScope) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.SetDeviceScope(ctx, deviceID, scope)
}

func (c *Connect) SetDeviceRoutePreference(ctx context.Context, deviceID string, route string) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.SetDeviceRoutePreference(ctx, deviceID, route)
}

func (c *Connect) StartPairInvite(ctx context.Context, role string, scope connect.SyncScope) (service.PairInviteView, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.PairInviteView{}, err
	}
	return b.StartPairInvite(ctx, role, scope)
}

func (c *Connect) CancelPair(ctx context.Context) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.CancelPair(ctx)
}

func (c *Connect) ConfirmPair(ctx context.Context, accept bool) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.ConfirmPair(ctx, accept)
}

func (c *Connect) JoinWithPairURI(ctx context.Context, uri string) (service.PairJoinView, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.PairJoinView{}, err
	}
	return b.JoinWithPairURI(ctx, uri)
}

func (c *Connect) RemoveDevice(ctx context.Context, deviceID string) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.RemoveDevice(ctx, deviceID)
}

func (c *Connect) ManualRekey(ctx context.Context) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.ManualRekey(ctx)
}

func (c *Connect) SyncNow(ctx context.Context, deviceID string) (service.SyncTriggerResult, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.SyncTriggerResult{}, err
	}
	return b.SyncNow(ctx, deviceID)
}

func (c *Connect) ResolveSyncProposal(ctx context.Context, proposalID string, approve bool) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.ResolveSyncProposal(ctx, proposalID, approve)
}

func (c *Connect) PlanBatchUpdate(ctx context.Context, strategy string, deviceIDs []string) (service.BatchUpdatePlan, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.BatchUpdatePlan{}, err
	}
	return b.PlanBatchUpdate(ctx, strategy, deviceIDs)
}

func (c *Connect) StartBatchUpdate(ctx context.Context, strategy string, deviceIDs []string, queueOffline bool) (service.BatchUpdateResult, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.BatchUpdateResult{}, err
	}
	return b.StartBatchUpdate(ctx, strategy, deviceIDs, queueOffline)
}

func (c *Connect) CancelRemoteUpdate(ctx context.Context, deviceID string, operationID string) (service.ConnectSnapshot, error) {
	b, err := c.current(ctx)
	if err != nil {
		return service.ConnectSnapshot{}, err
	}
	return b.CancelRemoteUpdate(ctx, deviceID, operationID)
}
