// Package pluginapproval renders one native review. No plugin code or web
// content is mounted here.
package pluginapproval

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/draw"
	"image/png"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/astrlink/core/contract"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// Model is an immutable projection. It never carries the held request, staging
// token or plugin configuration. A nil model means loading.
type Model struct {
	ID        string
	Locale    prefs.Locale
	ThemePref prefs.ThemePreference
	Approval  *contract.PluginApproval
	Failures  uint64
	icon      *image.RGBA
	detail    *settings
}

type settings struct {
	Key            string
	Icon           string
	NetworkPurpose string `json:"network_purpose"`
	Notice         string
	Metadata       []contract.PluginMetadataAttribute
}

func New(p *control.PendingPluginApproval, pref prefs.Preferences) *Model {
	m := &Model{Locale: pref.Locale, ThemePref: pref.Theme}
	if p == nil {
		return m
	}
	m.ID = p.ID
	var a contract.PluginApproval
	if strings.TrimSpace(p.ID) == "" || !contract.ValidPluginKey(p.Key) || json.Unmarshal(p.Approval, &a) != nil ||
		a.Plugin != p.Key || strings.TrimSpace(a.Name) == "" || a.Empty() || !validApproval(&a, p.Approval) {
		return m
	}
	if r := a.Install; r != nil {
		m.icon = embeddedIcon(r.Icon)
		r.Token, r.Icon, r.Source.Commit = "", "", ""
		if r.Source.Kind != "local" {
			r.Source.URL = ""
		}
		if r.Source.RefKind == "commit" {
			r.Source.Ref = ""
		}
	}
	m.Approval = &a
	return m
}

func (m *Model) WithSettings(data []byte) *Model {
	var d settings
	if m.Approval == nil || m.Approval.Install != nil || json.Unmarshal(data, &d) != nil || d.Key != m.Approval.Plugin {
		return m
	}
	next := *m
	next.icon = embeddedIcon(d.Icon)
	d.Icon = ""
	next.detail = &d
	return &next
}

// Only decoded pixels cross into NSGo. SVGs, remote images and malformed
// or excessively large data URLs use the text avatar instead.
func embeddedIcon(data string) *image.RGBA {
	encoded, ok := strings.CutPrefix(data, "data:image/png;base64,")
	if !ok || len(encoded) > 1<<20 {
		return nil
	}
	buf, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(buf))
	if err != nil || cfg.Width > 1024 || cfg.Height > 1024 {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(buf))
	if err != nil {
		return nil
	}
	pixels := image.NewRGBA(img.Bounds())
	draw.Draw(pixels, img.Bounds(), img, image.Point{}, draw.Src)
	return pixels
}

var repositoryName = regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

func validApproval(a *contract.PluginApproval, data []byte) bool {
	// Never truncate a requested grant, host or source and approve the hidden part.
	seen := map[string]bool{}
	for _, c := range a.AddedCapabilities {
		if strings.TrimSpace(c) == "" || len(c) > 256 || seen[c] {
			return false
		}
		seen[c] = true
	}
	for _, origins := range [][]string{a.AddedOrigins, a.Plaintext} {
		for _, s := range origins {
			if strings.TrimSpace(s) == "" || len(s) > 4096 {
				return false
			}
		}
	}
	r := a.Install
	if r == nil {
		return !a.Rollback
	}
	settings := *a
	settings.Install = nil
	if !settings.Empty() || r.Key != a.Plugin || r.Name != a.Name || strings.TrimSpace(r.Version) == "" || r.APIVersion < 1 ||
		r.Capabilities == nil || r.Hooks == nil || r.Dependencies == nil ||
		r.PluginBytes < 0 || r.ClientBytes < 0 || r.DependencyBytes < 0 {
		return false
	}
	// Empty strings in a rollback and zero byte counts are legitimate. Check
	// presence separately from contract decoding for those required fields.
	var fields struct {
		Install struct {
			Token           *string
			Expires         *string `json:"expires_at"`
			PluginBytes     *int    `json:"plugin_bytes"`
			DependencyBytes *int64  `json:"dependency_bytes"`
			Source          struct{ Repository, URL, Commit *string }
			Dependencies    []struct{ Bytes *int64 }
		}
	}
	if json.Unmarshal(data, &fields) != nil {
		return false
	}
	f := fields.Install
	if len(f.Dependencies) != len(r.Dependencies) || f.Token == nil || f.Expires == nil || f.PluginBytes == nil || f.DependencyBytes == nil ||
		f.Source.Repository == nil || f.Source.URL == nil || f.Source.Commit == nil {
		return false
	}
	if !a.Rollback && (r.Token == "" || r.ExpiresAt == "") {
		return false
	}
	for i, d := range r.Dependencies {
		if d.Name == "" || d.Version == "" || d.Bytes < 0 || f.Dependencies[i].Bytes == nil {
			return false
		}
	}
	for _, w := range r.Warnings {
		if w.Code == "" {
			return false
		}
	}
	if p := r.Replaces; p != nil && (p.Name == "" || !slices.Contains([]string{"builtin", "directory", "source", "development"}, p.Origin)) {
		return false
	}
	if c := r.Changes; c != nil && c.Client != "" && c.Client != "added" && c.Client != "removed" {
		return false
	}
	if !slices.Contains([]string{"", "extension", "task", "request", "provider"}, r.Kind) || r.Kind == "task" && r.Task == nil {
		return false
	}
	for _, capability := range r.Capabilities {
		if strings.TrimSpace(capability) == "" || len(capability) > 256 {
			return false
		}
	}
	if t := r.Task; t != nil {
		if len(t.BaseURL) > 4096 || len(strings.Join(t.AllowedHosts, ", ")) > 4096 ||
			t.Auth == "" || t.FetchMode == "" || t.Protocols == nil || t.Models == nil || t.Routes == nil {
			return false
		}
		for _, p := range t.Protocols {
			if p.Name == "" {
				return false
			}
		}
		for _, route := range t.Routes {
			if route.Method == "" || route.Path == "" || route.Type == "" {
				return false
			}
		}
	}
	s := r.Source
	switch s.Kind {
	case "github":
		return len(s.Repository)+len(s.Subdir) < 8192 && repositoryName.MatchString(s.Repository) &&
			!strings.HasSuffix(s.Repository, "/.") && !strings.HasSuffix(s.Repository, "/..") &&
			(s.RefKind == "commit" || (s.RefKind == "tag" || s.RefKind == "branch") && s.Ref != "")
	case "market":
		return s.Ref != ""
	case "local":
		return s.URL != "" && len(s.URL) <= 8192
	case "directory":
		return a.Rollback
	}
	return false
}
