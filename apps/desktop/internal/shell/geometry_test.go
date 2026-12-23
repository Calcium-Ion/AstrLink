package shell

import (
	"math"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
)

func TestDisplayMatchingAndExplicitPosition(t *testing.T) {
	monitors := displays([]core.DisplayInfo{
		{Frame: core.Bounds{Origin: core.Point{X: -1200, Y: -240}, Size: core.Size{Width: 1200, Height: 800}}, Scale: 1.5},
		{Frame: core.Bounds{Size: core.Size{Width: 1600, Height: 1000}}, VisibleFrame: core.Bounds{Origin: core.Point{Y: 30}, Size: core.Size{Width: 1600, Height: 970}}, Scale: 2, Main: true},
	})
	if len(monitors) != 2 || monitors[0].WorkArea.Y != 30 {
		t.Fatal(monitors)
	}
	r := Rectangle{X: -520, Y: -200, Width: 600, Height: 650}
	if d := Matching(monitors, r); d.ScaleFactor != 1.5 || d.WorkArea != d.Bounds {
		t.Fatal(d)
	}
	if f := r.frame(true); !f.Move || f.X != -520 || f.Y != -200 || f.Height != 650 {
		t.Fatal(f)
	}
	if !((Rectangle{}).frame(true).Move) || r.frame(false).Move {
		t.Fatal("zero origin confused with no move")
	}
}

func TestDragRegionsScaleAndClipToTheMeasuredWebView(t *testing.T) {
	req := bridge.DragRegionsRequest{ViewportWidth: 400, ViewportHeight: 250, DevicePixelRatio: 3,
		Regions: []bridge.DragRegion{{X: -40, Y: 3, Width: 80, Height: 30}, {X: 300, Y: 220, Width: 300, Height: 50}, {X: 500, Width: 1, Height: 1}}}
	b := core.Bounds{Origin: core.Point{X: 8, Y: 7}, Size: core.Size{Width: 600, Height: 500}}
	got, err := dragRegions(req, b)
	if err != nil || len(got) != 2 || got[0].Origin.X != 8 || got[0].Origin.Y != 13 || got[0].Size.Width != 60 || got[0].Size.Height != 60 || got[1].Origin.X != 458 || got[1].Size.Width != 150 || got[1].Size.Height != 60 {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := dragRegions(bridge.DragRegionsRequest{}, core.Bounds{}); err != nil || len(got) != 0 {
		t.Fatal("could not clear drag regions")
	}
	for _, bad := range []float64{math.Inf(1), math.NaN(), -1} {
		req.Regions[0].Width = bad
		if _, err := dragRegions(req, b); err == nil {
			t.Fatalf("bad width %v", bad)
		}
	}
	req.Regions = make([]bridge.DragRegion, 129)
	if _, err := dragRegions(req, b); err == nil {
		t.Fatal("unbounded hit regions")
	}
}
