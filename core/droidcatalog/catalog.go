// Package droidcatalog shares Factory's model routes with the desktop.
// models.json follows @factory/cli 1.42.0's registry and the default routes
// observed in offline droid exec requests with model feature flags enabled.
// It excludes Google generateContent models and the CLI's auto routers.
// Deprecated, CLI-hidden and preview IDs retain routes for saved configs.
// GPT-5.6 Sol Fast is listed by both exec --help and docs.factory.com/models
// despite the registry's unreleased flag.
package droidcatalog

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Model describes the default wire and provider, independent of account access.
// ID is empty for a compatibility fallback. Never replace the caller's model ID.
type Model struct {
	ID            string `json:"id"`
	Protocol      string `json:"protocol"`
	APIProvider   string `json:"api_provider"`
	EUAPIProvider string `json:"eu_api_provider,omitempty"`
	Discoverable  bool   `json:"discoverable"`
	Deprecated    bool   `json:"deprecated,omitempty"`
}

//go:embed models.json
var manifest []byte

var catalog struct {
	Models    []Model `json:"models"`
	Fallbacks []struct {
		Pattern string `json:"pattern"`
		Model
		match *regexp.Regexp
	} `json:"fallbacks"`
	Default Model `json:"default"`
}

var byID = map[string]Model{}
var discoverable []string

func init() {
	if err := json.Unmarshal(manifest, &catalog); err != nil {
		panic(err)
	}
	for _, model := range catalog.Models {
		byID[model.ID] = model
		if model.Discoverable {
			discoverable = append(discoverable, model.ID)
		}
	}
	slices.Sort(discoverable)
	for i := range catalog.Fallbacks {
		rule := &catalog.Fallbacks[i]
		rule.match = regexp.MustCompile(rule.Pattern)
	}
}

// DiscoverableIDs returns a fresh, sorted list for the model picker.
func DiscoverableIDs() []string { return slices.Clone(discoverable) }

// Resolve checks exact IDs before applying the ordered rules for manual models.
func Resolve(id string) Model {
	id = strings.ToLower(strings.TrimSpace(id))
	if model, ok := byID[id]; ok {
		return model
	}
	for _, rule := range catalog.Fallbacks {
		if rule.match.MatchString(id) {
			return rule.Model
		}
	}
	return catalog.Default
}
