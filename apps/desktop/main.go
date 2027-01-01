// Command astrlink-desktop hosts the React frontend and supervises Core.
package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/sigstack"
)

func main() {
	termination := make(chan os.Signal, 1)
	signal.Notify(termination, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(termination)
	profile := buildinfo.Current()
	var app *shell.App
	var startupErr error
	err := sigstack.Run(func() error {
		nsgo.Run(func(scope *core.Scope) {
			router := bridge.NewRouter(bridge.WithErrorLogger(log.Printf))
			app = shell.New(scope, profile, frontendAssets(), router)
			app.WatchTermination(termination)
			if profile.Development && os.Getenv("ASTRLINK_DEV_SHUTDOWN_STDIN") == "1" {
				// A user quit can finish before the supervisor closes the pipe.
				// Never make host shutdown wait for a blocked stdin reader.
				go watchDevShutdown(os.Stdin, shell.Quit)
			}
			sigstack.Keep(shell.Context())
			h := host.New()
			if startupErr = registerCommands(router, h, app); startupErr != nil {
				app.Start(nil, nil)
				shell.Quit()
				return
			}
			app.Start(func() {
				go func() {
					if err := shell.RegisterLinks(); err != nil {
						log.Printf("astrlink: register import links: %v", err)
					}
				}()
				h.Start()
			}, h.Shutdown)
		}, nsgo.InstanceKey(profile.NativeID), nsgo.LaunchFiles(nil), nsgo.LaunchData(shell.LaunchData))
		return startupErr
	})
	if app != nil {
		app.Finish()
	}
	if err != nil {
		log.Fatal(err)
	}
}

func registerCommands(router bridge.Router, h *host.Host, app *shell.App) error {
	var catalog clientconfig.CodexCatalogCache
	if err := registerCoreCommands(router, h, catalog.Invalidate); err != nil {
		return err
	}
	windows, err := registerWindowCommands(router, h)
	if err != nil {
		return err
	}
	if err := registerPluginCommands(router, h, windows); err != nil {
		return err
	}
	if err := registerClientCommands(router, h, &catalog); err != nil {
		return err
	}
	inputs := &inputCoordinator{windows: windows}
	broker := &CredentialBroker{
		host:        h,
		present:     inputs.present,
		openPending: windows.FocusCredentialApproval,
	}
	if err := router.Bind(broker); err != nil {
		return err
	}
	app.Observe(broker.closeOnExit)
	h.OnStarted(broker.refresh)
	if err := registerAgentCommands(router, h, broker.refresh); err != nil {
		return err
	}
	verified, err := registerReleaseCommands(router, h, windows.HasUnsavedEdits)
	if err != nil {
		return err
	}
	if err := registerConnectCommands(router, h, app, verified, inputs); err != nil {
		return err
	}
	return app.RegisterWindowMethods()
}
