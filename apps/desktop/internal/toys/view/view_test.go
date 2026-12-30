package view

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

func TestVendorMarks(t *testing.T) {
	for model, want := range map[string]string{
		"anthropic/claude-4": "claude", "openai/claude": "openai", "codex": "openai", "O3": "openai",
		"z/glm4": "zhipu", "foo/wan2.2-test": "qwen", "abc/MiMo-X": "xiaomi", "other": "brain",
	} {
		if got := vendorOf("", model); got != want {
			t.Errorf("%q = %q want %q", model, got, want)
		}
	}
	for _, name := range []string{
		"anthropic", "antigravity", "bytedance", "claude", "codex", "copilot", "deepseek", "doubao",
		"gemini", "gemma", "grok", "hunyuan", "kimi", "meta", "minimax", "mistral",
		"openai", "opencode", "qwen", "stepfun", "vertex", "wenxin", "xiaomi", "zhipu", "brain",
	} {
		t.Run(name, func(t *testing.T) {
			svg := icons()[name]
			if svg == nil || vendorOf(name, "gpt-5") != name {
				t.Fatal("missing vendor")
			}
			d := new(core.Drawing)
			d.SetFillColor(light.Foreground).DrawSVGIn(svg, 0, 0, 18, 18)
			img, err := nsgotest.Render(d, core.Size{Width: 18, Height: 18}, 2)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for i := 3; i < len(img.Pix); i += 4 {
				if img.Pix[i] > 0 {
					count++
				}
			}
			if count < 30 || count >= 36*36 {
				t.Fatalf("unexpected painted area %d", count)
			}
		})
	}
}

type fixture struct {
	*nsgotest.App
	publish  func(scene.Frame)
	gestures []scene.Gesture
	layouts  []scene.Layout
}

func example() scene.Frame {
	f := scene.Frame{RenderKey: 1, Locale: prefs.LocaleEn, Geometry: scene.Geometry{W: 960, H: 720, DPR: 1},
		Pose:     scene.Pose{KitID: prefs.PetClaudeCode, Anchor: scene.Point{X: 480, Y: 520}, CellSize: 1.5, LegLift: -1, Facing: 1, GrabEnabled: true},
		HitRects: scene.HitRects{Body: scene.Rect{X: 430, Y: 360, W: 100, H: 164}}}
	f.Pose.Pixels = new(scene.SpriteCache).Get(f.Pose)
	return f
}

func start(t *testing.T, f scene.Frame) *fixture {
	m := &fixture{}
	m.App = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		state := core.NewSignalFunc(cx, f, nil)
		m.publish = func(next scene.Frame) { cx.Post(func() { state.Set(next) }); m.Settle() }
		return Mount(cx, state.Get, func(in scene.Input) {
			if in.Gesture != nil {
				m.gestures = append(m.gestures, *in.Gesture)
			}
			if in.Layout != nil {
				m.layouts = append(m.layouts, *in.Layout)
			}
		})
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, PixelRatio: float32(f.Geometry.DPR), Dark: true, FontScale: 1}), nsgotest.Size(core.Points(f.Geometry.W), core.Points(f.Geometry.H)), nsgotest.Clock(core.NewManualClock(time.Unix(0, 0))))
	return m
}

func (m *fixture) checkHit(t *testing.T, id string, r scene.Rect) {
	t.Helper()
	v := m.Find("id:toy-hit-" + id)
	b := v.Bounds()
	got := scene.Rect{X: float64(b.Origin.X), Y: float64(b.Origin.Y), W: float64(b.Size.Width), H: float64(b.Size.Height)}
	interactive := v.Events.Has(nsgotest.EventMouseMove) || v.Events.Has(nsgotest.EventPress)
	if id == "body" {
		interactive = v.Props.PointerEvents == core.PointerEventsBoxNone && len(m.Query("id:toy-ink")) > 0
	}
	if got != r || !interactive {
		t.Fatalf("%s bounds %+v want %+v, events %v", id, got, r, v.Events)
	}
}

func TestBody(t *testing.T) {
	f := example()
	m := start(t, f)
	if m.Find("id:toy-root").Props.PointerEvents != core.PointerEventsBoxNone || m.Find("id:toy-art").Props.PointerEvents != core.PointerEventsNone {
		t.Fatal("decorative layer takes input")
	}
	m.checkHit(t, "body", f.HitRects.Body)
	const body = "id:toy-hit-body"
	id := m.Find(body).ID
	if m.Find(body).Style.Cursor != core.CursorGrab {
		t.Fatal("grab cursor missing")
	}
	// Empty hair margins must not activate a hold or consume clicks.
	empty := core.Point{X: 12, Y: 20}
	m.MouseDownAt(body, empty, core.MouseButtonLeft)
	m.MouseUpAt(body, empty, core.MouseButtonLeft)
	if len(m.gestures) != 0 {
		t.Fatal("transparent margin handled input", m.gestures)
	}
	at := core.Point{X: 50, Y: 65}
	p := scene.Point{X: 480, Y: 425}
	m.HoverAt(body, at)
	m.MouseDownAt(body, at, core.MouseButtonLeft)
	f.Pose.Held = true
	f.RenderKey++
	m.publish(f)
	if m.Find(body).ID != id || m.Find(body).Style.Cursor != core.CursorGrabbing {
		t.Fatal("body replaced during drag or wrong cursor")
	}
	m.MouseUpAt(body, at, core.MouseButtonLeft)
	m.MouseDownAt(body, at, core.MouseButtonLeft)
	m.MouseUpAt(body, at, core.MouseButtonLeft)
	m.RightClick(body)
	want := []scene.Gesture{
		{Kind: scene.GestureMove, Position: p},
		{Kind: scene.GestureDown, Position: p},
		{Kind: scene.GestureUp, Position: p},
		{Kind: scene.GestureDoubleClick, Position: p},
		{Kind: scene.GestureUp, Position: p},
		{Kind: scene.GestureContextMenu, Position: scene.Point{X: 480, Y: 442}},
	}
	if !slices.Equal(m.gestures, want) {
		t.Errorf("gestures %+v want %+v", m.gestures, want)
	}
	m.MouseDownAt(body, at, core.MouseButtonLeft)
	m.BlurWindow()
	if g := m.gestures[len(m.gestures)-1]; g.Kind != scene.GestureCancel {
		t.Fatalf("blur = %+v", g)
	}
}

func TestHoldCapturesWholeOverlay(t *testing.T) {
	f := example()
	f.Geometry.W = 1600
	f.HitRects.Body.X = 1030
	f.Pose.Anchor.X = 1080
	m := start(t, f)
	const capture = "id:toy-capture"
	if m.Exists(capture) {
		t.Fatal("passive overlay intercepted mouse events")
	}
	m.MouseDown("id:toy-hit-body", core.MouseButtonLeft)
	f.HoldActive = true
	f.RenderKey++
	m.publish(f)
	v := m.Find(capture)
	if v.Bounds() != m.Find("id:toy-root").Bounds() || v.Style.Cursor != core.CursorGrabbing {
		t.Fatalf("capture bounds %+v, cursor %v", v.Bounds(), v.Style.Cursor)
	}
	for _, x := range []core.Points{800, 700, 1450} {
		m.HoverAt(capture, core.Point{X: x, Y: 442})
	}
	m.MouseUpAt(capture, core.Point{X: 1450, Y: 442}, core.MouseButtonLeft)
	want := []scene.Gesture{
		{Kind: scene.GestureDown, Position: scene.Point{X: 1080, Y: 442}},
		{Kind: scene.GestureMove, Position: scene.Point{X: 800, Y: 442}},
		{Kind: scene.GestureMove, Position: scene.Point{X: 700, Y: 442}},
		{Kind: scene.GestureMove, Position: scene.Point{X: 1450, Y: 442}},
		{Kind: scene.GestureUp, Position: scene.Point{X: 1450, Y: 442}},
	}
	if !slices.Equal(m.gestures, want) {
		t.Fatalf("gestures %+v want %+v", m.gestures, want)
	}
	f.HoldActive = false
	f.RenderKey++
	m.publish(f)
	if m.Exists(capture) {
		t.Fatal("capture survived release")
	}
}

func TestSpeechAndMenu(t *testing.T) {
	f := example()
	f.Speech = scene.Speech{Visible: true, Kind: scene.SpeechReply, Anchor: scene.Point{X: 480, Y: 320}, Title: "Codex replied", Text: "Waiting", Action: "Open records", Clickable: true}
	m := start(t, f)
	if len(m.layouts) == 0 {
		t.Fatal("missing speech measurement")
	}
	l := m.layouts[len(m.layouts)-1]
	if !present(l.Bubble) || l.Bubble.W > 290 || l.RenderKey != 1 || l.Bubble.Y+l.Bubble.H != 320 {
		t.Fatalf("layout = %+v", l)
	}
	f.Speech.Bounds = l.Bubble
	f.HitRects.Bubble = l.Bubble
	f.RenderKey++
	m.publish(f)
	m.checkHit(t, "bubble", l.Bubble)
	if got := m.Find("id:toy-bubble").Bounds(); got != m.Find("id:toy-hit-bubble").Bounds() {
		t.Fatalf("bubble %v hit %v", got, l.Bubble)
	}
	m.Hover("id:toy-hit-bubble")
	m.Press("id:toy-hit-bubble")
	m.HoverOut()
	if g := m.gestures; len(g) != 3 || g[0].Kind != scene.GestureHover || !g[0].Hovered || g[1].Kind != scene.GestureBubbleClick || g[2].Kind != scene.GestureHover || g[2].Hovered {
		t.Fatalf("bubble gestures %+v", g)
	}
	f.Menu = scene.Menu{Open: true, Anchor: scene.Point{X: 600, Y: 220},
		Items: []scene.MenuItem{
			{ID: scene.MenuPat, Label: "Pat"},
			{ID: scene.MenuGreet, Label: "Greet"},
			{ID: scene.MenuQuiet, Checked: true, Label: "Quiet", SeparatorBefore: true},
			{ID: scene.MenuOpen, Label: "Open", SeparatorBefore: true},
			{ID: scene.MenuSettings, Label: "Settings"},
		}}
	f.RenderKey++
	m.publish(f)
	l = m.layouts[len(m.layouts)-1]
	if l.Menu.W < 208 || l.Menu.H < 150 || l.Bubble != f.Speech.Bounds || l.RenderKey != f.RenderKey {
		t.Fatalf("menu layout %+v", l)
	}
	f.HitRects.Menu = l.Menu
	f.RenderKey++
	m.publish(f)
	m.checkHit(t, "menu", l.Menu)
	if !m.Find("id:toy-menu-quiet").Props.Checked {
		t.Fatal("quiet checkmark missing")
	}
	if got := m.Find("id:toy-menu").Bounds(); got != m.Find("id:toy-hit-menu").Bounds() {
		t.Fatalf("menu %v hit %v", got, l.Menu)
	}
	for _, item := range f.Menu.Items {
		m.gestures = nil
		m.Press("id:toy-menu-" + string(item.ID))
		if len(m.gestures) != 1 || m.gestures[0].Kind != scene.GestureMenuSelect || m.gestures[0].Item != item.ID {
			t.Fatalf("item %s: %+v", item.ID, m.gestures)
		}
	}
	m.gestures = nil
	m.MouseDown("id:toy-hit-body", core.MouseButtonLeft)
	m.MouseUp("id:toy-hit-body", core.MouseButtonLeft)
	if len(m.gestures) != 3 || m.gestures[0].Kind != scene.GestureMenuDismiss || m.gestures[1].Kind != scene.GestureDown {
		t.Fatalf("outside dismissal swallowed down: %+v", m.gestures)
	}
}

func TestTeaTokenBalanceNeverRoundsUpToPrice(t *testing.T) {
	for _, tc := range []struct {
		locale prefs.Locale
		value  int64
		want   string
	}{
		{prefs.LocaleZhCN, 1, "1 Token"},
		{prefs.LocaleZhCN, 39_999_999, "3999.99 万 Token"},
		{prefs.LocaleZhCN, 40_000_000, "4000 万 Token"},
		{prefs.LocaleEn, 1, "1 token"},
		{prefs.LocaleEn, 59_999_999, "59.999M tokens"},
		{prefs.LocaleEn, 60_000_000, "60M tokens"},
		{prefs.LocaleJa, 59_999_999, "5999.99 万トークン"},
	} {
		u := companionPanel{locale: tc.locale}
		if got := u.teaTokens(tc.value); got != tc.want {
			t.Errorf("%s %d: got %q want %q", tc.locale, tc.value, got, tc.want)
		}
	}
}

func TestCompanionMenuFits(t *testing.T) {
	for _, size := range []scene.Geometry{{W: 1280, H: 720, DPR: 2}, {W: 1024, H: 600, DPR: 1}, {W: 320, H: 600, DPR: 2}} {
		for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
			t.Run(fmt.Sprintf("%gx%g/%s", size.W, size.H, locale), func(t *testing.T) {
				f := example()
				f.Geometry, f.Locale = size, locale
				f.Menu = scene.Menu{Open: true, Anchor: scene.Point{X: 6, Y: 36}, Companion: scene.CompanionMenu{
					Page: scene.MenuTea, Character: prefs.PetGeminiCLI, Days: 7, Level: 4, Affinity: 19, Favorite: scene.Soda, LastDrink: scene.SeaSalt, Wearing: "bow",
					Tea: scene.TeaMenu{TeaOffer: scene.TeaOffer{Character: prefs.PetGeminiCLI, Group: scene.MenuClassic, Cups: &scene.TeaStock{1, 12, 0, 2}, FedToday: 2}, Selected: scene.Nebula, Wish: scene.Strawberry, Balance: scene.TeaBalance{Turns: 234, Tokens: 124_999_999},
						Stamps: 2, ServedToday: true, Gain: scene.TeaGain{Affinity: 1}},
				}}
				m := start(t, f)
				for _, page := range []scene.MenuID{scene.MenuTea, scene.MenuBook, scene.MenuWardrobe} {
					if f.Menu.Companion.Page != page {
						f.Menu.Companion.Page = page
						f.RenderKey++
						m.publish(f)
					}
					r := m.layouts[len(m.layouts)-1].Menu
					if r.X+r.W > size.W || r.Y+r.H > size.H || !present(r) {
						t.Fatal("clipped", page, r)
					}
					f.HitRects.Menu = r
					f.RenderKey++
					m.publish(f)
					m.checkHit(t, "menu", r)
					ids := []string{"play", "tea", "book", "wardrobe", "close"}
					if page == scene.MenuTea {
						feedback := m.Find("id:toy-tea-feedback").Bounds()
						if float64(feedback.Origin.Y+feedback.Size.Height) > r.Y+r.H {
							t.Fatal("last drink outside the panel", r, feedback)
						}
						for _, id := range scene.TeaChoices(scene.MenuClassic) {
							ids = append(ids, string(id), "buy-"+string(id), "feed-"+string(id))
						}
						for _, group := range scene.TeaGroups() {
							ids = append(ids, string(group))
						}
					} else if page == scene.MenuBook {
						for _, recipe := range scene.TeaRecipes() {
							ids = append(ids, string(recipe.Drink))
						}
						ids = append(ids, "locate")
					} else {
						for _, piece := range scene.Headpieces() {
							ids = append(ids, string(piece.ID))
						}
						ids = append(ids, "plain", "auto")
					}
					body := map[scene.MenuID]string{scene.MenuTea: "toy-tea-body", scene.MenuBook: "toy-tea-book", scene.MenuWardrobe: "toy-tea-wardrobe"}[page]
					region := m.Find("id:" + body).Bounds()
					t.Logf("%s area %.0f of %.0f pt", page, region.Size.Height, r.H)
					if float64(region.Size.Height) < 0.60*r.H || float64(region.Origin.Y+region.Size.Height) > r.Y+r.H {
						t.Fatal("unusable panel height", region, r)
					}
					if strings.Contains(strings.Join(m.Texts(), " "), "desktopToys.") {
						t.Fatal("missing locale", m.Texts())
					}
					for _, id := range ids {
						btn := m.Find("id:toy-menu-" + id).Bounds()
						if float64(btn.Origin.X) < r.X || float64(btn.Origin.Y) < r.Y || float64(btn.Origin.X+btn.Size.Width) > r.X+r.W || float64(btn.Origin.Y+btn.Size.Height) > r.Y+r.H {
							t.Fatalf("%s outside %v: %v", id, r, btn)
						}
					}
					t.Log(page, r)
				}
			})
		}
	}
}

func TestTeaBalanceUpdatesWithoutRemountingUnchangedButtons(t *testing.T) {
	f := example()
	f.Locale = prefs.LocaleZhCN
	f.Menu = scene.Menu{Open: true, Companion: scene.CompanionMenu{
		Page: scene.MenuTea, Character: prefs.PetGeminiCLI, Level: 2,
		Tea: scene.TeaMenu{TeaOffer: scene.TeaOffer{Group: scene.MenuFruit}, Wish: scene.Blueberry, Balance: scene.TeaBalance{Turns: 58}},
	}}
	m := start(t, f)
	f.HitRects.Menu = m.layouts[len(m.layouts)-1].Menu
	update := func(turns, tokens int64) {
		f.Menu.Companion.Tea.Balance = scene.TeaBalance{Turns: turns, Tokens: tokens}
		f.RenderKey++
		m.publish(f)
	}
	const peach, berry = "id:toy-menu-buy-whitePeach", "id:toy-menu-buy-blueberry"
	update(58, 0)
	before := m.Find(peach).ID
	update(59, 0)
	if m.Find(peach).ID != before || !m.Find(peach).Props.Disabled || !slices.Contains(m.Texts(), "59 轮 · 0 Token") {
		t.Fatal("balance should refresh without replacing the button", m.Texts())
	}
	update(60, 0)
	if m.Find(peach).Props.Disabled || !m.Find(berry).Props.Disabled {
		t.Fatal("turn threshold did not update the available drinks")
	}
	update(0, 30_000_000)
	if !m.Find(peach).Props.Disabled || m.Find(berry).Props.Disabled {
		t.Fatal("purchase buttons did not follow both balances")
	}
}

func TestTeaFeedbackAtDailyLimit(t *testing.T) {
	f := example()
	f.Locale = prefs.LocaleZhCN
	f.Menu = scene.Menu{Open: true, Companion: scene.CompanionMenu{
		Page: scene.MenuTea, Character: prefs.PetGeminiCLI, Level: 2, LastDrink: scene.SeaSalt,
		Tea: scene.TeaMenu{TeaOffer: scene.TeaOffer{FedToday: scene.DailyFeedingLimit, Group: scene.MenuClassic}, Wish: scene.Soda, Book: scene.TeaBook{Counts: [16]int{6: 1}}, ServedToday: true},
	}}
	m := start(t, f)
	f.HitRects.Menu = m.layouts[len(m.layouts)-1].Menu
	f.RenderKey++
	m.publish(f)
	for _, want := range []string{"已喂 2 / 2 杯", "可用", "投喂", "海盐奶盖 · 喜欢", "今日心愿", "柠檬苏打"} {
		if !slices.Contains(m.Texts(), want) {
			t.Fatalf("missing %q with no cups or hearts: %v", want, m.Texts())
		}
	}
	if strings.Contains(strings.Join(m.Texts(), " "), "亲密度 +") {
		t.Fatal("showed an unearned reward", m.Texts())
	}
}

func TestMenuRemeasuresSameSize(t *testing.T) {
	f := example()
	f.Menu = scene.Menu{Open: true, Items: []scene.MenuItem{{ID: scene.MenuPat, Label: "Pat"}}}
	m := start(t, f)
	size := m.Find("id:toy-menu").Bounds().Size
	for _, closeFirst := range []bool{false, true} {
		f.HitRects.Menu = m.layouts[len(m.layouts)-1].Menu
		f.RenderKey++
		m.publish(f)
		if closeFirst {
			f.Menu.Open = false
			f.RenderKey++
			m.publish(f)
		}
		f.Menu.Open = true
		f.Menu.Anchor.X += 20
		f.HitRects.Menu = scene.Rect{}
		f.RenderKey++
		m.publish(f)
		got := m.layouts[len(m.layouts)-1]
		if got.RenderKey != f.RenderKey || got.Menu != menuRect(f, size) || !present(got.Menu) {
			t.Fatalf("close first %v: stale menu measurement %+v", closeFirst, got)
		}
	}
}

func TestPassiveGreeting(t *testing.T) {
	f := example()
	hours := make([]int64, 24)
	hours[3], hours[12] = 90, 31
	f.Speech = scene.Speech{Visible: true, Kind: scene.SpeechGreet, Anchor: scene.Point{X: 80, Y: 200}, FlipBelow: true, Title: "3 replies", Text: "121 tokens · 5 pats", Greeting: &scene.Greeting{
		Today: &scene.Today{Hours: hours}, Hour: 12, PeakHour: 3, Lines: []string{"Peak at 3", "Busiest model: gpt-5 · Codex, with a long model description that must wrap at the card edge."}}}
	f.Orbs = []scene.Orb{{Position: scene.Point{X: 360, Y: 450}, Scale: 1.5, Alpha: .55, Card: &scene.HoverCard{Name: "Claude", Action: "Reading", Model: "Claude 4", Anchor: scene.Point{X: 360, Y: 424}}}}
	m := start(t, f)
	if m.Exists("id:toy-hit-bubble") || m.Exists("id:toy-hit-menu") {
		t.Fatal("unexpected hit")
	}
	for _, id := range []string{"toy-hover", "toy-bubble", "toy-art"} {
		if m.Find("id:"+id).Props.PointerEvents != core.PointerEventsNone {
			t.Fatal(id + " intercepted pointer")
		}
	}
	if b := m.Find("id:toy-bubble").Bounds(); b.Size.Width > 320 || b.Origin.X != 8 || b.Origin.Y != 200 {
		t.Fatalf("clamp or flip %+v", b)
	}
	if b := m.Find("id:toy-hover").Bounds(); b.Origin.Y+b.Size.Height != 424 {
		t.Fatalf("hover bounds %+v", b)
	}
	bars := m.Find("id:toy-hours").Children
	if len(bars) != 24 || bars[3].Frame.Size.Height != 22 || bars[12].Frame.Size.Height != 8 || bars[0].Frame.Size.Height != 2 || m.Find("id:toy-now").Parent != bars[12] {
		t.Fatal("hour chart mismatch")
	}
}

func TestCanvas(t *testing.T) {
	for _, scale := range []float64{1, 1.5, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			f := example()
			f.Geometry.DPR = scale
			f.Pose.Blush = .5
			f.Chips = []scene.Chip{{Text: "Read ×2", Anchor: scene.Point{X: 480, Y: 228}, Client: "codex"}, {Text: "0 tok/s", Anchor: scene.Point{X: 480, Y: 254}}}
			f.Orbs = []scene.Orb{{Model: "gpt-5", Scale: 1.5, Alpha: 1, RingProgress: .6, Position: scene.Point{X: 610, Y: 410}}}
			for i, k := range []scene.EffectKind{
				scene.EffectParticle, scene.EffectHeart, scene.EffectSpark, scene.EffectBurst, scene.EffectConfetti,
				scene.EffectSweat, scene.EffectDizzyStar, scene.EffectDust, scene.EffectThought,
				scene.EffectZ, scene.EffectBang, scene.EffectAnger,
			} {
				size := float64(3)
				if k == scene.EffectZ || k == scene.EffectBang {
					size = 18
				}
				f.Effects = append(f.Effects, scene.Effect{
					Kind: k, Position: scene.Point{X: 205 + float64(i)*50, Y: 160},
					Alpha: .8, Size: size, LitDots: 2, OrbLayer: i%2 == 1,
				})
			}
			m := start(t, f)
			v := m.Find("id:toy-canvas")
			d := v.Drawing
			if d == nil || len(d.Ops) == 0 || v.CanvasSampling != core.ImageSamplingNearest {
				t.Fatal("no crisp canvas")
			}
			images := 0
			for i := range d.Ops {
				op := &d.Ops[i]
				if src := d.Image(op); src != nil {
					if src.Pixels == nil || !src.Frozen || op.Sampling() != core.ImageSamplingNearest {
						t.Fatalf("sprite sampling %v frozen %v", op.Sampling(), src.Frozen)
					}
					images++
				}
			}
			if images != 1 {
				t.Fatalf("%d sprite images", images)
			}
			img, err := nsgotest.Render(d, v.Frame.Size, scale)
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != int(boxWidth*scale) || img.Bounds().Dy() != int(boxHeight*scale) {
				t.Fatal(img.Bounds())
			}
			for _, e := range f.Effects {
				x, y := int((e.Position.X-float64(v.Bounds().Origin.X))*scale), int((e.Position.Y-float64(v.Bounds().Origin.Y))*scale)
				found := false
				for row := y - 12; row <= y+12; row++ {
					for col := x - 12; col <= x+12; col++ {
						found = found || img.RGBAAt(col, row).A > 0
					}
				}
				if !found {
					t.Errorf("empty effect %s", e.Kind)
				}
			}
			f.Pose.Face = "shy"
			m.publish(f)
			if v.Drawing != d {
				t.Error("duplicate render key replaced drawing")
			}
			f.RenderKey++
			m.publish(f)
			if v.Drawing == d {
				t.Error("changed key did not redraw")
			}
		})
	}
}

// Exercise the actual graph feedback path. A menu near the bottom edge
// should move as a unit when its intrinsic dimensions become available.
func TestSceneLayoutRoundTrip(t *testing.T) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	engine := scene.NewEngine()
	engine.Apply(scene.Input{Geometry: &scene.Geometry{W: 960, H: 720, DPR: 1, Scale: 1, Top: 24, Floor: 720}})
	frame, _ := engine.Step(0, now)
	measurements := 0
	m := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		state := core.NewSignalFunc(cx, frame, nil)
		return Mount(cx, state.Get, func(input scene.Input) {
			if input.Layout != nil {
				measurements++
			}
			input.At = now
			engine.Apply(input)
			frame, _ = engine.Step(0, now)
			state.Set(frame)
		})
	}, nsgotest.Size(960, 720), nsgotest.Clock(core.NewManualClock(now)), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, PixelRatio: 1, FontScale: 1}))
	m.RightClick("id:toy-hit-body")
	m.Settle()
	menu := m.Find("id:toy-hit-menu").Bounds()
	if menu != m.Find("id:toy-menu").Bounds() || menu.Origin.Y+menu.Size.Height > 720 || menu.Origin.X+menu.Size.Width > 960 {
		t.Fatalf("menu bounds %+v", menu)
	}
	m.Press("id:toy-menu-greet")
	m.Settle()
	if m.Exists("id:toy-hit-menu") || m.Exists("id:toy-hit-bubble") || frame.Speech.Greeting == nil {
		t.Fatal("greeting should replace the menu and pass through clicks")
	}
	b := m.Find("id:toy-bubble").Bounds()
	if float64(b.Size.Width) != frame.Speech.Bounds.W || float64(b.Size.Height) != frame.Speech.Bounds.H || measurements != 2 {
		t.Fatalf("card %+v scene %+v measurements %d", b, frame.Speech.Bounds, measurements)
	}
}

func TestSpriteDevicePixels(t *testing.T) {
	p := example().Pose
	p.Anchor = scene.Point{X: 100, Y: 200}
	raw := p.Pixels
	for scale, step := range map[float64]int{1: 1, 1.5: 2, 2: 3} {
		d := new(core.Drawing)
		p.CellSize = float64(step) / scale
		drawSprite(d, p)
		img, err := nsgotest.Render(d, core.Size{Width: 200, Height: 210}, scale)
		if err != nil {
			t.Fatal(err)
		}
		x0, y0 := int(p.SpriteBounds().X*scale), int(p.SpriteBounds().Y*scale)
		for y := range raw.Rect.Dy() * step {
			for x := range raw.Rect.Dx() * step {
				want := raw.RGBAAt(x/step, y/step)
				if got := img.RGBAAt(x0+x, y0+y); got.A != want.A || got != img.RGBAAt(x0+x-x%step, y0+y-y%step) {
					t.Fatalf("%gx: nonuniform cell or incorrect alpha at %d,%d: %v, source %v", scale, x, y, got, want)
				}
			}
		}
	}
}

func TestThoughtDots(t *testing.T) {
	for lit := 0; lit <= 3; lit++ {
		d := new(core.Drawing)
		drawEffect(pixelPen{d, 1}, scene.Effect{Kind: scene.EffectThought, Alpha: 1, Position: scene.Point{X: 40, Y: 24}, LitDots: lit}, 1)
		img, err := nsgotest.Render(d, core.Size{Width: 80, Height: 66}, 1)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			dot := img.RGBAAt(28+i*12, 24)
			if dot.A != 255 || (dot.R < 100) != (i < lit) {
				t.Errorf("%d dots lit, dot %d = %v", lit, i, dot)
			}
		}
	}
}

func TestOversizedSpeechBubbleClampedToViewport(t *testing.T) {
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = "Milestone reached during long coding session with detailed summary text"
	}
	for _, width := range []float64{1024, 480} {
		f := example()
		f.Geometry = scene.Geometry{W: width, H: 600, Top: 24, Floor: 598, DPR: 1}
		f.Pose.Anchor = scene.Point{X: width / 2, Y: 520}
		f.Speech = scene.Speech{
			Visible:  true,
			Kind:     scene.SpeechGreet,
			Title:    "Good evening",
			Text:     "Long summary line",
			Anchor:   scene.Point{X: width / 2, Y: 440},
			Bounds:   scene.Rect{X: max(8, width/2-160), Y: 32, W: 320, H: 560},
			Greeting: &scene.Greeting{Lines: lines, Hour: 18, Today: &scene.Today{Tokens: 500_000, Hours: make([]int64, 24)}},
		}
		m := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			return Mount(cx, func() scene.Frame { return f }, func(scene.Input) {})
		}, nsgotest.Size(core.Points(width), 600))
		b := m.Find("id:toy-bubble").Bounds()
		top, bottom := core.Points(f.Geometry.Top+8), core.Points(f.Geometry.H-8)
		if b.Origin.Y < top || b.Origin.Y+b.Size.Height > bottom || b.Size.Height > bottom-top {
			t.Fatalf("width %g: native bubble out of bounds %+v (allowed Y [%v, %v])", width, b, top, bottom)
		}
	}
}

func TestHitRunsFollowEveryOpaqueCell(t *testing.T) {
	var cache scene.SpriteCache
	for _, id := range []prefs.PetCharacter{prefs.PetClaudeCode, prefs.PetCodex, prefs.PetDeepseekHarness, prefs.PetGeminiCLI} {
		for _, frame := range []string{"", "type-right", "greet-out", "held"} {
			p := scene.Pose{KitID: id, Frame: frame, Anchor: scene.Point{X: 300.5, Y: 421.5}, CellSize: 1.5, LegLift: -1, GearStage: 7}
			p.Pixels = cache.Get(p)
			bounds := p.SpriteBounds()
			img := p.Pixels
			w, h := img.Rect.Dx(), img.Rect.Dy()
			hit := make([]int, w*h)
			for _, r := range opaqueRuns(img) {
				for y := r.Min.Y; y < r.Max.Y; y++ {
					for x := r.Min.X; x < r.Max.X; x++ {
						hit[y*w+x]++
					}
				}
			}
			for y := range h {
				for x := range w {
					at := scene.Point{X: bounds.X + (float64(x)+.5)*p.CellSize, Y: bounds.Y + (float64(y)+.5)*p.CellSize}
					want := img.RGBAAt(x, y).A != 0
					if n := hit[y*w+x]; n > 1 || (n == 1) != want || p.Contains(at) != want {
						t.Fatalf("%s %q cell %d,%d: painted %t, covered %d times", id, frame, x, y, want, n)
					}
				}
			}
		}
	}
}

func TestNativeHitMaskFollowsAnimatedSprite(t *testing.T) {
	f := example()
	f.Geometry.DPR = 2
	m := start(t, f)
	var cache scene.SpriteCache
	for _, frame := range []string{"greet-out", "greet-in", "doze-breath"} {
		p := &f.Pose
		p.Frame = frame
		p.Clip, _, _ = strings.Cut(frame, "-")
		p.Anchor.X += 10.5
		p.Anchor.Y -= 4.5
		p.Pixels = cache.Get(*p)
		f.RenderKey++
		m.publish(f)
		bounds := p.SpriteBounds()
		// Project the mounted native views back to sprite cells, including
		// the hair and hand that can extend beyond the resting body box.
		covered := make([]bool, p.Pixels.Rect.Dx()*p.Pixels.Rect.Dy())
		cell := func(point core.Points, origin float64) int {
			return int(math.Round((float64(point) - origin) / p.CellSize))
		}
		for _, v := range m.Query("id:toy-ink") {
			b := v.Bounds()
			for y := cell(b.Origin.Y, bounds.Y); y < cell(b.Origin.Y+b.Size.Height, bounds.Y); y++ {
				for x := cell(b.Origin.X, bounds.X); x < cell(b.Origin.X+b.Size.Width, bounds.X); x++ {
					covered[y*p.Pixels.Rect.Dx()+x] = true
				}
			}
		}
		for i, hit := range covered {
			if hit != (p.Pixels.Pix[i*4+3] != 0) {
				t.Fatalf("%s mounted mask disagrees at cell %d", frame, i)
			}
		}
	}
}

func TestLongToolChipStaysWithinScreen(t *testing.T) {
	for _, x := range []float64{12, 308} {
		d := new(core.Drawing)
		drawChip(pixelPen{d, 2}, scene.Chip{Text: strings.Repeat("工具 · long tool ", 30), Anchor: scene.Point{X: x, Y: 20}}, scene.Rect{W: 320, H: 40}, 320)
		img, err := nsgotest.Render(d, core.Size{Width: 320, Height: 40}, 2)
		if err != nil {
			t.Fatal(err)
		}
		lo, hi := img.Rect.Dx(), 0
		for y := range img.Rect.Dy() {
			for u := range img.Rect.Dx() {
				if img.RGBAAt(u, y).A > 0 {
					lo = min(lo, u)
					hi = max(hi, u)
				}
			}
		}
		if lo < 6 || hi >= img.Rect.Dx()-6 || hi-lo < 100 {
			t.Fatalf("chip at %g spans device pixels %d..%d", x, lo, hi)
		}
	}
}

func TestNarrowTeaRewardsAndRecipeDetails(t *testing.T) {
	for _, locale := range []prefs.Locale{prefs.LocaleZhCN, prefs.LocaleEn, prefs.LocaleJa} {
		t.Run(string(locale), func(t *testing.T) {
			f := example()
			f.Geometry = scene.Geometry{W: 320, H: 600, Top: 24, DPR: 2}
			f.Locale = locale
			f.Menu = scene.Menu{Open: true, Anchor: scene.Point{X: 6, Y: 32}}
			panel := &f.Menu.Companion
			panel.Character, panel.Page, panel.Level = prefs.PetGeminiCLI, scene.MenuTea, 3
			panel.Favorite, panel.LastDrink = scene.Soda, scene.Soda
			tea := &panel.Tea
			tea.TeaOffer = scene.TeaOffer{FedToday: 1, Group: scene.MenuClassic, Character: panel.Character}
			tea.ServedToday, tea.Wish, tea.Stamps = true, scene.Blueberry, 1
			tea.Balance = scene.TeaBalance{Turns: math.MaxInt64, Tokens: math.MaxInt64}
			tea.Gain = scene.TeaGain{Affinity: 2, Stamp: true, Fresh: true}
			for i, piece := range scene.Headpieces() {
				if piece.ID == "berrycap" || piece.ID == "crown" {
					tea.Gain.NewGear |= 1 << i
				}
			}
			for i, r := range scene.TeaRecipes() {
				if r.Drink == scene.Soda || r.Drink == scene.WhitePeach || r.Drink == scene.Blueberry {
					tea.Book.Counts[i] = 1
				}
				if r.Drink == scene.Nebula {
					tea.Gain.NewMix |= 1 << i
				}
			}
			m := start(t, f)
			check := func(id string) {
				t.Helper()
				f.RenderKey++
				m.publish(f)
				r := m.layouts[len(m.layouts)-1].Menu
				f.HitRects.Menu = r
				f.RenderKey++
				m.publish(f)
				b := m.Find("id:" + id).Bounds()
				if r.X < 0 || r.Y < 24 || r.W+r.X > 320 || r.H+r.Y > 600 || float64(b.Origin.X+b.Size.Width) > r.X+r.W || float64(b.Origin.Y+b.Size.Height) > r.Y+r.H {
					t.Fatal("clipped content", r, b)
				}
				if texts := strings.Join(m.Texts(), " "); strings.Contains(texts, "desktopToys.") || strings.Contains(texts, "{{") {
					t.Fatal("incomplete text", texts)
				}
			}
			check("toy-menu-unlock-nebulaFizz")
			check("toy-tea-feedback")
			tea.FedToday, tea.Gain, tea.ServedToday = 0, scene.TeaGain{}, false
			check("toy-menu-feed-soda")
			buy, feed := m.Find("id:toy-menu-buy-soda").Bounds(), m.Find("id:toy-menu-feed-soda").Bounds()
			if buy.Origin.Y != feed.Origin.Y || buy.Size.Height != feed.Size.Height || buy.Origin.X+buy.Size.Width >= feed.Origin.X {
				t.Fatal("drink controls must stay side by side", buy, feed)
			}
			tea.Target, tea.Bought = scene.Soda, true
			tea.Cups = &scene.TeaStock{3: 1}
			check("toy-menu-feed-soda")
			if m.Find("id:toy-menu-buy-soda").Bounds() != buy || m.Find("id:toy-menu-feed-soda").Bounds() != feed {
				t.Fatal("buttons jumped after purchase")
			}
			tea.Group = scene.MenuSpecial
			check("toy-menu-recipe-stardust")
			panel.Page, tea.Selected = scene.MenuBook, scene.Stardust
			check("toy-tea-stamps")
			tea.Selected = scene.Nebula
			check("toy-menu-locate")
			panel.Page, panel.Trial = scene.MenuWardrobe, "bearphones"
			check("toy-menu-follow")
		})
	}
}
