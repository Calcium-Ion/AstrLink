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
)

const approvalTimeout = 2 * time.Minute

var errStale = errors.New("stale_approval")

type BrokerState struct {
	Enabled  bool        `json:"enabled"`
	Sources  []string    `json:"sources"`
	Grants   []GrantView `json:"grants"`
	Receipts []Receipt   `json:"receipts"`
}

type BrokerApproval struct {
	SwitchAccount bool         `json:"switch_account,omitzero"`
	Reason        string       `json:"reason"`
	Fields        []InputField `json:"fields,omitempty"`
	Agent         string       `json:"agent,omitempty"`
	Session       string       `json:"session"`
	ID            string       `json:"id"`
	Host          string       `json:"host"`
	Resource      string       `json:"resource"`
	ReusePath     string       `json:"reuse_path,omitempty"`
	Scheme        string       `json:"scheme"`
	Sources       []string     `json:"sources"`
}

// BrokerAnswer travels only from the trusted desktop prompt to the waiting
// handler. It must never appear in a state snapshot, diagnostic or receipt.
type BrokerAnswer struct {
	Values   []string `json:"values,omitempty"`
	Remember bool     `json:"remember"`
	Source   string   `json:"source"`
	Username string   `json:"username"`
	Secret   string   `json:"secret"`
	Choice   string   `json:"choice"`
}

type Receipt struct {
	Reused bool   `json:"reused"`
	Time   int64  `json:"time"`
	Host   string `json:"host"`
	Status int    `json:"status"`
	Result string `json:"result"`
}

type Inspect func(context.Context, []byte) ([]byte, error)

// Present opens a separate approval window. The review context ends as
// soon as a decision is made or the requesting tool leaves. Closing the
// window cancels this review only, never a later request.
type Present func(ctx context.Context, request BrokerApproval, dismiss context.CancelFunc)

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
}

type approval struct {
	view     BrokerApproval
	ctx      context.Context
	choices  map[string]string
	decision chan decision
}

type decision struct {
	fields                      []fieldBinding
	values                      [][]byte
	scope                       cacheScope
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
	b.pending = nil
	b.mu.Unlock()
	b.cancel()
	_ = b.server.Close()
	<-b.done
}

func IdleState() BrokerState {
	return BrokerState{Grants: []GrantView{}, Sources: localProviders().names(""), Receipts: []Receipt{}}
}

func (b *Broker) State() BrokerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return BrokerState{Enabled: !b.closed, Grants: b.activeLocked(), Sources: b.sources.names(""), Receipts: slices.Clone(b.receipts)}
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

// Decide is reachable only over the desktop bridge. Selection handles are
// scoped to the current prompt. Never accept a vault path from the caller.
func (b *Broker) Decide(id string, a BrokerAnswer) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.current(id) {
		return errStale
	}
	p := b.pending
	if a.Source != "deny" {
		if !slices.Contains(p.view.Sources, a.Source) || len(a.Values) != len(p.view.Fields) || p.view.Scheme != "basic" && a.Username != "" {
			return errors.New("invalid_input")
		}
		for i, field := range p.view.Fields {
			if !field.accepts(a.Values[i]) {
				return errors.New("invalid_input")
			}
		}
		if p.view.Scheme == "fields" && (len(a.Values) == 0 || a.Secret != "") {
			return errors.New("invalid_input")
		}
		if p.view.Scheme == "basic" && (a.Username == "" || len(a.Username) > 512 || strings.ContainsAny(a.Username, ":\r\n\x00")) {
			return errors.New("invalid_input")
		}
	}
	d := decision{source: a.Source, username: a.Username}
	if a.Remember {
		if p.view.Session == "" || a.Source == "deny" {
			return errors.New("invalid_input")
		}
		d.until = time.Now().Add(credentialLifetime)
	}
	switch a.Source {
	case "deny":
	case "manual":
		if p.view.Scheme != "fields" && !validSecret(p.view.Scheme, []byte(a.Secret)) {
			return errors.New("invalid_input")
		}
		d.secret = []byte(a.Secret)
	case "keychain":
		if p.view.Scheme != "basic" {
			return errors.New("invalid_input")
		}
	case "onepassword":
		d.reference = p.choices[a.Choice]
		if d.reference == "" {
			return errors.New("invalid_input")
		}
	default:
		return errors.New("invalid_input")
	}
	if a.Source != "deny" {
		for _, value := range a.Values {
			d.values = append(d.values, []byte(value))
		}
	}
	select {
	case p.decision <- d:
		b.pending = nil
		return nil
	case <-p.ctx.Done():
		d.clearInputs()
		return errStale
	}
}

func (b *Broker) authorize(ctx context.Context, host, resource, scheme string, scope cacheScope, form requestForm) (decision, bool) {
	ctx, cancel := context.WithTimeout(ctx, approvalTimeout)
	defer cancel()
	p := &approval{
		ctx: ctx, decision: make(chan decision),
		view: BrokerApproval{
			Reason: form.reason, Fields: form.fields, SwitchAccount: form.switchAccount,
			Agent: agentName(ctx), Session: scope.label(), ID: rand.Text(),
			Host: host, Resource: resource, ReusePath: form.reusePath, Scheme: scheme, Sources: b.sources.names(scheme),
		},
	}
	b.mu.Lock()
	if b.closed || ctx.Err() != nil {
		b.mu.Unlock()
		return decision{}, false
	}
	b.pending = p
	b.mu.Unlock()
	b.present(ctx, p.view, cancel)
	var d decision
	select {
	case <-ctx.Done():
	case d = <-p.decision:
	}
	b.mu.Lock()
	if b.pending == p {
		b.pending = nil
	}
	b.mu.Unlock()
	d.scope = scope
	return d, d.source != "" && d.source != "deny"
}

func (b *Broker) record(host string, status int, result string, reused bool) {
	b.mu.Lock()
	b.receipts = append(b.receipts, Receipt{Reused: reused, Time: time.Now().UnixMilli(), Host: host, Status: status, Result: result})
	if len(b.receipts) > 20 {
		b.receipts = b.receipts[1:]
	}
	b.mu.Unlock()
	b.changed()
}
