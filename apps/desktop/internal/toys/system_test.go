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

func TestFullscreenUsesMonitorBoundsInsteadOfWorkArea(t *testing.T) {
	displays := transforms([]shell.Display{
		{Bounds: shell.Rectangle{Width: 1280, Height: 720}, ScaleFactor: 1},
		{Bounds: shell.Rectangle{X: -2560, Y: -100, Width: 1707, Height: 960},
			WorkArea: shell.Rectangle{X: -2560, Y: -100, Width: 1707, Height: 920}, ScaleFactor: 1.5},
	}, "windows")
	video := rect{-2560, -100, 2560, 1440}
	if displays[0].coveredBy(video) || !displays[1].coveredBy(video) {
		t.Fatal("misidentified the full-screen display at 150% scale")
	}
	if displays[1].coveredBy(displays[1].pixels(displays[1].work)) || displays[0].coveredBy(rect{0, 0, 1280, 719}) {
		t.Fatal("treated a maximized window or the overlay itself as full screen")
	}
	for i := range displays {
		d := &displays[i]
		d.observeWindow(rect{0, 0, 1280, 720}, true)
		d.observeWindow(rect{-200, 0, 120, 120}, false)
		d.observeWindow(video, false)
		d.observeWindow(rect{0, 0, 1280, 720}, false)
	}
	if displays[0].fullscreen || !displays[1].fullscreen {
		t.Fatal("a maximized editor should cover a background player on its own display only")
	}
}
