package controlapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/secretstore"
)

const BuiltinToolsPath = "/control/v1/builtin-tools/"

type BuiltinToolTester interface {
	TestBuiltinTool(context.Context, string, contract.BuiltinTool) (map[string]any, error)
}

func (handler *Handler) builtinToolResource(writer http.ResponseWriter, request *http.Request) {
	kind, action, ok := strings.Cut(strings.TrimPrefix(request.URL.Path, BuiltinToolsPath), "/")
	if !ok || !contract.BuiltinToolKind(kind) {
		writeError(writer, 404, "not_found", "builtin tool endpoint not found")
		return
	}
	if action == "test" {
		if request.Method != http.MethodPost {
			writer.Header().Set("Allow", "POST")
			writeError(writer, 405, "method_not_allowed", "use POST")
			return
		}
		if handler.builtinToolTester == nil {
			writeError(writer, 503, "unavailable", "tool testing is unavailable")
			return
		}
		var config contract.BuiltinTool
		if !decodeControlJSON(writer, request, &config) {
			return
		}
		if err := config.Validate(kind); err != nil {
			writeError(writer, 422, "invalid_builtin_tool", err.Error())
			return
		}
		result, err := handler.builtinToolTester.TestBuiltinTool(request.Context(), kind, config.Selected())
		if err != nil {
			writeError(writer, 502, "builtin_tool_test_failed", err.Error())
			return
		}
		writeJSON(writer, 200, result)
		return
	}
	if action != "credential" {
		writeError(writer, 404, "not_found", "builtin tool endpoint not found")
		return
	}
	secrets, ok := handler.serviceStore.(secretstore.SecretStore)
	if !ok {
		writeError(writer, 503, "unavailable", "credential store is unavailable")
		return
	}
	profileID := request.URL.Query().Get("profile_id")
	id := contract.BuiltinToolCredentialID(kind, profileID)
	if !contract.ValidBuiltinToolCredentialID(id) {
		writeError(writer, 422, "invalid_builtin_tool", "invalid tool profile ID")
		return
	}
	ref := secretstore.Ref("local://builtin-tool/" + id)
	switch request.Method {
	case http.MethodGet:
		value, err := secrets.Get(request.Context(), ref)
		defer clear(value)
		if err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			writeError(writer, 500, "credential_unavailable", "could not read tool credential status")
			return
		}
		writeJSON(writer, 200, map[string]bool{"configured": err == nil})
	case http.MethodPut:
		var input struct {
			Secret string                `json:"secret"`
			Tool   *contract.BuiltinTool `json:"tool,omitempty"`
		}
		if !decodeControlJSON(writer, request, &input) {
			return
		}
		if len(input.Secret) == 0 || len(input.Secret) > 16384 || strings.ContainsAny(input.Secret, "\r\n") {
			writeError(writer, 422, "invalid_credential", "API key must contain 1 to 16384 bytes without newlines")
			return
		}
		value := []byte(input.Secret)
		defer clear(value)
		if input.Tool != nil {
			if !handler.saveToolWithKey(writer, request, kind, profileID, *input.Tool, value) {
				return
			}
		} else if err := secrets.Put(request.Context(), ref, value); err != nil {
			writeError(writer, 500, "credential_unavailable", "could not save tool credential")
			return
		}
		writeJSON(writer, 200, map[string]bool{"configured": true})
	case http.MethodDelete:
		if err := secrets.Delete(request.Context(), ref); err != nil && !errors.Is(err, secretstore.ErrNotFound) {
			writeError(writer, 500, "credential_unavailable", "could not delete tool credential")
			return
		}
		writeJSON(writer, 200, map[string]bool{"configured": false})
	default:
		writer.Header().Set("Allow", "GET, PUT, DELETE")
		writeError(writer, 405, "method_not_allowed", "use GET, PUT or DELETE")
	}
}

// A dialog save can change both a profile and its key. Keep the write-only
// key on the credential endpoint, never in a routing patch or response.
func (handler *Handler) saveToolWithKey(w http.ResponseWriter, r *http.Request, kind, profileID string, tool contract.BuiltinTool, key []byte) bool {
	store, ok := handler.routingSettings.(interface {
		UpdateRoutingSettingsWithToolKey(context.Context, contract.RoutingSettings, string, []byte) error
	})
	if !ok {
		writeError(w, 503, "unavailable", "saving tool profiles is unavailable")
		return false
	}
	if err := tool.Validate(kind); err != nil {
		writeError(w, 422, "invalid_builtin_tool", err.Error())
		return false
	}
	found := false
	for _, profile := range tool.Profiles {
		if profile.ID == profileID && profile.Backend == "external" {
			found = true
			break
		}
	}
	if !found {
		writeError(w, 422, "invalid_builtin_tool", "credential must belong to an external profile")
		return false
	}
	handler.routingSettingsMu.Lock()
	defer handler.routingSettingsMu.Unlock()
	settings, err := handler.routingSettings.GetRoutingSettings(r.Context())
	if err != nil {
		handler.writeStoreError(w, err)
		return false
	}
	if settings.BuiltinTools == nil {
		settings.BuiltinTools = &contract.BuiltinTools{WebSearch: contract.BuiltinTool{Backend: "upstream"}, ImageGeneration: contract.BuiltinTool{Backend: "upstream"}}
	}
	previous := *settings.BuiltinTools
	if kind == "web_search" {
		settings.BuiltinTools.WebSearch = tool
	} else {
		settings.BuiltinTools.ImageGeneration = tool
	}
	if !handler.toolProvidersUsable(w, r, previous, settings.BuiltinTools) {
		return false
	}
	if err := store.UpdateRoutingSettingsWithToolKey(r.Context(), settings, contract.BuiltinToolCredentialID(kind, profileID), key); err != nil {
		handler.writeStoreError(w, err)
		return false
	}
	return true
}
