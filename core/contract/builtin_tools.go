package contract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func (settings *BuiltinTools) UnmarshalJSON(data []byte) error {
	type plain BuiltinTools
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if len(fields) != 2 || fields["web_search"] == nil || fields["image_generation"] == nil {
		return fmt.Errorf("both builtin tool configurations are required")
	}
	var value plain
	if err := decodeStrictContractJSON(data, &value); err != nil {
		return err
	}
	*settings = BuiltinTools(value)
	return nil
}

func (config *BuiltinTool) UnmarshalJSON(data []byte) error {
	type plain BuiltinTool
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields["enabled"] == nil || fields["backend"] == nil || string(fields["enabled"]) == "null" || string(fields["backend"]) == "null" {
		return fmt.Errorf("tool enabled and backend fields are required")
	}
	var value plain
	if err := decodeStrictContractJSON(data, &value); err != nil {
		return err
	}
	*config = BuiltinTool(value)
	return nil
}

// BuiltinTools configures gateway-owned execution of Responses hosted tools.
// Credentials are deliberately absent from the routing document.
type BuiltinTools struct {
	WebSearch       BuiltinTool `json:"web_search"`
	ImageGeneration BuiltinTool `json:"image_generation"`
}

// A profile is a complete service even when another one is selected.
// IDs are scoped to one tool and never depend on a label or list position.
type BuiltinToolProfile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Backend   string    `json:"backend"`
	ServiceID ServiceID `json:"service_id,omitempty"`
	Model     string    `json:"model,omitempty"`
	BaseURL   string    `json:"base_url,omitempty"`
}

func (profile BuiltinToolProfile) Tool(enabled bool) BuiltinTool {
	return BuiltinTool{Enabled: enabled, ProfileID: profile.ID, Backend: profile.Backend, ServiceID: profile.ServiceID, Model: profile.Model, BaseURL: profile.BaseURL}
}

// BuiltinTool stores either the original single backend or a selection from
// Profiles. A resolved execution or a test may carry a ProfileID on its own.
type BuiltinTool struct {
	ProfileID string               `json:"profile_id,omitempty"`
	Profiles  []BuiltinToolProfile `json:"profiles,omitempty"`
	Enabled   bool                 `json:"enabled"`
	Backend   string               `json:"backend"`
	ServiceID ServiceID            `json:"service_id,omitempty"`
	Model     string               `json:"model,omitempty"`
	BaseURL   string               `json:"base_url,omitempty"`
}

func (settings BuiltinTools) Validate() error {
	for kind, config := range map[string]BuiltinTool{"web_search": settings.WebSearch, "image_generation": settings.ImageGeneration} {
		if err := config.Validate(kind); err != nil {
			return fmt.Errorf("%s: %w", kind, err)
		}
	}
	return nil
}

func (config BuiltinTool) Validate(kind string) error {
	if !BuiltinToolKind(kind) {
		return fmt.Errorf("unknown builtin tool")
	}
	if config.ProfileID != "" {
		if err := validateResourceID("tool profile", config.ProfileID); err != nil {
			return err
		}
	}
	if config.Profiles != nil {
		if len(config.Profiles) == 0 || len(config.Profiles) > 100 || config.Backend != "" || config.ServiceID != "" || config.Model != "" || config.BaseURL != "" {
			return fmt.Errorf("expected 1 to 100 tool profiles without a second backend")
		}
		seen := make(map[string]bool, len(config.Profiles))
		for _, profile := range config.Profiles {
			if profile.ID == "" || seen[profile.ID] {
				return fmt.Errorf("missing or duplicate tool profile ID")
			}
			seen[profile.ID] = true
			if strings.TrimSpace(profile.Name) == "" || strings.ContainsAny(profile.Name, "\t\x7f") || validateBoundedText("profile name", profile.Name, 96, false) != nil {
				return fmt.Errorf("invalid tool profile name")
			}
			if err := profile.Tool(true).Validate(kind); err != nil {
				return fmt.Errorf("profile %s: %w", profile.ID, err)
			}
		}
		if !seen[config.ProfileID] {
			return fmt.Errorf("selected tool profile does not exist")
		}
		return nil
	}
	if config.Backend != "" && config.Backend != "upstream" && config.Backend != "external" && config.Backend != "service_images" && config.Backend != "service_search" {
		return fmt.Errorf("invalid backend")
	}
	if config.Backend == "service_images" && kind != "image_generation" {
		return fmt.Errorf("provider Images API is only available for image generation")
	}
	if config.Backend == "service_search" && kind != "web_search" {
		return fmt.Errorf("provider search API is only available for web search")
	}
	if config.Enabled && config.Backend == "" {
		return fmt.Errorf("backend is required")
	}
	if config.Model != "" {
		if strings.ContainsAny(config.Model, "\t\x7f") {
			return fmt.Errorf("invalid tool model")
		}
		if err := validateBoundedText("model", config.Model, 256, false); err != nil {
			return err
		}
	}
	if config.ServiceID != "" {
		if err := config.ServiceID.Validate(); err != nil {
			return err
		}
	}
	if config.BaseURL != "" {
		u, err := url.Parse(config.BaseURL)
		if err != nil || len(config.BaseURL) > 2048 || u.Hostname() == "" || u.ForceQuery || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("invalid API base URL")
		}
	}
	if config.Enabled {
		if (config.Backend == "upstream" || config.Backend == "service_search") && (config.ServiceID == "" || config.Model == "") {
			return fmt.Errorf("provider and model are required")
		}
		if config.Backend == "external" && (config.BaseURL == "" || (kind == "image_generation" && config.Model == "")) {
			return fmt.Errorf("API URL and image model are required")
		}
		if config.Backend == "service_images" && (config.ServiceID == "" || config.Model == "") {
			return fmt.Errorf("provider and image model are required")
		}
	}
	return nil
}

func BuiltinToolKind(kind string) bool { return kind == "web_search" || kind == "image_generation" }

// BuiltinImagesServiceKind reports provider kinds that generate images with
// the provider's ordinary credential: through the OpenAI Images endpoints, or
// through MiniMax's image_generation, which plan keys may also call.
func BuiltinImagesServiceKind(kind ServiceKind) bool {
	return kind == ServiceKindNewAPI || kind == ServiceKindOpenAI || kind == ServiceKindOpenAICompatible ||
		kind == ServiceKindMiniMax || kind == ServiceKindMiniMaxCoding
}

// BuiltinSearchServiceKind reports provider kinds that answer Codex's
// standalone web search, /alpha/search, with the provider's ordinary
// credential.
func BuiltinSearchServiceKind(kind ServiceKind) bool {
	return kind == ServiceKindCodexSubscription || kind == ServiceKindNewAPI
}

// BuiltinToolCredentialID keeps the original credential for an upgraded
// single service. New profiles never fall back to a different profile's key.
func BuiltinToolCredentialID(kind, profileID string) string {
	if profileID == "" || profileID == "legacy" {
		return kind
	}
	return kind + "/" + profileID
}

func ValidBuiltinToolCredentialID(id string) bool {
	kind, profile, scoped := strings.Cut(id, "/")
	return BuiltinToolKind(kind) && (!scoped || (profile != "legacy" && validateResourceID("tool profile", profile) == nil))
}

func (config BuiltinTool) Selected() BuiltinTool {
	if config.Profiles == nil {
		return config
	}
	for _, profile := range config.Profiles {
		if profile.ID == config.ProfileID {
			return profile.Tool(config.Enabled)
		}
	}
	return BuiltinTool{}
}

func (settings BuiltinTools) For(kind string) BuiltinTool {
	if kind == "web_search" {
		return settings.WebSearch.Selected()
	}
	return settings.ImageGeneration.Selected()
}
