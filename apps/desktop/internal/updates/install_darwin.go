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

func installPlatform(work, dir, target, version string) (bool, error) {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false, fmt.Errorf("invalid application bundle")
	}
	requirement := `=anchor apple generic and identifier "com.astrlink.desktop" and certificate leaf[subject.OU] = "7XWQYGN832"`
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", "-R", requirement, dir).CombinedOutput(); err != nil {
		return false, fmt.Errorf("bundle identity: %w: %s", err, out)
	}
	out, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleShortVersionString", "raw", filepath.Join(dir, "Contents/Info.plist")).Output()
	if err != nil || strings.TrimSpace(string(out)) != version {
		return false, fmt.Errorf("unexpected bundle version %q", out)
	}
	args := []string{"-c", replaceBundle, "astrlink-update", strconv.Itoa(os.Getpid()), target, dir, work}
	cmd := exec.Command("/bin/sh", append(args, os.Args[1:]...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Dir = "/"
	err = detach(cmd)
	return err == nil, err
}

// Keep all paths and launch arguments out of the script text.
const replaceBundle = `pid=$1 target=$2 new=$3 work=$4
shift 4
while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
if /bin/mv "$target" "$work/backup"; then
  if /bin/mv "$new" "$target"; then
    if /usr/bin/open -n "$target" --args "$@"; then
      /bin/rm -rf "$work"
      exit 0
    fi
    /bin/mv "$target" "$new" || exit 1
  fi
  /bin/mv "$work/backup" "$target" || exit 1
fi
exec /usr/bin/open -n "$target" --args "$@"`
