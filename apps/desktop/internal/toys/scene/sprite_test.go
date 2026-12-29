package scene

import (
	"crypto/sha256"
	"fmt"
	"image"
	"slices"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// SHA-256 of concatenated straight RGBA from pet-kit.ts build() with
// pet-gear.ts wornGear(). The idle samples use pace 1 at 0, .5, 1.5, 2,
// 2.5 and 3.5 seconds. Coffee at 3 seconds is the sip frame.
func TestKitsMatchPreview(t *testing.T) {
	for id, want := range map[prefs.PetCharacter]string{
		prefs.PetClaudeCode:      "7a6f8dd7a298669f1455457b728ea6de44d42533bcb4da824f4d8b28bde9e59d",
		prefs.PetCodex:           "a825d7da3875c41bf6dc6619bac72e6940a34efc5513f5a1068e1f1fa74943f1",
		prefs.PetDeepseekHarness: "f160f185b123c893c07bbecd397826182b019a9d1970c9a2390a21b6294236b8",
		prefs.PetGeminiCLI:       "de35b91d786c08f18742158bec1f422361d230893ffa784ecae54cb2ba536a95",
	} {
		t.Run(string(id), func(t *testing.T) {
			var cache SpriteCache
			h := sha256.New()
			add := func(p Pose) {
				p.KitID = id
				img := cache.Get(p)
				if img == nil || len(img.Pix) != 84*124*4 {
					t.Fatal("missing sprite")
				}
				h.Write(img.Pix)
			}
			for _, clip := range []string{"idle", "type", "read", "sketch", "lens", "think", "coffee", "greet", "glad", "stretch", "doze", "held"} {
				frame := clip
				if clip == "idle" {
					frame = ""
				}
				add(Pose{Clip: clip, Frame: frame, Face: "happy", LegLift: -1})
			}
			add(Pose{Clip: "coffee", Frame: "coffee-sip", Face: "shy", LegLift: -1})
			for _, face := range []string{"", "blink", "happy", "shy", "sparkle", "pout", "wow", "wince"} {
				for _, gear := range []int{1, 3, 5, 7} {
					for _, step := range []struct {
						time      float64
						leg, curl int
					}{{0, 0, 0}, {.5, 0, 1}, {1.5, -1, -1}, {2, 1, 0}, {2.5, 1, 1}, {3.5, -1, -1}} {
						frame := kits[id].idleFrame(step.time, face, 0)
						add(Pose{Clip: "idle", Frame: frame, Face: face, GearStage: gear, LegLift: step.leg, CurlSway: step.curl})
					}
				}
			}
			// Include every in-between pose, sampled just inside each frame.
			for _, clip := range []string{"greet", "glad", "stretch", "coffee", "type", "read", "sketch", "think", "lens", "doze"} {
				ms := 0
				for _, part := range kits[id].Clips[clip] {
					frame := kits[id].frame(clip, (float64(ms)+.5)/1000)
					add(Pose{Clip: clip, Frame: frame, LegLift: -1})
					ms += part.MS
				}
			}
			// Run the idle clock through a full cycle with the typing hands held still.
			ms := 0
			for _, part := range kits[id].Clips["idle"] {
				detail := kits[id].workDetail("type", (float64(ms)+.5)/1000)
				add(Pose{Clip: "type", Frame: "type", Detail: detail, GearStage: 1, LegLift: -1})
				ms += part.MS
			}
			if len(kits[id].Clips["hop"]) > 0 {
				for _, hop := range []float64{.95, .75, .5, .25, .05} {
					frame := kits[id].idleFrame(0, "happy", hop)
					add(Pose{Clip: "idle", Frame: frame, Face: "happy", GearStage: 1})
				}
			}
			if got := fmt.Sprintf("%x", h.Sum(nil)); got != want {
				t.Errorf("RGBA = %s, want %s", got, want)
			}
		})
	}
}

func TestGeminiWorkGaze(t *testing.T) {
	var cache SpriteCache
	eyes := func(clip, frame, face string) []byte {
		img := cache.Get(Pose{KitID: prefs.PetGeminiCLI, Clip: clip, Frame: frame, Face: face, LegLift: -1})
		// Include the bottom of the lowered irises, just above the cheeks.
		return img.Pix[55*img.Stride : 65*img.Stride]
	}
	idle, book, screen := eyes("idle", "", ""), eyes("read", "read", ""), eyes("type", "type", "")
	if slices.Equal(idle, book) || slices.Equal(idle, screen) || slices.Equal(book, screen) {
		t.Fatal("Gemini should look at the book and the screen in different directions")
	}
	closed := eyes("idle", "", "blink")
	for _, clip := range []string{"read", "type", "sketch", "think"} {
		for _, part := range kits[prefs.PetGeminiCLI].Clips[clip] {
			if !slices.Equal(eyes(clip, part.Frame, "blink"), closed) {
				t.Fatalf("Gemini's %s gaze shows through a blink", part.Frame)
			}
		}
	}
}

func TestGeminiIdleReactions(t *testing.T) {
	e := setup()
	e.client = prefs.PetGeminiCLI
	e.t = 2.18
	e.blink = .1
	if p := e.pose(); p.Face != "blink" || p.Frame != "ear-twitch" {
		t.Fatalf("blink interrupted the ear twitch: %q %q", p.Face, p.Frame)
	}
	e.whim, e.whimFace, e.hop = 1, "happy", .5
	for _, level := range []prefs.ToyLevel{prefs.ToyNormal, prefs.ToyLively} {
		e.cfg.Level = level
		if p := e.pose(); p.Frame != "hop-peak" || p.Face != "happy" {
			t.Fatalf("hop out of sync at %s: %q %q", level, p.Face, p.Frame)
		}
	}
	e.pat = 1
	if p := e.pose(); p.Face != "shy" || p.Frame != "" {
		t.Fatalf("hop covered the pat reaction: %q %q", p.Face, p.Frame)
	}
	e.pat, e.hop, e.whim, e.blink = 0, 0, 0, 0
	e.cfg.Level = prefs.ToyCalm
	if p := e.pose(); p.Frame != "" {
		t.Fatalf("unexpected idle movement in calm mode: %q", p.Frame)
	}
}

func TestWorkKeepsIdleMotionAcrossTasks(t *testing.T) {
	e := setup()
	e.client = prefs.PetGeminiCLI
	e.t, e.clipStart = 2.18, 2.18
	for _, act := range []string{"write", "read", "edit", "search", "think"} {
		e.crew.members = []*member{{step: step{act: act}}}
		p := e.pose()
		if p.Detail != "ear-twitch" || p.Frame != p.Clip || p.LegLift != -1 {
			t.Fatalf("%s reset the ears or moved the feet: %q %q %d", act, p.Detail, p.Frame, p.LegLift)
		}
	}
	e.cfg.Level = prefs.ToyCalm
	if e.pose().Detail != "" {
		t.Fatal("calm mode should skip secondary motion")
	}
}

func TestCodexHornsStayFixed(t *testing.T) {
	var cache SpriteCache
	p := Pose{KitID: prefs.PetCodex, Clip: "idle", LegLift: -1}
	still := cache.Get(p)
	for name := range kits[p.KitID].Frames {
		p.Frame = name
		img := cache.Get(p)
		for _, horn := range []image.Rectangle{image.Rect(20, 36, 30, 47), image.Rect(55, 36, 65, 47)} {
			for y := horn.Min.Y; y < horn.Max.Y; y++ {
				for x := horn.Min.X; x < horn.Max.X; x++ {
					if img.RGBAAt(x, y) != still.RGBAAt(x, y) {
						t.Fatalf("%s moved a horn at %d,%d", name, x, y)
					}
				}
			}
		}
	}
}

func TestGeminiThreeTails(t *testing.T) {
	var cache SpriteCache
	// One plume on the left, two on the right with daylight between their tips.
	probe := func(p Pose) [3]int {
		p.KitID = prefs.PetGeminiCLI
		p.LegLift = -1
		img := cache.Get(p)
		var tips [3]int
		for i, column := range [][3]int{{9, 50, 104}, {78, 50, 90}, {78, 90, 112}} {
			x, from, to := column[0], column[1], column[2]
			for y := from; y < to; y++ {
				if img.RGBAAt(x, y).A != 0 {
					tips[i] = y
					break
				}
			}
			if tips[i] == 0 || img.RGBAAt(x, from).A != 0 {
				t.Fatalf("tail %d missing or merged in %q", i, p.Frame)
			}
		}
		return tips
	}
	rest := probe(Pose{Clip: "idle"})
	var moved [3]bool
	var total, active int
	for _, part := range kits[prefs.PetGeminiCLI].Clips["idle"] {
		tips := probe(Pose{Clip: "idle", Frame: part.Frame})
		total += part.MS
		moving := 0
		for i, y := range tips {
			if y == rest[i] {
				continue
			}
			moving++
			if moving > 1 || y < rest[i]-1 || y > rest[i]+1 {
				t.Fatalf("%q should move only one tip by one pixel: %v -> %v", part.Frame, rest, tips)
			}
			moved[i] = true
			active += part.MS
		}
		for _, clip := range []string{"read", "type", "sketch", "coffee"} {
			if got := probe(Pose{Clip: clip, Frame: clip, Detail: part.Frame}); got != tips {
				t.Fatal(clip, part.Frame, got, tips)
			}
		}
	}
	if moved != [3]bool{true, true, true} || active*4 > total {
		t.Fatalf("expected occasional independent tail flicks: %v, %d/%d ms", moved, active, total)
	}
	for _, clip := range []string{"hop", "held", "doze"} {
		for _, part := range kits[prefs.PetGeminiCLI].Clips[clip] {
			probe(Pose{Clip: clip, Frame: part.Frame})
		}
	}
}

func TestGeminiTailStaysClearOfFeet(t *testing.T) {
	var cache SpriteCache
	p := Pose{KitID: prefs.PetGeminiCLI, Clip: "idle"}
	for _, clip := range []string{"idle", "hop"} {
		for _, part := range kits[p.KitID].Clips[clip] {
			p.Frame, p.LegLift = part.Frame, -1
			still := cache.Get(p)
			for _, leg := range []int{0, 1} {
				p.LegLift = leg
				img := cache.Get(p)
				// Below the hem, column 54 separates the raised shoe from the tail.
				for y := 98; y < img.Rect.Max.Y; y++ {
					if img.RGBAAt(54, y).A != 0 {
						t.Fatalf("%q shoe touches tail at row %d", p.Frame, y)
					}
					for x := 55; x < img.Rect.Max.X; x++ {
						if img.RGBAAt(x, y) != still.RGBAAt(x, y) {
							t.Fatalf("%q lifting leg %d moved the tail at %d,%d", p.Frame, leg, x, y)
						}
					}
				}
			}
		}
	}
}

func TestHeadpiecesFitTheHair(t *testing.T) {
	for id, k := range kits {
		var cache SpriteCache
		p := Pose{KitID: id, Clip: "idle", LegLift: -1}
		base := cache.Get(p)
		for _, item := range Headpieces() {
			name := string(item.ID)
			p.GearStage = item.Stage
			p.CurlSway = 0
			worn := cache.Get(p)
			piece := k.Gear[name]
			if len(piece.Rows) == 0 || piece.Y < 0 || piece.Y+len(piece.Rows) > k.Faces["blink"].Y && name != "osmanthus" && name != "bearphones" {
				t.Fatalf("%s %s must fit between the top and the eyes", id, name)
			}
			attached := false
			for y := range k.H {
				for x := range k.W {
					before, after := base.RGBAAt(x, y), worn.RGBAAt(x, y)
					if before == after {
						continue
					}
					if coversCurl(name) && x >= 38 && x < 52 && y >= 25 && y < k.Curl.Y+k.Curl.H && after.A == 0 {
						continue
					}
					// Earlier unlocks must not remain elsewhere in the hair.
					row, col := y-piece.Y, x-piece.X
					if row < 0 || row >= len(piece.Rows) || col < 0 || col >= len(piece.Rows[row]) || piece.Rows[row][col] == ' ' {
						t.Fatalf("%s %s changed a cell outside the piece at %d,%d", id, name, x, y)
					}
					attached = attached || before.A != 0 && after.A != 0
				}
			}
			if !attached {
				t.Fatalf("%s %s does not touch the hair", id, name)
			}
			for _, dx := range []int{-1, 1} {
				p.CurlSway = dx
				if slices.Equal(cache.Get(p).Pix, worn.Pix) != coversCurl(name) {
					t.Fatalf("%s %s unexpected curl at %d", id, name, dx)
				}
			}
		}
	}
}

func TestTypingKeysFollowTheHands(t *testing.T) {
	for id, k := range kits {
		var cache SpriteCache
		p := Pose{KitID: id, Clip: "type", Frame: "type", LegLift: -1}
		rest := cache.Get(p)
		keys := [2]int{35, 41}
		if id == prefs.PetCodex {
			keys = [2]int{42, 48} // Her screen is on the left.
		}
		var tapped [2]bool
		for _, step := range k.Clips[p.Clip] {
			p.Frame = step.Frame
			img := cache.Get(p)
			for i, x := range keys {
				// The hand travels two rows and pushes its key down one.
				keytop := rest.RGBAAt(x, 81)
				down := img.RGBAAt(x, 82) == keytop
				contact := img.RGBAAt(x, 79) == rest.RGBAAt(x, 77) &&
					img.RGBAAt(x, 81) == rest.RGBAAt(x, 79)
				if down != contact || (!down && img.RGBAAt(x, 81) != keytop) {
					t.Fatalf("%s %s lost contact with key at x=%d", id, p.Frame, x)
				}
				if down && img.RGBAAt(keys[1-i], 81) != keytop {
					t.Fatalf("%s %s moved both keys at once", id, p.Frame)
				}
				tapped[i] = tapped[i] || down
			}
		}
		if !tapped[0] || !tapped[1] || cache.Get(p) != rest {
			t.Fatalf("%s should tap with both hands and return to rest", id)
		}
	}
}

func TestSketchInkFollowsThePencil(t *testing.T) {
	// The character faces us, so the two strokes run right to left on screen.
	strokes := []image.Point{{46, 79}, {45, 79}, {44, 79}, {42, 78}, {41, 78}, {40, 78}}
	for id, k := range kits {
		var cache SpriteCache
		p := Pose{KitID: id, Clip: "sketch", Frame: "sketch", LegLift: -1}
		prev := cache.Get(p)
		tip := prev.RGBAAt(46, 79)
		p.Frame = "sketch-pause"
		ink := cache.Get(p).RGBAAt(46, 79)
		written := 0
		for _, step := range k.Clips[p.Clip] {
			p.Frame = step.Frame
			cur := cache.Get(p)
			for i, cell := range strokes {
				before := prev.RGBAAt(cell.X, cell.Y)
				if before == ink || cur.RGBAAt(cell.X, cell.Y) != ink {
					continue
				}
				if i != written || before != tip {
					t.Fatalf("%s %s ink appeared ahead of the pencil at %v", id, p.Frame, cell)
				}
				written++
			}
			prev = cur
		}
		if written != len(strokes) {
			t.Fatalf("%s wrote %d of %d cells", id, written, len(strokes))
		}
	}
}

func TestPageTurnStaysBehindTheCover(t *testing.T) {
	// In the front view only the paper above the binding can move. The
	// exposed strip dips by one row at the center of the open book.
	edge := image.Rect(33, 72, 52, 76)
	fold := image.Rect(40, 76, 45, 77)
	for id, k := range kits {
		var cache SpriteCache
		p := Pose{KitID: id, Clip: "read", Frame: "read", LegLift: -1}
		still := cache.Get(p)
		left, right := false, false
		for _, step := range k.Clips["read"] {
			p.Frame = step.Frame
			img := cache.Get(p)
			for y := range k.H {
				for x := range k.W {
					if img.RGBAAt(x, y) == still.RGBAAt(x, y) {
						continue
					}
					cell := image.Pt(x, y)
					if !cell.In(edge) && !cell.In(fold) {
						t.Fatalf("%s %s moved outside the page edge at %v", id, p.Frame, cell)
					}
					left = left || x < fold.Min.X
					right = right || x >= fold.Max.X
				}
			}
		}
		if !left || !right || cache.Get(p) != still {
			t.Fatalf("%s page did not cross the spine and settle", id)
		}
	}
}

func TestSpriteFIFO(t *testing.T) {
	var cache SpriteCache
	p := Pose{KitID: prefs.PetGeminiCLI, GearStage: 3}
	first := cache.Get(p)
	p.GearStage = 4
	if cache.Get(p) != first {
		t.Fatal("unchanged badges missed cache")
	}
	if n := testing.AllocsPerRun(100, func() { cache.Get(p) }); n != 0 {
		t.Errorf("cache hit allocated %v", n)
	}
	for i := range maxSprites {
		q := p
		q.Clip = fmt.Sprint(i)
		cache.Get(q)
	}
	if len(cache.frames) != maxSprites || cache.Get(p) == first || !slices.Equal(first.Pix, cache.Get(p).Pix) {
		t.Fatal("eviction or immutable sprite mismatch")
	}
}
