package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/acplink"
	"github.com/QuantumNous/astrlink/desktop/internal/agents"
	"github.com/QuantumNous/astrlink/desktop/internal/wsl"
)

type desktopACPChange struct {
	ChangeID, Resource, Operation, Target, Status string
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
	var request struct{ Action, ChangeID string }
	if json.Unmarshal(action, &request) != nil || request.Action != "approveChange" {
		return body, nil
	}
	var status struct{ Changes []desktopACPChange }
	if err := json.Unmarshal(body, &status); err != nil {
		return nil, err
	}
	for _, change := range status.Changes {
		if change.ChangeID != request.ChangeID || change.Resource != "access" || change.Status != "applying" {
			continue
		}
		err := a.applyHostChange(ctx, change)
		completion := map[string]string{"action": "completeChange", "changeId": change.ChangeID}
		if err != nil {
			completion["failure"] = "failed"
		}
		b, _ := json.Marshal(completion)
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		result, sendErr := a.sendRelayAction(finish, b)
		return result, errors.Join(err, sendErr)
	}
	return body, nil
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
