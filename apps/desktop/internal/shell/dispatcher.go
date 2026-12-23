package shell

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
)

// Dispatcher crosses from workers (including bridge handlers) to the NSGo
// graph. Graph callbacks must never wait for Do, or for an OS UI thread.
type Dispatcher struct {
	ctx  context.Context
	post func(func())
}

func (d *Dispatcher) Post(fn func()) {
	if d.ctx.Err() == nil {
		d.post(func() {
			if d.ctx.Err() == nil {
				fn()
			}
		})
	}
}

func (d *Dispatcher) Do(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.ctx.Err(); err != nil {
		return err
	}
	result := make(chan error, 1)
	var claimed atomic.Bool
	d.Post(func() {
		if claimed.CompareAndSwap(false, true) {
			// NSGo also recovers callback panics. Always release the waiting
			// worker, without putting any native payload into the error.
			defer func() {
				if recover() != nil {
					result <- errors.New("native graph operation failed")
				}
			}()
			result <- fn()
		}
	})
	var err error
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
		err = ctx.Err()
	case <-d.ctx.Done():
		err = d.ctx.Err()
	}
	// Once the graph has started writing a caller's result, join it. Otherwise
	// cancel the queued work so that a timed-out request cannot run later.
	if claimed.CompareAndSwap(false, true) {
		return err
	}
	return <-result
}

// callbacks keeps native events in order without running application code,
// waiting for startup or holding a lock over a graph call on the graph.
type callbacks struct {
	mu      sync.Mutex
	pending []func()
	wake    chan struct{}
}

func (q *callbacks) add(fn func()) {
	q.mu.Lock()
	q.pending = append(q.pending, fn)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *callbacks) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		}
		q.mu.Lock()
		work := q.pending
		q.pending = nil
		q.mu.Unlock()
		for _, fn := range work {
			if ctx.Err() != nil {
				return
			}
			fn()
		}
	}
}
