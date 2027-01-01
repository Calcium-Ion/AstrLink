package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"reflect"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

// State is a point-in-time host snapshot. A zero-generation manifest means
// the local identity has not joined a group. Never serialize the private key.
type State struct {
	Device           crypto.Device
	Manifest         group.GroupManifest
	crypto.GroupKeys `json:"-"`
}

func (tx *transaction) state() (State, error) {
	device, err := tx.secrets.device(tx.name)
	if err != nil || device.Identity.DeviceID() != tx.deviceID {
		return State{}, ErrReviewRequired
	}
	s := State{Device: device, GroupKeys: tx.secrets.GroupKeys}
	defer s.GroupKeys.Clear()
	var data []byte
	err = tx.QueryRow("SELECT signed_manifest FROM group_manifest WHERE id=1").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) && s.GroupKey == (crypto.GroupSyncKey{}) {
		return s, nil
	}
	if err != nil || s.GroupKey == (crypto.GroupSyncKey{}) || connect.DecodeStrict(data, &s.Manifest) != nil || s.Manifest.Admit(device.Public()) != nil {
		return State{}, ErrReviewRequired
	}
	return s, nil
}

func (s *Store) Snapshot(ctx context.Context) (State, error) {
	if preview := s.preview.Load(); preview != nil {
		return *preview, nil
	}
	var state State
	defer state.GroupKeys.Clear()
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		state, err = tx.state()
		return err
	})
	if err != nil {
		return State{}, err
	}
	return state, nil
}

// Authorize rechecks a TLS-authenticated peer for each RPC, including on
// sessions opened before a revocation, role change or local policy change.
// The group.leave handler must use peer.DeviceID as the departing member.
func (s *Store) Authorize(ctx context.Context, peer crypto.PublicDevice, method connect.Method) error {
	return s.transact(ctx, nil, false, func(tx *transaction) error { return tx.authorize(peer, method) })
}

func (tx *transaction) authorize(peer crypto.PublicDevice, method connect.Method) error {
	return tx.authorizeRPC(peer, method, false)
}

func (tx *transaction) authorizeRPC(peer crypto.PublicDevice, method connect.Method, manifestPush bool) error {
	state, err := tx.state()
	if err != nil {
		return err
	}
	defer state.GroupKeys.Clear()
	m := state.Manifest
	if err := m.Admit(peer); err != nil {
		return err
	}
	member, err := m.Member(peer.DeviceID)
	if err != nil || peer.DeviceID == tx.deviceID || !method.Allowed(member.Role) || manifestPush && member.Role != connect.Primary {
		return connect.NotAllowed
	}
	switch method {
	case connect.InputRequest, connect.InputCancel, connect.InputAnswer:
		local, err := m.Member(tx.deviceID)
		if err != nil || !group.CanRequestInput(local.Role) ||
			method != connect.InputAnswer && local.Role != connect.Primary {
			return connect.NotAllowed
		}
	case connect.UpdatePlan, connect.UpdateStart, connect.UpdateStatus, connect.UpdateCancel:
		local, err := m.Member(tx.deviceID)
		if err != nil {
			return err
		}
		var enabled bool
		if err := tx.QueryRow("SELECT COALESCE(allow_remote_update,?) FROM peers WHERE device_id=?", group.DefaultRemoteUpdate(local.Role), tx.deviceID).Scan(&enabled); err != nil {
			return err
		}
		if !enabled {
			return connect.NotAllowed
		}
	}
	return nil
}

// CommitAuthorizedManifest binds the authenticated request, authorization,
// expected generation and the mutation to the same SQLite transaction.
func (s *Store) CommitAuthorizedManifest(ctx context.Context, peer crypto.PublicDevice, generation uint64, next group.GroupManifest) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if err := tx.authorizeRPC(peer, connect.GroupManifestSync, true); err != nil {
			return err
		}
		if generation+1 != next.Generation || peer.DeviceID != next.Signature.SignerDeviceID {
			return connect.StaleGeneration
		}
		return tx.commitManifest(next)
	})
}

func (tx *transaction) setLocalName(name string) error {
	if name == tx.name {
		return nil
	}
	if _, err := tx.Exec("UPDATE local_state SET name=? WHERE id=1", name); err != nil {
		return err
	}
	// The installation checkpoint authenticates the in-memory name too.
	tx.name = name
	return nil
}

// A single transaction covers manifest, peer routing, key generation, vault
// checkpoint and the activity event. Keep local overrides on surviving peers.
func (tx *transaction) install(next group.GroupManifest, keys crypto.GroupKeys, kind EventKind) error {
	defer keys.Clear()
	me, err := next.Member(tx.deviceID)
	if err != nil {
		return err
	}
	if !keys.Valid(me.Role) {
		return connect.VerifyFailed
	}
	if kind == GroupRekeyed && (keys.GroupKey == tx.secrets.GroupKey ||
		(me.Role == connect.Primary && keys.GroupWriteSecret == tx.secrets.GroupWriteSecret)) {
		return connect.VerifyFailed
	}
	local, err := tx.secrets.device(tx.name)
	if err != nil {
		return err
	}
	if err := next.Admit(local.Public()); err != nil {
		return err
	}
	data, err := connect.CanonicalJSON(next)
	if err != nil || len(data) > connect.MaxSyncFrame {
		return connect.InvalidFrame
	}
	// A remote role or scope change cannot grant local consent for new
	// categories. Pin the intersection in the existing authenticated override
	// until this device explicitly changes scope (which also updates Core).
	if !tx.localScopeEdit && tx.secrets.GroupKey != (crypto.GroupSyncKey{}) {
		prior, err := tx.state()
		defer prior.GroupKeys.Clear()
		if err != nil {
			return err
		}
		old, err := prior.Manifest.Member(tx.deviceID)
		if err != nil {
			return err
		}
		if old.Scope != me.Scope {
			bounded := connect.SyncScope{
				Services:    old.Scope.Services && me.Scope.Services,
				Credentials: old.Scope.Credentials && me.Scope.Credentials,
				Policies:    old.Scope.Policies && me.Scope.Policies,
				Pricing:     old.Scope.Pricing && me.Scope.Pricing,
				Tokens:      old.Scope.Tokens && me.Scope.Tokens,
			}
			if bounded != me.Scope {
				raw, err := connect.CanonicalJSON(bounded)
				if err != nil {
					return err
				}
				if _, err := tx.Exec("UPDATE peers SET scope_override=? WHERE device_id=? AND scope_override IS NULL", raw, tx.deviceID); err != nil {
					return err
				}
			}
		}
	}
	if me.Role != connect.Primary {
		if err := tx.clearInputConsent(); err != nil {
			return err
		}
	}
	if err := tx.setLocalName(me.Name); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO group_manifest VALUES (1,?,?,?,?)`, next.GroupID, next.Generation, next.KeyGen, data); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO sync_watermarks VALUES (?,?,0,0,NULL)
 ON CONFLICT(group_id) DO UPDATE SET max_key_gen=excluded.max_key_gen,received_revision=0,applied_revision=0,received_digest=NULL
 WHERE max_key_gen<excluded.max_key_gen`, next.GroupID, next.KeyGen); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM staged_sync WHERE key_gen<>?", next.KeyGen); err != nil {
		return err
	}
	for _, id := range next.Revoked {
		if _, err := tx.Exec("DELETE FROM peers WHERE device_id=?", id); err != nil {
			return err
		}
	}
	for _, member := range next.Members {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO peers(device_id) VALUES (?)`, member.DeviceID); err != nil {
			return err
		}
	}
	if err := tx.remember(next, data); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM pending_cancels WHERE device_id NOT IN (SELECT device_id FROM peers)"); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM pending_joins WHERE device_id NOT IN (SELECT device_id FROM peers)"); err != nil {
		return err
	}
	// Keep each pending grant's parent, canonical sibling and merge in
	// history, even when the winning sibling advanced the key generation.
	if _, err := tx.Exec(`DELETE FROM manifest_history WHERE key_gen<? AND key_gen<COALESCE((
 SELECT MIN(h.key_gen) FROM manifest_history h JOIN pending_joins p ON h.generation=p.generation-1
 WHERE p.generation>?),?)`, next.KeyGen-1, int64(next.Generation)-2*MaxHistoryPerKey, next.KeyGen-1); err != nil {
		return err
	}
	tx.secrets.GroupKeys = keys
	return tx.record(kind)
}

func (s *Store) CreateGroup(ctx context.Context) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		current, err := tx.state()
		if err != nil {
			return err
		}
		defer current.GroupKeys.Clear()
		if current.Manifest.Generation != 0 {
			return connect.NotAllowed
		}
		m, err := group.NewManifest(current.Device)
		if err != nil {
			return err
		}
		return tx.install(m, crypto.NewGroupKeys(), GroupCreated)
	})
}

// Join installs the first manifest from a confirmed, pinned inviter only.
func (s *Store) Join(ctx context.Context, m group.GroupManifest, keys crypto.GroupKeys, pin string, history ...group.GroupManifest) error {
	defer keys.Clear()
	return s.JoinWithCatchUp(ctx, m, keys, pin, history, nil)
}

// JoinWithCatchUp pins the original grant to the inviter and verifies every
// subsequent transition. Only the final manifest receives the delivered keys.
func (s *Store) JoinWithCatchUp(ctx context.Context, grant group.GroupManifest, keys crypto.GroupKeys, pin string, history, steps []group.GroupManifest) error {
	defer keys.Clear()
	if err := grant.VerifyInitial(pin); err != nil {
		return err
	}
	if len(history) >= MaxHistoryPerKey || len(steps) > 2*MaxHistoryPerKey {
		return connect.StaleGeneration
	}
	canonical, err := grant.GrantPath(history, steps)
	if err != nil {
		return err
	}
	head := canonical[len(canonical)-1]
	inviter, err := head.Member(pin)
	if err != nil || inviter.Role != connect.Primary {
		return connect.NotAllowed
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if _, err := grant.Member(tx.deviceID); err != nil {
			return err
		}
		path := canonical
		kind := GroupJoined
		if tx.secrets.GroupKey != (crypto.GroupSyncKey{}) {
			cur, err := tx.state()
			if err != nil {
				return err
			}
			defer cur.GroupKeys.Clear()
			gen := cur.Manifest.Generation
			if gen < grant.Generation || gen > head.Generation {
				return connect.StaleGeneration
			}
			if gen == grant.Generation && !reflect.DeepEqual(path[0], grant) {
				// Lost ACK: this device persisted the original grant. Switch
				// its history only after verifying the signed reconciliation.
				if !reflect.DeepEqual(cur.Manifest, grant) {
					return connect.StaleGeneration
				}
				if err := tx.selectBranch(history[len(history)-1], grant, path[0], false); err != nil {
					return err
				}
			} else if !reflect.DeepEqual(cur.Manifest, path[gen-grant.Generation]) {
				return connect.StaleGeneration
			}
			if cur.Manifest.KeyGen == head.KeyGen {
				if cur.GroupKeys != keys {
					return connect.VerifyFailed
				}
				if gen == head.Generation {
					return nil
				}
				kind = MembershipChanged
			} else {
				kind = GroupRekeyed
			}
			path = path[gen-grant.Generation+1:]
		} else {
			path = append(history[:len(history):len(history)], path...)
		}
		for _, step := range path[:len(path)-1] {
			data, err := connect.CanonicalJSON(step)
			if err != nil || len(data) > connect.MaxSyncFrame {
				return connect.InvalidFrame
			}
			if err := tx.remember(step, data); err != nil {
				return err
			}
		}
		return tx.install(head, keys, kind)
	})
}

// CommitManifest is a compare-and-swap against the trusted current generation.
// Key changes always go through Remove or ApplyRekey.
func (s *Store) CommitManifest(ctx context.Context, next group.GroupManifest) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error { return tx.commitManifest(next) })
}

func (tx *transaction) commitManifest(next group.GroupManifest) error {
	current, err := tx.state()
	if err != nil {
		return err
	}
	defer current.GroupKeys.Clear()
	if err := current.Manifest.VerifyNext(next); err != nil {
		return err
	}
	if next.KeyGen != current.Manifest.KeyGen {
		return connect.StaleGeneration
	}
	return tx.install(next, current.GroupKeys, MembershipChanged)
}

// CommitPairing records the unacknowledged grant atomically with membership.
func (s *Store) CommitPairing(ctx context.Context, next group.GroupManifest, id string) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if next.Signature.SignerDeviceID != tx.deviceID {
			return connect.NotAllowed
		}
		if _, err := next.Member(id); err != nil {
			return err
		}
		if err := tx.commitManifest(next); err != nil {
			return err
		}
		grant, err := connect.CanonicalJSON(next)
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO pending_joins VALUES (?,?,?)", id, next.Generation, grant)
		return err
	})
}

func (s *Store) PendingJoin(ctx context.Context, id string, generation uint64) (bool, error) {
	var found bool
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		return tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pending_joins WHERE device_id=? AND generation=?)", id, generation).Scan(&found)
	})
	return found, err
}

func (s *Store) AcknowledgeJoin(ctx context.Context, id string, generation uint64) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		var pending uint64
		err := tx.QueryRow("SELECT generation FROM pending_joins WHERE device_id=?", id).Scan(&pending)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if pending != generation {
			return connect.StaleGeneration
		}
		return tx.updatePeer("DELETE FROM pending_joins WHERE device_id=? AND generation=?", id, generation)
	})
}

// PendingGrant checks the invitation snapshot and the immutable, locally
// signed grant in the same transaction, including immediately before retry.
func (s *Store) PendingGrant(ctx context.Context, id string, head uint64) (group.GroupManifest, error) {
	var grant group.GroupManifest
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var gen uint64
		var data, canonical []byte
		err := tx.QueryRow("SELECT generation,signed_grant,signed_manifest FROM pending_joins JOIN manifest_history USING(generation) WHERE device_id=? AND (SELECT generation FROM group_manifest)=?", id, head).Scan(&gen, &data, &canonical)
		if errors.Is(err, sql.ErrNoRows) {
			return connect.NotAllowed
		}
		if err != nil {
			return err
		}
		if connect.DecodeStrict(data, &grant) != nil || grant.Generation != gen || grant.VerifyInitial(tx.deviceID) != nil {
			return ErrReviewRequired
		}
		if !bytes.Equal(data, canonical) {
			// The grant remains immutable while manifest_history follows the
			// canonical branch. Authenticate the bridge before redelivery.
			parent, err := tx.manifestAt(gen - 1)
			if err != nil {
				return err
			}
			merged, err := tx.manifestAt(gen + 1)
			if err != nil {
				return err
			}
			var winner group.GroupManifest
			if connect.DecodeStrict(canonical, &winner) != nil {
				return ErrReviewRequired
			}
			if _, err := grant.GrantPath([]group.GroupManifest{parent}, []group.GroupManifest{winner, merged}); err != nil {
				return err
			}
		}
		_, err = grant.Member(id)
		return err
	})
	return grant, err
}

// Previously, pending rows were advanced to the head on each edit. Recover
// the original addition from retained signed history after checking the old
// checkpoint. Never substitute a later grant if its predecessor is missing.
func (tx *transaction) upgradePendingJoins() error {
	var upgraded bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('pending_joins') WHERE name='signed_grant')").Scan(&upgraded); err != nil || upgraded {
		return err
	}
	if _, err := tx.Exec("ALTER TABLE pending_joins ADD COLUMN signed_grant BLOB"); err != nil {
		return err
	}
	rows, err := tx.Query("SELECT device_id FROM pending_joins")
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	history, err := tx.history(0, 0)
	if err != nil {
		return err
	}
	for _, id := range ids {
		found := false
		for i, m := range history {
			if i == 0 {
				continue
			}
			if _, err := history[i-1].Member(id); err != connect.NotAllowed {
				continue
			}
			if _, err := m.Member(id); err != nil || m.VerifyInitial(tx.deviceID) != nil {
				continue
			}
			data, err := connect.CanonicalJSON(m)
			if err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE pending_joins SET generation=?,signed_grant=? WHERE device_id=?", m.Generation, data, id); err != nil {
				return err
			}
			found = true
			break
		}
		if !found {
			return ErrReviewRequired
		}
	}
	return nil
}
