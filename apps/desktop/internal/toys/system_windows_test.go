package toys

import (
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func TestWindowsUsesNonactivatingPanelFromCreation(t *testing.T) {
	o := petWindowOptions(shell.Rectangle{Width: 1280, Height: 719}, "")
	if !o.Panel || !o.NoActivate {
		t.Fatal("Windows needs WS_EX_NOACTIVATE and MA_NOACTIVATE at creation")
	}
}
