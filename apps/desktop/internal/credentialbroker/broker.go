// Package credentialbroker forwards requests under one-time or explicitly
// time-limited local consent. Tools never choose or read a credential.
package credentialbroker

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

const approvalTimeout = 2 * time.Minute

var errStale = errors.New("stale_approval")

type PendingSummary struct {
	ID         string `json:"id"`
	Agent      string `json:"agent,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Host       string `json:"host"`
	Method     string `json:"method,omitempty"`
	Scheme     string `json:"scheme"`
	FieldCount int    `json:"field_count,omitzero"`
	Expires    int64  `json:"expires"`
}

type BrokerState struct {
	Enabled  bool            `json:"enabled"`
	Pending  *PendingSummary `json:"pending,omitempty"`
	Sources  []string        `json:"sources"`
	Grants   []GrantView     `json:"grants"`
	Receipts []Receipt       `json:"receipts"`
}

type BrokerApproval struct {
	RemoteDeviceID    string                `json:"-"`
	RemoteDeviceName  string                `json:"-"`
	RemoteDeviceRole  string                `json:"-"`
	RemoteFingerprint string                `json:"-"`
	RemoteResource    string                `json:"-"`
	RemoteCommand     *RemoteCommandPreview `json:"-"`
	Protected         []bool                `json:"-"`
	AllowRemember     bool                  `json:"-"`
	Input             *agentinput.Request   `json:"-"`
	Method            string                `json:"-"`
	BodyPreview       string                `json:"-"`
	BodyPaths         []string              `json:"-"`
	SwitchAccount     bool                  `json:"switch_account,omitzero"`
	Reason            string                `json:"reason"`
	Fields            []InputField          `json:"fields,omitempty"`
	Agent             string                `json:"agent,omitempty"`
	Session           string                `json:"session"`
	ID                string                `json:"id"`
	Host              string                `json:"host"`
	Resource          string                `json:"resource"`
	ReusePath         string                `json:"reuse_path,omitempty"`
	Scheme            string                `json:"scheme"`
	Sources           []string              `json:"sources"`
	Expires           int64                 `json:"expires,omitempty"`
}

// BrokerAnswer travels only from the trusted desktop prompt to the waiting
// handler. It must never appear in a state snapshot, diagnostic or receipt.
type BrokerAnswer struct {
	TrustProgram   bool     `json:"-"`
	FilteredOutput bool     `json:"-"`
	Values         []string `json:"values,omitempty"`
	Remember       bool     `json:"remember"`
	Source         string   `json:"source"`
	Username       string   `json:"username"`
	Secret         string   `json:"secret"`
	Choice         string   `json:"choice"`
}

type Receipt struct {
	Reused bool   `json:"reused"`
	Time   int64  `json:"time"`
	Agent  string `json:"agent,omitempty"`
	Host   string `json:"host"`
	Path   string `json:"path,omitempty"`
	Status int    `json:"status"`
	Result string `json:"result"`
}

type Inspect func(context.Context, []byte) ([]byte, error)

// Review binds native actions to one request and its lifetime. A window
// cannot select another request or supply a vault reference.
type Review struct {
	Unavailable  func()
	DecideRemote func(BrokerAnswer) error
	Dismiss      context.CancelFunc
	Decide       func(BrokerAnswer) error
	Choices      func() ([]BrokerChoice, error)
	OpenManager  func(string) error
}

// Present opens a separate approval window. The review context ends as
// soon as a decision is made or the requesting tool leaves. Closing the
// window cancels this review only, never a later request.
type Present func(ctx context.Context, request BrokerApproval, review Review)

type Broker struct {
	mu        sync.Mutex
	wsl       wslSupport
	pending   *approval
	busy      bool
	closed    bool
	grants    map[cacheScope]*grant
	receipts  []Receipt
	present   Present
	changed   func()
	inspect   Inspect
	sources   providers
	transport http.RoundTripper
	server    *http.Server
	cancel    context.CancelFunc
	done      chan struct{}
	terminal  *terminalIdentity
}

type approval struct {
	view    BrokerApproval
	ctx     context.Context
	choices map[string]string
	result  *decision
	cancel  context.CancelFunc
}

type decision struct {
	api                         *apiRequest
	filteredOutput              bool
	fields                      []fieldBinding
	values                      [][]byte
	scope                       cacheScope
	reusePath                   string
	until                       time.Time
	source, username, reference string
	secret                      []byte
}

func Open(dir string, inspect Inspect, present Present, changed func()) (*Broker, error) {
	return openWith(dir, inspect, localProviders(), directTransport(), present, changed)
}

func openWith(dir string, inspect Inspect, sources providers, transport http.RoundTripper, present Present, changed func()) (*Broker, error) {
	ctx, cancel := context.WithCancel(context.Background())
	b := &Broker{inspect: inspect, present: present, changed: changed, transport: transport, sources: sources, receipts: []Receipt{}, cancel: cancel, done: make(chan struct{})}
	b.server = &http.Server{
		Handler:           http.HandlerFunc(b.serveHTTP),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      4 * time.Minute,
		MaxHeaderBytes:    8 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	listener, err := listenLocal(dir, b.server)
	if err != nil {
		cancel()
		return nil, err
	}
	b.server.SetKeepAlivesEnabled(false)
	go func() {
		defer close(b.done)
		defer cancel()
		_ = b.server.Serve(listener)
	}()
	return b, nil
}

func (b *Broker) Close() {
	b.mu.Lock()
	b.closed = true
	for scope := range b.grants {
		b.discardLocked(scope)
	}
	if b.pending != nil {
		b.pending.cancel()
		b.pending = nil
	}
	terminal := b.terminal
	b.terminal = nil
	b.mu.Unlock()
	b.cancel()
	_ = b.server.Close()
	<-b.done
	terminal.remove()
}

func IdleState() BrokerState {
	return BrokerState{Grants: []GrantView{}, Sources: localProviders().names(""), Receipts: []Receipt{}}
}

func (b *Broker) notifyChanged() {
	if b.changed != nil {
		b.changed()
	}
}

func (b *Broker) State() BrokerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	var pending *PendingSummary
	if !b.closed && b.pending != nil && b.pending.ctx.Err() == nil {
		v := b.pending.view
		kind := ""
		host := v.Host
		if v.Input != nil {
			kind = v.Input.Kind
			if host == "" {
				host = v.Input.Kind
			}
		}
		pending = &PendingSummary{
			ID: v.ID, Agent: v.Agent, Kind: kind, Host: host, Method: v.Method,
			Scheme: v.Scheme, FieldCount: len(v.Fields), Expires: v.Expires,
		}
	}
	return BrokerState{Enabled: !b.closed, Pending: pending, Grants: b.activeLocked(), Sources: b.sources.names(""), Receipts: slices.Clone(b.receipts)}
}

func (b *Broker) Pending() *BrokerApproval {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		return nil
	}
	view := b.pending.view
	return &view
}

func (b *Broker) current(id string) bool {
	return !b.closed && b.pending != nil && b.pending.view.ID == id && b.pending.ctx.Err() == nil
}

func (v BrokerApproval) IsProcess() bool {
	return v.RemoteCommand != nil || v.Input != nil && (v.Input.Kind == agentinput.Process || v.IsTerminal())
}

func (v BrokerApproval) IsTerminal() bool {
	return v.RemoteCommand != nil && v.RemoteCommand.Kind == agentinput.Terminal || v.Input != nil && v.Input.Kind == agentinput.Terminal
}

// IsProtected includes local references and the marker-free remote preview.
func (v BrokerApproval) IsProtected(i int) bool {
	return i >= 0 && i < len(v.Fields) && (v.Fields[i].Placeholder != "" || i < len(v.Protected) && v.Protected[i])
}

func (v BrokerApproval) OffersFilteredOutput() bool {
	if v.RemoteCommand != nil {
		return v.RemoteCommand.FilteredOutput
	}
	return v.IsProcess() && v.Input.FilteredOutput
}

// ValidInput lets the prompt flag invalid entries before clearing the form.
// Decide checks again and resolves opaque choices against the current review.
func (v BrokerApproval) ValidInput(a BrokerAnswer) bool {
	if a.FilteredOutput && (!v.OffersFilteredOutput() || a.Source != "manual") {
		return false
	}
	if a.Source == "deny" {
		return !a.Remember
	}
	if !slices.Contains(v.Sources, a.Source) || len(a.Values) != len(v.Fields) || a.Remember && (v.Session == "" || v.Method != "") {
		return false
	}
	if v.Input != nil || v.RemoteCommand != nil {
		if a.Source != "manual" || a.Remember || a.Username != "" || a.Secret != "" || a.Choice != "" || a.TrustProgram != v.IsProcess() {
			return false
		}
		for i, value := range a.Values {
			if v.IsProtected(i) {
				if value != "" || !v.IsProcess() {
					return false
				}
				continue
			}
			if v.RemoteCommand != nil {
				if !v.acceptsRemoteField(i, value) {
					return false
				}
			} else if !v.Input.Accepts(i, value) {
				return false
			}
		}
		return true
	}
	for i, field := range v.Fields {
		if v.IsProtected(i) {
			if v.Method == "" || a.Values[i] != "" {
				return false
			}
			continue
		}
		if !field.Accepts(a.Values[i]) {
			return false
		}
	}
	if v.Scheme == "basic" {
		if a.Username == "" || len(a.Username) > 512 || strings.ContainsAny(a.Username, ":\r\n\x00") {
			return false
		}
	} else if a.Username != "" {
		return false
	}
	switch a.Source {
	case "manual":
		if v.Scheme == "fields" {
			return len(a.Values) > 0 && a.Secret == ""
		}
		secret := []byte(a.Secret)
		defer clear(secret)
		return validSecret(v.Scheme, secret)
	case "keychain":
		return v.Scheme == "basic" && a.Secret == ""
	case "onepassword":
		return (v.Scheme == "bearer" || v.Scheme == "api-key") && a.Choice != "" && a.Secret == ""
	}
	return false
}

func (b *Broker) Decide(id string, a BrokerAnswer) error {
	return b.decide(id, a, false)
}

func (b *Broker) DecideRemote(id string, a BrokerAnswer) error {
	return b.decide(id, a, true)
}

func (b *Broker) DismissID(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.current(id) {
		b.pending.cancel()
		b.pending = nil
	}
}

func (b *Broker) decide(id string, a BrokerAnswer, remote bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.current(id) || time.Now().UnixMilli() >= b.pending.view.Expires {
		return errStale
	}
	p := b.pending
	if remote && !validRemoteAnswer(p.view, a) || !p.view.ValidInput(a) {
		return errors.New("invalid_input")
	}
	d := decision{source: a.Source, username: a.Username, filteredOutput: a.FilteredOutput}
	if a.Remember {
		d.until = time.Now().Add(credentialLifetime)
	}
	switch a.Source {
	case "manual":
		d.secret = []byte(a.Secret)
	case "onepassword":
		d.reference = p.choices[a.Choice]
		if d.reference == "" {
			return errors.New("invalid_input")
		}
	}
	if a.Source != "deny" {
		for _, value := range a.Values {
			d.values = append(d.values, []byte(value))
		}
	}
	// Commit before waking the reviewer, including synchronous Present calls.
	p.result = &d
	b.pending = nil
	p.cancel()
	return nil
}

func (b *Broker) authorize(ctx context.Context, host, resource, scheme string, scope cacheScope, form requestForm) (decision, bool) {
	d, ok := b.review(ctx, scope, BrokerApproval{
		Reason: form.reason, Fields: form.fields, SwitchAccount: form.switchAccount,
		Session: scope.label(),
		Host:    host, Resource: resource, ReusePath: form.reusePath, Scheme: scheme, Sources: b.sources.names(scheme),
	})
	d.reusePath = form.reusePath
	return d, ok
}

func (b *Broker) review(ctx context.Context, scope cacheScope, view BrokerApproval) (decision, bool) {
	ctx, cancel := context.WithTimeout(ctx, approvalTimeout)
	deadline, _ := ctx.Deadline()
	defer cancel()
	view.ID, view.Agent, view.Expires = rand.Text(), agentName(ctx), deadline.UnixMilli()
	view.AllowRemember = view.Session != "" && view.Method == "" && view.RemoteDeviceID == ""
	p := &approval{ctx: ctx, cancel: cancel, view: view}
	b.mu.Lock()
	if b.closed || b.pending != nil || ctx.Err() != nil {
		b.mu.Unlock()
		return decision{}, false
	}
	b.pending = p
	b.mu.Unlock()
	b.notifyChanged()
	id := p.view.ID
	b.present(ctx, p.view, Review{
		Dismiss:      func() { b.DismissID(id) },
		Unavailable:  func() { b.DismissID(id) },
		DecideRemote: func(a BrokerAnswer) error { return b.DecideRemote(id, a) },
		Decide:       func(a BrokerAnswer) error { return b.Decide(id, a) },
		Choices:      func() ([]BrokerChoice, error) { return b.Choices(ctx, id) },
		OpenManager:  func(name string) error { return b.OpenManager(ctx, id, name) },
	})
	var d decision
	<-ctx.Done()
	b.mu.Lock()
	if p.result != nil {
		d = *p.result
	}
	if b.pending == p {
		b.pending = nil
	}
	b.mu.Unlock()
	b.notifyChanged()
	d.scope = scope
	return d, d.source != "" && d.source != "deny"
}

func (b *Broker) record(agent, host, path string, status int, result string, reused bool) {
	b.mu.Lock()
	b.receipts = append(b.receipts, Receipt{Reused: reused, Time: time.Now().UnixMilli(), Agent: agent, Host: host, Path: path, Status: status, Result: result})
	if len(b.receipts) > 20 {
		b.receipts = b.receipts[1:]
	}
	b.mu.Unlock()
	b.notifyChanged()
}
