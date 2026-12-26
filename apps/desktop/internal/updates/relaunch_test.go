package updates

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRelaunchArgs(t *testing.T) {
	args := []string{
		"--nsgo-launched-at-login", "--profile", "my profile", "-nsgo-launched-at-login",
		"--autostart", "--mygo-opened-at-login", "-psn_0_1234", "astrlink://open?token=old",
		"astrlink-isolated://settings", "ASTRLINK://open", "", "--autostart-delay=2",
		"astrlink:open", "ASTRLINK-ISOLATED:settings",
		"--arg=astrlink://example", "https://example.com", "astrlink-other://open", "file name",
	}
	original := slices.Clone(args)
	want := []string{"--profile", "my profile", "", "--autostart-delay=2", "--arg=astrlink://example", "https://example.com", "astrlink-other://open", "file name"}
	if got := relaunchArgs(args); !slices.Equal(got, want) || !slices.Equal(args, original) {
		t.Fatalf("relaunchArgs(%q) = %q, want %q", args, got, want)
	}
	if got := relaunchArgs([]string{"-psn_1", "astrlink://", "--autostart"}); len(got) != 0 {
		t.Fatalf("launch-only arguments retained: %q", got)
	}
}

func TestRelaunchEnvKeepsSessionSearchPaths(t *testing.T) {
	session := []string{"LD_LIBRARY_PATH=/opt/lib::/home/user/lib", "XDG_DATA_DIRS=/usr/share:/opt/share", "DISPLAY=:42"}
	for _, extra := range [][]string{nil, {"APPDIR="}, {"APPDIR=/mount"}} {
		if got := relaunchEnv(append(slices.Clone(session), extra...)); !slices.Equal(got, session) {
			t.Errorf("session with %q became %q", extra, got)
		}
	}
	env := []string{
		"LD_LIBRARY_PATH=/mount/lib:/opt/lib:/mount/../other:/mount-other/lib",
		"XDG_DATA_DIRS=/usr/share:/mount:/mount/usr/share:/usr/local/share",
		"APPDIR=/mount/", "APPIMAGE=/image", "ARGV0=./image", "OWD=/tmp",
		"GTK_PATH=gtk", "GIO_EXTRA_MODULES=gio", "GSETTINGS_SCHEMA_DIR=schemas", "WEBKIT_EXEC_PATH=webkit",
		"ASTRLINK_RUNTIME=runtime", "ASTRLINK_APPDIR=/mount",
		"OTHER=value=with=equals",
	}
	want := []string{"LD_LIBRARY_PATH=/opt/lib:/mount/../other:/mount-other/lib", "XDG_DATA_DIRS=/usr/share:/usr/local/share", "OTHER=value=with=equals"}
	if got := relaunchEnv(env); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLinuxRestartUsesNewLauncherWithOriginalSession(t *testing.T) {
	t.Setenv("LD_LIBRARY_PATH", "/private/lib:/session/lib")
	t.Setenv("XDG_DATA_DIRS", "/private/share:/session/share")
	t.Setenv("ASTRLINK_ORIGINAL_LIBS", "/session/lib")
	t.Setenv("ASTRLINK_ORIGINAL_DATA", "/session/share")
	for _, tc := range []struct {
		image string
		deb   bool
		want  string
	}{
		{"/app.AppImage", false, "/app.AppImage"},
		{"", true, debExecutable + "-launch"},
		{"", false, filepath.Join("/portable", "astrlink-launch")},
	} {
		t.Run(tc.want, func(t *testing.T) {
			var called bool
			m := Manager{appImage: tc.image, deb: tc.deb, cfg: Config{Platform: "linux", RelaunchAppImage: func(file string, args, env []string) {
				called = true
				if file != tc.want || !slices.Contains(env, "LD_LIBRARY_PATH=/session/lib") ||
					!slices.Contains(env, "XDG_DATA_DIRS=/session/share") ||
					slices.Contains(env, "ASTRLINK_ORIGINAL_LIBS=/session/lib") || slices.Contains(env, "ASTRLINK_ORIGINAL_DATA=/session/share") {
					t.Errorf("wrong restart file or environment for %s", file)
				}
			}}}
			m.restart(&archiveInstaller{target: "/portable"})
			if !called {
				t.Fatal("no clean relaunch")
			}
		})
	}
}

func TestAppImageRestartFiltersLaunchContext(t *testing.T) {
	original := os.Args
	t.Cleanup(func() { os.Args = original })
	os.Args = []string{"astrlink", "--autostart", "astrlink://open", "--keep"}
	t.Setenv("APPDIR", "/mount")
	t.Setenv("XDG_DATA_DIRS", "/mount/share:/usr/share")
	t.Setenv("LD_LIBRARY_PATH", "/opt/lib")
	called := false
	m := Manager{appImage: "/app", cfg: Config{RelaunchAppImage: func(file string, args, env []string) {
		called = true
		if file != "/app" || !slices.Equal(args, []string{"--keep"}) ||
			!slices.Contains(env, "XDG_DATA_DIRS=/usr/share") || !slices.Contains(env, "LD_LIBRARY_PATH=/opt/lib") {
			t.Errorf("unexpected AppImage restart for %q with %q or incorrect search paths", file, args)
		}
	}}}
	m.restart(nil)
	if !called {
		t.Fatal("AppImage restart missing")
	}
}

func TestDetachedArchiveQuitsWithoutRelaunching(t *testing.T) {
	quits := 0
	m := Manager{cfg: Config{
		Quit:     func() { quits++ },
		Relaunch: func() { t.Error("detached helper already restarts the app") },
	}}
	m.restart(&archiveInstaller{detached: true})
	if quits != 1 {
		t.Fatalf("got %d quit requests, want 1", quits)
	}
}

func TestRestartOutsideImage(t *testing.T) {
	if got := relaunchEnv([]string{"APPIMAGE=/app", "APPDIR=/mount", "LD_LIBRARY_PATH=/mount/lib", "HOME=/home/user", "DISPLAY=:0"}); !slices.Equal(got, []string{"HOME=/home/user", "DISPLAY=:0"}) {
		t.Fatal(got)
	}
	if restartAfterExit(filepath.Join(t.TempDir(), "gone"), nil) == nil {
		t.Fatal("missing executable accepted")
	}
}
