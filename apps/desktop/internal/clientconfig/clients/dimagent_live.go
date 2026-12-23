package clients

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/QuantumNous/astrlink/desktop/internal/clientconfig/format"
)

// provider.create adds defaults and marks explicitly supplied token limits.
// Only elide the exact generated values when comparing against setup records.
func dimAgentNormalize(record map[string]any) {
	for key, value := range map[string]any{"credentialAuthority": "static", "network": map[string]any{}, "remoteModels": false, "definitionFingerprint": nil} {
		if reflect.DeepEqual(record[key], value) {
			delete(record, key)
		}
	}
	models, _ := record["models"].([]any)
	declared := map[string]any{"capabilityOverrideFields": []any{"contextWindow", "maxOutputTokens"}}
	for _, entry := range models {
		model, _ := entry.(map[string]any)
		if reflect.DeepEqual(model["metadata"], declared) {
			delete(model, "metadata")
		}
	}
}

// Management RPCs redact credentials. Read the same complete snapshot as
// preview in a short read-only transaction, then release it before any RPC.
type dimAgentLiveState struct {
	doc              map[string]any
	schema           dimAgentSchema
	versions         map[string]int64
	pinned           map[string]bool
	selectionVersion int64
}

func (d *dimAgentDaemon) inspect(expected map[string]any) (*dimAgentLiveState, error) {
	ctx := context.Background()
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, errDimAgentAccess
	}
	defer tx.Rollback()
	schema, err := dimAgentSchemaOf(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !schema.splitModels {
		return nil, errDimAgentFormat
	}
	doc, err := dimAgentSnapshot(ctx, tx, schema)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(doc, expected) {
		return nil, errDimAgentChanged
	}
	s := &dimAgentLiveState{doc: doc, schema: schema, versions: map[string]int64{}, pinned: map[string]bool{}}
	for key := range dimAgentProviders(doc) {
		var ver int64
		var pinned bool
		err = tx.QueryRowContext(ctx, `SELECT version,EXISTS(SELECT 1 FROM provider_selections WHERE provider_id=?1 AND scope<>'global')
			FROM providers WHERE provider_id=?1`, schema.providerID(key)).Scan(&ver, &pinned)
		if err != nil {
			return nil, errDimAgentAccess
		}
		s.versions[key] = ver
		s.pinned[key] = pinned
	}
	if doc["selection"] != nil && tx.QueryRowContext(ctx, "SELECT version FROM provider_selections WHERE scope='global'").Scan(&s.selectionVersion) != nil {
		return nil, errDimAgentAccess
	}
	return s, nil
}

func (d *dimAgentDaemon) checkSelection(s *dimAgentLiveState) error {
	var result struct {
		Selection *struct {
			Provider string `json:"provider_id"`
			Model    string `json:"model_id"`
			Version  int64
		}
	}
	if err := d.call("provider.selection", struct{}{}, &result); err != nil {
		return err
	}
	key, _ := field(s.doc["selection"], "providerId")
	model, _ := field(s.doc["selection"], "modelId")
	if result.Selection == nil {
		if s.selectionVersion == 0 {
			return nil
		}
	} else if result.Selection.Version == s.selectionVersion && result.Selection.Provider == s.schema.providerID(key) && result.Selection.Model == model {
		return nil
	}
	return errDimAgentChanged
}

// Reject changes that cannot be reversed using the same API. A provider
// with local model tweaks or workspace bindings must never be dropped.
func dimAgentCreatable(route dimAgentRoute, record map[string]any) bool {
	if record == nil {
		return true
	}
	if record["kind"] != "custom" || record["driverKind"] != route.driver || record["enabled"] != true {
		return false
	}
	for key := range record {
		switch key {
		case "kind", "enabled", "displayName", "driverKind", "baseUrl", "auth", "headers", "credential", "models":
		default:
			return false
		}
	}
	secret, ok := record["credential"].(string)
	models, listed := record["models"].([]any)
	return ok && secret != "" && listed && len(models) > 0
}

func (d *dimAgentDaemon) create(s *dimAgentLiveState, route dimAgentRoute, provider map[string]any) error {
	connection := map[string]any{"driverKind": provider["driverKind"], "baseUrl": provider["baseUrl"], "auth": provider["auth"], "headers": provider["headers"],
		"credential": map[string]any{"action": "set", "value": provider["credential"]}}
	params := map[string]any{"providerId": route.uuid, "displayName": provider["displayName"], "connection": connection,
		"enabled": provider["enabled"], "models": provider["models"]}
	// format.Number must stay a number on the wire.
	var result struct {
		ProviderID string
		Version    int64
	}
	if err := d.call("provider.create", json.RawMessage(format.Encode(params)), &result); err != nil {
		return err
	}
	if result.ProviderID != route.uuid || result.Version != 1 {
		return errDimAgentDaemon
	}
	if dimAgentProviders(s.doc) == nil {
		s.doc["providers"] = map[string]any{}
	}
	dimAgentProviders(s.doc)[route.id] = provider
	s.versions[route.id] = result.Version
	s.schema.ids[route.id] = route.uuid
	return nil
}

func (d *dimAgentDaemon) remove(s *dimAgentLiveState, route dimAgentRoute) error {
	// provider.delete also removes workspace selections. Recheck just before
	// issuing it, including the version captured before the first change.
	current, err := d.inspect(s.doc)
	if err != nil {
		return err
	}
	id := s.schema.providerID(route.id)
	if current.pinned[route.id] || current.schema.providerID(route.id) != id || current.versions[route.id] != s.versions[route.id] || current.selectionVersion != s.selectionVersion {
		return errDimAgentChanged
	}
	if err := d.call("provider.delete", map[string]any{"providerId": id, "expectedVersion": s.versions[route.id]}, nil); err != nil {
		return err
	}
	providers := dimAgentProviders(s.doc)
	delete(providers, route.id)
	if len(providers) == 0 {
		delete(s.doc, "providers")
	}
	delete(s.versions, route.id)
	delete(s.schema.ids, route.id)
	if key, _ := field(s.doc["selection"], "providerId"); key == route.id {
		delete(s.doc, "selection")
		s.selectionVersion = 0
	}
	return nil
}

func (d *dimAgentDaemon) selectModel(s *dimAgentLiveState, selection any) error {
	if reflect.DeepEqual(s.doc["selection"], selection) {
		return nil
	}
	key, _ := field(selection, "providerId")
	model, _ := field(selection, "modelId")
	if key == "" || model == "" {
		return errDimAgentLiveChange
	}
	id := s.schema.providerID(key)
	params := map[string]any{"providerId": id, "modelId": model}
	if s.selectionVersion != 0 {
		params["expectedVersion"] = s.selectionVersion
	}
	if err := d.call("provider.select", params, nil); err != nil {
		return err
	}
	s.doc["selection"] = selection
	s.selectionVersion++
	return nil
}

func (d *dimAgentDaemon) apply(s *dimAgentLiveState, goal map[string]any) error {
	var added, changed, removed []dimAgentRoute
	desired := dimAgentProviders(goal)
	for _, route := range dimAgentRoutes {
		before, _ := dimAgentProviders(s.doc)[route.id].(map[string]any)
		after, _ := desired[route.id].(map[string]any)
		if reflect.DeepEqual(before, after) {
			continue
		}
		if s.pinned[route.id] {
			return errors.New("a DimAgent workspace is using this provider; switch that workspace before replacing it")
		}
		if !dimAgentCreatable(route, before) || !dimAgentCreatable(route, after) {
			return errors.New("DimAgent cannot restore these custom settings live; use offline setup to preserve them")
		}
		switch {
		case before == nil:
			added = append(added, route)
		case after == nil:
			removed = append(removed, route)
		default:
			changed = append(changed, route)
		}
	}
	// provider.update refreshes /models and replaces the explicitly selected
	// list. Install the complete custom definition instead, keeping its UUID.
	for _, route := range added {
		if err := d.create(s, route, desired[route.id].(map[string]any)); err != nil {
			return err
		}
	}
	for _, route := range changed {
		if err := d.remove(s, route); err != nil {
			return err
		}
		if err := d.create(s, route, desired[route.id].(map[string]any)); err != nil {
			return err
		}
	}
	for _, route := range removed {
		if err := d.remove(s, route); err != nil {
			return err
		}
	}
	if err := d.selectModel(s, goal["selection"]); err != nil {
		return err
	}
	current, err := d.inspect(goal)
	if err != nil {
		return err
	}
	return d.checkSelection(current)
}

// The daemon has no batch transaction. Undo only acknowledged operations
// whose results still match, never retry a lost reply or bypass the daemon.
func (d *dimAgentDaemon) write(before, after map[string]any) error {
	s, err := d.inspect(before)
	if err != nil {
		return err
	}
	if err = d.checkSelection(s); err != nil {
		return err
	}
	err = d.apply(s, after)
	if err == nil {
		return nil
	}
	if errors.Is(err, errDimAgentDaemon) {
		return errDimAgentPartial
	}
	if !reflect.DeepEqual(s.doc, before) {
		current, readErr := d.inspect(s.doc)
		if readErr != nil || current.selectionVersion != s.selectionVersion || !reflect.DeepEqual(current.versions, s.versions) || d.apply(current, before) != nil {
			return errDimAgentPartial
		}
	}
	return err
}
