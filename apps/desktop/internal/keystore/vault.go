package keystore

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/nsgo-dev/nsgo/core"
)

var ErrUnavailable = errors.New("system credential store unavailable")

// SecretStoreAvailable is advisory. A denied or locked backend can also
// report false. Only an operation returning ErrUnavailable confirms absence.
func SecretStoreAvailable(service string) bool {
	return shell.Secrets(service).Backend().Available
}

func secretError(err error) error {
	if errors.Is(err, core.ErrSecretsUnavailable) {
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
