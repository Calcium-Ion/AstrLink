import { isWebEdition } from "./edition";
import { ConsoleEntry } from "./ConsoleEntry";
import { StrictMode, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { I18nextProvider } from "react-i18next";
import { isDesktopHost } from "./native-host/core";
import { listen } from "./native-host/event";
import { nativeRuntime } from "./native-host/runtime";

// Self-hosted: the desktop app has no guaranteed network at launch.
// Latin and digits render in Plex; CJK falls back to the system face.
import "@fontsource-variable/ibm-plex-sans/wght.css";
import "@fontsource/ibm-plex-mono/latin-400.css";
import "@fontsource/ibm-plex-mono/latin-500.css";

import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";

import App from "./App";
import { getAppBranding } from "./app-branding";
import { AppErrorBoundary } from "./AppErrorBoundary";
import { getDisplayCurrency, getPreferences } from "./bridge";
import { applyLocale, i18n, isLocale, useT } from "./i18n";
import { PluginApprovalWindow } from "./PluginApprovalWindow";
import { isPluginApprovalWindow } from "./plugin-approval-window";
import { RawAccessApprovalWindow } from "./RawAccessApprovalWindow";
import { isRawAccessApprovalWindow } from "./raw-access-approval-window";
import { TrajectoryInspectorWindow } from "./TrajectoryInspectorWindow";
import { isTrajectoryInspectorWindow } from "./trajectory-inspector-window";
import { TrayPopoverWindow } from "./TrayPopover";
import { isTrayPopoverWindow } from "./tray-popover-window";
import { ToyWindow, toyWindowLabel } from "./toys/ToyWindow";
import { WindowChrome, WindowChromeProvider } from "./WindowChrome";
import { getDesktopPlatform } from "./window-chrome";
import { applyTheme, initializeTheme } from "./theme";
import {
  applyQuotaDisplayMode,
  isQuotaDisplayMode,
  QUOTA_DISPLAY_EVENT,
} from "./quota-display";
import { isThemePreference } from "./theme-model";
import {
  applyDisplayCurrency,
  DISPLAY_CURRENCY_EVENT,
  parseDisplayCurrency,
} from "./currency-display";
import { initializeScrollbarAutoHide } from "./lib/scrollbar-auto-hide";
import { initializeScrollbarGutter } from "./lib/scrollbar-gutter";
import "./styles/globals.css";

const root = document.getElementById("root");

if (!root) {
  throw new Error("AstrLink root element is missing");
}

// Establish the document before loading preferences or mounting a window.
if (!isWebEdition && isDesktopHost()) nativeRuntime();
const desktopPlatform = getDesktopPlatform();
const branding = getAppBranding();
document.title = branding.name;
const favicon = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
if (favicon) favicon.href = branding.logo;
document.documentElement.dataset.desktopPlatform = desktopPlatform;
// The tray popover paints its own panel on a transparent window: no title
// bar, no page background.
const trayPopover = isTrayPopoverWindow();
if (trayPopover) document.documentElement.dataset.surface = "tray-popover";
// The desktop pet draws on a transparent window in her own fixed look.
const toy = isWebEdition ? null : toyWindowLabel();
if (toy) {
  document.documentElement.dataset.surface = "toy";
  document.documentElement.dataset.theme = "light";
}

if (!toy) initializeTheme();
initializeScrollbarAutoHide();
initializeScrollbarGutter();

async function loadPreferences(): Promise<void> {
  let themeUpdated = false;
  let quotaDisplayUpdated = false;
  if (isDesktopHost()) {
    await listen(QUOTA_DISPLAY_EVENT, ({ payload }) => {
      if (isQuotaDisplayMode(payload)) {
        quotaDisplayUpdated = true;
        applyQuotaDisplayMode(payload);
      }
    }).catch((error) =>
      console.error("Unable to observe quota display mode", error),
    );
    // The rate can land at any time; listen before the first read so a
    // window opened mid-fetch does not keep showing dollars.
    let currencyUpdated = false;
    await listen(DISPLAY_CURRENCY_EVENT, ({ payload }) => {
      try {
        applyDisplayCurrency(parseDisplayCurrency(payload));
        currencyUpdated = true;
      } catch (error) {
        console.error("Ignoring an unreadable display currency", error);
      }
    }).catch((error) =>
      console.error("Unable to observe the display currency", error),
    );
    void getDisplayCurrency()
      .then((currency) => {
        if (!currencyUpdated) applyDisplayCurrency(currency);
      })
      .catch((error) =>
        console.error("Unable to read the display currency", error),
      );
    // Register before reading preferences so an inspector cannot miss a change.
    await listen("theme-preference-changed", ({ payload }) => {
      if (isThemePreference(payload) && !toy) {
        themeUpdated = true;
        applyTheme(payload);
      }
    }).catch((error) =>
      console.error("Unable to observe AstrLink theme", error),
    );
  }
  const settings = await getPreferences();
  if (!quotaDisplayUpdated)
    applyQuotaDisplayMode(settings.values.quota_display_mode);
  if (!themeUpdated && !toy) applyTheme(settings.values.theme);
  await applyLocale(settings.values.locale);
}

if (isWebEdition) {
  try {
    const locale = localStorage.getItem("astrlink:console-locale");
    if (isLocale(locale)) void applyLocale(locale);
  } catch {
    // The console also works when the browser disables persistent storage.
  }
}
if (!isWebEdition)
  void loadPreferences().catch(() => {
    // Browser preview has no preferences IPC.
  });

function LocaleGate({ children }: { children: ReactNode }) {
  useT();
  return children;
}

// Every window loads this bundle; the label decides which app it becomes.
const surface = isWebEdition ? (
  <ConsoleEntry>
    <App />
  </ConsoleEntry>
) : toy ? (
  <ToyWindow label={toy} />
) : trayPopover ? (
  <TrayPopoverWindow />
) : isTrajectoryInspectorWindow() ? (
  <TrajectoryInspectorWindow />
) : isRawAccessApprovalWindow() ? (
  <RawAccessApprovalWindow />
) : isPluginApprovalWindow() ? (
  <PluginApprovalWindow />
) : (
  <App />
);

// React's development build records a performance measure for every
// component it renders, and WebKit keeps them all: a window open for hours
// grows to gigabytes until WebKit ends the page.
if (process.env.NODE_ENV === "development") {
  window.setInterval(() => performance.clearMeasures(), 10_000);
}

createRoot(root).render(
  <StrictMode>
    <I18nextProvider i18n={i18n}>
      <LocaleGate>
        <TooltipProvider>
          <WindowChromeProvider>
            {trayPopover || toy || isWebEdition ? null : (
              <WindowChrome platform={desktopPlatform} />
            )}
            <AppErrorBoundary>{surface}</AppErrorBoundary>
          </WindowChromeProvider>
          {trayPopover || toy ? null : <Toaster position="bottom-right" />}
        </TooltipProvider>
      </LocaleGate>
    </I18nextProvider>
  </StrictMode>,
);
