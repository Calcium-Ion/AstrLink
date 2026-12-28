//go:build !darwin && !linux && !windows

package credentialbroker

func peerImage(int) string                 { return "" }
func peerPID(int) int                      { return 0 }
func processInfo(int) (string, int, int64) { return "", 0, 0 }
