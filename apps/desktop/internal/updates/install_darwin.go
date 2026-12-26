package updates

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func preparePlatform(work, dir, target, version string) (commitUpdate, error) {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("invalid application bundle")
	}
	if err := verifyBundleSignatures(dir, func(args ...string) ([]byte, error) {
		return exec.Command("/usr/bin/codesign", args...).CombinedOutput()
	}); err != nil {
		return nil, err
	}
	out, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleShortVersionString", "raw", filepath.Join(dir, "Contents/Info.plist")).Output()
	if err != nil || strings.TrimSpace(string(out)) != version {
		return nil, fmt.Errorf("unexpected bundle version %q", out)
	}
	return func() (bool, error) {
		args := []string{"-c", replaceBundle, "astrlink-update", strconv.Itoa(os.Getpid()), target, dir, work}
		cmd := exec.Command("/bin/sh", append(args, relaunchArgs(os.Args[1:])...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		cmd.Dir = "/"
		err := detach(cmd)
		return err == nil, err
	}, nil
}

// Keep all paths and launch arguments out of the script text.
// The previous process has already exited, so open without -n lets Launch
// Services reuse the app's existing Dock tile rather than opening a second one.
const replaceBundle = `pid=$1 target=$2 new=$3 work=$4
shift 4
launch() {
  if [ "$#" -gt 0 ]; then
    /usr/bin/open "$target" --args "$@"
  else
    /usr/bin/open "$target"
  fi
}
while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
if /bin/mv "$target" "$work/backup"; then
  if /bin/mv "$new" "$target"; then
    if launch "$@"; then
      /bin/rm -rf "$work"
      exit 0
    fi
    /bin/mv "$target" "$new" || exit 1
  fi
  /bin/mv "$work/backup" "$target" || exit 1
fi
launch "$@"`
