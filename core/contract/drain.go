package contract

import "time"

// IdleStatus is a point-in-time view of the local Core admission gate.
// The lease fields are empty and null when admission is open.
type IdleStatus struct {
	InFlight       int        `json:"in_flight"`
	IdleSeconds    int64      `json:"idle_seconds"`
	Draining       bool       `json:"draining"`
	LeaseID        string     `json:"lease_id"`
	LeaseExpiresAt *time.Time `json:"lease_expires_at"`
}

const MaxDrainTTLSeconds = 120
const MinDrainIdleSeconds = 60

type AcquireDrainRequest struct {
	TTLSeconds     int64 `json:"ttl_seconds"`
	MinIdleSeconds int64 `json:"min_idle_seconds"`
}

type ReleaseDrainRequest struct {
	LeaseID string `json:"lease_id"`
}

type DrainDecision string

const (
	DrainAcquired      DrainDecision = "acquired"
	DrainBusy          DrainDecision = "busy"
	DrainNotIdle       DrainDecision = "not_idle"
	DrainAlreadyLeased DrainDecision = "already_draining"
)

type DrainResult struct {
	Decision DrainDecision `json:"decision"`
	Status   IdleStatus    `json:"status"`
}
