package agentinput

import (
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// For a local sudo callback, check the parent of the kernel-identified
// connecting process as well as the one-shot AskPass handshake.
func sudoPeer(conn net.Conn, parent int) bool {
	sock, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := sock.SyscallConn()
	if err != nil {
		return false
	}
	var pid int
	if err := raw.Control(func(fd uintptr) {
		pid, _ = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	}); err != nil || pid <= 1 {
		return false
	}
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	return err == nil && int(info.Proc.P_pid) == pid && int(info.Eproc.Ppid) == parent && int(info.Eproc.Ucred.Uid) == os.Getuid()
}
