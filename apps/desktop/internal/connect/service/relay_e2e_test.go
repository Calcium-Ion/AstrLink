package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/relayclient"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
)

// Inherit only OS dependencies. The process must never see the developer's
// home, desktop configuration, or operator credentials.
func sidecarEnvironment(home, goos string) []string {
	env := []string{"HOME=" + home, "LANG=C", "GORACE=halt_on_error=1"}
	if goos == "windows" {
		env = append(env, "USERPROFILE="+home)
		for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "PATHEXT", "COMSPEC", "ProgramData"} {
			if val, ok := os.LookupEnv(key); ok {
				env = append(env, key+"="+val)
			}
		}
	}
	return env
}

// Only fixed diagnostics may appear in the test log.
func startupDiagnostic(stderr []byte) string {
	for _, msg := range []string{"unable to bind", "bind: invalid argument", "permission denied", "access is denied", "database is locked", "no such file or directory", "DATA RACE"} {
		if bytes.Contains(stderr, []byte(msg)) {
			return msg
		}
	}
	return "no recognized diagnostic"
}

func relaySource() (string, error) {
	dir, explicit := os.LookupEnv("ASTRLINK_RELAY_SOURCE")
	if !explicit {
		dir = filepath.Join("../../../../../..", "astrlink-relay")
	}
	if dir == "" {
		return "", errors.New("empty ASTRLINK_RELAY_SOURCE")
	}
	info, err := os.Stat(dir)
	if !explicit && errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || !info.IsDir() {
		return "", errors.New("invalid relay source directory")
	}
	if info, err = os.Stat(filepath.Join(dir, "cmd", "astrlink-relay")); err != nil || !info.IsDir() {
		return "", errors.New("missing relay command")
	}
	return dir, nil
}

func liveRelay(t *testing.T) Config {
	t.Helper()
	dir, err := relaySource()
	must(t, err)
	if dir == "" {
		t.Skip("relay checkout unavailable")
	}
	host := startLiveRelay(t, buildSidecar(t, dir, "astrlink-relay"))
	option := relayclient.WithLoopbackForTest(nil)
	tunnel, err := relayclient.NewTunnelClient("ws://"+host, option)
	must(t, err)
	box, err := relayclient.NewBoxClient("ws://"+host, option)
	must(t, err)
	return Config{Tunnel: tunnel, Box: box}
}

// The relay CLI rejects port zero. Let the child bind both ports, retrying
// only reported bind collisions. A health probe must return the exact body.
func startLiveRelay(t *testing.T, bin string) string {
	t.Helper()
	home := t.TempDir()
	ready, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	probe := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
attempt:
	for range 8 {
		host := fmt.Sprintf("127.0.0.1:%d", 20000+rand.IntN(12000))
		metrics := fmt.Sprintf("127.0.0.1:%d", 40000+rand.IntN(12000))
		ctx, cancel := context.WithCancel(t.Context())
		cmd := exec.CommandContext(ctx, bin, "-listen", host, "-metrics", metrics, "-box-store", "memory", "-room-seconds", "120")
		cmd.Dir = home
		cmd.Env = sidecarEnvironment(home, runtime.GOOS)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		cmd.Stdout = io.Discard
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		done := make(chan struct{})
		var exit error
		go func() { defer close(done); exit = cmd.Wait() }()
		t.Cleanup(func() {
			cancel()
			<-done
			if bytes.Contains(stderr.Bytes(), []byte("DATA RACE")) {
				t.Error("race detected in relay")
			}
		})
		for {
			select {
			case <-ready.Done():
				cancel()
				<-done
				t.Fatalf("relay did not become ready (%s)", startupDiagnostic(stderr.Bytes()))
			case <-done:
				cancel()
				reason := startupDiagnostic(stderr.Bytes())
				if reason == "unable to bind" {
					continue attempt
				}
				t.Fatalf("relay stopped: %v (%s)", exit, reason)
			case <-tick.C:
				req, err := http.NewRequestWithContext(ready, "GET", "http://"+host+"/healthz", nil)
				must(t, err)
				res, err := probe.Do(req)
				if err != nil {
					continue
				}
				body, err := io.ReadAll(io.LimitReader(res.Body, 16))
				res.Body.Close()
				if err != nil || res.StatusCode != http.StatusOK || string(body) != "ok\n" {
					continue
				}
				select {
				case <-done:
					continue
				default:
					return host
				}
			}
		}
	}
	t.Fatal("relay failed to bind after repeated collisions")
	return ""
}

func awaitRegistration(t *testing.T, n *network) {
	t.Helper()
	select {
	case <-n.registered:
	case <-n.ctx.Done():
		t.Fatal("registration stopped")
	case <-time.After(5 * time.Second):
		t.Fatal("relay did not acknowledge registration")
	}
}

func TestShortRelayReservation(t *testing.T) {
	cfg := liveRelay(t)
	now := time.Now()
	cfg.Clock.Now = func() time.Time { return now }
	a := newDevice(t, cfg, "primary")
	a.enable(t, "relay")
	invite, err := a.StartPairInvite(t.Context(), "restricted", group.DefaultScope(connect.Restricted))
	must(t, err)
	pending := a.snapshot(t).PendingPair
	if pending == nil || !invite.ExpiresAt.Equal(now.Add(120*time.Second)) || !pending.ExpiresAt.Equal(invite.ExpiresAt) {
		t.Fatal("ignored relay reservation lifetime")
	}
	_, err = a.CancelPair(t.Context())
	must(t, err)
}

func TestLiveRelay(t *testing.T) {
	cfg := liveRelay(t)
	if ip := optionalLAN(t); ip.IsValid() {
		cfg.AllowedLAN = []netip.Addr{ip}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	a, b, c := newDevice(t, cfg, "primary"), newDevice(t, cfg, "follower"), newDevice(t, cfg, "restricted")
	// Start relay-only so a learned direct route cannot bypass the real
	// tunnel under test. The third peer remains relay-only throughout.
	for _, d := range []*device{a, b, c} {
		_, err := d.UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(false)})
		must(t, err)
		d.enable(t, "relay")
	}
	pair(t, a, b, connect.Follower)
	pair(t, a, c, connect.Restricted)
	b.core.check(t, `{"doc":"primary"}`)
	snap := c.snapshot(t)
	if !snap.LocalConfirmBeforeSync || len(snap.PendingSyncProposals) != 1 || c.core.applied != 0 {
		t.Fatal("expected review")
	}
	_, err := c.ResolveSyncProposal(ctx, snap.PendingSyncProposals[0].ProposalID, true)
	must(t, err)
	if c.core.scope.Credentials || c.core.scope.Tokens {
		t.Fatal("restricted scope widened")
	}
	// The live registration must be claimed before any direct upgrade.
	awaitRegistration(t, b.s.net)
	plan, err := a.PlanBatchUpdate(ctx, "per_device", []string{b.id})
	must(t, err)
	if item := plan.Devices[0]; item.TargetVersion != "2.0.0" || item.Error != "" {
		t.Fatal("remote plan", item.Error)
	}
	if s := a.s.net.manager.Active(b.id); s == nil || s.Route != transport.Relay {
		t.Fatal("missing real relay tunnel")
	}
	result, err := a.StartBatchUpdate(ctx, "per_device", []string{b.id}, false)
	must(t, err)
	item := result.Devices[0]
	view := a.snapshot(t).Peers
	foundID := false
	for _, p := range view {
		if p.DeviceID == b.id && p.UpdateOperationID == item.OperationID {
			foundID = true
		}
	}
	if !foundID {
		t.Fatal("UI lost live update operation")
	}
	if item.State != "waiting" {
		t.Fatal("remote start", item.Error)
	}
	v, err := a.s.net.call(ctx, b.id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: item.OperationID})
	must(t, err)
	if v.(*connect.UpdateStatusResponse).Status != connect.OperationWaiting {
		t.Fatal("remote status")
	}
	_, err = a.CancelRemoteUpdate(ctx, b.id, item.OperationID)
	must(t, err)
	status, err := b.updater.Status(item.OperationID)
	must(t, err)
	if status.Status != connect.OperationCanceled {
		t.Fatal("remote cancel")
	}
	t.Log("paired both roles, reviewed restricted sync, exercised all update RPCs over a registered relay route")
	t.Run("LAN failover", func(t *testing.T) {
		if len(cfg.AllowedLAN) == 0 {
			t.Skip("private LAN interface unavailable")
		}
		// Both peers now learn each other's direct addresses. Keep B accepting
		// calls while measuring A's failover, otherwise a reverse dial can
		// replace either of the two sessions being asserted here.
		unlock, err := b.s.net.lockCall(ctx, a.id)
		must(t, err)
		defer unlock()
		for _, d := range []*device{a, b} {
			_, err = d.UpdateSettings(ctx, ConnectSettingsPatch{LAN: new(true)})
			must(t, err)
		}
		a.link(t, b)
		_, err = a.SetDeviceRoutePreference(ctx, b.id, "lan")
		must(t, err)
		_, err = a.s.net.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
		must(t, err)
		active := a.s.net.manager.Active(b.id)
		if active == nil || active.Route != transport.LAN {
			t.Fatal("direct management session missing")
		}
		_ = active.NetConn().Close()
		_, err = a.s.net.call(ctx, b.id, connect.StatusGet, connect.StatusGetRequest{})
		must(t, err)
		replacement := a.s.net.manager.Active(b.id)
		if replacement == nil {
			t.Fatal("LAN failure left no active session")
		}
		if replacement.Route != transport.Relay || replacement.Epoch <= active.Epoch {
			t.Fatalf("LAN failure at epoch %d (outbound=%v) switched to %s at epoch %d (outbound=%v)", active.Epoch, active.Outbound, replacement.Route, replacement.Epoch, replacement.Outbound)
		}
		t.Log("failed LAN stream replaced by an authenticated relay session")
	})
	// Read the encrypted object from the real HTTP store using W1 credentials.
	state, err := a.s.host.Snapshot(ctx)
	must(t, err)
	box, err := boxFor(state)
	state.GroupKeys.Clear()
	must(t, err)
	obj, err := cfg.Box.Get(ctx, box.id, box.read, "")
	must(t, err)
	if bytes.Contains(obj.Body, []byte("primary")) {
		t.Fatal("plaintext in mailbox")
	}
	if _, err = cfg.Box.Get(ctx, box.id, box.read, obj.ETag); err != relayclient.ErrNotModified {
		t.Fatal("conditional GET", err)
	}
	if _, err = cfg.Box.Put(ctx, box.id, box.write, nil, relayclient.PutOptions{IfMatch: `"stale"`}); err != relayclient.ErrConflict {
		t.Fatal("conditional PUT", err)
	}
	a.core.set(`{"doc":"box"}`)
	_, err = a.SyncNow(ctx, "")
	must(t, err)
	must(t, b.s.net.poll(ctx))
	b.core.check(t, `{"doc":"box"}`)
	t.Run("LAN Mesh", func(t *testing.T) {
		if len(cfg.AllowedLAN) == 0 {
			t.Skip("private LAN interface unavailable")
		}
		// Disable the relay entirely before exercising real TCP Mesh in both directions.
		a.enable(t, "direct_only")
		b.enable(t, "direct_only")
		a.link(t, b)
		b.link(t, a)
		a.core.set(`{"doc":"mesh"}`)
		_, err = a.SyncNow(ctx, b.id)
		must(t, err)
		b.core.check(t, `{"doc":"mesh"}`)
		if s := a.s.net.manager.Active(b.id); s == nil || s.Route != transport.LAN {
			t.Fatal("mesh route")
		}
		a.core.set(`{"doc":"pull"}`)
		_, err = a.SyncNow(ctx, c.id)
		if err == nil {
			t.Fatal("unexpected relay fallback")
		}
		_, err = b.SyncNow(ctx, a.id)
		must(t, err)
		b.core.check(t, `{"doc":"pull"}`)
		t.Log("verified encrypted mailbox, ETags and TCP Mesh push/pull with relay disabled")

	})
	if len(cfg.AllowedLAN) == 0 {
		a.core.set(`{"doc":"pull"}`)
	}
	_, err = b.Disable(ctx, false)
	must(t, err)
	_, err = c.Disable(ctx, false)
	must(t, err)
	a.enable(t, "relay")
	_, err = a.RemoveDevice(ctx, c.id)
	must(t, err)
	pending, err := a.s.host.PendingRekeys(ctx)
	must(t, err)
	if len(pending) != 0 {
		t.Fatal("rekey upload still pending")
	}
	obj, err = cfg.Box.Get(ctx, box.id, box.read, "")
	must(t, err)
	if !bytes.Contains(obj.Body, []byte("envelopes")) {
		t.Fatal("old mailbox has no beacon")
	}
	b.enable(t, "relay")
	c.enable(t, "relay")
	if b.snapshot(t).KeyGen != 2 || a.snapshot(t).KeyGen != 2 || c.snapshot(t).KeyGen != 1 {
		t.Fatal("incorrect migration")
	}
	b.core.check(t, `{"doc":"pull"}`)
	if err := c.s.net.poll(ctx); err != connect.Revoked {
		t.Fatal("revoked mailbox admission", err)
	}
	if !c.snapshot(t).Paused {
		t.Fatal("revoked installation still running")
	}
	t.Run("LAN revoked", func(t *testing.T) {
		if len(cfg.AllowedLAN) == 0 {
			t.Skip("private LAN interface unavailable")
		}
		stale := checkpoint(t, c)
		defer stale.GroupKeys.Clear()
		addr := a.s.net.listeners[0].Address()
		raw, err := new(net.Dialer).DialContext(ctx, "tcp", addr.String())
		must(t, err)
		if _, err := crypto.DialGroup(ctx, raw, stale.Device, a.id, stale.GroupKey, stale.Manifest.Admit); err == nil {
			t.Fatal("revoked handshake accepted")
		}
	})
	t.Log("old mailbox migrated the offline follower, revoked member rejected")
	_, err = b.Disable(ctx, false)
	must(t, err)
	batch, err := a.StartBatchUpdate(ctx, "latest_stable", []string{b.id}, true)
	must(t, err)
	if !batch.Devices[0].Queued || batch.Devices[0].Error != "" {
		t.Fatal("missing offline intent", batch.Devices[0].Error)
	}
	b.enable(t, "relay")
	must(t, b.s.net.poll(ctx))
	b.updater.mu.Lock()

	ok := b.updater.starts == 2 && b.updater.last.OperationID == batch.Devices[0].OperationID
	b.updater.mu.Unlock()
	if !ok {
		t.Fatal("queued update missing or repeated")
	}
	t.Log("offline update intent executed once")
	// Simulate a primary which has forgotten its volatile queue. Its peer
	// already consumed the signed mailbox intent.
	a.s.mu.Lock()
	clear(a.s.queue)
	a.s.mu.Unlock()
	op := batch.Devices[0].OperationID
	_, err = a.CancelRemoteUpdate(ctx, b.id, op)
	must(t, err)
	canceled, err := b.updater.Status(op)
	must(t, err)
	if canceled.Status != connect.OperationCanceled {
		t.Fatal("cancel only deleted the consumed intent")
	}
	t.Run("relay inbound online rekey with mailbox off", func(t *testing.T) {
		cfg.AllowedLAN = nil
		x, y := newDevice(t, cfg, "inviter"), newDevice(t, cfg, "joining")
		for _, d := range []*device{x, y} {
			_, err := d.UpdateSettings(ctx, ConnectSettingsPatch{SyncBoxEnabled: new(false)})
			must(t, err)
			d.enable(t, "relay")
		}
		events := make(chan string, 1)
		x.s.OnSnapshotChanged(func(v ConnectSnapshot) {
			if v.PendingPair != nil && v.PendingPair.Code != "" {
				select {
				case events <- v.PendingPair.Code:
				default:
				}
			}
		})
		pair(t, x, y, connect.Follower)
		select {
		case code := <-events:
			if len(code) != 6 {
				t.Fatal("invalid SAS event")
			}
		case <-ctx.Done():
			t.Fatal("missing SAS event")
		}
		_, err := y.s.net.call(ctx, x.id, connect.StatusGet, connect.StatusGetRequest{})
		must(t, err)
		if s := x.s.net.manager.Active(y.id); s == nil || s.Outbound || s.Route != transport.Relay {
			t.Fatal("expected inbound relay")
		}
		_, err = x.ManualRekey(ctx)
		must(t, err)
		if y.snapshot(t).KeyGen != 2 {
			t.Fatal("online rekey lost without mailbox")
		}
	})
	t.Run("never-created mailbox after restart", func(t *testing.T) {
		config := cfg
		config.AllowedLAN = nil
		config.Directory = t.TempDir()
		config.DeviceName = "offline"
		config.Vault = new(testVault)
		old, err := New(config)
		must(t, err)
		defer old.Close()
		_, err = old.Bridge().Enable(ctx, "direct_only")
		must(t, err)
		must(t, old.host.CreateGroup(ctx))
		state, err := old.host.Snapshot(ctx)
		must(t, err)
		original, err := boxFor(state)
		state.GroupKeys.Clear()
		must(t, err)
		_, err = old.Bridge().ManualRekey(ctx)
		must(t, err)
		old.Close()
		resumed, err := New(config)
		must(t, err)
		defer resumed.Close()
		_, err = resumed.Bridge().Enable(ctx, "relay")
		must(t, err)
		obj, err := config.Box.Get(ctx, original.id, original.read, "")
		must(t, err)
		if !bytes.Contains(obj.Body, []byte("envelopes")) {
			t.Fatal("missing old-key beacon")
		}
		pending, err := resumed.host.PendingRekeys(ctx)
		must(t, err)
		if len(pending) != 0 {
			t.Fatal("pending upload after restart")
		}
		must(t, config.Box.Delete(ctx, original.id, original.write, obj.ETag))
		if _, err := config.Box.Head(ctx, original.id, original.read); err != relayclient.ErrNotFound {
			t.Fatal("conditional delete", err)
		}
	})
}

func TestSidecarEnvironment(t *testing.T) {
	invalidDirs := []string{"", filepath.Join(t.TempDir(), "absent"), t.TempDir()}
	for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "PATHEXT", "COMSPEC", "ProgramData"} {
		t.Setenv(key, "system")
	}
	t.Setenv("UNRELATED", "not-inherited")
	env := sidecarEnvironment("sandbox", "windows")
	for _, item := range []string{"HOME=sandbox", "USERPROFILE=sandbox", "SystemRoot=system", "WINDIR=system", "TEMP=system", "TMP=system", "PATHEXT=system", "COMSPEC=system", "ProgramData=system"} {
		if !slices.Contains(env, item) {
			t.Error("missing Windows process dependency", item)
		}
	}
	if slices.Contains(env, "UNRELATED=not-inherited") {
		t.Fatal("unexpected inherited environment")
	}
	for _, path := range invalidDirs {
		t.Setenv("ASTRLINK_RELAY_SOURCE", path)
		if _, err := relaySource(); err == nil {
			t.Fatal("invalid explicit relay path skipped")
		}
	}
	if startupDiagnostic([]byte("sensitive: unable to bind")) != "unable to bind" || startupDiagnostic([]byte("sensitive")) != "no recognized diagnostic" {
		t.Fatal("unfiltered child stderr")
	}
	if startupDiagnostic([]byte("listen unix /sensitive/data/control.sock: bind: invalid argument")) != "bind: invalid argument" {
		t.Fatal("missing or unfiltered socket bind diagnostic")
	}
}
