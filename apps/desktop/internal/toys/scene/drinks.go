package scene

import (
	"image"
	"image/color"
	"image/draw"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// The picker and the small cup held between the hands use the same inks.
// Each kit has the same cup anchors in its three coffee frames.
type beverage struct {
	icon *image.RGBA
	cup  *image.RGBA
}

func drinkArt(ink, tint, dark, light string, icon, cup []string) beverage {
	colors := palette(map[string]string{
		"o": ink, "a": tint, "d": dark, "l": light, "w": "#fffeed", "p": "#ff8e95",
		"y": "#ffbe34", "g": "#66bc70", "G": "#38855e", "u": "#ffec99", "b": "#8c5440",
		"e": "#fbe7c8", "h": "#de5573", "s": "#bb91a0", "f": "#5f3943", "k": "#f2d4af",
	})
	return beverage{teaArt(colors, 20, icon), teaArt(colors, 11, cup)}
}

func teaArt(colors [256]color.NRGBA, width int, rows []string) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, len(rows)))
	for y, row := range rows {
		for x := 0; x < len(row); x++ {
			img.SetRGBA(x, y, color.RGBA(colors[row[x]]))
		}
	}
	return img
}

var beverages = map[MenuID]beverage{
	Peach: drinkArt("873F51", "FFAF91", "DE6577", "FFDFBB", []string{
		"........ggG..o",
		"......GGggG.o",
		".....oo..Goo",
		"....oppooaaao",
		"....opplaaado",
		".....oppppdo",
		"..ooooopppooooooo",
		"..owwwwoooowwwwwo",
		".ooooooooooooooooo",
		".owwwwwwwwwwwwwwwo",
		"..ooaaaaaaaaaaaoo",
		"...olwwaalaaaado",
		"...oawlaaaawlado",
		"...ollllaawwwldo",
		"...oaaaaaalalado",
		"....olllaaaaddo",
		"....oawaadddddo",
		"....odddddddddo",
		".....ooooooooo",
	}, []string{
		"....gGgo",
		"...oppoao",
		".oooppado",
		"owwwoooowo",
		"olwwaaaaao",
		"olwalaaado",
		".olalwado",
		".owlaaado",
		".oawaaddo",
		".oddddddo",
		"..oooooo",
	}),
	Cocoa: drinkArt("64374A", "E29574", "9D5548", "FFCAA7", []string{
		"........s....s",
		".......s....s",
		"........s....s",
		".....ff",
		"....fwwff...fff",
		"...fbewwefffwwkf",
		"..obbbffbfbewwffo",
		".oobbbbkbbbffffffo",
		".oweeeeeeeeeeewo",
		".oooooooooooooooooo",
		"..ollaaaaaaaadoaeao",
		"..olwalhhahhado..ao",
		"..olwalhhhhhadoo.ao",
		"..olaaahhhhaadoolao",
		"..olaaaahaaaddoaao",
		"...olaaaaaaddooo",
		"...odlaaaadddo",
		"....odddddddo",
		".....ooooooo",
	}, []string{
		"....ss",
		"..ff...ff",
		".fwwfffwef",
		"obeeffbbbo",
		"oweeeeeewo",
		"olaaaaaaao",
		".oawaawao",
		".oawwwado",
		".oaawaddo",
		".oddddddo",
		"..oooooo",
	}),
	SeaSalt: drinkArt("2F4B89", "70AEF7", "4C76D5", "B2E8FE", []string{
		"..........ooo",
		".........owwo",
		"......ooowweoo",
		".....owwwwweeeo",
		"....owwwweewwwoo",
		"...oeeewwwwwwweeo",
		"...owwwweeeewwweo",
		"..oooooooooooooooo",
		"..owwwwwwwwwwwwwwo",
		"...oldlldldldlddo",
		"...olwwllaaaalado",
		"...olwlaaawaawado",
		"...olaawaawwwaado",
		"....oaaaaaaalado",
		"....ollllaaadddo",
		"....oawaladdwddo",
		"....odddadddddoo",
		".....odddddddo",
		".....ooooooooo",
	}, []string{
		"....oo",
		"..oowwoo",
		".owwwweeo",
		"owweewwwwo",
		"oooooooooo",
		"owwwwwwwwo",
		".olwllado",
		".oalawado",
		".oawaaado",
		".oddddddo",
		"..oooooo",
	}),
	Soda: drinkArt("2D716A", "69D3C0", "349D97", "BCF6D9", []string{
		".....oo.......GGg",
		".....olo....GGggG",
		"......oo...oyyyyo",
		"......ol..oyuwuuyo",
		"......ol..oywwwwyo",
		"....oooolooyuwuuyo",
		"...olwlooloyuwuuyo",
		"..ooooooooooyyyyo",
		"..owwwwwwwwwoooowo",
		"...olaallllallado",
		"...olwwlaaawwlado",
		"...olwwaaaalalado",
		"...olaaallaawaado",
		"....olaawlaaaddo",
		"....olwllaaawado",
		"....oaalaawadddo",
		"....oddaadddddoo",
		".....odddddddo",
		".....ooooooooo",
	}, []string{
		"....o...ggG",
		"....o..oyyo",
		".ooooooywuy",
		"owwwwwooyyo",
		"olllalllao",
		"olwwlaaado",
		"olaalawado",
		".oawlaldo",
		".olalaado",
		".oddadddo",
		"..oooooo",
	}),
}

func DrinkIcon(item MenuID) *image.RGBA { return beverages[item].icon }

// The stamp card previews the actual mug. Its top four rows are replaced
// by the chosen drink's garnish when the pet is being served.
func mug(ink, body, shade string, pattern ...string) *image.RGBA {
	colors := palette(map[string]string{"o": ink, "a": body, "d": shade, "w": "fff9e9", "s": "d5b29e", "y": "ffcc54", "p": "ffadd2", "l": "b2ebff"})
	rows := []string{"...s..s", "..s..s", ".oooooooo", "owwwwwwwwo"}
	return teaArt(colors, 10, append(rows, pattern...))
}

var mugs = map[prefs.PetCharacter]*image.RGBA{
	prefs.PetClaudeCode: mug("96454D", "FF8C78", "CD5C66",
		"owaawwaaao",
		".oawwwwdo",
		".owwyywwo",
		".owwyywwo",
		".odwwwwdo",
		".oddwwddo",
		"..oooooo"),
	prefs.PetCodex: mug("513C79", "9F80CC", "7056A9",
		"owaayyaado",
		".oaayyaao",
		".oyywwyyo",
		".oaywwydo",
		".oayyyydo",
		".odyddydo",
		"..oooooo"),
	prefs.PetDeepseekHarness: mug("253E82", "4888DC", "335DB3",
		"owaallllao",
		".oalwwwlo",
		".olwwlado",
		".owwlaado",
		".olllwwwo",
		".oddllldo",
		"..oooooo"),
	prefs.PetGeminiCLI: mug("4D4387", "8A79D8", "6152AB",
		"owapaapaao",
		".opappapo",
		".oaaaaado",
		".oaappado",
		".oappppdo",
		".odppppdo",
		"..oooooo"),
}

func MugIcon(id prefs.PetCharacter) *image.RGBA { return mugs[id] }

func drawCup(img *image.NRGBA, key spriteKey) {
	y := 70
	switch key.frame {
	case "coffee-lift":
		y = 67
	case "coffee-sip":
		y = 64
	case "coffee":
	default:
		return
	}
	at := image.Pt(37, y)
	cup := beverages[key.drink].cup
	if cup != nil {
		draw.Draw(img, cup.Bounds().Add(at), cup, image.Point{}, draw.Over)
	}
	if key.mug {
		reward := MugIcon(key.kit)
		r := reward.Bounds()
		if cup != nil {
			r.Min.Y = 4
		}
		draw.Draw(img, r.Add(at), reward, r.Min, draw.Over)
	}
}
