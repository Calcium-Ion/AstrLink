//go:build unix

package clients

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Dim binds the socket inside a private, user-owned directory. Do not send
// credentials to symlinks, shared directories or a foreign user's socket.
func dimAgentDial(dir string) (dimAgentStream, error) {
	path := filepath.Join(dir, "daemon.sock")
	sock, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || sock.Mode()&os.ModeSocket == 0 || !dimAgentOwnedFile(sock) {
		return nil, errDimAgentDaemon
	}
	parent, err := os.Lstat(dir)
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&0077 != 0 || !dimAgentOwnedFile(parent) {
		return nil, errDimAgentDaemon
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errDimAgentDaemon
	}
	return conn, nil
}

func dimAgentOwnedFile(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

func dimAgentLock(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
