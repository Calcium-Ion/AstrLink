package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/acplink"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

type desktopACPChange struct {
	ChangeID, Resource, Operation, Target, Status string
	Created                                       time.Time
	After                                         struct {
		SkillID  agents.AgentToolID
		Caller   *bool
		Approval string
		Routes   []string
	}
}

// Use only the immutable proposal returned by Core for the operator's
// approval. Arguments supplied by a launcher cannot call a host method.
func (a AgentTools) completeACPChange(ctx context.Context, action, body json.RawMessage) (json.RawMessage, error) {
	return completeACPChanges(ctx, action, body, a.applyHostChange, a.sendRelayAction)
}

func completeACPChanges(ctx context.Context, action, body json.RawMessage,
	apply func(context.Context, desktopACPChange) error,
	send func(context.Context, json.RawMessage) (json.RawMessage, error),
) (json.RawMessage, error) {
	var request struct {
		Action, ChangeID string
		ChangeIDs        []string
	}
	if json.Unmarshal(action, &request) != nil {
		return body, nil
	}
	authorized := map[string]bool{}
	switch request.Action {
	case "approveChange":
		if request.ChangeID != "" {
			authorized[request.ChangeID] = true
		}
	case "approveAllChanges":
		for _, id := range request.ChangeIDs {
			if id != "" {
				authorized[id] = true
			}
		}
	}
	if len(authorized) == 0 {
		return body, nil
	}
	var status struct{ Changes []desktopACPChange }
	if err := json.Unmarshal(body, &status); err != nil {
		return nil, err
	}
	// Snapshots are newest first and may include earlier approvals in flight.
	var matched []desktopACPChange
	for _, change := range status.Changes {
		if change.Resource == "access" && change.Status == "applying" && authorized[change.ChangeID] {
			matched = append(matched, change)
			delete(authorized, change.ChangeID)
		}
	}
	slices.SortFunc(matched, func(a, b desktopACPChange) int {
		if order := a.Created.Compare(b.Created); order != 0 {
			return order
		}
		return cmp.Compare(a.ChangeID, b.ChangeID)
	})
	var failures []error
	for _, change := range matched {
		err := apply(ctx, change)
		completion := map[string]string{"action": "completeChange", "changeId": change.ChangeID}
		if err != nil {
			completion["failure"] = "failed"
		}
		b, _ := json.Marshal(completion)
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		result, sendErr := send(finish, b)
		cancel()
		if len(result) != 0 {
			body = result
		}
		failures = append(failures, err, sendErr)
	}
	return body, errors.Join(failures...)
}

func (a AgentTools) applyHostChange(ctx context.Context, c desktopACPChange) error {
	if c.Operation == "editor" {
		_, err := a.ApplyRelayEditor(ctx, acplink.EditorID(c.Target), c.After.Routes, true)
		return err
	}
	if c.Operation != "set" || c.After.Caller == nil || !c.After.SkillID.Valid() {
		return errors.New("invalid delegation setup request")
	}
	if *c.After.Caller {
		_, err := a.InstallAgentDebug([]agents.AgentSkillID{agents.SkillACPDelegate}, []agents.AgentToolTarget{{ID: c.After.SkillID, Approval: c.After.Approval}})
		return err
	}
	installs, _, err := agentInstallContext(a.host, wsl.Running())
	if err != nil {
		return err
	}
	return agents.RemoveDelegate(installs, c.After.SkillID)
}
