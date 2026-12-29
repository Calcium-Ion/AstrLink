package credentialbroker

import (
	"os"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

func peerImage(pid int) string {
	symbol, err := purego.Dlsym(purego.RTLD_DEFAULT, "proc_pidpath")
	if err != nil {
		return ""
	}
	var procPath func(int32, *byte, uint32) int32
	purego.RegisterFunc(&procPath, symbol)
	var buf [4096]byte
	if n := procPath(int32(pid), &buf[0], uint32(len(buf))); n > 0 && n < int32(len(buf)) {
		return unix.ByteSliceToString(buf[:])
	}
	return ""
}

func peerPID(fd int) int {
	u, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil || int(u.Uid) != os.Getuid() {
		return 0
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return 0
	}
	return pid
}

func processInfo(pid int) (string, int, int64) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(info.Proc.P_pid) != pid {
		return "", 0, 0
	}
	return unix.ByteSliceToString(info.Proc.P_comm[:]), int(info.Eproc.Ppid), info.Proc.P_starttime.Nano()
}
