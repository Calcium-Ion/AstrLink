package main

import (
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
)

// registerPluginCommands binds the plugin page and
// the request metadata (src/native-host/commands-plugins.ts).
func registerPluginCommands(router bridge.Router, caller control.Caller, app *ui.App) error {
	api := &control.API{Caller: caller}
	plugins := control.Plugins{
		API:       api,
		Approvals: &control.PluginApprovals{},
		Owner:     host.CallerLabel,
		Window:    app.PluginApprovalWindow(),
	}
	app.SetPluginReview(control.NewPluginReview(plugins, app.PluginReviewLive))
	return router.Bind(
		plugins,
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
