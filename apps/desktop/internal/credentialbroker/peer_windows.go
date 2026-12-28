package credentialbroker

import (
	"encoding/binary"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func listenLocal(dir string, server *http.Server) (net.Listener, error) {
	return listenLoopback(dir, server, windowsPeer)
}

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// Match only the established client half of this exact IPv4 loopback connection.
// MIB_TCPROW_OWNER_PID has six DWORDs. The port occupies the first two
// bytes of its DWORD in network byte order.
func localClientPID(client, server netip.AddrPort) int {
	const (
		connectionsWithPID = 4
		established        = 5
		rowSize            = 24
	)
	size := uint32(4096)
	for attempt := 0; attempt < 4 && size <= 16<<20; attempt++ {
		buf := make([]byte, size)
		rc, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, connectionsWithPID, 0)
		if rc == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if rc != 0 || len(buf) < 4 {
			return 0
		}
		count := int(binary.LittleEndian.Uint32(buf))
		if count < 0 || count > (len(buf)-4)/rowSize {
			return 0
		}
		for i := 0; i < count; i++ {
			row := buf[4+i*rowSize:][:rowSize]
			if binary.LittleEndian.Uint32(row) == established &&
				netip.AddrFrom4([4]byte(row[4:8])) == client.Addr() && binary.BigEndian.Uint16(row[8:]) == client.Port() &&
				netip.AddrFrom4([4]byte(row[12:16])) == server.Addr() && binary.BigEndian.Uint16(row[16:]) == server.Port() {
				return int(binary.LittleEndian.Uint32(row[20:]))
			}
		}
		return 0
	}
	return 0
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
