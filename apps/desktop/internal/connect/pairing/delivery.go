package pairing

import (
	"crypto/hmac"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
)

// The only permitted token serialization is this authenticated TLS payload.
type wireTokens group.BoxTokens
type delivery struct {
	CatchUpCount int                 `json:"catch_up_count,omitempty"`
	HistoryCount int                 `json:"history_count,omitempty"`
	Manifest     group.GroupManifest `json:"manifest"`
	Envelope     []byte              `json:"envelope"`
	Tokens       wireTokens          `json:"tokens"`
}

func prepare(state store.State, member group.Member, pending ...group.GroupManifest) (delivery, error) {
	defer state.GroupKeys.Clear()
	next := state.Manifest
	var grant group.GroupManifest
	existing, err := next.Member(member.DeviceID)
	switch err {
	case nil:
		if next.Admit(member.PublicDevice) != nil || existing.Role != member.Role || existing.Scope != member.Scope || len(pending) != 1 || pending[0].VerifyInitial(state.Device.Identity.DeviceID()) != nil || pending[0].Admit(member.PublicDevice) != nil {
			return delivery{}, connect.NotAllowed
		}
		grant = pending[0]
	case connect.NotAllowed:
		if len(pending) != 0 {
			return delivery{}, connect.StaleGeneration
		}
		next, err = next.Add(state.Device.Identity, member)
		if err != nil {
			return delivery{}, err
		}
		grant = next
	default:
		return delivery{}, err
	}
	wrapped, err := crypto.SealGroupKeyEnvelope(member.Encap, next.GroupID, next.KeyGen, member.DeviceID, member.Role, state.GroupKeys)
	if err != nil {
		return delivery{}, err
	}
	tokens, err := group.TokensFor(member.Role, state.GroupKeys, next.GroupID, next.KeyGen)
	if err != nil {
		return delivery{}, err
	}
	return delivery{Manifest: grant, Envelope: wrapped, Tokens: wireTokens(tokens)}, nil
}

func (d delivery) verify(inviter crypto.PublicDevice, local crypto.Device, p proposal, history ...group.GroupManifest) (crypto.GroupKeys, error) {
	var empty crypto.GroupKeys
	m := d.Manifest
	if m.Generation < 2 || m.VerifyInitial(inviter.DeviceID) != nil || m.Admit(inviter) != nil || m.Admit(local.Public()) != nil {
		return empty, connect.VerifyFailed
	}
	if d.HistoryCount < 0 || d.HistoryCount > len(history) || len(history)-d.HistoryCount != d.CatchUpCount {
		return empty, connect.VerifyFailed
	}
	path, err := m.GrantPath(history[:d.HistoryCount], history[d.HistoryCount:])
	if err != nil {
		return empty, connect.VerifyFailed
	}
	m = path[len(path)-1]
	issuer, err := m.Member(inviter.DeviceID)
	if err != nil || issuer.Role != connect.Primary || m.Admit(inviter) != nil || m.Admit(local.Public()) != nil {
		return empty, connect.NotAllowed
	}
	id := local.Identity.DeviceID()
	member, err := m.Member(id)
	if err != nil || member.Role != p.Role || member.Scope != p.Scope {
		return empty, connect.VerifyFailed
	}
	key, err := crypto.OpenGroupKeyEnvelope(local.Encap, m.GroupID, m.KeyGen, id, p.Role, d.Envelope)
	if err != nil {
		return empty, err
	}
	defer key.Clear()
	expected, err := group.TokensFor(p.Role, key, m.GroupID, m.KeyGen)
	defer expected.Clear()
	if err != nil || !hmac.Equal(expected.Read, d.Tokens.Read) || !hmac.Equal(expected.Write, d.Tokens.Write) {
		return empty, connect.VerifyFailed
	}
	return key, nil
}
