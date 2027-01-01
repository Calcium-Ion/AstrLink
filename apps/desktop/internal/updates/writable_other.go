//go:build !darwin

package updates

import "os"

func writable(dir string) bool {
	probe, err := os.MkdirTemp(dir, ".astrlink-update-")
	if err != nil {
		return false
	}
	return os.Remove(probe) == nil
}
