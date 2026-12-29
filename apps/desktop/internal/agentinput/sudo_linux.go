package agentinput

import (
	"net"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func sudoPeer(conn net.Conn, parent int) bool {
	sock, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := sock.SyscallConn()
	if err != nil {
		return false
	}
	var peer *unix.Ucred
	if err = raw.Control(func(fd uintptr) {
		peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || peer == nil || int(peer.Uid) != os.Getuid() || peer.Pid <= 1 {
		return false
	}
	// Only the same helper directly launched by this sudo can collect input.
	root := "/proc/" + strconv.Itoa(int(peer.Pid))
	me, err := os.Stat("/proc/self/exe")
	if err != nil {
		return false
	}
	other, err := os.Stat(root + "/exe")
	if err != nil || !os.SameFile(me, other) {
		return false
	}
	stat, err := os.ReadFile(root + "/stat")
	end := strings.LastIndexByte(string(stat), ')')
	if err != nil || end < 0 {
		return false
	}
	cols := strings.Fields(string(stat[end+1:]))
	return len(cols) >= 2 && cols[1] == strconv.Itoa(parent)
}
