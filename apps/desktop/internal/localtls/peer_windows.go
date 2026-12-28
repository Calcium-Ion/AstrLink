package localtls

import (
	"encoding/binary"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

func ProcessImage(pid int) string {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(process)
	var image [4096]uint16
	n := uint32(len(image))
	if windows.QueryFullProcessImageName(process, 0, &image[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(image[:n])
}

var tcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// Match only the established client half of this exact IPv4 loopback connection.
// MIB_TCPROW_OWNER_PID has six DWORDs. The port occupies the first two
// bytes of its DWORD in network byte order.
func LocalClientPID(client, server netip.AddrPort) int {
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
