package credentialbroker

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

const (
	wslHeader     = "X-AstrLink-WSL"
	wslPeerHeader = "X-AstrLink-WSL-Peer"
)

type wslSupport struct {
	names   []string
	lineage func(string, string, string) string
}
type wslKey struct{}
type wslSource struct{ name, boot string }

var wslPipe = regexp.MustCompile(`^([1-9][0-9]{0,8}):pipe:\[([1-9][0-9]{0,19})\]$`)

// SetWSL limits origin checks to distributions where the user installed
// this skill. Merely receiving a distribution name must never launch it.
func (b *Broker) SetWSL(names []string) {
	b.mu.Lock()
	b.wsl = wslSupport{names: slices.Clone(names), lineage: wsl.RequestLineage}
	b.mu.Unlock()
}

func (b *Broker) wslContext(ctx context.Context, r *http.Request) (context.Context, bool) {
	names := r.Header.Values(wslHeader)
	peers := r.Header.Values(wslPeerHeader)
	if r.TLS == nil || len(names) != 1 || len(peers) != 1 || !visibleText(names[0], 128) {
		return ctx, false
	}
	name := names[0]
	b.mu.Lock()
	support := b.wsl
	b.mu.Unlock()
	if !slices.Contains(support.names, name) {
		return ctx, false
	}
	// A Windows process above the interop shim is never the Linux agent.
	ctx = context.WithValue(ctx, peerKey{}, processIdentity{})
	pipe := wslPipe.FindStringSubmatch(peers[0])
	if pipe == nil {
		return ctx, true
	}
	output := support.lineage(name, pipe[1], pipe[2])
	return withWSLLineage(ctx, name, pipe[1], output), true
}

func withWSLLineage(ctx context.Context, name, pid, output string) context.Context {
	boot, rest, ok := strings.Cut(output, "\n")
	if !ok || !uuidPattern.MatchString(boot) {
		return ctx
	}
	first, err := strconv.Atoi(pid)
	if err != nil {
		return ctx
	}
	lines := strings.SplitSeq(rest, "\n")
	records := make(map[int]string)
	for line := range lines {
		raw, _, _ := strings.Cut(line, " ")
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 1 || len(records) >= 12 {
			break
		}
		if _, exists := records[id]; exists {
			return ctx
		}
		records[id] = line
	}
	if _, _, started := linuxProcessInfo(records[first]); started <= 0 {
		return ctx
	}
	ctx = context.WithValue(ctx, wslKey{}, wslSource{name, boot})
	var child int64
	owner, ok := agentAncestor(first, func(id int) (string, int, int64) {
		command, parent, started := linuxProcessInfo(records[id])
		if child > 0 && started > child {
			return "", 0, 0
		}
		child = started
		return command, parent, started
	})
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, peerKey{}, owner)
}
