package shell

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
)

func preferredLanguages() []string {
	langs, _ := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	return langs
}

func region() string {
	var buf [85]uint16
	n, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultLocaleName").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:])
}

func RegisterLinks() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	p := buildinfo.Current()
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+p.URLScheme, registry.SET_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	if err = key.SetStringValue("", "URL:"+p.ProductName); err != nil {
		return err
	}
	if err = key.SetStringValue("URL Protocol", ""); err != nil {
		return err
	}
	command, _, err := registry.CreateKey(key, `shell\open\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer command.Close()
	return command.SetStringValue("", `"`+exe+`" "%1"`)
}

func OnMain(fn func()) { fn() }

func (*Surface) WithNativeWindow(func(uintptr)) {}

func DecorationLayout() *string { return nil }

func hasInactiveHint() bool { return true }
