package updates

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
)

// IsBusy distinguishes admission contention from an unsupported installation.
func IsBusy(err error) bool { return errors.Is(err, errBusy) }

// LastResult reads the local startup verifier's durable receipt.
func (m *Manager) LastResult() (*UpdateResult, error) {
	data, err := os.ReadFile(m.statePath(resultFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r UpdateResult
	if json.Unmarshal(data, &r) != nil || r.OperationID == "" || r.FinishedAt.IsZero() {
		return nil, errors.New("invalid update receipt")
	}
	return &r, nil
}

// ResolveRemote uses only the host's official release sources. No peer URL,
// key, manifest or installer option crosses the management boundary.
func (m *Manager) ResolveRemote(ctx context.Context, channel string) (string, error) {
	return m.ResolveRemoteVersion(ctx, channel, "")
}

// ResolveRemoteVersion validates the exact public release and platform manifest
// using the same local sources as admission. An empty version selects latest.
func (m *Manager) ResolveRemoteVersion(ctx context.Context, channel, exact string) (string, error) {
	if exact != "" {
		v, ok := tagVersion(exact)
		current, known := tagVersion(m.cfg.CurrentVersion)
		if !ok || !known || v.compare(current) < 0 || normalizedVersion(exact) != v.String() {
			return "", failure("target", "Unsupported remote target")
		}
		exact = v.String()
	}
	if channel != string(prefs.ChannelStable) && channel != string(prefs.ChannelPreview) {
		return "", failure("channel", "Unknown release channel")
	}
	r, err := m.remoteRelease(ctx, channel == string(prefs.ChannelPreview), exact)
	if err != nil {
		return "", err
	}
	return normalizedVersion(r.TagName), nil
}

func (m *Manager) remoteRelease(ctx context.Context, preview bool, exact string) (*githubRelease, error) {
	m.mu.Lock()
	limited := m.retryAfter.After(m.now())
	m.mu.Unlock()
	if limited {
		return nil, errBusy
	}
	values := m.cfg.Preferences()
	mirror := values.Updates.OfficialMirror
	look := lookup{follow: m.httpClient(values.UseSystemProxy, true, checkTimeout), direct: m.httpClient(values.UseSystemProxy, false, checkTimeout), now: m.now, manifestName: m.manifestName()}
	var retry int64
	var releases []githubRelease
	var err error
	switch {
	case mirror:
		releases, err = look.fetchReleaseList(ctx, mirrorReleaseAPI)
	case preview || exact != "":
		releases, err = look.fetchReleases(ctx, releaseAPI, &retry)
	default:
		releases, err = look.fetchLatest(ctx, latestDownload+m.manifestName(), &retry)
	}
	if err != nil {
		return nil, err
	}
	var r *githubRelease
	if exact == "" {
		r = selectRelease(releases, preview)
	} else {
		for i := range releases {
			candidate := &releases[i]
			if _, ok := candidate.channelVersion(true); ok && normalizedVersion(candidate.TagName) == exact {
				r = candidate
				break
			}
		}
	}
	if r == nil {
		return nil, failure("target", "No matching public release")
	}
	version, _ := tagVersion(r.TagName)
	body, update, err := m.releaseManifest(ctx, look, r, version, mirror)
	if err != nil {
		return nil, err
	}
	if update.Version != normalizedVersion(r.TagName) || version.String() != update.Version {
		return nil, failure("target", "Release version mismatch")
	}
	r.manifest = body
	return r, nil
}

// BeginRemoteVersion reserves the P0 slot synchronously. The caller must
// run the returned job once. Download, signature verification, drain,
// installation and startup checks use the same path as local updates.
func (c *Coordinator) BeginRemoteVersion(ctx context.Context, id, target string) (func() (OperationStatus, error), error) {
	v, ok := tagVersion(target)
	current, valid := tagVersion(c.manager.cfg.CurrentVersion)
	if id == "" || !ok || !valid || v.compare(current) < 0 || normalizedVersion(target) != v.String() || c.Plan().Mode != Unattended {
		return nil, failure("target", "Unsupported remote target")
	}
	op, err := c.begin(ctx, SourceRemote, id)
	if err != nil {
		return nil, err
	}
	exact, err := c.manager.remoteRelease(op.ctx, true, v.String())
	if err != nil {
		c.complete(op, "failed", "target")
		return nil, err
	}
	return func() (OperationStatus, error) { return c.runClaimed(op, SourceRemote, false, exact) }, nil
}
