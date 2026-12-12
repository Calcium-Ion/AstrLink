package sqlite

import (
	"context"
	"database/sql"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Read each model's sparse index newest first. Once an attempt settles the
// question, older attempts need neither sorting nor decoding.
func (store *Store) GeminiValidatedRejections(ctx context.Context, service contract.ServiceID, revision string, models []string) (map[string]bool, error) {
	query, err := store.db.PrepareContext(ctx, `
SELECT gemini_validated_accepted, coalesce(error_json ->> '$.upstream.content_type', ''), coalesce(error_json ->> '$.upstream.body', '')
FROM request_records
WHERE service_id = ? AND gemini_tool_route = ? AND recovery_json ->> 'upstream_model' = ?
ORDER BY rtrim(completed_at, 'Z') DESC, gemini_validated_accepted DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer query.Close()
	rejected := make(map[string]bool, len(models))
	for _, model := range models {
		if _, seen := rejected[model]; seen {
			continue
		}
		rows, err := query.QueryContext(ctx, service, revision, model)
		if err != nil {
			return nil, err
		}
		rejected[model], err = latestGeminiValidatedRejection(rows)
		if err != nil {
			return nil, err
		}
	}
	return rejected, nil
}

func latestGeminiValidatedRejection(rows *sql.Rows) (bool, error) {
	defer rows.Close()
	for rows.Next() {
		var accepted bool
		response := contract.UpstreamErrorResponse{Status: 400}
		if err := rows.Scan(&accepted, &response.ContentType, &response.Body); err != nil {
			return false, err
		}
		if accepted {
			return false, nil
		}
		// Pre-upgrade records only carry the response. Other 400s are inconclusive.
		if response.RejectsGeminiValidated() {
			return true, nil
		}
	}
	return false, rows.Err()
}
