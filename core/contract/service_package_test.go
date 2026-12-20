package contract

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestServicePackageForGroupsByProvider(t *testing.T) {
	claude := Service{ID: "svc_claude", Kind: ServiceKindClaudeSubscription}
	codex := Service{ID: "svc_codex", Kind: ServiceKindCodexSubscription}
	for _, test := range []struct {
		name     string
		service  Service
		planType string
		want     ServicePackage
	}{
		{"claude plan", claude, "max_20x", ServicePackage{
			ID: "subscription:claude", Kind: ServicePackageKindSubscription,
			Provider: SubscriptionProviderClaudeCode, PlanType: "max_20x",
		}},
		{"plan key is normalized", codex, "  Plus ", ServicePackage{
			ID: "subscription:codex", Kind: ServicePackageKindSubscription,
			Provider: SubscriptionProviderOpenAICodex, PlanType: "plus",
		}},
		{"unknown plan is never guessed", codex, " ", ServicePackage{
			ID: "subscription:codex", Kind: ServicePackageKindSubscription,
			Provider: SubscriptionProviderOpenAICodex,
		}},
		{"other services stand alone", Service{ID: "svc_http", Kind: ServiceKindOpenAI}, "plus", ServicePackage{
			ID: "service:svc_http", Kind: ServicePackageKindService,
		}},
	} {
		got := ServicePackageFor(test.service, test.planType)
		if got.ID != test.want.ID || got.Kind != test.want.Kind || got.Provider != test.want.Provider || got.PlanType != test.want.PlanType {
			t.Errorf("%s: ServicePackageFor() = %#v, want %#v", test.name, got, test.want)
		}
		if !ValidServicePackageID(got.ID) {
			t.Errorf("%s: ValidServicePackageID(%q) = false", test.name, got.ID)
		}
	}
	wantByKind := map[ServiceKind]string{
		ServiceKindCodexSubscription:       "subscription:codex",
		ServiceKindClaudeSubscription:      "subscription:claude",
		ServiceKindGrokSubscription:        "subscription:grok",
		ServiceKindAntigravitySubscription: "subscription:antigravity",
		ServiceKindCopilotSubscription:     "subscription:copilot",
		ServiceKindDroidSubscription:       "subscription:droid",
	}
	for kind, wantID := range wantByKind {
		id := ServicePackageFor(Service{ID: "svc_any", Kind: kind}, "pro").ID
		if id != wantID || !ValidServicePackageID(id) {
			t.Errorf("%s: package ID = %q (valid=%v), want %q", kind, id, ValidServicePackageID(id), wantID)
		}
	}
}

func TestValidServicePackageIDAcceptsProviderLegacyAndServiceShapes(t *testing.T) {
	for _, id := range []string{
		"service:svc_http",
		"subscription:codex",
		"subscription:claude",
		"subscription:grok",
		"subscription:antigravity",
		"subscription:copilot",
		"subscription:droid",
		"subscription:codex:plus",
		"subscription:claude:max_20x",
		"subscription:codex:unknown",
	} {
		if !ValidServicePackageID(id) {
			t.Errorf("ValidServicePackageID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{
		"", "plus", "service:", "service:Bad ID", "subscription:", "subscription:codex:",
		"subscription:codex:Plus", "subscription:openai_codex", "subscription:openai_codex:plus",
		"subscription:other", "subscription:other:plus",
		"subscription:codex: plus", "subscription:codex:" + strings.Repeat("p", 65),
	} {
		if ValidServicePackageID(id) {
			t.Errorf("ValidServicePackageID(%q) = true", id)
		}
	}
}

func TestStoredPlanTypeIsValidated(t *testing.T) {
	connection := SubscriptionConnection{Provider: SubscriptionProviderOpenAICodex, Status: SubscriptionStatusDisconnected}
	for _, plan := range []string{"", "plus", "Max 20x", strings.Repeat("p", 64)} {
		connection.PlanType = plan
		if err := connection.Validate("svc_codex"); err != nil {
			t.Errorf("plan %q: Validate() = %v", plan, err)
		}
	}
	for _, plan := range []string{
		strings.Repeat("p", 65), "owner@example.com", "access_token=abcdefgh12345678", "Bearer abcdefghijklmnop",
	} {
		connection.PlanType = plan
		if connection.Validate("svc_codex") == nil {
			t.Errorf("plan %q: Validate() accepted it", plan)
		}
		if ValidatePlanType(plan) == nil {
			t.Errorf("ValidatePlanType(%q) accepted it", plan)
		}
	}
	account := SubscriptionAccount{PlanType: "pro"}
	service := ServiceFromSubscriptionAccount(account)
	if service.Subscription.PlanType != "pro" {
		t.Fatalf("ServiceFromSubscriptionAccount() plan = %q", service.Subscription.PlanType)
	}
	service.Subscription.Provider = SubscriptionProviderOpenAICodex
	service.Kind = ServiceKindCodexSubscription
	if view, _ := service.SubscriptionAccountView(); view.PlanType != "pro" {
		t.Fatalf("SubscriptionAccountView() plan = %q", view.PlanType)
	}
}

func TestRoutingSettingsPackageStrategiesAndPreferred(t *testing.T) {
	settings := DefaultRoutingSettings()
	if got := settings.StrategyForPackage("subscription:codex"); got != PackageStrategyAuto {
		t.Fatalf("default strategy = %q", got)
	}
	if got := settings.PreferredServiceForPackage("subscription:codex"); got != "" {
		t.Fatalf("default preferred = %q", got)
	}
	encoded, err := json.Marshal(settings)
	if err != nil || strings.Contains(string(encoded), "package_strategies") || strings.Contains(string(encoded), "package_preferred_services") {
		t.Fatalf("default settings encode package maps: %s, %v", encoded, err)
	}
	// Both new provider-level IDs and legacy 3-part plan IDs validate cleanly
	// so persisted routing_settings from earlier versions load without error.
	settings.PackageStrategies = map[string]PackageStrategy{
		"subscription:codex":      PackageStrategyPreferred,
		"subscription:codex:plus": PackageStrategyMostRemaining,
		"service:svc_http":        PackageStrategySoonestReset,
	}
	settings.PackagePreferredServices = map[string]ServiceID{
		"subscription:codex": "svc_codex_primary",
		"service:svc_http":   "svc_http",
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := settings.StrategyForPackage("subscription:codex"); got != PackageStrategyPreferred {
		t.Fatalf("stored strategy = %q", got)
	}
	if got := settings.PreferredServiceForPackage("subscription:codex"); got != "svc_codex_primary" {
		t.Fatalf("stored preferred = %q", got)
	}
	encoded, _ = json.Marshal(settings)
	var decoded RoutingSettings
	if err := json.Unmarshal(encoded, &decoded); err != nil ||
		decoded.StrategyForPackage("service:svc_http") != PackageStrategySoonestReset ||
		decoded.StrategyForPackage("subscription:codex") != PackageStrategyPreferred ||
		decoded.PreferredServiceForPackage("subscription:codex") != "svc_codex_primary" {
		t.Fatalf("round trip = strategies:%#v preferred:%#v, %v", decoded.PackageStrategies, decoded.PackagePreferredServices, err)
	}
	for name, strategies := range map[string]map[string]PackageStrategy{
		"bad key":   {"codex:plus": PackageStrategyAuto},
		"bad value": {"subscription:codex": "fastest"},
	} {
		invalid := DefaultRoutingSettings()
		invalid.PackageStrategies = strategies
		if invalid.Validate() == nil {
			t.Errorf("%s: Validate() accepted %v", name, strategies)
		}
	}
	tooMany := make(map[string]PackageStrategy, MaxPackageStrategies+1)
	for index := range MaxPackageStrategies + 1 {
		tooMany[fmt.Sprintf("service:svc_%03d", index)] = PackageStrategyAuto
	}
	invalidStrategies := DefaultRoutingSettings()
	invalidStrategies.PackageStrategies = tooMany
	if invalidStrategies.Validate() == nil {
		t.Fatalf("Validate() accepted %d strategies", len(tooMany))
	}

	for name, preferred := range map[string]map[string]ServiceID{
		"bad key":          {"codex": "svc_a"},
		"empty service id": {"subscription:codex": ""},
		"bad service id":   {"subscription:codex": "Bad ID"},
	} {
		invalid := DefaultRoutingSettings()
		invalid.PackagePreferredServices = preferred
		if invalid.Validate() == nil {
			t.Errorf("preferred %s: Validate() accepted %v", name, preferred)
		}
	}
	tooManyPreferred := make(map[string]ServiceID, MaxPackageStrategies+1)
	for index := range MaxPackageStrategies + 1 {
		id := ServiceID(fmt.Sprintf("svc_%03d", index))
		tooManyPreferred["service:"+string(id)] = id
	}
	invalidPreferred := DefaultRoutingSettings()
	invalidPreferred.PackagePreferredServices = tooManyPreferred
	if invalidPreferred.Validate() == nil {
		t.Fatalf("Validate() accepted %d preferred services", len(tooManyPreferred))
	}
}
