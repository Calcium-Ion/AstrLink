package ui

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/astrlink/desktop/internal/bridge"
	"github.com/QuantumNous/astrlink/desktop/internal/buildinfo"
	"github.com/QuantumNous/astrlink/desktop/internal/control"
	"github.com/QuantumNous/astrlink/desktop/internal/core"
	"github.com/QuantumNous/astrlink/desktop/internal/host"
	"github.com/QuantumNous/astrlink/desktop/internal/prefs"
	"github.com/QuantumNous/astrlink/desktop/internal/shell"
	"github.com/QuantumNous/astrlink/desktop/internal/toys"
	"github.com/QuantumNous/astrlink/desktop/internal/toys/scene"
)

// toysPreload tells every page whether the pet can come out here.
func toysPreload() string { return toys.InitializationScript(toys.Available()) }

// Serialize publication with any main-window import already writing to
// disk. After publication the runtime worker owns every memo write.
var toyStartupMu sync.Mutex

// startToys runs the desktop pet once the host started.
func (a *App) startToys(ctx context.Context, now func() time.Time) {
	api := &control.API{Caller: a.h}
	runtime := toys.New(ctx, toys.Deps{
		Now:   now,
		Prefs: a.toyPrefs,
		Activity: func(ctx context.Context, since string) (json.RawMessage, bool) {
			if manager := a.h.CoreManager(); manager == nil {
				return nil, false
			} else if view, _ := manager.View(); view.Phase != core.PhaseReady {
				return nil, false
			}
			activity, err := control.Records{API: api}.GetRequestActivity(ctx, since)
			return activity, err == nil
		},
		Today: func(ctx context.Context) (*toys.Today, bool) {
			windows := localWindowsAt(now(), localTimeZone())
			raw, err := control.Usage{API: api}.GetUsageSummary(ctx, windows.todayFrom, windows.todayTo, windows.timeZone, "hour")
			if err != nil {
				return nil, false
			}
			summary, ok := objectOf(raw)
			if !ok {
				return nil, true
			}
			return todayFrom(summary), true
		},
		ConfigDir: a.h.Directories().Config,
		Debug:     buildinfo.Current().Development,
		Navigate:  a.toyNavigate,
		VisibilityChanged: func(v scene.PetVisibility) {
			if w := a.h.MainWindow(); w != nil {
				_ = host.PetVisibilityChanged.Emit(w, v)
			}
		},
	})
	toyStartupMu.Lock()
	a.toys.Store(runtime)
	toyStartupMu.Unlock()
	shell.Current().Observe(func(context.Context) { runtime.Apply(); runtime.Wait() })
}

func (a *App) toyNavigate(kind scene.ActionKind) {
	var action TrayAction
	switch kind {
	case scene.ActionOpenMain:
		action.Kind = TrayOpen
	case scene.ActionOpenRecords:
		action = TrayAction{Kind: TrayNavigate, Page: "records"}
	case scene.ActionOpenSettings:
		action = TrayAction{Kind: TrayNavigate, Page: "desktopToys"}
	default:
		return
	}
	_ = a.tray.perform(action)
}

// todayFrom is the day's usage in a usage summary for today, or nil
// without its totals.
func todayFrom(summary object) *toys.Today {
	totals := totalsFrom(summary)
	if totals == nil {
		return nil
	}
	today := &toys.Today{Tokens: totals.TotalTokens, Hours: hourlyFrom(summary)}
	if top := topGroup(summary, totals.TotalTokens); top != nil {
		today.Model = &top.Name
	}
	today.Client = topClient(summary)
	return today
}

// topClient is the client that used the most tokens, or nil when
// unknown clients did or nothing was used.
func topClient(summary object) *string {
	groups, ok := field[[]object](summary, "by_client")
	if !ok || len(groups) == 0 {
		return nil
	}
	if tokens, _ := field[int64](groups[0], "total_tokens"); tokens <= 0 {
		return nil
	}
	if id, ok := field[string](groups[0], "id"); ok && id != "" && id != "unknown" {
		return &id
	}
	return nil
}

func (a *App) toyPrefs() toys.Prefs {
	values := a.prefs()
	return toys.Prefs{DesktopToysPreferences: values.DesktopToys, Locale: values.Locale}
}

// ---- Toys ----

// Toys are the desktop pet's commands.
type Toys struct{ a *App }

func (t Toys) GetPetVisibility(ctx context.Context) (scene.PetVisibility, error) {
	if host.CallerLabel(ctx) != host.MainLabel {
		return scene.PetVisibility{}, bridge.ErrUnauthorized
	}
	if runtime := t.a.toys.Load(); runtime != nil {
		return runtime.Visibility(), nil
	}
	return scene.PetVisibility{}, nil
}

func (t Toys) ResumeDesktopPet(ctx context.Context) (scene.PetVisibility, error) {
	if host.CallerLabel(ctx) != host.MainLabel {
		return scene.PetVisibility{}, bridge.ErrUnauthorized
	}
	if runtime := t.a.toys.Load(); runtime != nil {
		return runtime.Resume(), nil
	}
	return scene.PetVisibility{}, nil
}

// ImportLegacyPetMemo accepts the old localStorage entry only from main.
func (t Toys) ImportLegacyPetMemo(ctx context.Context, raw string) (bool, error) {
	if host.CallerLabel(ctx) != host.MainLabel {
		return false, bridge.ErrUnauthorized
	}
	toyStartupMu.Lock()
	if runtime := t.a.toys.Load(); runtime != nil {
		toyStartupMu.Unlock()
		return runtime.ImportLegacyPetMemo(raw)
	}
	defer toyStartupMu.Unlock()
	return toys.ImportLegacyMemoFile(t.a.h.Directories().Config, raw, time.Now().Format(time.DateOnly))
}

// UpdateDesktopToys saves the pet's preferences and applies them at once.
func (t Toys) UpdateDesktopToys(input prefs.DesktopToysPreferences) (host.SettingsSnapshot, error) {
	store := t.a.h.PreferencesStore()
	if store == nil {
		return host.SettingsSnapshot{}, errors.New("the preferences have not loaded")
	}
	if _, err := store.ReplaceDesktopToys(input); err != nil {
		return host.SettingsSnapshot{}, err
	}
	if runtime := t.a.toys.Load(); runtime != nil {
		runtime.Apply()
	}
	return t.a.h.SettingsSnapshot(), nil
}
