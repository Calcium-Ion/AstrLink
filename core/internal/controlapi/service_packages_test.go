package controlapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/core/internal/endpoint"
	"github.com/QuantumNous/astrlink/core/internal/storage"
	"github.com/QuantumNous/astrlink/core/internal/storage/sqlite"
)

// fixedUsage serves usage snapshots the way the subscription manager's cache
// does.
type fixedUsage map[contract.ServiceID]contract.SubscriptionUsage

func (usage fixedUsage) CachedUsage(id contract.ServiceID) (contract.SubscriptionUsage, bool) {
	snapshot, ok := usage[id]
	return snapshot, ok
}

func newServicePackagesHandler(t *testing.T) (*sqlite.Store, *Handler) {
	t.Helper()
	ctx := context.Background()
	store, err := openControlTestStore(t, ctx, t.TempDir()+"/astrlink.db")
	if err != nil {
		t.Fatalf("open SQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	codex := func(id contract.ServiceID) contract.Service {
		return contract.Service{
			ID: id, Name: string(id), Kind: contract.ServiceKindCodexSubscription, Enabled: true, Models: []string{},
			Capabilities: contract.DefaultOpenAICodexCapabilities(),
			Subscription: &contract.SubscriptionConnection{Provider: contract.SubscriptionProviderOpenAICodex, Status: contract.SubscriptionStatusDisconnected},
		}
	}
	plusB := codex("service_plus_b")
	plusB.Enabled = false
	// Creation order is the stored order.
	for _, service := range []contract.Service{
		{
			ID: "service_http", Name: "HTTP", Kind: contract.ServiceKindOpenAI, Enabled: true, Models: []string{"public"},
			HTTP:         &contract.HTTPConnection{BaseURL: "https://example.test", Auth: contract.ServiceAuth{Scheme: contract.AuthSchemeNone}},
			Capabilities: []contract.Capability{{Protocol: contract.ProtocolOpenAIChat, Mode: contract.CapabilityModeNative, Streaming: true}},
		},
		codex("service_plus_a"), codex("service_codex_new"), plusB,
	} {
		if _, err := store.CreateService(ctx, service, storage.CredentialMutation{}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	resolver, err := endpoint.NewStoreResolver(store)
	if err != nil {
		t.Fatal(err)
	}
	resolver.WithUsageCache(fixedUsage{
		"service_plus_a": {ServiceID: "service_plus_a", FetchedAt: now, PlanType: "Plus"},
		"service_plus_b": {ServiceID: "service_plus_b", FetchedAt: now, PlanType: "plus"},
	})
	handler, err := NewWithDependencies(contract.DefaultVersionResponse("0.1.0-test", "abc1234"), Dependencies{
		ServiceStore: store, ServicePackages: resolver, ControlToken: testControlToken,
	})
	if err != nil {
		t.Fatalf("NewWithDependencies: %v", err)
	}
	return store, handler
}

func TestServicePackagesListAndStoreStrategies(t *testing.T) {
	store, handler := newServicePackagesHandler(t)
	ctx := context.Background()
	response := controlRequest(t, handler, http.MethodGet, ServicePackagesPath, "", "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET: %d %s", response.Code, response.Body.String())
	}
	var wire struct {
		Packages []map[string]json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil || len(wire.Packages) != 2 {
		t.Fatalf("GET body = %s (%v)", response.Body.String(), err)
	}
	// Mixed/unknown plans and unset preferred_service_id are omitted from wire JSON.
	codexKeys := slices.Sorted(func(yield func(string) bool) {
		for key := range wire.Packages[1] {
			if !yield(key) {
				return
			}
		}
	})
	if want := []string{"id", "kind", "provider", "service_ids", "strategy"}; !reflect.DeepEqual(codexKeys, want) {
		t.Fatalf("codex package keys = %v, want %v", codexKeys, want)
	}
	var listed contract.ServicePackageList
	decode(t, response, &listed)
	auto, codex := contract.PackageStrategyAuto, contract.SubscriptionProviderOpenAICodex
	want := []contract.ServicePackage{
		{ID: "service:service_http", Kind: contract.ServicePackageKindService, ServiceIDs: []contract.ServiceID{"service_http"}, Strategy: auto},
		{
			ID: "subscription:codex", Kind: contract.ServicePackageKindSubscription, Provider: codex,
			ServiceIDs: []contract.ServiceID{"service_plus_a", "service_codex_new", "service_plus_b"}, Strategy: auto,
		},
	}
	if !reflect.DeepEqual(listed.Packages, want) {
		t.Fatalf("packages = %#v\nwant %#v", listed.Packages, want)
	}

	// The desktop escapes the colons; Go clients leave them as they are.
	for _, path := range []string{ServicePackagesPath + "/subscription%3Acodex", ServicePackagesPath + "/subscription:codex"} {
		response = controlRequest(t, handler, http.MethodPatch, path, "application/merge-patch+json", `{"strategy":"most_remaining"}`, "")
		if response.Code != http.StatusOK {
			t.Fatalf("PATCH %s: %d %s", path, response.Code, response.Body.String())
		}
		var updated contract.ServicePackage
		decode(t, response, &updated)
		wantUpdated := want[1]
		wantUpdated.Strategy = contract.PackageStrategyMostRemaining
		if !reflect.DeepEqual(updated, wantUpdated) {
			t.Fatalf("PATCH %s = %#v", path, updated)
		}
	}
	storedSettings := func() contract.RoutingSettings {
		t.Helper()
		settings, err := store.GetRoutingSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	if got := storedSettings().PackageStrategies; !reflect.DeepEqual(got, map[string]contract.PackageStrategy{"subscription:codex": contract.PackageStrategyMostRemaining}) {
		t.Fatalf("stored strategies = %v", got)
	}

	// Atomic combined PATCH sets strategy="preferred" and preferred_service_id in one round-trip.
	response = controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/subscription%3Acodex", "application/merge-patch+json", `{"strategy":"preferred","preferred_service_id":"service_plus_b"}`, "")
	if response.Code != http.StatusOK {
		t.Fatalf("PATCH combined preferred: %d %s", response.Code, response.Body.String())
	}
	var combined contract.ServicePackage
	decode(t, response, &combined)
	prefB := contract.ServiceID("service_plus_b")
	wantCombined := want[1]
	wantCombined.Strategy = contract.PackageStrategyPreferred
	wantCombined.PreferredServiceID = &prefB
	if !reflect.DeepEqual(combined, wantCombined) {
		t.Fatalf("PATCH combined = %#v, want %#v", combined, wantCombined)
	}

	listed = contract.ServicePackageList{}
	decode(t, controlRequest(t, handler, http.MethodGet, ServicePackagesPath, "", "", ""), &listed)
	if !reflect.DeepEqual(listed.Packages[1], wantCombined) {
		t.Fatalf("listed package = %#v, want %#v", listed.Packages[1], wantCombined)
	}

	// Patching only preferred_service_id keeps the existing strategy.
	response = controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/subscription:codex", "application/merge-patch+json", `{"preferred_service_id":"service_plus_a"}`, "")
	if response.Code != http.StatusOK {
		t.Fatalf("PATCH preferred only: %d %s", response.Code, response.Body.String())
	}
	var updatedPref contract.ServicePackage
	decode(t, response, &updatedPref)
	prefA := contract.ServiceID("service_plus_a")
	wantPrefA := wantCombined
	wantPrefA.PreferredServiceID = &prefA
	if !reflect.DeepEqual(updatedPref, wantPrefA) {
		t.Fatalf("PATCH preferred only = %#v, want %#v", updatedPref, wantPrefA)
	}

	// Routing settings keep strategies and preferred services but neither show nor take them.
	response = controlRequest(t, handler, http.MethodGet, RoutingSettingsPath, "", "", "")
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "package_strategies") || strings.Contains(response.Body.String(), "package_preferred_services") {
		t.Fatalf("GET routing settings: %d %s", response.Code, response.Body.String())
	}
	response = controlRequest(t, handler, http.MethodPatch, RoutingSettingsPath, "application/merge-patch+json", `{"max_attempts":7}`, "")
	settings := storedSettings()
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "package_strategies") || strings.Contains(response.Body.String(), "package_preferred_services") || len(settings.PackageStrategies) != 1 || len(settings.PackagePreferredServices) != 1 {
		t.Fatalf("PATCH routing settings: %d %s, strategies=%v preferred=%v", response.Code, response.Body.String(), settings.PackageStrategies, settings.PackagePreferredServices)
	}
	for _, body := range []string{`{"package_strategies":{}}`, `{"package_preferred_services":{}}`} {
		response = controlRequest(t, handler, http.MethodPatch, RoutingSettingsPath, "application/merge-patch+json", body, "")
		settings = storedSettings()
		if response.Code != http.StatusUnprocessableEntity || len(settings.PackageStrategies) != 1 || len(settings.PackagePreferredServices) != 1 {
			t.Fatalf("PATCH routing settings %s: %d %s", body, response.Code, response.Body.String())
		}
	}

	// Clearing preferred_service_id with null drops the preferred entry while keeping strategy.
	response = controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/subscription:codex", "application/merge-patch+json", `{"preferred_service_id":null}`, "")
	if response.Code != http.StatusOK {
		t.Fatalf("PATCH clear preferred null: %d %s", response.Code, response.Body.String())
	}
	var cleared contract.ServicePackage
	decode(t, response, &cleared)
	if cleared.Strategy != contract.PackageStrategyPreferred || cleared.PreferredServiceID != nil || storedSettings().PackagePreferredServices != nil {
		t.Fatalf("PATCH clear preferred null = %#v, stored=%v", cleared, storedSettings().PackagePreferredServices)
	}

	// Clearing preferred_service_id with empty string also drops the entry.
	response = controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/subscription:codex", "application/merge-patch+json", `{"preferred_service_id":"service_plus_a"}`, "")
	if response.Code != http.StatusOK {
		t.Fatalf("PATCH restore preferred: %d %s", response.Code, response.Body.String())
	}
	response = controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/subscription:codex", "application/merge-patch+json", `{"preferred_service_id":""}`, "")
	if response.Code != http.StatusOK || storedSettings().PackagePreferredServices != nil {
		t.Fatalf("PATCH clear preferred empty: %d %s, stored=%v", response.Code, response.Body.String(), storedSettings().PackagePreferredServices)
	}

	// auto is the default, so choosing it drops the strategy entry.
	response = controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/subscription:codex", "application/merge-patch+json", `{"strategy":"auto"}`, "")
	if response.Code != http.StatusOK || storedSettings().PackageStrategies != nil {
		t.Fatalf("PATCH auto: %d %s, strategies %v", response.Code, response.Body.String(), storedSettings().PackageStrategies)
	}
}

// TestServicePackageUpdatePrunesStalePackagesAndRemovedMembers checks that
// saving drops stale entries for unformed packages (including legacy 3-part
// plan keys) and removed member service IDs while keeping live packages and
// stored plans across restarts.
func TestServicePackageUpdatePrunesStalePackagesAndRemovedMembers(t *testing.T) {
	store, handler := newServicePackagesHandler(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)
	if err := store.PutSubscriptionAccount(ctx, contract.SubscriptionAccount{
		ID: "service_claude_stored", DisplayName: "Claude Max", Provider: contract.SubscriptionProviderClaudeCode,
		Status: contract.SubscriptionStatusConnected, ProviderAccountID: "acct_claude",
		CredentialRef: "local://subscription/service_claude_stored", Capabilities: contract.SubscriptionProviderClaudeCode.Capabilities(),
		TokenExpiresAt: &expires, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if wrote, err := store.ObserveSubscriptionPlan(ctx, "service_claude_stored", "acct_claude", "max_20x"); err != nil || !wrote {
		t.Fatalf("ObserveSubscriptionPlan() = %v, %v", wrote, err)
	}
	settings, err := store.GetRoutingSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.PackageStrategies = map[string]contract.PackageStrategy{
		"subscription:codex":      contract.PackageStrategyMostRemaining,
		"subscription:codex:plus": contract.PackageStrategyMostRemaining,
		"subscription:claude":     contract.PackageStrategySoonestReset,
		"subscription:grok":       contract.PackageStrategyMostRemaining,
		"service:service_gone":    contract.PackageStrategySoonestReset,
	}
	settings.PackagePreferredServices = map[string]contract.ServiceID{
		"subscription:codex":      "service_plus_a",
		"subscription:claude":     "service_removed_member",
		"subscription:codex:plus": "service_plus_a",
		"service:service_gone":    "service_gone",
	}
	if err := store.UpdateRoutingSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}

	response := controlRequest(t, handler, http.MethodPatch, ServicePackagesPath+"/service:service_http", "application/merge-patch+json", `{"strategy":"soonest_reset"}`, "")
	if response.Code != http.StatusOK {
		t.Fatalf("PATCH: %d %s", response.Code, response.Body.String())
	}
	settings, err = store.GetRoutingSettings(ctx)
	wantStrategies := map[string]contract.PackageStrategy{
		"service:service_http": contract.PackageStrategySoonestReset,
		"subscription:codex":   contract.PackageStrategyMostRemaining,
		"subscription:claude":  contract.PackageStrategySoonestReset,
	}
	wantPreferred := map[string]contract.ServiceID{
		"subscription:codex": "service_plus_a",
	}
	if err != nil || !reflect.DeepEqual(settings.PackageStrategies, wantStrategies) || !reflect.DeepEqual(settings.PackagePreferredServices, wantPreferred) {
		t.Fatalf("stored strategies=%v preferred=%v (%v), want strategies=%v preferred=%v",
			settings.PackageStrategies, settings.PackagePreferredServices, err, wantStrategies, wantPreferred)
	}
	var listed contract.ServicePackageList
	decode(t, controlRequest(t, handler, http.MethodGet, ServicePackagesPath, "", "", ""), &listed)
	index := slices.IndexFunc(listed.Packages, func(pkg contract.ServicePackage) bool { return pkg.ID == "subscription:claude" })
	if index < 0 || listed.Packages[index].PlanType != "max_20x" ||
		!reflect.DeepEqual(listed.Packages[index].ServiceIDs, []contract.ServiceID{"service_claude_stored"}) ||
		listed.Packages[index].Strategy != contract.PackageStrategySoonestReset ||
		listed.Packages[index].PreferredServiceID != nil {
		t.Fatalf("packages = %#v, want subscription:claude with stored plan and pruned preferred", listed.Packages)
	}
}

func TestServicePackagesRejectBadRequests(t *testing.T) {
	store, handler := newServicePackagesHandler(t)
	codexPkg := ServicePackagesPath + "/subscription:codex"
	for _, test := range []struct {
		method, path, contentType, body string
		code                            int
		errorCode, allow                string
	}{
		{http.MethodPatch, ServicePackagesPath + "/service:service_missing", "application/merge-patch+json", `{"strategy":"auto"}`, http.StatusNotFound, "not_found", ""},
		{http.MethodPatch, ServicePackagesPath + "/subscription:claude", "application/merge-patch+json", `{"strategy":"auto"}`, http.StatusNotFound, "not_found", ""},
		{http.MethodPatch, ServicePackagesPath + "/subscription:codex:plus", "application/merge-patch+json", `{"strategy":"auto"}`, http.StatusNotFound, "not_found", ""},
		{http.MethodPatch, ServicePackagesPath + "/service:service_http/x", "application/merge-patch+json", `{"strategy":"auto"}`, http.StatusNotFound, "not_found", ""},
		{http.MethodPatch, ServicePackagesPath + "/service:service%2Fhttp", "application/merge-patch+json", `{"strategy":"auto"}`, http.StatusNotFound, "not_found", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"strategy":"fastest"}`, http.StatusUnprocessableEntity, "invalid_package_strategy", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"strategy":null}`, http.StatusUnprocessableEntity, "invalid_package_strategy", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"strategy":123}`, http.StatusUnprocessableEntity, "invalid_package_strategy", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{}`, http.StatusUnprocessableEntity, "invalid_package_patch", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"preferred_service_id":"service_http"}`, http.StatusUnprocessableEntity, "invalid_preferred_service", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"preferred_service_id":"service_missing"}`, http.StatusUnprocessableEntity, "invalid_preferred_service", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"preferred_service_id":"Bad ID"}`, http.StatusUnprocessableEntity, "invalid_preferred_service", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"preferred_service_id":123}`, http.StatusUnprocessableEntity, "invalid_preferred_service", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"strategy":"preferred","preferred_service_id":"service_http"}`, http.StatusUnprocessableEntity, "invalid_preferred_service", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"strategy":"auto","service_ids":[]}`, http.StatusBadRequest, "invalid_json", ""},
		{http.MethodPatch, codexPkg, "application/json", `{"strategy":"auto"}`, http.StatusUnsupportedMediaType, "unsupported_media_type", ""},
		{http.MethodPost, ServicePackagesPath, "application/json", `{}`, http.StatusMethodNotAllowed, "method_not_allowed", http.MethodGet},
		{http.MethodGet, codexPkg, "", "", http.StatusMethodNotAllowed, "method_not_allowed", http.MethodPatch},
	} {
		response := controlRequest(t, handler, test.method, test.path, test.contentType, test.body, "")
		var envelope errorEnvelope
		decode(t, response, &envelope)
		if response.Code != test.code || envelope.Error.Code != test.errorCode || response.Header().Get("Allow") != test.allow {
			t.Errorf("%s %s %s: %d %+v Allow=%q, want %d %s", test.method, test.path, test.body, response.Code, envelope.Error, response.Header().Get("Allow"), test.code, test.errorCode)
		}
	}
	settings, err := store.GetRoutingSettings(context.Background())
	if err != nil || settings.PackageStrategies != nil || settings.PackagePreferredServices != nil {
		t.Fatalf("rejected requests stored strategies=%v preferred=%v (%v)", settings.PackageStrategies, settings.PackagePreferredServices, err)
	}

	// Without a resolver the surface answers 503.
	_, bare := newRouteHandler(t)
	for _, test := range []struct{ method, path, contentType, body string }{
		{http.MethodGet, ServicePackagesPath, "", ""},
		{http.MethodPatch, codexPkg, "application/merge-patch+json", `{"strategy":"auto"}`},
	} {
		response := controlRequest(t, bare, test.method, test.path, test.contentType, test.body, "")
		var envelope errorEnvelope
		decode(t, response, &envelope)
		if response.Code != http.StatusServiceUnavailable || envelope.Error.Code != "service_packages_unavailable" {
			t.Errorf("%s %s without a resolver: %d %+v", test.method, test.path, response.Code, envelope.Error)
		}
	}
}
