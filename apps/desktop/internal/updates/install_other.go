//go:build !darwin && !linux && !windows

package updates

import "errors"

func preparePlatform(_, _, _, _ string) (commitUpdate, error) {
	return nil, errors.New("unsupported update platform")
}
