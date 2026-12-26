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
		prefs.PetClaudeCode:      "015d6b0ce8e5795079dca70121bab132c11faf9b5d6f8914fd1bbcc7c2c4b0fb",
		prefs.PetCodex:           "c1cf25b04ed4c5b1d7a2e6faee7c658e94108ac7a16267a9313f91151461cfa5",
		prefs.PetDeepseekHarness: "e22963d5f57b4bfa0867506a5b7147e634952e058b22b2dee95a44721e2e143b",
		prefs.PetGeminiCLI:       "29a64f2a88626bf9362a1266675b12a370466f455b15e37ba56abc62472e750a",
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

func TestHeadpiecesFitTheHair(t *testing.T) {
	for id, k := range kits {
		var cache SpriteCache
		p := Pose{KitID: id, Clip: "idle", LegLift: -1}
		base := cache.Get(p)
		for stage, name := range gear {
			if name == "" {
				continue
			}
			p.GearStage = stage
			p.CurlSway = 0
			worn := cache.Get(p)
			piece := k.Gear[name]
			if len(piece.Rows) == 0 || piece.Y < int(k.Crown) || piece.Y+len(piece.Rows) > k.Faces["blink"].Y {
				t.Fatalf("%s %s must fit between the top and the eyes", id, name)
			}
			attached := false
			for y := range k.H {
				for x := range k.W {
					before, after := base.RGBAAt(x, y), worn.RGBAAt(x, y)
					if before == after {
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
				if slices.Equal(cache.Get(p).Pix, worn.Pix) != (name == "bow" || name == "crown") {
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
