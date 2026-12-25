package ui

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/raw"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
)

// Keep only the fields needed to identify and revoke an active grant.
// Pending decisions and proofs belong exclusively to the approval window.
type activeGrant struct {
	ID         string     `json:"grant_id"`
	ClientName string     `json:"client_name"`
	Scope      string     `json:"scope"`
	ExpiresAt  *time.Time `json:"expires_at"`
	revoking   bool
}

func parseActiveGrants(body []byte, now time.Time) ([]activeGrant, error) {
	var list struct {
		Active []json.RawMessage `json:"active"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	var active []activeGrant
	seen := map[string]bool{}
	for _, item := range list.Active {
		var row struct {
			activeGrant
			Status string `json:"status"`
		}
		if json.Unmarshal(item, &row) != nil || row.Status != "approved" || raw.ValidateGrantID(row.ID) != nil || seen[row.ID] ||
			(row.Scope != "all_requests" && row.Scope != "request") || (row.ExpiresAt != nil && !row.ExpiresAt.After(now)) {
			continue
		}
		seen[row.ID] = true
		active = append(active, row.activeGrant)
	}
	return active, nil
}

// All fields are protected by trayController.mu. List reads may be replaced
// independently of revocations, which can finish in any order.
type trayGrants struct {
	active        []activeGrant
	revoking      map[string]uint64
	revoked       map[string]bool
	failedRevokes map[string]bool
	serial, read  uint64
	count         uint32
	cancel        context.CancelFunc
	loaded        bool
	loadFailed    bool
}

func (g *trayGrants) errorKey() string {
	if g.loadFailed {
		return "rawAccess.loadFailed"
	}
	if len(g.failedRevokes) > 0 {
		return "rawAccess.active.revokeFailed"
	}
	return ""
}

// clearGrantsLocked runs on Core teardown or when Core confirms zero active
// grants, retiring every in-flight revoke, tombstone and failure.
func (t *trayController) clearGrantsLocked() {
	t.invalidateGrantRowsLocked()
	t.grants.revoking = nil
	t.grants.revoked = nil
	t.grants.failedRevokes = nil
}

// A hide, close or count change retires displayed rows, while surviving grants
// keep their in-flight revocation tokens, tombstones and failure state.
func (t *trayController) invalidateGrantRowsLocked() {
	g := &t.grants
	if g.cancel != nil {
		g.cancel()
	}
	*g = trayGrants{
		serial:        g.serial + 1,
		revoking:      g.revoking,
		revoked:       g.revoked,
		failedRevokes: g.failedRevokes,
	}
}

func (t *trayController) refreshGrants(force bool) {
	t.refreshGrantsFor(force, 0, 0, false)
}

// refreshGrantsFor reserves a grant list read under t.mu. When guarded is true,
// Core and presentation generations are validated atomically with the read
// reservation so a stale post-poll completion can never touch a reopened panel.
func (t *trayController) refreshGrantsFor(force bool, requireCoreGen, requirePresentation uint64, guarded bool) bool {
	t.mu.Lock()
	v := t.view()
	g := &t.grants
	if guarded && (t.coreGeneration != requireCoreGen || t.presentation != requirePresentation || !t.presented || v.Phase != core.PhaseReady) {
		t.mu.Unlock()
		return false
	}
	load := t.presented && v.Phase == core.PhaseReady && v.ActiveRawGrants > 0
	dropped := len(g.active) != 0 && (!load || g.count != v.ActiveRawGrants)
	if !load {
		if v.Phase != core.PhaseReady || v.ActiveRawGrants == 0 {
			t.clearGrantsLocked()
		} else {
			t.invalidateGrantRowsLocked()
		}
		t.mu.Unlock()
		if dropped {
			t.pushNative()
		}
		return true
	}
	if g.count != v.ActiveRawGrants {
		t.invalidateGrantRowsLocked()
	}
	if g.cancel != nil {
		if !force {
			t.mu.Unlock()
			return true
		}
		g.cancel()
	}
	ctx, cancel := context.WithTimeout(shell.Context(), digestTimeout)
	g.cancel, g.count = cancel, v.ActiveRawGrants
	g.serial++
	id := g.serial
	g.read = id
	g.loadFailed = false
	t.mu.Unlock()
	if dropped {
		t.pushNative()
	}
	go func() {
		defer cancel()
		body, err := t.rawAccess.ListRawAccess(ctx)
		var active []activeGrant
		if err == nil {
			active, err = parseActiveGrants(body, t.now())
		}
		t.mu.Lock()
		if g.read != id {
			t.mu.Unlock()
			return
		}
		g.cancel = nil
		if err != nil {
			g.active = nil
			g.loaded = false
			g.loadFailed = true
		} else {
			active = slices.DeleteFunc(active, func(row activeGrant) bool { return g.revoked[row.ID] })
			g.active = active
			g.loaded = true
			g.loadFailed = false
			// A confirmed list excludes any grant that already expired or was
			// revoked externally. Retire its in-flight token and failures now
			// so a late DELETE completion cannot resurrect an error after a
			// subsequent hide/reopen.
			for revokingID := range g.revoking {
				if !slices.ContainsFunc(active, func(row activeGrant) bool { return row.ID == revokingID }) {
					delete(g.revoking, revokingID)
					if g.revoked == nil {
						g.revoked = map[string]bool{}
					}
					g.revoked[revokingID] = true
				}
			}
			for failedID := range g.failedRevokes {
				if !slices.ContainsFunc(active, func(row activeGrant) bool { return row.ID == failedID }) {
					delete(g.failedRevokes, failedID)
				}
			}
		}
		t.mu.Unlock()
		t.pushNative()
	}()
	return true
}

func (t *trayController) revokeGrant(id string) {
	t.mu.Lock()
	v := t.view()
	g := &t.grants
	if !t.presented || v.Phase != core.PhaseReady || v.ActiveRawGrants != g.count ||
		g.revoking[id] != 0 || g.revoked[id] || !slices.ContainsFunc(g.active, func(row activeGrant) bool {
		return row.ID == id && (row.ExpiresAt == nil || row.ExpiresAt.After(t.now()))
	}) {
		t.mu.Unlock()
		return
	}
	if g.revoking == nil {
		g.revoking = map[string]uint64{}
	}
	g.serial++
	token, startCoreGen, startPresentation := g.serial, t.coreGeneration, t.presentation
	g.revoking[id] = token
	g.loadFailed = false
	delete(g.failedRevokes, id)
	t.mu.Unlock()
	t.pushNative()
	go func() {
		ctx, cancel := context.WithTimeout(shell.Context(), digestTimeout)
		defer cancel()
		_, err := t.rawAccess.RevokeRawGrant(ctx, id)
		t.mu.Lock()
		v := t.view()
		if g.revoking[id] != token || t.coreGeneration != startCoreGen || v.Phase != core.PhaseReady {
			t.mu.Unlock()
			return
		}
		delete(g.revoking, id)
		samePresentation := t.presented && t.presentation == startPresentation
		visible := t.presented
		if err != nil {
			// Retain the failure only while the grant is not known to be gone.
			gone := v.ActiveRawGrants == 0 ||
				(g.loaded && g.count == v.ActiveRawGrants && !slices.ContainsFunc(g.active, func(row activeGrant) bool { return row.ID == id }))
			if !gone {
				if g.failedRevokes == nil {
					g.failedRevokes = map[string]bool{}
				}
				g.failedRevokes[id] = true
			}
		} else {
			if g.revoked == nil {
				g.revoked = map[string]bool{}
			}
			g.revoked[id] = true
			delete(g.failedRevokes, id)
			g.active = slices.DeleteFunc(g.active, func(row activeGrant) bool { return row.ID == id })
			// Invalidate a list for this presentation which might still include the revoked ID.
			if samePresentation && g.cancel != nil {
				g.cancel()
				g.cancel = nil
				g.read = 0
			}
		}
		t.mu.Unlock()
		if err != nil {
			if visible {
				t.pushNative()
			}
			return
		}
		if !samePresentation {
			if visible {
				t.pushNative()
			}
			return
		}
		_ = t.rawAccess.Core.PollObservers(ctx)
		if t.refreshGrantsFor(false, startCoreGen, startPresentation, true) {
			t.refreshChrome()
			t.pushNative()
		}
	}()
}
