package keystore

import (
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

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
		return nil, err
	}
	return []byte(value), nil
}

func (v systemVault) Set(account string, value []byte) error {
	return shell.Secrets(v.service).Set(account, string(value))
}

func (v systemVault) Delete(account string) error {
	return shell.Secrets(v.service).Delete(account)
}
