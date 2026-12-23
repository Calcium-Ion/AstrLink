//go:build !darwin && !linux && !windows

package agents

func opensLinks(string) bool { return false }
