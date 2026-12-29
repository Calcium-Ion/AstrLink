package main

import (
	"bytes"
	"io"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/agentinput/terminalwire"
)

func TestFinishedAfterChannelClosed(t *testing.T) {
	for _, tc := range []struct {
		steps, prompts, filled int
		state                  string
	}{{0, 1, 0, "not_requested"}, {1, 0, 0, "filled"}, {1, 2, 1, "partial"}, {2, 2, 2, "filled"}} {
		event := terminalwire.Event{ExitCode: 7, Delivered: tc.steps > 0, Stdout: []byte("private-test-output"), Stderr: []byte("not filtered")}
		got, err := finish(io.Discard, bytes.NewReader(nil), event, tc.steps, tc.prompts)
		want := terminalwire.Reply{ExitCode: 7, Input: tc.state, Filled: tc.filled, Output: "withheld"}
		if err != nil || got != want {
			t.Fatalf("expected status only for %s", tc.state)
		}
	}
	if _, err := finish(io.Discard, bytes.NewReader(nil), terminalwire.Event{Error: "input_target_changed"}, 0, 1); err == nil {
		t.Fatal("a failed delivery is not a completed command")
	}
}
