package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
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
	if len(contract.Methods) != 170 {
		t.Fatalf("got %d frozen methods, want 170", len(contract.Methods))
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
