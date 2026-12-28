package credentialbroker

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/QuantumNous/astrlink/desktop/internal/localtls"
)

func listenLocal(dir string, server *http.Server) (net.Listener, error) {
	next := server.Handler
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI == terminalPath {
			client, _ := netip.ParseAddrPort(r.RemoteAddr)
			serverAddr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
			if ok {
				r = r.WithContext(context.WithValue(r.Context(), terminalPIDKey{}, localClientPID(client, serverAddr.AddrPort())))
			}
		}
		next.ServeHTTP(w, r)
	})
	return listenLoopback(dir, server, windowsPeer)
}

func peerImage(pid int) string { return localtls.ProcessImage(pid) }
func localClientPID(client, server netip.AddrPort) int {
	return localtls.LocalClientPID(client, server)
}

func windowsPeer(client, server netip.AddrPort) (processIdentity, bool) {
	pid := localClientPID(client, server)
	if pid <= 1 {
		return processIdentity{}, false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return processIdentity{}, false
	}
	var session uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) != nil {
		return processIdentity{}, false
	}
	var childStarted int64
	info := func(id int) (string, int, int64) {
		var otherSession uint32
		if windows.ProcessIdToSessionId(uint32(id), &otherSession) != nil || otherSession != session {
			return "", 0, 0
		}
		process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(id))
		if err != nil {
			return "", 0, 0
		}
		defer windows.CloseHandle(process)
		var token windows.Token
		if windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token) != nil {
			return "", 0, 0
		}
		defer token.Close()
		owner, err := token.GetTokenUser()
		if err != nil || !owner.User.Sid.Equals(user.User.Sid) {
			return "", 0, 0
		}
		var created, exited, kernel, cpu windows.Filetime
		if windows.GetProcessTimes(process, &created, &exited, &kernel, &cpu) != nil {
			return "", 0, 0
		}
		started := created.Nanoseconds()
		if childStarted != 0 && started > childStarted {
			return "", 0, 0
		}
		childStarted = started
		var basic windows.PROCESS_BASIC_INFORMATION
		if windows.NtQueryInformationProcess(process, windows.ProcessBasicInformation, unsafe.Pointer(&basic), uint32(unsafe.Sizeof(basic)), nil) != nil {
			return "", 0, 0
		}
		var image [1024]uint16
		size := uint32(len(image))
		if windows.QueryFullProcessImageName(process, 0, &image[0], &size) != nil {
			return "", 0, 0
		}
		name := strings.ToLower(filepath.Base(windows.UTF16ToString(image[:size])))
		return strings.TrimSuffix(name, ".exe"), int(basic.InheritedFromUniqueProcessId), started
	}
	agent, _ := agentAncestor(pid, info)
	// An unrecognized agent from this user can still request one-time consent.
	return agent, childStarted > 0
}
