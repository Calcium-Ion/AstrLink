package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/credentialbroker"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/ui"
)

// CredentialBroker is bound only to native UI commands. Neither the local
// agent socket nor the observer control API can change a binding or approve.
type CredentialBroker struct {
	host   *host.Host
	mu     sync.Mutex
	broker *credentialbroker.Broker
	failed error
	closed bool
}

func (c *CredentialBroker) closeOnExit(ctx context.Context) {
	<-ctx.Done()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.broker != nil {
		c.broker.Close()
		c.broker = nil
	}
}

func (c *CredentialBroker) notify() {
	if w := c.host.MainWindow(); w != nil {
		_ = host.CredentialBrokerChanged.Emit(w, struct{}{})
	}
}

// Installing the optional skill is the sole setup step. Neither startup nor
// service discovery opens a password manager or reads any credentials.
func (c *CredentialBroker) refresh() {
	home, err := control.UserHome()
	// Installing from the broker itself keeps its panel mounted.
	defer c.notify()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.failed = err
	if err != nil || !agents.APIAuthorizationInstalled(home) {
		if c.broker != nil {
			c.broker.Close()
			c.broker = nil
		}
		return
	}
	distributions := agents.RecordedAuthorizationWSL(home)
	if c.broker != nil {
		c.broker.SetWSL(distributions)
		return
	}
	name := "requests"
	if c.host.Instance().Isolated {
		name = "requests-dev"
	}
	c.broker, c.failed = credentialbroker.Open(filepath.Join(agents.AstrlinkHome(home), name),
		inspectBrokerResponse(control.Privacy{API: &control.API{Caller: c.host}}), ui.CredentialApprovalPresenter(c.host), c.notify)
	if c.broker != nil {
		c.broker.SetWSL(distributions)
	}
}

func (c *CredentialBroker) current(ctx context.Context, label string) (*credentialbroker.Broker, error) {
	if label == host.MainLabel {
		if host.CallerLabel(ctx) != label {
			return nil, errors.New("main_window_required")
		}
	} else if label == ui.CredentialApprovalPrefix || host.CallerLabel(ctx) != label || shell.CallerWindow(ctx).IsClosing() {
		return nil, errors.New("approval_window_required")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || ctx.Err() != nil {
		return nil, context.Canceled
	}
	if c.failed != nil {
		return nil, errors.New("unavailable")
	}
	return c.broker, nil
}

func (c *CredentialBroker) State(ctx context.Context) (credentialbroker.BrokerState, error) {
	b, err := c.current(ctx, host.MainLabel)
	if err != nil || b == nil {
		return credentialbroker.IdleState(), err
	}
	return b.State(), nil
}

func (c *CredentialBroker) Pending(ctx context.Context) (*credentialbroker.BrokerApproval, error) {
	id := strings.TrimPrefix(host.CallerLabel(ctx), ui.CredentialApprovalPrefix)
	b, err := c.current(ctx, ui.CredentialApprovalPrefix+id)
	if err != nil || b == nil {
		return nil, err
	}
	pending := b.Pending()
	if pending == nil || pending.ID != id {
		return nil, nil
	}
	return pending, nil
}

func (c *CredentialBroker) Decide(ctx context.Context, id string, answer credentialbroker.BrokerAnswer) error {
	b, err := c.current(ctx, ui.CredentialApprovalPrefix+id)
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New("stale_approval")
	}
	return b.Decide(id, answer)
}

func (c *CredentialBroker) Revoke(ctx context.Context, id string) error {
	b, err := c.current(ctx, host.MainLabel)
	if err != nil {
		return err
	}
	if b != nil {
		b.Revoke(id)
	}
	return nil
}

func (c *CredentialBroker) Choices(ctx context.Context, id string) ([]credentialbroker.BrokerChoice, error) {
	b, err := c.current(ctx, ui.CredentialApprovalPrefix+id)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, errors.New("stale_approval")
	}
	return b.Choices(ctx, id)
}

func (c *CredentialBroker) OpenManager(ctx context.Context, id, name string) error {
	b, err := c.current(ctx, ui.CredentialApprovalPrefix+id)
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New("stale_approval")
	}
	return b.OpenManager(ctx, id, name)
}

// Use Core's local, non-persisting policy evaluation with the saved policy.
// Only extract the filtered sample. Findings, original values and raw control
// errors must never be forwarded to the calling tool.
func inspectBrokerResponse(privacy control.Privacy) credentialbroker.Inspect {
	return func(ctx context.Context, body []byte) ([]byte, error) {
		blocked := errors.New("privacy_blocked")
		// The completions sample wraps one plain string and has no system
		// channel where the engine could insert a model-facing notice.
		input, err := json.Marshal(contract.PolicyDryRunRequest{
			Protocol: contract.ProtocolOpenAICompletions, SampleText: string(body),
		})
		if err != nil {
			return nil, blocked
		}
		data, err := privacy.DryRunPrivacyPolicy(ctx, input)
		var result contract.PolicyDryRunResponse
		if err != nil || json.Unmarshal(data, &result) != nil {
			return nil, blocked
		}
		switch result.Decision {
		case "allow":
			return body, nil
		case "redact":
			var envelope struct {
				Prompt string `json:"prompt"`
			}
			if result.RedactedBody == nil || json.Unmarshal([]byte(*result.RedactedBody), &envelope) != nil || envelope.Prompt == "" {
				return nil, blocked
			}
			return []byte(envelope.Prompt), nil
		default:
			// A warning can't be acknowledged at the unattended tool boundary.
			return nil, blocked
		}
	}
}
