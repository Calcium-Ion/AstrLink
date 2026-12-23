package core

import (
	"os"
	"slices"
	"testing"
)

func TestCoreAndWorkersInheritSessionPaths(t *testing.T) {
	t.Setenv("LD_LIBRARY_PATH", "/bundle/lib:/session/lib")
	t.Setenv("XDG_DATA_DIRS", "/bundle/share:/session/share")
	t.Setenv("ASTRLINK_ORIGINAL_LIBS", "/session/lib")
	t.Setenv("ASTRLINK_ORIGINAL_DATA", "/session/share")
	t.Setenv("APPDIR", "/bundle")
	t.Setenv("GSETTINGS_SCHEMA_DIR", "/bundle/schemas")
	before := os.Environ()
	// The second shell stands in for a worker spawned by Core.
	const probe = `
test "$LD_LIBRARY_PATH" = /session/lib &&
test "$XDG_DATA_DIRS" = /session/share &&
test "$ASTRLINK_ONNX_RUNTIME_PATH" = /worker/runtime &&
test -z "${APPDIR+x}${GSETTINGS_SCHEMA_DIR+x}${ASTRLINK_ORIGINAL_LIBS+x}${ASTRLINK_ORIGINAL_DATA+x}" &&
/bin/sh -c 'test "$LD_LIBRARY_PATH" = /session/lib && test "$XDG_DATA_DIRS" = /session/share' &&
echo clean`
	_, events, err := spawnProcess(spawnSpec{
		binary: "/bin/sh", args: []string{"-c", probe},
		env: []string{linuxONNXRuntimePathEnv + "=/worker/runtime"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var clean bool
	for event := range events {
		if event.kind == processStdout && event.text == "clean" {
			clean = true
		}
	}
	if !clean || !slices.Equal(before, os.Environ()) {
		t.Fatal("Core did not isolate its child environment from the desktop")
	}
}
