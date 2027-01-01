package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

type Peer struct {
	DeviceID            string
	Routes              []netip.AddrPort
	LastHandshake       time.Time
	ScopeOverride       *connect.SyncScope
	AllowRemoteUpdate   bool
	RemoteUpdateConsent *bool
}

func (s *Store) Peer(ctx context.Context, id string) (Peer, error) {
	var p Peer
	err := s.transact(ctx, nil, false, func(tx *transaction) error { return tx.loadPeer(id, &p) })
	if err != nil {
		return Peer{}, err
	}
	return p, nil
}

func (tx *transaction) loadPeer(id string, p *Peer) error {
	p.DeviceID = id
	var routes, scope []byte
	var last sql.NullInt64
	var consent sql.NullBool
	err := tx.QueryRow(`SELECT routes,last_handshake,scope_override,allow_remote_update FROM peers WHERE device_id=?`, id).Scan(&routes, &last, &scope, &consent)
	if errors.Is(err, sql.ErrNoRows) {
		return connect.NotAllowed
	}
	if err != nil {
		return err
	}
	if consent.Valid {
		p.AllowRemoteUpdate = consent.Bool
		p.RemoteUpdateConsent = &consent.Bool
	} else {
		state, err := tx.state()
		if err != nil {
			return err
		}
		defer state.GroupKeys.Clear()
		member, err := state.Manifest.Member(id)
		if err != nil {
			return err
		}
		p.AllowRemoteUpdate = group.DefaultRemoteUpdate(member.Role)
	}
	if routes != nil && json.Unmarshal(routes, &p.Routes) != nil {
		return ErrReviewRequired
	}
	if scope != nil && (connect.DecodeStrict(scope, &p.ScopeOverride) != nil || p.ScopeOverride.Validate() != nil) {
		return ErrReviewRequired
	}
	if last.Valid {
		p.LastHandshake = time.Unix(0, last.Int64)
	}
	return nil
}

const MaxPeerRoutes = 16

func (s *Store) UpdatePeerRoutes(ctx context.Context, id string, routes []netip.AddrPort, handshake time.Time) error {
	if len(routes) > MaxPeerRoutes {
		return connect.InvalidFrame
	}
	for _, route := range routes {
		ip := route.Addr().Unmap()
		if !route.IsValid() || route.Port() == 0 || route.Addr().Zone() != "" || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
			return connect.InvalidFrame
		}
	}
	data, err := connect.CanonicalJSON(routes)
	if err != nil {
		return err
	}
	var last sql.NullInt64
	if !handshake.IsZero() {
		last = sql.NullInt64{Int64: handshake.UnixNano(), Valid: true}
	}
	return s.transact(ctx, nil, false, func(tx *transaction) error {
		if id == tx.deviceID {
			return connect.NotAllowed
		}
		return tx.updatePeer("UPDATE peers SET routes=?,last_handshake=? WHERE device_id=?", data, last, id)
	})
}

func (tx *transaction) updatePeer(query string, args ...any) error {
	result, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return connect.NotAllowed
	}
	return nil
}

func (s *Store) SetLocalScopeOverride(ctx context.Context, scope *connect.SyncScope) error {
	var data []byte
	if scope != nil {
		if err := scope.Validate(); err != nil {
			return err
		}
		var err error
		data, err = connect.CanonicalJSON(scope)
		if err != nil {
			return err
		}
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		return tx.updatePeer("UPDATE peers SET scope_override=? WHERE device_id=?", data, tx.deviceID)
	})
}

// A nil override inherits the local device's current role default.
func (s *Store) SetLocalRemoteUpdateConsent(ctx context.Context, consent *bool) error {
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		return tx.updatePeer("UPDATE peers SET allow_remote_update=? WHERE device_id=?", consent, tx.deviceID)
	})
}

type ClaimID [16]byte

func (ClaimID) String() string               { return "[redacted]" }
func (ClaimID) GoString() string             { return "[redacted]" }
func (ClaimID) MarshalJSON() ([]byte, error) { return nil, connect.NotAllowed }

type OperationID [16]byte

func NewOperationID() (id OperationID) { rand.Read(id[:]); return id }
func (id OperationID) String() string  { return hex.EncodeToString(id[:]) }

func ParseOperationID(value string) (OperationID, error) {
	var id OperationID
	if len(value) != 32 {
		return id, connect.InvalidFrame
	}
	if _, err := hex.Decode(id[:], []byte(value)); err != nil || id == (OperationID{}) || id.String() != value {
		return OperationID{}, connect.InvalidFrame
	}
	return id, nil
}

type Status string

const (
	Pending          Status = "pending"
	Succeeded        Status = "succeeded"
	Failed           Status = "failed"
	Cancelled        Status = "cancelled"
	Deferred         Status = "deferred"
	RecoveryRequired Status = "recovery_required"
)

var ErrContentMismatch = errors.New("connect operation content mismatch")

// BeginOperation claims a canonical request (including authenticated sender)
// once. Pending retries recover the same claim, including after SQL commit
// followed by a failed vault read-back. Only created=true starts new work.
func (s *Store) BeginOperation(ctx context.Context, id OperationID, request []byte) (Status, ClaimID, bool, error) {
	return s.beginOperation(ctx, nil, id, request)
}

// AuthorizeAndBeginOperation validates an update.start from the authenticated
// session. Membership, local consent and the idempotency check share the same
// immediate transaction, even on a retry.
func (s *Store) AuthorizeAndBeginOperation(ctx context.Context, session *crypto.Session, req connect.UpdateStartRequest) (Status, ClaimID, bool, error) {
	if session == nil {
		return "", ClaimID{}, false, connect.NotAllowed
	}
	id, err := ParseOperationID(req.OperationID)
	if err != nil || req.Validate() != nil {
		return "", ClaimID{}, false, connect.InvalidFrame
	}
	body, err := connect.CanonicalJSON(struct {
		Sender  string                     `json:"sender"`
		Method  connect.Method             `json:"method"`
		Request connect.UpdateStartRequest `json:"request"`
	}{session.Peer.DeviceID, connect.UpdateStart, req})
	if err != nil {
		return "", ClaimID{}, false, connect.InvalidFrame
	}
	return s.beginOperation(ctx, session, id, body)
}

func (s *Store) beginOperation(ctx context.Context, session *crypto.Session, id OperationID, request []byte) (Status, ClaimID, bool, error) {
	var claim ClaimID
	if id == (OperationID{}) || len(request) == 0 {
		return "", ClaimID{}, false, connect.InvalidFrame
	}
	digest := sha256.Sum256(request)
	var status Status
	var created bool
	err := s.transact(ctx, nil, true, func(tx *transaction) error {
		if session != nil {
			if err := tx.authorizeSession(session, connect.UpdateStart); err != nil {
				return err
			}
		}
		if err := tx.prune(); err != nil {
			return err
		}
		var stored, priorClaim []byte
		err := tx.QueryRow("SELECT digest,status,claim_id FROM operations WHERE operation_id=?", id[:]).Scan(&stored, &status, &priorClaim)
		defer clear(priorClaim)
		if errors.Is(err, sql.ErrNoRows) {
			created, status = true, Pending
			rand.Read(claim[:])
			_, err = tx.Exec("INSERT INTO operations VALUES (?,?,?,?,?)", id[:], claim[:], digest[:], status, tx.now.UnixNano())
			if err != nil {
				return err
			}
			_, err = tx.Exec("UPDATE local_state SET operation_epoch=operation_epoch+1")
			return err
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(stored, digest[:]) {
			return ErrContentMismatch
		}
		if status == Pending {
			if len(priorClaim) != len(claim) {
				return ErrReviewRequired
			}
			copy(claim[:], priorClaim)
			if claim == (ClaimID{}) {
				return ErrReviewRequired
			}
		}
		return nil
	})
	if err != nil {
		return "", ClaimID{}, false, err
	}
	return status, claim, created, nil
}

func (s *Store) FinishOperation(ctx context.Context, id OperationID, claim ClaimID, status Status) error {
	if claim == (ClaimID{}) {
		return connect.NotAllowed
	}
	if status != Succeeded && status != Failed && status != Cancelled && status != Deferred && status != RecoveryRequired {
		return connect.InvalidFrame
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		result, err := tx.Exec(`UPDATE operations SET status=? WHERE operation_id=? AND claim_id=? AND status=? AND created_at>?`, status, id[:], claim[:], Pending, tx.now.Add(-7*24*time.Hour).UnixNano())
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

// Events deliberately have no free-form text, routes, secrets or request data.
type EventKind string

const (
	GroupCreated      EventKind = "group.created"
	GroupJoined       EventKind = "group.joined"
	MembershipChanged EventKind = "group.changed"
	GroupRekeyed      EventKind = "group.rekeyed"
	SessionOpened     EventKind = "session.opened"
	SessionRejected   EventKind = "session.rejected"
	SyncApplied       EventKind = "sync.applied"
	SyncPending       EventKind = "sync.pending"
	SyncFailed        EventKind = "sync.failed"
	UpdateStarted     EventKind = "update.started"
	UpdateSucceeded   EventKind = "update.succeeded"
	UpdateFailed      EventKind = "update.failed"
)

type Event struct {
	Kind EventKind
	At   time.Time
}

func (tx *transaction) prune() error {
	if _, err := tx.Exec("DELETE FROM migration_window WHERE expires<=? OR key_gen<>(SELECT key_gen FROM group_manifest)", tx.now.UnixNano()); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM operations WHERE created_at<=?", tx.now.Add(-7*24*time.Hour).UnixNano()); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM events WHERE created_at<=? OR id IN (SELECT id FROM events ORDER BY id DESC LIMIT -1 OFFSET 1000)`, tx.now.Add(-30*24*time.Hour).UnixNano())
	return err
}

func (tx *transaction) record(kind EventKind) error {
	switch kind {
	case GroupCreated, GroupJoined, MembershipChanged, GroupRekeyed, SessionOpened, SessionRejected,
		SyncApplied, SyncPending, SyncFailed, UpdateStarted, UpdateSucceeded, UpdateFailed:
	default:
		return connect.InvalidFrame
	}
	if _, err := tx.Exec("INSERT INTO events (kind,created_at) VALUES (?,?)", kind, tx.now.UnixNano()); err != nil {
		return err
	}
	return tx.prune()
}

func (s *Store) Record(ctx context.Context, kind EventKind) error {
	return s.transact(ctx, nil, false, func(tx *transaction) error { return tx.record(kind) })
}

func (s *Store) ClearEvents(ctx context.Context) error {
	return s.transact(ctx, nil, false, func(tx *transaction) error {
		_, err := tx.Exec("DELETE FROM events")
		return err
	})
}

func (s *Store) Events(ctx context.Context) ([]Event, error) {
	var events []Event
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		if err := tx.prune(); err != nil {
			return err
		}
		return tx.loadEvents(&events)
	})
	return events, err
}

func (tx *transaction) loadEvents(events *[]Event) error {
	rows, err := tx.Query("SELECT kind,created_at FROM events WHERE created_at>? ORDER BY id DESC LIMIT 1000", tx.now.Add(-30*24*time.Hour).UnixNano())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind EventKind
		var at int64
		if err := rows.Scan(&kind, &at); err != nil {
			return err
		}
		*events = append(*events, Event{kind, time.Unix(0, at)})
	}
	return rows.Err()
}

// View reads the local identity, consent and activity under one authenticated
// checkpoint, without pruning records or re-opening the platform vault.
func (s *Store) View(ctx context.Context) (State, Peer, []Event, error) {
	var state State
	defer state.GroupKeys.Clear()
	var local Peer
	var events []Event
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		state, err = tx.state()
		if err != nil || state.Manifest.Generation == 0 {
			return err
		}
		if err := tx.loadPeer(tx.deviceID, &local); err != nil {
			return err
		}
		return tx.loadEvents(&events)
	})
	if err != nil {
		return State{}, Peer{}, nil, err
	}
	return state, local, events, nil
}

// CancelUnclaimed records a cancellation that arrived before update.start.
// The unique operation ID then also blocks a delayed copy of the old intent.
func (s *Store) CancelUnclaimed(ctx context.Context, session *crypto.Session, id OperationID) error {
	if id == (OperationID{}) {
		return connect.InvalidFrame
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		if err := tx.authorizeSession(session, connect.UpdateCancel); err != nil {
			return err
		}
		if err := tx.prune(); err != nil {
			return err
		}
		var claim ClaimID
		rand.Read(claim[:])
		digest := sha256.Sum256([]byte("connect/cancel/" + id.String()))
		result, err := tx.Exec("INSERT OR IGNORE INTO operations VALUES (?,?,?,?,?)", id[:], claim[:], digest[:], Cancelled, tx.now.UnixNano())
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return connect.Busy
		}
		_, err = tx.Exec("UPDATE local_state SET operation_epoch=operation_epoch+1")
		return err
	})
}
