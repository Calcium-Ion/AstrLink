package raw

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
)

// Grants is shared by the native tray and approval window. Never register it
// with the bridge. Only Raw may be bound.
type Grants struct{ Raw }

func nativeCaller(ctx context.Context) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	_, web := bridge.CallerFromContext(ctx)
	return !web
}

// ListRawAccess lists agent requests awaiting the operator's decision, the
// timed grants still running, and whether an approval needs the raw
// password.
func (r Grants) ListRawAccess(ctx context.Context) (json.RawMessage, error) {
	if !nativeCaller(ctx) {
		return nil, bridge.ErrUnauthorized
	}
	response, err := control.Send(ctx, r.Core, control.Request{Method: http.MethodGet, Path: control.RawAccessPath})
	if err != nil {
		return nil, err
	}
	return ParseList(response.Body)
}

// RevokeRawGrant ends a running lasting agent grant before it expires.
func (r Grants) RevokeRawGrant(ctx context.Context, grantID string) (json.RawMessage, error) {
	if !nativeCaller(ctx) {
		return nil, bridge.ErrUnauthorized
	}
	path, err := GrantPath(grantID)
	if err != nil {
		return nil, err
	}
	response, err := control.Send(ctx, r.Core, control.Request{Method: http.MethodDelete, Path: path})
	if err != nil {
		return nil, err
	}
	g, ok := parseGrant(response.Body)
	if response.Status != http.StatusOK || !ok || g.ID != grantID || g.Status != "revoked" || g.Scope != "all_requests" {
		return nil, errors.New("invalid raw grant revoke response")
	}
	return response.Body, nil
}

// Grant is the bounded, validated projection used for native review.
type Grant struct {
	ID, RequestID, ClientName, Reason string
	Status, Decision, Scope           string
	CreatedAt, ExpiresAt              time.Time
}

// ParseReview validates both queues before accepting a replacement snapshot.
// The tray needs only the active subset and tolerates incomplete pending data.
func ParseReview(body []byte) (pending, active []Grant, err error) {
	var list struct {
		Items  []json.RawMessage `json:"items"`
		Active []json.RawMessage `json:"active"`
	}
	if jsonv2.Unmarshal(body, &list) != nil || list.Items == nil || list.Active == nil {
		return nil, nil, errors.New("invalid raw access list")
	}
	seen := make(map[string]bool)
	parse := func(rows []json.RawMessage, status string) ([]Grant, error) {
		grants := make([]Grant, 0, len(rows))
		for _, row := range rows {
			g, ok := parseGrant(row)
			if !ok || g.Status != status || status == "approved" && g.Scope != "all_requests" || seen[g.ID] {
				return nil, errors.New("invalid raw access grant")
			}
			seen[g.ID] = true
			grants = append(grants, g)
		}
		return grants, nil
	}
	pending, err = parse(list.Items, "pending")
	if err != nil {
		return nil, nil, err
	}
	active, err = parse(list.Active, "approved")
	if err != nil {
		return nil, nil, err
	}
	return pending, active, nil
}

func parseGrant(row []byte) (Grant, bool) {
	// Every member is a string except the explicit null expiry of an
	// until_lock approval. v2 also rejects duplicate keys and invalid UTF-8.
	var fields map[string]*string
	if jsonv2.Unmarshal(row, &fields) != nil {
		return Grant{}, false
	}
	var g Grant
	for name, value := range fields {
		if value == nil && name != "expires_at" {
			return Grant{}, false
		}
		switch name {
		case "grant_id":
			g.ID = *value
		case "request_id":
			g.RequestID = *value
		case "client_name":
			g.ClientName = *value
		case "reason":
			g.Reason = *value
		case "status":
			g.Status = *value
		case "decision":
			g.Decision = *value
		case "scope":
			g.Scope = *value
		case "created_at", "expires_at":
			if value == nil {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, *value)
			if err != nil || at.IsZero() {
				return Grant{}, false
			}
			if name == "created_at" {
				g.CreatedAt = at
			} else {
				g.ExpiresAt = at
			}
		default:
			return Grant{}, false
		}
	}
	_, hasExpiry := fields["expires_at"]
	if !hasExpiry || g.CreatedAt.IsZero() || ValidateGrantID(g.ID) != nil || contract.RequestID(g.RequestID).Validate() != nil ||
		!validGrantText(g.ClientName, 64) || !validGrantText(g.Reason, 500) || !g.validState() {
		return Grant{}, false
	}
	return g, true
}

// Core trims both fields and replaces control characters before storage.
func validGrantText(value string, limit int) bool {
	return value != "" && utf8.RuneCountInString(value) <= limit &&
		strings.TrimSpace(value) == value && !strings.ContainsFunc(value, unicode.IsControl)
}

// Core keeps the original mode and scope when a grant ends. Only a live
// until_lock grant has no deadline. Denials keep the pending deadline.
func (g Grant) validState() bool {
	if g.ExpiresAt.IsZero() != (g.Status == "approved" && g.Decision == "until_lock") {
		return false
	}
	pending := g.Decision == "" && g.Scope == ""
	once := g.Decision == "once" && g.Scope == "request"
	window := g.Decision == "window_1h" && g.Scope == "all_requests"
	untilLock := g.Decision == "until_lock" && g.Scope == "all_requests"
	switch g.Status {
	case "pending":
		return pending
	case "approved":
		return once || window || untilLock
	case "denied":
		return g.Decision == "deny" && g.Scope == ""
	case "revoked":
		return pending || once || window || untilLock
	case "expired":
		return pending || once || window
	case "consumed":
		return once
	}
	return false
}

// OldestPending preserves list order on ties. Settled IDs remain hidden
// while Core still includes them in a subsequent list.
func OldestPending(pending []Grant, settled map[string]bool) (oldest Grant, count int) {
	for _, g := range pending {
		if settled[g.ID] {
			continue
		}
		if count == 0 || g.CreatedAt.Before(oldest.CreatedAt) {
			oldest = g
		}
		count++
	}
	return
}
