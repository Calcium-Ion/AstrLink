package controlapi

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
)

const ServicePackagesPath = "/control/v1/service-packages"

// ServicePackageLister derives service packages the way routing groups
// services. Supply the same resolver used by ingress.
type ServicePackageLister interface {
	ServicePackages(context.Context) ([]contract.ServicePackage, error)
}

func (handler *Handler) servicePackagesResource(writer http.ResponseWriter, request *http.Request) {
	if handler.servicePackages == nil || handler.routingSettings == nil {
		writeError(writer, http.StatusServiceUnavailable, "service_packages_unavailable", "service packages are unavailable")
		return
	}
	rawID, item := strings.CutPrefix(request.URL.EscapedPath(), ServicePackagesPath+"/")
	switch {
	case !item && request.Method == http.MethodGet:
		packages, err := handler.servicePackages.ServicePackages(request.Context())
		if err != nil {
			handler.writeStoreError(writer, err)
			return
		}
		writeJSON(writer, http.StatusOK, contract.ServicePackageList{Packages: packages})
	case !item:
		writeMethodNotAllowed(writer, http.MethodGet)
	case request.Method == http.MethodPatch:
		handler.updateServicePackage(writer, request, rawID)
	default:
		writeMethodNotAllowed(writer, http.MethodPatch)
	}
}

// updateServicePackage stores the strategy and/or preferred account of one
// package in the routing settings. Choosing auto removes the strategy entry;
// setting preferred_service_id to null or empty removes the preferred entry.
// Saving also prunes stale entries for packages no longer formed or removed
// member service IDs.
func (handler *Handler) updateServicePackage(writer http.ResponseWriter, request *http.Request, rawID string) {
	id, err := url.PathUnescape(rawID)
	if err != nil || strings.Contains(rawID, "/") {
		writeError(writer, http.StatusNotFound, "not_found", "service package not found")
		return
	}
	if !requireMediaType(writer, request) {
		return
	}
	var patch struct {
		Strategy           json.RawMessage `json:"strategy"`
		PreferredServiceID json.RawMessage `json:"preferred_service_id"`
	}
	if !decodeControlJSON(writer, request, &patch) {
		return
	}
	hasStrategy := len(patch.Strategy) > 0
	hasPreferred := len(patch.PreferredServiceID) > 0
	if !hasStrategy && !hasPreferred {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_package_patch", "patch must set strategy or preferred_service_id")
		return
	}
	var strategy contract.PackageStrategy
	if hasStrategy {
		if isJSONNull(patch.Strategy) || strictUnmarshal(patch.Strategy, &strategy) != nil || !strategy.Valid() {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_package_strategy", "strategy must be auto, preferred, soonest_reset or most_remaining")
			return
		}
	}
	var preferredServiceID contract.ServiceID
	if hasPreferred && !isJSONNull(patch.PreferredServiceID) {
		var raw string
		if err := strictUnmarshal(patch.PreferredServiceID, &raw); err != nil {
			writeError(writer, http.StatusUnprocessableEntity, "invalid_preferred_service", "preferred_service_id must be a service ID or null")
			return
		}
		if raw != "" {
			preferredServiceID = contract.ServiceID(raw)
			if err := preferredServiceID.Validate(); err != nil {
				writeError(writer, http.StatusUnprocessableEntity, "invalid_preferred_service", "preferred_service_id must be a valid service ID")
				return
			}
		}
	}
	handler.routingSettingsMu.Lock()
	defer handler.routingSettingsMu.Unlock()
	packages, err := handler.servicePackages.ServicePackages(request.Context())
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	index := slices.IndexFunc(packages, func(pkg contract.ServicePackage) bool { return pkg.ID == id })
	if index < 0 {
		writeError(writer, http.StatusNotFound, "not_found", "service package not found")
		return
	}
	formedMembers := make(map[string]map[contract.ServiceID]bool, len(packages))
	for _, pkg := range packages {
		members := make(map[contract.ServiceID]bool, len(pkg.ServiceIDs))
		for _, memberID := range pkg.ServiceIDs {
			members[memberID] = true
		}
		formedMembers[pkg.ID] = members
	}
	if hasPreferred && preferredServiceID != "" && !formedMembers[id][preferredServiceID] {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_preferred_service", "preferred_service_id must be a member of the package")
		return
	}
	settings, err := handler.routingSettings.GetRoutingSettings(request.Context())
	if err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	strategies := maps.Clone(settings.PackageStrategies)
	maps.DeleteFunc(strategies, func(key string, _ contract.PackageStrategy) bool {
		_, exists := formedMembers[key]
		return !exists
	})
	if hasStrategy {
		if strategy == contract.PackageStrategyAuto {
			delete(strategies, id)
		} else {
			if strategies == nil {
				strategies = map[string]contract.PackageStrategy{}
			}
			strategies[id] = strategy
		}
	}
	if len(strategies) == 0 {
		strategies = nil
	}
	settings.PackageStrategies = strategies

	preferred := maps.Clone(settings.PackagePreferredServices)
	maps.DeleteFunc(preferred, func(key string, serviceID contract.ServiceID) bool {
		members, exists := formedMembers[key]
		return !exists || !members[serviceID]
	})
	if hasPreferred {
		if preferredServiceID == "" {
			delete(preferred, id)
		} else {
			if preferred == nil {
				preferred = map[string]contract.ServiceID{}
			}
			preferred[id] = preferredServiceID
		}
	}
	if len(preferred) == 0 {
		preferred = nil
	}
	settings.PackagePreferredServices = preferred

	if err := settings.Validate(); err != nil {
		writeError(writer, http.StatusUnprocessableEntity, "invalid_package_patch", err.Error())
		return
	}
	if err := handler.routingSettings.UpdateRoutingSettings(request.Context(), settings); err != nil {
		handler.writeStoreError(writer, err)
		return
	}
	pkg := packages[index]
	pkg.Strategy = settings.StrategyForPackage(pkg.ID)
	if pref := settings.PreferredServiceForPackage(pkg.ID); pref != "" {
		pkg.PreferredServiceID = &pref
	} else {
		pkg.PreferredServiceID = nil
	}
	writeJSON(writer, http.StatusOK, pkg)
}
