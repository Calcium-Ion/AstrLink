package acprelay

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

func TestAddLocalReusesItsRouteAndPreservesCustomRoutes(t *testing.T) {
	r := emptyRelay(t)
	r.adapters = newAdapterStore(t.TempDir())
	path := filepath.Join(t.TempDir(), "codex-acp")
	r.locate = func(cmd string) string {
		if cmd == "codex-acp" {
			return path
		}
		return ""
	}
	custom := RouteDraft{ID: "codex", Name: "My own Codex", Command: "custom"}
	if err := r.Apply(Action{Action: "add", Agent: "codex", Route: &custom}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := r.Apply(Action{Action: "addLocal", Agent: "codex"}); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := loadCatalog(r.settings, r.cipher)
	if err != nil {
		t.Fatal(err)
	}
	managed := saved["codex-2"]
	if len(saved) != 2 || saved["codex"].Managed || saved["codex"].Command != "custom" || !managed.Managed || !managed.Enabled || managed.ClientID != "codex" {
		t.Fatalf("unexpected routes: %+v", saved)
	}
	off := false
	if err := r.Apply(Action{Action: "enable", Agent: managed.ID, Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if err := r.Apply(Action{Action: "addLocal", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	if r.Snapshot().Agents[1].Enabled {
		t.Fatal("repeated add re-enabled a disabled route")
	}
	if err := r.Apply(Action{Action: "addLocal", Agent: "pi"}); err == nil {
		t.Fatal("accepted absent client")
	}
}

func TestFailedPreparationCanRetryAndConcurrentCallsReuseOneInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX package-manager fixture")
	}
	dir := t.TempDir()
	npm := filepath.Join(dir, "npm")
	node := filepath.Join(dir, "node")
	clientPath := filepath.Join(dir, "codex")
	r := emptyRelay(t)
	r.adapters = newAdapterStore(filepath.Join(dir, "cache"))
	r.locate = func(cmd string) string {
		switch cmd {
		case "codex":
			return clientPath
		case "npm":
			return npm
		case "node":
			return node
		}
		return ""
	}
	route := Route{Managed: true, ClientID: "codex", Name: "Codex", ID: "codex", Command: "codex-acp"}
	c, _ := clientcatalog.Find("codex")
	if _, err := r.prepare(t.Context(), route); err == nil {
		t.Fatal("unexpected successful install")
	}
	if files, err := os.ReadDir(r.adapters.directory(c)); err != nil || len(files) != 0 {
		t.Fatalf("partial download left files: %v %v", files, err)
	}
	script := `#!/bin/sh
set -eu
test -f package.json
test -z "${ASTRLINK_TEST_SECRET:-}"
echo install >> ../attempts
dir=node_modules/@agentclientprotocol/codex-acp
mkdir -p "$dir"
echo '{"bin":{"codex-acp":"entry.js"}}' > "$dir/package.json"
echo 'process.exit(0)' > "$dir/entry.js"
`
	if err := os.WriteFile(npm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTRLINK_TEST_SECRET", "fixture")
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := r.prepare(t.Context(), route); results <- err }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	attempts, err := os.ReadFile(filepath.Join(r.adapters.directory(c), "attempts"))
	if err != nil || string(attempts) != "install\n" {
		t.Fatalf("installer count: %q %v", attempts, err)
	}
	if err := os.Remove(npm); err != nil {
		t.Fatal(err)
	}
	launch, err := r.prepare(t.Context(), route)
	if err != nil || launch.Command != node || launch.env["CODEX_PATH"] != clientPath || len(launch.Args) != 1 || !strings.HasPrefix(launch.Args[0], r.adapters.directory(c)) {
		t.Fatalf("offline cached launch: %+v %v", launch, err)
	}
	if err := os.Remove(launch.Args[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	repaired, err := r.prepare(t.Context(), route)
	if err != nil || repaired.Args[0] == launch.Args[0] {
		t.Fatalf("evicted cache was not repaired: %+v %v", repaired, err)
	}
}

func TestPrivateRuntimeRejectsUnverifiedArchives(t *testing.T) {
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	content := []byte("fixture executable")
	if err := tw.WriteHeader(&tar.Header{Name: "package/bin/bun", Mode: 0700, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum512(data.Bytes())
	for _, test := range []struct {
		name, digest string
		accepted     bool
	}{{"tampered", "wrong", false}, {"verified", base64.StdEncoding.EncodeToString(sum[:]), true}} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			archive, err := os.CreateTemp(dir, "archive")
			if err != nil {
				t.Fatal(err)
			}
			defer archive.Close()
			path := filepath.Join(dir, "bun")
			err = extractRuntime(bytes.NewReader(data.Bytes()), archive, test.digest, path)
			if (err == nil) != test.accepted {
				t.Fatalf("extraction: %v", err)
			}
			got, err := os.ReadFile(path)
			if test.accepted {
				if err != nil || !bytes.Equal(got, content) {
					t.Fatalf("extracted runtime: %q %v", got, err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unverified executable written")
			}
		})
	}
}

func TestManagedRouteBindsTheLocalWindowsCLI(t *testing.T) {
	dir := t.TempDir()
	codex, _ := clientcatalog.Find("codex")
	shim := filepath.Join(dir, "codex.cmd")
	if got := boundClient(codex, shim); got != shim {
		t.Fatalf("Codex should receive its own wrapper, got %q", got)
	}
	claude, _ := clientcatalog.Find("claude")
	shim = filepath.Join(dir, "claude.cmd")
	if got := boundClient(claude, shim); got != "" {
		t.Fatalf("unexpected fallback: %s", got)
	}
	root := filepath.Join(dir, "node_modules", filepath.FromSlash(claude.Npm))
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "claude.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"bin":{"claude":"claude.exe"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := boundClient(claude, shim); got != path {
		t.Fatalf("Claude should receive its local executable, got %q", got)
	}
}
