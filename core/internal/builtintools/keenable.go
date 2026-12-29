package builtintools

import (
	"context"
	"fmt"
	"strings"
	"unicode"
)

const keenableHost = "api.keenable.ai"

// Use only the authenticated endpoints. The public API has a different
// attribution policy and is never a fallback for a missing key.
func (executor Executor) keenableSearch(ctx context.Context, base string, req externalSearchRequest) (Object, error) {
	if req.pageURL != "" {
		payload := Object{"urls": []string{req.pageURL}}
		if cachedSearchOnly(req.options) {
			payload["retrieval"] = Object{"max_age_hours": -1}
		}
		response, err := executor.postSearch(ctx, base, "/v1/fetch", payload)
		if err != nil {
			return nil, err
		}
		for _, raw := range Array(response["results"]) {
			page := Map(raw)
			status := String(page["status"])
			if (status != "" && status != "ok") || page["error"] != nil {
				return nil, pageReadError(String(Map(page["error"])["code"]))
			}
		}
		return response, nil
	}

	payload := Object{"query": req.query, "max_results": req.limit}
	sites, err := keenableSites(req.filters["allowed_domains"])
	if err != nil {
		return nil, err
	}
	// The site parameter accepts one domain. Multiple sites must be
	// expressed as alternatives in the query.
	if len(sites) == 1 {
		payload["site"] = sites[0]
	} else if len(sites) > 1 {
		payload["query"] = req.query + " site:" + strings.Join(sites, " OR site:")
	}
	if blocked := req.filters["blocked_domains"]; blocked != nil {
		payload["exclude_domains"] = blocked
	}
	response, err := executor.postSearch(ctx, base, "/v1/search", payload)
	if err != nil {
		return nil, err
	}
	for _, raw := range Array(response["results"]) {
		if item := Map(raw); item != nil {
			item["content"] = String(item["snippet"])
		}
	}
	return response, nil
}

func keenableSites(value any) ([]string, error) {
	var sites []string
	switch list := value.(type) {
	case nil:
		return nil, nil
	case []string:
		sites = list
	case []any:
		for _, raw := range list {
			sites = append(sites, String(raw))
		}
	default:
		return nil, fmt.Errorf("invalid allowed_domains filter")
	}
	for _, site := range sites {
		if site == "" || strings.IndexFunc(site, unicode.IsSpace) >= 0 {
			return nil, fmt.Errorf("invalid allowed_domains filter")
		}
	}
	return sites, nil
}
