package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

const (
	idleStatusPath   = "/control/v1/idle-status"
	drainLeasePath   = "/control/v1/drain-lease"
	releaseLeasePath = drainLeasePath + "/release"
)

// Drain uses the host's per-start operator channel. Keep it separate from
// API, which is embedded by services bound to web views.
type Drain struct{ Caller Caller }

func (d Drain) IdleStatus(ctx context.Context) (contract.IdleStatus, error) {
	res, err := Send(ctx, d.Caller, Request{Method: http.MethodGet, Path: idleStatusPath})
	if err != nil {
		return contract.IdleStatus{}, err
	}
	var status *contract.IdleStatus
	if err := json.Unmarshal(res.Body, &status); err != nil {
		return contract.IdleStatus{}, err
	}
	if status == nil || !validIdle(*status) {
		return contract.IdleStatus{}, errors.New("invalid Core idle status")
	}
	return *status, nil
}

func validIdle(s contract.IdleStatus) bool {
	return s.InFlight >= 0 && s.IdleSeconds >= 0 && s.Draining == (s.LeaseID != "") && s.Draining == (s.LeaseExpiresAt != nil)
}

func (d Drain) AcquireDrainLease(ctx context.Context, ttl, minIdle time.Duration) (contract.DrainResult, error) {
	if ttl <= 0 || ttl > contract.MaxDrainTTLSeconds*time.Second || minIdle < contract.MinDrainIdleSeconds*time.Second || minIdle > 24*time.Hour || ttl%time.Second != 0 || minIdle%time.Second != 0 {
		return contract.DrainResult{}, errors.New("invalid drain durations in seconds")
	}
	body := contract.AcquireDrainRequest{TTLSeconds: int64(ttl / time.Second), MinIdleSeconds: int64(minIdle / time.Second)}
	res, err := Send(ctx, d.Caller, Request{Method: http.MethodPost, Path: drainLeasePath, Body: body})
	if err != nil {
		return contract.DrainResult{}, err
	}
	var result contract.DrainResult
	if err := json.Unmarshal(res.Body, &result); err != nil {
		return result, err
	}
	s := result.Status
	switch result.Decision {
	case contract.DrainBusy, contract.DrainNotIdle, contract.DrainAlreadyLeased:
		return result, nil
	case contract.DrainAcquired:
		if validIdle(s) && s.Draining && s.InFlight == 0 && s.IdleSeconds >= body.MinIdleSeconds {
			return result, nil
		}
	}
	return result, errors.New("invalid Core drain lease response")
}

func (d Drain) ReleaseDrainLease(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("missing drain lease ID")
	}
	_, err := Send(ctx, d.Caller, Request{Method: http.MethodPost, Path: releaseLeasePath, Body: contract.ReleaseDrainRequest{LeaseID: id}})
	return err
}
