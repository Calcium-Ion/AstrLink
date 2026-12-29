package credentialbroker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
)

const maxKeyBytes = 8192

var errUnavailable = errors.New("source_unavailable")

type BrokerChoice struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Vault   string `json:"vault"`
	Matched bool   `json:"matched"`
}

type providers struct {
	managers map[string]string
	list     func(context.Context) ([]byte, error)
	op       func(context.Context, string) ([]byte, error)
	keychain func(context.Context, string, string) ([]byte, error)
}

func localProviders() providers {
	p := providers{managers: map[string]string{}}
	if runtime.GOOS == "darwin" {
		// These launch shortcuts let the user use their normal picker/autofill.
		// The application never reads the clipboard or automates another app.
		for name, path := range map[string]string{
			"1Password": "/Applications/1Password.app", "Bitwarden": "/Applications/Bitwarden.app",
			"Passwords": "/System/Applications/Passwords.app", "KeePassXC": "/Applications/KeePassXC.app",
			"Dashlane": "/Applications/Dashlane.app", "Proton Pass": "/Applications/Proton Pass.app",
			"Strongbox": "/Applications/Strongbox.app",
		} {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				p.managers[name] = path
			}
		}
		p.keychain = func(ctx context.Context, host, username string) ([]byte, error) {
			// Only an explicitly selected HTTPS Internet password. The user
			// supplies the account locally and the approved origin fixes the host.
			data, err := commandOutput(ctx, maxKeyBytes+1, "/usr/bin/security", "find-internet-password", "-s", host, "-r", "htps", "-a", username, "-w")
			return bytes.TrimSuffix(data, []byte("\n")), err
		}
	}
	if runtime.GOOS == "windows" {
		return p
	}
	for _, path := range []string{"/usr/local/bin/op", "/opt/homebrew/bin/op", "/usr/bin/op"} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0002 != 0 {
			continue
		}
		p.list = func(ctx context.Context) ([]byte, error) {
			return commandOutput(ctx, 2<<20, path, "item", "list", "--categories", "API Credential", "--format=json", "--cache=false")
		}
		p.op = func(ctx context.Context, ref string) ([]byte, error) {
			return commandOutput(ctx, maxKeyBytes, path, "read", "--cache=false", "--no-newline", ref)
		}
		break
	}
	return p
}

func (p providers) names(scheme string) []string {
	names := []string{"manual"}
	if scheme != "basic" && scheme != "fields" && p.list != nil && p.op != nil {
		names = append(names, "onepassword")
	}
	if (scheme == "" || scheme == "basic") && p.keychain != nil {
		names = append(names, "keychain")
	}
	var managers []string
	for name := range p.managers {
		managers = append(managers, name)
	}
	slices.Sort(managers)
	return append(names, managers...)
}

// OpenManager is a deliberate desktop click. Neither paths nor arguments
// originate in an agent request.
func (b *Broker) OpenManager(ctx context.Context, id, name string) error {
	b.mu.Lock()
	path := b.sources.managers[name]
	valid := b.current(id) && path != ""
	b.mu.Unlock()
	if !valid {
		return errStale
	}
	if exec.CommandContext(ctx, "/usr/bin/open", "-a", path).Run() != nil {
		return errUnavailable
	}
	return nil
}

var opID = regexp.MustCompile(`^[a-zA-Z0-9]{26}$`)

// Choices returns display metadata only to the requesting desktop window.
// The CLI is queried only after a user selects the 1Password source.
func (b *Broker) Choices(ctx context.Context, id string) ([]BrokerChoice, error) {
	b.mu.Lock()
	if !b.current(id) || !slices.Contains(b.pending.view.Sources, "onepassword") {
		b.mu.Unlock()
		return nil, errStale
	}
	p := b.pending
	b.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(p.ctx, cancel)
	defer stop()
	raw, err := b.sources.list(ctx)
	defer clear(raw)
	if err != nil {
		return nil, errUnavailable
	}
	var items []struct {
		ID, Title, Category string
		Vault               struct{ ID, Name string }
		URLs                []struct{ Href string }
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil, errUnavailable
	}
	choices := []BrokerChoice{}
	refs := map[string]string{}
	for _, item := range items {
		if item.Category != "API_CREDENTIAL" || !opID.MatchString(item.ID) || !opID.MatchString(item.Vault.ID) {
			continue
		}
		matched := false
		for _, link := range item.URLs {
			u, err := url.Parse(link.Href)
			if err == nil && u.Scheme == "https" && u.User == nil && strings.EqualFold(u.Hostname(), p.view.Host) && (u.Port() == "" || u.Port() == "443") {
				matched = true
				break
			}
		}
		// Never suggest an item linked only to an unrelated domain.
		if len(item.URLs) > 0 && !matched {
			continue
		}
		choice := BrokerChoice{ID: rand.Text(), Title: displayName(item.Title), Vault: displayName(item.Vault.Name), Matched: matched}
		choices = append(choices, choice)
		refs[choice.ID] = "op://" + item.Vault.ID + "/" + item.ID + "/credential"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.current(id) {
		return nil, errStale
	}
	p.choices = refs
	return choices, nil
}

func displayName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
}

type secretBuffer []byte

func (dst *secretBuffer) Write(p []byte) (int, error) {
	if len(*dst)+len(p) > cap(*dst) {
		return 0, errUnavailable
	}
	*dst = append(*dst, p...)
	return len(p), nil
}

// Do not inherit session tokens, project-supplied binaries or CLI overrides.
// Only bounded stdout is used, and no third-party errors are propagated.
func commandOutput(ctx context.Context, limit int, path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	for _, key := range []string{"HOME", "USER", "LANG", "TMPDIR", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "DISPLAY", "WAYLAND_DISPLAY"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	output := make(secretBuffer, 0, limit)
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil || len(output) == 0 {
		clear(output)
		return nil, errUnavailable
	}
	return output, nil
}
