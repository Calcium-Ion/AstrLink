package agentskills

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func delegateMarkerName(installName string) string {
	if installName == Delegate {
		return "acp-delegate-hint"
	}
	return "acp-delegate-hint-" + installName
}

// CodexDelegateBlock uses the skill name alone. Codex includes this text in
// every conversation, so the former skill path argument is ignored.
func CodexDelegateBlock(installName, profile, _ string) string {
	marker := delegateMarkerName(installName)
	title := "## `acpl` / ACP Link"
	scope := " (to delegate tasks or inspect/configure roles, models, modes, or access)"
	if profile != "" {
		title += " (`" + profile + "`)"
		scope = " for remote profile `" + profile + "`"
	}
	return "<!-- " + marker + ":begin -->\n" + title + "\n\n" +
		"- Only when the user mentions `acpl` or `ACP Link`" + scope + ", read and follow the `" + installName + "` skill.\n" +
		"<!-- " + marker + ":end -->"
}

// CodexDelegateRange recognizes both current and legacy managed hints.
func CodexDelegateRange(raw, installName string) (int, int, bool) {
	if start, end, ok := hintRange(raw, delegateMarkerName(installName)); ok {
		return start, end, true
	}
	return hintRange(raw, "astrlink-"+installName)
}

// Pair the first closing marker with the nearest opening marker so a
// dangling start never pulls intervening user instructions into a replacement.
func hintRange(raw, marker string) (int, int, bool) {
	begin, end := "<!-- "+marker+":begin -->", "<!-- "+marker+":end -->"
	first := strings.Index(raw, begin)
	if first < 0 {
		return 0, 0, false
	}
	offset := strings.Index(raw[first:], end)
	if offset < 0 {
		return 0, 0, false
	}
	last := first + offset
	return strings.LastIndex(raw[:last], begin), last + len(end), true
}

// MergeCodexDelegateHint updates just this installation's hint or appends it.
func MergeCodexDelegateHint(existing *string, installName, block string) string {
	if existing == nil {
		return block + "\n"
	}
	raw := *existing
	if start, end, ok := CodexDelegateRange(raw, installName); ok {
		return removeHint(raw[:start]+block+raw[end:], "astrlink-"+installName)
	}
	prefix := strings.TrimRight(raw, "\r\n")
	if prefix == "" {
		return block + "\n"
	}
	return prefix + "\n\n" + block + "\n"
}

// RemoveCodexDelegateHint removes current and legacy hints for one installation.
func RemoveCodexDelegateHint(existing, installName string) string {
	return removeHint(removeHint(existing, delegateMarkerName(installName)), "astrlink-"+installName)
}

func removeHint(existing, marker string) string {
	start, end, ok := hintRange(existing, marker)
	if !ok {
		return existing
	}
	prefix := strings.TrimRight(existing[:start], "\r\n")
	suffix := strings.TrimLeft(existing[end:], "\r\n")
	switch {
	case prefix == "":
		return suffix
	case suffix == "":
		return prefix + "\n"
	default:
		return prefix + "\n\n" + suffix
	}
}

func codexAgentsPath(home string) string {
	dir := os.Getenv("CODEX_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(home, ".codex")
	}
	return filepath.Join(dir, "AGENTS.md")
}

type codexInstructions struct {
	target string
	mode   os.FileMode
	exists bool
	text   string
}

func readCodexInstructions(path string) (codexInstructions, error) {
	var file codexInstructions
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return codexInstructions{target: path, mode: 0600}, nil
	} else if err != nil {
		return file, err
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return file, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return file, err
	}
	if !info.Mode().IsRegular() {
		return file, fmt.Errorf("expected a regular Codex instructions file at %s", path)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return file, err
	}
	return codexInstructions{target: target, mode: info.Mode().Perm(), exists: true, text: string(data)}, nil
}

// ReadCodexInstructions distinguishes a missing file from broken symlinks
// and rejects non-regular targets before reading any contents.
func ReadCodexInstructions(path string) (string, bool, error) {
	file, err := readCodexInstructions(path)
	return file.text, file.exists, err
}

// PreflightCodexInstructions checks the actual destination of an atomic
// replacement before either installer writes a skill or records ownership.
func PreflightCodexInstructions(path string) error {
	file, err := readCodexInstructions(path)
	if err != nil {
		return err
	}
	parent := filepath.Dir(file.target)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	probe, err := os.CreateTemp(parent, ".AGENTS.md-*")
	if err != nil {
		return err
	}
	if err := probe.Close(); err != nil {
		_ = os.Remove(probe.Name())
		return err
	}
	return os.Remove(probe.Name())
}

func installCodexDelegateHint(path, installName, profile string) error {
	file, err := readCodexInstructions(path)
	if err != nil {
		return err
	}
	next := MergeCodexDelegateHint(&file.text, installName, CodexDelegateBlock(installName, profile, ""))
	if next == file.text {
		return nil
	}
	return file.replace(path, next)
}

func (file codexInstructions) replace(path, next string) error {
	tmp, err := os.CreateTemp(filepath.Dir(file.target), ".AGENTS.md-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(next)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), file.mode); err != nil {
		return err
	}
	current, err := readCodexInstructions(path)
	if err != nil {
		return err
	}
	if current != file {
		return fmt.Errorf("Codex instructions changed while editing %s", path)
	}
	return os.Rename(tmp.Name(), file.target)
}
