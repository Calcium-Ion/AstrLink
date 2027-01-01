package keystore

import (
	"errors"
	"fmt"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
)

func TestSecretErrorUnavailable(t *testing.T) {
	for _, err := range []error{
		core.ErrSecretsUnavailable,
		fmt.Errorf("wrapped: %w", core.ErrSecretsUnavailable),
	} {
		if got := secretError(err); !errors.Is(got, ErrUnavailable) || !errors.Is(got, err) {
			t.Errorf("lost unavailable error or cause for %v: %v", err, got)
		}
	}
}

func TestSecretErrorPortalLinuxOnly(t *testing.T) {
	for _, err := range []error{
		errors.New("secret portal: RetrieveSecret: GDBus.Error:org.freedesktop.DBus.Error.UnknownMethod: No such interface “org.freedesktop.portal.Secret” on object at path /org/freedesktop/portal/desktop"),
		errors.New("secret portal: RetrieveSecret: GDBus.Error:org.freedesktop.DBus.Error.UnknownInterface: missing interface"),
		errors.New("secret portal: RetrieveSecret: GDBus.Error:org.freedesktop.DBus.Error.UnknownObject: missing object"),
		errors.New("secret portal: RetrieveSecret: GDBus.Error:org.freedesktop.DBus.Error.ServiceUnknown: missing service"),
		errors.New("secret portal: RetrieveSecret: org.freedesktop.DBus.Error.NameHasNoOwner"),
	} {
		if got := secretErrorFor("linux", err); !errors.Is(got, ErrUnavailable) || !errors.Is(got, err) {
			t.Errorf("lost unavailable error or cause for %v: %v", err, got)
		}
		for _, goos := range []string{"darwin", "windows"} {
			if got := secretErrorFor(goos, err); got != err {
				t.Errorf("%s changed portal error %v to %v", goos, err, got)
			}
		}
	}
}

func TestSecretErrorPreservesBackendFailures(t *testing.T) {
	for _, err := range []error{
		nil, ErrNotFound, errors.New("locked"), errors.New("permission denied"),
		errors.New("secret service: the user dismissed the prompt"),
		errors.New("secret service: the prompt went unanswered"),
		errors.New("secret portal: RetrieveSecret response code 1"),
		errors.New("secret portal: RetrieveSecret response code 2"),
		errors.New("secret portal: RetrieveSecret response code 20"),
		errors.New("secret portal: RetrieveSecret: GDBus.Error:org.freedesktop.DBus.Error.AccessDenied: org.freedesktop.DBus.Error.UnknownMethod"),
		errors.New("secret portal: RetrieveSecret: permission denied"),
		errors.New("secret portal: RetrieveSecret: GDBus.Error:org.freedesktop.DBus.Error.NoReply: timed out"),
		errors.New("secret service: org.freedesktop.DBus.Error.UnknownMethod"),
		errors.New("secret portal: timed out waiting for the secret"),
	} {
		if got := secretErrorFor("linux", err); got != err || errors.Is(got, ErrUnavailable) {
			t.Errorf("changed backend result %v to %v", err, got)
		}
	}
}
