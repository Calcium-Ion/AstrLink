package acprelay

import (
	"crypto/subtle"
	"net"
	"net/url"
	"strings"
)

// A public history ID alone isn't evidence that a request came from this
// launch. Give the child a separate short-lived proof, never a task handle
// or a relay credential.
type callTag struct {
	ID    string `json:"id"`
	Proof string `json:"proof"`
}

func launchTag(mode string, task *asyncTask) *callTag {
	if mode != "run" {
		return nil
	}
	id := newID()
	if task != nil {
		id = task.turn.ID
	}
	return &callTag{ID: id, Proof: newID()}
}

func (r *Relay) ValidACPCall(id, proof string) bool {
	expected, ok := r.activeCalls.Load(id)
	return ok && subtle.ConstantTimeCompare([]byte(proof), []byte(expected.(string))) == 1
}

func (h *Hub) ValidACPCall(id, proof string) bool {
	return h.relay.ValidACPCall(id, proof)
}

// Use the actual bound port, including a fallback after a port conflict.
func (r *Relay) UseGatewayAddress(address string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gateway = "http://" + address
}

// The desktop also advertises localhost on the same port. Do not treat
// arbitrary loopback ports or third-party endpoints as our gateway.
func gatewayOrigin(raw, gateway string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.Opaque != "" {
		return false
	}
	if strings.EqualFold(u.Scheme+"://"+u.Host, gateway) {
		return true
	}
	return u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "::1") &&
		gateway == "http://"+net.JoinHostPort("127.0.0.1", u.Port())
}
