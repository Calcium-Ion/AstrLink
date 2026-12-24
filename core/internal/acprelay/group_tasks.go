package acprelay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Bind the entire group before admitting any work. Only the parent has a
// private task handle. The public group run ID links the member activities.
func (r *Relay) startGroupLocked(h hello, group Role) (*taskView, error) {
	if h.Foreground {
		return nil, errors.New("group roles require --async")
	}
	if h.Session != "" || h.Role.Model != "" || h.Role.Effort != "" {
		return nil, errors.New("group roles do not accept --model, --effort, or --session overrides")
	}
	if strings.TrimSpace(h.Task) == "" {
		return nil, errors.New("invalid task or session")
	}
	groupRev := r.roleRevision(group)
	if err := group.validateRun(h.Role, groupRev); err != nil {
		return nil, err
	}
	if err := r.checkMembers(group); err != nil {
		return nil, err
	}
	run := &RoleRun{
		ID: group.ID, Name: group.Name, Revision: groupRev,
		Selection: h.Role.Selection, Reason: h.Role.Reason, State: "starting",
		GroupID: group.ID, GroupName: group.Name, GroupRunID: newID(),
	}
	bound := make([]hello, 0, len(group.Members))
	for _, id := range group.Members {
		member := h
		member.Role = &RoleRequest{ID: id, Selection: h.Role.Selection, Reason: h.Role.Reason}
		if err := r.bindRole(&member); err != nil {
			return nil, fmt.Errorf("group member %q: %w", id, err)
		}
		if group.Instructions != "" {
			if member.instructions != "" {
				member.instructions = group.Instructions + "\n\n" + member.instructions
			} else {
				member.instructions = group.Instructions
			}
		}
		role := member.bound
		role.GroupID, role.GroupName, role.GroupRunID = group.ID, group.Name, run.GroupRunID
		run.Members = append(run.Members, RoleCandidate{id, role.Name, role.Revision})
		if run.Candidates == nil {
			run.Candidates = role.Candidates
		}
		bound = append(bound, member)
	}
	if err := r.reserveTaskLocked(len(bound)); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(r.ctx)
	parent := &asyncTask{id: newID(), groupRole: run, state: "running", cancel: cancel, changed: make(chan struct{})}
	r.tasks[parent.id] = parent
	for _, member := range bound {
		childCtx, stop := context.WithCancel(ctx)
		activity := newTurn(member.Client, member.Agent, r.routes[member.Agent].Name, member.Directory, member.Task)
		child := &asyncTask{
			parent: parent, memberRoleID: member.Role.ID, turn: activity,
			state: "running", cancel: stop, changed: make(chan struct{}),
		}
		activity.Role, activity.async = member.bound, child
		parent.members = append(parent.members, child)
		r.recordLocked(activity)
		r.wg.Go(func() { r.executeTask(childCtx, child, member, r.localRunner(member)) })
	}
	return parent.view(false), nil
}

// Derive the parent receipt without mutating an earlier snapshot or
// implying a common approval policy for a mixed group.
func (j *asyncTask) groupRun() *RoleRun {
	role := *j.groupRole
	role.State = "blocked"
	for i, m := range j.members {
		child := m.turn.Role
		if i == 0 {
			role.Approval = child.Approval
		} else if role.Approval != child.Approval {
			role.Approval = ""
		}
		if child.State == "starting" && m.state == "running" {
			role.State = "starting"
		} else if child.State == "verified" && role.State != "starting" {
			role.State = "verified"
		}
	}
	return &role
}

func (r *Relay) finishGroupLocked(parent *asyncTask) {
	completed, cancelled := false, 0
	for _, m := range parent.members {
		if m.finished.IsZero() {
			return
		}
		switch m.state {
		case "completed":
			completed = true
		case "cancelled":
			cancelled++
		}
	}

	var output taskOutput
	offsets := make([]int, len(parent.members))
	var failures []string
	for i, m := range parent.members {
		if i != 0 {
			output.WriteString("\n\n---\n\n")
		}
		role := m.turn.Role
		fmt.Fprintf(&output, "## %s (%s · %s)\n\n", role.Name, role.Executor, m.state)
		switch {
		case m.oversized:
			fmt.Fprintf(&output, "Output exceeds 1 MiB. See ACP Link call details for turnId %s.", m.turn.ID)
		case m.state == "failed":
			output.WriteString(m.failure)
			failures = append(failures, role.Name+": "+m.failure)
		case m.state == "cancelled":
			output.WriteString("Cancelled")
		default:
			offsets[i] = output.Len()
			output.WriteString(m.output)
		}
	}
	switch {
	case parent.state == "cancelled" || cancelled == len(parent.members):
		parent.state = "cancelled"
	case completed:
		parent.state = "completed"
	default:
		parent.state = "failed"
		parent.failure = strings.Join(failures, "; ")
	}
	parent.oversized = output.overflow
	if output.overflow {
		// Keep whole reviews in declared order. A missing body can still be
		// retrieved from the corresponding activity by its public turn ID.
		parent.output = ""
		remaining := taskOutputLimit
		for _, m := range parent.members {
			if len(m.output) > remaining {
				m.output, m.oversized = "", true
			}
			remaining -= len(m.output)
		}
	} else {
		// Both CLI representations share a single retained backing string.
		parent.output = output.String()
		for i, m := range parent.members {
			if m.output != "" {
				m.output = parent.output[offsets[i] : offsets[i]+len(m.output)]
			}
		}
	}
	parent.finished = time.Now()
	r.scheduleExpiryLocked(parent)
	parent.cancel()
	parent.notify()
}

// Configuration previews include running group members even though only
// their parent appears in the task registry.
func (r *Relay) activeTaskCount(matches func(*RoleRun, string) bool) int {
	count := 0
	for _, j := range r.tasks {
		if !j.finished.IsZero() {
			continue
		}
		if j.groupRole != nil && matches(j.groupRole, "") {
			count++
		}
		if j.turn != nil && matches(j.turn.Role, j.turn.Agent) {
			count++
		}
		for _, m := range j.members {
			if m.finished.IsZero() && matches(m.turn.Role, m.turn.Agent) {
				count++
			}
		}
	}
	return count
}
