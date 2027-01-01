package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/service"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
)

type inputTestReview struct {
	ctx    context.Context
	view   credentialbroker.BrokerApproval
	review credentialbroker.Review
}

type inputTestWindows struct {
	opened chan inputTestReview
	failed atomic.Int32
}

func (w *inputTestWindows) PresentCredentialApproval(_ context.Context, _ credentialbroker.BrokerApproval, review credentialbroker.Review) {
	w.failed.Add(1)
	review.Unavailable()
}

func (w *inputTestWindows) ReserveRemoteApproval(ctx context.Context, v credentialbroker.BrokerApproval, r credentialbroker.Review) (func(), bool) {
	return func() { w.opened <- inputTestReview{ctx, v, r} }, false
}

type inputTestVault struct {
	mu   sync.Mutex
	data []byte
}

func (v *inputTestVault) Get(string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.data == nil {
		return nil, keystore.ErrNotFound
	}
	return bytes.Clone(v.data), nil
}
func (v *inputTestVault) Set(_ string, data []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	clear(v.data)
	v.data = bytes.Clone(data)
	return nil
}

func inputCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Use separate temporary vaults and direct, authenticated Connect sessions.
// As in the service's direct transport tests, use only a private LAN address
// assigned to this host. No discovery, relay, or external upstream is needed.
func inputNetwork(t *testing.T, ctx context.Context, primary ...inputWindows) (*inputCoordinator, *inputTestWindows) {
	t.Helper()
	list, err := transport.SystemInterfaces()
	inputCheck(t, err)
	var ip netip.Addr
	for _, nic := range list {
		for _, p := range nic.Prefixes {
			if r, err := transport.Classify(p.Addr()); err == nil && r == transport.LAN && p.Addr().Is4() {
				ip = p.Addr()
				break
			}
		}
		if ip.IsValid() {
			break
		}
	}
	if !ip.IsValid() {
		t.Skip("private LAN interface unavailable")
	}
	newStore := func(name string) *store.Store {
		h, err := store.Open(ctx, t.TempDir(), name, new(inputTestVault))
		inputCheck(t, err)
		t.Cleanup(func() { inputCheck(t, h.Close()) })
		return h
	}
	hosts := []*store.Store{newStore("primary-0")}
	inputCheck(t, hosts[0].CreateGroup(ctx))
	origin := newStore("Build Laptop")
	for i := 1; i <= len(primary); i++ {
		peer, role := origin, connect.Follower
		if i < len(primary) {
			peer, role = newStore("primary-1"), connect.Primary
		}
		state, err := hosts[0].Snapshot(ctx)
		inputCheck(t, err)
		defer state.GroupKeys.Clear()
		p, err := peer.Snapshot(ctx)
		inputCheck(t, err)
		defer p.GroupKeys.Clear()
		history, err := hosts[0].ActiveHistory(ctx, state.Manifest.KeyGen)
		inputCheck(t, err)
		next, err := state.Manifest.Add(state.Device.Identity, group.Member{PublicDevice: p.Device.Public(), Role: role, Scope: group.DefaultScope(role)})
		inputCheck(t, err)
		for _, h := range hosts {
			inputCheck(t, h.CommitManifest(ctx, next))
		}
		if role == connect.Follower {
			clear(state.GroupWriteSecret[:])
		}
		inputCheck(t, peer.Join(ctx, next, state.GroupKeys, state.Device.Identity.DeviceID(), history...))
		hosts = append(hosts, peer)
	}
	start := func(h *store.Store, w inputWindows, port uint16) *inputCoordinator {
		c := &inputCoordinator{windows: w}
		s, err := service.New(service.Config{Store: h, AllowedLAN: []netip.Addr{ip}, Port: port, RemoteInputHandler: c})
		inputCheck(t, err)
		t.Cleanup(s.Close)
		_, err = s.Bridge().Enable(ctx, "direct_only")
		inputCheck(t, err)
		c.service.Store(s)
		return c
	}
	for i, w := range primary {
		listener, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
		inputCheck(t, err)
		addr := listener.Addr().(*net.TCPAddr).AddrPort()
		inputCheck(t, listener.Close())
		c := start(hosts[i], w, addr.Port())
		snap, err := c.service.Load().Bridge().UpdateSettings(ctx, service.ConnectSettingsPatch{LocalAllowRemoteInputApproval: new(true)})
		inputCheck(t, err)
		inputCheck(t, origin.UpdatePeerRoutes(ctx, snap.LocalDeviceID, []netip.AddrPort{addr}, time.Time{}))
	}
	headless := new(inputTestWindows)
	c := start(origin, headless, 0)
	s := c.service.Load()
	// A hello can mark the peer online before input capability negotiation.
	// Wait for a subsequent status exchange on every direct session.
	ready := make(chan struct{})
	seen := make(map[string]time.Time)
	var once sync.Once
	s.OnSnapshotChanged(func(v service.ConnectSnapshot) {
		count := 0
		for _, p := range v.Peers {
			if p.ActiveRoute != transport.LAN || p.LastSeenAt == nil {
				continue
			}
			if first, ok := seen[p.DeviceID]; !ok {
				seen[p.DeviceID] = *p.LastSeenAt
			} else if p.LastSeenAt.After(first) {
				count++
			}
		}
		if count == len(primary) {
			once.Do(func() { close(ready) })
		} else if len(seen) == len(primary) {
			_, _ = s.Bridge().GetSnapshot(ctx)
		}
	})
	select {
	case <-ready:
		s.OnSnapshotChanged(nil)
	case <-ctx.Done():
		t.Fatal("input session negotiation", ctx.Err())
	}
	return c, headless
}

func inputBroker(t *testing.T, c *inputCoordinator) (string, *credentialbroker.Broker) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "w11-")
	inputCheck(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	b, err := credentialbroker.Open(dir, nil, c.present, nil)
	inputCheck(t, err)
	t.Cleanup(b.Close)
	return filepath.Join(dir, "api.sock"), b
}

// Run an innocuous, status-only command through the actual local broker.
func requestInput(ctx context.Context, path string) <-chan string {
	result := make(chan string, 1)
	go func() {
		tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		}}
		defer tr.CloseIdleConnections()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v2/input", strings.NewReader(`{"request":{"reason":"Sort locally","fields":[{"id":"line","type":"secret","label":"Line"}],"target":{"type":"process","program":"sort","stdin":{"field":"line"}}}}`))
		if err != nil {
			result <- "request failed"
			return
		}
		req.Header.Set("X-AstrLink-Client", "local-skill")
		req.Header.Set("Content-Type", "application/json")
		res, err := tr.RoundTrip(req)
		if err != nil {
			result <- "disconnected"
			return
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			result <- "read failed"
			return
		}
		result <- strings.TrimSpace(string(data))
	}()
	return result
}

func TestInputFollowerNativePrimary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	router := bridge.NewRouter()
	var windows *ui.App
	app := commandApp(t, router, func(a *shell.App) error {
		windows = ui.New(host.New())
		return a.RegisterWindowMethods()
	})
	c, headless := inputNetwork(t, ctx, windows)
	socket, b := inputBroker(t, c)
	for _, action := range []string{"allow", "deny", "close"} {
		result := requestInput(ctx, socket)
		app.WaitUntil(3*time.Second, func() bool {
			select {
			case got := <-result:
				t.Fatal("finished before remote review", got)
			default:
			}
			return len(app.Notifications) == 1
		})
		if b.Pending() == nil || !strings.Contains(app.Notifications[0].Title, "Build Laptop") {
			t.Fatal("lost pending request or manifest identity")
		}
		app.PressNotification(app.Notifications[0].ID)
		app.WaitUntil(3*time.Second, func() bool { return len(app.Surfaces()) == 1 })
		w := app.Surface("id:credential.root")
		if !w.Exists("id:credential.remote") || !w.Find("id:credential.allow").Props.Disabled {
			t.Fatal("missing command warning or consent")
		}
		want := `{"error":"denied"}`
		switch action {
		case "allow":
			w.Type("id:credential.field.0", "sample")
			w.Press("id:credential.trust")
			w.Press("id:credential.allow")
			want = `{"exit_code":0}`
		case "deny":
			w.Press("id:credential.deny")
		case "close":
			w.Close()
		}
		var got string
		app.WaitUntil(3*time.Second, func() bool {
			select {
			case got = <-result:
			default:
			}
			return got != "" && len(app.Surfaces()) == 0 && len(app.Notifications) == 0 && app.Badge == 0
		})
		if got != want || b.Pending() != nil {
			t.Fatal("wrong result or pending review", action, got)
		}
	}
	// A primary with an active local prompt must reject the remote send.
	// With the origin headless this is also the last possible approver.
	local, stop := context.WithCancel(ctx)
	defer stop()
	windows.PresentCredentialApproval(local, credentialbroker.BrokerApproval{
		ID: "local", Host: "example.org", Scheme: "bearer", Sources: []string{"manual"},
	}, credentialbroker.Review{Dismiss: stop})
	app.WaitUntil(3*time.Second, func() bool { return len(app.Notifications) == 1 })
	app.PressNotification(ui.CredentialApprovalPrefix + "local")
	app.WaitUntil(3*time.Second, func() bool { return len(app.Surfaces()) == 1 })
	w := app.Surface("id:credential.root")
	w.Type("id:credential.secret", "local fixture")
	result := requestInput(ctx, socket)
	var got string
	app.WaitUntil(3*time.Second, func() bool {
		select {
		case got = <-result:
			return true
		case <-local.Done():
			t.Fatal("lost local review")
		default:
		}
		return false
	})
	if got != `{"error":"denied"}` || w.Find("id:credential.secret").Text != "local fixture" || len(app.Notifications) != 0 || len(app.Surfaces()) != 1 {
		t.Fatal("busy primary replaced local review or stranded requester")
	}
	stop()
	app.WaitUntil(3*time.Second, func() bool { return len(app.Surfaces()) == 0 && app.Badge == 0 })
	if headless.failed.Load() != 4 {
		t.Fatal("origin display was not attempted")
	}
}

func TestInputMultiplePrimaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	first, other := &inputTestWindows{opened: make(chan inputTestReview, 1)}, &inputTestWindows{opened: make(chan inputTestReview, 1)}
	c, _ := inputNetwork(t, ctx, first, other)
	socket, b := inputBroker(t, c)
	for _, action := range []string{"dismiss", "deny", "allow"} {
		result := requestInput(ctx, socket)
		next := func(w *inputTestWindows) inputTestReview {
			t.Helper()
			select {
			case r := <-w.opened:
				return r
			case got := <-result:
				t.Fatal("broker ended before presentation", got)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			return inputTestReview{}
		}
		x, y := next(first), next(other)
		if x.view.RemoteDeviceRole != "follower" || x.view.RemoteDeviceName != "Build Laptop" || x.view.RemoteFingerprint == "" || x.view.ID == y.view.ID {
			t.Fatal("missing manifest binding")
		}
		allow := credentialbroker.BrokerAnswer{Source: "manual", TrustProgram: true, Values: []string{"sample"}}
		deny := credentialbroker.BrokerAnswer{Source: "deny"}
		want := `{"exit_code":0}`
		switch action {
		case "dismiss":
			x.review.Dismiss()
			select {
			case <-x.ctx.Done():
			case <-y.ctx.Done():
				t.Fatal("dismiss closed sibling")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if b.Pending() == nil || y.ctx.Err() != nil {
				t.Fatal("peer dismissal canceled broker")
			}
			inputCheck(t, y.review.Decide(allow))
		case "deny":
			inputCheck(t, x.review.Decide(deny))
			want = `{"error":"denied"}`
		case "allow":
			inputCheck(t, x.review.Decide(allow))
		}
		select {
		case got := <-result:
			if got != want {
				t.Fatal("incorrect broker result", action, got)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case <-y.ctx.Done():
		case <-ctx.Done():
			t.Fatal("losing approval remained open")
		}
		if err := y.review.Decide(deny); !errors.Is(err, connect.Expired) {
			t.Fatal("accepted late answer", err)
		}
	}
}

func TestInputCoordinatorNoAvailableDisplay(t *testing.T) {
	for _, ready := range []bool{false, true} {
		w := new(inputTestWindows)
		c := &inputCoordinator{windows: w}
		if ready {
			s, err := service.New(service.Config{Directory: t.TempDir(), DeviceName: "offline", Vault: lockedConnectVault{}})
			inputCheck(t, err)
			t.Cleanup(s.Close)
			c.service.Store(s)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c.present(ctx, credentialbroker.BrokerApproval{}, credentialbroker.Review{Dismiss: cancel})
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
			t.Fatal("stranded review without local display or peers")
		}
		if w.failed.Load() != 1 {
			t.Fatal("did not try local window")
		}
	}
}

func TestInputCoordinatorAnswerOwnership(t *testing.T) {
	w := &inputTestWindows{opened: make(chan inputTestReview, 1)}
	c := inputCoordinator{windows: w}
	r := credentialbroker.BrokerApproval{ID: strings.Repeat("a", 32), RemoteDeviceName: "origin", RemoteDeviceID: "id",
		Scheme: "basic", Sources: []string{"manual"}, Fields: []credentialbroker.InputField{{Type: "secret", Label: "Token", Header: "X-Token"}}}
	req := connect.InputRequestBody{RequestID: r.ID, KeyGen: 1}
	var calls int
	var buffers [][]byte
	answer := func(a connect.InputAnswerBody) error {
		calls++
		if a.Decision != "allow" || a.Manual == nil || len(a.Manual.Values) != 1 {
			t.Fatal("unexpected answer")
		}
		buffers = [][]byte{a.Manual.Username, a.Manual.Secret, a.Manual.Values[0]}
		return context.Canceled
	}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		present, busy := c.ReserveRemoteInput(ctx, req, r, answer)
		if busy || present == nil || len(w.opened) != 0 {
			t.Fatal("reservation failed or presented before ACK")
		}
		present()
		p := <-w.opened
		if cancelled {
			cancel()
		}
		err := p.review.Decide(credentialbroker.BrokerAnswer{Source: "manual", Username: "name", Secret: "example", Values: []string{"entry"}})
		if cancelled && err != connect.Expired || !cancelled && err != context.Canceled || (p.ctx.Err() != nil) != cancelled {
			t.Fatal("wrong display lifetime", err)
		}
	}
	if calls != 1 || len(buffers) != 3 {
		t.Fatal("spurious submission")
	}
	for _, buf := range buffers {
		if len(buf) == 0 || !bytes.Equal(buf, make([]byte, len(buf))) {
			t.Fatal("manual buffer retained after callback")
		}
	}
}

func TestRemoteDenyFailureKeepsWindow(t *testing.T) {
	var windows *ui.App
	app := commandApp(t, bridge.NewRouter(), func(a *shell.App) error {
		windows = ui.New(host.New())
		return a.RegisterWindowMethods()
	})
	c := inputCoordinator{windows: windows}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := credentialbroker.BrokerApproval{ID: strings.Repeat("a", 32), RemoteDeviceName: "Laptop", RemoteDeviceRole: "follower",
		RemoteDeviceID: "id", Host: "example.org", Scheme: "bearer", Sources: []string{"manual"}}
	req := connect.InputRequestBody{RequestID: r.ID, KeyGen: 1}
	var attempts atomic.Int32
	release := make(chan struct{})
	show, busy := c.ReserveRemoteInput(ctx, req, r, func(a connect.InputAnswerBody) error {
		if a.Decision != "deny" || a.Manual != nil {
			t.Error("unexpected answer")
		}
		if attempts.Add(1) == 1 {
			select {
			case <-release:
				return context.DeadlineExceeded
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	if busy || show == nil {
		t.Fatal("remote admission failed")
	}
	show()
	app.WaitUntil(time.Second, func() bool { return len(app.Notifications) == 1 })
	app.PressNotification(app.Notifications[0].ID)
	app.WaitUntil(time.Second, func() bool { return len(app.Surfaces()) == 1 })
	w := app.Surface("id:credential.root")
	w.Press("id:credential.deny")
	app.WaitUntil(time.Second, func() bool { return attempts.Load() == 1 })
	if app.Badge != 1 || !w.Find("id:credential.deny").Props.Disabled {
		t.Fatal("lost pending review during delivery")
	}
	close(release)
	app.WaitUntil(time.Second, func() bool {
		if len(app.Surfaces()) == 0 || app.Badge != 1 {
			t.Fatal("delivery failure closed the review")
		}
		return w.Exists("id:credential.error") && !w.Find("id:credential.deny").Props.Disabled
	})
	if _, busy := windows.ReserveRemoteApproval(ctx, credentialbroker.BrokerApproval{ID: "other"}, credentialbroker.Review{}); !busy {
		t.Fatal("delivery failure released the slot")
	}
	w.Press("id:credential.deny")
	app.WaitUntil(time.Second, func() bool { return len(app.Surfaces()) == 0 && app.Badge == 0 })
	if attempts.Load() != 2 {
		t.Fatal("expected exactly one retry")
	}
}
