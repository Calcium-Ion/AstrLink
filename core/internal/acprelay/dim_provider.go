package acprelay

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"
	_ "modernc.org/sqlite"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Rust Dim advertises temporary routes on default local ACP connections.
// A remote daemon or --model-config can have entirely different credentials.
func (env clientEnv) dimClient(cmd *exec.Cmd, gateway string) *dimClient {
	if len(cmd.Args) < 2 {
		return nil
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(cmd.Path)), ".exe")
	args := cmd.Args[1:]
	if name == "node" && len(args) == 2 && filepath.Base(args[0]) == "dimcode.mjs" {
		name, args = "dim", args[1:]
	}
	if !slices.Contains(dimCommands, name) ||
		len(args) != 1 || args[0] != "acp" {
		return nil
	}
	return &dimClient{gateway: gateway, home: env.home(), root: env["DIMCODE_HOME"]}
}

func (d *dimClient) databasePath(version string) string {
	root := d.root
	if root == "" {
		sub := ".dimcode"
		switch {
		case strings.Contains(version, "-alpha."):
			sub = ".dimcode-alpha"
		case strings.Contains(version, "-nightly."):
			sub = ".dimcode-nightly"
		}
		root = filepath.Join(d.home, sub)
	}
	if !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, "rust", "dimcode.sqlite")
}

type dimProvider struct {
	ProviderID string
	Current    struct{ APIType, BaseURL string }
}

type dimRoute struct {
	ProviderID string            `json:"providerId"`
	APIType    string            `json:"apiType"`
	BaseURL    string            `json:"baseUrl"`
	Headers    map[string]string `json:"headers"`
}

type dimSelection struct {
	ProviderID, ModelID string
	Metadata            struct {
		ScopedRouteProvider string
		Startup             struct {
			Connection struct {
				BaseURL     string
				HeaderNames []string
			}
		}
	}
}

type dimRecord struct {
	DriverKind, BaseURL, CredentialAuthority, Credential string
	Enabled                                              bool
	Auth                                                 struct{ Type, HeaderName, Prefix string }
	Headers                                              map[string]string
	Network                                              map[string]any
}

// providers/list deliberately omits auth and custom headers. providers/set
// replaces them, so only use the exact saved connection for this session.
// Read just the adopted settings, never message text or model call history.
func (d *dimClient) route(ctx context.Context, session string, providers []dimProvider, recoverExpired bool) (dimRoute, string) {
	var none dimRoute
	info, err := os.Stat(d.path)
	if err != nil || !info.Mode().IsRegular() {
		return none, ""
	}
	db, err := sql.Open("sqlite", moduleURL(d.path)+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(150)")
	if err != nil {
		return none, ""
	}
	defer db.Close()
	var settings []byte
	err = db.QueryRowContext(ctx, `SELECT json_extract(body, '$.record.event.data.settings')
		FROM timeline_events WHERE session_id=? AND branch_id='main' AND kind='context/configured'
		ORDER BY sequence DESC LIMIT 1`, session).Scan(&settings)
	var sel dimSelection
	if err != nil || json.Unmarshal(settings, &sel) != nil || sel.ModelID == "" {
		return none, ""
	}
	id := sel.ProviderID
	conn := sel.Metadata.Startup.Connection
	if scoped := sel.Metadata.ScopedRouteProvider; scoped != "" {
		id = scoped
	}
	if recoverExpired && (sel.Metadata.ScopedRouteProvider == "" || conn.BaseURL == "") {
		return none, ""
	}
	var route dimRoute
	for _, p := range providers {
		if p.ProviderID != id || id == "" {
			continue
		}
		if route.ProviderID != "" || !gatewayOrigin(p.Current.BaseURL, d.gateway) || conn.BaseURL != "" && conn.BaseURL != p.Current.BaseURL {
			return none, ""
		}
		route = dimRoute{ProviderID: id, APIType: p.Current.APIType, BaseURL: p.Current.BaseURL}
	}
	if route.ProviderID == "" {
		return none, ""
	}
	var raw []byte
	err = db.QueryRowContext(ctx, `SELECT record FROM providers WHERE provider_id=? AND length(record)<=1048576
		AND rtrim(json_extract(record,'$.baseUrl'),'/')=?
		AND EXISTS (SELECT 1 FROM provider_models m WHERE m.provider_id=providers.provider_id AND m.model_id=?)`,
		id, strings.TrimRight(route.BaseURL, "/"), sel.ModelID).Scan(&raw)
	var rec dimRecord
	if err != nil || json.Unmarshal(raw, &rec) != nil || !rec.apply(&route) {
		return none, ""
	}
	if recoverExpired && !route.canRestore(conn.HeaderNames) {
		return none, ""
	}
	return route, sel.ModelID
}

// A fork takes an untagged snapshot. Do not replace an editor's custom
// connection with saved credentials if its header set is different.
func (route dimRoute) canRestore(names []string) bool {
	tagged := slices.Contains(names, strings.ToLower(contract.ACPCallIDHeader)) &&
		slices.Contains(names, strings.ToLower(contract.ACPCallProofHeader))
	expected := len(route.Headers)
	if tagged {
		expected += 2
	}
	if len(names) != expected {
		return false
	}
	for k := range route.Headers {
		if !slices.Contains(names, strings.ToLower(k)) {
			return false
		}
	}
	return true
}

func (rec dimRecord) apply(route *dimRoute) bool {
	protocol := map[string]string{"openai-compatible": "openai", "custom": "openai", "openai-responses": "openai-responses", "anthropic": "anthropic"}[rec.DriverKind]
	if !rec.Enabled || protocol == "" || protocol != route.APIType || len(rec.Network) > 0 ||
		rec.CredentialAuthority != "" && rec.CredentialAuthority != "static" ||
		strings.TrimRight(rec.BaseURL, "/") != strings.TrimRight(route.BaseURL, "/") {
		return false
	}
	route.Headers = make(map[string]string)
	add := func(key, value string) bool {
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) ||
			strings.HasPrefix(strings.ToLower(key), "x-astrlink-") {
			return false
		}
		key = http.CanonicalHeaderKey(key)
		if _, exists := route.Headers[key]; exists {
			return false
		}
		route.Headers[key] = value
		return true
	}
	for k, v := range rec.Headers {
		if !add(k, v) {
			return false
		}
	}
	switch rec.Auth.Type {
	case "bearer":
		return rec.Credential != "" && add("Authorization", "Bearer "+rec.Credential)
	case "api_key":
		return rec.Credential != "" && add(rec.Auth.HeaderName, rec.Auth.Prefix+rec.Credential)
	case "anonymous":
		return rec.Credential == ""
	}
	return false
}
