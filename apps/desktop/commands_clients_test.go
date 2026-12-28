package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/core/contract"
	cc "github.com/QuantumNous/astrlink/desktop/internal/clientconfig"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/instance"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestClientNetworkUsesOnlyTheRunningListener(t *testing.T) {
	s := core.Snapshot{Phase: core.PhaseReady, Ready: &core.Ready{}, RestartPending: true, InferenceListenActive: cc.Some(prefs.ListenLoopback)}
	if clientNetworkActive(s) {
		t.Fatal("pending restart cannot enable address selection")
	}
	s.InferenceListenActive = cc.Some(prefs.ListenAllInterfaces)
	if !clientNetworkActive(s) {
		t.Fatal("running network listener should offer its addresses")
	}
	s.Phase = core.PhaseStopping
	if clientNetworkActive(s) {
		t.Fatal("stopping listener still offers network addresses")
	}
}

// snippetGateway is a ready gateway with one access token.
type snippetGateway struct {
	inferenceURL     string
	geminiRejections func(string, []string) ([]string, error)
}

func (g snippetGateway) Session() (string, string, bool) { return g.inferenceURL, "session", true }

func (snippetGateway) NetworkAddresses(context.Context) []contract.NetworkAddress { return nil }

func (snippetGateway) ListAccessTokens(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"items": [{"id": "tok_a", "name": "Laptop", "hint": "sk-...cal"}]}`), nil
}

func (snippetGateway) RevealAccessToken(context.Context, string) (string, error) {
	return "sk-local", nil
}

func (snippetGateway) ModelMetadataForModels(context.Context, string, []string) (map[string]json.RawMessage, error) {
	return nil, nil
}

func (g snippetGateway) GeminiValidatedRejections(_ context.Context, token string, models []string) ([]string, error) {
	return g.geminiRejections(token, models)
}

func (snippetGateway) CodexModels(context.Context, string, string, []string) (cc.Catalog, error) {
	return cc.Catalog{}, nil
}
func (snippetGateway) ModelMetadata(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage(`null`), nil
}

func TestPiSnippetChecksOnlyGeminiModelsForTheSelectedToken(t *testing.T) {
	t.Setenv("ASTRLINK_AGENT_HOME", t.TempDir())
	pi, _ := cc.Find("pi")
	models := cc.Models{Model: cc.Some("chat"), Models: []string{"chat", "alias", "unknown"}, DefaultProtocol: "openai.chat",
		ModelProtocols: map[string]string{"alias": "google.generate_content", "unknown": "google.generate_content"}}
	for _, unavailable := range []bool{false, true} {
		gateway := snippetGateway{inferenceURL: "http://127.0.0.1:1", geminiRejections: func(token string, ids []string) ([]string, error) {
			if token != "tok_a" || !slices.Equal(ids, []string{"alias", "unknown"}) {
				t.Fatalf("wrong lookup %s %v", token, ids)
			}
			if unavailable {
				return nil, errors.New("history unavailable")
			}
			return []string{"alias"}, nil
		}}
		files, err := cc.SnippetFiles(t.Context(), gateway, "", "tok_a", pi, &models, gateway.inferenceURL, true)
		if err != nil {
			t.Fatal(err)
		}
		var config struct {
			Providers map[string]struct {
				Models []struct {
					ID     string
					Compat map[string]bool
				}
			}
		}
		if err := json.Unmarshal([]byte(files[0].Contents), &config); err != nil {
			t.Fatal(err)
		}
		entries := config.Providers["astrlink"].Models
		if len(entries) != 3 {
			t.Fatalf("got %d model entries", len(entries))
		}
		for _, entry := range entries {
			value, written := entry.Compat["supportsStrictMode"]
			if value || written != (!unavailable && entry.ID == "alias") {
				t.Fatalf("unexpected compatibility for %s: %v", entry.ID, entry.Compat)
			}
		}
	}
}

func TestCopyClientConfigSnippetIsFalseWhenTheClipboardRefuses(t *testing.T) {
	t.Setenv("ASTRLINK_AGENT_HOME", t.TempDir())
	client, ok := cc.Find("claude")
	if !ok {
		t.Fatal("claude is not a registered client")
	}
	const inferenceURL = "http://127.0.0.1:18317"
	var written []string
	refused := errors.New("clipboard busy")
	clients := Clients{
		gateway: snippetGateway{inferenceURL: inferenceURL},
		writeClipboard: func(text string) error {
			written = append(written, text)
			return refused
		},
	}
	copied, err := clients.CopyClientConfigSnippet(t.Context(), "tok_a", client, cc.Models{}, inferenceURL, 0)
	if err != nil || copied {
		t.Fatalf("refused clipboard = %v, %v; want false, nil", copied, err)
	}
	if len(written) != 1 || !strings.Contains(written[0], "sk-local") {
		t.Fatalf("written %q, want the revealed snippet", written)
	}

	refused = nil
	copied, err = clients.CopyClientConfigSnippet(t.Context(), "tok_a", client, cc.Models{}, inferenceURL, 0)
	if err != nil || !copied {
		t.Fatalf("accepted clipboard = %v, %v; want true, nil", copied, err)
	}
}

// Only the installed instance repoints client configs at startup; the
// development instance shares them and changes one only when it is set up
// from its window.
func TestOnlyTheInstalledInstanceSyncsClientConfigsAtStartup(t *testing.T) {
	if !syncsClientConfigsAtStartup(instance.Current(false)) {
		t.Fatal("the installed instance must keep its client configs on its address")
	}
	if syncsClientConfigsAtStartup(instance.Current(true)) {
		t.Fatal("the development instance must not repoint client configs at startup")
	}
}
