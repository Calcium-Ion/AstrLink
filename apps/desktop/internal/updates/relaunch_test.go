package updates

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestRestartOutsideImage(t *testing.T) {
	if got := relaunchEnv([]string{"APPIMAGE=/app", "APPDIR=/mount", "LD_LIBRARY_PATH=/mount/lib", "HOME=/home/user", "DISPLAY=:0"}); !slices.Equal(got, []string{"HOME=/home/user", "DISPLAY=:0"}) {
		t.Fatal(got)
	}
	if restartAfterExit(filepath.Join(t.TempDir(), "gone"), nil) == nil {
		t.Fatal("missing executable accepted")
	}
}
