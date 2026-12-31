package crypto

import (
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/binary"

	"github.com/QuantumNous/astrlink/contracts/connect"
)

const EncapSeedSize = mlkem.SeedSize + 32

type EncapKeyPair struct {
	private hpke.PrivateKey
	public  hpke.PublicKey
}

func GenerateEncapKeyPair() (*EncapKeyPair, error) {
	var seed [EncapSeedSize]byte
	rand.Read(seed[:])
	defer clear(seed[:])
	return EncapFromSeed(seed)
}

func EncapFromSeed(seed [EncapSeedSize]byte) (*EncapKeyPair, error) {
	defer clear(seed[:])
	pq, err := mlkem.NewDecapsulationKey768(seed[:mlkem.SeedSize])
	if err != nil {
		return nil, connect.VerifyFailed
	}
	x, err := ecdh.X25519().NewPrivateKey(seed[mlkem.SeedSize:])
	if err != nil {
		return nil, connect.VerifyFailed
	}
	private, err := hpke.NewHybridPrivateKey(pq, x)
	if err != nil {
		return nil, connect.VerifyFailed
	}
	public, err := hpke.NewHybridPublicKey(pq.EncapsulationKey(), x.PublicKey())
	if err != nil {
		return nil, connect.VerifyFailed
	}
	return &EncapKeyPair{private, public}, nil
}

func (k *EncapKeyPair) Public() []byte {
	if k == nil || k.public == nil {
		return nil
	}
	return k.public.Bytes()
}

func parseEncap(p []byte) (hpke.PublicKey, error) {
	return hpke.MLKEM768X25519().NewPublicKey(p)
}

func groupContext(groupID string, keyGen uint64) []byte {
	b := binary.BigEndian.AppendUint64(nil, uint64(len(groupID)))
	b = append(b, groupID...)
	return binary.BigEndian.AppendUint64(b, keyGen)
}

func envelopeInfo(groupID string, keyGen uint64, recipient string, role connect.Role) []byte {
	b := append([]byte("astrlink/connect-group-key/v1\x00"+connect.KEMAlgHybrid+"\x00"), groupContext(groupID, keyGen)...)
	b = binary.BigEndian.AppendUint64(b, uint64(len(recipient)))
	return append(append(b, recipient...), role...)
}

func SealGroupKeyEnvelope(public []byte, groupID string, keyGen uint64, recipient string, role connect.Role, keys GroupKeys) ([]byte, error) {
	defer keys.Clear()
	p, err := parseEncap(public)
	if err != nil || groupID == "" || keyGen == 0 || recipient == "" || !role.Valid() || keys.GroupKey == (GroupSyncKey{}) {
		return nil, connect.VerifyFailed
	}
	data := keys.GroupKey[:]
	if role == connect.Primary {
		if !keys.Valid(role) {
			return nil, connect.VerifyFailed
		}
		data = append(data, keys.GroupWriteSecret[:]...)
		defer clear(data)
	}
	sealed, err := hpke.Seal(p, hpke.HKDFSHA256(), hpke.AES256GCM(), envelopeInfo(groupID, keyGen, recipient, role), data)
	if err != nil {
		return nil, connect.VerifyFailed
	}
	return sealed, nil
}

func OpenGroupKeyEnvelope(k *EncapKeyPair, groupID string, keyGen uint64, recipient string, role connect.Role, sealed []byte) (GroupKeys, error) {
	size := 32
	if role == connect.Primary {
		size = 64
	}
	if k == nil || k.private == nil || groupID == "" || keyGen == 0 || recipient == "" || !role.Valid() || len(sealed) != mlkem.CiphertextSize768+32+size+16 {
		return GroupKeys{}, connect.VerifyFailed
	}
	data, err := hpke.Open(k.private, hpke.HKDFSHA256(), hpke.AES256GCM(), envelopeInfo(groupID, keyGen, recipient, role), sealed)
	defer clear(data)
	if err != nil || len(data) != size {
		return GroupKeys{}, connect.VerifyFailed
	}
	var keys GroupKeys
	copy(keys.GroupKey[:], data)
	copy(keys.GroupWriteSecret[:], data[32:])
	if !keys.Valid(role) {
		keys.Clear()
		return GroupKeys{}, connect.VerifyFailed
	}
	return keys, nil
}
