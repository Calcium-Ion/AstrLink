package credentialbroker

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

const fixtureBoot = "11111111-1111-4111-8111-111111111111"

func fixtureProcess(pid, name, parent string, started int) string {
	return fmt.Sprintf("%s (%s) S %s%s %d\n", pid, name, parent, strings.Repeat(" 0", 17), started)
}

func TestWSLSessionIsolation(t *testing.T) {
	b := &Broker{}
	name := "Ubuntu"
	proc := fixtureProcess("101", "sh", "42", 100) + fixtureProcess("42", "claude", "1", 99)
	boot := fixtureBoot
	b.wsl = wslSupport{names: []string{"Ubuntu", "Debian"}, lineage: func(distro, pid, pipe string) string {
		if distro != name || pid != "101" || pipe != "12345" {
			return ""
		}
		return boot + "\n" + proc
	}}
	native := context.WithValue(t.Context(), peerKey{}, processIdentity{42, 99, "claude"})
	scope := func(thread, pipe string) cacheScope {
		t.Helper()
		r := httptest.NewRequest("GET", "/basic/api.example.com/v1/balance", nil)
		r.TLS = &tls.ConnectionState{}
		r.Header.Set(wslHeader, name)
		r.Header.Set(wslPeerHeader, pipe)
		r.Header.Set(sessionHeaderPrefix+"claude", thread)
		ctx, allowed := b.wslContext(native, r)
		if allowed != (name != "Unknown") {
			t.Fatal("unexpected WSL install status")
		}
		if !allowed {
			return cacheScope{}
		}
		return requestScope(r.WithContext(ctx), "api.example.com", "basic")
	}
	const peer = "101:pipe:[12345]"
	first := scope(fixtureBoot, peer)
	if first.label() == "" || scope(fixtureBoot, peer) != first {
		t.Fatal("stable WSL session not recognized")
	}
	if scope("21111111-1111-4111-8111-111111111111", peer) == first {
		t.Fatal("shared across threads")
	}
	if scope(fixtureBoot, "101:pipe:[67890]").label() != "" || scope(fixtureBoot, "invalid").label() != "" {
		t.Fatal("unverified caller reused native identity")
	}
	name = "Debian"
	if next := scope(fixtureBoot, peer); next.label() == "" || next == first {
		t.Fatal("shared across distributions")
	}
	name = "Ubuntu"
	boot = "22222222-2222-4222-8222-222222222222"
	if scope(fixtureBoot, peer) == first {
		t.Fatal("shared after VM restart")
	}
	name = "Unknown"
	if scope(fixtureBoot, peer).label() != "" {
		t.Fatal("uninstalled distribution")
	}
}
