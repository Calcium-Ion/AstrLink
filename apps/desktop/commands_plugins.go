package main

import (
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
)

// registerPluginCommands binds the plugin page, its confirmation window and
// the request metadata (src/native-host/commands-plugins.ts). The bridge registers plugin.asset with Plugins.
func registerPluginCommands(router bridge.Router, h *host.Host, app *ui.App) error {
	api := &control.API{Caller: h}
	return router.Bind(
		control.Plugins{
			API:       api,
			Approvals: &control.PluginApprovals{},
			Owner:     host.CallerLabel,
			Window:    app.PluginApprovalWindow(),
		},
		control.Metadata{API: api},
		PluginFolders{},
	)
}

// PluginFolders is the folder picker of the plugin install dialog.
type PluginFolders struct{}

// PickPluginFolder asks for the folder of a plugin project to install,
// starting at start when it is one. It returns nil when the operator
// canceled.
func (PluginFolders) PickPluginFolder(start *string) (*string, error) { return pickFolder(start) }
