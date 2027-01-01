package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/store"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/transport"
	"github.com/QuantumNous/astrlink/desktop/internal/keystore"
)

func configureStore(c *Config) error {
	if c.Store != nil {
		if c.Directory != "" || c.Vault != nil {
			return connect.InvalidFrame
		}
		return nil
	}
	if c.Directory == "" || c.DeviceName == "" || c.ResetStore != nil {
		return connect.InvalidFrame
	}
	dir, err := filepath.Abs(c.Directory)
	if err != nil {
		return connect.InvalidFrame
	}
	c.Directory = dir
	if c.Vault == nil {
		c.Vault = store.PlatformVault(dir, false)
	}
	return nil
}

// Resume restores the saved transport after the desktop's startup verification. A fresh
// install must not create a database, prompt for a vault or start networking.
func (s *Service) Resume(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.lifetime.Err() != nil {
		return context.Canceled
	}
	if s.net != nil {
		s.net.wakeVault()
		s.net.refreshPeers()
		return nil
	}
	defer s.notify()
	if err := s.openExisting(ctx); err != nil {
		if s.forgetMarked && errors.Is(err, store.ErrReviewRequired) {
			return nil
		}
		return err
	}
	// Only an authenticated pending flag authorizes automatic cleanup.
	// A marker alone keeps Connect paused for an explicit retry, including
	// after the DB was deleted but the vault was still locked.
	if s.host != nil && s.settings.forgetPending {
		return s.finishForget(ctx, false)
	}
	if s.forgetMarked || !s.settings.enabled {
		return nil
	}
	return s.start(ctx, s.settings, true)
}

func (s *Service) openExisting(ctx context.Context) error {
	if s.host == nil {
		if _, err := os.Stat(filepath.Join(s.cfg.Directory, "connect.db")); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return safe(err)
		}
		if err := s.open(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) open(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host != nil {
		return nil
	}
	s.host, s.openErr = store.Open(ctx, s.cfg.Directory, s.cfg.DeviceName, s.cfg.Vault)
	if s.openErr == nil {
		state, err := s.host.Snapshot(ctx)
		if err != nil {
			_ = s.host.Close()
			s.host = nil
			s.openErr = err
			return safe(err)
		}
		defer state.GroupKeys.Clear()
		s.restoreHashes(ctx, state.Device.Identity.Public())
		if err := s.recoverActivation(ctx); err != nil {
			_ = s.host.Close()
			s.host = nil
			s.openErr = err
			return safe(err)
		}
	}
	return safe(s.openErr)
}

// SaveSettings can fail after SQLite commits, and the vault can remain
// locked through rollback. A pending marker can only veto startup. Remove it
// after both stores agree, or after recovering disabled consent on reopen.
const activationPending = "connect-activation-pending"

func (s *Service) commitActivation(ctx context.Context, opt settings) error {
	var marker string
	if s.cfg.Directory != "" {
		marker = filepath.Join(s.cfg.Directory, activationPending)
		// An empty directory can survive a locked rollback and be reused
		// on retry without opening or truncating an existing file.
		if err := os.Mkdir(marker, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	err := s.host.SaveSettings(ctx, opt.persistent(), nil, nil)
	if err == nil && marker != "" {
		err = os.Remove(marker)
	}
	if err == nil {
		return nil
	}
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), transport.AttemptTimeout)
	defer cancel()
	s.mu.Lock()
	s.settings.enabled = false
	off := s.settings.persistent()
	s.mu.Unlock()
	if rollback := s.host.SaveSettings(recovery, off, nil, nil); rollback == nil && marker != "" {
		_ = os.Remove(marker)
	}
	return err
}

func (s *Service) recoverActivation(ctx context.Context) error {
	if err := s.loadSettings(ctx); err != nil {
		return err
	}
	marker := filepath.Join(s.cfg.Directory, activationPending)
	if _, err := os.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if s.settings.enabled {
		s.settings.enabled = false
		if err := s.host.SaveSettings(ctx, s.settings.persistent(), nil, nil); err != nil {
			return err
		}
	}
	return os.Remove(marker)
}

const forgetPendingFile = "connect-forget-pending"

// Read the marker before the first GetSnapshot, without opening a database
// or prompting the vault on a fresh installation.
func (s *Service) loadForgetMarker() error {
	_, err := os.Lstat(filepath.Join(s.cfg.Directory, forgetPendingFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	s.forgetMarked = err == nil
	return err
}

// An empty file is the complete intent. Exclusive creation makes it visible
// atomically without truncating or following an existing path on retries.
func (s *Service) markForget() error {
	if s.cfg.Directory == "" {
		return nil
	}
	path := filepath.Join(s.cfg.Directory, forgetPendingFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		err = f.Close()
	} else if errors.Is(err, os.ErrExist) {
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() {
			return connect.VerifyFailed
		}
		err = nil
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.forgetMarked = true
	s.mu.Unlock()
	return nil
}

// Called only for an explicit clearPairing after every worker has stopped.
// Keep the key until every local file is gone so a failed unlink leaves the
// pending installation readable. Never recursively remove a host directory.
func (s *Service) forget(ctx context.Context) error {
	// Admission jobs outlive the network. Invalidate their claims under
	// s.mu before the store can be detached, even if cleanup later fails.
	clear(s.operations)
	if s.cfg.Directory == "" {
		if s.cfg.ResetStore == nil {
			return connect.NotAllowed
		}
		fresh, err := s.cfg.ResetStore(ctx)
		if err != nil || fresh == nil {
			return connect.VerifyFailed
		}
		s.host = fresh
		return nil
	}
	if s.host != nil {
		err := s.host.Close()
		s.host = nil
		if err != nil {
			return connect.VerifyFailed
		}
	}
	for _, name := range []string{hashFile, activationPending, "connect.db-journal", "connect.db-shm", "connect.db-wal", "connect.db"} {
		if err := s.removeFile(filepath.Join(s.cfg.Directory, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return connect.VerifyFailed
		}
	}
	if err := s.cfg.Vault.Delete(store.VaultAccount(s.cfg.Directory)); err != nil && !errors.Is(err, keystore.ErrNotFound) {
		return store.ErrKeystoreLocked
	}
	if err := s.removeFile(filepath.Join(s.cfg.Directory, forgetPendingFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return connect.VerifyFailed
	}
	return nil
}

// Import signed metadata from pre-transactional installations once.
const hashFile = "connect-rekey-hashes.json"
const hashDomain = "rekey-read-hashes"

type creationHashes struct {
	Hashes    map[string]string `json:"hashes"`
	Signature connect.Signature `json:"signature"`
}

func (s *Service) restoreHashes(ctx context.Context, identity crypto.IdentityPublicKey) {
	f, err := os.Open(filepath.Join(s.cfg.Directory, hashFile))
	if err != nil {
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, connect.MaxBoxBytes+1))
	var record creationHashes
	if err != nil || connect.DecodeBoxStrict(data, &record) != nil || len(record.Hashes) == 0 {
		return
	}
	body, err := connect.CanonicalJSON(record.Hashes)
	if err == nil && identity.Verify(hashDomain, body, record.Signature) == nil {
		if s.host.ImportRekeyHashes(ctx, record.Hashes) == nil {
			_ = f.Close()
			_ = os.Remove(filepath.Join(s.cfg.Directory, hashFile))
		}
	}
}
