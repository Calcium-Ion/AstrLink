//go:build !darwin && !linux && !windows

package updates

import "errors"

func installPlatform(_, _, _, _ string) (bool, error) {
	return false, errors.New("unsupported update platform")
}
