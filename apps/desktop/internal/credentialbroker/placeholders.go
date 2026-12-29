package credentialbroker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/agentinput"
)

var inputMarkerName = contract.PrivacyTokenName("custom_input")

// Use the gateway's marker format, but never register these mappings with
// its general response/tool restoration path. A reviewed destination may
// consume a marker once, in the originating agent session.
func newInputMarker() string {
	var nonce [contract.PrivacyTokenHexLength / 2]byte
	rand.Read(nonce[:])
	return contract.PrivacyToken("<"+inputMarkerName+">", hex.EncodeToString(nonce[:]))
}

func inputScope(base cacheScope, field agentinput.Field) cacheScope {
	// A destination is authorized at consumption, not at form creation.
	field.Header = ""
	// Bind the entire public declaration, including the opaque marker. Neither
	// the original value nor a digest of that value is part of the lookup key.
	descriptor, _ := json.Marshal(field)
	base.form = sha256.Sum256(descriptor)
	base.host = field.Label
	return base
}

func (b *Broker) protectInputs(base cacheScope, fields []agentinput.Field, values [][]byte) (map[string]string, bool) {
	until := time.Now().Add(credentialLifetime)
	issued := make(map[string]string, len(fields))
	for i, field := range fields {
		field.Placeholder = newInputMarker()
		scope := inputScope(base, field)
		if b.rememberWithRef(scope, until, field.Placeholder, "", values[i]) == "" {
			for _, previous := range fields[:i] {
				previous.Placeholder = issued[previous.ID]
				b.forgetAccount(inputScope(base, previous), false)
			}
			return nil, false
		}
		issued[field.ID] = field.Placeholder
	}
	return issued, true
}

// Check availability without decrypting anything before the user has reviewed
// the exact destination. Recheck at the point of use.
func (b *Broker) availableInputs(base cacheScope, fields []agentinput.Field) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, field := range fields {
		if field.Placeholder == "" {
			continue
		}
		g := b.grants[inputScope(base, field)]
		if g == nil || g.ref != field.Placeholder || g.expired(time.Now()) {
			return false
		}
	}
	return !b.closed
}

// Keep revocation and expiry effective until the reviewed command exits.
func (b *Broker) takeInputs(base cacheScope, fields []agentinput.Field, values [][]byte, cancel context.CancelFunc) (release func(), ok bool) {
	var consumed []cacheScope
	release = func() {
		for _, scope := range consumed {
			b.forgetAccount(scope, false)
		}
		if len(consumed) > 0 {
			b.changed()
		}
	}
	for i, field := range fields {
		if field.Placeholder == "" {
			continue
		}
		scope := inputScope(base, field)
		d, found := b.reuse(scope, field.Placeholder, cancel)
		if !found {
			return release, false
		}
		consumed = append(consumed, scope)
		values[i] = d.secret // ownership passes to the review decision's clearInputs
	}
	return release, true
}
