package updates

import (
	"path/filepath"
	"slices"
	"testing"
)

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
