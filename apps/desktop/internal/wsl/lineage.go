package wsl

import "regexp"

var decimalID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// LineageCommand builds the fixed argv run through WSL interop. The only
// request-specific parts are the numeric shell PID and pipe inode.
func LineageCommand(pid, pipe string) []string {
	if !decimalID.MatchString(pid) || !decimalID.MatchString(pipe) {
		return nil
	}
	return []string{"/bin/sh", "-c", lineageScript, "peer", pid, pipe}
}

// Check the live pipe endpoint held by the helper, then return the Linux
// boot ID and process metadata. Do not read the pipe, argv or environment.
// The script is constant. Both positional arguments must be decimal.
const lineageScript = `
set -eu
p=$1
test "$(readlink "/proc/$p/fd/0")" = "pipe:[$2]" || exit 1
cat /proc/sys/kernel/random/boot_id
uid=$(id -u)
n=0
while [ "$p" -gt 1 ] && [ "$n" -lt 12 ]; do
  [ "$(stat -c %u "/proc/$p")" = "$uid" ] || break
  IFS= read -r line <"/proc/$p/stat" || break
  printf '%s\n' "$line"
  tail=${line##*) }
  tail=${tail#* }
  p=${tail%% *}
  case "$p" in ''|*[!0-9]*) break;; esac
  n=$((n+1))
done
`
