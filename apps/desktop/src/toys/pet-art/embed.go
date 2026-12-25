// Package petart shares the desktop pet's pixel kits with the settings preview.
package petart

import "embed"

// FS contains the original Claude, Codex, DeepSeek and Gemini kits.
//
//go:embed *.json
var FS embed.FS
