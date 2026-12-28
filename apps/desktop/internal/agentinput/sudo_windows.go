package agentinput

import (
	"net"
	"os"

	"github.com/QuantumNous/astrlink/desktop/internal/localtls"
)

// A WSL interop callback is a Windows process. Its Windows parent is not
// sudo. Verify the client executable on this exact loopback connection in
// addition to the per-command ticket and pinned TLS channel.
func sudoPeer(conn net.Conn, _ int) bool {
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return false
	}
	pid := localtls.LocalClientPID(tcp.RemoteAddr().(*net.TCPAddr).AddrPort(), tcp.LocalAddr().(*net.TCPAddr).AddrPort())
	if pid <= 1 {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	me, err := os.Stat(exe)
	if err != nil {
		return false
	}
	peer, err := os.Stat(localtls.ProcessImage(pid))
	return err == nil && os.SameFile(me, peer)
}
