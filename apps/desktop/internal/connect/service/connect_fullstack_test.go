package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/updatearchive"
	"github.com/QuantumNous/astrlink/desktop/internal/updates"
)

// Build from the same worktree as the desktop. Propagate the race detector
// into the child processes when running the suite with -race.
func buildSidecar(t *testing.T, dir, name string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name)
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	args := []string{"build", "-mod=readonly", "-o", bin}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", append(args, "./cmd/"+name)...)
	cmd.Dir = dir
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v %s", name, err, data)
	}
	return bin
}

// The same loopback client the desktop supervisor uses. Record only whether
// Core accepted a publication or a locally confirmed merge.
type liveCore struct {
	client          *control.Client
	url, token      string
	acks, approvals atomic.Int32
}

func (c *liveCore) Call(ctx context.Context, req control.Request) (control.Response, error) {
	res, err := c.client.Do(ctx, c.url, c.token, req)
	if err == nil && res.OK() {
		switch body := req.Body.(type) {
		case contract.ConnectSyncAckRequest:
			c.acks.Add(1)
		case contract.ConnectSyncApplyRequest:
			if body.ConfirmationMode && body.ExpectedApprovalDigest != "" {
				c.approvals.Add(1)
			}
		}
	}
	return res, err
}

func coreHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	// TMPDIR and the test name can exhaust sun_path (104 bytes on Darwin).
	// Leave room for the terminating NUL. Windows doesn't bind this socket.
	if runtime.GOOS == "windows" || len(filepath.Join(home, "data", "control.sock")) < 100 {
		return home
	}
	dir, err := os.MkdirTemp("/tmp", "al-c-*")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(dir)) })
	return dir
}

func startCore(t *testing.T, bin string) *liveCore {
	t.Helper()
	home := coreHome(t)
	var secret [32]byte
	rand.Read(secret[:])
	c := &liveCore{client: control.NewClient(), token: hex.EncodeToString(secret[:])}
	rand.Read(secret[:])
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	cmd := exec.CommandContext(ctx, bin, "--data-dir", filepath.Join(home, "data"), "--control-listen", "127.0.0.1:0", "--inference-listen", "127.0.0.1:0", "--control-token-stdin", "--kek-stdin")
	cmd.Dir = home
	cmd.Env = append(sidecarEnvironment(home, runtime.GOOS), "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Stdin = strings.NewReader(c.token + "\n" + hex.EncodeToString(secret[:]) + "\n")
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	ready := make(chan contract.ReadyEvent, 1)
	done := make(chan struct{})
	var exit error
	go func() {
		defer close(done)
		var event contract.ReadyEvent
		if json.NewDecoder(stdout).Decode(&event) == nil {
			ready <- event
		}
		_, _ = io.Copy(io.Discard, stdout)
		exit = cmd.Wait()
	}()
	t.Cleanup(func() {
		defer cancel()
		stop, finish := context.WithTimeout(context.Background(), 10*time.Second)
		defer finish()
		if c.url == "" || c.client.Shutdown(stop, c.url, c.token, "") != nil {
			cancel()
		}
		select {
		case <-done:
			if exit != nil {
				t.Errorf("Core process exit: %v", exit)
			}
		case <-stop.Done():
			cancel()
			<-done
			t.Error("Core shutdown stalled")
		}
	})
	select {
	case event := <-ready:
		if event.Event != "ready" || event.Validate() != nil {
			t.Fatal("bad Core readiness event")
		}
		c.url = event.ControlURL
	case <-done:
		t.Fatalf("Core exited before readiness: %v (%s)", exit, startupDiagnostic(stderr.Bytes()))
	case <-time.After(15 * time.Second):
		cancel()
		<-done
		t.Fatalf("Core did not become ready (%s)", startupDiagnostic(stderr.Bytes()))
	}
	// A fresh Core creates its own unrelated bootstrap token. Remove it
	// through the operator API so any live token on B or C came from A.
	for _, id := range c.tokenIDs(t) {
		c.request(t, "DELETE", "access-tokens/"+id, nil, "")
	}
	return c
}

func (c *liveCore) request(t *testing.T, method, path string, body any, etag string) control.Response {
	t.Helper()
	res, err := c.Call(t.Context(), control.Request{Method: method, Path: "/control/v1/" + path, Body: body, IfMatch: etag})
	if err != nil || !res.OK() {
		t.Fatalf("%s %s failed (HTTP %d)", method, path, res.Status)
	}
	return res
}

func (c *liveCore) tokenIDs(t *testing.T) []string {
	t.Helper()
	var list struct{ Items []struct{ ID string } }
	if json.Unmarshal(c.request(t, "GET", "access-tokens", nil, "").Body, &list) != nil || list.Items == nil {
		t.Fatal("invalid Core token list")
	}
	var ids []string
	for _, v := range list.Items {
		ids = append(ids, v.ID)
	}
	return ids
}

const policyPath = "policies/" + string(contract.DefaultPrivacyPolicyID)

func (c *liveCore) budget(t *testing.T, id, amount string) {
	t.Helper()
	c.request(t, "PUT", "pricing/services/"+id, map[string]any{
		"provider": "openai", "monthly_budget_usd": amount, "billing_day": 15, "time_zone": "UTC",
		"bindings": map[string]any{"gpt-4o": map[string]string{"provider": "openai", "model": "gpt-4o"}},
	}, "")
}

func (c *liveCore) seed(t *testing.T) (id, key, token string) {
	t.Helper()
	key = "sk-" + rand.Text()
	service := c.request(t, "POST", "services", map[string]any{
		"name": "Primary provider", "kind": "openai", "models": []string{"gpt-4o"},
		"http":         map[string]any{"base_url": "https://example.invalid/v1", "auth": map[string]string{"scheme": "bearer"}, "credential": map[string]string{"secret": key}},
		"capabilities": []any{map[string]any{"protocol": "openai.chat", "mode": "native", "streaming": true}},
	}, "")
	var provider struct{ ID string }
	if json.Unmarshal(service.Body, &provider) != nil || provider.ID == "" {
		t.Fatal("missing provider")
	}
	policy := c.request(t, "GET", policyPath, nil, "")
	c.request(t, "PATCH", policyPath, map[string]bool{"enabled": true}, policy.ETag)
	c.budget(t, provider.ID, "50")
	created := c.request(t, "POST", "access-tokens", map[string]string{"name": "Team token"}, "")
	var result struct {
		Token string `json:"access_token"`
	}
	if json.Unmarshal(created.Body, &result) != nil || result.Token == "" {
		t.Fatal("missing access token")
	}
	return provider.ID, key, result.Token
}

// Re-export every group from each real SQLite store through the host IPC,
// including groups that the receiving device is configured to skip. Compare
// entity payloads and secrets byte for byte, excluding local write counters.
type liveEntity struct {
	Document json.RawMessage
	Secret   []byte
	Deleted  bool
}
type liveGroups map[string]map[string]liveEntity

func readGroups(t *testing.T, c *liveCore, gid string) liveGroups {
	t.Helper()
	client := control.ConnectSync{Caller: c, GroupID: gid}
	export, err := client.Export(t.Context(), contract.DefaultSyncConfig().Scope)
	must(t, err)
	defer clear(export.DocumentJSON)
	var doc struct{ Entities liveGroups }
	if json.Unmarshal(export.DocumentJSON, &doc) != nil || doc.Entities == nil {
		t.Fatal("invalid Core export")
	}
	for _, rows := range doc.Entities {
		for id, row := range rows {
			if row.Deleted {
				delete(rows, id)
			}
		}
	}
	return doc.Entities
}

func checkGroups(t *testing.T, want, got liveGroups, restricted bool) {
	t.Helper()
	for _, kind := range []string{"service", "policy", "pricing_config", "service_credential", "service_key_credential", "service_proxy_credential", "builtin_tool_credential", "access_token"} {
		rows, ok := got[kind]
		if !ok {
			t.Fatalf("missing %s scope", kind)
		}
		if restricted && (strings.HasSuffix(kind, "credential") || kind == "access_token") {
			if len(rows) != 0 {
				t.Fatalf("restricted Core saved %s", kind)
			}
			continue
		}
		if len(rows) != len(want[kind]) {
			t.Fatalf("different %s count", kind)
		}
		for id, row := range want[kind] {
			other, ok := rows[id]
			if !ok || !bytes.Equal(row.Document, other.Document) || !bytes.Equal(row.Secret, other.Secret) {
				t.Fatalf("different %s payload", kind)
			}
		}
	}
}

// Only the external release origin is substituted. Serve a signed fixture
// through the normal release lookup and hold the download until P0 cancels it.
type releaseOrigin struct {
	manifest              []byte
	downloading, canceled chan struct{}
}

func (r *releaseOrigin) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	switch {
	case req.URL.Path == "/api/releases":
		body = []byte(`[{"tag_name":"v2.0.0","assets":[{"name":"update-linux-amd64.json","browser_download_url":"https://github.com/Calcium-Ion/AstrLink/releases/download/v2.0.0/update-linux-amd64.json"}]}]`)
	case strings.HasSuffix(req.URL.Path, "/update-linux-amd64.json"):
		body = r.manifest
	case strings.HasSuffix(req.URL.Path, "/astrlink-2.0.0-linux-amd64.tar.gz"):
		close(r.downloading)
		<-req.Context().Done()
		close(r.canceled)
		return nil, req.Context().Err()
	default:
		return nil, errors.New("unexpected release request")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: req}, nil
}

func liveUpdates(t *testing.T) (*updates.Manager, *releaseOrigin) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	archive := []byte("test archive")
	digest := sha256.Sum256(archive)
	manifest, err := json.Marshal(updatearchive.Manifest{
		Version: "2.0.0", URL: "https://github.com/Calcium-Ion/AstrLink/releases/download/v2.0.0/astrlink-2.0.0-linux-amd64.tar.gz",
		Size: int64(len(archive)), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, digest[:])),
	})
	must(t, err)
	origin := &releaseOrigin{manifest, make(chan struct{}), make(chan struct{})}
	p := prefs.Default(prefs.DefaultInferencePort)
	p.Updates.OfficialMirror = true
	manager := updates.NewManager(updates.Config{
		StateDir: t.TempDir(), CacheDir: t.TempDir(), CurrentVersion: "1.0.0", Target: "linux-amd64",
		PublicKey: base64.StdEncoding.EncodeToString(public), InstallSupported: true,
		ProbeInstall: func() updates.InstallCapability { return updates.InstallCapability{Mode: updates.Unattended} },
		Preferences:  func() prefs.Preferences { return p }, Updater: updates.ArchiveUpdater{},
		Transport: func(bool) http.RoundTripper { return origin },
	})
	return manager, origin
}

type stackDevice struct {
	*device
	ipc     *liveCore
	manager *updates.Manager
	release *releaseOrigin
}

func stackNode(t *testing.T, cfg Config, bin, name string) *stackDevice {
	t.Helper()
	ipc := startCore(t, bin)
	manager, release := liveUpdates(t)
	cfg.DeviceName = name
	cfg.Directory = t.TempDir()
	cfg.Vault = new(testVault)
	cfg.Sync = NewCoreSyncAdapter(ipc)
	cfg.Updater = NewCoordinatorAdapter(manager)
	s, err := New(cfg)
	must(t, err)
	t.Cleanup(s.Close)
	must(t, s.Resume(t.Context()))
	snap, err := s.Bridge().Enable(t.Context(), "relay")
	must(t, err)
	return &stackDevice{&device{Bridge: s.Bridge(), id: snap.LocalDeviceID}, ipc, manager, release}
}

func testRemoteUpdate(t *testing.T, a, b *stackDevice) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	awaitRegistration(t, b.s.net)
	ids := []string{b.id}
	plan, err := a.PlanBatchUpdate(ctx, "per_device", ids)
	must(t, err)
	if p := plan.Devices[0]; p.Error != "" || p.TargetVersion != "2.0.0" || p.Capability != connect.Unattended {
		t.Fatal("remote plan failed", p.Error)
	}
	if s := a.s.net.manager.Active(b.id); s == nil || s.Route != transport.Relay {
		t.Fatal("update did not use relay tunnel")
	}
	batch, err := a.StartBatchUpdate(ctx, "per_device", ids, false)
	must(t, err)
	item := batch.Devices[0]
	if item.Error != "" || item.State != "pending" || item.Queued {
		t.Fatal("remote start failed", item.Error)
	}
	select {
	case <-b.release.downloading:
	case <-ctx.Done():
		t.Fatal("P0 download did not start")
	}
	if st := b.manager.Coordinator().Status(); st.Source != updates.SourceRemote || st.OperationID != item.OperationID {
		t.Fatal("P0 did not own the operation")
	}
	status, err := a.s.net.call(ctx, b.id, connect.UpdateStatus, connect.UpdateStatusRequest{OperationID: item.OperationID})
	must(t, err)
	if st := status.(*connect.UpdateStatusResponse); st.OperationID != item.OperationID || st.Status != connect.OperationDownloading {
		t.Fatal("unexpected remote progress", st.Status)
	}
	snap, err := a.CancelRemoteUpdate(ctx, b.id, item.OperationID)
	must(t, err)
	select {
	case <-b.release.canceled:
	case <-ctx.Done():
		t.Fatal("P0 download was not canceled")
	}
	for _, p := range snap.Peers {
		if p.DeviceID == b.id && p.UpdateOperationID == item.OperationID && p.UpdateState == connect.OperationCanceled {
			return
		}
	}
	t.Fatal("missing canceled operation in snapshot")
}

func monitorTimers(t *testing.T) (transport.Clock, func() chan struct{}) {
	t.Helper()
	waits := make(chan chan struct{})
	clock := transport.Clock{Wait: func(ctx context.Context, d time.Duration) error {
		if d != monitorInterval {
			<-ctx.Done()
			return ctx.Err()
		}
		tick := make(chan struct{})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case waits <- tick:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick:
			return nil
		}
	}}
	return clock, func() chan struct{} {
		t.Helper()
		select {
		case tick := <-waits:
			return tick
		case <-time.After(15 * time.Second):
			t.Fatal("monitor timer did not arm")
			return nil
		}
	}
}

// Advance the independent peer and Core timers together. Both loops must
// rearm before tests inspect the results of a full periodic check.
func monitorClock(t *testing.T) (transport.Clock, func()) {
	t.Helper()
	clock, timer := monitorTimers(t)
	var peer, core chan struct{}
	return clock, func() {
		t.Helper()
		if peer == nil {
			peer, core = timer(), timer()
		}
		close(peer)
		close(core)
		peer, core = timer(), timer()
	}
}

func TestConnectCoreForgetAfterRollback(t *testing.T) {
	ctx := t.Context()
	ipc := startCore(t, buildSidecar(t, "../../../../../core", "astrlink-core"))
	core := NewCoreSyncAdapter(ipc)
	cfg := Config{Directory: t.TempDir(), DeviceName: "local", Vault: new(testVault), Sync: core, Clock: isolatedClock()}
	path := filepath.Join(cfg.Directory, "connect.db")
	initial := installation(t, cfg)
	_, err := initial.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	initial.Close()
	// Save the clean, ungrouped database. Restoring it after the vault
	// advances must never give the host a trusted group ID.
	old, err := os.ReadFile(path)
	must(t, err)
	defer clear(old)
	publish := func(s *Service) string {
		t.Helper()
		must(t, s.host.CreateGroup(ctx))
		snap, err := s.Bridge().GetSnapshot(ctx)
		must(t, err)
		export, err := core.Export(ctx, snap.GroupID, snap.LocalScope)
		must(t, err)
		defer clear(export.DocumentJSON)
		must(t, core.AckExport(ctx, export))
		return snap.GroupID
	}
	first := installation(t, cfg)
	must(t, first.Resume(ctx))
	previous := publish(first)
	first.Close()
	must(t, os.WriteFile(path, old, 0600))
	cold := installation(t, cfg)
	if !errors.Is(cold.Resume(ctx), store.ErrReviewRequired) {
		t.Fatal("rolled-back store did not require review")
	}
	review, err := cold.Bridge().GetSnapshot(ctx)
	must(t, err)
	if !review.ReviewRequired || review.GroupID != "" || review.Enabled {
		t.Fatal("unverified installation exposed a group or resumed")
	}
	// Core must still be pinned until the user explicitly confirms.
	res, err := ipc.Call(ctx, control.Request{Method: "GET", Path: "/control/v1/connect-sync/status?group_id=" + strings.Repeat("c", 32)})
	must(t, err)
	if res.Status != http.StatusConflict || !bytes.Contains(res.Body, []byte("group_mismatch")) {
		t.Fatal("missing old Core group pin")
	}
	_, err = cold.Bridge().Disable(ctx, true)
	must(t, err)
	_, err = cold.Bridge().Enable(ctx, "direct_only")
	must(t, err)
	if next := publish(cold); next == previous || ipc.acks.Load() != 2 {
		t.Fatal("replacement group failed to publish after recovery")
	}
}

// Exercise the persisted Connect policy even on machines without a relay.
func TestConnectCoreScope(t *testing.T) {
	ctx := t.Context()
	ipc := startCore(t, buildSidecar(t, "../../../../../core", "astrlink-core"))
	core := NewCoreSyncAdapter(ipc)
	s := installation(t, Config{Directory: t.TempDir(), Vault: new(testVault), DeviceName: "local", Sync: core, Clock: isolatedClock()})
	b := s.Bridge()
	local, err := b.Enable(ctx, "direct_only")
	must(t, err)
	must(t, s.host.CreateGroup(ctx))
	narrow := connect.SyncScope{Services: true}
	all := group.DefaultScope(connect.Primary)
	id := local.LocalDeviceID
	readConfig := func() contract.SyncConfig {
		t.Helper()
		var saved contract.SyncConfig
		must(t, json.Unmarshal(ipc.request(t, "GET", "sync/config", nil, "").Body, &saved))
		return saved
	}
	for _, kind := range []string{contract.SyncRemoteWebDAV, contract.SyncRemoteS3} {
		cfg := contract.DefaultSyncConfig()
		cfg.Remote.Kind, cfg.Remote.Endpoint = kind, "https://sync.example.test"
		ipc.request(t, "PUT", "sync/config", cfg, "")
		before := readConfig()
		_, err := b.SetDeviceScope(ctx, id, narrow)
		must(t, err)
		if readConfig() != before {
			t.Fatal("Connect changed another destination", kind)
		}
	}
	cfg := contract.SyncConfig{Enabled: true, Remote: contract.SyncRemote{Kind: contract.SyncRemoteConnect}, Scope: contract.SyncScope(narrow)}
	ipc.request(t, "PUT", "sync/config", cfg, "")
	check := func(want connect.SyncScope) {
		t.Helper()
		saved := readConfig()
		snap, err := b.GetSnapshot(ctx)
		must(t, err)
		if saved.Remote.Kind != contract.SyncRemoteConnect || saved.Scope != contract.SyncScope(want) || snap.LocalScope != want {
			t.Fatal("Core and local scope differ")
		}
	}
	snap, err := b.SetDeviceScope(ctx, id, narrow)
	must(t, err)
	check(narrow)
	gid := snap.GroupID
	if _, err := core.Status(ctx, gid, all); err == nil {
		t.Fatal("Core ignored its narrow scope")
	}
	_, err = b.SetDeviceScope(ctx, id, all)
	must(t, err)
	check(all)
	_, err = core.Status(ctx, gid, all)
	must(t, err)
	export, err := core.Export(ctx, gid, all)
	must(t, err)
	defer clear(export.DocumentJSON)
	must(t, core.AckExport(ctx, export))
	preview, err := core.Preview(ctx, gid, all, export.DocumentJSON)
	must(t, err)
	must(t, core.Apply(ctx, all, export.DocumentJSON, "connect", gid, preview.ApprovalDigest))
	_, err = b.UpdateSettings(ctx, ConnectSettingsPatch{LocalScope: &narrow})
	must(t, err)
	check(narrow)
	_, err = b.SetDeviceRole(ctx, id, "primary", nil)
	must(t, err)
	check(all)
	// The only primary cannot demote itself. Compensate Core's scope
	// change when the manifest edit fails.
	if _, err = b.SetDeviceRole(ctx, id, "restricted", nil); err == nil {
		t.Fatal("removed last primary")
	}
	check(all)
	// A different Core group pin must reject all local edits before save.
	must(t, core.ResetGroup(ctx, gid, strings.Repeat("a", 32)))
	if _, err = b.SetDeviceScope(ctx, id, narrow); err == nil {
		t.Fatal("scope override survived Core rejection")
	}
	if _, err = b.SetDeviceRole(ctx, id, "primary", &narrow); err == nil {
		t.Fatal("role scope survived Core rejection")
	}
	if _, err = b.UpdateSettings(ctx, ConnectSettingsPatch{LocalScope: &narrow}); err == nil {
		t.Fatal("settings scope survived Core rejection")
	}
	check(all)
}

func TestConnectFullStack(t *testing.T) {
	cfg := liveRelay(t)
	// This scenario verifies update delivery over the real relay after
	// reconnecting. A persisted LAN route would bypass that tunnel.
	cfg.Interfaces = func() ([]transport.Interface, error) { return nil, nil }
	bin := buildSidecar(t, "../../../../../core", "astrlink-core")
	clock, tick := monitorClock(t)
	cfg.Clock = clock
	a := stackNode(t, cfg, bin, "Primary A")
	cfg.Clock = isolatedClock()
	b := stackNode(t, cfg, bin, "Follower B")
	c := stackNode(t, cfg, bin, "Restricted C")
	ctx := t.Context()
	var err error
	pair(t, a.device, b.device, connect.Follower)
	pair(t, a.device, c.device, connect.Restricted)
	gid := a.snapshot(t).GroupID
	if gid == "" || gid != b.snapshot(t).GroupID || gid != c.snapshot(t).GroupID || c.snapshot(t).LocalScope != group.DefaultScope(connect.Restricted) {
		t.Fatal("missing role-bound grant")
	}
	// Force delivery through the real mailbox, excluding live peer pushes.
	for _, d := range []*stackDevice{b, c} {
		_, err = d.Disable(ctx, false)
		must(t, err)
	}
	before := readGroups(t, c.ipc, gid)
	_, err = a.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(false)})
	must(t, err)
	provider, key, token := a.ipc.seed(t)
	syncA := control.ConnectSync{Caller: a.ipc, GroupID: gid}
	pending, err := syncA.Status(ctx)
	must(t, err)
	if pending.PendingChanges == 0 {
		t.Fatal("Core did not observe local saves")
	}
	prior := a.ipc.acks.Load()
	tick()
	if a.ipc.acks.Load() != prior {
		t.Fatal("disabled automatic sync published a save")
	}
	// Publish the public categories first. The excluded key and token
	// must neither trigger an endless loop nor disappear on widening.
	narrow := group.DefaultScope(connect.Restricted)
	_, err = a.UpdateSettings(ctx, ConnectSettingsPatch{AutoSyncOnSave: new(true), LocalScope: &narrow})
	must(t, err)
	tick()
	tick()
	if a.ipc.acks.Load() != prior+1 {
		t.Fatal("narrow scope did not settle after one publication")
	}
	all := group.DefaultScope(connect.Primary)
	_, err = a.SetDeviceScope(ctx, a.id, all)
	must(t, err)
	tick()
	tick()
	revision := a.snapshot(t).SyncRevision
	published, err := syncA.Status(ctx)
	must(t, err)
	if revision == 0 || a.ipc.acks.Load() != prior+2 || published.PendingChanges != 0 {
		t.Fatal("Core publication was not acknowledged")
	}
	state := checkpoint(t, a.device)
	mailbox, err := boxFor(state)
	state.GroupKeys.Clear()
	must(t, err)
	obj, err := cfg.Box.Get(ctx, mailbox.id, mailbox.read, "")
	must(t, err)
	box, err := decodeBox(obj.Body)
	must(t, err)
	if box.Package == nil || box.Package.Header.SyncRevision != revision || box.Package.Signature.SignerDeviceID != a.id {
		t.Fatal("missing signed mailbox revision")
	}
	b.enable(t, "relay")
	c.enable(t, "relay")
	if b.snapshot(t).SyncRevision != revision {
		t.Fatal("follower did not pull the published revision")
	}
	want := readGroups(t, a.ipc, gid)
	if len(want["service"]) != 1 || !bytes.Contains(want["service"][provider].Document, []byte("Primary provider")) ||
		string(want["service_credential"][provider].Secret) != key || !bytes.Contains(want["policy"][string(contract.DefaultPrivacyPolicyID)].Document, []byte(`"enabled":true`)) ||
		!bytes.Contains(want["pricing_config"][provider].Document, []byte(`"monthly_budget_usd":"50"`)) {
		t.Fatal("incomplete source groups")
	}
	ids := a.ipc.tokenIDs(t)
	if len(ids) != 1 || string(want["access_token"][ids[0]].Secret) != token {
		t.Fatal("missing source token")
	}
	checkGroups(t, want, readGroups(t, b.ipc, gid), false)
	snap := c.snapshot(t)
	proposals := snap.PendingSyncProposals
	if len(proposals) != 1 || proposals[0].Revision != revision || proposals[0].Preview.ApprovalDigest != "" {
		t.Fatal("missing redacted approval")
	}
	checkGroups(t, before, readGroups(t, c.ipc, gid), false)
	status, err := control.ConnectSync{Caller: c.ipc, GroupID: gid}.Status(ctx)
	must(t, err)
	if status.LastAppliedRevision != 0 || len(c.ipc.tokenIDs(t)) != 0 ||
		!bytes.Contains(c.ipc.request(t, "GET", "services", nil, "").Body, []byte(`"items":[]`)) {
		t.Fatal("proposal changed Core before approval")
	}
	for _, d := range []*stackDevice{a, b, c} {
		raw, err := json.Marshal(d.snapshot(t))
		must(t, err)
		for _, secret := range []string{key, token} {
			for _, value := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret))} {
				if bytes.Contains(raw, []byte(value)) || bytes.Contains(obj.Body, []byte(value)) {
					t.Fatal("plaintext in snapshot or relay")
				}
			}
		}
	}
	_, err = c.ResolveSyncProposal(ctx, proposals[0].ProposalID, true)
	must(t, err)
	if c.ipc.approvals.Load() != 1 || len(c.ipc.tokenIDs(t)) != 0 {
		t.Fatal("incorrect approval or scope")
	}
	checkGroups(t, want, readGroups(t, c.ipc, gid), true)
	testRemoteUpdate(t, a, b)

	gen := a.snapshot(t).KeyGen
	for _, d := range []*stackDevice{b, c} {
		_, err = d.Disable(ctx, false)
		must(t, err)
	}
	_, err = a.RemoveDevice(ctx, c.id)
	must(t, err)
	obj, err = cfg.Box.Get(ctx, mailbox.id, mailbox.read, "")
	must(t, err)
	var beacon group.RekeyBeacon
	if connect.DecodeBoxStrict(obj.Body, &beacon) != nil || beacon.Manifest.KeyGen != gen+1 || a.snapshot(t).KeyGen != gen+1 {
		t.Fatal("missing rekey beacon")
	}
	a.ipc.budget(t, provider, "75")
	next, err := a.SyncNow(ctx, "")
	must(t, err)
	b.enable(t, "relay")
	if migrated := b.snapshot(t); migrated.KeyGen != gen+1 || migrated.SyncRevision != next.Revision {
		t.Fatal("offline follower did not migrate")
	}
	latest := readGroups(t, a.ipc, gid)
	if bytes.Equal(latest["pricing_config"][provider].Document, want["pricing_config"][provider].Document) {
		t.Fatal("unchanged pricing")
	}
	checkGroups(t, latest, readGroups(t, b.ipc, gid), false)
	for range 2 {
		c.enable(t, "relay")
		revoked := c.snapshot(t)
		if !revoked.Paused || revoked.KeyGen != gen || !errors.Is(c.s.net.poll(ctx), connect.Revoked) {
			t.Fatal("revoked device rejoined")
		}
		if _, err := c.SyncNow(ctx, ""); err == nil {
			t.Fatal("revoked device synchronized")
		}
	}
	checkGroups(t, want, readGroups(t, c.ipc, gid), true)
	_, err = c.Disable(ctx, true)
	must(t, err)
	fresh, err := control.ConnectSync{Caller: c.ipc, GroupID: strings.Repeat("a", 32)}.Status(ctx)
	must(t, err)
	if fresh.LastAppliedRevision != 0 {
		t.Fatal("forgotten group retained its Core baseline")
	}
}

func TestRemotePromotionKeepsCoreApproval(t *testing.T) {
	ctx := t.Context()
	a, b := joined(t, Config{Clock: isolatedClock()}, connect.Restricted)
	bin := buildSidecar(t, "../../../../../core", "astrlink-core")
	sender, receiver := startCore(t, bin), startCore(t, bin)
	sender.seed(t)
	narrow := group.DefaultScope(connect.Restricted)
	receiver.request(t, "PUT", "sync/config", contract.SyncConfig{Enabled: true, Remote: contract.SyncRemote{Kind: contract.SyncRemoteConnect}, Scope: contract.SyncScope(narrow)}, "")
	a.s.Close()
	b.s.Close()
	a.s.cfg.Sync = NewCoreSyncAdapter(sender)
	core := NewCoreSyncAdapter(receiver)
	b.s.cfg.Sync = core
	restart(t, a, "direct_only")
	restart(t, b, "direct_only")
	_, err := b.UpdateSettings(ctx, ConnectSettingsPatch{LocalConfirmBeforeSync: new(true)})
	must(t, err)
	init := checkpoint(t, a)
	defer init.GroupKeys.Clear()
	_, err = a.SetDeviceRole(ctx, b.id, "follower", nil)
	must(t, err)
	st := checkpoint(t, a)
	defer st.GroupKeys.Clear()
	page, err := a.s.host.ManifestPage(ctx, init.Manifest.Generation)
	must(t, err)
	auth := &crypto.Session{Peer: st.Device.Public(), KeyGen: st.Manifest.KeyGen}
	_, err = dispatch(t, b, auth, connect.GroupManifestSync, page)
	must(t, err)
	snap := b.snapshot(t)
	if snap.LocalRole != connect.Follower || snap.LocalScope != narrow {
		t.Fatal("promotion widened local approval")
	}
	_, err = core.Status(ctx, snap.GroupID, snap.LocalScope)
	must(t, err)
	p, err := a.s.net.publish(ctx, st)
	must(t, err)
	_, err = dispatch(t, b, auth, connect.SyncPush, p)
	must(t, err)
	proposals := b.snapshot(t).PendingSyncProposals
	if len(proposals) != 1 || receiver.approvals.Load() != 0 {
		t.Fatal("failed staging after promotion")
	}
	_, err = b.ResolveSyncProposal(ctx, proposals[0].ProposalID, true)
	must(t, err)
	if receiver.approvals.Load() != 1 || len(receiver.tokenIDs(t)) != 0 {
		t.Fatal("incorrect approved import scope")
	}
	all := group.DefaultScope(connect.Follower)
	snap, err = b.SetDeviceScope(ctx, b.id, all)
	must(t, err)
	if snap.LocalScope != all {
		t.Fatal("explicit local approval failed")
	}
	_, err = core.Status(ctx, snap.GroupID, all)
	must(t, err)
}
