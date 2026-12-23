package main

import (
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
)

func registerWindowCommands(router bridge.Router, h *host.Host) (*ui.App, error) {
	app := ui.New(h)
	return app, router.Bind(append([]any{h.WindowService()}, app.Services()...)...)
}
