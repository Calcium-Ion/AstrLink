package agentinput

import (
	"encoding/json/v2"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// PrepareTerminal resolves native commands in the invoking agent's environment.
// Send the resulting absolute path for review so that a desktop with another
// PATH or working directory cannot select a different receiver. A WSL command
// is resolved inside the verified distribution instead.
func (e *Envelope) PrepareTerminal(wsl bool) (*Request, error) {
	req, err := Parse(e.Request)
	if err != nil || req.Kind != Terminal {
		return nil, ErrInvalid
	}
	if wsl || req.IsSudo() {
		return req, nil
	}
	if strings.HasPrefix(filepath.ToSlash(req.Program), "//") {
		return nil, ErrProgram
	}
	entry, err := exec.LookPath(req.Program)
	if err != nil {
		return nil, ErrProgram
	}
	entry, err = filepath.Abs(entry)
	if err != nil || !localEntry(entry) || entry == sudoPath {
		return nil, ErrProgram
	}
	if req.Program == entry {
		return req, nil
	}
	var s spec
	if json.Unmarshal(e.Request, &s, json.RejectUnknownMembers(true)) != nil {
		return nil, ErrInvalid
	}
	s.Target.Program = entry
	e.Request, err = json.Marshal(s)
	if err != nil {
		return nil, ErrInvalid
	}
	return Parse(e.Request)
}

func localEntry(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && Visible(path, 512) &&
		!strings.HasPrefix(filepath.ToSlash(path), "//") &&
		(runtime.GOOS != "windows" || strings.EqualFold(filepath.Ext(path), ".exe"))
}

func terminalProgram(entry string) (*Program, error) {
	if !localEntry(entry) {
		return nil, ErrProgram
	}
	resolved, err := filepath.EvalSymlinks(entry)
	if err != nil || !localEntry(resolved) || resolved == sudoPath {
		return nil, ErrProgram
	}
	id, err := fingerprint(resolved, true)
	if err != nil {
		return nil, err
	}
	p := &Program{Path: resolved, identity: id}
	if entry != resolved {
		p.entry = entry
	}
	return p, nil
}
