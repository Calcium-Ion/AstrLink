package clients

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

// These tables were introduced together in Rust store v52. Only custom
// providers have a complete local model list. Never edit a bundled catalog.
func dimAgentCheckModelSchema(ctx context.Context, tx *sql.Tx) error {
	for table, columns := range map[string]string{
		"provider_models":      "provider_id model_id source position entry",
		"provider_model_state": "provider_id model_id field position value",
		"provider_bases":       "provider_id revision",
		"provider_names":       "provider_id model_id display_name label zdr",
		"provider_name_keys":   "provider_id key model_id",
		"provider_bundle":      "provider_id fingerprint definition_fingerprint pending attempted naming_revision",
	} {
		names, err := dimAgentColumns(ctx, tx, table)
		if err != nil {
			return err
		}
		if !slices.Equal(names, strings.Fields(columns)) {
			return errDimAgentFormat
		}
	}
	return nil
}

var dimAgentModelLists = map[string]string{
	"default": "models", "user": "userModels", "override": "modelConfigOverrides",
}

var dimAgentModelFields = []string{"disabledModelIds", "modelPreferences", "modelAliases", "endpointTypes", "endpointOverrides"}

func dimAgentStripModels(record map[string]any) {
	for _, key := range dimAgentModelLists {
		delete(record, key)
	}
	for _, key := range dimAgentModelFields {
		delete(record, key)
	}
}

// Reassemble the provider before fingerprinting it. A model edited in Dim
// must participate in preview, conflict checks, backups and restoration just
// like an edit to the endpoint or credential.
func dimAgentReadModels(ctx context.Context, tx *sql.Tx, id string, record map[string]any) error {
	var bundled bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM provider_bases WHERE provider_id=?)", id).Scan(&bundled); err != nil {
		return errDimAgentAccess
	}
	if bundled || record["kind"] != "custom" {
		return errDimAgentProvider
	}
	for _, key := range dimAgentModelLists {
		if _, inline := record[key]; inline {
			return errDimAgentFormat
		}
	}
	for _, key := range dimAgentModelFields {
		if _, inline := record[key]; inline {
			return errDimAgentFormat
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT model_id,source,entry,position,0 FROM provider_models WHERE provider_id=?
		UNION ALL SELECT model_id,field,value,position,1 FROM provider_model_state WHERE provider_id=? ORDER BY 2,4,1`, id, id)
	if err != nil {
		return errDimAgentAccess
	}
	defer rows.Close()
	record["models"] = []any{}
	remaining := dimAgentLongest
	for rows.Next() {
		var model, keyName, text string
		var pos int
		var state bool
		if rows.Scan(&model, &keyName, &text, &pos, &state) != nil {
			return errDimAgentAccess
		}
		remaining -= len(text) + len(model)
		if remaining < 0 || pos < 0 || !utf8.ValidString(text) || !utf8.ValidString(model) || strings.TrimSpace(model) == "" {
			return errDimAgentProvider
		}
		value, err := format.DecodeJSON(text)
		if err != nil {
			return errDimAgentProvider
		}
		switch {
		case !state:
			key := dimAgentModelLists[keyName]
			if key == "" {
				return errDimAgentFormat
			}
			if actual, _ := field(value, "modelId"); actual != model {
				return errDimAgentProvider
			}
			entries, _ := record[key].([]any)
			record[key] = append(entries, value)
		case keyName == "disabledModelIds":
			if value != model {
				return errDimAgentProvider
			}
			disabled, _ := record[keyName].([]any)
			record[keyName] = append(disabled, model)
		case slices.Contains(dimAgentModelFields, keyName):
			values, _ := record[keyName].(map[string]any)
			if values == nil {
				values = make(map[string]any)
				record[keyName] = values
			}
			values[model] = value
		default:
			return errDimAgentFormat
		}
	}
	if rows.Err() != nil {
		return errDimAgentAccess
	}
	return nil
}

// The name indexes and bundle marker are derived caches. Invalidating the
// marker makes Dim rebuild search keys with its own naming rules on adoption.
func dimAgentClearModels(ctx context.Context, tx *sql.Tx, id string) error {
	for _, table := range []string{"provider_name_keys", "provider_names", "provider_model_state", "provider_models", "provider_bundle"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE provider_id=?", id); err != nil {
			return errDimAgentAccess
		}
	}
	return nil
}

func dimAgentSameModels(before, after map[string]any) bool {
	for _, key := range dimAgentModelLists {
		if !reflect.DeepEqual(before[key], after[key]) {
			return false
		}
	}
	for _, key := range dimAgentModelFields {
		if !reflect.DeepEqual(before[key], after[key]) {
			return false
		}
	}
	return true
}

func dimAgentWriteModels(ctx context.Context, tx *sql.Tx, id string, previous, record map[string]any) error {
	// Token rotation and port sync should leave Dim's indexes intact.
	if previous != nil && dimAgentSameModels(previous, record) {
		return nil
	}
	if err := dimAgentClearModels(ctx, tx, id); err != nil {
		return err
	}
	for source, key := range dimAgentModelLists {
		value, present := record[key]
		if !present && source != "default" {
			continue
		}
		entries, ok := value.([]any)
		if !ok {
			return errDimAgentProvider
		}
		for pos, entry := range entries {
			model, ok := field(entry, "modelId")
			if !ok || strings.TrimSpace(model) == "" {
				return errDimAgentProvider
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO provider_models(provider_id,model_id,source,position,entry)
				VALUES (?,?,?,?,?)`, id, model, source, pos, format.Encode(entry)); err != nil {
				return errDimAgentAccess
			}
		}
	}
	// Fresh settings have no user overrides. A confirmed replacement may
	// later need to restore the ones the original provider had.
	for _, key := range dimAgentModelFields {
		value, present := record[key]
		if !present {
			continue
		}
		var ids []string
		values, ok := value.(map[string]any)
		if key == "disabledModelIds" {
			items, ok := value.([]any)
			if !ok {
				return errDimAgentProvider
			}
			values = make(map[string]any)
			for _, item := range items {
				model, ok := item.(string)
				if !ok {
					return errDimAgentProvider
				}
				ids = append(ids, model)
				values[model] = model
			}
		} else if ok {
			ids = slices.Sorted(maps.Keys(values))
		} else {
			return errDimAgentProvider
		}
		for pos, model := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO provider_model_state(provider_id,model_id,field,position,value)
				VALUES (?,?,?,?,?)`, id, model, key, pos, format.Encode(values[model])); err != nil {
				return errDimAgentAccess
			}
		}
	}
	var missing bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM provider_selections s WHERE s.provider_id=? AND s.scope<>'global'
		AND NOT EXISTS(SELECT 1 FROM provider_models m WHERE m.provider_id=s.provider_id AND m.model_id=s.model_id))`, id).Scan(&missing); err != nil {
		return errDimAgentAccess
	}
	if missing {
		return errors.New("a DimAgent workspace still selects this model; switch that workspace before removing it")
	}
	return nil
}
