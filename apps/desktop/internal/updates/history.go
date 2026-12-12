package updates

import (
	"context"
	"slices"
	"time"
)

// releaseHistory belongs to a single check. Only display data is kept here,
// so an older release can never supply an installer or change the target.
type releaseHistory struct {
	tag             string
	current, target semVersion
	preview         bool
	recent          []githubRelease
	entries         []ReleaseInfo // nil until the full list has been read
}

func newReleaseHistory(installed, tag string, releases []githubRelease, preview, mirror bool) *releaseHistory {
	current, ok := tagVersion(installed)
	target, valid := tagVersion(tag)
	if !ok || !valid || current.compare(target) >= 0 {
		return nil
	}
	// No stable release can fall between consecutive patch versions.
	if !preview && !current.prerelease() && current.major == target.major && current.minor == target.minor && target.patch-current.patch == 1 {
		return nil
	}
	h := &releaseHistory{tag: tag, current: current, target: target, preview: preview}
	switch {
	case mirror && len(releases) >= 20:
		// The mirror lists just its 20 most recent releases. Keep their
		// current notes and supplement the page from the published archive.
		for _, r := range releases {
			r.Assets = nil
			h.recent = append(h.recent, r)
		}
	case preview || mirror:
		h.entries = skippedReleases(releases, current, target, preview)
	}
	return h
}

// updateHistory runs only while viewing an available update. A network
// failure here must never fail a check, hold a download or start a backoff.
func (m *Manager) updateHistory(ctx context.Context, version string) ([]ReleaseInfo, error) {
	m.mu.Lock()
	h := m.history
	if h == nil || h.target.String() != version {
		m.mu.Unlock()
		return []ReleaseInfo{}, nil
	}
	if h.entries != nil {
		entries := h.entries
		m.mu.Unlock()
		return entries, nil
	}
	generationCtx := m.generationCtx
	mirror := m.snapshot.Preferences.OfficialMirror
	m.mu.Unlock()

	ctx, cancel := m.operationContext(ctx, generationCtx)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	l := lookup{follow: m.httpClient(m.cfg.Preferences().UseSystemProxy, true, checkTimeout), now: m.now}
	base := repository
	if mirror {
		base = downloadSite
	}
	releases, err := l.fetchReleaseList(ctx, base+"/releases/download/"+encodeComponent(h.tag)+"/"+historyAsset)
	if err != nil && ctx.Err() == nil {
		// Older releases have no history asset. The stable background
		// check stays outside the API quota even for those versions.
		switch {
		case !mirror:
			var retry int64
			releases, err = l.fetchReleases(ctx, releaseAPI, &retry)
		case len(h.recent) == 0:
			// The user switched to the mirror after the check.
			releases, err = l.fetchReleaseList(ctx, mirrorReleaseAPI)
		}
	}
	if len(h.recent) > 0 {
		releases = append(slices.Clip(h.recent), releases...)
	}
	entries := skippedReleases(releases, h.current, h.target, h.preview)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.history != h || mirror != m.snapshot.Preferences.OfficialMirror {
		return []ReleaseInfo{}, nil
	}
	if err != nil && len(entries) == 0 {
		return nil, err
	}
	h.entries = entries
	return h.entries, nil
}
