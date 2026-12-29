//go:build !darwin && !linux

package agentinput

func HasNativeSudo() bool { return false }

func sudoIdentity() (string, error) { return "", ErrProgram }
