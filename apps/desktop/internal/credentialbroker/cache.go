package credentialbroker

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

const (
	credentialLifetime = 15 * time.Minute
	maxGrants          = 32
)

// ID is for revocation in the main window. The calling tool receives a
// separate, session-bound selector that never appears in desktop state.
type GrantView struct {
	ID        string `json:"id"`
	Session   string `json:"session"`
	Host      string `json:"host"`
	ReusePath string `json:"reuse_path,omitempty"`
	Scheme    string `json:"scheme"`
	Expires   int64  `json:"expires"`
}

// Per-grant keys and ciphertext exist only in the desktop process. Encryption
// limits incidental exposure of idle values, not compromise of the process.
type grant struct {
	ref       string
	id        string
	reusePath string
	expires   time.Time
	key       [32]byte
	sealed    []byte
	timer     *time.Timer
	cancel    context.CancelFunc
}

func (scope cacheScope) associatedData(expires time.Time) []byte {
	data := binary.BigEndian.AppendUint64(nil, uint64(scope.process.pid))
	data = binary.BigEndian.AppendUint64(data, uint64(scope.process.started))
	data = binary.BigEndian.AppendUint64(data, uint64(expires.UnixMilli()))
	data = append(data, scope.process.agent...)
	data = append(data, 0)
	data = append(data, scope.session[:]...)
	data = append(data, scope.form[:]...)
	data = append(data, scope.resource[:]...)
	data = append(data, scope.host...)
	data = append(data, 0)
	return append(data, scope.scheme...)
}

func (g *grant) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(g.key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (g *grant) expired(now time.Time) bool {
	// Check both clocks. Suspension may pause the monotonic clock.
	return !now.Before(g.expires) || now.UnixMilli() >= g.expires.UnixMilli()
}

func (b *Broker) discardLocked(scope cacheScope) {
	g := b.grants[scope]
	if g == nil {
		return
	}
	delete(b.grants, scope)
	if g.timer != nil {
		g.timer.Stop()
	}
	if g.cancel != nil {
		g.cancel()
	}
	clear(g.key[:])
	clear(g.sealed)
}

// Retain a credential only after an approved request succeeds and passes
// response inspection. A hit never extends the original expiry.
func (b *Broker) remember(scope cacheScope, until time.Time, username string, secret []byte, values ...[]byte) string {
	return b.rememberWithRefAndPath(scope, "", until, "alr_"+rand.Text(), username, secret, values...)
}

func (b *Broker) rememberPath(scope cacheScope, reusePath string, until time.Time, username string, secret []byte, values ...[]byte) string {
	return b.rememberWithRefAndPath(scope, reusePath, until, "alr_"+rand.Text(), username, secret, values...)
}

func (b *Broker) rememberWithRef(scope cacheScope, until time.Time, ref, username string, secret []byte, values ...[]byte) string {
	return b.rememberWithRefAndPath(scope, "", until, ref, username, secret, values...)
}

func (b *Broker) rememberWithRefAndPath(scope cacheScope, reusePath string, until time.Time, ref, username string, secret []byte, values ...[]byte) string {
	if scope.label() == "" || until.IsZero() {
		return ""
	}
	g := &grant{id: rand.Text(), ref: ref, reusePath: reusePath, expires: until}
	rand.Read(g.key[:])
	aead, err := g.aead()
	if err != nil {
		clear(g.key[:])
		return ""
	}
	// All accepted inputs exclude NUL, including text and dropdown values.
	plain := bytes.Join(append([][]byte{[]byte(username), secret}, values...), []byte{0})
	g.sealed = aead.Seal(nil, nil, plain, scope.associatedData(until))
	clear(plain)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || g.expired(time.Now()) {
		clear(g.key[:])
		clear(g.sealed)
		return ""
	}
	if b.grants == nil {
		b.grants = make(map[cacheScope]*grant)
	}
	b.discardLocked(scope)
	if len(b.grants) >= maxGrants {
		var first cacheScope
		for k, v := range b.grants {
			if first.process.pid == 0 || v.expires.Before(b.grants[first].expires) {
				first = k
			}
		}
		b.discardLocked(first)
	}
	b.grants[scope] = g
	id := g.id
	g.timer = time.AfterFunc(time.Until(until), func() { b.revoke(scope, id) })
	return g.ref
}

func (b *Broker) revoke(scope cacheScope, id string) {
	b.mu.Lock()
	g := b.grants[scope]
	changed := g != nil && g.id == id
	if changed {
		b.discardLocked(scope)
	}
	b.mu.Unlock()
	if changed {
		b.notifyChanged()
	}
}

// Fresh approval retires the previous selector for this scope, even if the
// user picked "once". An account switch also retires other field sets and
// authentication methods on the same host in this session.
func (b *Broker) forgetAccount(scope cacheScope, switchAccount bool) {
	if scope.label() == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !switchAccount {
		b.discardLocked(scope)
		return
	}
	for other := range b.grants {
		if other.process == scope.process && other.session == scope.session && other.host == scope.host && other.scheme != agentinput.Placeholder {
			b.discardLocked(other)
		}
	}
}

func (b *Broker) Revoke(id string) {
	b.mu.Lock()
	for scope, g := range b.grants {
		if g.id == id {
			b.discardLocked(scope)
			break
		}
	}
	b.mu.Unlock()
	b.notifyChanged()
}

func (b *Broker) activeLocked() []GrantView {
	views := make([]GrantView, 0, len(b.grants))
	now := time.Now()
	for scope, g := range b.grants {
		if g.expired(now) {
			b.discardLocked(scope)
			continue
		}
		views = append(views, GrantView{ID: g.id, Session: scope.label(), Host: scope.host, ReusePath: g.reusePath, Scheme: scope.scheme, Expires: g.expires.UnixMilli()})
	}
	slices.SortFunc(views, func(a, b GrantView) int { return strings.Compare(a.ID, b.ID) })
	return views
}

// The broker admits only one request at a time. While that request uses a
// grant, revocation and expiry also cancel its in-flight transport.
func (b *Broker) reuse(scope cacheScope, ref string, cancel context.CancelFunc) (decision, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.grants[scope]
	if b.closed || g == nil || ref == "" || ref != g.ref {
		return decision{}, false
	}
	if g.expired(time.Now()) {
		b.discardLocked(scope)
		return decision{}, false
	}
	aead, err := g.aead()
	if err != nil {
		b.discardLocked(scope)
		return decision{}, false
	}
	plain, err := aead.Open(nil, nil, g.sealed, scope.associatedData(g.expires))
	parts := bytes.Split(plain, []byte{0})
	if err != nil || len(parts) < 2 || (scope.scheme != "fields" && len(parts[1]) == 0) || (scope.scheme == "fields" && len(parts) < 3) {
		clear(plain)
		b.discardLocked(scope)
		return decision{}, false
	}
	username := string(parts[0])
	clear(parts[0])
	g.cancel = cancel
	return decision{source: "cached", username: username, secret: parts[1], values: parts[2:]}, true
}

func (b *Broker) finishReuse(scope cacheScope, status int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if g := b.grants[scope]; g != nil {
		g.cancel = nil
		if status == 401 || status == 403 || g.expired(time.Now()) {
			b.discardLocked(scope)
		}
	}
}
