package clients

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Dim hashes Rust's canonical (verbatim) home path. As in dim-client,
// authenticate the pipe owner before sending any credentials.
func dimAgentDial(dir string) (dimAgentStream, error) {
	if strings.HasPrefix(dir, `\\`) {
		// A WSL socket cannot be used as a local Windows named pipe.
		if _, err := os.Lstat(filepath.Join(dir, "daemon.sock")); !errors.Is(err, os.ErrNotExist) {
			return nil, errDimAgentDaemon
		}
		return nil, nil
	}
	digest := sha256.Sum256([]byte(`dimcode:\\?\` + dir))
	name := fmt.Sprintf(`\\.\pipe\dim-rust-%x`, digest[:16])
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, errDimAgentDaemon
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED|windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil, nil
	}
	if err != nil {
		return nil, errDimAgentDaemon
	}
	if !dimAgentOwnPipe(handle) {
		windows.CloseHandle(handle)
		return nil, errDimAgentDaemon
	}
	return os.NewFile(uintptr(handle), name), nil
}

func dimAgentOwnPipe(handle windows.Handle) bool {
	sd, err := windows.GetSecurityInfo(handle, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && owner.Equals(user.User.Sid)
}

func dimAgentLock(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
