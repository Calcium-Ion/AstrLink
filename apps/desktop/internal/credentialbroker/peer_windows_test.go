package credentialbroker

import (
	"net"
	"os"
	"testing"
)

func TestWindowsLoopbackOwner(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := net.Dial("tcp4", server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	accepted, err := server.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	from := accepted.RemoteAddr().(*net.TCPAddr).AddrPort()
	to := accepted.LocalAddr().(*net.TCPAddr).AddrPort()
	if pid := localClientPID(from, to); pid != os.Getpid() {
		t.Fatalf("client PID %d, want test process", pid)
	}
	if _, ok := windowsPeer(from, to); !ok {
		t.Fatal("current interactive user was not recognized")
	}
	if _, ok := windowsPeer(from, from); ok {
		t.Fatal("unrelated endpoint accepted")
	}
}
