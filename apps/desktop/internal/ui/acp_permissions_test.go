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
	options := acpPermissionNotification(prefs.LocaleEn, acpPermission{turn: "t1", agent: "Codex", client: "Claude Code", title: "Run pnpm test"})
	if options.ID != acpPermissionPrefix+"t1" || options.Title != "Codex needs permission" ||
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
