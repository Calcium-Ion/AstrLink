package core

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// processTreePoll is how often a wait for retired process trees looks
// again.
const processTreePoll = 25 * time.Millisecond

// processTree is what the desktop holds of a Core process and the helpers
// it starts: on Windows the kill-on-close Job Object Core runs in. Closing
// it ends whatever still runs in it.
type processTree interface {
	Close() error
	// Terminate asks every process in the tree to end. It returns at once;
	// Running reports when they are gone.
	Terminate() error
	// Running is how many processes in the tree have not exited.
	Running() (uint32, error)
}

// pruneRetired closes empty trees and counts remaining processes. A caller
// tracking exit must supply a query error handler to retain unreadable
// handles for retry. Without one this is best-effort disposal.
func pruneRetired(trees []processTree, onQueryError ...func(error)) ([]processTree, uint32) {
	kept := trees[:0]
	var running uint32
	for _, tree := range trees {
		count, err := tree.Running()
		if err != nil && len(onQueryError) != 0 {
			kept = append(kept, tree)
			onQueryError[0](err)
			continue
		}
		if err == nil && count > 0 {
			kept = append(kept, tree)
			running += count
			continue
		}
		tree.Close()
	}
	clear(trees[len(kept):])
	return kept, running
}

func (s *state) pruneRetiredTrees() (running uint32, err error) {
	s.retiredTrees, running = pruneRetired(s.retiredTrees, func(queryErr error) {
		err = errors.Join(err, fmt.Errorf("unable to query astrlink-core helper processes: %w", queryErr))
	})
	return running, err
}

// waitForRetired polls prune until it reports no running processes, or
// fails once timeout has passed or ctx ends, naming how many are left.
// tick paces the polls.
func waitForRetired(ctx context.Context, prune func() (uint32, error), timeout time.Duration, tick <-chan time.Time) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	expired := false
	for {
		running, err := prune()
		if err != nil || running == 0 {
			return err
		}
		if expired {
			return fmt.Errorf("%d astrlink-core helper process(es) still running after %d ms", running, timeout.Milliseconds())
		}
		select {
		case <-tick:
		case <-deadline.C:
			expired = true
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// WaitForProcessTreeExit waits until the helper processes of stopped Cores
// have exited too. Core returning does not mean its workers are gone: on
// Windows they end with Core's job and may still hold their executables
// and DLLs open while they shut down, which keeps an installer from
// replacing those files.
func (m *Manager) WaitForProcessTreeExit(ctx context.Context, timeout time.Duration) error {
	ticker := time.NewTicker(processTreePoll)
	defer ticker.Stop()
	return waitForRetired(ctx, m.runningProcesses, timeout, m.processTreeTick(ticker))
}

func (m *Manager) processTreeTick(ticker *time.Ticker) <-chan time.Time {
	if m.treeTick != nil {
		return m.treeTick
	}
	return ticker.C
}

func (m *Manager) runningProcesses() (uint32, error) {
	m.lock()
	defer m.unlock()
	running, err := m.s.pruneRetiredTrees()
	// If shutdown hasn't retired the current job yet, it still owns the
	// handle. Never close it here or assume it is empty.
	if m.s.job != nil {
		count, queryErr := m.s.job.Running()
		if queryErr != nil {
			return running, errors.Join(err, fmt.Errorf("unable to query astrlink-core job: %w", queryErr))
		}
		running += count
	}
	return running, err
}
