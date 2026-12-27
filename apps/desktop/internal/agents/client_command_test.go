package agents

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestClientDetectedByCommand(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for client, command := range map[string]string{"t3_code": "t3", "lody": "lody", "paseo": "paseo"} {
		if runtime.GOOS == "windows" {
			command += ".exe"
		}
		path := filepath.Join(bin, command)
		if err := os.WriteFile(path, []byte("not executed"), 0700); err != nil {
			t.Fatal(err)
		}
		if got := clientExecutable(client); got != path || !ClientDetected(client) {
			t.Errorf("%s: executable = %q, want %q", client, got, path)
		}
	}
}
