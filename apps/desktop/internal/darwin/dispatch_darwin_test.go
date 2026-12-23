package darwin

import (
	"context"
	"testing"
	"time"
)

func TestWatchLocksJoinsMainQueueRemoval(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queue := make(chan func(), 2)
	done := make(chan struct{})
	removed := false
	go func() {
		defer close(done)
		watchLocks(ctx, func(fn func()) { queue <- fn }, func() func() {
			return func() { removed = true }
		})
	}()
	run := func() {
		t.Helper()
		select {
		case job := <-queue:
			job()
		case <-done:
			t.Fatal("observer returned before removal")
		case <-time.After(time.Second):
			t.Fatal("main queue operation missing")
		}
	}
	run()
	cancel()
	run()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("observer did not return after removal")
	}
	if !removed {
		t.Fatal("registration was not removed")
	}
}

func TestLocalesOnWorkerBeforeBiometry(t *testing.T) {
	done := make(chan string, 1)
	go func() {
		_, identifier := Locales()
		done <- identifier
	}()
	if id := <-done; id == "" {
		t.Fatal("missing current locale")
	}
}
