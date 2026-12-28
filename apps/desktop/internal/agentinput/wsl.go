package agentinput

import (
	"context"
	"encoding/hex"
	"os/exec"
	"path"
	"strings"
	"time"
)

// The inspected path is a positional argument, never part of shell code.
// The desktop only launches installed binaries. Terminal commands may also
// name an executable file in the particular distribution.
const wslProbe = `
set -eu
PATH=/usr/bin:/bin:/usr/local/bin
export PATH
cat /proc/sys/kernel/random/boot_id
case "$1" in
 /*) [ "$2" = terminal ]; p=$1 ;;
 *)
  for dir in /usr/bin /bin /usr/local/bin; do
   p="$dir/$1"
   if [ -f "$p" ] && [ -x "$p" ]; then break; fi
  done ;;
esac
[ -f "$p" ] && [ -x "$p" ] || exit 1
[ ! -u "$p" ]
[ ! -g "$p" ]
if [ "$2" = process ]; then
 actual=$(readlink -f "$p")
 case "$actual" in /bin/*|/usr/bin/*|/usr/local/bin/*) ;; *) exit 1 ;; esac
fi
[ "$(stat -Lc %s "$p")" -le 268435456 ]
case "$(stat -Lc %a "$p")" in *[2367]) exit 1 ;; esac
case "$(od -An -N4 -tx1 "$p" | tr -d ' ')" in
 7f454c46) ;;
 2321*) [ "$2" = terminal ] ;;
 *) exit 1 ;;
esac
printf '%s\n' "$p"
sha256sum < "$p"
`

func (r Runtime) wslArgs(program string) []string {
	return []string{"--distribution", r.Distribution, "--cd", "/", "--exec", program}
}

func (r Runtime) resolveWSL(ctx context.Context, name string, terminal bool) (*Program, error) {
	mode := Process
	if terminal {
		mode = Terminal
		if path.Clean(name) != name || !path.IsAbs(name) && strings.Contains(name, "/") {
			return nil, ErrProgram
		}
	}
	lines, err := r.probeWSL(ctx, wslProbe, name, mode)
	if err != nil {
		return nil, err
	}
	entry := lines[1]
	if path.IsAbs(name) {
		if entry != name {
			return nil, ErrProgram
		}
	} else if entry != "/usr/bin/"+name && entry != "/bin/"+name && entry != "/usr/local/bin/"+name {
		return nil, ErrProgram
	}
	return &Program{Path: entry, runtime: r, identity: lines[2]}, nil
}

// This is a read-only probe in the already verified distribution. No sudo
// invocation, shell expansion of argument text, or password is involved.
const wslSudoProbe = `
set -eu
PATH=/usr/bin:/bin:/usr/sbin:/sbin
export PATH
cat /proc/sys/kernel/random/boot_id
sudo_file=$(readlink -f /usr/bin/sudo)
case "$sudo_file" in /usr/bin/*) ;; *) exit 1 ;; esac
[ -f "$sudo_file" ] && [ -x "$sudo_file" ] && [ -u "$sudo_file" ] || exit 1
[ "$(stat -Lc %u "$sudo_file")" = 0 ] || exit 1
case "$(stat -Lc %a "$sudo_file")" in 4?[0154][15]) ;; *) exit 1 ;; esac
printf '%s\n' /usr/bin/sudo
meta=$(stat -Lc '%d:%i:%Y' "$sudo_file")
printf '%s\n' "$meta" | sha256sum
`

func (r Runtime) resolveWSLSudo(ctx context.Context) (*Program, error) {
	lines, err := r.probeWSL(ctx, wslSudoProbe)
	if err != nil || lines[1] != sudoPath {
		return nil, ErrProgram
	}
	return &Program{Path: sudoPath, runtime: r, identity: lines[2]}, nil
}

func (r Runtime) probeWSL(ctx context.Context, script string, params ...string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := append(r.wslArgs("/bin/sh"), "-c", script, "probe")
	args = append(args, params...)
	cmd := exec.CommandContext(ctx, r.WSL, args...)
	configure(cmd)
	var output outputBuffer
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil || output.overflow {
		return nil, ErrProgram
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(output.data.String(), "\r\n", "\n")), "\n")
	if len(lines) != 3 || lines[0] != r.BootID {
		return nil, ErrProgram
	}
	hash, _, _ := strings.Cut(lines[2], " ")
	if _, err := hex.DecodeString(hash); err != nil || len(hash) != 64 {
		return nil, ErrProgram
	}
	lines[2] = hash
	return lines, nil
}
