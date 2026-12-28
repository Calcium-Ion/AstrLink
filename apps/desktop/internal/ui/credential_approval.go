package ui

import (
	"context"
	"slices"

	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// Only the host sets the window label. Include the ephemeral request ID
// so a late close or reply cannot reach a replacement prompt. Never include
// a URL, session identifier or input value in the native title or preload.
const CredentialApprovalPrefix = "credential-approval-"

// CredentialApprovalPresenter opens a top-level window even when the main
// window has been reclaimed. The window lives only as long as this review.
func CredentialApprovalPresenter(h *host.Host) credentialbroker.Present {
	return func(ctx context.Context, request credentialbroker.BrokerApproval, dismiss context.CancelFunc) {
		if ctx.Err() != nil {
			return
		}
		label := CredentialApprovalPrefix + request.ID
		height := 470 + len(request.Fields)*66
		if request.Scheme == "fields" {
			height -= 66
		}
		if request.Session != "" {
			height += 78
		}
		if request.Scheme == "basic" {
			height += 60
		}
		if slices.Contains(request.Sources, "onepassword") || slices.Contains(request.Sources, "keychain") {
			height += 36
		}
		w := shell.NewWindow(label, shell.WindowOptions{
			Title: h.Instance().Name(), Preload: h.PreloadScript(label),
			Width: 496, Height: min(height, 560), MinWidth: 380, MinHeight: 360,
			AlwaysOnTop: true,
		})
		if w == nil {
			dismiss()
			return
		}
		w.OnClosed(dismiss)
		context.AfterFunc(ctx, w.Close)
		if w.IsDestroyed() {
			dismiss()
			return
		}
		w.OnReadyToShow(func() {
			if ctx.Err() != nil || w.IsClosing() {
				return
			}
			if shell.CanShowInactive() {
				w.ShowInactive()
			} else {
				// Some compositors cannot show an inactive window. The prompt
				// has no default affirmative action or focused password field.
				w.Show()
			}
		})
	}
}
