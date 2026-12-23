//go:build !darwin

package main

import "errors"

// dmgFileOf needs macOS, where disk images are built.
func dmgFileOf(mnt, rel string) (*dmgFile, error) {
	return nil, errors.New("disk image backgrounds need macOS")
}
