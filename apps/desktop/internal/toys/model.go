// Package toys hosts the native desktop pet on macOS, Windows and X11.
package toys

import (
	"encoding/json"
	"math"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

const PetLabel = "toy-pet"

const (
	feedInterval   = time.Second
	tokensInterval = 20 * time.Second
	// feedWindowMinutes is the activity board's window plus its grace,
	// with a minute to spare.
	feedWindowMinutes = 7
	tick              = 33 * time.Millisecond
	// activityStale is how old an activity reading may be and still say
	// something about the AI now.
	activityStale = 60 * time.Second
	// awaySeconds without input, once the AI is quiet, make you away.
	awaySeconds = 600.0
	// awayBusyFactor: while the AI still works you may be watching it, and
	// count as away only after this many times as long.
	awayBusyFactor = 3.0
	// homesFile keeps, as a point on it, the screen the pet's window lives
	// on across runs.
	homesFile = "toy-screens.json"
)

// rect is x, y, width and height in global top-left units: points on
// macOS, pixels on Windows and Linux.
type rect struct{ x, y, w, h float64 }

type point struct{ x, y float64 }

func (r rect) holds(p point) bool { return p.x >= r.x && p.x < r.x+r.w && p.y >= r.y && p.y < r.y+r.h }

func (r rect) middle() point { return point{r.x + r.w/2, r.y + r.h/2} }

// screen is the frame a pet window covers on a screen, the part of it the
// menu bar and the Dock leave, and how many global units make one of the
// window's points.
type screen struct {
	frame, visible rect
	scale          float64
}

// geometry is the screens in global units.
type geometry struct {
	// screens are every screen, the main one first.
	screens []screen
	// dock is the Dock's own frame, as the Dock reports it; macOS only.
	dock *rect
}

// homeScreen is the screen a pet window lives on: the one under its home
// point, or the main one, first in the list, once that screen is gone.
func homeScreen(screens []screen, home *point) (screen, bool) {
	if home != nil {
		for _, s := range screens {
			if s.frame.holds(*home) {
				return s, true
			}
		}
	}
	if len(screens) == 0 {
		return screen{}, false
	}
	return screens[0], true
}

// carriedTo is the screen the mouse has carried a held pet onto, if her
// window is not on it yet; none over a gap between screens.
func carriedTo(screens []screen, on rect, cursor point) (screen, bool) {
	for _, s := range screens {
		if s.frame.holds(cursor) {
			return s, s.frame != on
		}
	}
	return screen{}, false
}

// carriedShift is how far a point under the cursor moves in a pet
// window's own points when the window goes from one screen to another:
// the spot in your hand stays under the mouse whatever either screen's
// scale.
func carriedShift(cursor point, from rect, fromScale float64, to rect, toScale float64) point {
	return point{
		(cursor.x-to.x)/toScale - (cursor.x-from.x)/fromScale,
		(cursor.y-to.y)/toScale - (cursor.y-from.y)/fromScale,
	}
}

// sceneGeometry converts the work area and bottom Dock to panel points.
func sceneGeometry(s screen, dock *rect, minTop, dpr float64) scene.Geometry {
	m, scale := s.frame, s.scale
	out := scene.Geometry{Bounds: scene.Rect{X: m.x, Y: m.y, W: m.w, H: m.h}, Scale: scale, DPR: dpr}
	// A Dock kept at the bottom of this screen leaves a strip under the
	// visible frame; hidden, at a side or on another screen, there is none
	// to stand on.
	v := s.visible
	dockHeight := (m.y + m.h) - (v.y + v.h)
	if dock != nil && dockHeight > 8 && math.Abs(dock.y+dock.h-(m.y+m.h)) < 2 {
		x0, x1 := math.Max(dock.x-m.x, 0)/scale, math.Min(dock.x+dock.w-m.x, m.w)/scale
		if x1-x0 >= 60 {
			out.Dock = &scene.Dock{X0: x0, X1: x1, Y: (v.y + v.h - m.y) / scale}
		}
	}
	out.Floor = math.Floor(m.h/scale) - 2
	out.Top = math.Max((v.y-m.y)/scale, minTop)
	out.W, out.H = math.Round(m.w/scale), math.Floor(m.h/scale)
	return out
}

// petArea is the work area a pet window covers on Windows and Linux: what
// the taskbar and panels leave, a pixel short when nothing is left out, so
// neither system takes her window for a full-screen app (Windows hides the
// taskbar for one, and Mutter stops compositing it, which turns her black).
func petArea(monitor, work rect) rect {
	if work == monitor {
		work.h--
	}
	return work
}

// aiQuietSeconds is how long the AI has done nothing in an activity
// reading: zero while a call runs, infinite when nothing ran in its window
// or the reading is stale.
func aiQuietSeconds(activity json.RawMessage, now time.Time) float64 {
	if len(activity) == 0 {
		return math.Inf(1)
	}
	var reading struct {
		Now   string `json:"now"`
		Calls []struct {
			CompletedAt *string `json:"completed_at"`
		} `json:"calls"`
	}
	if json.Unmarshal(activity, &reading) != nil {
		return math.Inf(1)
	}
	read, err := time.Parse(time.RFC3339Nano, reading.Now)
	if err != nil || now.Sub(read) > activityStale+999*time.Millisecond {
		return math.Inf(1)
	}
	var last time.Time
	for _, call := range reading.Calls {
		if call.CompletedAt == nil {
			return 0
		}
		ended, err := time.Parse(time.RFC3339Nano, *call.CompletedAt)
		if err != nil {
			return 0
		}
		if ended.After(last) {
			last = ended
		}
	}
	if last.IsZero() {
		return math.Inf(1)
	}
	return math.Max(float64(now.Sub(last).Milliseconds()), 0) / 1000
}

// awayWaits are the two waits before you count as away, in seconds: once
// the AI is quiet, and while it works. A debug override sets both.
func awayWaits(debug *float64) (idle, busy float64) {
	if debug != nil {
		seconds := math.Max(*debug, 5)
		return seconds, seconds
	}
	return awaySeconds, awaySeconds * awayBusyFactor
}

// awayAfter is how many seconds without input make you away: the idle
// wait once the AI has been quiet that long, the longer busy wait while
// it works.
func awayAfter(idleWait, busyWait, aiQuiet float64) float64 {
	if aiQuiet >= idleWait {
		return idleWait
	}
	return math.Max(busyWait, idleWait)
}
