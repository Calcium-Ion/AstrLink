package raw

import "testing"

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
