//go:build !windows

package clientupdates

func finalPath(string) (string, bool) { return "", false }
