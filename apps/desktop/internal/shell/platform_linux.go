package shell

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ebitengine/purego"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/core/launcher"
)

func preferredLanguages() []string {
	v := cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG"))
	return strings.FieldsFunc(os.Getenv("LANGUAGE")+":"+v, func(r rune) bool { return r == ':' })
}

func region() string { return cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_MONETARY"), os.Getenv("LANG")) }

// RegisterLinks repairs portable installs, using the outer AppImage rather
// than the program inside its temporary mount.
func RegisterLinks() error {
	p := buildinfo.Current()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if image := os.Getenv("APPIMAGE"); filepath.IsAbs(image) {
		exe = image
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		data = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(data, "applications")
	name := p.NativeID + "-handler.desktop"
	mime := "x-scheme-handler/" + p.URLScheme
	if strings.ContainsAny(exe, "\n\r") {
		return fmt.Errorf("invalid desktop executable path")
	}
	quoted := strings.NewReplacer("\\", "\\\\\\\\", "\"", "\\\\\"", "$", "\\\\$", "`", "\\\\`", "%", "%%").Replace(exe)
	entry := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=%s\nNoDisplay=true\nExec=\"%s\" %%u\nMimeType=%s;\n", p.ProductName, quoted, mime)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(entry), 0644); err != nil {
		return err
	}
	cmd := exec.CommandContext(Context(), "xdg-mime", "default", name, mime)
	cmd.Env = launcher.ChildEnv()
	return cmd.Run()
}

func DecorationLayout() *string {
	cmd := exec.CommandContext(Context(), "gsettings", "get", "org.gnome.desktop.wm.preferences", "button-layout")
	cmd.Env = launcher.ChildEnv()
	b, err := cmd.Output()
	if err != nil {
		return nil
	}
	layout := strings.Trim(strings.TrimSpace(string(b)), "'")
	return &layout
}

func OnMain(fn func()) { fn() }

func (*Surface) WithNativeWindow(func(uintptr)) {}

// NSGo loads GTK globally. Do not present an automatic approval without
// the X11 no-focus hint, even when the window is positionable.
func hasInactiveHint() bool {
	_, err := purego.Dlsym(purego.RTLD_DEFAULT, "gdk_x11_surface_set_user_time")
	return err == nil
}
