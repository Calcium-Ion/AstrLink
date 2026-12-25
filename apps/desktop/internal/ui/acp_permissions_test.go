package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

func TestACPPermissionsKeepOnlyRequestsAstrLinkAnswers(t *testing.T) {
	snapshot := `{"turns": [
		{"id": "t1", "agentName": "Codex", "client": "Claude Code", "state": "permission",
		 "permission": {"id": "ask-1", "title": "Run pnpm test", "options": [{"optionId": "allow"}]}},
		{"id": "t2", "agentName": "Gemini CLI", "client": "Zed", "state": "permission",
		 "permission": {"id": "ask-2", "title": "Edit main.go", "options": []}},
		{"id": "t3", "agentName": "Codex", "client": "CLI", "state": "running"}
	]}`
	pending, err := acpPermissions([]byte(snapshot))
	if err != nil {
		t.Fatal(err)
	}
	want := []acpPermission{{turn: "t1", id: "ask-1", agent: "Codex", client: "Claude Code", title: "Run pnpm test"}}
	if !slices.Equal(pending, want) {
		t.Fatalf("pending = %+v", pending)
	}
	if _, err := acpPermissions([]byte("<html>")); err == nil {
		t.Fatal("an unreadable snapshot was taken as no requests")
	}
}

func TestACPPermissionNotificationOpensActivity(t *testing.T) {
	options := acpPermissionNotification(prefs.LocaleEn, acpPermission{turn: "t1", id: "ask-1", agent: "Codex", client: "Claude Code", title: "Run pnpm test"})
	if options.ID != acpPermissionPrefix+"t1/ask-1" || options.Title != "Codex needs permission" ||
		!strings.Contains(options.Body, "Run pnpm test") || !strings.Contains(options.Body, "Claude Code") {
		t.Fatalf("notification = %+v", options)
	}
}
func TestACPConfigurationApprovalsAreDistinct(t *testing.T) {
	p, err := acpPermissions([]byte(`{"changes":[{"changeId":"1","status":"applied"},{"changeId":"2","status":"pending_approval","resource":"role","operation":"create","target":"review","client":"Claude Code"}]}`))
	if err != nil || len(p) != 1 || p[0].turn != "config-2" || p[0].title != "role create review" {
		t.Fatal(p, err)
	}
}

func TestACPDenyRequiresUniqueRejectOnce(t *testing.T) {
	for _, tt := range []struct {
		options, want string
	}{
		{`{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}`, "no"},
		{`{"optionId":"no","kind":"reject_always"}`, ""},
		{`{"optionId":"deny","kind":"allow_once"}`, ""},
		{`{"kind":"reject_once"}`, ""},
		{`{"optionId":"no","kind":"reject_once"},{"optionId":"no","kind":"allow_once"}`, ""},
		{`{"optionId":"a","kind":"reject_once"},{"optionId":"b","kind":"reject_once"}`, ""},
	} {
		snapshot := `{"turns":[{"id":"turn","state":"permission","permission":{"id":"ask","options":[` + tt.options + `]}}]}`
		pending, err := acpPermissions([]byte(snapshot))
		if err != nil || len(pending) != 1 || pending[0].reject != tt.want {
			t.Fatalf("options %s: %+v, %v", tt.options, pending, err)
		}
		actions := acpPermissionNotification(prefs.LocaleEn, pending[0]).Actions
		if actions[0].ID != "open" || actions[0].Title != "Review" ||
			(tt.want == "" && len(actions) != 1) ||
			(tt.want != "" && (len(actions) != 2 || actions[1].ID != "deny" || actions[1].Title != "Deny" || !actions[1].Destructive)) {
			t.Fatalf("options %s: %+v", tt.options, actions)
		}
	}
}
