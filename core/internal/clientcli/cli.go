// Package clientcli implements `astrlink client`: checking, updating, and
// repairing local AI clients (Codex, Claude Code, Cursor, Pi) on this
// computer and in WSL distributions. Results are JSON on stdout; progress and
// errors go to stderr.
package clientcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/astrlink/core/clientupdates"
	"github.com/QuantumNous/astrlink/core/internal/networkproxy"
)

// Runner executes synchronous local-client operations. *clientupdates.Manager
// satisfies it directly.
type Runner interface {
	CheckSync(ctx context.Context, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error)
	UpdateSync(ctx context.Context, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error)
	RepairSync(ctx context.Context, targets []clientupdates.ClientTarget) (clientupdates.ClientSnapshot, error)
}

// Environment is what a command runs with.
type Environment struct {
	Stdout, Stderr io.Writer
	// NewRunner creates the Runner for one invocation; nil uses the default
	// clientupdates.Manager backed by networkproxy.
	NewRunner func(mode clientupdates.ProxyMode, emit func(clientupdates.ClientSnapshot)) Runner
}

type commandSpec struct {
	name      string
	usage     string
	summary   string
	detail    string
	allowAll  bool
	needInput bool
}

func commands() []commandSpec {
	clients := supportedClientsList()
	return []commandSpec{
		{
			name:    "check",
			usage:   "astrlink client check [client ...] [--wsl <name>] [--proxy <mode>] [--pretty]",
			summary: "Check installed clients and whether updates are available.",
			detail:  "Inspect local AI clients (" + clients + ") for their installation path, install method, current version, latest version, and whether an update or repair is available. Without client names, checks every local client and every running WSL distribution.",
		},
		{
			name:      "update",
			usage:     "astrlink client update <client ... | --all> [--wsl <name>] [--proxy <mode>] [--pretty]",
			summary:   "Update installed clients to their latest version.",
			detail:    "Update local AI clients (" + clients + ") through the method that installed each one (its native updater, npm, Homebrew, or package manager) and verify the resulting version. Pass one or more client names, or --all to update every client that has an available update.",
			allowAll:  true,
			needInput: true,
		},
		{
			name:      "repair",
			usage:     "astrlink client repair <client ... | --all> [--wsl <name>] [--proxy <mode>] [--pretty]",
			summary:   "Repair damaged npm client installations.",
			detail:    "Restore the previous version from an interrupted npm update or reinstall the latest version for damaged local AI clients (" + clients + "). Pass one or more client names, or --all to repair every damaged client.",
			allowAll:  true,
			needInput: true,
		},
	}
}

func findCommand(name string) (commandSpec, bool) {
	for _, spec := range commands() {
		if spec.name == name {
			return spec, true
		}
	}
	return commandSpec{}, false
}

func supportedClientsList() string {
	ids := clientupdates.AllClients()
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = string(id)
	}
	return strings.Join(names, ", ")
}

// Run executes `astrlink client` with args (the words after "client") and
// returns the process exit code.
func Run(ctx context.Context, args []string, env Environment) int {
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}
	if env.Stderr == nil {
		env.Stderr = io.Discard
	}
	if len(args) == 0 {
		printUsage(env.Stderr)
		return 2
	}
	switch args[0] {
	case "help", "-h", "-help", "--help":
		if len(args) > 1 {
			spec, ok := findCommand(args[1])
			if !ok {
				_, _ = fmt.Fprintf(env.Stderr, "astrlink client: unknown command %q\n", args[1])
				return 2
			}
			printCommandHelp(env.Stdout, spec)
			return 0
		}
		printUsage(env.Stdout)
		return 0
	}
	spec, ok := findCommand(args[0])
	if !ok {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client: unknown command %q\n\n", args[0])
		printUsage(env.Stderr)
		return 2
	}
	return runCommand(ctx, env, spec, args[1:])
}

type outputPayload struct {
	Clients      []clientupdates.ClientStatus `json:"clients"`
	WSLUnchecked []string                     `json:"wsl_unchecked"`
}

func runCommand(ctx context.Context, env Environment, spec commandSpec, args []string) int {
	flags := flag.NewFlagSet("astrlink client "+spec.name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	pretty := flags.Bool("pretty", false, "indent the JSON output")
	proxyRaw := flags.String("proxy", string(clientupdates.ProxySystem), "outbound proxy mode: system, environment, or direct")
	wslRaw := flags.String("wsl", "", "WSL distribution name (Windows)")
	var all bool
	if spec.allowAll {
		flags.BoolVar(&all, "all", false, "target all applicable clients")
	}

	positional, err := parseInterspersed(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		printCommandHelp(env.Stdout, spec)
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: %v\nRun \"astrlink client help %s\" for usage.\n", spec.name, err, spec.name)
		return 2
	}

	wslSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "wsl" {
			wslSet = true
		}
	})
	var wslName *string
	if wslSet {
		trimmed := strings.TrimSpace(*wslRaw)
		if trimmed == "" {
			_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: --wsl must be non-empty\n", spec.name)
			return 2
		}
		wslName = &trimmed
	}

	proxyMode, err := clientupdates.ParseProxyMode(*proxyRaw)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: %v\n", spec.name, err)
		return 2
	}

	if all && len(positional) > 0 {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: cannot combine --all with explicit client names\nUsage: %s\n", spec.name, spec.usage)
		return 2
	}
	if spec.needInput && !all && len(positional) == 0 {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: specify one or more clients (%s) or --all\nUsage: %s\n", spec.name, supportedClientsList(), spec.usage)
		return 2
	}

	targets, err := buildTargets(positional, wslName)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: %v\n", spec.name, err)
		return 2
	}

	reporter := newProgressReporter(env.Stderr)
	newRunner := env.NewRunner
	if newRunner == nil {
		newRunner = defaultRunner
	}
	runner := newRunner(proxyMode, reporter.observe)

	var snap clientupdates.ClientSnapshot
	switch spec.name {
	case "check":
		snap, err = runner.CheckSync(ctx, targets)
	case "update":
		snap, err = runner.UpdateSync(ctx, targets)
	case "repair":
		snap, err = runner.RepairSync(ctx, targets)
	}
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: %v\n", spec.name, err)
		return 1
	}

	reporter.observe(snap)
	payload := outputPayload{
		Clients:      snap.Clients,
		WSLUnchecked: snap.WSLUnchecked,
	}
	if payload.Clients == nil {
		payload.Clients = []clientupdates.ClientStatus{}
	}
	if payload.WSLUnchecked == nil {
		payload.WSLUnchecked = []string{}
	}
	if err := printJSON(env.Stdout, payload, *pretty || isTerminal(env.Stdout)); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "astrlink client %s: %v\n", spec.name, err)
		return 1
	}
	return evaluateResult(spec.name, all, payload.Clients, env.Stderr)
}

func buildTargets(names []string, wslName *string) ([]clientupdates.ClientTarget, error) {
	if len(names) == 0 {
		if wslName == nil {
			return nil, nil
		}
		allIDs := clientupdates.AllClients()
		targets := make([]clientupdates.ClientTarget, len(allIDs))
		for i, id := range allIDs {
			distro := *wslName
			targets[i] = clientupdates.ClientTarget{ID: id, WSL: &distro}
		}
		return targets, nil
	}
	var ids []clientupdates.ClientID
	for _, raw := range names {
		id, ok := clientupdates.ParseClientID(raw)
		if !ok {
			return nil, fmt.Errorf("unknown client %q (supported: %s)", raw, supportedClientsList())
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	targets := make([]clientupdates.ClientTarget, len(ids))
	for i, id := range ids {
		var distro *string
		if wslName != nil {
			name := *wslName
			distro = &name
		}
		targets[i] = clientupdates.ClientTarget{ID: id, WSL: distro}
	}
	return targets, nil
}

func evaluateResult(command string, all bool, clients []clientupdates.ClientStatus, stderr io.Writer) int {
	failed := false
	for _, status := range clients {
		switch command {
		case "check":
			if status.Phase == "error" {
				failed = true
			}
		case "update":
			if all {
				if status.Phase == "error" || status.Phase == "damaged" {
					failed = true
				}
			} else {
				switch status.Phase {
				case "updated", "up_to_date":
				case "damaged":
					failed = true
					repairCmd := fmt.Sprintf("astrlink client repair %s", status.ID)
					if status.WSL != nil && *status.WSL != "" {
						repairCmd += fmt.Sprintf(" --wsl %s", *status.WSL)
					}
					_, _ = fmt.Fprintf(stderr, "hint: run \"%s\" to repair %s\n", repairCmd, clientLabel(status))
				default:
					failed = true
				}
			}
		case "repair":
			if all {
				if status.Phase == "error" || status.Phase == "damaged" {
					failed = true
				}
			} else {
				switch status.Phase {
				case "repaired", "up_to_date", "available", "manual":
				default:
					failed = true
				}
			}
		}
	}
	if failed {
		return 1
	}
	return 0
}

func defaultRunner(mode clientupdates.ProxyMode, emit func(clientupdates.ClientSnapshot)) Runner {
	return clientupdates.NewManager(
		nil,
		emit,
		clientupdates.WithProxyMode(mode),
		clientupdates.WithHTTPClient(func(m clientupdates.ProxyMode) *http.Client {
			transport := http.DefaultTransport.(*http.Transport).Clone()
			if proxy, err := networkproxy.New(string(m)); err == nil {
				transport.Proxy = proxy
			} else {
				transport.Proxy = func(*http.Request) (*url.URL, error) { return nil, err }
			}
			return &http.Client{Transport: transport, Timeout: clientupdates.FetchTimeout}
		}),
	)
}

type progressState struct {
	phase   string
	current string
	latest  string
}

type progressReporter struct {
	mu     sync.Mutex
	stderr io.Writer
	seen   map[string]progressState
}

func newProgressReporter(stderr io.Writer) *progressReporter {
	return &progressReporter{
		stderr: stderr,
		seen:   map[string]progressState{},
	}
}

func (r *progressReporter) observe(snapshot clientupdates.ClientSnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, status := range snapshot.Clients {
		if status.Phase == "" || status.Phase == "idle" {
			continue
		}
		key := string(status.ID) + "\x00" + deref(status.WSL)
		state := progressState{
			phase:   status.Phase,
			current: deref(status.CurrentVersion),
			latest:  deref(status.LatestVersion),
		}
		if prev, ok := r.seen[key]; ok && prev == state {
			continue
		}
		r.seen[key] = state
		if line := formatProgress(status); line != "" {
			_, _ = fmt.Fprintln(r.stderr, line)
		}
	}
}

func formatProgress(status clientupdates.ClientStatus) string {
	label := clientLabel(status)
	current := deref(status.CurrentVersion)
	latest := deref(status.LatestVersion)
	switch status.Phase {
	case "checking":
		return "checking " + label + "..."
	case "updating":
		if current != "" && latest != "" {
			return fmt.Sprintf("updating %s (%s -> %s)...", label, current, latest)
		}
		return "checking " + label + "..."
	case "repairing":
		return "repairing " + label + "..."
	case "available":
		return fmt.Sprintf("%s: %s -> %s (available)", label, current, latest)
	case "up_to_date":
		if current != "" {
			return fmt.Sprintf("%s: up_to_date (%s)", label, current)
		}
		return label + ": up_to_date"
	case "updated":
		return fmt.Sprintf("%s: updated to %s (reopen client to use)", label, current)
	case "repaired":
		if current != "" {
			return fmt.Sprintf("%s: repaired (%s)", label, current)
		}
		return label + ": repaired"
	case "manual":
		if current != "" && latest != "" {
			return fmt.Sprintf("%s: manual update required (%s -> %s)", label, current, latest)
		}
		return label + ": manual update required"
	case "not_installed":
		return label + ": not_installed"
	case "damaged":
		if repair := deref(status.Repair); repair != "" {
			return fmt.Sprintf("%s: damaged (repair: %s)", label, repair)
		}
		return label + ": damaged"
	case "error":
		code := deref(status.ErrorCode)
		detail := firstLine(deref(status.ErrorDetail))
		switch {
		case code != "" && detail != "":
			return fmt.Sprintf("%s: error (%s): %s", label, code, detail)
		case code != "":
			return fmt.Sprintf("%s: error (%s)", label, code)
		case detail != "":
			return fmt.Sprintf("%s: error: %s", label, detail)
		default:
			return label + ": error"
		}
	default:
		return ""
	}
}

func clientLabel(status clientupdates.ClientStatus) string {
	if status.WSL != nil && *status.WSL != "" {
		return fmt.Sprintf("%s (WSL %s)", status.ID, *status.WSL)
	}
	return string(status.ID)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if line, _, ok := strings.Cut(text, "\n"); ok {
		return strings.TrimSpace(line)
	}
	return text
}

func parseInterspersed(flags *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		rest := flags.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		if consumed := len(args) - len(rest); consumed > 0 && args[consumed-1] == "--" {
			return append(positional, rest...), nil
		}
		positional = append(positional, rest[0])
		args = rest[1:]
	}
}

func printJSON(output io.Writer, value any, indent bool) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if indent {
		encoder.SetIndent("", "  ")
	}
	if err := encoder.Encode(value); err != nil {
		return err
	}
	_, err := output.Write(buffer.Bytes())
	return err
}

func isTerminal(output io.Writer) bool {
	file, ok := output.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func printUsage(output io.Writer) {
	var builder strings.Builder
	builder.WriteString("Usage: astrlink client <command> [arguments] [flags]\n\n")
	fmt.Fprintf(&builder, "Check, update, and repair local AI clients (%s).\n", supportedClientsList())
	builder.WriteString("Results are JSON on stdout; progress and errors go to stderr.\n")
	builder.WriteString("Does not require the AstrLink desktop to be running.\n\nCommands:\n")
	for _, spec := range commands() {
		fmt.Fprintf(&builder, "  %-8s %s\n           %s\n", spec.name, spec.summary, spec.usage)
	}
	builder.WriteString("\nRun \"astrlink client help <command>\" for a command's details and flags.\n")
	_, _ = io.WriteString(output, builder.String())
}

func printCommandHelp(output io.Writer, spec commandSpec) {
	var builder strings.Builder
	fmt.Fprintf(&builder, "Usage: %s\n\n%s\n\nFlags:\n", spec.usage, spec.detail)
	if spec.allowAll {
		builder.WriteString("  --all              target all applicable clients\n")
	}
	builder.WriteString("  --wsl <name>       target clients inside a WSL distribution (Windows)\n")
	builder.WriteString("  --proxy <mode>     outbound proxy mode: system (default), environment, or direct\n")
	builder.WriteString("  --pretty           indent the JSON output\n")
	_, _ = io.WriteString(output, builder.String())
}
