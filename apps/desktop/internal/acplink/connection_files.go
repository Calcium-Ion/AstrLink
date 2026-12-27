package acplink

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

type configEntry struct {
	path   string
	parent string
	key    string
	value  map[string]any
}

func clientHome(home, env, folder string) string {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(home, folder)
}

func (c connection) fileEntry() (configEntry, error) {
	r := c.request
	e := configEntry{key: c.name(), parent: "mcpServers"}
	args := make([]any, 0)
	for _, arg := range c.args() {
		args = append(args, arg)
	}
	e.value = map[string]any{"command": c.launcher.Path, "args": args}
	label := c.roleName + " · AstrLink"
	if c.launcher.Instance == "dev" {
		label += " Dev"
	}
	if r.Client == "t3_code" {
		e.path = filepath.Join(clientHome(c.home, "T3CODE_HOME", ".t3"), "userdata", "settings.json")
		if r.Mode == "acp" {
			e.parent = "providerInstances"
			e.value = map[string]any{"driver": "acpRegistry", "displayName": label, "enabled": true, "config": map[string]any{"source": "local", "commandPath": c.launcher.Path, "commandArgs": args}}
		}
		return e, nil
	}
	if r.Mode == "acp" {
		e.path = filepath.Join(clientHome(c.home, "PASEO_HOME", ".paseo"), "config.json")
		e.parent = "agents.providers"
		e.value = map[string]any{"extends": "acp", "label": label, "command": append([]any{c.launcher.Path}, args...)}
		return e, nil
	}
	if info, err := os.Stat(r.Project); err != nil || !info.IsDir() {
		return e, errors.New("Paseo project directory unavailable")
	}
	if r.Provider == "codex" {
		e.path = filepath.Join(r.Project, ".codex", "config.toml")
		e.parent = "mcp_servers"
		// Choosing the home folder would edit every Codex project.
		global := clientHome(c.home, "CODEX_HOME", ".codex")
		if filepath.Dir(e.path) == global {
			return e, errors.New("select a project folder, not the global Codex configuration")
		}
		if projectInfo, err := os.Stat(filepath.Dir(e.path)); err == nil {
			if globalInfo, err := os.Stat(global); err == nil && os.SameFile(globalInfo, projectInfo) {
				return e, errors.New("project resolves to the global Codex configuration")
			}
		}
	} else {
		e.path = filepath.Join(r.Project, ".mcp.json")
		e.value["type"] = "stdio"
	}
	// Project settings are inside a checkout. Do not follow redirects into
	// a global config or outside of the project the operator just chose.
	for path := e.path; path != filepath.Clean(r.Project); path = filepath.Dir(path) {
		if path == filepath.Dir(path) {
			return e, errors.New("invalid project directory")
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || path == e.path && !info.Mode().IsRegular() {
			return e, errors.New("invalid or linked project settings path")
		}
	}
	return e, nil
}

// update parses a single managed slot. The caller checks its exact saved
// contents before deciding whether removal is permitted.
func (e configEntry) update(text, action string) (current any, present bool, next string, err error) {
	if e.parent == "mcp_servers" {
		doc, err := format.ParseTOML(text)
		if err != nil {
			return nil, false, "", err
		}
		parent, err := doc.ParentTable(e.parent)
		if err != nil {
			return nil, false, "", err
		}
		if entry := parent.Get(e.key); entry != nil {
			current, _ = format.TOMLJSON(entry)
			present = true
			if action == "undo" {
				parent.Remove(e.key)
				doc.DropEmptyParent(e.parent)
			}
		} else if action == "connect" {
			table, ok := format.TOMLTableOf(e.value, entryRank)
			if !ok {
				return nil, false, "", errors.New("invalid MCP settings")
			}
			parent.Insert(e.key, table)
		}
		return current, present, doc.Render(), nil
	}
	containers := []string{e.parent}
	if e.parent == "agents.providers" {
		containers = append(containers, "agents")
	}
	doc, err := format.ParseJSON(text, format.JSONFormat{Objects: containers})
	if err != nil {
		return nil, false, "", err
	}
	parents := strings.Split(e.parent, ".")
	current, _, present = doc.Member(parents, e.key)
	if present && action == "undo" {
		doc.RemoveMember(parents, e.key)
		doc.DropEmpty(containers)
	} else if !present && action == "connect" {
		if err := doc.SetMember(parents, e.key, e.value, entryRank); err != nil {
			return nil, false, "", err
		}
	}
	return current, present, doc.Render(), nil
}

func entryDigest(entry any) string {
	data, err := json.Marshal(entry)
	if err != nil {
		return ""
	}
	return digest(string(data))
}

func (c connection) editFile() (ConnectionStatus, bool, error) {
	defer agents.LockHostFiles()()
	r := c.request
	var state ConnectionStatus
	e, err := c.fileEntry()
	if err != nil {
		return state, false, err
	}
	text, exists, err := agents.ReadOptional(e.path)
	if err != nil {
		return state, false, err
	}
	current, present, next, err := e.update(text, r.Action)
	if err != nil {
		return ConnectionStatus{State: "invalid"}, false, nil
	}
	path := c.receiptPath(e.path)
	rec, err := readReceipt(path)
	if err != nil {
		return state, false, err
	}
	state.State = "ready"
	if present {
		if rec.Entry == "" || rec.Entry != entryDigest(current) {
			return ConnectionStatus{State: "conflict"}, false, nil
		}
		state = ConnectionStatus{State: "connected", RoleID: rec.RoleID}
		if r.Action != "undo" || r.RoleID != rec.RoleID {
			return state, false, nil
		}
		// If another setting has changed since installation, edit only our
		// entry. Otherwise restore the exact original, including whitespace.
		if digest(text) == rec.Written {
			if rec.Created {
				if reread, err := os.ReadFile(e.path); err != nil || string(reread) != text {
					return state, false, errors.New("settings changed before undo")
				}
				if err := os.Remove(e.path); err != nil {
					return state, false, err
				}
				return ConnectionStatus{State: "ready"}, true, clearReceipt(path)
			}
			next = rec.Original
		}
	} else {
		if r.Action != "connect" {
			return state, false, nil
		}
		rec = receipt{RoleID: r.RoleID, Entry: entryDigest(e.value), Original: text, Created: !exists, Written: digest(next)}
		if rec.Entry == "" {
			return state, false, errors.New("invalid client entry")
		}
		if err := saveReceipt(path, rec); err != nil {
			return state, false, err
		}
	}
	if err := agents.WriteText(e.path, next, agents.WriteOptions{Expected: agents.ExpectText(text, exists), Secret: !exists}); err != nil {
		if r.Action == "connect" {
			_ = clearReceipt(path)
		}
		return state, false, err
	}
	if r.Action == "undo" {
		return ConnectionStatus{State: "ready"}, true, clearReceipt(path)
	}
	return ConnectionStatus{State: "connected", RoleID: r.RoleID}, true, nil
}
