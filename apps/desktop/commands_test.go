package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
	"github.com/QuantumNous/astrlink/desktop/internal/updates"
)

// Register on the NSGo graph without starting Core or loading preferences.
func commandApp(t *testing.T, router bridge.Router, bind func(*shell.App) error) *nsgotest.App {
	t.Helper()
	var app *shell.App
	var err error
	model := nsgotest.StartApp(t, func(scope *core.Scope) {
		app = shell.New(scope, buildinfo.Current(), nil, router)
		err = bind(app)
		app.Start(nil, nil)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	t.Cleanup(app.Finish)
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestRegisterCommands(t *testing.T) {
	router := bridge.NewRouter()
	commandApp(t, router, func(app *shell.App) error {
		return registerCommands(router, host.New(), app)
	})

	data, err := os.ReadFile("internal/bridge/testdata/desktop-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct{ Methods []string }
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	if len(contract.Methods) != 162 {
		t.Fatalf("got %d frozen methods, want 162", len(contract.Methods))
	}
	want := append(contract.Methods, "window.control", "window.dragRegions", "plugin.asset")
	slices.Sort(want)
	got := router.Methods()
	if len(got) != len(want) {
		t.Errorf("got %d registered methods, want %d", len(got), len(want))
	}
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			t.Fatalf("first difference at method %d: got %q, want %q", i, got[i], want[i])
		}
	}
}

// Keep the production service registration and method sets. Substitute
// observable Core, proof and window dependencies before reflection.
type approvalCommands struct {
	bridge.Router
	plugins                        control.Plugins
	calls, polls, prompts, windows atomic.Int32
}

func (r *approvalCommands) Bind(services ...any) error {
	for i, service := range services {
		switch s := service.(type) {
		case raw.Raw:
			s.Core, s.Biometrics = r, r
			services[i] = s
		case control.Plugins:
			s.API, s.Window = &control.API{Caller: r}, r
			r.plugins = s
			services[i] = s
		}
	}
	return r.Router.Bind(services...)
}

func (r *approvalCommands) Call(context.Context, control.Request) (control.Response, error) {
	r.calls.Add(1)
	return control.Response{Status: http.StatusConflict, Body: []byte(`{"error":{"code":"approval_required"},"approval":{"plugin":"notes","enable":true}}`)}, nil
}
func (*approvalCommands) DataDirectory() string                 { return "/fake" }
func (*approvalCommands) NoteRawKeyReplaced(bool) bool          { return false }
func (r *approvalCommands) PollObservers(context.Context) error { r.polls.Add(1); return nil }
func (*approvalCommands) Available() bool                       { return true }
func (r *approvalCommands) Release(string, string) ([]byte, string) {
	r.prompts.Add(1)
	return nil, raw.OutcomeBiometricUnavailable
}
func (*approvalCommands) Store(string, []byte) error               { panic("unexpected store") }
func (*approvalCommands) Forget(string)                            { panic("unexpected forget") }
func (r *approvalCommands) Open(bool) error                        { r.windows.Add(1); return nil }
func (r *approvalCommands) Decided(control.PluginApprovalFinished) { r.windows.Add(1) }

type approvalEndpoint struct {
	ctx     context.Context
	caller  bridge.Caller
	replies chan []byte
}

func (ep approvalEndpoint) Context() context.Context { return ep.ctx }
func (ep approvalEndpoint) Caller() bridge.Caller    { return ep.caller }
func (ep approvalEndpoint) Send(frame []byte) error {
	select {
	case ep.replies <- frame:
		return nil
	case <-ep.ctx.Done():
		return ep.ctx.Err()
	}
}

func TestRetiredApprovalMethodsAreUnknownToEveryRenderer(t *testing.T) {
	r := &approvalCommands{Router: bridge.NewRouter()}
	commandApp(t, r, func(app *shell.App) error { return registerCommands(r, host.New(), app) })
	_, err := r.plugins.PluginAction(t.Context(), "update", "notes", "", []byte(`{"enabled":true}`))
	pending := r.plugins.Approvals.Current()
	if err == nil || pending == nil || err.Error() != control.PluginApprovalPendingError(pending.ID) || r.calls.Swap(0) != 1 || r.windows.Swap(0) != 1 {
		t.Fatalf("failed to seed a pending change: %v", err)
	}

	for i, label := range []string{host.MainLabel, "trajectory-inspector-1", "pet-toy", raw.ApprovalLabel, control.PluginApprovalLabel} {
		t.Run(label, func(t *testing.T) {
			ep := approvalEndpoint{t.Context(), bridge.Caller{WindowID: uint64(i + 1), Label: label, Epoch: 1}, make(chan []byte, 1)}
			r.Attach(ep)
			defer r.Detach(ep.caller)
			r.Receive(ep, `{"v":1,"kind":"ready","document":"d"}`)
			for _, call := range []struct{ method, args string }{
				{"Raw.ListRawAccess", `[]`},
				{"Raw.DecideRawAccess", `["rawgrant_0123456789abcdef","once",{"kind":"biometric"}]`},
				{"Raw.RevokeRawGrant", `["rawgrant_fedcba9876543210"]`},
				{"Plugins.PluginApprovalPending", `[]`},
				{"Plugins.PluginApprovalDecide", `["` + pending.ID + `",true,null]`},
			} {
				r.Receive(ep, `{"v":1,"kind":"call","document":"d","id":"`+call.method+`","method":"`+call.method+`","args":`+call.args+`}`)
				select {
				case data := <-ep.replies:
					var reply bridge.Envelope
					if json.Unmarshal(data, &reply) != nil || reply.ID != call.method || reply.Kind != bridge.KindError || reply.Code != bridge.ErrCodeUnknownMethod || reply.Value != nil {
						t.Fatalf("%s returned %q, want unknown_method", call.method, reply.Code)
					}
				case <-time.After(time.Second):
					t.Fatalf("missing response to %s", call.method)
				}
			}
			// Core owns the raw queue. No request or poll can reach it.
			if r.calls.Load() != 0 || r.polls.Load() != 0 || r.prompts.Load() != 0 || r.windows.Load() != 0 ||
				!reflect.DeepEqual(pending, r.plugins.Approvals.Current()) {
				t.Fatal("retired methods reached Core, prompted or changed pending approvals")
			}
		})
	}
}

type pluginCore struct {
	t     *testing.T
	calls atomic.Int32
}

func (c *pluginCore) Call(ctx context.Context, req control.Request) (control.Response, error) {
	c.calls.Add(1)
	if host.CallerLabel(ctx) != host.MainLabel || req.Method != http.MethodGet || req.Path != "/control/v1/plugins/notes/client.js" {
		c.t.Errorf("unexpected request from %q: %+v", host.CallerLabel(ctx), req)
	}
	return control.Response{Status: http.StatusOK, Body: []byte("define()")}, nil
}

func TestRegisteredPluginAsset(t *testing.T) {
	router := bridge.NewRouter()
	caller := &pluginCore{t: t}
	model := commandApp(t, router, func(*shell.App) error {
		return registerPluginCommands(router, caller, ui.New(host.New()))
	})

	for _, label := range []string{host.MainLabel, control.PluginApprovalLabel} {
		opened := make(chan *shell.Surface, 1)
		go func() {
			opened <- shell.NewWindow(label, shell.WindowOptions{Title: label, Width: 500, Height: 400})
		}()
		model.WaitUntil(2*time.Second, func() bool {
			select {
			case window := <-opened:
				if window == nil {
					t.Fatalf("failed to open %s", label)
				}
				return true
			default:
				return false
			}
		})
		page := model.Surface("title:" + label)
		const view = "id:desktop-page"
		page.PostMessage(view, `{"v":1,"kind":"ready","document":"d"}`)
		// Both pages claim to be main and reuse the same request ID.
		page.PostMessage(view, `{"v":1,"kind":"call","document":"d","id":"1","method":"plugin.asset","args":[{"key":"notes","file":"client.js","version":"v1","label":"main"}]}`)
		var reply bridge.Envelope
		model.WaitUntil(2*time.Second, func() bool {
			for _, cmd := range page.FindMounted(view).WebCommands {
				if cmd.Command != nsgotest.WebPostMessage {
					continue
				}
				var msg bridge.Envelope
				if err := json.Unmarshal([]byte(cmd.Value), &msg); err != nil {
					t.Fatal(err)
				}
				if msg.ID == "1" {
					reply = msg
					return true
				}
			}
			return false
		})
		if label == host.MainLabel {
			var asset bridge.PluginAssetResponse
			if reply.Kind != bridge.KindResult || json.Unmarshal(reply.Value, &asset) != nil ||
				asset.Content != "define()" || asset.MIMEType != "text/javascript; charset=utf-8" {
				t.Fatalf("main window got %+v", reply)
			}
		} else if reply.Kind != bridge.KindError || reply.Code != bridge.ErrCodeUnauthorized || reply.Value != nil {
			t.Fatalf("%s got %+v", label, reply)
		}
	}
	if n := caller.calls.Load(); n != 1 {
		t.Fatalf("got %d Core calls, want only the main window request", n)
	}
}

func TestAppUpdateConfigDistinguishesUnconfiguredReleaseFromDev(t *testing.T) {
	dir := t.TempDir()
	store := prefs.LoadWithFallbackLocale(dir, dir, prefs.DefaultInferencePort, prefs.LocaleEn)
	h := host.New()
	key := "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="

	for _, tc := range []struct {
		name           string
		profile        buildinfo.Profile
		publicKey      string
		wantDev        bool
		wantConfigured bool
	}{
		{
			name:           "self-built production without updater key",
			profile:        buildinfo.Profile{Version: "0.3.24", Development: false, UpdatesEnabled: false},
			publicKey:      "",
			wantDev:        false,
			wantConfigured: false,
		},
		{
			name:           "signed production release",
			profile:        buildinfo.Profile{Version: "0.3.24", Development: false, UpdatesEnabled: true},
			publicKey:      key,
			wantDev:        false,
			wantConfigured: true,
		},
		{
			name:           "development build",
			profile:        buildinfo.Profile{Version: "0.1.0-dev.1", Development: true, UpdatesEnabled: false},
			publicKey:      "",
			wantDev:        true,
			wantConfigured: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := appUpdateConfig(h, tc.profile, dir, tc.publicKey)
			cfg.Preferences = store.Values
			cfg.SaveUpdates = store.ReplaceUpdates
			snap := updates.NewManager(cfg).Snapshot()
			if snap.Development != tc.wantDev || snap.Configured != tc.wantConfigured {
				t.Fatalf("Development=%v Configured=%v, want %v %v", snap.Development, snap.Configured, tc.wantDev, tc.wantConfigured)
			}
		})
	}
}
