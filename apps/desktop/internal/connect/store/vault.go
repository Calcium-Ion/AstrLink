package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

var (
	ErrKeystoreLocked = errors.New("connect secure storage is unavailable")
	ErrReviewRequired = errors.New("connect paused pending local installation review")
)

// SecretVault matches keystore.SystemVault. A missing entry is reported as
// keystore.ErrNotFound. Neither platform diagnostics nor secrets are logged.
type SecretVault interface {
	Get(account string) ([]byte, error)
	Set(account string, value []byte) error
}

const KeychainService = "com.astrlink.desktop.connect"

// Vault also supports removing the installation's secrets when forgetting a device.
type Vault interface {
	SecretVault
	Delete(account string) error
}

type migratingVault struct {
	current, legacy Vault
}

// PlatformVault always uses the OS credential store for release builds, even
// if macOS signature verification fails. Only macOS development builds with
// Keychain disabled use an owner-only file, matching keystore.ResolveForStart
// and keystore.SystemRawKeyPins to avoid Login Keychain prompts on rebuild.
func PlatformVault(directory string, isolated bool) Vault {
	return platformVault(runtime.GOOS, buildinfo.Current().Development, keystore.KeychainEnabled(), directory, isolated)
}

func platformVault(goos string, development, darwinKeychain bool, directory string, isolated bool) Vault {
	if goos == "darwin" && development && !darwinKeychain {
		return newFileVault(directory)
	}
	return SystemVault(isolated)
}

// SystemVault uses separate keychain namespaces for normal and isolated installations.
func SystemVault(isolated bool) *migratingVault {
	current, legacy := KeychainService, "astrlink-connect"
	if isolated {
		current += ".dev"
		legacy += "-dev"
	}
	return &migratingVault{keystore.SystemVault(current), keystore.SystemVault(legacy)}
}

func (v *migratingVault) Get(account string) ([]byte, error) {
	data, err := v.current.Get(account)
	if !errors.Is(err, keystore.ErrNotFound) {
		return data, err
	}
	data, err = v.legacy.Get(account)
	if err != nil {
		return nil, err
	}
	// A write failure must leave the only copy intact for the next unlock.
	if err := v.current.Set(account, data); err != nil {
		clear(data)
		return nil, ErrKeystoreLocked
	}
	if err := v.legacy.Delete(account); err != nil && !errors.Is(err, keystore.ErrNotFound) {
		clear(data)
		return nil, ErrKeystoreLocked
	}
	return data, nil
}

func (v *migratingVault) Set(account string, data []byte) error {
	return v.current.Set(account, data)
}

func (v *migratingVault) Delete(account string) error {
	// Forget must also cover an interrupted migration. Remove the legacy
	// entry first so it cannot restore an identity that has been forgotten.
	if err := v.legacy.Delete(account); err != nil && !errors.Is(err, keystore.ErrNotFound) {
		return ErrKeystoreLocked
	}
	return v.current.Delete(account)
}

const maxFileVaultSize = 8 << 10

var errMalformedFileVault = errors.New("malformed connect vault record")

type fileVault struct {
	mu   sync.Mutex
	path string
}

type fileVaultRecord struct {
	Account string  `json:"account"`
	Value   *string `json:"value"`
}

func newFileVault(directory string) *fileVault {
	return &fileVault{path: filepath.Join(directory, "connect-dev.vault")}
}

func (v *fileVault) Get(account string) ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	info, err := os.Lstat(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, keystore.ErrNotFound
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrKeystoreLocked
	}
	record, err := v.readRecord(info)
	if err != nil {
		return nil, ErrKeystoreLocked
	}
	if record.Account != account {
		return nil, keystore.ErrNotFound
	}
	return []byte(*record.Value), nil
}

// readRecord inspects the regular file identified by Lstat while v.mu is held.
// Only a successful read can establish that the record is malformed.
func (v *fileVault) readRecord(info os.FileInfo) (fileVaultRecord, error) {
	f, err := os.Open(v.path)
	if err != nil {
		return fileVaultRecord{}, ErrKeystoreLocked
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || (runtime.GOOS != "windows" && opened.Mode().Perm()&0o077 != 0) {
		return fileVaultRecord{}, ErrKeystoreLocked
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileVaultSize+1))
	defer clear(data)
	if err != nil {
		return fileVaultRecord{}, ErrKeystoreLocked
	}
	var record fileVaultRecord
	if len(data) > maxFileVaultSize || json.Unmarshal(data, &record) != nil ||
		record.Account == "" || record.Value == nil {
		return fileVaultRecord{}, errMalformedFileVault
	}
	return record, nil
}

func (v *fileVault) Set(account string, value []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	data, err := json.Marshal(fileVaultRecord{Account: account, Value: new(string(value))})
	defer clear(data)
	if err != nil || len(data) > maxFileVaultSize {
		return ErrKeystoreLocked
	}
	dir := filepath.Dir(v.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return ErrKeystoreLocked
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return ErrKeystoreLocked
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0700 {
		if err := os.Chmod(dir, 0700); err != nil {
			return ErrKeystoreLocked
		}
	}
	f, err := os.CreateTemp(dir, ".connect-dev.vault.*")
	if err != nil {
		return ErrKeystoreLocked
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return ErrKeystoreLocked
	}
	if err := os.Rename(tmp, v.path); err != nil {
		return ErrKeystoreLocked
	}
	return nil
}

// Delete respects the account on readable records, but lets Forget clear a damaged vault.
func (v *fileVault) Delete(account string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	info, err := os.Lstat(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return ErrKeystoreLocked
	}
	record, err := v.readRecord(info)
	if err != nil && !errors.Is(err, errMalformedFileVault) {
		return ErrKeystoreLocked
	}
	if err == nil && record.Account != account {
		return keystore.ErrNotFound
	}
	// A replacement during inspection is not the file we checked.
	current, err := os.Lstat(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !os.SameFile(info, current) {
		return ErrKeystoreLocked
	}
	if err := os.Remove(v.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrKeystoreLocked
	}
	return nil
}

func OpenSystem(ctx context.Context, directory, name string) (*Store, error) {
	return Open(ctx, directory, name, SystemVault(false))
}

// A single small secure-store value permits replacing the group key and the
// commit epoch together. The two independent keypair seeds never enter SQL.
type vaultRecord struct {
	Epoch     [32]byte
	Identity  [crypto.IdentitySeedSize]byte
	Encap     [crypto.EncapSeedSize]byte
	OutboxKey [32]byte
	crypto.GroupKeys
}

func (v *vaultRecord) device(name string) (crypto.Device, error) {
	k, err := crypto.EncapFromSeed(v.Encap)
	if err != nil {
		return crypto.Device{}, ErrReviewRequired
	}
	return crypto.Device{Name: name, Identity: crypto.IdentityFromSeed(v.Identity), Encap: k}, nil
}

// A prepared replacement retains the last verified record until SQLite
// commits. A subsequent open can finish either side of an interrupted write.
type vaultSlots struct {
	Current  vaultRecord
	Prepared vaultRecord
}

func (v *vaultRecord) clear() { *v = vaultRecord{} }
func (v *vaultSlots) clear()  { v.Current.clear(); v.Prepared.clear() }

func (vaultSlots) String() string               { return "[redacted]" }
func (vaultSlots) GoString() string             { return "[redacted]" }
func (vaultSlots) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

func (v *vaultRecord) valid() bool {
	return v.Epoch != ([32]byte{}) && v.OutboxKey != ([32]byte{}) &&
		v.Identity != ([crypto.IdentitySeedSize]byte{}) && v.Encap != ([crypto.EncapSeedSize]byte{})
}

func (s *Store) readVault() (vaultSlots, error) {
	var v vaultSlots
	data, err := s.vault.Get(s.account)
	defer clear(data)
	if errors.Is(err, keystore.ErrNotFound) {
		return v, keystore.ErrNotFound
	}
	if err != nil {
		return v, ErrKeystoreLocked
	}
	if len(data) != base64.StdEncoding.EncodedLen(binary.Size(v)) {
		return v, ErrReviewRequired
	}
	b := make([]byte, base64.StdEncoding.DecodedLen(len(data)))
	defer clear(b)
	n, err := base64.StdEncoding.Strict().Decode(b, data)
	if err != nil || n != binary.Size(v) {
		return v, ErrReviewRequired
	}
	if _, err := binary.Decode(b[:n], binary.BigEndian, &v); err != nil ||
		(v.Current != (vaultRecord{}) && !v.Current.valid()) ||
		(v.Prepared != (vaultRecord{}) && !v.Prepared.valid()) ||
		(v.Current == (vaultRecord{}) && v.Prepared == (vaultRecord{})) {
		v.clear()
		return vaultSlots{}, ErrReviewRequired
	}
	return v, nil
}

func (s *Store) writeVault(current, prepared vaultRecord) error {
	slots := vaultSlots{current, prepared}
	defer slots.clear()
	defer current.clear()
	defer prepared.clear()
	b, err := binary.Append(nil, binary.BigEndian, &slots)
	if err != nil {
		return ErrKeystoreLocked
	}
	defer clear(b)
	data := make([]byte, base64.StdEncoding.EncodedLen(len(b)))
	base64.StdEncoding.Encode(data, b)
	defer clear(data)
	if s.vault.Set(s.account, data) != nil {
		return ErrKeystoreLocked
	}
	got, err := s.vault.Get(s.account)
	defer clear(got)
	if err != nil || !hmac.Equal(got, data) {
		return ErrKeystoreLocked
	}
	return nil
}

func newRecord() vaultRecord {
	var v vaultRecord
	rand.Read(v.OutboxKey[:])
	rand.Read(v.Identity[:])
	rand.Read(v.Encap[:])
	return v
}
