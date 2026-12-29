package accelerator

import "testing"

func TestParse(t *testing.T) {
	for input, want := range map[string]string{
		"Shift + Control + Q":  "ctrl+shift+q",
		"Command+Option+Space": "alt+meta+space",
		"WIN+Shift+Alt+Ctrl+7": "ctrl+alt+shift+meta+7",
		"super+f12":            "meta+f12",
		"mod+shift+6":          "mod+shift+6",
		"alt+f1":               "alt+f1",
	} {
		got, err := Parse(input)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v, want %q", input, got, err, want)
		}
		if again, err := Parse(want); err != nil || again != want {
			t.Errorf("failed to round-trip %q", want)
		}
	}
	for _, input := range []string{
		"", " ", "x", "F12", "shift+a", "ctrl", "ctrl+shift", "ctrl+", "+q", "ctrl++q",
		"ctrl+ctrl+a", "ctrl+Control+q", "cmd+meta+q", "alt+option+space", "mod+ctrl+q", "mod+cmd+q",
		"ctrl+wat+q", "ctrl+x+y", "ctrl+q ctrl+s", "alt+unknown", "ctrl+F01", "alt+F13", "ctrl+é",
	} {
		if got, err := Parse(input); err == nil {
			t.Errorf("accepted %q as %q", input, got)
		}
	}
}
