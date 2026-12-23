package acprelay

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Full text and tool events stay off the polling and CLI status paths.
type CallDetail struct {
	Turn
	TaskAttachments  []json.RawMessage            `json:"taskAttachments,omitempty"`
	ReplyAttachments []json.RawMessage            `json:"replyAttachments,omitempty"`
	Reply            string                       `json:"reply"`
	Updates          map[string][]json.RawMessage `json:"updates,omitempty"`
}

type callLog struct {
	dirty            bool
	task             string
	taskAttachments  []json.RawMessage
	reply            strings.Builder
	replyAttachments []json.RawMessage
	steps            []Step
	byID             map[string]int
	updates          map[string][]json.RawMessage
}

func (t *turn) detailLocked() CallDetail {
	d := CallDetail{Turn: t.Turn}
	d.Permission = nil
	d.Task = t.log.task
	d.TaskAttachments = t.log.taskAttachments
	d.Reply = t.log.reply.String()
	d.ReplyAttachments = slices.Clone(t.log.replyAttachments)
	d.Steps = append([]Step{}, t.log.steps...)
	if len(t.log.updates) > 0 {
		d.Updates = make(map[string][]json.RawMessage, len(t.log.updates))
		for id, events := range t.log.updates {
			d.Updates[id] = slices.Clone(events)
		}
	}
	return d
}

// The live tray and CLI see a bounded tail. A late update can still amend
// any older step in the transcript, without reordering the execution.
func (r *Relay) step(t *turn, update Step, raw json.RawMessage, start bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := t.log
	if l == nil {
		return
	}
	if l.byID == nil {
		l.byID = make(map[string]int)
		l.updates = make(map[string][]json.RawMessage)
	}
	i, found := l.byID[update.ID]
	if !found {
		i = len(l.steps)
		l.byID[update.ID] = i
		l.steps = append(l.steps, Step{ID: update.ID, Time: time.Now().UTC(), Status: "pending"})
	}
	step := &l.steps[i]
	if update.Title != "" {
		step.Title = update.Title
	}
	if update.Status != "" {
		step.Status = update.Status
	}
	if update.Kind != "" {
		step.Kind = update.Kind
	}
	l.updates[step.ID] = append(l.updates[step.ID], raw)
	r.markDirtyLocked(t)
	// Retain even an orphaned tool update in the detail. Keep unnamed
	// updates and oversized agent-supplied IDs out of the small CLI preview.
	if len(step.ID) > 256 {
		return
	}
	preview := *step
	preview.Title = short(preview.Title, 300)
	preview.Kind = short(preview.Kind, 32)
	preview.Status = short(preview.Status, 32)
	if pos := slices.IndexFunc(t.Steps, func(s Step) bool { return s.ID == step.ID }); pos >= 0 {
		t.Steps[pos] = preview
	} else if !found && (start || step.Title != "") {
		t.Steps = append(t.Steps, preview)
		if len(t.Steps) > stepLimit {
			t.Steps = slices.Delete(t.Steps, 0, 1)
		}
	}
}

// lockHistory waits for already queued writes, then excludes new starts
// and finishes until the caller releases the lock.
func (r *Relay) lockHistory(ctx context.Context) error {
	for {
		r.mu.Lock()
		if r.history.writing == nil {
			return nil
		}
		done := r.history.writing
		r.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (r *Relay) detail(ctx context.Context, id string) (CallDetail, error) {
	if err := r.lockHistory(ctx); err != nil {
		return CallDetail{}, err
	}
	for _, t := range r.recent {
		if t.ID == id && t.log != nil {
			d := t.detailLocked()
			r.mu.Unlock()
			return d, nil
		}
	}
	r.mu.Unlock()
	call, err := r.history.store.GetACPCall(ctx, r.instance, id)
	if err != nil {
		return CallDetail{}, err
	}
	defer clear(call.Detail)
	var d CallDetail
	if err := json.Unmarshal(call.Detail, &d); err != nil {
		return CallDetail{}, err
	}
	d.ID, d.State, d.Started, d.Ended = call.ID, call.State, call.Started, call.Ended
	d.Permission = nil
	return d, nil
}

func (r *Relay) clearHistory(ctx context.Context) error {
	if err := r.lockHistory(ctx); err != nil {
		return err
	}
	defer r.mu.Unlock()
	if err := r.history.store.ClearACPCalls(ctx, r.instance); err != nil {
		return err
	}
	r.recent = slices.DeleteFunc(r.recent, func(t *turn) bool { return t.Ended != nil })
	r.history.stats.Total = len(r.recent)
	r.history.stats.Failed = 0
	return nil
}
