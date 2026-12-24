package agentskills

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Keep the bundled skill usable when installed without an explicit policy.
const defaultApproval = "caller"

// ValidApproval checks the user's preference for one installed skill. The server
// independently enforces the grant and the one-use permission options.
func ValidApproval(policy string) bool {
	return policy == "" || policy == "ask" || policy == "caller" || policy == "manual"
}

func approvalInstruction(policy string) string {
	return "Use the `" + policy + "` approval policy."
}

func RenderDelegate(text, launcher, policy string) string {
	if policy == "ask" || policy == "manual" {
		text = strings.Replace(text, approvalInstruction(defaultApproval), approvalInstruction(policy), 1)
	}
	return strings.ReplaceAll(text, "{{ACP_CLI}}", launcher)
}

func readDelegateFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, fmt.Errorf("cannot replace an existing or edited delegation skill: %s", filepath.Dir(path))
	}
	return os.ReadFile(path)
}

// The CLI and desktop can share a skill directory. Only accept a portable
// installation matching this exact bundle, launcher and remote profile. An
// explicit --approval can change just the policy of an unedited copy.
func reuseDelegate(target, stage, policy string) error {
	refuse := fmt.Errorf("cannot replace an existing or edited delegation skill: %s", target)
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 2 {
		return refuse
	}
	for _, file := range []string{"manifest.json", "SKILL.md"} {
		path := filepath.Join(target, file)
		current, err := readDelegateFile(path)
		if err != nil {
			return err
		}
		source := filepath.Join(stage, file)
		wanted, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		if bytes.Equal(current, wanted) {
			continue
		}
		if file == "SKILL.md" {
			rendered := policy
			if rendered == "" {
				rendered = defaultApproval
			}
			for _, prev := range []string{"manual", "caller", "ask"} {
				previous := strings.Replace(string(wanted), approvalInstruction(rendered), approvalInstruction(prev), 1)
				if previous == string(current) {
					if policy == "" {
						return nil // Another client shares this skill. Keep its chosen policy.
					}
					return os.Rename(source, path)
				}
			}
		}
		return refuse
	}
	return nil
}

//go:embed pi/astrlink-acp.js
var piSource string

func PiExtensionPath(agentDir string) string {
	return filepath.Join(agentDir, "extensions", "astrlink-acp.js")
}

func piExtension(launcher string) []byte {
	path, _ := json.Marshal(launcher)
	return []byte(strings.Replace(piSource, `const launcher = "astrlink-acp";`, "const launcher = "+string(path)+";", 1))
}

func PiExtensionPresent(dir, launcher string) bool {
	path := PiExtensionPath(dir)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && bytes.Equal(data, piExtension(launcher))
}

// Never replace an extension owned or modified by the user.
func InstallPiExtension(dir, launcher string) (string, error) {
	path := PiExtensionPath(dir)
	if !filepath.IsAbs(dir) || launcher == "" {
		return "", errors.New("invalid Pi extension directory or launcher")
	}
	if PiExtensionPresent(dir, launcher) {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", fmt.Errorf("cannot install Pi extension at %s: %w", path, err)
	}
	_, err = f.Write(piExtension(launcher))
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
