package group

import (
	"bytes"
	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
)

func DefaultScope(role connect.Role) connect.SyncScope {
	if !role.Valid() {
		return connect.SyncScope{}
	}
	sensitive := role != connect.Restricted
	return connect.SyncScope{Services: true, Credentials: sensitive, Policies: true, Pricing: true, Tokens: sensitive}
}

func CanRequestInput(role connect.Role) bool {
	return role == connect.Primary || role == connect.Follower
}

func CanApproveInput(role connect.Role, enabled bool) bool {
	return role == connect.Primary && enabled
}

func DefaultRemoteUpdate(role connect.Role) bool {
	return role == connect.Primary || role == connect.Follower
}

type BoxTokens struct {
	Read  []byte `json:"read_token"`
	Write []byte `json:"write_token,omitempty"`
}

func (BoxTokens) String() string               { return "[redacted]" }
func (BoxTokens) GoString() string             { return "[redacted]" }
func (BoxTokens) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }
func (b *BoxTokens) Clear()                    { clear(b.Read); clear(b.Write) }

func TokensFor(role connect.Role, keys crypto.GroupKeys, groupID string, keyGen uint64) (BoxTokens, error) {
	defer keys.Clear()
	if !role.Valid() {
		return BoxTokens{}, connect.NotAllowed
	}
	b, err := crypto.DeriveReadBoxSecrets(keys.GroupKey, groupID, keyGen)
	if err != nil {
		return BoxTokens{}, err
	}
	defer b.Clear()
	t := BoxTokens{Read: bytes.Clone(b.ReadToken[:])}
	if role == connect.Primary {
		if !keys.Valid(role) {
			t.Clear()
			return BoxTokens{}, connect.NotAllowed
		}
		token, err := crypto.DeriveWriteToken(keys.GroupWriteSecret, groupID, keyGen)
		if err != nil {
			t.Clear()
			return BoxTokens{}, err
		}
		t.Write = token[:]
	}
	return t, nil
}
