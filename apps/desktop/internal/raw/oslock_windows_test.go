package raw

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestObserverStopTargetsWindowAndRetriesRejectedPost(t *testing.T) {
	const hwnd = 12345
	calls := 0
	post := func(args ...uintptr) (uintptr, uintptr, error) {
		calls++
		if len(args) != 4 || args[0] != hwnd || args[1] != 0x0401 || args[2] != 0 || args[3] != 0 {
			t.Fatalf("unexpected PostMessageW arguments: %v", args)
		}
		if calls == 1 {
			return 0, 0, errors.New("queue full")
		}
		return 1, 0, nil
	}
	postObserverStop(hwnd, post, t.Context().Done())
	if calls != 2 {
		t.Fatalf("posted %d times", calls)
	}
}

func TestObserverStopAbandonsRetriesWhenPumpExits(t *testing.T) {
	exited := make(chan struct{})
	calls := 0
	postObserverStop(1, func(...uintptr) (uintptr, uintptr, error) {
		calls++
		close(exited)
		return 0, 0, errors.New("pump exited")
	}, exited)
	if calls != 1 {
		t.Fatal("post retried after pump exit")
	}
}

func TestSessionObserverStopsEvenWhenCancelledDuringStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchSession(ctx, func(string) {})
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("session observer ignored cancellation")
	}
}

func TestSessionObserverLocksOnlyOnLockOrSuspend(t *testing.T) {
	for _, c := range []struct {
		msg, param uintptr
		want       string
	}{
		{0x02B1, 7, "screen lock"}, {0x02B1, 8, ""}, {0x0218, 4, "sleep"}, {0x0218, 18, ""}, {0x0010, 4, ""},
	} {
		if got := lockReason(c.msg, c.param); got != c.want {
			t.Errorf("%#x %d: %q", c.msg, c.param, got)
		}
	}
}
