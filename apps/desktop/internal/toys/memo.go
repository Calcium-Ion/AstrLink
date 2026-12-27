package toys

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

const (
	memoFile           = "pet-memo.json"
	maxLegacyMemoBytes = 64 << 10
	maxLegacyMarks     = 32
	maxLegacyJSONDepth = 16
)

// foldJSONKey maps each rune to the canonical minimum of its Unicode simple
// case-folding orbit, matching encoding/json's EqualFold struct field binding
// (including U+017F 'ſ' -> 's' and U+212A 'K' -> 'k').
func foldJSONKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		minR := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < minR {
				minR = next
			}
		}
		b.WriteRune(minR)
	}
	return b.String()
}

// rejectDuplicateKeys rejects duplicate JSON object keys (matching
// encoding/json's Unicode case-folded struct field binding) and trailing tokens
// so split malformed objects like {"spot":{"x":0.25},"\u017fpot":{"y":0.5}}
// cannot merge during decoding.
func rejectDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := validateJSONValue(dec, 0); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected trailing json token")
	}
	return nil
}

func validateJSONValue(dec *json.Decoder, depth int) error {
	if depth > maxLegacyJSONDepth {
		return errors.New("json depth limit exceeded")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("expected json object key")
			}
			fold := foldJSONKey(key)
			if _, dup := seen[fold]; dup {
				return errors.New("duplicate json object key")
			}
			seen[fold] = struct{}{}
			if err := validateJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil || endTok != json.Delim('}') {
			return errors.New("unterminated json object")
		}
	case '[':
		for dec.More() {
			if err := validateJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil || endTok != json.Delim(']') {
			return errors.New("unterminated json array")
		}
	}
	return nil
}

func memoDate(day string) string {
	// The WebView wrote unpadded months and days.
	d, err := time.Parse("2006-1-2", day)
	if err != nil {
		return ""
	}
	return d.Format(time.DateOnly)
}

func concrete(id prefs.PetCharacter) bool {
	switch id {
	case prefs.PetClaudeCode, prefs.PetCodex, prefs.PetDeepseekHarness, prefs.PetGeminiCLI:
		return true
	}
	return false
}

func share(x float64) bool { return x >= 0 && x <= 1 }

func validMark(m scene.Milestone) bool {
	return m.Tokens > 0 && m.At >= 0 && m.At < 1440 && scene.Stage(m.Tokens) > scene.Stage(m.Tokens-1)
}

// Native timestamps win if both stores saw the same threshold. Canonicalize
// the mirrors here so callers never have to merge them separately.
func setMarks(m *scene.Memo, marks []scene.Milestone) {
	byTokens := make(map[int64]scene.Milestone)
	for _, mark := range marks {
		if validMark(mark) {
			byTokens[mark.Tokens] = mark
		}
	}
	m.Milestones = nil
	m.LastMilestone, m.LastMilestoneAt = 0, 0
	for _, mark := range byTokens {
		m.Milestones = append(m.Milestones, mark)
	}
	slices.SortFunc(m.Milestones, func(a, b scene.Milestone) int { return int(a.Tokens - b.Tokens) })
	if n := len(m.Milestones); n > 0 {
		last := m.Milestones[n-1]
		m.LastMilestone, m.LastMilestoneAt = last.Tokens, last.At
	}
}

func validCount(n int) bool { return n >= 0 && n <= scene.MaxMemoCount }

func normalizeMemo(m scene.Memo) (scene.Memo, bool) {
	m.Date = memoDate(m.Date)
	if m.Date == "" || !concrete(m.Character) || !validCount(m.Replies) || !validCount(m.Pats) {
		return scene.Memo{}, false
	}
	if !m.HasSpot || !share(m.SpotX) || !share(m.SpotY) {
		m.HasSpot = false
		m.SpotX, m.SpotY = 0, 0
	}
	setMarks(&m, m.Milestones)
	m.Companionship.Normalize()
	return m, true
}

// LoadMemo falls back to a fresh day for an absent or unreadable document.
// Report filesystem errors separately so the host can log them.
func LoadMemo(configDir, today string) (scene.Memo, error) {
	day := memoDate(today)
	initial := scene.Memo{Date: day, Character: prefs.PetDeepseekHarness}
	if configDir == "" {
		return initial, nil
	}
	data, err := os.ReadFile(filepath.Join(configDir, memoFile))
	if errors.Is(err, os.ErrNotExist) {
		return initial, nil
	}
	if err != nil {
		return initial, err
	}
	var m scene.Memo
	if json.Unmarshal(data, &m) != nil {
		return initial, nil
	}
	m, ok := normalizeMemo(m)
	if !ok {
		return initial, nil
	}
	return scene.ResetDay(m, day), nil
}

// SaveMemo atomically replaces the private memo in the same directory.
func SaveMemo(configDir string, m scene.Memo) error {
	if configDir == "" {
		return nil
	}
	m, ok := normalizeMemo(m)
	if !ok {
		return errors.New("invalid desktop pet memo")
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(configDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(configDir, ".pet-memo-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(configDir, memoFile))
}

// MergeLegacyMemo imports astrlink.toys.pet once, retaining native choices
// and adding same-day activity accumulated before the native panel started.
func MergeLegacyMemo(current scene.Memo, rawJSON []byte, today string) (scene.Memo, bool) {
	day := memoDate(today)
	if current.Imported || day == "" || len(rawJSON) > maxLegacyMemoBytes ||
		!validCount(current.Replies) || !validCount(current.Pats) {
		return current, false
	}
	var legacy struct {
		Day           string
		Replies, Pats *int
		Quiet         *bool
		Client        prefs.PetCharacter
		Spot          *struct{ X, Y *float64 }
		Marks         []struct {
			Tokens int64
			At     *int
		}
	}
	if rejectDuplicateKeys(rawJSON) != nil || json.Unmarshal(rawJSON, &legacy) != nil || memoDate(legacy.Day) == "" ||
		!concrete(legacy.Client) || legacy.Quiet == nil ||
		legacy.Replies == nil || !validCount(*legacy.Replies) ||
		legacy.Pats == nil || !validCount(*legacy.Pats) || len(legacy.Marks) > maxLegacyMarks {
		return current, false
	}
	// Validate even data shadowed by native settings or from a previous day.
	spot := legacy.Spot
	if spot != nil && (spot.X == nil || spot.Y == nil || !share(*spot.X) || !share(*spot.Y)) {
		return current, false
	}
	marks := make([]scene.Milestone, 0, len(legacy.Marks))
	for _, entry := range legacy.Marks {
		if entry.At == nil {
			return current, false
		}
		mark := scene.Milestone{Tokens: entry.Tokens, At: *entry.At}
		if !validMark(mark) {
			return current, false
		}
		marks = append(marks, mark)
	}
	m := current
	if m.Date == "" || memoDate(m.Date) == day {
		m.Date = day
	}
	m = scene.ResetDay(m, day)
	if !m.HasSpot && spot != nil {
		m.HasSpot, m.SpotX, m.SpotY = true, *spot.X, *spot.Y
	}
	if !m.CharacterTouched && (!concrete(m.Character) || m.Character == prefs.PetDeepseekHarness) {
		m.Character = legacy.Client
	}
	if !m.QuietTouched && !m.Quiet {
		m.Quiet = *legacy.Quiet
	}
	if memoDate(legacy.Day) == day {
		m.Replies += min(*legacy.Replies, scene.MaxMemoCount-m.Replies)
		m.Pats += min(*legacy.Pats, scene.MaxMemoCount-m.Pats)
		setMarks(&m, append(marks, m.Milestones...))
	}
	m.Imported = true
	return m, true
}
