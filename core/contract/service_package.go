package contract

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// PackageStrategy orders the accounts of one service package. Routing reads
// only cached usage for it; see the endpoint resolver for the exact order.
type PackageStrategy string

const (
	// PackageStrategyAuto uses accounts with plenty left by soonest reset,
	// then the nearly exhausted ones by most remaining. It is the default.
	PackageStrategyAuto PackageStrategy = "auto"
	// PackageStrategyPreferred pins requests to the package's preferred
	// account while it is available and not exhausted, then fails over to the
	// remaining accounts in auto order.
	PackageStrategyPreferred PackageStrategy = "preferred"
	// PackageStrategySoonestReset uses the account whose binding window
	// resets first, so quota about to reset is spent before it expires.
	PackageStrategySoonestReset PackageStrategy = "soonest_reset"
	// PackageStrategyMostRemaining uses the account with the most left first.
	PackageStrategyMostRemaining PackageStrategy = "most_remaining"
)

func (strategy PackageStrategy) Valid() bool {
	switch strategy {
	case PackageStrategyAuto, PackageStrategyPreferred, PackageStrategySoonestReset, PackageStrategyMostRemaining:
		return true
	default:
		return false
	}
}

// ServicePackageKind tells subscription provider packages from single services.
type ServicePackageKind string

const (
	ServicePackageKindSubscription ServicePackageKind = "subscription"
	ServicePackageKindService      ServicePackageKind = "service"
)

const (
	// UnknownPlanType is the plan key of accounts whose plan is not known yet.
	UnknownPlanType = "unknown"
	// MaxPackageStrategies bounds the strategies kept in routing settings.
	MaxPackageStrategies = 256

	servicePackagePrefix      = "service:"
	subscriptionPackagePrefix = "subscription:"
)

// packageProviderNames are the provider segments of subscription package IDs.
var packageProviderNames = map[SubscriptionProvider]string{
	SubscriptionProviderOpenAICodex:   "codex",
	SubscriptionProviderClaudeCode:    "claude",
	SubscriptionProviderXAIGrok:       "grok",
	SubscriptionProviderAntigravity:   "antigravity",
	SubscriptionProviderGitHubCopilot: "copilot",
	SubscriptionProviderFactoryDroid:  "droid",
}

// ServicePackage is a group of services routing treats as one: every
// subscription account of the same provider, or one other service.
// Membership is derived on every read and never stored.
type ServicePackage struct {
	ID                 string               `json:"id"`
	Kind               ServicePackageKind   `json:"kind"`
	Provider           SubscriptionProvider `json:"provider,omitempty"`
	PlanType           string               `json:"plan_type,omitempty"`
	ServiceIDs         []ServiceID          `json:"service_ids"`
	Strategy           PackageStrategy      `json:"strategy"`
	PreferredServiceID *ServiceID           `json:"preferred_service_id,omitempty"`
}

// ServicePackageList is every package in routing order.
type ServicePackageList struct {
	Packages []ServicePackage `json:"packages"`
}

// NormalizePlanType turns a reported plan into its package key. An empty plan
// is unknown; no plan is ever guessed.
func NormalizePlanType(planType string) string {
	key := strings.ToLower(strings.TrimSpace(planType))
	if key == "" {
		return UnknownPlanType
	}
	return key
}

// ServicePackageFor names the package service belongs to, without members or
// strategy. planType is the plan the service's usage last reported, cached or
// stored. Subscription services group by provider (subscription:<provider>);
// PlanType carries the normalized plan of this member when known.
func ServicePackageFor(service Service, planType string) ServicePackage {
	if !service.Kind.IsSubscription() {
		return ServicePackage{ID: servicePackagePrefix + string(service.ID), Kind: ServicePackageKindService}
	}
	provider := service.Kind.SubscriptionProvider()
	name, ok := packageProviderNames[provider]
	if !ok {
		name = string(provider)
	}
	pkg := ServicePackage{
		ID:   subscriptionPackagePrefix + name,
		Kind: ServicePackageKindSubscription, Provider: provider,
	}
	if key := NormalizePlanType(planType); key != UnknownPlanType {
		pkg.PlanType = key
	}
	return pkg
}

// ValidServicePackageID reports whether id is a valid service package ID:
// service:<service id>, subscription:<provider>, or legacy
// subscription:<provider>:<plan key> kept for stored settings compatibility.
func ValidServicePackageID(id string) bool {
	if serviceID, ok := strings.CutPrefix(id, servicePackagePrefix); ok {
		return ServiceID(serviceID).Validate() == nil
	}
	rest, ok := strings.CutPrefix(id, subscriptionPackagePrefix)
	if !ok {
		return false
	}
	name, key, hasPlan := strings.Cut(rest, ":")
	knownProvider := false
	for _, known := range packageProviderNames {
		if name == known {
			knownProvider = true
			break
		}
	}
	if !knownProvider {
		return false
	}
	if !hasPlan {
		return true
	}
	return key != "" && key == NormalizePlanType(key) && utf8.RuneCountInString(key) <= maxUsagePlanTypeLength
}

// StrategyForPackage returns how routing orders the accounts of package id.
func (settings RoutingSettings) StrategyForPackage(id string) PackageStrategy {
	if strategy, ok := settings.PackageStrategies[id]; ok {
		return strategy
	}
	return PackageStrategyAuto
}

// PreferredServiceForPackage returns the preferred account configured for
// package id, or empty when none is configured.
func (settings RoutingSettings) PreferredServiceForPackage(id string) ServiceID {
	return settings.PackagePreferredServices[id]
}

func validatePackageStrategies(strategies map[string]PackageStrategy) error {
	if len(strategies) > MaxPackageStrategies {
		return fmt.Errorf("package_strategies must contain at most %d packages", MaxPackageStrategies)
	}
	for id, strategy := range strategies {
		if !ValidServicePackageID(id) {
			return fmt.Errorf("package_strategies key %q is not a package ID", id)
		}
		if !strategy.Valid() {
			return fmt.Errorf("package_strategies[%q] must be auto, preferred, soonest_reset or most_remaining", id)
		}
	}
	return nil
}

func validatePackagePreferredServices(preferred map[string]ServiceID) error {
	if len(preferred) > MaxPackageStrategies {
		return fmt.Errorf("package_preferred_services must contain at most %d packages", MaxPackageStrategies)
	}
	for id, serviceID := range preferred {
		if !ValidServicePackageID(id) {
			return fmt.Errorf("package_preferred_services key %q is not a package ID", id)
		}
		if err := serviceID.Validate(); err != nil {
			return fmt.Errorf("package_preferred_services[%q]: %w", id, err)
		}
	}
	return nil
}
