package agentinput

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const cmdSpec = `{"reason":"检查仓库","fields":[{"id":"key","type":"secret","label":"仓库密码"},{"id":"account","type":"text","label":"账号"},{"id":"region","type":"select","options":["Asia","Europe"],"label":"区"}],"target":{"type":"process","program":"example","args":["verify","--account",{"field":"account"}],"stdin":[{"field":"region"},{"field":"key"}]}}`

func TestBinding(t *testing.T) {
	r, err := Parse([]byte(cmdSpec))
	if err != nil {
		t.Fatal(err)
	}
	if r.Preview() != `"verify" "--account" {account}` || !slices.Equal(r.Destinations, []Destination{{Stdin, 2}, {Argument, 3}, {Stdin, 1}}) {
		t.Fatalf("wrong preview %s destinations %+v", r.Preview(), r.Destinations)
	}
	if !slices.Equal(r.StdinIDs(), []string{"region", "key"}) {
		t.Fatal("stdin preview order does not match delivery order")
	}
	values := [][]byte{[]byte(" test-only "), []byte("A team & $(literal)"), []byte("Asia")}
	args, stdin, err := r.bind(values)
	if err != nil || !slices.Equal(args, []string{"verify", "--account", string(values[1])}) || string(stdin) != "Asia\n test-only \n" {
		t.Fatal("binding changed argument or line boundaries")
	}
	for i, v := range []string{"abc\nanother-line", "--changed-mode", "unlisted"} {
		invalid := slices.Clone(values)
		invalid[i] = []byte(v)
		if _, _, err := r.bind(invalid); err == nil {
			t.Fatal("invalid value accepted", i)
		}
	}
}

func TestRejectMalformedOrAmbiguousInputs(t *testing.T) {
	const field = `{"id":"a","type":"text","label":"City"}`
	const spec = `{"reason":"Need a city","fields":[` + field + `],"target":{"type":"placeholder"}}`
	for _, s := range []string{
		"null", spec + spec, strings.Repeat(" ", MaxRequest) + spec,
		strings.Replace(spec, `"reason":`, `"reason":"ignored","reason":`, 1),
		strings.Replace(spec, `"text"`, `"secret"`, 1),
		strings.Replace(spec, `"text"`, `"number","default":"a"`, 1),
		strings.Replace(spec, `"text"`, `"select","options":["x","x"]`, 1),
		strings.Replace(spec, field, field+","+field, 1),
		strings.Replace(spec, "City", `City\u202e`, 1),
		strings.Replace(spec, `"placeholder"`, `"answer"`, 1),
		strings.Replace(spec, `"placeholder"`, `"placeholder","program":"example"`, 1),
		strings.Replace(spec, `"text"`, `"text","placeholder":"test"`, 1),
		strings.Replace(cmdSpec, `"text"`, `"text","placeholder":"test"`, 1),
		strings.Replace(cmdSpec, `"secret"`, `"secret","placeholder":"test"`, 1),
		strings.Replace(strings.Replace(cmdSpec, `"secret"`, `"text"`, 1), `"process"`, `"process","output":"stdout"`, 1),
		strings.Replace(cmdSpec, `"process"`, `"process","output":"stdout"`, 1),
		strings.Replace(cmdSpec, `"process"`, `"process","env":{}`, 1),
		strings.Replace(cmdSpec, `"field":"account"`, `"field":"key"`, 1),
		strings.Replace(cmdSpec, `"field":"key"`, `"field":"bogus"`, 1),
		strings.Replace(cmdSpec, `"field":"key"`, `"field":"region"`, 1),
		strings.Replace(cmdSpec, `"field":"key"`, `"field":"key","extra":true`, 1),
		strings.Replace(cmdSpec, `,{"field":"key"}`, "", 1),
		strings.Replace(cmdSpec, `"--account"`, `"x\nother"`, 1),
	} {
		if _, err := Parse([]byte(s)); err == nil {
			t.Errorf("unexpected success: %.100s", s)
		}
	}
}

func TestResolveAndDeliver(t *testing.T) {
	rt := Runtime{}
	for _, name := range []string{"./untrusted", "/tmp/spoof", "a;echo", "cmd.exe", "sh", "pwsh.exe", "sh -c", "missing-astrlink-fixture", `\\server\foo.exe`} {
		if _, err := rt.Resolve(t.Context(), name); !errors.Is(err, ErrProgram) {
			t.Errorf("accepted %s", name)
		}
	}
	const body = `{"reason":"sort a sample","fields":[{"id":"v","label":"value","type":"text"}],"target":{"type":"process","program":"sort","stdin":{"field":"v"},"output":"status"}}`
	req, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	exe, err := rt.Resolve(t.Context(), req.Program)
	if err != nil {
		t.Fatal(err)
	}
	args := [][]byte{[]byte("fixture")}
	result, err := exe.Run(t.Context(), req, args)
	raw, _ := json.Marshal(result)
	if err != nil || string(raw) != `{"exit_code":0}` {
		t.Fatalf("sort failed %v %v %s", err, result, runtime.GOOS)
	}
	secret, err := Parse([]byte(strings.Replace(body, `"text"`, `"secret"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	result, err = exe.Run(t.Context(), secret, args)
	raw, _ = json.Marshal(result)
	if err != nil || string(raw) != `{"exit_code":0}` {
		t.Fatal("program received a secret but returned more than status", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := exe.Run(ctx, req, args); err == nil {
		t.Fatal("cancelled request ran")
	}
	exe.identity = "changed"
	if _, err := exe.Run(t.Context(), req, args); !errors.Is(err, ErrProgram) {
		t.Fatal("ran changed executable")
	}
}

func TestTerminalProgramReview(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix executable scripts")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "local tool")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Fingerprint(path); !errors.Is(err, ErrProgram) {
		t.Fatal("accepted a script as the trusted host")
	}
	const declaration = `{"reason":"Use a local tool","fields":[{"id":"v","label":"Value","type":"secret"}],"target":{"type":"terminal","program":"./local tool","stdin":{"field":"v"}}}`
	env := Envelope{Request: []byte(declaration)}
	req, err := env.PrepareTerminal(false)
	if err != nil || !filepath.IsAbs(req.Program) {
		t.Fatal(err)
	}
	rt := Runtime{}
	target, err := rt.ResolveRequest(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Resolve(t.Context(), req.Program); !errors.Is(err, ErrProgram) {
		t.Fatal("desktop accepted a terminal-only command")
	}
	t.Setenv("SSH_AUTH_SOCK", filepath.Join(dir, "fixture.sock"))
	t.Setenv("PRIVATE_ENV_FIXTURE", "must-stay-with-caller")
	cmd, err := target.command(t.Context(), req, nil)
	if err != nil || cmd.Dir != "" || !slices.Contains(cmd.Environ(), "SSH_AUTH_SOCK="+os.Getenv("SSH_AUTH_SOCK")) || slices.Contains(cmd.Environ(), "PRIVATE_ENV_FIXTURE=must-stay-with-caller") {
		t.Fatal("unexpected terminal environment", err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := target.command(t.Context(), req, nil); !errors.Is(err, ErrProgram) {
		t.Fatal("receiver changed after review")
	}

	many := strings.Repeat(`"option",`, 40) + `"` + strings.Repeat("x", 600) + `"`
	env.Request = []byte(strings.Replace(declaration, `"stdin":`, `"args":[`+many+`],"stdin":`, 1))
	if next, err := env.PrepareTerminal(false); err != nil || len(next.args) != 41 {
		t.Fatal("dropped command arguments", err)
	}
	env.Request = []byte(strings.Replace(declaration, `"stdin":{"field":"v"}`, `"args":[{"field":"v"}]`, 1))
	if _, err := env.PrepareTerminal(false); !errors.Is(err, ErrInvalid) {
		t.Fatal("a secret may not be an argument")
	}
}

func TestOutputLimit(t *testing.T) {
	var b outputBuffer
	n, err := b.Write(make([]byte, MaxOutput+10))
	if n != MaxOutput+10 || err != nil || b.data.Len() != MaxOutput || !b.overflow {
		t.Fatal("unbounded output")
	}
}

func TestMacAppCommandPaths(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS app bundle layout")
	}
	const entry = "/usr/local/bin/sample"
	const path = "/Applications/Example.app/Contents/MacOS/bin/tools"
	if !appCommandPath(entry, path) || !appCommandPath("/opt/homebrew/bin/sample", "/Applications/Example Tools.app/Contents/Resources/bin/sample") {
		t.Fatal("missing app command")
	}
	for _, tc := range [][2]string{
		{"/tmp/sample", path}, {"/usr/local/bin/sub/sample", path}, {"/usr/local/bin/sh", path},
		{entry, "/Applications/Fake/Contents/MacOS/sample"},
		{entry, "/Applications/Example.app/Contents/Resources/../Other/sample"},
		{entry, "/Applications/Example.app/Contents/MacOS/sh"},
		{entry, "/Applications/Example.app/Contents/Other/sample"},
		{entry, "/Users/local/Applications/Example.app/Contents/MacOS/sample"},
	} {
		if appCommandPath(tc[0], tc[1]) {
			t.Fatalf("invalid app command %v", tc)
		}
	}
	p := Program{Path: path, entry: entry}
	if p.ReviewPath() != entry+" → "+path {
		t.Fatal("review lost the command or actual target")
	}
}
