package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
)

func TestCredentialCommandsRespectWindowRoles(t *testing.T) {
	c := &CredentialBroker{}
	for _, label := range []string{"", host.MainLabel, "inspector", "plugin-approval", ui.CredentialApprovalPrefix + "stale"} {
		ctx := bridge.ContextWithCaller(t.Context(), bridge.Caller{Label: label})
		_, prompt := c.Pending(ctx)
		_, choices := c.Choices(ctx, "x")
		for _, err := range []error{prompt, choices, c.OpenManager(ctx, "x", "X"), c.Decide(ctx, "x", credentialbroker.BrokerAnswer{})} {
			if err == nil || err.Error() != "approval_window_required" {
				t.Fatalf("review access for %q: %v", label, err)
			}
		}
		if label != host.MainLabel {
			_, read := c.State(ctx)
			for _, err := range []error{read, c.Revoke(ctx, "x")} {
				if err == nil || err.Error() != "main_window_required" {
					t.Fatalf("management access for %q", label)
				}
			}
		}
	}
}

// Use a real Unix request and NSGo's test desktop. The main window has never
// been created. Exercise native close, explicit refusal and a caller that quits.
func TestCredentialWindowLifecycle(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Unix socket transport")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	dir, err := os.MkdirTemp("/tmp", "al-window-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	r := bridge.NewRouter()
	c := &CredentialBroker{host: host.New()}
	model := commandApp(t, r, func(app *shell.App) error {
		if err := r.Bind(c); err != nil {
			return err
		}
		return app.RegisterWindowMethods()
	})
	c.broker, err = credentialbroker.Open(dir, func(context.Context, []byte) ([]byte, error) {
		t.Error("unexpected forwarded request")
		return nil, errors.New("unexpected request")
	}, ui.CredentialApprovalPresenter(c.host), c.notify)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.broker.Close)
	var previous string
	for _, action := range []string{"close", "deny", "disconnect"} {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		result := make(chan string, 1)
		go func() {
			cmd := exec.CommandContext(ctx, "curl", "-q", "-sS", "--noproxy", "*", "-H", "X-AstrLink-Reason: Check test balance", "--unix-socket", filepath.Join(dir, "api.sock"), "http://localhost/bearer/api.example.com/v1/balance")
			out, err := cmd.Output()
			if err != nil {
				result <- "disconnected"
				return
			}
			result <- strings.TrimSpace(string(out))
		}()
		model.WaitUntil(2*time.Second, func() bool {
			select {
			case got := <-result:
				t.Fatal("finished without approval", got)
			default:
			}
			return len(model.Surfaces()) > 0
		})
		p := c.broker.Pending()
		if p == nil || p.ID == previous || c.host.MainWindow() != nil || len(model.Surfaces()) != 1 {
			t.Fatal("expected one fresh independent review")
		}
		page := model.Surface("index:0")
		const view = "id:desktop-page"
		preload := page.FindMounted(view).Web.InjectedJavaScriptBeforeContent
		if !strings.Contains(preload, shell.Preload(ui.CredentialApprovalPrefix+p.ID)) || strings.Contains(preload, p.Host) {
			t.Fatal("unexpected approval preload")
		}
		page.PostMessage(view, `{"v":1,"kind":"ready","document":"review"}`)
		page.PostMessage(view, `{"v":1,"kind":"call","document":"review","id":"1","method":"CredentialBroker.Pending","args":[]}`)
		model.WaitUntil(2*time.Second, func() bool {
			for _, cmd := range page.FindMounted(view).WebCommands {
				if cmd.Command != nsgotest.WebPostMessage {
					continue
				}
				var msg bridge.Envelope
				if err := json.Unmarshal([]byte(cmd.Value), &msg); err != nil {
					t.Fatal(err)
				}
				if msg.ID != "1" {
					continue
				}
				var got credentialbroker.BrokerApproval
				if msg.Kind != bridge.KindResult || json.Unmarshal(msg.Value, &got) != nil || got.ID != p.ID || got.Host != "api.example.com" {
					t.Fatal("request did not reach its own window", msg.Kind)
				}
				return true
			}
			return false
		})
		if previous != "" {
			stale := bridge.ContextWithCaller(ctx, bridge.Caller{Label: ui.CredentialApprovalPrefix + previous})
			if err := c.Decide(stale, p.ID, credentialbroker.BrokerAnswer{Source: "deny"}); err == nil {
				t.Fatal("old prompt answered new request")
			}
		}
		previous = p.ID
		want := `{"error":"denied"}`
		switch action {
		case "close":
			if !page.Close() {
				t.Fatal("native close blocked")
			}
		case "deny":
			page.PostMessage(view, `{"v":1,"kind":"call","document":"review","id":"2","method":"CredentialBroker.Decide","args":["`+p.ID+`",{"source":"deny"}]}`)
		case "disconnect":
			cancel()
			want = "disconnected"
		}
		var got string
		model.WaitUntil(2*time.Second, func() bool {
			select {
			case got = <-result:
				if got != want {
					t.Fatalf("%s: unexpected response %s", action, got)
				}
			default:
			}
			return got != "" && len(model.Surfaces()) == 0 && c.broker.Pending() == nil
		})
		cancel()
		if c.host.MainWindow() != nil || model.Quits != 0 {
			t.Fatal("review affected main window or quit the application")
		}
	}
}

type brokerPolicy func(context.Context, control.Request) (control.Response, error)

func (f brokerPolicy) Call(ctx context.Context, r control.Request) (control.Response, error) {
	return f(ctx, r)
}

func TestBrokerInspectsJSONThroughLocalPolicy(t *testing.T) {
	for _, decision := range []string{"allow", "redact", "warn", "block", "unavailable", "malformed"} {
		t.Run(decision, func(t *testing.T) {
			original := "{\"email\":\"test@example.com\"}"
			redacted := "{\"email\":\"[EMAIL]\"}"
			caller := brokerPolicy(func(_ context.Context, r control.Request) (control.Response, error) {
				if r.Method != "POST" || r.Path != control.PolicyDryRunPath {
					t.Fatal("unexpected policy call")
				}
				data, _ := json.Marshal(r.Body)
				var sample contract.PolicyDryRunRequest
				if json.Unmarshal(data, &sample) != nil || sample.SampleText != original || sample.Protocol != contract.ProtocolOpenAICompletions || sample.Policy != nil {
					t.Fatal("policy changed or wrong sample")
				}
				if decision == "unavailable" {
					return control.Response{}, errors.New("fixture only")
				}
				body, _ := json.Marshal(map[string]string{"prompt": redacted})
				text := string(body)
				response := contract.PolicyDryRunResponse{Decision: decision, Findings: []contract.PolicyDryRunFinding{}, SuppressedFindings: []contract.PolicyDryRunFinding{}, RedactedBody: &text}
				if decision == "malformed" {
					response.Decision = "redact"
					response.RedactedBody = nil
				}
				result, _ := json.Marshal(response)
				return control.Response{Status: 200, Body: result}, nil
			})
			inspect := inspectBrokerResponse(control.Privacy{API: &control.API{Caller: caller}})
			got, err := inspect(t.Context(), []byte(original))
			switch decision {
			case "allow":
				if err != nil || string(got) != original {
					t.Fatal("allowed body changed")
				}
			case "redact":
				if err != nil || string(got) != redacted {
					t.Fatal("redaction missing")
				}
			default:
				if err == nil || got != nil {
					t.Fatal("unexpected unfiltered response")
				}
			}
		})
	}
}

// Use a temporary Codex home and the real installer. Capability discovery
// must work without opening any provider or starting the Core process.
func TestBrokerFollowsInstalledSkill(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Unix socket transport")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	home, err := os.MkdirTemp("/tmp", "al-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("ASTRLINK_AGENT_HOME", home)
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	c := CredentialBroker{host: host.New()}
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(func() { stop(); c.closeOnExit(ctx) })
	c.refresh()
	if c.broker != nil {
		t.Fatal("enabled without skill")
	}
	installs := &agents.InstallContext{Home: home}
	if _, err := agents.Install(installs, []agents.AgentSkillID{agents.SkillAPIAuthorization}, []agents.AgentToolTarget{{ID: agents.ToolCodex}}); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	if c.broker == nil {
		t.Fatal("skill did not enable broker", c.failed)
	}
	skill := filepath.Join(home, ".agents", "skills", "api-authorization")
	data, err := os.ReadFile(filepath.Join(skill, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "scripts/request.sh") {
		t.Fatal("skill does not reference its installed curl helper", err)
	}
	path := ".astrlink/requests/api.sock"
	args := []string{filepath.Join(skill, "scripts", "request.sh")}
	if c.host.Instance().Isolated {
		path = ".astrlink/requests-dev/api.sock"
		args = append(args, "--dev")
	}
	socket := filepath.Join(home, path)
	cmd := exec.CommandContext(ctx, "sh", append(args, "/capabilities")...)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	if err != nil || !strings.Contains(string(out), "each_request") || c.broker.Pending() != nil {
		t.Fatal("capability check failed", err)
	}
	if err := agents.Uninstall(installs); err != nil {
		t.Fatal(err)
	}
	c.refresh()
	if _, err := os.Stat(socket); !os.IsNotExist(err) || c.broker != nil {
		t.Fatal("broker persisted after uninstall")
	}
}
