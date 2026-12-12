package migrate

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestGeminiToolObservationsUpgradeExistingHistory(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "tools.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	migrations := DefaultMigrations()
	index := 0
	for index < len(migrations) && migrations[index].Name != "gemini_validated_tool_observations" {
		index++
	}
	if index == len(migrations) {
		t.Fatal("missing Gemini observations migration")
	}
	up := func(steps []Migration) {
		t.Helper()
		runner, err := New(SQLDatabase{DB: db}, steps)
		if err != nil {
			t.Fatal(err)
		}
		if err := runner.Up(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	up(migrations[:index])
	const service = "service_upgrade"
	const updated = "2026-10-05T00:00:00Z"
	if _, err := db.Exec(`INSERT INTO services (id, document_json, created_at, updated_at) VALUES (?, '{}', ?, ?)`, service, updated, updated); err != nil {
		t.Fatal(err)
	}
	const plan = `{"upstream_protocol":"google.generate_content"}`
	const failure = `{"code":"upstream_http_error","upstream":{"status":400}}`
	const recent = "2026-10-05T00:00:00.1Z"
	for _, row := range []struct{ id, at, status, planJSON, errJSON, recoveryJSON string }{
		{"recent", recent, "failed", plan, failure, `{"upstream_model":"neon"}`},
		{"previous", "2026-10-04T23:59:59Z", "failed", plan, failure, "{}"},
		{"unknown_success", "2026-10-06T00:00:00Z", "succeeded", plan, "null", "{}"},
		{"empty_plan", recent, "failed", "", failure, "{}"},
		{"broken_error", recent, "failed", plan, "{", "{}"},
		{"empty_recovery", recent, "failed", plan, failure, ""},
	} {
		if _, err := db.Exec(`INSERT INTO request_records
(id, started_at, completed_at, created_at, service_id, status, streaming, audit_json, input_protocol, plan_json, error_json, recovery_json)
VALUES (?, ?, ?, ?, ?, ?, 1, '{}', 'google.generate_content', ?, ?, ?)`, row.id, row.at, row.at, row.at, service, row.status, row.planJSON, row.errJSON, row.recoveryJSON); err != nil {
			t.Fatal(err)
		}
	}
	up(migrations)
	var bound, accepted int
	var id string
	if err := db.QueryRow(`SELECT count(*), coalesce(max(r.id), ''), coalesce(sum(gemini_validated_accepted), 0)
FROM request_records r JOIN service_upstream_revisions u ON r.service_id = u.service_id AND r.gemini_tool_route = u.revision`).Scan(&bound, &id, &accepted); err != nil || bound != 1 || id != "recent" || accepted != 0 {
		t.Fatalf("migrated %d rows, id=%q, strict=%d: %v", bound, id, accepted, err)
	}
	var configChanges int
	if err := db.QueryRow(`SELECT count(*) FROM config_change_log WHERE entity_kind='service' AND entity_id=?`, service).Scan(&configChanges); err != nil || configChanges != 1 {
		t.Fatalf("upgrade published a service change: count=%d err=%v", configChanges, err)
	}
}
