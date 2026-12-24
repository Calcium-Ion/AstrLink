package agents

import (
	"os"
	"strings"

	"github.com/QuantumNous/astrlink/core/agentskills"
)

func codexDelegateBlock() string {
	return agentskills.CodexDelegateBlock(agentskills.Delegate, "", "")
}

func writeCodexInstructions(path string, existing *string, next string) error {
	var text string
	if existing != nil {
		text = *existing
		if next == text {
			return nil
		}
	}
	return WriteText(path, next, WriteOptions{Expected: ExpectText(text, existing != nil)})
}

func installCodexDelegate(home Home) error {
	path := codexAgentsPath(home)
	if err := agentskills.PreflightCodexInstructions(path); err != nil {
		return err
	}
	record, err := readHostGuards(home.Dir())
	if err != nil {
		return err
	}
	existing, err := readOptionalText(path)
	if err != nil {
		return err
	}
	created := existing == nil || record.CodexDelegate != nil && record.CodexDelegate.CreatedFile
	record.CodexDelegate = &codexInstructionsRecord{CreatedFile: created}
	if err := writeHostGuards(home.Dir(), &record); err != nil {
		return err
	}
	next := agentskills.MergeCodexDelegateHint(existing, agentskills.Delegate, codexDelegateBlock())
	return writeCodexInstructions(path, existing, next)
}

// Neither a shared skill nor a debug guard implies Codex delegation consent.
func syncCodexDelegate(home Home) error {
	path := codexAgentsPath(home)
	raw, ok, err := agentskills.ReadCodexInstructions(path)
	if err != nil || !ok {
		return err
	}
	if _, _, found := agentskills.CodexDelegateRange(raw, agentskills.Delegate); !found {
		return nil
	}
	next := agentskills.MergeCodexDelegateHint(&raw, agentskills.Delegate, codexDelegateBlock())
	return writeCodexInstructions(path, &raw, next)
}

// Markers identify our sections even if the record was lost. Only the record
// can establish that AstrLink created the file itself.
func removeCodexInstructions(home Home, record hostGuardRecord, includeDebug bool) error {
	path := codexAgentsPath(home)
	raw, ok, err := agentskills.ReadCodexInstructions(path)
	if err != nil || !ok {
		return err
	}
	next := agentskills.RemoveCodexDelegateHint(raw, agentskills.Delegate)
	created := record.CodexDelegate != nil && record.CodexDelegate.CreatedFile
	if includeDebug {
		next = RemoveCodexAgentsGuard(next)
		created = created || record.Codex != nil && record.Codex.CreatedFile
	}
	removed := next != raw
	if !removed {
		return nil
	}
	if created && strings.TrimSpace(next) == "" {
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(current) != raw {
			return errChanged
		}
		return os.Remove(path)
	}
	return writeCodexInstructions(path, &raw, next)
}

func removeCodexDelegate(home Home) error {
	record, err := readHostGuards(home.Dir())
	if err != nil {
		return err
	}
	if err := removeCodexInstructions(home, record, false); err != nil {
		return err
	}
	if record.CodexDelegate == nil {
		return nil
	}
	// If debug was installed second, retain ownership for full uninstall.
	if record.Codex != nil && record.CodexDelegate.CreatedFile {
		record.Codex.CreatedFile = true
	}
	record.CodexDelegate = nil
	if record.Codex == nil && !record.CodexRules && record.Claude == nil && record.ClaudeAllow == nil {
		return RemovePath(hostGuardsPath(home.Dir()))
	}
	return writeHostGuards(home.Dir(), &record)
}
