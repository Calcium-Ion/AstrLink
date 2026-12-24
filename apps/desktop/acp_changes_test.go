package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestCompleteACPChange(t *testing.T) {
	body := json.RawMessage(`{"changes":[
		{"changeId":"role","resource":"role","status":"applying"},
		{"changeId":"newer","resource":"access","status":"applying","created":"2026-01-02T00:00:00Z"},
		{"changeId":"older","resource":"access","status":"applying","created":"2026-01-01T00:00:00Z"},
		{"changeId":"alpha","resource":"access","status":"applying","created":"2026-01-01T00:00:00Z"},
		{"changeId":"unrelated","resource":"access","status":"applying","created":"2025-12-31T00:00:00Z"},
		{"changeId":"pending","resource":"access","status":"pending_approval"},
		{"changeId":"done","resource":"access","status":"applied"}
	]}`)
	const batch = `{"action":"approveAllChanges","changeId":"unrelated","changeIds":["newer","role","older","pending","done","older"]}`
	hostErr := errors.New("host failed")
	sendErr := errors.New("completion failed")
	for _, tc := range []struct {
		name, action       string
		failHost, failSend bool
		events             []string
		want               string
	}{
		{"single", `{"action":"approveChange","changeId":"newer","changeIds":["older"]}`, false, false,
			[]string{"apply newer", "complete newer"}, `{"last":"newer"}`},
		{"batch", batch, false, false,
			[]string{"apply older", "complete older", "apply newer", "complete newer"}, `{"last":"newer"}`},
		{"partial failure", batch, true, false,
			[]string{"apply older", "fail older", "apply newer", "complete newer"}, `{"last":"newer"}`},
		{"joined errors", batch, true, true,
			[]string{"apply older", "fail older", "apply newer", "complete newer"}, `{"last":"older"}`},
		{"timestamp tie", `{"action":"approveAllChanges","changeIds":["older","alpha"]}`, false, false,
			[]string{"apply alpha", "complete alpha", "apply older", "complete older"}, `{"last":"older"}`},
		{"empty batch", `{"action":"approveAllChanges","changeId":"older"}`, false, false, nil, string(body)},
		{"empty single", `{"action":"approveChange","changeIds":["older"]}`, false, false, nil, string(body)},
		{"role only", `{"action":"approveChange","changeId":"role"}`, false, false, nil, string(body)},
		{"unrelated", `{"action":"rejectChange","changeId":"older"}`, false, false, nil, string(body)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			var events []string
			apply := func(_ context.Context, change desktopACPChange) error {
				events = append(events, "apply "+change.ChangeID)
				if tc.failHost && change.ChangeID == "older" {
					return hostErr
				}
				return nil
			}
			send := func(ctx context.Context, action json.RawMessage) (json.RawMessage, error) {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 10*time.Second || ctx.Err() != nil {
					t.Fatal("completion needs an independent bounded context")
				}
				var msg map[string]string
				if err := json.Unmarshal(action, &msg); err != nil || msg["action"] != "completeChange" {
					t.Fatalf("unexpected completion %s", action)
				}
				id := msg["changeId"]
				switch msg["failure"] {
				case "failed":
					events = append(events, "fail "+id)
				case "":
					events = append(events, "complete "+id)
				default:
					t.Fatalf("unexpected failure %s", action)
				}
				if tc.failSend && id == "newer" {
					return nil, sendErr
				}
				return json.RawMessage(`{"last":"` + id + `"}`), nil
			}
			got, err := completeACPChanges(ctx, json.RawMessage(tc.action), body, apply, send)
			if errors.Is(err, hostErr) != tc.failHost || errors.Is(err, sendErr) != tc.failSend || (err != nil) != (tc.failHost || tc.failSend) {
				t.Fatalf("unexpected errors: %v", err)
			}
			if string(got) != tc.want || !slices.Equal(events, tc.events) {
				t.Fatalf("snapshot %s, events %v", got, events)
			}
		})
	}
}
