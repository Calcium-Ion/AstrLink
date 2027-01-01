package store

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/netip"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

// LANNetwork binds consent to both the adapter and its network, independent
// of the host address assigned by DHCP.
type LANNetwork struct {
	Interface string       `json:"interface"`
	Prefix    netip.Prefix `json:"prefix"`
}

// LocalSettings is covered by the installation checkpoint. Older records
// without explicit consent to resume default to disabled.
type LocalSettings struct {
	LocalAllowRemoteInputApproval bool         `json:"local_allow_remote_input_approval,omitempty"`
	ForgetPending                 bool         `json:"forget_pending,omitempty"`
	ApprovedLAN                   []LANNetwork `json:"approved_lan,omitempty"`
	Enabled                       bool         `json:"enabled"`
	LAN                           bool         `json:"lan"`
	Tailscale                     bool         `json:"tailscale"`
	Relay                         bool         `json:"relay"`
	RelayMode                     string       `json:"relay_mode"`
	CustomRelayURL                string       `json:"custom_relay_url"`
	Discovery                     bool         `json:"discovery"`
	AutoSyncOnSave                bool         `json:"auto_sync_on_save"`
	LocalConfirmBeforeSync        bool         `json:"local_confirm_before_sync"`
	SyncBoxEnabled                bool         `json:"sync_box_enabled"`
}

func (s *Store) LocalSettings(ctx context.Context) (*LocalSettings, error) {
	var settings *LocalSettings
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		settings, err = tx.localSettings()
		return err
	})
	return settings, err
}

func (tx *transaction) localSettings() (*LocalSettings, error) {
	var data []byte
	err := tx.QueryRow("SELECT settings FROM local_settings WHERE id=1").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v LocalSettings
	if connect.DecodeStrict(data, &v) != nil {
		return nil, ErrReviewRequired
	}
	return &v, nil
}

func (tx *transaction) clearInputConsent() error {
	v, err := tx.localSettings()
	if err != nil || v == nil || !v.LocalAllowRemoteInputApproval {
		return err
	}
	v.LocalAllowRemoteInputApproval = false
	data, err := connect.CanonicalJSON(v)
	if err != nil {
		return err
	}
	_, err = tx.Exec("UPDATE local_settings SET settings=? WHERE id=1", data)
	return err
}

func (s *Store) SaveSettings(ctx context.Context, v LocalSettings, scope *connect.SyncScope, allow *bool) error {
	data, err := connect.CanonicalJSON(v)
	if err != nil || len(data) > connect.MaxControlFrame || scope != nil && scope.Validate() != nil {
		return connect.InvalidFrame
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if v.LocalAllowRemoteInputApproval {
			state, err := tx.state()
			defer state.GroupKeys.Clear()
			if err != nil {
				return err
			}
			me, err := state.Manifest.Member(tx.deviceID)
			if err != nil || me.Role != connect.Primary {
				return connect.NotAllowed
			}
		}
		if scope != nil {
			raw, err := connect.CanonicalJSON(scope)
			if err != nil {
				return err
			}
			if err := tx.updatePeer("UPDATE peers SET scope_override=? WHERE device_id=?", raw, tx.deviceID); err != nil {
				return err
			}
		}
		if allow != nil {
			if err := tx.updatePeer("UPDATE peers SET allow_remote_update=? WHERE device_id=?", *allow, tx.deviceID); err != nil {
				return err
			}
		}
		_, err := tx.Exec("INSERT OR REPLACE INTO local_settings VALUES(1,?)", data)
		return err
	})
}

// RegistrationToken derives an installation-only capability. Sharing a
// group key permits dialing but never grants another installation's slot.
func (s *Store) RegistrationToken(ctx context.Context, groupID string, gen uint64) (string, error) {
	var token string
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var ok bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM group_manifest WHERE group_id=? AND key_gen=?)", groupID, gen).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return connect.StaleGeneration
		}
		salt := binary.BigEndian.AppendUint64([]byte(groupID), gen)
		b, err := hkdf.Key(sha256.New, tx.secrets.OutboxKey[:], salt, "astrlink/connect-route/v1/register", 32)
		defer clear(b)
		if err != nil {
			return connect.VerifyFailed
		}
		token = base64.RawURLEncoding.EncodeToString(b)
		return nil
	})
	return token, err
}

func (s *Store) SyncWatermark(ctx context.Context) (keyGen, received, applied uint64, err error) {
	w, err := s.SyncCheckpoint(ctx)
	return w.KeyGen, w.Received, w.Applied, err
}

type SyncCheckpoint struct {
	KeyGen, Received, Applied uint64
	BoxDigest, CacheTag       string
}

// SyncCheckpoint restores only the provenance of the applied revision.
// A newer staged package is verified separately by ReadStagedPackage.
func (s *Store) SyncCheckpoint(ctx context.Context) (SyncCheckpoint, error) {
	var w SyncCheckpoint
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var raw []byte
		if err := tx.QueryRow("SELECT max_key_gen,received_revision,applied_revision,received_digest FROM sync_watermarks JOIN group_manifest USING(group_id)").Scan(&w.KeyGen, &w.Received, &w.Applied, &raw); err != nil {
			return err
		}
		if digest, origin := splitDigest(raw); origin.FromBox && w.Applied > 0 && w.Received == w.Applied {
			w.BoxDigest = hex.EncodeToString(digest)
			w.CacheTag = origin.CacheTag
		}
		return nil
	})
	return w, err
}

// OpenApplied verifies a competing or cached ciphertext at the exact
// applied watermark, without admitting a replay through StageSync.
func (s *Store) OpenApplied(ctx context.Context, p connect.SyncPackage) ([]byte, bool, error) {
	var plain []byte
	var same bool
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		st, err := tx.state()
		if err != nil {
			return err
		}
		defer st.GroupKeys.Clear()
		h := crypto.SyncHeader(p.Header)
		if h.KeyGen != st.Manifest.KeyGen || connect.SyncPushRequest(p).Validate() != nil {
			return connect.InvalidFrame
		}
		var prior []byte
		err = tx.QueryRow("SELECT received_digest FROM sync_watermarks WHERE group_id=? AND applied_revision=? AND received_revision=?", st.Manifest.GroupID, h.SyncRevision, h.SyncRevision).Scan(&prior)
		if err != nil {
			return connect.StaleRevision
		}
		signer, err := st.Manifest.Member(p.Signature.SignerDeviceID)
		if err != nil || signer.Role != connect.Primary || crypto.VerifySyncPackage(signer.Identity, h, p.Sealed, p.Signature) != nil {
			return connect.VerifyFailed
		}
		box, err := crypto.DeriveReadBoxSecrets(st.GroupKey, st.Manifest.GroupID, h.KeyGen)
		defer box.Clear()
		if err != nil || box.MailboxID != h.MailboxID {
			return connect.VerifyFailed
		}
		digest := sha256.Sum256(p.Sealed)
		prior, _ = splitDigest(prior)
		same = len(prior) == 32 && digest == [32]byte(prior)
		plain, err = crypto.OpenSyncPackage(box.SyncPayloadKey, h, p.Sealed)
		return err
	})
	if err != nil {
		clear(plain)
		return nil, false, err
	}
	return plain, same, nil
}

// PrepareInvite lets pairing.NewInvite validate a proposed founder without
// persisting a group until the transport has been successfully reserved.
func (s *Store) PrepareInvite(ctx context.Context, reserve func(*Store) error) error {
	st, err := s.Snapshot(ctx)
	defer st.GroupKeys.Clear()
	if err != nil {
		return err
	}
	if st.Manifest.Generation != 0 {
		return reserve(s)
	}
	st.Manifest, err = group.NewManifest(st.Device)
	if err != nil {
		return err
	}
	view := &Store{parent: s}
	view.preview.Store(&st)
	defer view.preview.Store(nil)
	if err := reserve(view); err != nil {
		return err
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if tx.secrets.GroupKey != (crypto.GroupSyncKey{}) {
			return connect.StaleGeneration
		}
		return tx.install(st.Manifest, crypto.NewGroupKeys(), GroupCreated)
	})
}

// PendingOperations lists claims for reconciliation after startup verification.
func (s *Store) PendingOperations(ctx context.Context) (map[OperationID]ClaimID, error) {
	pending := make(map[OperationID]ClaimID)
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		rows, err := tx.Query("SELECT operation_id,claim_id FROM operations WHERE status=? AND created_at>?", Pending, tx.now.Add(-7*24*time.Hour).UnixNano())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, claim []byte
			if err := rows.Scan(&id, &claim); err != nil {
				return err
			}
			if len(id) != 16 || len(claim) != 16 {
				return ErrReviewRequired
			}
			pending[OperationID(id)] = ClaimID(claim)
			clear(claim)
		}
		return rows.Err()
	})
	return pending, err
}

func (s *Store) Operation(ctx context.Context, id OperationID) (Status, ClaimID, error) {
	var status Status
	var claim ClaimID
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var data []byte
		err := tx.QueryRow("SELECT status,claim_id FROM operations WHERE operation_id=?", id[:]).Scan(&status, &data)
		defer clear(data)
		if err != nil {
			return err
		}
		if status == Pending && len(data) == len(claim) {
			copy(claim[:], data)
		}
		return nil
	})
	return status, claim, err
}

// ImportRekeyHashes only fills legacy rows whose creation hash predates
// the transactional outbox. Existing authenticated entries are immutable.
func (s *Store) ImportRekeyHashes(ctx context.Context, hashes map[string]string) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		for id, h := range hashes {
			if len(h) != 43 {
				return connect.InvalidFrame
			}
			if _, err := tx.Exec("UPDATE pending_rekeys SET read_token_hash=? WHERE mailbox_id=? AND read_token_hash IS NULL", h, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReleaseUnstartedOperation permits retry only when the coordinator refused
// admission. An accepted operation retains its original durable claim.
func (s *Store) ReleaseUnstartedOperation(ctx context.Context, id OperationID, claim ClaimID) error {
	if claim == (ClaimID{}) {
		return connect.NotAllowed
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		result, err := tx.Exec("DELETE FROM operations WHERE operation_id=? AND status=? AND claim_id=?", id[:], Pending, claim[:])
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return connect.NotAllowed
		}
		_, err = tx.Exec("UPDATE local_state SET operation_epoch=operation_epoch+1")
		return err
	})
}

// PendingCancellations survives both a dropped session and a host restart.
// These are local delivery obligations, independent of mailbox intent expiry.
func (s *Store) PendingCancellations(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string)
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		rows, err := tx.Query("SELECT device_id,operation_id FROM pending_cancels")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, op string
			if err := rows.Scan(&id, &op); err != nil {
				return err
			}
			out[id] = op
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) QueueCancellation(ctx context.Context, id, op string) error {
	if !connect.ValidOperationID(op) {
		return connect.InvalidFrame
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		st, err := tx.state()
		if err != nil {
			return err
		}
		defer st.GroupKeys.Clear()
		me, err := st.Manifest.Member(tx.deviceID)
		if err != nil || me.Role != connect.Primary || id == tx.deviceID {
			return connect.NotAllowed
		}
		if _, err := st.Manifest.Member(id); err != nil {
			return err
		}
		var current string
		err = tx.QueryRow("SELECT operation_id FROM pending_cancels WHERE device_id=?", id).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.Exec("INSERT INTO pending_cancels VALUES(?,?)", id, op)
		} else if err == nil && current != op {
			return connect.Busy
		}
		return err
	})
}

func (s *Store) AckCancellation(ctx context.Context, id, op string) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		_, err := tx.Exec("DELETE FROM pending_cancels WHERE device_id=? AND operation_id=?", id, op)
		return err
	})
}
