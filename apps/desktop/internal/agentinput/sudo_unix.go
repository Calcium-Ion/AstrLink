//go:build darwin || linux

package agentinput

import (
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func systemSudo() (unix.Stat_t, error) {
	// Some systems ship sudo as execute-only for normal users.
	// Pin that one system file by metadata, without relaxing Fingerprint.
	var sudo unix.Stat_t
	sudoFile, err := filepath.EvalSymlinks(sudoPath)
	if err != nil || filepath.Dir(sudoFile) != "/usr/bin" || unix.Lstat(sudoFile, &sudo) != nil || sudo.Uid != 0 || sudo.Mode&unix.S_IFMT != unix.S_IFREG ||
		sudo.Mode&unix.S_ISUID == 0 || sudo.Mode&0001 == 0 || sudo.Mode&0022 != 0 {
		return sudo, ErrProgram
	}
	return sudo, nil
}

func HasNativeSudo() bool {
	_, err := systemSudo()
	return err == nil
}

func sudoIdentity() (string, error) {
	sudo, err := systemSudo()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d:%d", sudo.Dev, sudo.Ino, sudo.Mtim.Nano()), nil
}
