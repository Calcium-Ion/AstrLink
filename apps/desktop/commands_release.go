package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/netproxy"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/updates"
)

// registerReleaseCommands binds the services of app and privacy model
// updates (src/native-host/commands-release.ts).
func registerReleaseCommands(router bridge.Router, h *host.Host, hasUnsavedEdits func() bool) (<-chan *updates.Manager, error) {
	models := &updates.ModelUpdates{
		Source: updates.CoreModels{Privacy: control.Privacy{API: &control.API{Caller: h}}},
		Ready:  func() bool { return coreReady(h) },
		Publish: func(update *updates.PrivacyModelUpdate) {
			if main := h.MainWindow(); main != nil {
				if err := host.PrivacyModelUpdate.Emit(main, update); err != nil {
					log.Printf("astrlink: unable to publish the privacy model update: %v", err)
				}
			}
		},
		Announce: func(update updates.PrivacyModelUpdate) {
			if mainWindowAttended(h) {
				return
			}
			locale := h.PreferencesStore().Values().Locale
			key := "safety.modelUpdate." + string(update.Phase)
			showNotification(prefs.T(locale, key+".title"),
				prefs.T(locale, key+".notification", "name", update.Name, "version", update.Version))
		},
	}
	h.OnPrivacyPolicyChanged(models.Wake)
	h.OnPrivacyReleasesRead(models.Recheck)
	release := updates.NewRelease(models)
	verified := make(chan *updates.Manager, 1)
	h.BeforeCoreAutoStart(func(ctx context.Context) bool {
		app := newAppUpdates(h, hasUnsavedEdits)
		handled := verifyBeforeCoreAutoStart(ctx, release, app, updateHealth{h.CoreManager()})
		verified <- app
		return handled
	})
	h.OnStarted(func() {
		go updates.CleanLegacyLeftovers()
		go models.Run(shell.Context())
	})
	return verified, router.Bind(release)
}

func verifyBeforeCoreAutoStart(ctx context.Context, release *updates.Release, app *updates.Manager, health updates.StartupHealth) bool {
	result, err := app.VerifyPendingUpdate(ctx, health)
	updates.Attach(release, app)
	if err != nil {
		log.Printf("astrlink: unable to verify pending update: %v", err)
		return true
	}
	if result != nil && result.Status != "succeeded" {
		log.Printf("astrlink: update %s %s: %s", result.OperationID, result.Status, result.Reason)
		return true
	}
	go app.Run(ctx)
	return result != nil
}

// newAppUpdates builds the app updater once the host has its preferences
// and Core.
func newAppUpdates(h *host.Host, hasUnsavedEdits func() bool) *updates.Manager {
	cache, err := shell.CacheDir()
	if err != nil {
		log.Printf("astrlink: unable to resolve the cache directory: %v", err)
	}
	cfg := appUpdateConfig(h, buildinfo.Current(), cache, updates.PublicKey())
	cfg.HasUnsavedEdits = hasUnsavedEdits
	cfg.LockEditors = shell.LockUpdateEditors
	return updates.NewManager(cfg)
}

func appUpdateConfig(h *host.Host, profile buildinfo.Profile, cache, publicKey string) updates.Config {
	store := h.PreferencesStore()
	cfg := updates.Config{
		StateDir: h.Directories().Config,
		Drain:    control.Drain{Caller: h},
		CoreStopped: func() bool {
			view, _ := h.CoreManager().View()
			return view.Phase == core.PhaseStopped
		},
		CurrentVersion:   profile.Version,
		Platform:         host.PlatformName(),
		Arch:             updates.Arch(),
		Target:           updates.Target(),
		Development:      profile.Development,
		InstallSupported: updates.InstallSupported(),
		PublicKey:        publicKey,
		CacheDir:         filepath.Join(cache, "updates"),
		Publish: func(snapshot updates.UpdateSnapshot) {
			if main := h.MainWindow(); main != nil {
				if err := host.AppUpdateStatus.Emit(main, snapshot); err != nil {
					log.Printf("astrlink: unable to publish update state: %v", err)
				}
			}
		},
		Announce: func(kind, version string) {
			if store == nil || (mainWindowAttended(h) && !(kind == "error" && version == profile.Version)) {
				return
			}
			locale := store.Values().Locale
			showNotification(prefs.T(locale, "about.phase."+kind),
				prefs.T(locale, "about."+kind+"Notification", "version", version))
		},
		Core:             h.CoreManager(),
		Updater:          updates.ArchiveUpdater{},
		Quit:             shell.Quit,
		Relaunch:         shell.Relaunch,
		RelaunchAppImage: shell.RelaunchAppImage,
		Transport: func(useSystemProxy bool) http.RoundTripper {
			transport := netproxy.Transport().Clone()
			if !useSystemProxy {
				transport.Proxy = nil
			}
			return transport
		},
	}
	if store != nil {
		cfg.Preferences = store.Values
		cfg.SaveUpdates = store.ReplaceUpdates
	}
	return cfg
}

// The manager only publishes PhaseReady after the health, version and
// capabilities handshake. Reuse its notification channel and startup timeout.
type updateHealth struct {
	manager interface {
		control.Caller
		Start() error
		View() (core.View, <-chan struct{})
	}
}

func (u updateHealth) StartAndHandshake(ctx context.Context) (updates.CoreIdentity, error) {
	var empty updates.CoreIdentity
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if view, _ := u.manager.View(); view.Phase == core.PhaseStopped {
		if err := u.manager.Start(); err != nil {
			return empty, err
		}
	}
	for {
		view, changed := u.manager.View()
		switch view.Phase {
		case core.PhaseReady:
			if view.CoreVersion == nil {
				return empty, errors.New("missing Core version")
			}
			return updates.CoreIdentity{Version: *view.CoreVersion, Generation: view.Generation}, nil
		case core.PhaseSpawning, core.PhaseWaitingForReady, core.PhaseHandshaking:
			select {
			case <-changed:
			case <-ctx.Done():
				return empty, ctx.Err()
			}
		default:
			if view.LastError != nil {
				return empty, errors.New(*view.LastError)
			}
			return empty, fmt.Errorf("Core entered %s during update verification", view.Phase)
		}
	}
}

func (u updateHealth) CheckStorage(ctx context.Context, identity updates.CoreIdentity) error {
	sameCore := func() bool {
		view, _ := u.manager.View()
		return view.Phase == core.PhaseReady && view.Generation == identity.Generation && view.CoreVersion != nil && *view.CoreVersion == identity.Version
	}
	if !sameCore() {
		return errors.New("Core changed before storage check")
	}
	audit := control.Audit{API: &control.API{Caller: u.manager}}
	body, err := audit.LocalDataStatus(ctx)
	if err != nil {
		return err
	}
	if !sameCore() {
		return errors.New("Core changed during storage check")
	}
	var health struct {
		Credentials *int  `json:"unreadable_credentials"`
		Tokens      *int  `json:"unreadable_access_tokens"`
		MissingKey  *bool `json:"audit_key_missing"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		return err
	}
	if health.Credentials == nil || health.Tokens == nil || health.MissingKey == nil {
		return errors.New("incomplete Core storage report")
	}
	if *health.Credentials != 0 || *health.Tokens != 0 || *health.MissingKey {
		return errors.New("Core reports unreadable local data")
	}
	return nil
}

func coreReady(h *host.Host) bool {
	manager := h.CoreManager()
	if manager == nil {
		return false
	}
	view, _ := manager.View()
	return view.Phase == core.PhaseReady
}

// mainWindowAttended is false while the main window is hidden to the tray,
// minimized or behind other apps, where its toasts go unseen.
func mainWindowAttended(h *host.Host) bool {
	main := h.MainWindow()
	return main != nil && main.IsVisible() && main.IsFocused() && !main.IsMinimized()
}

func showNotification(title, body string) {
	if err := shell.Notify(shell.Context(), shell.NotificationOptions{Title: title, Body: body}); err != nil {
		log.Printf("astrlink: unable to show a notification: %v", err)
	}
}
