package accountauth

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/QuantumNous/astrlink/core/contract"
)

const (
	antigravityFallbackVersion = "2.35.2"
	antigravityManifest        = "https://antigravity-hub-auto-updater-974169037036.us-central1.run.app/manifest/latest-arm64-mac.yml"
)

type hubRelease struct {
	version, changelist string
}

// Changelists identify specific builds of the arm64 Mac Hub.
type hubChangelists map[string]string

var knownHubBuilds = hubChangelists{
	"2.23.0": "998057262",
	"2.24.0": "1000335682",
	"2.29.0": "1013060670",
	"2.32.1": "1021296516",
	"2.32.2": "1022991777",
	"2.33.0": "1023160026",
	"2.34.0": "1026637980",
	"2.35.0": "1028447422",
	"2.35.1": "1029194470",
	"2.35.2": "1029311855",
}

func (builds hubChangelists) resolve(version string) hubRelease {
	if cl := builds[version]; cl != "" {
		return hubRelease{version, cl}
	}
	highest := antigravityFallbackVersion
	for candidate, cl := range builds {
		if order, ok := contract.CompareClientVersions(candidate, highest); cl != "" && ok && order > 0 {
			highest = candidate
		}
	}
	return hubRelease{highest, builds[highest]}
}

func (release hubRelease) userAgent() string {
	return fmt.Sprintf("antigravity/hub/%s (aidev_client; os_type=darwin; arch=arm64; cl=%s)", release.version, release.changelist)
}

type hubVersionCache struct{ current atomic.Pointer[hubRelease] }

var hubVersion hubVersionCache

func (cache *hubVersionCache) release() hubRelease {
	if release := cache.current.Load(); release != nil {
		return *release
	}
	return knownHubBuilds.resolve(antigravityFallbackVersion)
}

// RunAntigravityVersionUpdater refreshes the shared Hub identity until shutdown.
func RunAntigravityVersionUpdater(ctx context.Context, client *http.Client, logf func(string, ...any)) {
	hubVersion.run(ctx, client, antigravityManifest, logf)
}

func (cache *hubVersionCache) run(ctx context.Context, client *http.Client, url string, logf func(string, ...any)) {
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := cache.refresh(ctx, client, url); err != nil && ctx.Err() == nil && logf != nil {
			logf("refresh Antigravity Hub version: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (cache *hubVersionCache) refresh(ctx context.Context, client *http.Client, url string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "electron-builder")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("manifest returned HTTP %d", resp.StatusCode)
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit {
		return fmt.Errorf("manifest exceeds %d bytes", limit)
	}
	var manifest struct {
		Version string `yaml:"version"`
	}
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	version := strings.TrimSpace(manifest.Version)
	if !contract.ValidClientVersion(version) || strings.ContainsAny(version, "+-") {
		return fmt.Errorf("invalid Hub manifest version")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	release := knownHubBuilds.resolve(version)
	cache.current.Store(&release)
	return nil
}
