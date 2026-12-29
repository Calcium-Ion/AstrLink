// Package accelerator validates desktop shortcuts without starting the shell.
package accelerator

import (
	"errors"
	"regexp"
	"strings"
)

// Keep the recorder and all three native backends on the same single stroke
// subset. Shift alone would take ordinary capital letters away from other apps.
var keyName = regexp.MustCompile(`^([a-z0-9]|f([1-9]|1[0-2])|space)$`)

var invalid = errors.New("invalid global shortcut")

// Parse returns a shortcut in NSGo's modifier order. NSGo's own normalizer
// silently drops unknown and repeated modifiers, which could bind a different
// shortcut from the one requested.
func Parse(input string) (string, error) {
	parts := strings.Split(strings.ToLower(input), "+")
	key := strings.TrimSpace(parts[len(parts)-1])
	if !keyName.MatchString(key) {
		return "", invalid
	}
	seen := make(map[string]bool)
	for _, part := range parts[:len(parts)-1] {
		mod := strings.TrimSpace(part)
		switch mod {
		case "control":
			mod = "ctrl"
		case "option":
			mod = "alt"
		case "cmd", "command", "super", "win":
			mod = "meta"
		case "mod", "ctrl", "alt", "shift", "meta":
		default:
			return "", invalid
		}
		if seen[mod] {
			return "", invalid
		}
		seen[mod] = true
	}
	// Mod is Command on macOS and Control elsewhere. Avoid a duplicate
	// physical modifier on either platform.
	if seen["mod"] && (seen["ctrl"] || seen["meta"]) ||
		!seen["mod"] && !seen["ctrl"] && !seen["alt"] && !seen["meta"] {
		return "", invalid
	}
	var result []string
	for _, mod := range []string{"mod", "ctrl", "alt", "shift", "meta"} {
		if seen[mod] {
			result = append(result, mod)
		}
	}
	return strings.Join(append(result, key), "+"), nil
}
