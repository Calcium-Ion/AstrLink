package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/QuantumNous/astrlink/contracts/connect"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/crypto"
	"github.com/QuantumNous/astrlink/desktop/internal/connect/group"
)

// ManifestPage starts after a trusted generation and stops at the key
// boundary. ApplyRekey authenticates the transition into the next key.
func (s *Store) ManifestPage(ctx context.Context, from uint64) (connect.GroupManifestSyncResponse, error) {
	var page connect.GroupManifestSyncResponse
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		var err error
		page, err = tx.manifestPage(from)
		return err
	})
	return page, err
}

// PullManifest serves signed history to a current-key member without
// granting permission to publish changes. Older keys use MigrationCatchUp.
func (s *Store) PullManifest(ctx context.Context, session *crypto.Session, req connect.GroupManifestSyncRequest) (connect.GroupManifestSyncResponse, error) {
	var page connect.GroupManifestSyncResponse
	err := s.transact(ctx, nil, false, func(tx *transaction) error {
		if session == nil || session.MigrationOnly {
			return connect.NotAllowed
		}
		if err := tx.authorizeSession(session, connect.GroupManifestSync); err != nil {
			return err
		}
		var err error
		page, err = tx.manifestPage(req.FromGeneration)
		return err
	})
	if err != nil {
		return connect.GroupManifestSyncResponse{}, err
	}
	return page, nil
}

func pageFits(page connect.GroupManifestSyncResponse) bool {
	data, err := connect.CanonicalJSON(page)
	if err != nil || len(data) > connect.MaxSyncFrame {
		return false
	}
	wire, err := connect.CanonicalJSON(connect.Message{Version: connect.ProtocolVersion, Method: connect.GroupManifestSync, Body: data})
	return err == nil && len(wire)+4 <= connect.MaxSyncFrame
}

func (tx *transaction) manifestPage(from uint64) (connect.GroupManifestSyncResponse, error) {
	var empty connect.GroupManifestSyncResponse
	if (connect.GroupManifestSyncRequest{FromGeneration: from}).Validate() != nil {
		return empty, connect.InvalidFrame
	}
	var keyGen uint64
	err := tx.QueryRow("SELECT key_gen FROM manifest_history WHERE generation=?", from).Scan(&keyGen)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, connect.StaleGeneration
	}
	if err != nil {
		return empty, err
	}
	rows, err := tx.Query("SELECT signed_manifest FROM manifest_history WHERE generation>? AND key_gen=? ORDER BY generation", from, keyGen)
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	page := connect.GroupManifestSyncResponse{FromGeneration: from, NextGeneration: from, Chain: []connect.Manifest{}}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return empty, err
		}
		var step connect.Manifest
		if connect.DecodeStrict(data, &step) != nil || step.Generation != page.NextGeneration+1 || step.KeyGen != keyGen {
			return empty, ErrReviewRequired
		}
		next := page
		next.Chain = append(next.Chain, step)
		next.NextGeneration = step.Generation
		if !pageFits(next) {
			page.HasMore = true
			break
		}
		page = next
	}
	if err := rows.Err(); err != nil {
		return empty, err
	}
	if err := page.Validate(); err != nil {
		return empty, err
	}
	return page, nil
}

// ApplyManifestPage verifies each signature and digest against the local
// checkpoint before committing the page as a unit.
func (s *Store) ApplyManifestPage(ctx context.Context, page connect.GroupManifestSyncResponse) error {
	if page.Validate() != nil || !pageFits(page) {
		return connect.InvalidFrame
	}
	return s.transact(ctx, nil, true, func(tx *transaction) error {
		cur, err := tx.state()
		if err != nil {
			return err
		}
		defer cur.GroupKeys.Clear()
		if cur.Manifest.Generation != page.FromGeneration {
			return connect.StaleGeneration
		}
		prev := cur.Manifest
		for _, wire := range page.Chain {
			data, err := connect.CanonicalJSON(wire)
			var step group.GroupManifest
			if err != nil || connect.DecodeStrict(data, &step) != nil {
				return connect.InvalidFrame
			}
			if step.KeyGen != prev.KeyGen {
				return connect.StaleGeneration
			}
			if err := prev.VerifyNext(step); err != nil {
				return err
			}
			if step.Generation == page.NextGeneration {
				return tx.install(step, cur.GroupKeys, MembershipChanged)
			}
			if err := tx.remember(step, data); err != nil {
				return err
			}
			prev = step
		}
		return nil
	})
}
