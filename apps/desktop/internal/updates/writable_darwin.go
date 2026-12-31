package updates

import "golang.org/x/sys/unix"

// Never stage a write inside a signed application bundle during preflight.
func writable(dir string) bool { return unix.Access(dir, unix.W_OK) == nil }
