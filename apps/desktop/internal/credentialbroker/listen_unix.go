//go:build !windows

package credentialbroker

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

func listenLocal(dir string, server *http.Server) (net.Listener, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return nil, errors.New("unsupported")
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.New("socket_failed")
	}
	// Keep this socket separate from the observer/control transport. Never
	// replace a symlink, a regular file or another live instance's listener.
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("socket_failed")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("socket_failed")
	}
	socket := filepath.Join(dir, "api.sock")
	if old, err := os.Lstat(socket); err == nil {
		if old.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("socket_failed")
		}
		conn, err := net.DialTimeout("unix", socket, time.Second)
		if err == nil {
			conn.Close()
			return nil, errors.New("socket_failed")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, errors.New("socket_failed")
		}
		if err := os.Remove(socket); err != nil {
			return nil, errors.New("socket_failed")
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, errors.New("socket_failed")
	}
	if os.Chmod(socket, 0600) != nil {
		listener.Close()
		return nil, errors.New("socket_failed")
	}
	server.ConnContext = peerContext
	return listener, nil
}

func peerContext(ctx context.Context, conn net.Conn) context.Context {
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return ctx
	}
	var pid int
	if err := raw.Control(func(fd uintptr) { pid = peerPID(int(fd)) }); err != nil {
		return ctx
	}
	if pid > 1 {
		ctx = context.WithValue(ctx, localUserKey{}, true)
		ctx = context.WithValue(ctx, terminalPIDKey{}, pid)
	}
	if owner, ok := agentAncestor(pid, processInfo); ok {
		return context.WithValue(ctx, peerKey{}, owner)
	}
	return ctx
}
