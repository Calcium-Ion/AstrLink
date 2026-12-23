package acprelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/core/clientcatalog"
)

// All writes happen during a probe or a call. Scanning only looks for the
// user's CLI, a directly installed adapter, or a previously prepared adapter.
type adapterStore struct {
	root  string
	locks sync.Map
}

func newAdapterStore(root string) *adapterStore {
	return &adapterStore{root: root}
}

func (s *adapterStore) lock(ctx context.Context, key string) (release func(), err error) {
	v, _ := s.locks.LoadOrStore(key, make(chan struct{}, 1))
	gate := v.(chan struct{})
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func adapterPackage(c clientcatalog.Client) (string, string) {
	spec := c.ACP.Package
	at := strings.LastIndex(spec, "@") // Registry entries are pinned, including scoped names.
	if at <= 0 {
		return spec, ""
	}
	return spec[:at], spec[at+1:]
}

func (s *adapterStore) directory(c clientcatalog.Client) string {
	_, version := adapterPackage(c)
	return filepath.Join(s.root, runtime.GOOS+"-"+runtime.GOARCH, c.ID, version)
}

func (s *adapterStore) cached(c clientcatalog.Client, locate func(string) string) (Launch, bool) {
	dir := s.directory(c)
	data, err := os.ReadFile(filepath.Join(dir, "current.json"))
	var generation string
	if err != nil || json.Unmarshal(data, &generation) != nil || !strings.HasPrefix(generation, "package-") || filepath.Base(generation) != generation {
		return Launch{}, false
	}
	pkg, _ := adapterPackage(c)
	entry, ok := packageBin(filepath.Join(dir, generation, "node_modules", filepath.FromSlash(pkg)), c.ACP.Command)
	if !ok {
		return Launch{}, false
	}
	runner := locate("node")
	if runner == "" {
		runner = locate("bun")
	}
	if runner == "" {
		runner = locate(s.bunPath())
	}
	return scriptLaunch(entry, nil, runner)
}

// Bind the actual client even for Windows npm installations. Some adapters
// accept a .cmd wrapper; others require the .exe declared by the CLI package.
func boundClient(c clientcatalog.Client, path string) string {
	if !shellShim(path) || c.ACP.ClientShim {
		return path
	}
	if c.Npm != "" {
		entry, ok := packageBin(filepath.Join(filepath.Dir(path), "node_modules", filepath.FromSlash(c.Npm)), c.Command)
		if ok && strings.EqualFold(filepath.Ext(entry), ".exe") {
			return entry
		}
	}
	return ""
}

// An available managed route may still need its first download. An empty
// command distinguishes that state from a launchable local program.
func (route Route) resolve(locate func(string) string, store *adapterStore) (Launch, bool) {
	c, known := clientcatalog.Find(route.ClientID)
	if !route.Managed || !known || c.ACP == nil {
		return route.launch(locate)
	}
	route.Command = c.Command
	if c.ID == "dimagent" {
		route.Command = dimCommand(locate)
	}
	if c.ACP.Command != "" {
		route.Command = c.ACP.Command
	}
	route.Args = c.ACP.Args
	launch, ready := route.launch(locate)
	if c.ACP.Package == "" {
		return launch, ready
	}
	path := locate(c.Command)
	if c.ACP.ClientEnv != "" && path != "" {
		path = boundClient(c, path)
		if path == "" {
			return Launch{}, false
		}
	}
	if !ready && path != "" && store.root != "" {
		launch, ready = store.cached(c, locate)
		if !ready {
			return Launch{}, managedRuntimeSupported() || locate("bun") != "" || locate("node") != "" && locate("npm") != ""
		}
	}
	if ready && c.ACP.ClientEnv != "" && path != "" {
		launch.env = map[string]string{c.ACP.ClientEnv: path}
	}
	return launch, ready
}

func (r *Relay) prepare(ctx context.Context, route Route) (Launch, error) {
	launch, ok := route.resolve(r.locate, r.adapters)
	if !ok {
		return Launch{}, errors.New("configured ACP program or required client not found")
	}
	if launch.Command != "" {
		return launch, nil
	}
	c, _ := clientcatalog.Find(route.ClientID)
	s := r.adapters
	release, err := s.lock(ctx, c.ID)
	if err != nil {
		return Launch{}, err
	}
	defer release()
	// A concurrent caller or another desktop instance may have prepared it.
	if launch, ok := route.resolve(r.locate, s); !ok {
		return Launch{}, errors.New("required local client is unavailable")
	} else if launch.Command != "" {
		return launch, nil
	}
	if err := s.install(ctx, c, r.locate); err != nil {
		return Launch{}, fmt.Errorf("could not prepare %s connection: %w", c.Name, err)
	}
	launch, ok = route.resolve(r.locate, s)
	if !ok || launch.Command == "" {
		return Launch{}, errors.New("prepared ACP program or required local client is unavailable")
	}
	return launch, nil
}

func (s *adapterStore) install(ctx context.Context, c clientcatalog.Client, locate func(string) string) error {
	dir := s.directory(c)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, "package-")
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
		}
	}()
	pkg, version := adapterPackage(c)
	if version == "" {
		return errors.New("missing pinned ACP package version")
	}
	manifest, err := json.Marshal(map[string]any{"private": true, "dependencies": map[string]string{pkg: version}})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "package.json"), manifest, 0600); err != nil {
		return err
	}
	// Resolve package managers outside the caller's project. On Windows npm
	// is a .cmd shim; run its Node entry directly as with local ACP shims.
	npm, hasNpm := localLaunch(locate("npm"), "npm", "npm", nil, locate)
	var command string
	var args []string
	if hasNpm && locate("node") != "" {
		command = npm.Command
		args = append(npm.Args, "install", "--prefix", stage, "--ignore-scripts", "--no-audit", "--no-fund", "--no-save", "--cache", filepath.Join(s.root, "npm-cache"))
	} else {
		command = locate("bun")
		if command == "" {
			if command, err = s.ensureBun(ctx); err != nil {
				return err
			}
		}
		args = []string{"install", "--ignore-scripts", "--no-save"}
	}
	// Managed connectors launch the user's CLI, including Windows shims.
	args = append(args, "--omit=optional", "--registry=https://registry.npmjs.org")
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = stage
	// A package install has no need for gateway credentials or agent tokens.
	for _, key := range []string{"SystemRoot", "COMSPEC", "TMPDIR", "TEMP", "TMP", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+strings.Join(clientcatalog.ExecutableDirectories(), string(os.PathListSeparator)), "HOME="+stage, "USERPROFILE="+stage, "npm_config_userconfig="+os.DevNull, "BUN_INSTALL_CACHE_DIR="+filepath.Join(s.root, "bun-cache"))
	if runtime.GOOS == "windows" {
		cmd.Env = append(cmd.Env, "APPDATA="+stage, "LOCALAPPDATA="+stage)
	}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("package download failed (%w); check the connection and retry", err)
	}
	if _, ok := packageBin(filepath.Join(stage, "node_modules", filepath.FromSlash(pkg)), c.ACP.Command); !ok {
		return errors.New("downloaded package is missing its ACP executable")
	}
	// Publish only completed installations. A damaged or evicted generation
	// can be replaced without overwriting files used by a running session.
	if _, ok := s.cached(c, locate); ok {
		return nil
	}
	if err := writePrivate(filepath.Join(dir, "current.json"), filepath.Base(stage)); err != nil {
		return err
	}
	published = true
	return nil
}
