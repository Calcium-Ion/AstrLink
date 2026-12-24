//go:build !darwin && !windows && !linux

package toys

import "github.com/QuantumNous/astrlink/desktop/internal/shell"

// Elsewhere there is no pet.
func platformAvailable() bool { return false }

const platformMinTop = 0.0

func screenOf(bounds, work rect) screen { return screen{frame: bounds, visible: work, scale: 1} }

func dockRect() *rect { return nil }

func styleWindow(*shell.Surface) {}

func preventActivation(*shell.Surface) {}

func frontRegardless(*shell.Surface) {}

type osProbe struct{}

func openOSProbe() osProbe { return osProbe{} }

func (osProbe) buttonDown() bool { return false }

func (osProbe) idleSeconds() (float64, bool) { return 0, false }

func (osProbe) otherWindows() []otherWindow { return nil }

func (osProbe) close() {}
