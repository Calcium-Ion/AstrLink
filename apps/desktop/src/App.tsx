import { EditorActivity } from "./native-host/update-edits";
import { isWebEdition } from "./edition";
import { CredentialBrokerPanel } from "./CredentialBroker";
import { skillUpdateNotice, useSkillUpdates } from "./skill-updates";
import { ConsoleLogout } from "./ConsoleEntry";
import { WebSettings } from "./WebSettings";
import { PluginManager } from "./PluginManager";
import { usePluginLanguageSync } from "./use-plugin-language-sync";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { isDesktopHost } from "./native-host/core";
import { listen, type UnlistenFn } from "./native-host/event";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  Blocks,
  Bot,
  ChevronDown,
  ChevronRight,
  CircleHelp,
  Connect,
  Home as House,
  Key as KeyRound,
  LockKeyhole,
  Menu,
  PanelLeft,
  RefreshCw,
  Route,
  ScanText,
  Server,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  Smile,
  Waypoints,
  type AnimatedIcon,
} from "@/components/icons";

import { WorkspaceSnapshotProvider } from "./workspace-snapshots";
import { ValueTransition } from "./components/ValueTransition";
import { AppShell } from "@/components/AppShell";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { IconButton } from "@/components/IconButton";
import { StatusDot } from "@/components/StatusDot";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Separator } from "@/components/ui/separator";
import { cn } from "@/lib/utils";

import {
  getCoreStatus,
  listAccessTokens,
  getRelayStatus,
  getWebPendingCount,
  getUsageSummary,
  listenACPPermissions,
  listServices,
  restartCore,
  setMainWindowUnsaved,
  takeTrayNavigation,
} from "./bridge";
import {
  AccessTokenManager,
  type AccessTokenCatalog,
} from "./AccessTokenManager";
import type { AccessTokenSummary } from "./access-token-model";
import { getAppBranding } from "./app-branding";
import { DevelopmentBadge } from "./components/DevelopmentBadge";
import {
  failedSnapshot,
  phaseLabel,
  phaseTone,
  type AppSnapshot,
} from "./core-model";
import { Overview, type ServiceCatalog } from "./Overview";
import { ModelStats } from "./ModelStats";
import { GettingStarted } from "./GettingStarted";
import { useOnboarding } from "./use-onboarding";
import type { CopyState } from "./copy-feedback";
import { currentLocale, i18n, useT } from "./i18n";
import { RequestGate } from "./request-gate";
import { RequestRecords } from "./RequestRecords";
import { RouteManager } from "./RouteManager";
import { SafetyPolicy } from "./SafetyPolicy";
import { QuickSkillInstall } from "./AgentSkillInstallDialog";
import { AgentDebugSettings } from "./AgentDebugSettings";
import { WebAgentTools } from "./WebAgentTools";
import { ACPRelayPanel, type ACPRelayView } from "./ACPRelayPanel";
import { relayPendingCount } from "./acp-relay-model";
import type { AgentSkillId } from "./agent-install-model";
import { RawKeyReplacedGate } from "./RawSealingControls";
import { useRawSealingStatus } from "./use-raw-sealing-status";
import { LocalDataNotice } from "./LocalDataNotice";
import { ConnectDevices } from "./ConnectDevices";
import { countUpdatablePeers } from "./connect-model";
import { useConnectSnapshot } from "./use-connect";
import { SettingsCenter, type SettingsTab } from "./SettingsCenter";
import { DesktopToysPage, hasDesktopToys } from "./toys/DesktopToysPage";
import { About } from "./About";
import { useAppUpdates } from "./use-app-updates";
import { usePrivacyModelUpdate } from "./use-privacy-model-update";
import {
  formatGuardConfidence,
  GUARD_LOW_CONFIDENCE_TOAST_ID,
  useGuardLowConfidenceWarning,
} from "./privacy-guard-confidence";
import { updateNotice } from "./update-model";
import { toast } from "sonner";
import {
  ServiceKindPickerDialog,
  ServiceManager,
  type ServiceManagerView,
} from "./ServiceManager";
import { ProviderImportDialog } from "./ProviderImportDialog";
import {
  pluginUiPages,
  PluginSlotView,
  PluginUiLoader,
  usePluginSlot,
  type PluginNavigation,
} from "./plugin-ui";
import { LocalImportDialog } from "./LocalImportDialog";
import { useProviderImport } from "./use-provider-import";
import { notify } from "./notify";
import type { Service } from "./service-model";
import {
  TRAY_FAILED_TODAY_PAGE,
  TRAY_NAVIGATE_EVENT,
  TRAY_PRIVACY_OVERVIEW_PAGE,
} from "./tray-popover-window";
import type { RecordsTarget } from "./request-live-model";
import {
  DEFAULT_USAGE_RANGE_PRESET,
  localDayKey,
  resolveUsageWindow,
  type UsageRange,
  type UsageState,
} from "./usage-range";

type WorkspacePage =
  | { kind: "overview" }
  | { kind: "modelStats"; model?: string }
  | { kind: "tokens" }
  | { kind: "safety"; view?: "detection" | "models" | "overview" }
  | { kind: "records"; target?: RecordsTarget }
  | { kind: "routing" }
  | { kind: "devices" }
  | { kind: "credentialBroker" }
  | { kind: "agentTools" }
  | { kind: "acpRelay"; view?: ACPRelayView }
  /** The plugins; `plugin` opens one, e.g. from the overview's star map. */
  | { kind: "plugins"; plugin?: string }
  /** A page a plugin's interface registered, by its registration. */
  | { kind: "pluginPage"; entry: string }
  | { kind: "settings"; tab?: SettingsTab }
  | { kind: "desktopToys" }
  | { kind: "about" }
  | ServiceManagerView;

function isSettingsModePage(page: WorkspacePage): boolean {
  return page.kind === "settings" || page.kind === "about";
}

type IconName =
  | "about"
  | "activity"
  | "blocks"
  | "bot"
  | "lock"
  | "home"
  | "key"
  | "menu"
  | "refresh"
  | "route"
  | "devices"
  | "relay"
  | "scanText"
  | "server"
  | "settings"
  | "shield"
  | "sliders"
  | "smile";

const emptyCatalog: ServiceCatalog = {
  status: "blocked",
  items: [],
  error: null,
  stale: false,
};

const emptyTokenCatalog: AccessTokenCatalog = {
  status: "blocked",
  items: [],
  error: null,
  stale: false,
};

const blockedUsage: UsageState = {
  status: "blocked",
  summary: null,
  error: null,
};

/** How often the overview picks up new traffic while it is on screen. */
const OVERVIEW_REVALIDATE_MS = 60_000;

/**
 * A silent refresh shows no loading state and keeps the last good data when it
 * fails, so the panels never flash. It only runs over settled data: a visible
 * load or a starting gateway owns the panel until then.
 */
type RefreshOptions = { silent?: boolean };

function revalidatable(status: UsageState["status"]): boolean {
  return status === "ready" || status === "error";
}

/** Unchanged results keep their old object, so nothing re-renders. */
function sameData(current: unknown, next: unknown): boolean {
  return JSON.stringify(current) === JSON.stringify(next);
}

function messageOf(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

/** The pages the tray popover may open; anything else is ignored. */
/**
 * Opens the pages the tray leaves for this window. The host keeps a page until
 * the window takes it, so one asked for while the window was being built again
 * is taken once the window listens.
 */
export function followTrayNavigation(
  open: (target: WorkspacePage) => void,
): () => void {
  let cancelled = false;
  let stop: UnlistenFn | null = null;
  const follow = () => {
    takeTrayNavigation()
      .then((kind) => {
        const target = trayNavigationTarget(kind);
        if (!cancelled && target) open(target);
      })
      .catch((error) =>
        console.error("Unable to read AstrLink tray navigation", error),
      );
  };
  listen(TRAY_NAVIGATE_EVENT, follow)
    .then((unlisten) => {
      if (cancelled) {
        unlisten();
        return;
      }
      stop = unlisten;
      follow();
    })
    .catch((error) =>
      console.error("Unable to observe AstrLink tray navigation", error),
    );
  return () => {
    cancelled = true;
    stop?.();
  };
}

/** The page a waiting ACP permission notification opens; see acp_permissions.go. */
export const ACP_ACTIVITY_PAGE = "acpActivity";

export function trayNavigationTarget(
  kind: unknown,
  now = new Date(),
): WorkspacePage | null {
  switch (kind) {
    case TRAY_FAILED_TODAY_PAGE: {
      // The same local day the tray counted its failures over.
      const today = localDayKey(now);
      return {
        kind: "records",
        target: { status: "failed", range: { from: today, to: today } },
      };
    }
    case TRAY_PRIVACY_OVERVIEW_PAGE:
      return { kind: "safety", view: "overview" };
    case "acpChanges":
      return { kind: "acpRelay", view: "changes" };
    case ACP_ACTIVITY_PAGE:
      return { kind: "acpRelay", view: "activity" };
    case "overview":
    case "tokens":
    case "safety":
    case "records":
    case "routing":
    case "agentTools":
    case "acpRelay":
    case "settings":
    case "about":
    case "list":
      return { kind };
    case "desktopToys":
      return hasDesktopToys() ? { kind } : null;
    default:
      return null;
  }
}

const icons: Record<IconName, AnimatedIcon> = {
  about: CircleHelp,
  activity: Activity,
  blocks: Blocks,
  bot: Bot,
  lock: LockKeyhole,
  home: House,
  key: KeyRound,
  menu: Menu,
  refresh: RefreshCw,
  route: Route,
  devices: Connect,
  relay: Waypoints,
  scanText: ScanText,
  server: Server,
  settings: Settings,
  shield: ShieldCheck,
  sliders: SlidersHorizontal,
  smile: Smile,
};

function Icon({ className, name }: { className?: string; name: IconName }) {
  const IconComponent = icons[name];
  return (
    <IconComponent
      aria-hidden="true"
      className={cn("size-4 shrink-0", className)}
      strokeWidth={1.6}
    />
  );
}

function NavButton({
  active = false,
  className,
  disabled = false,
  badge,
  badgeTone = "primary",
  count = 0,
  icon,
  label,
  onClick,
  sub = false,
}: {
  active?: boolean;
  className?: string;
  disabled?: boolean;
  /** Announced by a dot, or with `count` by a pill holding the number. */
  badge?: string;
  badgeTone?: "primary" | "warning";
  count?: number;
  icon: IconName;
  label: string;
  onClick?: () => void;
  sub?: boolean;
}) {
  return (
    <Button
      aria-label={disabled ? i18n.t("common.comingSoon", { label }) : label}
      aria-current={active ? "page" : undefined}
      className={cn(
        "relative w-full justify-start rounded-lg font-normal text-text-secondary hover:bg-sidebar-accent/60 hover:text-sidebar-accent-foreground sidebar-collapsed:justify-center sidebar-collapsed:px-0",
        sub
          ? "h-8 gap-2 pr-3 pl-9 text-sm"
          : "h-9 gap-2.5 px-3 text-base [@media(max-height:680px)]:h-7.5",
        icon === "devices" &&
          badge &&
          "gap-1.5 has-[>svg]:px-2 sidebar-collapsed:has-[>svg]:px-0",
        // The active page sits on a neutral pill one step darker than the
        // window ground, with heavier ink.
        active &&
          "bg-sidebar-accent font-semibold text-sidebar-accent-foreground hover:bg-sidebar-accent",
        className,
      )}
      disabled={disabled}
      onClick={onClick}
      title={disabled ? i18n.t("common.comingSoonTitle", { label }) : label}
      type="button"
      variant="ghost"
    >
      <Icon className={sub ? "size-4" : "size-5"} name={icon} />
      {badge && !count ? (
        <span
          className={cn(
            "absolute top-1/2 right-3 size-2 -translate-y-1/2 rounded-full sidebar-collapsed:top-1 sidebar-collapsed:right-1 sidebar-collapsed:translate-y-0",
            badgeTone === "warning" ? "bg-warning" : "bg-primary",
          )}
          role="status"
          aria-label={badge}
          title={badge}
        />
      ) : null}
      <span className="overflow-hidden text-ellipsis whitespace-nowrap sidebar-collapsed:hidden">
        {label}
      </span>
      {badge && count ? (
        <span
          className={cn(
            "ml-auto min-w-5 rounded-full px-1.5 text-center text-xs leading-5 font-semibold tabular-nums sidebar-collapsed:absolute sidebar-collapsed:top-1 sidebar-collapsed:right-1 sidebar-collapsed:size-2 sidebar-collapsed:min-w-0 sidebar-collapsed:p-0",
            badgeTone === "warning"
              ? "bg-warning-wash text-warning-foreground sidebar-collapsed:bg-warning"
              : "bg-accent text-accent-foreground sidebar-collapsed:bg-primary",
          )}
          role="status"
          aria-label={badge}
          title={badge}
        >
          <span aria-hidden="true" className="sidebar-collapsed:hidden">
            {count}
          </span>
        </span>
      ) : null}
      {disabled ? (
        <Badge className="ml-auto sidebar-collapsed:hidden" variant="secondary">
          {i18n.t("common.comingSoonBadge")}
        </Badge>
      ) : null}
    </Button>
  );
}

/** Where a plugin's interface sends the window. */
function pluginTarget(plugin: string, to: PluginNavigation): WorkspacePage {
  if (to.page !== "plugin") return { kind: to.page };
  const pages = pluginUiPages().filter((entry) => entry.plugin === plugin);
  const entry = pages.find((page) => page.id === to.entry) ?? pages[0];
  return entry ? { kind: "pluginPage", entry: entry.id } : { kind: "plugins" };
}

/** A page a plugin's interface registered, scrolling within the workspace. */
function PluginPage({ entry: id }: { entry: string }) {
  const t = useT();
  const entry = usePluginSlot("page").find((page) => page.id === id);
  if (!entry)
    return (
      <EmptyState
        className="flex-1"
        title={t("plugins.ui.pageGone")}
        variant="page"
      />
    );
  return (
    <div
      className="min-h-0 flex-1 overflow-y-auto overscroll-contain"
      data-plugin={entry.plugin}
      data-testid="plugin-page"
    >
      <PluginSlotView entry={entry} />
    </div>
  );
}

export default function App() {
  const t = useT();
  const branding = getAppBranding();
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const updates = useAppUpdates();
  const notifiedUpdate = useRef<string | null>(null);
  const modelUpdate = usePrivacyModelUpdate();
  const notifiedModelUpdate = useRef<string | null>(null);
  const notifiedLowConfidence = useRef<string | null>(null);
  const lowConfidenceToastOpen = useRef(false);
  const [snapshot, setSnapshot] = useState<AppSnapshot | null>(null);
  const [isRestarting, setIsRestarting] = useState(false);
  // Hiding the unreadable-credentials notice lasts until the app restarts.
  const [localDataDismissed, setLocalDataDismissed] = useState(false);
  const [catalog, setCatalog] = useState<ServiceCatalog>(emptyCatalog);
  const [tokenCatalog, setTokenCatalog] =
    useState<AccessTokenCatalog>(emptyTokenCatalog);
  const [usage, setUsage] = useState<UsageState>(blockedUsage);
  const [usageRange, setUsageRange] = useState<UsageRange>(
    DEFAULT_USAGE_RANGE_PRESET,
  );
  const [installSkill, setInstallSkill] = useState<AgentSkillId | null>(null);
  const [page, setPage] = useState<WorkspacePage>({ kind: "overview" });
  const [lastMainPage, setLastMainPage] = useState<WorkspacePage>({
    kind: "overview",
  });
  const [pluginPagesExpanded, setPluginPagesExpanded] = useState(false);
  const [pendingPage, setPendingPage] = useState<WorkspacePage | null>(null);
  // Overview and the guide add providers through the same type picker as the list.
  const [serviceKindPickerOpen, setServiceKindPickerOpen] = useState(false);
  const [localImportOpen, setLocalImportOpen] = useState(false);
  // Local agent tool configs exist only beside the desktop app.
  const startLocalImport = isWebEdition
    ? undefined
    : () => setLocalImportOpen(true);
  const [copyState, setCopyState] = useState<CopyState>("idle");
  const [activity] = useState(() => new EditorActivity(setMainWindowUnsaved));
  const dirty = useMemo(
    () => ({
      services: activity.source("services"),
      tokens: activity.source("tokens"),
      records: activity.source("records"),
      routing: activity.source("routing"),
      settings: activity.source("settings"),
      safety: activity.source("safety"),
      regex: activity.source("regex"),
      plugins: activity.source("plugins"),
      roles: activity.source("roles"),
    }),
    [activity],
  );
  useEffect(() => activity.watch(), [activity]);
  const handleEditorDirtyChange =
    page.kind === "routing"
      ? dirty.routing
      : page.kind === "settings"
        ? dirty.settings
        : dirty.services;
  const requestGateRef = useRef<RequestGate | null>(null);
  const catalogGeneration = useRef(0);
  const tokenCatalogGeneration = useRef(0);
  const usageGeneration = useRef(0);
  const copyFeedbackTimer = useRef<number | null>(null);
  requestGateRef.current ??= new RequestGate();
  const requestGate = requestGateRef.current;
  const refreshCore = useCallback(async () => {
    const generation = requestGate.begin();
    if (generation === null) return;
    try {
      const next = await getCoreStatus();
      // The status rarely changes between polls; an unchanged one keeps
      // the app from drawing every page again.
      if (requestGate.isCurrent(generation))
        setSnapshot((current) => (sameData(current, next) ? current : next));
    } catch (error) {
      if (requestGate.isCurrent(generation)) {
        setSnapshot((current) =>
          failedSnapshot(current, messageOf(error, i18n.t("app.queryFailed"))),
        );
      }
    }
  }, [requestGate]);

  useEffect(() => {
    let cancelled = false;
    let timer: number | null = null;

    const poll = async () => {
      await refreshCore();
      if (!cancelled) timer = window.setTimeout(() => void poll(), 1_500);
    };

    void poll();
    return () => {
      cancelled = true;
      requestGate.invalidate();
      if (timer !== null) window.clearTimeout(timer);
    };
  }, [refreshCore, requestGate]);

  const handleRestart = async () => {
    const generation = requestGate.beginExclusive();
    if (generation === null) return;
    setIsRestarting(true);
    try {
      const next = await restartCore();
      if (requestGate.isCurrent(generation)) setSnapshot(next);
    } catch (error) {
      if (requestGate.isCurrent(generation)) {
        setSnapshot((current) =>
          failedSnapshot(
            current,
            messageOf(error, i18n.t("app.restartFailed")),
          ),
        );
      }
    } finally {
      if (requestGate.endExclusive(generation)) setIsRestarting(false);
    }
  };

  const isReady = snapshot?.phase === "ready";
  const connectSnapshot = useConnectSnapshot();
  const updatablePeers = connectSnapshot
    ? countUpdatablePeers(connectSnapshot)
    : 0;
  const lastConnectSync = useRef<string | null>(null);
  const [connectSyncRefreshKey, setConnectSyncRefreshKey] = useState(0);
  const isNativeApp =
    !isWebEdition && snapshot !== null && snapshot.phase !== "unavailable";
  const [acpPending, setACPPending] = useState(0);
  useEffect(() => {
    if (isWebEdition) return;
    let stop: (() => void) | null = null;
    let cancelled = false;
    listenACPPermissions(setACPPending)
      .then((unlisten) => {
        if (cancelled) unlisten();
        else stop = unlisten;
      })
      .catch((error) =>
        console.error("Unable to observe ACP Link permissions", error),
      );
    return () => {
      cancelled = true;
      stop?.();
    };
  }, []);
  useEffect(() => {
    if (!isReady || (isWebEdition && page.kind === "acpRelay")) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      try {
        const count = isWebEdition
          ? await getWebPendingCount()
          : relayPendingCount(await getRelayStatus());
        if (!cancelled) setACPPending(count);
      } catch (error) {
        console.error("Unable to read ACP Link permissions", error);
      } finally {
        if (!cancelled && isWebEdition)
          timer = setTimeout(() => void refresh(), 10000);
      }
    };
    void refresh();
    return () => {
      clearTimeout(timer);
      cancelled = true;
    };
  }, [isReady, page.kind]);
  const coreSessionKey =
    isReady && snapshot?.ready
      ? `${snapshot.pid ?? "none"}|${snapshot.ready.control_url}|${snapshot.ready.inference_url}`
      : null;
  // The cached regex draft outlives the page, but is discarded with its Core session.
  useEffect(() => () => dirty.regex(false), [coreSessionKey, dirty]);
  const rawSealing = useRawSealingStatus(coreSessionKey, isReady);
  const lowConfidence = useGuardLowConfidenceWarning(
    coreSessionKey,
    isReady,
    connectSyncRefreshKey,
  );
  usePluginLanguageSync(coreSessionKey);
  const {
    notices: skillNotices,
    onStatus: onSkillStatus,
    skillStatus,
  } = useSkillUpdates();
  const onboarding = useOnboarding({
    isReady,
    catalog,
    tokenCatalog,
    usage,
    skillStatus,
    inferenceURL: snapshot?.ready?.client_inference_url ?? "",
    enabled: !isWebEdition,
  });

  // Silent refreshes read the rendered state to stay out of a visible load.
  const catalogRef = useRef(catalog);
  catalogRef.current = catalog;
  const tokenCatalogRef = useRef(tokenCatalog);
  tokenCatalogRef.current = tokenCatalog;
  const usageRef = useRef(usage);
  usageRef.current = usage;

  const refreshServices = useCallback(
    async ({ silent = false }: RefreshOptions = {}) => {
      if (silent && (!isReady || !revalidatable(catalogRef.current.status)))
        return;
      const generation = catalogGeneration.current + 1;
      catalogGeneration.current = generation;
      if (!isReady) {
        setCatalog((current) => ({
          ...current,
          status: "blocked",
          error: null,
          stale: current.items.length > 0,
        }));
        return;
      }

      if (!silent) {
        setCatalog((current) => ({
          ...current,
          status: "loading",
          error: null,
          stale: current.items.length > 0,
        }));
      }
      try {
        const result = await listServices();
        if (catalogGeneration.current === generation) {
          setCatalog((current) =>
            current.status === "ready" &&
            !current.stale &&
            sameData(current.items, result.items)
              ? current
              : {
                  status: "ready",
                  items: result.items,
                  error: null,
                  stale: false,
                },
          );
        }
      } catch (error) {
        if (catalogGeneration.current === generation) {
          setCatalog((current) =>
            silent && current.status !== "loading"
              ? current
              : {
                  ...current,
                  status: "error",
                  error: messageOf(
                    error,
                    i18n.t("overview.readServicesFailed"),
                  ),
                  stale: current.items.length > 0,
                },
          );
        }
      }
    },
    [isReady],
  );

  useEffect(() => {
    if (!isReady) {
      catalogGeneration.current += 1;
      setCatalog((current) => ({
        ...current,
        status: "blocked",
        error: null,
        stale: current.items.length > 0,
      }));
      return;
    }
    void refreshServices();
  }, [coreSessionKey, isReady, refreshServices]);

  const refreshAccessTokens = useCallback(
    async ({ silent = false }: RefreshOptions = {}) => {
      if (
        silent &&
        (!isReady || !revalidatable(tokenCatalogRef.current.status))
      )
        return;
      const generation = tokenCatalogGeneration.current + 1;
      tokenCatalogGeneration.current = generation;
      if (!isReady) {
        setTokenCatalog((current) => ({
          ...current,
          status: "blocked",
          error: null,
          stale: current.items.length > 0,
        }));
        return;
      }

      if (!silent) {
        setTokenCatalog((current) => ({
          ...current,
          status: "loading",
          error: null,
          stale: current.items.length > 0,
        }));
      }
      try {
        const result = await listAccessTokens();
        if (tokenCatalogGeneration.current === generation) {
          setTokenCatalog((current) =>
            current.status === "ready" &&
            !current.stale &&
            sameData(current.items, result.items)
              ? current
              : {
                  status: "ready",
                  items: result.items,
                  error: null,
                  stale: false,
                },
          );
        }
      } catch (error) {
        if (tokenCatalogGeneration.current === generation) {
          setTokenCatalog((current) =>
            silent && current.status !== "loading"
              ? current
              : {
                  ...current,
                  status: "error",
                  error: messageOf(error, i18n.t("app.readTokensFailed")),
                  stale: current.items.length > 0,
                },
          );
        }
      }
    },
    [isReady],
  );

  useEffect(() => {
    if (!isReady) {
      tokenCatalogGeneration.current += 1;
      setTokenCatalog((current) => ({
        ...current,
        status: "blocked",
        error: null,
        stale: current.items.length > 0,
      }));
      return;
    }
    void refreshAccessTokens();
  }, [coreSessionKey, isReady, refreshAccessTokens]);

  useEffect(() => {
    if (!connectSnapshot) return;
    const { group_id, key_gen, sync_revision } = connectSnapshot;
    const marker = JSON.stringify([group_id, key_gen, sync_revision]);
    if (lastConnectSync.current === marker) return;
    // Only reads started after this snapshot are guaranteed to include it.
    // A late first snapshot can already describe an applied sync.
    const beforeInitialReads =
      catalog.status === "blocked" && tokenCatalog.status === "blocked";
    if (!isReady || beforeInitialReads || !(sync_revision > 0)) {
      lastConnectSync.current = marker;
      return;
    }
    // A visible read may have started before Core applied this sync. Keep
    // the change pending until both catalogs accept silent revalidation.
    if (!revalidatable(catalog.status) || !revalidatable(tokenCatalog.status))
      return;
    lastConnectSync.current = marker;
    void refreshServices({ silent: true });
    void refreshAccessTokens({ silent: true });
    setConnectSyncRefreshKey((key) => key + 1);
  }, [
    connectSnapshot,
    isReady,
    catalog.status,
    tokenCatalog.status,
    refreshServices,
    refreshAccessTokens,
  ]);

  const refreshUsage = useCallback(
    async ({ silent = false }: RefreshOptions = {}) => {
      if (silent && (!isReady || !revalidatable(usageRef.current.status)))
        return;
      const generation = usageGeneration.current + 1;
      usageGeneration.current = generation;
      if (!isReady) {
        setUsage(blockedUsage);
        return;
      }

      // Keep the previous summary visible while a wider range loads, so
      // switching presets never blanks the panel.
      if (!silent) {
        setUsage((current) => ({
          status: "loading",
          summary: current.summary,
          error: null,
        }));
      }
      try {
        const usageWindow = resolveUsageWindow(usageRange, new Date());
        const summary = await getUsageSummary(usageWindow);
        if (usageGeneration.current !== generation) return;
        setUsage((current) =>
          current.status === "ready" && sameData(current.summary, summary)
            ? current
            : { status: "ready", summary, error: null },
        );
      } catch (error) {
        if (usageGeneration.current === generation) {
          setUsage((current) =>
            silent && current.status !== "loading"
              ? current
              : {
                  status: "error",
                  summary: current.summary,
                  error: messageOf(error, i18n.t("app.usageFailed")),
                },
          );
        }
      }
    },
    [isReady, usageRange],
  );

  useEffect(() => {
    if (!isReady) {
      usageGeneration.current += 1;
      setUsage(blockedUsage);
      return;
    }
    void refreshUsage();
  }, [coreSessionKey, isReady, refreshUsage]);

  // Returning to the overview, a periodic tick, and the window coming back to
  // the foreground pick up new traffic without a manual refresh.
  const revalidateOverviewRef = useRef(() => {});
  revalidateOverviewRef.current = () => {
    void refreshServices({ silent: true });
    void refreshAccessTokens({ silent: true });
    void refreshUsage({ silent: true });
  };
  const onOverview = page.kind === "overview" || page.kind === "modelStats";
  useEffect(() => {
    if (!onOverview || !isReady) return;
    const revalidate = () => {
      if (!document.hidden) revalidateOverviewRef.current();
    };
    revalidate();
    const timer = window.setInterval(revalidate, OVERVIEW_REVALIDATE_MS);
    document.addEventListener("visibilitychange", revalidate);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", revalidate);
    };
  }, [isReady, onOverview]);

  useEffect(
    () => () => {
      if (copyFeedbackTimer.current !== null) {
        window.clearTimeout(copyFeedbackTimer.current);
      }
    },
    [],
  );

  const copyValue = async (value: string) => {
    if (!value) return;
    if (copyFeedbackTimer.current !== null) {
      window.clearTimeout(copyFeedbackTimer.current);
      copyFeedbackTimer.current = null;
    }
    try {
      await navigator.clipboard.writeText(value);
      setCopyState("copied");
      copyFeedbackTimer.current = window.setTimeout(
        () => setCopyState("idle"),
        1_800,
      );
    } catch {
      setCopyState("failed");
    }
  };

  const pluginPages = usePluginSlot("page");
  const navigate = useCallback(
    (next: WorkspacePage) => {
      const leavingServiceEditor =
        (page.kind === "create" || page.kind === "edit") &&
        (next.kind !== page.kind ||
          (page.kind === "edit" &&
            next.kind === "edit" &&
            next.serviceId !== page.serviceId));
      const leavingRouteEditor =
        page.kind === "routing" && next.kind !== "routing";
      const leavingSettings =
        page.kind === "settings" && next.kind !== "settings";
      const leavingEditor =
        leavingServiceEditor || leavingRouteEditor || leavingSettings;
      if (
        leavingEditor &&
        activity.has(
          leavingRouteEditor
            ? "routing"
            : leavingSettings
              ? "settings"
              : "services",
        )
      ) {
        setPendingPage(next);
        return;
      }
      if (leavingEditor) handleEditorDirtyChange(false);
      setPendingPage(null);
      setPage(next);
    },
    [activity, handleEditorDirtyChange, page],
  );

  // Remember the last main workspace page so leaving Settings Mode returns there.
  useEffect(() => {
    if (isSettingsModePage(page)) return;
    setLastMainPage(
      page.kind === "create" || page.kind === "edit" ? { kind: "list" } : page,
    );
  }, [page]);

  // The tray popover routes through the same guard as the sidebar, so a dirty
  // editor still gets its confirmation.
  const navigateRef = useRef(navigate);
  navigateRef.current = navigate;
  useEffect(() => {
    if (!isDesktopHost()) return;
    return followTrayNavigation((target) => navigateRef.current(target));
  }, []);

  // Standard desktop shortcut (Cmd+, / Ctrl+,) enters Settings Mode.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        event.key !== "," ||
        event.altKey ||
        event.shiftKey ||
        !(event.metaKey || event.ctrlKey)
      ) {
        return;
      }
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      if (document.querySelector('[role="dialog"], [role="alertdialog"]')) {
        return;
      }
      event.preventDefault();
      navigateRef.current({ kind: "settings", tab: "general" });
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const updateNoticeKind = updateNotice(updates.snapshot);
  useEffect(() => {
    const version = updates.snapshot.release?.version;
    if (!updateNoticeKind || !version) return;
    const key = `${updateNoticeKind}:${version}`;
    if (notifiedUpdate.current === key) return;
    notifiedUpdate.current = key;
    // About already shows this state; a toast linking back to it adds nothing.
    if (page.kind === "about") return;
    toast.info(t(`about.${updateNoticeKind}Notification`, { version }), {
      action: {
        label: t("about.title"),
        onClick: () => navigateRef.current({ kind: "about" }),
      },
    });
  }, [updateNoticeKind, updates.snapshot.release?.version, page.kind, t]);

  const skillCount = new Set(skillNotices.map((group) => group.id)).size;
  const singleUpdate = skillNotices.length === 1 ? skillNotices[0] : undefined;
  const skillNotice = singleUpdate
    ? t(skillUpdateNotice(singleUpdate), {
        name: t(`agentDebug.skills.${singleUpdate.id}.name`),
        version: singleUpdate.to,
      })
    : skillCount
      ? t(
          skillNotices.some((group) => group.state !== "updated")
            ? "agentDebug.updates.pendingNotice"
            : "agentDebug.updates.doneNotice",
          { count: skillCount },
        )
      : undefined;
  const notifiedSkills = useRef("");
  useEffect(() => {
    const key = skillNotices.map((group) => group.key).join(",");
    if (!skillNotice || key === notifiedSkills.current) return;
    notifiedSkills.current = key;
    if (page.kind !== "agentTools")
      toast.info(skillNotice, {
        action: {
          label: t("agentDebug.updates.details"),
          onClick: () => navigateRef.current({ kind: "agentTools" }),
        },
      });
  }, [skillNotice, skillNotices, page.kind, t]);

  const modelUpdateNotice =
    modelUpdate === null
      ? undefined
      : t(`safety.modelUpdate.${modelUpdate.phase}.notification`, {
          name: modelUpdate.name,
          version: modelUpdate.version,
        });
  useEffect(() => {
    if (modelUpdate === null || modelUpdateNotice === undefined) return;
    // A finished download announces again: the next step is the switch.
    const key = `${modelUpdate.catalog_id}:${modelUpdate.version}:${modelUpdate.phase}`;
    if (notifiedModelUpdate.current === key) return;
    notifiedModelUpdate.current = key;
    // The privacy page already shows the update on the model card.
    if (page.kind === "safety") return;
    toast.info(modelUpdateNotice, {
      action: {
        label: t(`safety.modelUpdate.${modelUpdate.phase}.action`),
        onClick: () => navigateRef.current({ kind: "safety", view: "models" }),
      },
    });
  }, [modelUpdate, modelUpdateNotice, page.kind, t]);

  const lowConfidenceNotice =
    lowConfidence.warning === null
      ? undefined
      : t("safety.lowConfidenceWarning.message", {
          current: formatGuardConfidence(
            lowConfidence.warning.currentConfidence,
          ),
          recommended: formatGuardConfidence(
            lowConfidence.warning.recommendedConfidence,
          ),
        });
  useEffect(() => {
    if (lowConfidence.warning === null || lowConfidenceNotice === undefined) {
      notifiedLowConfidence.current = null;
      if (lowConfidenceToastOpen.current) {
        lowConfidenceToastOpen.current = false;
        toast.dismiss?.(GUARD_LOW_CONFIDENCE_TOAST_ID);
      }
      return;
    }
    if (page.kind === "safety" && lowConfidenceToastOpen.current) {
      lowConfidenceToastOpen.current = false;
      toast.dismiss?.(GUARD_LOW_CONFIDENCE_TOAST_ID);
    }
    const key = `${coreSessionKey ?? ""}:${lowConfidence.warning.currentConfidence}`;
    if (notifiedLowConfidence.current === key) return;
    notifiedLowConfidence.current = key;
    // The safety page already renders this warning banner above its tabs.
    if (page.kind === "safety") return;
    lowConfidenceToastOpen.current = true;
    toast.warning(lowConfidenceNotice, {
      id: GUARD_LOW_CONFIDENCE_TOAST_ID,
      duration: 12_000,
      action: {
        label: t("safety.lowConfidenceWarning.adjust"),
        onClick: () =>
          navigateRef.current({ kind: "safety", view: "detection" }),
      },
      cancel: {
        label: t("safety.lowConfidenceWarning.dismiss"),
        onClick: lowConfidence.dismiss,
      },
    });
  }, [
    coreSessionKey,
    lowConfidence.dismiss,
    lowConfidence.warning,
    lowConfidenceNotice,
    page.kind,
    t,
  ]);

  const confirmPendingNavigation = () => {
    if (pendingPage === null) return;
    setPage(pendingPage);
    setPendingPage(null);
    handleEditorDirtyChange(false);
  };

  // A local change supersedes any catalog read that started before it.
  const rememberService = (service: Service) => {
    catalogGeneration.current += 1;
    setCatalog((current) => {
      const existingIndex = current.items.findIndex(
        (item) => item.id === service.id,
      );
      const items =
        existingIndex === -1
          ? [...current.items, service]
          : current.items.map((item) =>
              item.id === service.id ? service : item,
            );
      return { status: "ready", items, error: null, stale: false };
    });
  };

  const handleServiceSaved = (service: Service) => {
    rememberService(service);
    dirty.services(false);
    setPage((current) =>
      current.kind === "create" || current.kind === "edit"
        ? { kind: "list" }
        : current,
    );
  };

  const handleServiceRemoved = (serviceId: string) => {
    catalogGeneration.current += 1;
    setCatalog((current) => ({
      status: "ready",
      items: current.items.filter((service) => service.id !== serviceId),
      error: null,
      stale: false,
    }));
  };

  const handleTokenCreated = (token: AccessTokenSummary) => {
    tokenCatalogGeneration.current += 1;
    setTokenCatalog((current) => ({
      status: "ready",
      items: [token, ...current.items.filter((item) => item.id !== token.id)],
      error: null,
      stale: false,
    }));
    if (!isWebEdition && onboarding.active) setPage({ kind: "overview" });
  };

  const handleTokenUpdated = (token: AccessTokenSummary) => {
    tokenCatalogGeneration.current += 1;
    setTokenCatalog((current) => ({
      status: "ready",
      items: current.items.map((item) => (item.id === token.id ? token : item)),
      error: null,
      stale: false,
    }));
  };

  const handleTokenDeleted = (tokenId: string) => {
    tokenCatalogGeneration.current += 1;
    setTokenCatalog((current) => ({
      status: "ready",
      items: current.items.filter((token) => token.id !== tokenId),
      error: null,
      stale: false,
    }));
  };

  const inSettingsMode = isSettingsModePage(page);
  const activeSettingsTab: SettingsTab =
    page.kind === "settings" ? (page.tab ?? "general") : "general";
  const updateStatusLabel = updateNoticeKind
    ? t(`about.phase.${updateNoticeKind}`)
    : undefined;
  const updateVersion = updates.snapshot.release?.version;
  const updateBannerLabel =
    updateNoticeKind === "error"
      ? updateStatusLabel
      : updateVersion
        ? t("nav.updateAvailable", { version: updateVersion })
        : updateStatusLabel;
  const settingsNoticeLabel = !isWebEdition ? updateStatusLabel : undefined;
  const settingsNoticeTone: "primary" | "warning" =
    !isWebEdition && updateNoticeKind === "error" ? "warning" : "primary";
  const canTogglePluginPages = pluginPages.length > 2;
  const showPluginPages =
    pluginPages.length > 0 &&
    (!canTogglePluginPages ||
      pluginPagesExpanded ||
      page.kind === "pluginPage");

  const overviewSectionActive =
    page.kind === "overview" || page.kind === "modelStats";
  const serviceSectionActive =
    page.kind === "list" ||
    page.kind === "subscriptionAccounts" ||
    page.kind === "create" ||
    page.kind === "edit";
  const statusTone = snapshot ? phaseTone(snapshot.phase) : "neutral";
  const statusLabel = snapshot
    ? phaseLabel(snapshot.phase)
    : t("core.phase.connecting");
  // ゲートウェイ plus a phase does not fit one sidebar line.
  const stackedGatewayStatus = currentLocale() === "ja";
  const protocols = useMemo(
    () => snapshot?.capabilities?.protocols ?? [],
    [snapshot?.capabilities?.protocols],
  );
  const providerImport = useProviderImport({ enabled: isReady, protocols });

  const handleProviderImported = (service: Service) => {
    providerImport.close();
    rememberService(service);
    notify.success(t("providerImport.added", { name: service.name }));
    // Without models the provider cannot route yet; land where they are fetched.
    navigate(
      service.models.length > 0
        ? { kind: "list" }
        : { kind: "edit", serviceId: service.id, tab: "models" },
    );
  };

  return (
    <AppShell
      sidebarCollapsed={sidebarCollapsed}
      sidebar={
        <aside className="flex h-full min-h-0 flex-col px-4 pt-[var(--sidebar-top)] pb-4 sidebar-collapsed:px-2 sidebar-collapsed:pb-2.5 [@media(max-height:680px)]:pb-3">
          {inSettingsMode ? (
            <div
              className="shrink-0 pb-5 [@media(max-height:680px)]:pb-3"
              data-slot="settings-back"
            >
              <Button
                aria-label={t("nav.backToApp")}
                className="h-9 w-full justify-start gap-2.5 rounded-lg px-3 text-base font-medium text-text-secondary hover:bg-sidebar-accent/60 hover:text-sidebar-accent-foreground sidebar-collapsed:justify-center sidebar-collapsed:px-0"
                onClick={() => navigate(lastMainPage)}
                title={t("nav.backToApp")}
                type="button"
                variant="ghost"
              >
                <ArrowLeft
                  aria-hidden="true"
                  className="size-4 shrink-0"
                  strokeWidth={1.7}
                />
                <span className="truncate sidebar-collapsed:hidden">
                  {t("nav.backToApp")}
                </span>
              </Button>
            </div>
          ) : (
            <div
              className="flex shrink-0 items-center gap-3 px-3 pb-5 sidebar-collapsed:justify-center sidebar-collapsed:px-0 [@media(max-height:680px)]:pb-3 [@media(max-height:680px)]:sidebar-collapsed:pb-2"
              data-slot="app-brand"
              aria-label={branding.name}
              title={branding.name}
            >
              <img
                className="block size-8 shrink-0"
                src={branding.logo}
                alt=""
                width={32}
                height={32}
                aria-hidden="true"
              />
              <div className="flex min-w-0 flex-col items-start sidebar-collapsed:hidden">
                <span className="text-lg leading-tight font-semibold tracking-tight whitespace-nowrap">
                  AstrLink
                </span>
                {branding.development ? <DevelopmentBadge /> : null}
              </div>
            </div>
          )}

          {inSettingsMode ? (
            <nav
              id="sidebar-navigation"
              className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto"
              aria-label={t("nav.settingsMenu")}
              data-mode="settings"
              data-slot="sidebar-navigation"
            >
              {isWebEdition ? (
                <div
                  className="flex flex-col gap-1"
                  role="group"
                  aria-label={t("nav.settings")}
                >
                  <NavButton
                    active={page.kind === "settings"}
                    icon="settings"
                    label={t("nav.settings")}
                    onClick={() => navigate({ kind: "settings" })}
                  />
                </div>
              ) : (
                <>
                  <div
                    className="flex flex-col gap-1"
                    role="group"
                    aria-label={t("nav.settingsGroups.preferences")}
                  >
                    <NavButton
                      active={
                        page.kind === "settings" &&
                        activeSettingsTab === "general"
                      }
                      icon="sliders"
                      label={t("settings.tabs.general")}
                      onClick={() =>
                        navigate({ kind: "settings", tab: "general" })
                      }
                    />
                    <NavButton
                      active={
                        page.kind === "settings" && activeSettingsTab === "tray"
                      }
                      icon="menu"
                      label={t("settings.tabs.tray")}
                      onClick={() =>
                        navigate({ kind: "settings", tab: "tray" })
                      }
                    />
                  </div>

                  <Separator className="mx-2 my-2 bg-sidebar-border data-[orientation=horizontal]:w-auto [@media(max-height:680px)]:my-1.5" />

                  <div
                    className="flex flex-col gap-1"
                    role="group"
                    aria-label={t("nav.settingsGroups.gatewayData")}
                  >
                    <NavButton
                      active={
                        page.kind === "settings" &&
                        activeSettingsTab === "gateway"
                      }
                      icon="server"
                      label={t("settings.tabs.gateway")}
                      onClick={() =>
                        navigate({ kind: "settings", tab: "gateway" })
                      }
                    />
                    <NavButton
                      active={
                        page.kind === "settings" && activeSettingsTab === "sync"
                      }
                      icon="refresh"
                      label={t("settings.tabs.sync")}
                      onClick={() =>
                        navigate({ kind: "settings", tab: "sync" })
                      }
                    />
                    <NavButton
                      active={
                        page.kind === "settings" &&
                        activeSettingsTab === "metadata"
                      }
                      icon="scanText"
                      label={t("settings.tabs.metadata")}
                      onClick={() =>
                        navigate({ kind: "settings", tab: "metadata" })
                      }
                    />
                  </div>

                  <Separator className="mx-2 my-2 bg-sidebar-border data-[orientation=horizontal]:w-auto [@media(max-height:680px)]:my-1.5" />

                  <div
                    className="flex flex-col gap-1"
                    role="group"
                    aria-label={t("nav.settingsGroups.toolsVersion")}
                  >
                    <NavButton
                      active={page.kind === "about"}
                      badge={updateStatusLabel}
                      badgeTone={
                        updateNoticeKind === "error" ? "warning" : "primary"
                      }
                      icon="about"
                      label={t("nav.about")}
                      onClick={() => navigate({ kind: "about" })}
                    />
                  </div>
                </>
              )}
              {isWebEdition ? (
                <div className="mt-2 sidebar-collapsed:hidden">
                  <ConsoleLogout />
                </div>
              ) : null}
            </nav>
          ) : (
            <nav
              id="sidebar-navigation"
              className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto"
              aria-label={t("nav.main")}
              data-mode="main"
              data-slot="sidebar-navigation"
            >
              <div
                className="flex flex-col gap-0.5"
                role="group"
                aria-label={t("nav.workspace")}
              >
                <NavButton
                  active={overviewSectionActive}
                  icon="home"
                  label={t("nav.overview")}
                  onClick={() => navigate({ kind: "overview" })}
                />
                <NavButton
                  active={page.kind === "records"}
                  icon="activity"
                  label={t("nav.records")}
                  onClick={() => navigate({ kind: "records" })}
                />
                <NavButton
                  active={page.kind === "safety"}
                  badge={lowConfidenceNotice ?? modelUpdateNotice}
                  badgeTone={lowConfidenceNotice ? "warning" : "primary"}
                  icon="shield"
                  label={t("nav.safety")}
                  onClick={() => navigate({ kind: "safety" })}
                />
                {!isWebEdition ? (
                  <NavButton
                    active={page.kind === "credentialBroker"}
                    icon="lock"
                    label={t("broker.tab")}
                    onClick={() => navigate({ kind: "credentialBroker" })}
                  />
                ) : null}
                {!isWebEdition ? (
                  <NavButton
                    active={page.kind === "devices"}
                    badge={
                      updatablePeers
                        ? t("connect.updatableCount", { count: updatablePeers })
                        : undefined
                    }
                    badgeTone="primary"
                    count={updatablePeers}
                    icon="devices"
                    label={t("nav.devices")}
                    onClick={() => navigate({ kind: "devices" })}
                  />
                ) : null}
              </div>

              <Separator className="mx-2 my-2 bg-sidebar-border data-[orientation=horizontal]:w-auto [@media(max-height:680px)]:my-1" />

              <div
                className="flex flex-col gap-0.5"
                role="group"
                aria-label={t("nav.gatewayGroup")}
              >
                <NavButton
                  active={serviceSectionActive}
                  icon="server"
                  label={t("nav.services")}
                  onClick={() => navigate({ kind: "list" })}
                />
                <NavButton
                  active={page.kind === "tokens"}
                  icon="key"
                  label={t("nav.tokens")}
                  onClick={() => navigate({ kind: "tokens" })}
                />
                <NavButton
                  active={page.kind === "routing"}
                  icon="route"
                  label={t("nav.routing")}
                  onClick={() => navigate({ kind: "routing" })}
                />
              </div>

              <Separator className="mx-2 my-2 bg-sidebar-border data-[orientation=horizontal]:w-auto [@media(max-height:680px)]:my-1" />

              <div
                className="flex flex-col gap-0.5"
                role="group"
                aria-label={t("nav.ecosystemGroup")}
              >
                <NavButton
                  active={page.kind === "agentTools"}
                  badge={skillNotice}
                  badgeTone="primary"
                  count={skillCount}
                  icon="bot"
                  label={t("nav.agentTools")}
                  onClick={() => navigate({ kind: "agentTools" })}
                />
                <NavButton
                  active={page.kind === "acpRelay"}
                  badge={
                    acpPending
                      ? t("acpRelay.pending", { count: acpPending })
                      : undefined
                  }
                  badgeTone="warning"
                  count={acpPending}
                  icon="relay"
                  label={t("acpRelay.title")}
                  onClick={() => navigate({ kind: "acpRelay" })}
                />
                <div className="flex items-center gap-0.5">
                  <NavButton
                    active={page.kind === "plugins"}
                    className="min-w-0 flex-1"
                    icon="blocks"
                    label={t("nav.plugins")}
                    onClick={() => navigate({ kind: "plugins" })}
                  />
                  {canTogglePluginPages ? (
                    <IconButton
                      aria-expanded={showPluginPages}
                      className="size-7 shrink-0 text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-foreground sidebar-collapsed:hidden"
                      label={t("nav.pluginPagesToggle")}
                      onClick={() =>
                        setPluginPagesExpanded((expanded) => !expanded)
                      }
                      type="button"
                    >
                      {showPluginPages ? (
                        <ChevronDown aria-hidden="true" className="size-3.5" />
                      ) : (
                        <ChevronRight aria-hidden="true" className="size-3.5" />
                      )}
                    </IconButton>
                  ) : null}
                </div>
                {showPluginPages
                  ? pluginPages.map((entry) => (
                      <NavButton
                        active={
                          page.kind === "pluginPage" && page.entry === entry.id
                        }
                        icon="blocks"
                        key={entry.id}
                        label={entry.title ?? entry.pluginName}
                        onClick={() =>
                          navigate({ kind: "pluginPage", entry: entry.id })
                        }
                        sub
                      />
                    ))
                  : null}
                {!isWebEdition && hasDesktopToys() ? (
                  <NavButton
                    active={page.kind === "desktopToys"}
                    icon="smile"
                    label={t("nav.desktopToys")}
                    onClick={() => navigate({ kind: "desktopToys" })}
                  />
                ) : null}
              </div>
            </nav>
          )}

          <div className="mx-1 mt-2 flex shrink-0 flex-col gap-1.5 border-t border-sidebar-border pt-2 text-text-secondary sidebar-collapsed:mx-0">
            {!inSettingsMode && !isWebEdition && updateNoticeKind ? (
              <Button
                aria-label={updateStatusLabel}
                className={cn(
                  "h-7 w-full justify-start gap-1.5 rounded-md px-2.5 text-xs font-medium sidebar-collapsed:hidden",
                  updateNoticeKind === "error"
                    ? "bg-warning-wash text-warning-foreground hover:bg-warning-wash/80"
                    : "bg-accent text-accent-foreground hover:bg-accent/80",
                )}
                data-slot="sidebar-update-banner"
                onClick={() => navigate({ kind: "about" })}
                title={updateStatusLabel}
                type="button"
                variant="ghost"
              >
                <ArrowUp aria-hidden="true" className="size-3.5 shrink-0" />
                <span className="truncate">{updateBannerLabel}</span>
                <span
                  aria-label={updateStatusLabel}
                  className="sr-only"
                  role="status"
                />
                <ArrowRight
                  aria-hidden="true"
                  className="ml-auto size-3.5 shrink-0"
                />
              </Button>
            ) : null}
            <div className="flex min-h-9 items-center gap-0.5 sidebar-collapsed:flex-col sidebar-collapsed:gap-1">
              <span
                aria-label={t("nav.gatewayStatus", { status: statusLabel })}
                title={t("nav.gatewayStatus", { status: statusLabel })}
                className={cn(
                  "flex min-w-0 flex-1 gap-1.5 sidebar-collapsed:flex-none",
                  stackedGatewayStatus ? "items-start" : "items-center",
                )}
              >
                <span className="grid size-4 shrink-0 place-items-center">
                  <StatusDot tone={statusTone} />
                </span>
                <span
                  className={cn(
                    "min-w-0 sidebar-collapsed:hidden",
                    stackedGatewayStatus ? "grid" : "flex items-baseline gap-1",
                  )}
                >
                  <strong
                    className={cn(
                      "text-sm font-medium text-foreground",
                      stackedGatewayStatus
                        ? "truncate"
                        : "shrink-0 whitespace-nowrap",
                    )}
                  >
                    {t("nav.gateway")}
                  </strong>
                  <small className="truncate text-xs">{statusLabel}</small>
                </span>
              </span>
              {!inSettingsMode ? (
                <IconButton
                  className="relative size-7 text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-foreground focus-visible:text-sidebar-foreground"
                  data-slot="sidebar-settings-button"
                  label={t("nav.settings")}
                  onClick={() => navigate({ kind: "settings", tab: "general" })}
                  type="button"
                >
                  <Settings
                    aria-hidden="true"
                    className="size-4"
                    strokeWidth={1.6}
                  />
                  {settingsNoticeLabel ? (
                    <span
                      aria-label={settingsNoticeLabel}
                      className={cn(
                        "absolute top-1 right-1 size-1.5 rounded-full",
                        settingsNoticeTone === "warning"
                          ? "bg-warning"
                          : "bg-primary",
                      )}
                      role="status"
                      title={settingsNoticeLabel}
                    />
                  ) : null}
                </IconButton>
              ) : null}
              <IconButton
                type="button"
                className="size-7 text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-foreground focus-visible:text-sidebar-foreground"
                label={t(sidebarCollapsed ? "nav.expand" : "nav.collapse")}
                aria-expanded={!sidebarCollapsed}
                aria-controls="sidebar-navigation"
                onClick={() => setSidebarCollapsed((collapsed) => !collapsed)}
              >
                <PanelLeft
                  aria-hidden="true"
                  className="size-4"
                  strokeWidth={1.6}
                />
              </IconButton>
            </div>
          </div>
        </aside>
      }
    >
      <WorkspaceSnapshotProvider
        sessionKey={coreSessionKey}
        connectSyncRefreshKey={connectSyncRefreshKey}
      >
        <ValueTransition
          asChild
          valueKey={page.kind === "edit" ? `edit:${page.serviceId}` : page.kind}
          initialOpacity={0}
          duration={280}
        >
          <main
            className={cn(
              "@container/workspace-surface h-full min-h-0 w-full min-w-0 px-8 pt-[var(--workspace-top)] pb-6 max-[960px]:px-5 [@media(max-height:680px)]:pb-3",
              "flex flex-col",
              [
                "about",
                "overview",
                "modelStats",
                "list",
                "subscriptionAccounts",
                "create",
                "edit",
                "tokens",
                "records",
                "safety",
                "routing",
                "devices",
                "agentTools",
                "credentialBroker",
                "acpRelay",
                "plugins",
                "pluginPage",
                "settings",
              ].includes(page.kind)
                ? "overflow-hidden"
                : "overflow-y-auto overscroll-none",
            )}
            data-page={page.kind}
            data-slot="workspace"
          >
            {!isWebEdition && onboarding.active && page.kind !== "overview" ? (
              <div
                className="mb-2 flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-1 text-xs text-muted-foreground"
                data-slot="onboarding-return"
              >
                <span>
                  {t("onboarding.inProgress")} ·{" "}
                  {t(
                    [
                      "onboarding.serviceTitle",
                      "onboarding.tokenTitle",
                      "onboarding.clientTitle",
                      "onboarding.skillsTitle",
                    ][onboarding.step],
                  )}
                </span>
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => navigate({ kind: "overview" })}
                >
                  {t("onboarding.return")}
                </Button>
              </div>
            ) : null}
            {!isWebEdition && page.kind === "overview" && onboarding.active ? (
              <GettingStarted
                conversionEngine={snapshot?.capabilities?.conversion_engine}
                onboarding={onboarding}
                onSkillStatus={onSkillStatus}
                catalog={catalog}
                tokenCatalog={tokenCatalog}
                snapshot={snapshot}
                usage={usage}
                isReady={isReady}
                isRestarting={isRestarting}
                onAddService={() => setServiceKindPickerOpen(true)}
                onManageServices={() => navigate({ kind: "list" })}
                onManageTokens={() => navigate({ kind: "tokens" })}
                onOpenRecords={() => navigate({ kind: "records" })}
                onRefresh={() => {
                  void refreshServices();
                  void refreshAccessTokens();
                  void refreshUsage();
                }}
                onRestart={() => void handleRestart()}
              />
            ) : page.kind === "overview" ? (
              <Overview
                catalog={catalog}
                copyState={copyState}
                coreSessionKey={coreSessionKey}
                isNativeApp={isNativeApp}
                isReady={isReady}
                isRestarting={isRestarting}
                onAddService={() => setServiceKindPickerOpen(true)}
                onCopy={(value) => void copyValue(value)}
                onManageServices={() => navigate({ kind: "list" })}
                onManageTokens={() => navigate({ kind: "tokens" })}
                onOpenOnboarding={isWebEdition ? undefined : onboarding.open}
                showOnboardingHint={!isWebEdition && onboarding.showResumeHint}
                onDismissOnboardingHint={onboarding.dismissResumeHint}
                onOpenModelStats={(model) =>
                  navigate({ kind: "modelStats", model })
                }
                onOpenRecords={(target) =>
                  // A chart bar can narrow the overview range to a day or hour.
                  navigate({
                    kind: "records",
                    target: { range: usageRange, ...target },
                  })
                }
                onOpenService={(serviceId) =>
                  navigate({ kind: "edit", serviceId })
                }
                onRefreshServices={() => void refreshServices()}
                onRefresh={() => {
                  void refreshUsage();
                  void refreshServices({ silent: true });
                  void refreshAccessTokens({ silent: true });
                }}
                onRestart={() => void handleRestart()}
                onUsageRangeChange={setUsageRange}
                snapshot={snapshot}
                tokenCatalog={tokenCatalog}
                usage={usage}
                usageRange={usageRange}
              />
            ) : page.kind === "modelStats" ? (
              <ModelStats
                catalog={catalog}
                coreSessionKey={coreSessionKey}
                initialModel={page.model}
                isReady={isReady}
                onBack={() => navigate({ kind: "overview" })}
                onOpenRecords={(target) =>
                  navigate({
                    kind: "records",
                    target: { range: usageRange, ...target },
                  })
                }
                onRefreshUsage={() => void refreshUsage()}
                onUsageRangeChange={setUsageRange}
                usage={usage}
                usageRange={usageRange}
              />
            ) : page.kind === "tokens" ? (
              <AccessTokenManager
                onDirtyChange={dirty.tokens}
                conversionEngine={snapshot?.capabilities?.conversion_engine}
                catalog={tokenCatalog}
                coreSessionKey={coreSessionKey}
                inferenceURL={snapshot?.ready?.client_inference_url ?? ""}
                isReady={isReady}
                onRefresh={() => void refreshAccessTokens()}
                onTokenCreated={handleTokenCreated}
                onTokenDeleted={handleTokenDeleted}
                onTokenUpdated={handleTokenUpdated}
                services={catalog.items}
                servicesReady={catalog.status === "ready" && !catalog.stale}
              />
            ) : page.kind === "safety" ? (
              <SafetyPolicy
                onDirtyChange={dirty.safety}
                onRegexDirtyChange={dirty.regex}
                coreSessionKey={coreSessionKey}
                initialView={page.view}
                isReady={isReady}
                onGuardLowConfidenceChange={lowConfidence.setWarning}
                onInstallPlaceholderSkill={() =>
                  setInstallSkill("redaction-placeholders")
                }
              />
            ) : page.kind === "records" ? (
              <RequestRecords
                onDirtyChange={dirty.records}
                accessTokens={tokenCatalog.items}
                accessTokensReady={tokenCatalog.status === "ready"}
                coreSessionKey={coreSessionKey}
                services={catalog.items}
                isReady={isReady}
                target={page.target}
              />
            ) : page.kind === "routing" ? (
              <RouteManager
                services={catalog.items}
                isReady={isReady}
                onDirtyChange={handleEditorDirtyChange}
                onRefreshServices={() => void refreshServices()}
              />
            ) : page.kind === "devices" ? (
              <ConnectDevices
                onOpenSyncSettings={() =>
                  navigate({ kind: "settings", tab: "sync" })
                }
                onOpenUpdates={() => navigate({ kind: "about" })}
              />
            ) : page.kind === "credentialBroker" ? (
              <CredentialBrokerPanel
                onInstall={() => setInstallSkill("astrlink-private-input")}
              />
            ) : page.kind === "agentTools" ? (
              isWebEdition ? (
                <WebAgentTools
                  onACP={() => navigate({ kind: "acpRelay", view: "setup" })}
                />
              ) : (
                <AgentDebugSettings
                  onStatus={onSkillStatus}
                  onBroker={() => navigate({ kind: "credentialBroker" })}
                />
              )
            ) : page.kind === "acpRelay" ? (
              <ACPRelayPanel
                onDirtyChange={dirty.roles}
                isReady={isReady}
                request={page}
                onPendingChange={setACPPending}
                onDelegateInstalled={(status) =>
                  onSkillStatus(status, "acp-delegate")
                }
              />
            ) : page.kind === "plugins" ? (
              <PluginManager
                onDirtyChange={dirty.plugins}
                coreSessionKey={coreSessionKey}
                isReady={isReady}
                open={page.plugin}
                onAddProvider={(plugin) =>
                  navigate({ kind: "create", serviceKind: "plugin", plugin })
                }
                onOpenService={(serviceId) =>
                  navigate({ kind: "edit", serviceId })
                }
                services={catalog.items}
                visit={page}
              />
            ) : page.kind === "pluginPage" ? (
              <PluginPage entry={page.entry} />
            ) : page.kind === "desktopToys" ? (
              <DesktopToysPage />
            ) : page.kind === "about" ? (
              <About
                snapshot={updates.snapshot}
                onSnapshot={updates.accept}
                loadError={updates.error}
                hasUnsavedChanges={() => activity.has()}
              />
            ) : page.kind === "settings" && isWebEdition ? (
              <WebSettings coreSessionKey={coreSessionKey} isReady={isReady} />
            ) : page.kind === "settings" ? (
              <SettingsCenter
                tab={page.tab ?? "general"}
                onOpenConnect={() => navigate({ kind: "devices" })}
                localDataNotice={
                  <LocalDataNotice
                    coreSessionKey={coreSessionKey}
                    dismissed={localDataDismissed}
                    onDismiss={() => setLocalDataDismissed(true)}
                    onOpenServices={() => navigate({ kind: "list" })}
                  />
                }
                onCoreSnapshot={setSnapshot}
                onDirtyChange={handleEditorDirtyChange}
                snapshot={snapshot}
              />
            ) : (
              <ServiceManager
                catalogError={catalog.error}
                catalogStatus={catalog.status}
                conversionEngine={snapshot?.capabilities?.conversion_engine}
                inferenceURL={snapshot?.ready?.client_inference_url ?? ""}
                isReady={isReady}
                onDirtyChange={handleEditorDirtyChange}
                onRefresh={() => void refreshServices()}
                onServiceRemoved={handleServiceRemoved}
                onServiceSaved={handleServiceSaved}
                accessTokens={tokenCatalog.items}
                onViewChange={(next) => navigate(next)}
                onLocalImport={startLocalImport}
                protocols={protocols}
                services={catalog.items}
                view={page}
              />
            )}
          </main>
        </ValueTransition>
      </WorkspaceSnapshotProvider>
      <PluginUiLoader
        isReady={isReady}
        onNavigate={(plugin, to) => navigate(pluginTarget(plugin, to))}
        sessionKey={coreSessionKey}
      />
      <ServiceKindPickerDialog
        onLocalImport={startLocalImport}
        onOpenChange={setServiceKindPickerOpen}
        onSelect={(serviceKind, plugin, initialConnection) =>
          navigate({
            kind: "create",
            serviceKind,
            ...(plugin ? { plugin } : {}),
            ...(initialConnection ? { initialConnection } : {}),
          })
        }
        open={serviceKindPickerOpen}
        services={catalog.items}
      />
      <ConfirmDialog
        cancelLabel={t("common.continueEditing")}
        confirmLabel={t("common.discardAndLeave")}
        description={<p>{t("app.unsavedBody")}</p>}
        onCancel={() => setPendingPage(null)}
        onConfirm={confirmPendingNavigation}
        open={pendingPage !== null}
        title={t("common.discardUnsaved")}
      />
      {installSkill && (
        <QuickSkillInstall
          skill={installSkill}
          onClose={() => setInstallSkill(null)}
          onStatus={onSkillStatus}
        />
      )}
      <RawKeyReplacedGate
        onStatus={rawSealing.setStatus}
        status={rawSealing.status}
      />
      {providerImport.active && (
        <ProviderImportDialog
          key={providerImport.active.id}
          id={providerImport.active.id}
          plan={providerImport.active.plan}
          onAdded={handleProviderImported}
          onClose={providerImport.close}
        />
      )}
      {localImportOpen && (
        <LocalImportDialog
          onClose={() => setLocalImportOpen(false)}
          onImported={rememberService}
          protocols={protocols}
          services={catalog.items}
        />
      )}
    </AppShell>
  );
}
