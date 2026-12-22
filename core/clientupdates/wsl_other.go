//go:build !windows

package clientupdates

import "errors"

func wslDistributions() []wslDistribution { return nil }

func wslLauncher() (string, error) { return "", errors.New("WSL needs Windows") }
