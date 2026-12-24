// Package agentskills supplies the same portable skills to the desktop,
// the command-line launcher and the web console. Debug access is desktop-only.
package agentskills

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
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
	if statErr == nil {
		if err := reuseDelegate(target, stage, policy); err != nil {
			return "", err
		}
	} else if err = os.Rename(stage, target); err != nil {
		return "", err
	}
	if instructions != "" {
		if err := installCodexDelegateHint(instructions, installName, profile); err != nil {
			return "", err
		}
	}
	return target, nil
}
