package acprelay

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"time"

	"github.com/QuantumNous/astrlink/core/internal/storage"
)

// Polls include the first page and every live call, so a permission is always
// reachable. Older calls are read from SQLite only when a page is requested.
const activityPageSize = 20

type ActivityStats struct {
	Total    int `json:"total"`
	Failed   int `json:"failed"`
	PageSize int `json:"pageSize"`
}

type activityHistory struct {
	store storage.ACPActivityStore
	stats ActivityStats
	// Serialize starts and finishes in admission order without holding
	// Relay.mu across SQLite writes. Close waits for the writer.
	pending    []historyWrite
	writing    chan struct{}
	checkpoint *time.Timer
}

func (r *Relay) openHistory(ctx context.Context, store storage.ACPActivityStore) error {
	total, failed, err := store.RecoverACPCalls(ctx, r.instance)
	if err != nil {
		return err
	}
	r.history = activityHistory{store: store, stats: ActivityStats{Total: total, Failed: failed, PageSize: activityPageSize}}
	records, err := r.readHistory(ctx, "", false, activityPageSize)
	if err != nil {
		return err
	}
	for _, entry := range slices.Backward(records) {
		r.recent = append(r.recent, &turn{Turn: entry})
	}
	return nil
}

func (r *Relay) recordLocked(t *turn) {
	r.recent = append(r.recent, t)
	r.history.stats.Total++
	r.queueHistoryLocked(t)
}

// Batch streaming updates across calls. Writing a growing transcript for
// every token would make storage cost quadratic even for short replies.
func (r *Relay) markDirtyLocked(t *turn) {
	if r.history.store == nil || r.ctx.Err() != nil {
		return
	}
	t.log.dirty = true
	if r.history.checkpoint == nil {
		r.history.checkpoint = time.AfterFunc(5*time.Second, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.checkpointLocked()
		})
	}
}

func (r *Relay) checkpointLocked() {
	if r.history.checkpoint == nil {
		return
	}
	r.history.checkpoint.Stop()
	r.history.checkpoint = nil
	for _, t := range r.recent {
		if t.log != nil && t.log.dirty {
			r.queueHistoryLocked(t)
			t.log.dirty = false
		}
	}
}

func (r *Relay) queueHistoryLocked(t *turn) {
	h := &r.history
	if h.store == nil {
		return
	}
	// Lists never fetch the complete transcript. Both snapshots exclude the
	// connection, private handles, session ID and permission requests.
	entry := t.Turn
	entry.Permission = nil
	entry.Steps = slices.Clone(t.Steps)
	h.pending = append(h.pending, historyWrite{summary: entry, detail: t.detailLocked()})
	if h.writing == nil {
		h.writing = make(chan struct{})
		r.wg.Go(r.flushHistory)
	}
}

func (r *Relay) flushHistory() {
	h := &r.history
	for {
		r.mu.Lock()
		batch := h.pending
		h.pending = nil
		if len(batch) == 0 {
			close(h.writing)
			h.writing = nil
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		for _, entry := range batch {
			if err := r.saveCall(entry); err != nil {
				log.Printf("ACP Link: cannot save call: %v", err)
			}
		}
	}
}

type historyWrite struct {
	summary Turn
	detail  CallDetail
}

func (r *Relay) saveCall(write historyWrite) error {
	entry := write.summary
	summary, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	defer clear(summary)
	detail, err := json.Marshal(write.detail)
	if err != nil {
		return err
	}
	defer clear(detail)
	// Relay shutdown cancels active calls. Their terminal updates must still commit.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	return r.history.store.SaveACPCall(ctx, r.instance, storage.ACPCall{
		ID: entry.ID, State: entry.State, Started: entry.Started, Ended: entry.Ended, Summary: summary, Detail: detail,
	})
}

func (r *Relay) readHistory(ctx context.Context, before string, failed bool, limit int) ([]Turn, error) {
	calls, err := r.history.store.ListACPCalls(ctx, r.instance, before, failed, limit)
	if err != nil {
		return nil, err
	}
	records := make([]Turn, len(calls))
	for i, call := range calls {
		if err := json.Unmarshal(call.Summary, &records[i]); err != nil {
			return nil, err
		}
		clear(call.Summary)
		t := &records[i]
		t.ID, t.State, t.Started, t.Ended = call.ID, call.State, call.Started, call.Ended
		t.Permission = nil
	}
	return records, nil
}

type activityPage struct {
	Turns []Turn `json:"turns"`
	More  bool   `json:"more"`
}

func (r *Relay) activityPage(ctx context.Context, before string, failed bool) (activityPage, error) {
	r.mu.Lock()
	writing := r.history.writing
	r.mu.Unlock()
	if writing != nil {
		select {
		case <-writing:
		case <-ctx.Done():
			return activityPage{}, ctx.Err()
		}
	}
	records, err := r.readHistory(ctx, before, failed, activityPageSize+1)
	if err != nil {
		return activityPage{}, err
	}
	page := activityPage{Turns: records[:min(len(records), activityPageSize)], More: len(records) > activityPageSize}
	// A long-running task can be older than the first page.
	live := make(map[string]Turn)
	for _, t := range r.turns() {
		live[t.ID] = t
	}
	for i, t := range page.Turns {
		if current, ok := live[t.ID]; ok {
			page.Turns[i] = current
		}
	}
	return page, nil
}
