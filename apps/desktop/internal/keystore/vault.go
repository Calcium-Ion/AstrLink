package keystore

import (
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/nsgo-dev/nsgo/core"
)

var ErrUnavailable = errors.New("system credential store unavailable")

// SecretStoreAvailable is advisory. A denied or locked backend can also
// report false. Only an operation returning ErrUnavailable confirms absence.
func SecretStoreAvailable(service string) bool {
	return shell.Secrets(service).Backend().Available
}

// NSGo's Linux fallback returns plain errors from RetrieveSecret. Match the
// D-Bus error name itself, never a name quoted in an access denial's detail.
func portalUnavailable(message string) bool {
	detail, ok := strings.CutPrefix(message, "secret portal: RetrieveSecret: ")
	if !ok {
		return false
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(detail, "GDBus.Error:"), ":")
	switch name {
	case "org.freedesktop.DBus.Error.UnknownMethod",
		"org.freedesktop.DBus.Error.UnknownInterface",
		"org.freedesktop.DBus.Error.UnknownObject",
		"org.freedesktop.DBus.Error.ServiceUnknown",
		"org.freedesktop.DBus.Error.NameHasNoOwner":
		return true
	}
	return false
}

func secretError(err error) error {
	return secretErrorFor(runtime.GOOS, err)
}

func secretErrorFor(goos string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, core.ErrSecretsUnavailable) || (goos == "linux" && portalUnavailable(err.Error())) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

// systemVault keeps entries in the system credential store under one
// service: generic passwords of the login keychain on macOS.
type systemVault struct{ service string }

// SystemVault reuses the existing service and account names for binary secrets.
func SystemVault(service string) systemVault { return systemVault{service: service} }

func (v systemVault) Get(account string) ([]byte, error) {
	value, found, err := shell.Secrets(v.service).Get(account)
	if !found && err == nil {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, secretError(err)
	}
	return []byte(value), nil
}

func (v systemVault) Set(account string, value []byte) error {
	return secretError(shell.Secrets(v.service).Set(account, string(value)))
}

func (v systemVault) Delete(account string) error {
	return secretError(shell.Secrets(v.service).Delete(account))
}
