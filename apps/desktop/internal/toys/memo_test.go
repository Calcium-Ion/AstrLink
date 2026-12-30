package toys

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

func TestPetProgressSurvivesMidnightAndImport(t *testing.T) {
	dir := t.TempDir()
	day := "2026-11-08"
	c := scene.Companionship{Days: 7, LastDay: day, Codex: scene.Bond{Affinity: 12, Outfit: "flower", LastDrink: scene.Cocoa, FavoriteFound: true, TeaStamps: 2, Today: 6}}
	m := scene.Memo{Date: day, Character: prefs.PetCodex, Companionship: c, Pats: 4}
	if err := SaveMemo(dir, m); err != nil {
		t.Fatal(err)
	}
	next, err := LoadMemo(dir, "2026-11-17")
	if next.Companionship.Codex.Book.Count(scene.Cocoa) != 2 || next.Companionship.Codex.Outfit != "flower" || next.Companionship.DeepSeek.Latest != "bow" {
		t.Fatal("legacy wardrobe and stamps were not preserved", next)
	}
	c.Normalize()
	if err != nil || next.Companionship != c || next.Pats != 0 {
		t.Fatal(next, err)
	}
	raw := []byte(`{"day":"2026-11-17","client":"gemini_cli","pats":1,"replies":2,"quiet":false}`)
	if merged, ok := MergeLegacyMemo(next, raw, next.Date); !ok || merged.Companionship != c {
		t.Fatal("lost progress on migration", merged)
	}
	next.Companionship.Gemini.Affinity = -3
	next.Companionship.Gemini.Outfit = "crown"
	next.Companionship.Gemini.LastDrink = "invalid"
	clean, ok := normalizeMemo(next)
	if !ok || clean.Companionship != c {
		t.Fatal("invalid selection damaged other pets", clean)
	}
}

func TestTeaShelfMigrationAndEmptyStock(t *testing.T) {
	dir := t.TempDir()
	const day = "2026-11-08"
	previous := `{"date":"2026-11-08","character":"codex","companionship":{"shelf":{"stocked":true,"cups":[2,3,0,1],"replies":3,"cursor":2}}}`
	if err := os.WriteFile(filepath.Join(dir, memoFile), []byte(previous), 0600); err != nil {
		t.Fatal(err)
	}
	old, err := LoadMemo(dir, day)
	if err != nil || old.Companionship.Shelf != (scene.TeaShelf{Cups: scene.TeaStock{2, 3, 0, 1}, Balance: scene.TeaBalance{Turns: 3}}) {
		t.Fatal("lost existing cupboard on upgrade", old, err)
	}
	legacy := scene.Memo{Date: day, Character: prefs.PetCodex, Companionship: scene.Companionship{Days: 1, LastDay: day, Codex: scene.Bond{FavoriteFound: true, LastDrink: scene.Cocoa}}}
	m, ok := normalizeMemo(legacy)
	if !ok || m.Companionship.Codex.TeaStamps != 1 {
		t.Fatal("did not credit existing favorite", m)
	}
	m.Companionship.Shelf = scene.TeaShelf{Balance: scene.TeaBalance{Turns: 92, Tokens: 1_800_000_001}}
	if err := SaveMemo(dir, m); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMemo(dir, "2026-11-10")
	if err != nil || got.Companionship != m.Companionship {
		t.Fatal("empty shelf or progress lost", got, err)
	}
	got.Companionship.Shelf = scene.TeaShelf{Cups: scene.TeaStock{-2, 2, 1, 0}, Balance: scene.TeaBalance{Turns: -1, Tokens: -10}, LegacyProgress: [4]scene.TeaBalance{{Turns: -1}, {Tokens: scene.MaxMemoCount}}, LegacyReplies: 999}
	got.Companionship.Gemini.TeaStamps = -1
	got.Companionship.Normalize()
	if got.Companionship.Shelf != (scene.TeaShelf{Cups: scene.TeaStock{0, 2, 1, 0}}) || got.Companionship.Gemini.TeaStamps != 0 {
		t.Fatal("invalid stock", got)
	}
}

func TestTeaProgressBecomesOneBalancePerUnit(t *testing.T) {
	dir := t.TempDir()
	raw := `{"date":"2026-11-08","character":"codex","companionship":{"shelf":{"cups":[3,1,0,1],"earnedToday":2,"progress":[{"turns":17},{"tokens":8700000},{"turns":54},{"tokens":22000000}]}}}`
	if err := os.WriteFile(filepath.Join(dir, memoFile), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMemo(dir, "2026-11-08")
	want := scene.TeaShelf{
		Cups:    scene.TeaStock{3, 1, 0, 1},
		Balance: scene.TeaBalance{Turns: 54, Tokens: 22_000_000},
	}
	if err != nil || m.Companionship.Shelf != want {
		t.Fatal("overlapping progress must carry over only once, and old awards are not feedings", m, err)
	}
	// Paid cups for every new recipe share the old shelf and survive midnight.
	for i := 4; i < len(m.Companionship.Shelf.Cups); i++ {
		m.Companionship.Shelf.Cups[i] = i + 1
	}
	m.Companionship.Shelf.FedToday = 2
	if err := SaveMemo(dir, m); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(dir, memoFile))
	if err != nil || strings.Contains(string(saved), `"progress"`) || strings.Contains(string(saved), `"earnedToday"`) {
		t.Fatal("legacy progress should be removed", err)
	}
	got, err := LoadMemo(dir, m.Date)
	if err != nil || got.Companionship.Shelf != m.Companionship.Shelf {
		t.Fatal("same-day reload lost the shared limit", got, err)
	}
	m.Companionship.Shelf.FedToday = 0
	got, err = LoadMemo(dir, "2026-11-09")
	if err != nil || got.Companionship.Shelf != m.Companionship.Shelf {
		t.Fatal("daily reset changed inventory or progress", got, err)
	}
}

func TestPetMemoStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "config")
	const day = "2026-11-08"
	initial, err := LoadMemo(dir, day)
	if err != nil || initial.Character != prefs.PetDeepseekHarness || initial.Date != day {
		t.Fatal(initial, err)
	}
	m := scene.Memo{HasSpot: true, SpotX: .25, SpotY: .9, Character: prefs.PetCodex, Quiet: true, Date: day, Replies: 4, Pats: 2, Milestones: []scene.Milestone{{Tokens: 100000, At: 150}}, LastMilestone: 100000, LastMilestoneAt: 150, Imported: true}
	for range 2 {
		m.Replies++
		if err = SaveMemo(dir, m); err != nil {
			t.Fatal(err)
		}
		got, err := LoadMemo(dir, day)
		if err != nil || !reflect.DeepEqual(got, m) {
			t.Fatal(got, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "pet-memo.json" {
		t.Fatal(entries, err)
	}
	next, err := LoadMemo(dir, "2026-11-09")
	if err != nil || !next.Quiet || next.Character != m.Character || next.SpotX != .25 || next.SpotY != .9 || !next.Imported || next.Replies != 0 || next.Pats != 0 || len(next.Milestones) > 0 || next.LastMilestone != 0 {
		t.Fatal(next, err)
	}
	bad := m
	bad.Pats = -1
	if SaveMemo(dir, bad) == nil {
		t.Fatal("negative count accepted")
	}
	if got, _ := LoadMemo(dir, day); !reflect.DeepEqual(got, m) {
		t.Fatal("bad save overwrote good memo")
	}
	for _, doc := range []string{"null", "{", "[]", `{"character":"auto","date":"2026-11-08"}`, `{"character":"codex","date":"2026-11-08","replies":-5}`, `{"character":"pi","quiet":true}`} {
		if err = os.WriteFile(filepath.Join(dir, memoFile), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadMemo(dir, day)
		if err != nil || !reflect.DeepEqual(got, initial) {
			t.Fatal(doc, got, err)
		}
	}
	m.SpotY = math.NaN()
	m.Milestones = append(m.Milestones, scene.Milestone{Tokens: 2000000, At: 1440})
	if err = SaveMemo(dir, m); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadMemo(dir, day); got.HasSpot || len(got.Milestones) != 1 {
		t.Fatal(got)
	}
}

func TestMergeLegacyMemo(t *testing.T) {
	raw := []byte(`{"day":"2026-11-8","client":"codex","quiet":true,"replies":4,"pats":2,"spot":{"x":0.2,"y":1},"marks":[{"tokens":100000,"at":25},{"tokens":500000,"at":30}]}`)
	const day = "2026-11-08"
	current := scene.Memo{Date: day, Character: prefs.PetGeminiCLI, HasSpot: true, SpotX: .6, SpotY: .9, Replies: 5, Pats: 3, Milestones: []scene.Milestone{{Tokens: 500000, At: 61}}}
	m, ok := MergeLegacyMemo(current, raw, day)
	if !ok || !m.Imported || !m.Quiet || m.Replies != 9 || m.Pats != 5 || m.SpotX != .6 || m.Character != prefs.PetGeminiCLI || len(m.Milestones) != 2 || m.LastMilestone != 500000 || m.LastMilestoneAt != 61 || m.Milestones[0].At != 25 {
		t.Fatal(m)
	}
	if again, ok := MergeLegacyMemo(m, raw, day); ok || !reflect.DeepEqual(again, m) {
		t.Fatal("second import", again)
	}
	fresh, ok := MergeLegacyMemo(scene.Memo{}, raw, "2026-11-09")
	if !ok || fresh.SpotX != .2 || fresh.SpotY != 1 || !fresh.Quiet || fresh.Character != prefs.PetCodex || fresh.Replies != 0 || fresh.Pats != 0 || len(fresh.Milestones) != 0 {
		t.Fatal(fresh)
	}
	for _, doc := range []string{"null", "{", "{}", `{"day":"bad","client":"codex","quiet":true,"replies":4,"pats":0}`, `{"day":"2026-11-8","client":"pi","quiet":false,"replies":3,"pats":1}`, `{"day":"2026-11-8","client":"codex","quiet":false,"replies":-1,"pats":1}`, `{"day":"2026-11-8","client":"codex","replies":1,"pats":2}`} {
		got, ok := MergeLegacyMemo(current, []byte(doc), day)
		if ok || !reflect.DeepEqual(got, current) {
			t.Fatal(doc, got)
		}
	}
	current.Replies = math.MaxInt
	if _, ok := MergeLegacyMemo(current, raw, day); ok {
		t.Fatal("overflow")
	}
}

func TestLegacyMemoStrictValidation(t *testing.T) {
	const day = "2026-11-08"
	const base = `{"day":"2026-11-8","client":"codex","quiet":true,"replies":4,"pats":2`
	const mark = `{"tokens":100000,"at":0}`
	current := scene.Memo{Date: day, Character: prefs.PetDeepseekHarness, HasSpot: true, SpotX: .25, SpotY: .5}
	for _, field := range []string{
		`"spot":1`, `"spot":[]`, `"spot":{}`, `"spot":{"x":0}`, `"spot":{"y":0}`,
		`"spot":{"x":null,"y":0}`, `"spot":{"x":0,"y":"1"}`, `"spot":{"x":-0.01,"y":0}`,
		`"spot":{"x":0,"y":1.01}`, `"spot":{"x":1e999,"y":0}`, `"spot":{"x":0,"y":NaN}`,
		`"marks":{}`, `"marks":"bad"`, `"marks":[null]`, `"marks":[[]]`, `"marks":[{}]`,
		`"marks":[{"tokens":100000}]`, `"marks":[{"tokens":100000,"at":null}]`,
		`"marks":[{"tokens":100001,"at":1}]`, `"marks":[{"tokens":100000,"at":1440}]`,
		`"marks":[` + mark + `,{"tokens":500000,"at":-1}]`,
		`"marks":[` + strings.Repeat(mark+",", 32) + mark + `]`,
	} {
		// Prior-day marks and a spot hidden by a native choice still need validation.
		for _, today := range []string{day, "2026-11-09"} {
			got, ok := MergeLegacyMemo(current, []byte(base+","+field+"}"), today)
			if ok || !reflect.DeepEqual(got, current) {
				t.Fatalf("accepted %s for %s: %+v", field, today, got)
			}
		}
	}
	raw := base + `,"spot":null,"marks":null}`
	raw += strings.Repeat(" ", (64<<10)-len(raw))
	if m, ok := MergeLegacyMemo(current, []byte(raw), day); !ok || !m.Imported {
		t.Fatal("valid 64 KiB memo rejected", m)
	}
	if m, ok := MergeLegacyMemo(current, []byte(raw+" "), day); ok || !reflect.DeepEqual(m, current) {
		t.Fatal("oversized memo accepted", m)
	}
}

func TestMemoCountLimits(t *testing.T) {
	const day = "2026-11-08"
	const raw = `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1000000000,"pats":1000000000}`
	dir := t.TempDir()
	current := scene.Memo{Date: day, Character: prefs.PetCodex, Replies: scene.MaxMemoCount - 1, Pats: scene.MaxMemoCount}
	m, ok := MergeLegacyMemo(current, []byte(raw), day)
	if !ok || m.Replies != scene.MaxMemoCount || m.Pats != scene.MaxMemoCount {
		t.Fatal(m)
	}
	if err := SaveMemo(dir, m); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"pats", "replies"} {
		bad := current
		if field == "pats" {
			bad.Pats = scene.MaxMemoCount + 1
		} else {
			bad.Replies = scene.MaxMemoCount + 1
		}
		if SaveMemo(dir, bad) == nil {
			t.Fatal("saved excessive", field)
		}
		if _, ok := MergeLegacyMemo(bad, []byte(raw), day); ok {
			t.Fatal("invalid native", field)
		}
		doc := strings.Replace(raw, field+`":1000000000`, field+`":1000000001`, 1)
		if _, ok := MergeLegacyMemo(current, []byte(doc), day); ok {
			t.Fatal("invalid legacy", field)
		}
	}
}

func TestMemoNativeChoicesSurviveImport(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	day := now.Format(time.DateOnly)
	e := scene.NewEngine(scene.WithLocation(time.UTC))
	e.Apply(scene.Input{At: now})
	f, _ := e.Step(0, now)
	if m := e.Memo(); m.CharacterTouched || m.QuietTouched {
		t.Fatal("touched on startup", m)
	}
	for range 2 {
		e.Apply(scene.Input{Gesture: &scene.Gesture{Kind: scene.GestureContextMenu, Position: scene.Point{X: f.Pose.Anchor.X, Y: f.Pose.Anchor.Y - 20}}})
		e.Apply(scene.Input{Gesture: &scene.Gesture{Kind: scene.GestureMenuSelect, Item: scene.MenuQuiet}})
	}
	for _, client := range []prefs.PetCharacter{prefs.PetCodex, prefs.PetDeepseekHarness} {
		raw := `{"now":"2026-11-08T12:00:00Z","calls":[{"session_id":"s","client_type":"` + string(client) + `","started_at":"2026-11-08T11:59:58Z","status":"pending"}]}`
		e.Apply(scene.Input{Reading: &scene.Reading{Activity: []byte(raw)}})
		if f, _ := e.Step(0, now); f.Pose.KitID != client {
			t.Fatal(f.Pose.KitID)
		}
	}
	dir := t.TempDir()
	if err := SaveMemo(dir, e.Memo()); err != nil {
		t.Fatal(err)
	}
	m, err := LoadMemo(dir, day)
	if err != nil || !m.CharacterTouched || !m.QuietTouched || m.Quiet {
		t.Fatal(m, err)
	}
	raw := []byte(`{"day":"2026-11-8","client":"codex","quiet":true,"replies":4,"pats":2}`)
	got, ok := MergeLegacyMemo(m, raw, day)
	if !ok || !got.Imported || got.Quiet || got.Character != prefs.PetDeepseekHarness || got.Replies != 4 {
		t.Fatal(got)
	}
}

func TestMergeLegacyMemoRejectsDuplicateKeys(t *testing.T) {
	const day = "2026-11-08"
	current := scene.Memo{Date: day, Character: prefs.PetDeepseekHarness}
	cases := []struct {
		name string
		raw  string
	}{
		{"duplicate_spot", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0,"spot":{"x":0.25},"spot":{"y":0.5}}`},
		{"case_folded_spot", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0,"Spot":{"x":0.25},"spot":{"y":0.5}}`},
		{"unicode_long_s_spot", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0,"spot":{"x":0.25},"\u017fpot":{"y":0.5}}`},
		{"unicode_kelvin_marks", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0,"marks":[{"tokens":100000,"at":60}],"mar\u212as":[{"tokens":100000}]}`},
		{"duplicate_spot_field", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0,"spot":{"x":0.25,"X":0.5,"y":0.5}}`},
		{"duplicate_marks", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0,"marks":[{"tokens":100000,"at":60}],"marks":[{"tokens":100000}]}`},
		{"trailing_garbage", `{"day":"2026-11-8","client":"codex","quiet":false,"replies":1,"pats":0}{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := MergeLegacyMemo(current, []byte(tc.raw), day)
			if ok || got.Imported || got.HasSpot {
				t.Fatalf("expected rejection for %s, got ok=%v memo=%+v", tc.name, ok, got)
			}
		})
	}
}
