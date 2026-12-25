package view

import (
	"embed"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

// The same @lobehub/icons components as vendor-marks.ts (MIT, marks/LICENSE).
// The nine tray marks include the filter-free Mono variant of Antigravity.
//
//go:embed marks/*.svg
var marks embed.FS

var icons = sync.OnceValue(func() map[string]*core.SVG {
	files, _ := marks.ReadDir("marks")
	out := map[string]*core.SVG{"brain": lucide.Brain()}
	for _, f := range files {
		data, _ := marks.ReadFile("marks/" + f.Name())
		if svg, err := core.ParseSVG(data); err == nil {
			out[strings.TrimSuffix(f.Name(), ".svg")] = svg
		}
	}
	return out
})

func vendorOf(override, model string) string {
	if override == "" {
		override = scene.ModelVendor(model)
	}
	if icons()[override] == nil {
		return "brain"
	}
	return override
}

var ringColors = map[string]core.Color{
	"claude": core.RGB(0xd97757), "openai": core.RGB(0x10a37f), "kimi": core.RGB(0x1783ff),
	"deepseek": core.RGB(0x4d6bfe), "zhipu": core.RGB(0x3b6cf6), "gemini": core.RGB(0x8e75ff),
}

var slots = map[string]uint32{
	"deepseek_harness": 0, "claude_code": 1, "codex": 6, "cursor": 7, "kimi_code": 3,
	"pi": 4, "opencode": 5, "gemini_cli": 2, "qwen_code": 6, "grok_cli": 7,
}

func tint(client string) core.Color {
	if client == "" || client == "unknown" {
		return light.MutedForeground
	}
	series := [...]uint32{0x2a78d6, 0xeb6834, 0x1baf7a, 0xeda100, 0xe87ba4, 0x008300, 0x6250d6, 0xe34948}
	slot, ok := slots[client]
	if !ok {
		for _, r := range client {
			slot = slot*31 + uint32(r)
		}
	}
	return core.RGB(series[slot%8])
}
