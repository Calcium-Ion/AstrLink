// Package agentskills supplies the same portable skills to the desktop,
// the command-line launcher and the web console. Debug access is desktop-only.
package agentskills

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

//go:embed bundle
var Bundles embed.FS

const Placeholder = "redaction-placeholders"
const Delegate = "acp-delegate"
const DownloadPath = "/console/v1/skills/" + Placeholder + ".zip"

// Download exposes only static, unconfigured skill content. It never reads a
// user's files, credentials or request history.
func Download(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", 405)
		return
	}
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	root, err := fs.Sub(Bundles, "bundle")
	if err == nil {
		err = fs.WalkDir(root, Placeholder, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := fs.ReadFile(root, name)
			if err != nil {
				return err
			}
			f, err := zw.Create(name)
			if err != nil {
				return err
			}
			_, err = f.Write(data)
			return err
		})
	}
	if zw.Close() != nil || err != nil {
		http.Error(w, "cannot package skill", 500)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", "attachment; filename="+Placeholder+".zip")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		_, _ = w.Write(b.Bytes())
	}
}

// Remote profiles must coexist with the desktop skill and one another.
// Use the profile name where it fits the portable skill naming rules.
var portableProfile = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

func delegateName(profile string) string {
	if len(profile) <= 50 && portableProfile.MatchString(profile) {
		return Delegate + "-" + profile
	}
	sum := sha256.Sum256([]byte(profile))
	return fmt.Sprintf("%s-%x", Delegate, sum[:8])
}

// Install never replaces an existing skill. An identical portable delegate
// can be reused by another client sharing the directory.
func Install(home, name, tool, profile string) (string, error) {
	return InstallWithPolicy(home, name, tool, profile, "")
}

func InstallWithPolicy(home, name, tool, profile, policy string) (string, error) {
	if !ValidApproval(policy) || policy != "" && name != Delegate {
		return "", fmt.Errorf("invalid delegation approval policy")
	}
	c, ok := clientcatalog.FindSkill(tool)
	if !ok || (name != Placeholder && name != Delegate) || home == "" || !filepath.IsAbs(home) {
		return "", fmt.Errorf("unknown skill, home or client")
	}
	parent := filepath.Join(c.Skill.BaseDir(home), "skills")
	installName := name
	launcher := "astrlink-acp"
	if name == Delegate && profile != "" {
		if valid, _ := regexp.MatchString("^[a-z0-9][a-z0-9_-]{0,63}$", profile); !valid {
			return "", fmt.Errorf("invalid remote profile")
		}
		installName = delegateName(profile)
		launcher += " --remote " + profile
	}
	target := filepath.Join(parent, installName)
	info, statErr := os.Lstat(target)
	if !os.IsNotExist(statErr) && (statErr != nil || name != Delegate || !info.IsDir()) {
		return "", fmt.Errorf("skill already exists or is inaccessible: %s", target)
	}
	var instructions string
	if name == Delegate && tool == "codex" {
		instructions = codexAgentsPath(home)
		if err := PreflightCodexInstructions(instructions); err != nil {
			return "", err
		}
	}
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(parent, ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	root, err := fs.Sub(Bundles, "bundle/"+name)
	if err != nil {
		return "", err
	}
	err = fs.WalkDir(root, ".", func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dest := filepath.Join(stage, filepath.FromSlash(file))
		if d.IsDir() {
			return os.MkdirAll(dest, 0700)
		}
		data, err := fs.ReadFile(root, file)
		if err != nil {
			return err
		}
		if name == Delegate {
			text := strings.ReplaceAll(string(data), Delegate, installName)
			if profile != "" && file == "SKILL.md" {
				text = strings.Replace(text, "description: >\n", "description: >\n  Use this skill for remote profile "+profile+" only.\n", 1)
			}
			data = []byte(RenderDelegate(text, launcher, policy))
		}
		return os.WriteFile(dest, data, 0600)
	})
	if err != nil {
		return "", err
	}
	var installHint func() error
	if instructions != "" {
		installHint = func() error {
			return installCodexDelegateHint(instructions, installName, profile)
		}
	}
	if err := publishSkill(stage, target, policy, statErr != nil, installHint); err != nil {
		return "", err
	}
	return target, nil
}

// publishSkill commits the staged skill and its optional Codex hint together.
// A shared install can only change SKILL.md, and only for an explicit policy.
func publishSkill(stage, target, policy string, fresh bool, installHint func() error) error {
	var original, replacement []byte
	var staged map[string]string
	path := filepath.Join(target, "SKILL.md")
	if fresh {
		if installHint != nil {
			var err error
			staged, err = portableDelegateContents(stage)
			if err != nil {
				return err
			}
		}
		if err := os.Rename(stage, target); err != nil {
			return err
		}
	} else {
		if installHint != nil && policy != "" {
			var err error
			original, err = readDelegateFile(path)
			if err != nil {
				return err
			}
			replacement, err = os.ReadFile(filepath.Join(stage, "SKILL.md"))
			if err != nil {
				return err
			}
		}
		if err := reuseDelegate(target, stage, policy); err != nil {
			return err
		}
	}
	if installHint == nil {
		return nil
	}
	err := installHint()
	if err == nil {
		return nil
	}
	if fresh {
		return errors.Join(err, removePublishedDelegate(target, staged))
	}
	if bytes.Equal(original, replacement) {
		return err
	}
	// Restore through the same staging directory, preserving concurrent edits.
	current, readErr := readDelegateFile(path)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	if !bytes.Equal(current, replacement) {
		return errors.Join(err, fmt.Errorf("delegation skill changed during rollback: %s", path))
	}
	backup := filepath.Join(stage, "original")
	if writeErr := os.WriteFile(backup, original, 0600); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	return errors.Join(err, os.Rename(backup, path))
}

// Only the two regular files published from the private stage belong to us.
func portableDelegateContents(dir string) (map[string]string, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("expected a delegation skill directory at %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) != 2 {
		return nil, fmt.Errorf("unexpected delegation skill files at %s", dir)
	}
	files := make(map[string]string, 2)
	for _, name := range []string{"SKILL.md", "manifest.json"} {
		data, err := readDelegateFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files[name] = string(data)
	}
	return files, nil
}

func removePublishedDelegate(target string, staged map[string]string) error {
	current, err := portableDelegateContents(target)
	if err != nil {
		return err
	}
	if !maps.Equal(current, staged) {
		return fmt.Errorf("delegation skill changed during rollback: %s", target)
	}
	// Never recursively remove entries added after the check.
	for name := range staged {
		if err := os.Remove(filepath.Join(target, name)); err != nil {
			return err
		}
	}
	return os.Remove(target)
}
