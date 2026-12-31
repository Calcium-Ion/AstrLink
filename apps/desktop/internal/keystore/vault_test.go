package keystore

import (
	"errors"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestSecretErrorUnavailable(t *testing.T) {
	if err := secretError(core.ErrSecretsUnavailable); !errors.Is(err, ErrUnavailable) || !errors.Is(err, core.ErrSecretsUnavailable) {
		t.Fatal("lost unavailable error", err)
	}
	for _, err := range []error{nil, ErrNotFound, errors.New("locked")} {
		if secretError(err) != err {
			t.Fatal("changed backend result")
		}
	}
}
