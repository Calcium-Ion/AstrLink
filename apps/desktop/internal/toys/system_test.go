package toys

import (
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

func TestTransformsMixedScaleAndNegativeOrigins(t *testing.T) {
	displays := []shell.Display{{Bounds: shell.Rectangle{Width: 1280, Height: 720}, ScaleFactor: 1.5}, {Bounds: shell.Rectangle{X: -1600, Y: -80, Width: 1200, Height: 800}, ScaleFactor: 2}}
	b := rect{-1550, -50, 200, 100}
	for goos, want := range map[string]rect{"windows": {-2300, -60, 400, 200}, "darwin": b, "linux": {-3100, -100, 400, 200}} {
		d := transforms(displays, goos)[1]
		if got := d.pixels(b); got != want || d.points(got) != b {
			t.Errorf("%s: %v, inverse %v", goos, got, d.points(got))
		}
	}
}
