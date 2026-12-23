package launcher

import (
	"os"
	"slices"
	"testing"
)

func TestOnlyDesktopOwnsDevShutdownPipe(t *testing.T) {
	t.Setenv("ASTRLINK_DEV_SHUTDOWN_STDIN", "1")
	if slices.Contains(ChildEnv(), "ASTRLINK_DEV_SHUTDOWN_STDIN=1") || os.Getenv("ASTRLINK_DEV_SHUTDOWN_STDIN") != "1" {
		t.Fatal("shutdown pipe marker leaked to a child or was removed from the desktop")
	}
}

func TestSanitizeChildEnvRestoresSession(t *testing.T) {
	env := []string{
		"LD_LIBRARY_PATH=/bundle/lib:/usr/lib", "ASTRLINK_ORIGINAL_DATA=/session/share=a:/usr/share",
		"XDG_DATA_DIRS=/bundle/share:/usr/share", "ASTRLINK_ORIGINAL_LIBS=/session/lib::/other",
		"APPDIR=/bundle", "APPIMAGE=/image", "ASTRLINK_ORIGINAL_EXTRA=old",
		"GTK_PATH=gtk", "GIO_EXTRA_MODULES=gio", "GSETTINGS_SCHEMA_DIR=schemas", "WEBKIT_EXEC_PATH=webkit",
		"ASTRLINK_DEV_SHUTDOWN_STDIN=1", "KEEP=value=with=equals",
	}
	input := slices.Clone(env)
	want := []string{"KEEP=value=with=equals", "LD_LIBRARY_PATH=/session/lib::/other", "XDG_DATA_DIRS=/session/share=a:/usr/share"}
	if got := SanitizeChildEnv(env); !slices.Equal(got, want) || !slices.Equal(input, env) {
		t.Fatalf("child environment = %q, desktop = %q", got, env)
	}
}

func TestSanitizeChildEnvDistinguishesEmptyFromMissingBackups(t *testing.T) {
	session := []string{"DISPLAY=:1", "GTK_PATH=/user/gtk", "XDG_DATA_DIRS=/user/share"}
	if got := SanitizeChildEnv(session); !slices.Equal(got, session) {
		t.Fatalf("changed unbundled session: %q", got)
	}
	env := append(slices.Clone(session), "ASTRLINK_ORIGINAL_LIBS=", "LD_LIBRARY_PATH=/bundle/lib")
	if got := SanitizeChildEnv(env); !slices.Equal(got, []string{"DISPLAY=:1", "XDG_DATA_DIRS=/user/share"}) {
		t.Fatalf("empty library backup or absent data backup: %q", got)
	}
	env = append(env, "ASTRLINK_ORIGINAL_DATA=")
	if got := SanitizeChildEnv(env); !slices.Equal(got, []string{"DISPLAY=:1"}) {
		t.Fatalf("empty backups: %q", got)
	}
}
