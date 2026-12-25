/**
 * Tells the main window the tray left a page for it to take with
 * `takeTrayNavigation`: a `WorkspacePage.kind`, or a named view of one such as
 * {@link TRAY_FAILED_TODAY_PAGE}.
 */
export const TRAY_NAVIGATE_EVENT = "tray:navigate";

/**
 * Request records narrowed to the calls behind today's failure count. Must
 * match `navigationKinds` in `internal/ui/tray_model.go`.
 */
export const TRAY_FAILED_TODAY_PAGE = "failedToday";

/**
 * The safety page opened on its privacy statistics. Must match
 * `navigationKinds` in `internal/ui/tray_model.go`.
 */
export const TRAY_PRIVACY_OVERVIEW_PAGE = "privacyOverview";
