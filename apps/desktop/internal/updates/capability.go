package updates

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/realpath"
	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
)

type InstallMode string

const (
	Unattended        InstallMode = "unattended"
	LocalAuthRequired InstallMode = "local_auth_required"
	ManualOnly        InstallMode = "manual_only"
)

// InstallCapability is separate from InstallSupported. A manual install
// through pkexec is supported but never eligible for unattended shutdown.
type InstallCapability struct {
	Mode   InstallMode `json:"mode"`
	Reason string      `json:"reason"`
}

func (m *Manager) capability() InstallCapability {
	switch {
	case m.cfg.Development:
		return InstallCapability{ManualOnly, "development"}
	case m.key == nil:
		return InstallCapability{ManualOnly, "missing_signing_key"}
	case m.cfg.ProbeInstall != nil:
		return m.cfg.ProbeInstall()
	case detectContainer():
		return InstallCapability{ManualOnly, "container"}
	case m.deb:
		if !debInstallSupported() {
			return InstallCapability{ManualOnly, "pkexec_missing"}
		}
		return InstallCapability{LocalAuthRequired, "debian_package"}
	}
	if m.appImage != "" {
		if current, ok := appImageFile(); !ok || current != m.appImage {
			return InstallCapability{ManualOnly, "unsupported_layout"}
		}
	}
	return probeExecutable(m.appImage)
}

func probeExecutable(image string) InstallCapability {
	exe, err := os.Executable()
	if err == nil {
		exe, err = realpath.Resolve(exe)
	}
	if err != nil {
		return InstallCapability{ManualOnly, "unsupported_layout"}
	}
	return probeLayout(runtime.GOOS, exe, image, false, writable)
}

var detectContainer = inContainer

func inContainer() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if os.Getenv("container") != "" || os.Getenv("FLATPAK_ID") != "" || os.Getenv("SNAP") != "" {
		return true
	}
	for _, path := range []string{"/.dockerenv", "/run/.containerenv", "/.flatpak-info", "/run/systemd/container"} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func probeLayout(goos, exe, image string, container bool, canWrite func(string) bool) InstallCapability {
	unsupported := InstallCapability{ManualOnly, "unsupported_layout"}
	readOnly := InstallCapability{LocalAuthRequired, "install_not_writable"}
	if container {
		return InstallCapability{ManualOnly, "container"}
	}
	if goos == "linux" && image != "" {
		if !canWrite(filepath.Dir(image)) {
			return readOnly
		}
		return InstallCapability{Unattended, "appimage"}
	}
	if goos == "linux" && os.Getenv("APPIMAGE") != "" {
		return unsupported
	}
	dir := filepath.Dir(exe)
	switch goos {
	case "darwin":
		if filepath.Base(dir) != "MacOS" || filepath.Base(filepath.Dir(dir)) != "Contents" {
			return unsupported
		}
		dir = filepath.Dir(filepath.Dir(dir))
		if !strings.HasSuffix(dir, ".app") {
			return unsupported
		}
		if !canWrite(dir) || !canWrite(filepath.Dir(dir)) {
			return readOnly
		}
		return InstallCapability{Unattended, "app_bundle"}
	case "windows", "linux":
		// The archive installer stages beside the install directory and
		// swaps only entries owned by this installation.
		list := filepath.Join(dir, updatearchive.FileList)
		if info, err := os.Lstat(list); err != nil || !info.Mode().IsRegular() {
			return unsupported
		}
		files, err := os.ReadFile(list)
		if err != nil || !containsEntry(goos, updatearchive.ParseFileList(files), filepath.Base(exe)) {
			return unsupported
		}
		if !canWrite(dir) || !canWrite(filepath.Dir(dir)) {
			return readOnly
		}
		return InstallCapability{Unattended, "user_directory"}
	default:
		return unsupported
	}
}
