package credentialbroker

import (
	"strconv"
	"strings"
)

// Linux and the Windows desktop's WSL adapter use the same process fields.
func linuxProcessInfo(line string) (string, int, int64) {
	// The command name can contain both whitespace and parentheses. The
	// remaining fields start at field 3 (state), with ppid at 4 and starttime at 22.
	begin, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if begin < 0 || end <= begin {
		return "", 0, 0
	}
	fields := strings.Fields(line[end+1:])
	if len(fields) < 20 {
		return "", 0, 0
	}
	parent, _ := strconv.Atoi(fields[1])
	start, _ := strconv.ParseInt(fields[19], 10, 64)
	return line[begin+1 : end], parent, start
}
