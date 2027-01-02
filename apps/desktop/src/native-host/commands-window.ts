import {
  Currency,
  Files,
  MainWindow,
  Toys,
  TrajectoryInspector,
  Tray,
  Window,
  type DesktopToysPreferences,
  type TrayAction,
  type TrayPreferences,
} from "./bindings";
import type { CommandTable } from "./types";

// Commands bound in commands_window.go: window chrome, the main window's
// placement, the tray and its popover, trajectory inspectors, files, the
// display currency and the desktop pet. Optional arguments the frontend leaves out arrive
// as null.
export const windowCommands = {
  window_chrome_preferences: () => Window.windowChromePreferences(),

  fit_main_window_to_content: (a: {
    height: number;
    devicePixelRatio: number;
  }) => MainWindow.fitMainWindowToContent(a.height, a.devicePixelRatio),
  set_main_window_unsaved: (a: { unsaved: boolean }) =>
    MainWindow.setMainWindowUnsaved(a.unsaved),

  save_text_file: (a: { defaultFilename: string; contents: string }) =>
    Files.saveTextFile(a.defaultFilename, a.contents),
  save_gateway_file: (a: { url: string; defaultFilename: string }) =>
    Files.saveGatewayFile(a.url, a.defaultFilename),
  display_currency: () => Currency.displayCurrency(),

  tray_state: (a: { tray?: TrayPreferences | null }) =>
    Tray.trayState(a.tray ?? null),
  tray_action: (a: { action: TrayAction }) => Tray.trayAction(a.action),
  take_tray_navigation: () => Tray.takeTrayNavigation(),

  show_trajectory_inspector: (a: { selection: unknown }) =>
    TrajectoryInspector.showTrajectoryInspector(a.selection),
  update_trajectory_inspector: (a: { selection: unknown }) =>
    TrajectoryInspector.updateTrajectoryInspector(a.selection),
  close_trajectory_inspectors: () =>
    TrajectoryInspector.closeTrajectoryInspectors(),
  trajectory_inspector_state: () =>
    TrajectoryInspector.trajectoryInspectorState(),
  set_trajectory_inspector_pinned: (a: { pinned: boolean }) =>
    TrajectoryInspector.setTrajectoryInspectorPinned(a.pinned),
  set_trajectory_inspector_wide: (a: { wide: boolean }) =>
    TrajectoryInspector.setTrajectoryInspectorWide(a.wide),

  get_pet_visibility: () => Toys.getPetVisibility(),
  resume_desktop_pet: () => Toys.resumeDesktopPet(),
  import_legacy_pet_memo: (a: { raw: string }) =>
    Toys.importLegacyPetMemo(a.raw),
  update_desktop_toys: (a: { input: DesktopToysPreferences }) =>
    Toys.updateDesktopToys(a.input),
} satisfies CommandTable;
