package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/service"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
)

// Keep the wrapper in lockstep with the service, including argument order,
// nullability, results and every WebView authorization check.
func TestConnectCommands(t *testing.T) {
	s, err := service.New(service.Config{Directory: t.TempDir(), DeviceName: "test", Vault: lockedConnectVault{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c := &Connect{api: s.Bridge(), ready: make(chan struct{})}
	close(c.ready)
	commands, api := reflect.ValueOf(c), reflect.ValueOf(c.api)
	if commands.NumMethod() != 20 || api.NumMethod() != 20 {
		t.Fatal("unexpected Connect method count")
	}
	for i := range api.NumMethod() {
		name := api.Type().Method(i).Name
		t.Run(name, func(t *testing.T) {
			fn := commands.MethodByName(name)
			if !fn.IsValid() || fn.Type() != api.Method(i).Type() {
				t.Fatal("signature differs from service.Bridge")
			}
			args := make([]reflect.Value, fn.Type().NumIn())
			for j := 1; j < len(args); j++ {
				args[j] = reflect.Zero(fn.Type().In(j))
			}
			for _, label := range []string{"", "plugin-approval", "trajectory-inspector-1", "pet-toy", host.MainLabel} {
				args[0] = reflect.ValueOf(bridge.ContextWithCaller(t.Context(), bridge.Caller{Label: label}))
				got := fn.Call(args)
				if label != host.MainLabel {
					if !got[0].IsZero() || got[1].IsNil() || !errors.Is(got[1].Interface().(error), bridge.ErrUnauthorized) {
						t.Fatalf("did not reject %q before dispatch", label)
					}
					continue
				}
				want := api.Method(i).Call(args)
				if !reflect.DeepEqual(got[0].Interface(), want[0].Interface()) || !reflect.DeepEqual(got[1].Interface(), want[1].Interface()) {
					t.Fatal("main window did not receive the service result")
				}
			}
		})
	}
}

type lockedConnectVault struct{}

func (lockedConnectVault) Get(string) ([]byte, error) { return nil, context.Canceled }
func (lockedConnectVault) Set(string, []byte) error   { return context.Canceled }
func (lockedConnectVault) Delete(string) error        { return context.Canceled }

func TestConnectStartupCanBeCanceled(t *testing.T) {
	c := &Connect{ready: make(chan struct{})}
	ctx, cancel := context.WithTimeout(bridge.ContextWithCaller(t.Context(), bridge.Caller{Label: host.MainLabel}), time.Second)
	cancel()
	if _, err := c.GetSnapshot(ctx); err != context.Canceled {
		t.Fatal("waiting for startup ignored caller cancellation")
	}
}

func TestConnectConfig(t *testing.T) {
	h := host.New()
	for _, endpoint := range []string{"", "wss://relay.example.test", "wss://sensitive@example.test"} {
		t.Setenv("ASTRLINK_CONNECT_RELAY_URL", endpoint)
		cfg := connectConfig(h, nil)
		expected := endpoint
		if expected == "" {
			expected = buildinfo.DefaultConnectRelayURL
		}
		if cfg.Proxy == nil || cfg.RelayURL != expected || !reflect.DeepEqual(cfg.Vault, store.PlatformVault(h.Directories().Data, h.Instance().Isolated)) || !cfg.LANOnFirstDirect || len(cfg.AllowedLAN) != 0 || !cfg.Tailscale || !cfg.Discovery || cfg.Sync == nil || cfg.Updater == nil {
			t.Fatal("unexpected Connect host configuration")
		}
		cfg.Directory = t.TempDir()
		cfg.Vault = lockedConnectVault{}
		cfg.Updater = nil
		s, err := service.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(endpoint, "@") {
			// New must still initialize the service and expose a redacted snapshot.
			snap, err := s.Bridge().GetSnapshot(t.Context())
			if err != nil || snap.Enabled || snap.Transports.CustomRelayURL != "" {
				t.Fatal("invalid relay prevented direct setup")
			}
		}
		s.Close()
	}
}

func TestConnectPreviewContract(t *testing.T) {
	data, err := os.ReadFile("internal/bridge/testdata/desktop-contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var frozen struct{ ConnectPreviewFields []string }
	if json.Unmarshal(data, &frozen) != nil || len(frozen.ConnectPreviewFields) != 7 {
		t.Fatal("missing preview contract")
	}
	raw, err := json.Marshal(service.Preview{ApprovalDigest: "private"})
	var fields map[string]int
	if err != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != len(frozen.ConnectPreviewFields) {
		t.Fatal("unexpected preview fields")
	}
	for _, key := range frozen.ConnectPreviewFields {
		if _, ok := fields[key]; !ok {
			t.Fatal("missing preview field", key)
		}
	}
}
