package credentialbroker

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func peerImage(pid int) string {
	image, _ := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	return image
}

func peerPID(fd int) int {
	u, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || int(u.Uid) != os.Getuid() {
		return 0
	}
	return int(u.Pid)
}

func processInfo(pid int) (string, int, int64) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0, 0
	}
	return linuxProcessInfo(string(raw))
}
