package traypanel

import (
	"embed"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// From src/components/vendor-marks.ts (@lobehub/icons, see marks/LICENSE).
// Antigravity uses the vendor's Mono variant to avoid SVG blur filters.
//
//go:embed marks/*.svg
var marks embed.FS

var serviceIcons = sync.OnceValue(func() map[string]*core.SVG {
	icons := make(map[string]*core.SVG)
	files, _ := marks.ReadDir("marks")
	for _, file := range files {
		data, _ := marks.ReadFile("marks/" + file.Name())
		if svg, err := core.ParseSVG(data); err == nil {
			icons[strings.TrimSuffix(file.Name(), ".svg")] = svg
		}
	}
	return icons
})

func (a appearance) serviceMark(provider string) core.Node {
	key := strings.TrimSuffix(strings.TrimSuffix(provider, "_subscription"), "_coding")
	switch key {
	case "glm":
		key = "zhipu"
	case "opencode_go", "opencode_zen":
		key = "opencode"
	case "droid":
		// The app's DroidIcon is a monogram on a rounded tile.
		return core.View{Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), CornerRadius: 3, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Background: a.Foreground},
			Children: []core.Node{core.Text{Content: "D", NoFontScaling: true, Style: core.Style{FontSize: 9, FontWeight: core.FontWeightSemibold, Color: a.Background}}}}
	}
	svg := serviceIcons()[key]
	if svg == nil {
		svg = lucide.Layers()
	}
	return core.Icon{SVG: svg, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: a.Foreground}}
}
