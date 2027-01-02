// @vitest-environment happy-dom

import {
  browserUpdateSnapshot,
  type UpdateSnapshot,
  defaultUpdatePreferences,
} from "./update-model";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defaultSyncConfig } from "./sync-model";
import { setConnectTransportForTest } from "./connect-bridge";
import { disabledConnectSnapshot, localDevice } from "./connect-model";
import { applyLocale } from "./i18n";
import { emptyModelStats } from "./model-stats-model";
import { emptyUsageSummary, emptyUsageTotals } from "./usage-range";

const bridgeMocks = vi.hoisted(() => ({
  builtinToolAction: vi.fn().mockResolvedValue({ configured: false }),
  cancelPrivacyModelInstallation: vi.fn(),
  createAccessToken: vi.fn(),
  createService: vi.fn(),
  deleteAccessToken: vi.fn(),
  deleteService: vi.fn(),
  deletePrivacyModelInstallation: vi.fn(),
  getAgentDebugStatus: vi.fn(),
  getAuditSettings: vi.fn(),
  getCoreStatus: vi.fn(),
  listenProviderImport: vi.fn(async () => () => {}),
  getPendingProviderImport: vi.fn(async () => null),
  // A browser test has no native window to fit to the overview.
  hasNativeBridge: () => false,
  getLocalDataStatus: vi.fn(),
  getPreferences: vi.fn(),
  getPetVisibility: vi.fn(async () => ({ hidden_until: 0, fullscreen: false })),
  listenPetVisibilityChanged: vi.fn(async () => () => {}),
  getSyncConfig: vi.fn(),
  getSyncStatus: vi.fn(),
  getTrayState: vi
    .fn()
    .mockRejectedValue(new Error("tray unavailable in tests")),
  trayAction: vi.fn().mockRejectedValue(new Error("tray unavailable in tests")),
  getImageCompressionTotals: vi
    .fn()
    .mockRejectedValue(new Error("totals unavailable in tests")),
  getRoutingSettings: vi.fn(),
  getServiceOrder: vi
    .fn()
    .mockResolvedValue({ service_ids: [], etag: '"order"' }),
  updateServiceOrder: vi.fn(),
  installAgentDebug: vi.fn(),
  isCCSwitchInstalled: vi.fn().mockResolvedValue(false),
  applyClientConfigs: vi.fn(),
  checkClientProxy: vi.fn(),
  getClientCatalog: vi.fn(),
  openClientImportLink: vi.fn(),
  previewClientConfigChanges: vi.fn(),
  removeClientConfig: vi.fn(),
  getClientConfigStatus: vi.fn().mockResolvedValue({
    clients: [],
    wsl_unchecked: [],
    wsl_localhost: false,
  }),
  previewClientConfigSnippet: vi
    .fn()
    .mockResolvedValue([{ path: "~/.claude/settings.json", contents: "{}" }]),
  copyClientConfigSnippet: vi.fn(),
  uninstallAgentDebug: vi.fn(),
  getService: vi.fn(),
  getServiceAuthorization: vi.fn(),
  getServiceUsage: vi.fn(),
  resetServiceUsage: vi.fn(),
  getPrivacyModelCatalog: vi.fn(),
  getPrivacyModelInstallation: vi.fn(),
  getPrivacyPolicy: vi.fn(),
  getRequestAuditContent: vi.fn(),
  getRequestConversationContent: vi.fn(),
  installPrivacyModel: vi.fn(),
  listAccessTokens: vi.fn(),
  listAccessTokenUsage: vi.fn().mockResolvedValue({ items: [] }),
  listServices: vi.fn(),
  getServicePackages: vi.fn().mockResolvedValue([]),
  updateServicePackage: vi.fn(),
  updateServicePackageStrategy: vi.fn(),
  PACKAGE_STRATEGIES: ["auto", "preferred", "soonest_reset", "most_remaining"],
  listPrivacyModelInstallations: vi.fn(),
  listPrivacyPolicies: vi.fn(),
  listPlugins: vi.fn(async () => ({ plugins: [] })),
  listRequestRecords: vi.fn(),
  getModelStats: vi.fn(),
  getUsageSummary: vi.fn(),
  listRequestSessions: vi.fn(),
  getRequestActivity: vi.fn(async () => ({
    now: new Date().toISOString(),
    calls: [],
  })),
  getRequestSession: vi.fn(),
  getSessionMetadata: vi.fn(async () => ({ values: {} })),
  getSessionPlugins: vi.fn(async () => []),
  updatePluginHostSettings: vi.fn(async () => ({
    paused: false,
    language: "zh-CN",
  })),
  listMetadataAttributes: vi.fn(async () => []),
  probePrivacyModel: vi.fn(),
  purgeRequestRecords: vi.fn(),
  copyAccessToken: vi.fn(),
  restartCore: vi.fn(),
  startCore: vi.fn(),
  stopCore: vi.fn(),
  updatePreferences: vi.fn(),
  updateAuditSettings: vi.fn(),
  updateService: vi.fn(),
  updatePrivacyPolicy: vi.fn(),
  deleteRequestRecord: vi.fn(),
  getRequestRecord: vi.fn(),
  beginServiceAuthorization: vi.fn(),
  cancelServiceAuthorization: vi.fn(),
  clearServiceKeyRisk: vi.fn(),
  clearServiceRisk: vi.fn(),
  listServiceRiskEvents: vi.fn(),
  logoutService: vi.fn(),
  openAuthorizationURL: vi.fn(),
  probeDraftServiceModels: vi.fn(),
  probeServiceModels: vi.fn(),
  getRawSealingStatus: vi.fn(),
  listenRawSealingChanged: vi.fn(async () => () => {}),
  listenACPPermissions: vi.fn(async () => () => {}),
  getRelayEditors: vi.fn(async () => []),
  relayClient: vi.fn(async () => ({ state: "ready" })),
  getRelayStatus: vi.fn().mockResolvedValue({
    instance: "default",
    agents: [],
    candidates: [],
    turns: [],
  }),
  lockRaw: vi.fn(),
  setRawPassword: vi.fn(),
  unlockRaw: vi.fn(),
  setMainWindowUnsaved: vi.fn().mockResolvedValue(undefined),
  takeTrayNavigation: vi.fn().mockResolvedValue(null),
}));

const updateMocks = vi.hoisted(() => ({
  get: vi.fn(),
  listen: vi.fn(),
  info: vi.fn(),
  warning: vi.fn(),
  dismiss: vi.fn(),
}));
vi.mock("./update-bridge", () => ({
  getAppUpdateStatus: updateMocks.get,
  getAppUpdateHistory: vi.fn().mockResolvedValue([]),
  listenAppUpdates: updateMocks.listen,
  checkAppUpdate: vi.fn(),
  downloadAppUpdate: vi.fn(),
  installAppUpdate: vi.fn(),
  saveUpdatePreferences: vi.fn(),
}));
vi.mock("sonner", async (importOriginal) => {
  const original = await importOriginal<typeof import("sonner")>();
  return {
    ...original,
    toast: {
      ...original.toast,
      info: updateMocks.info,
      warning: updateMocks.warning,
      dismiss: updateMocks.dismiss,
    },
  };
});

vi.mock("./bridge", () => bridgeMocks);

const eventMocks = vi.hoisted(() => ({ listen: vi.fn() }));
vi.mock("./native-host/event", () => ({ listen: eventMocks.listen }));

// The desktop platform reads as set: the pages that depend on it show,
// while the host's commands and events stay mocked.
const presence = vi.hoisted(() => ({ native: false }));
vi.mock("./native-host/presence", () => ({
  hasNativeHost: () => presence.native,
}));

const modelUpdate = vi.hoisted(() => ({
  current: null as
    | import("./use-privacy-model-update").PrivacyModelUpdate
    | null,
}));
vi.mock("./use-privacy-model-update", () => ({
  usePrivacyModelUpdate: () => modelUpdate.current,
}));

import App, { followTrayNavigation, trayNavigationTarget } from "./App";
import type { AppSnapshot } from "./core-model";
import {
  defaultDesktopToys,
  defaultTrayPreferences,
} from "./preferences-model";
import { defaultFailurePolicy } from "./failure-policy-model";
import { defaultPrivacyKindRules } from "./privacy-policy-model";
import { ONBOARDING_STORAGE_KEY } from "./use-onboarding";
import {
  SKILL_IDS,
  type AgentInstallStatus,
  type AgentSkillId,
} from "./agent-install-model";
import {
  ASTRLINK_GUARD_CATALOG_ID,
  ASTRLINK_GUARD_REPO_ID,
  GUARD_LOW_CONFIDENCE_DISMISSED_KEY,
  GUARD_LOW_CONFIDENCE_TOAST_ID,
} from "./privacy-guard-confidence";
import { settleClosedLayer } from "./lib/test-layer-settle";
import {
  parseClientConfigOverview,
  type ClientCatalog,
  type ClientConfigItem,
  type ClientConfigOverview,
  type ClientConfigStatus,
} from "./client-config-model";
import { notify } from "./notify";

/**
 * Claude Code, the one client this computer has, set up by `tokenId`:
 * written by AstrLink, or pasted by hand from its manual setup.
 */
function claudeOverview(
  tokenId: string | null,
  setUp: "configured" | "manual" = "configured",
): ClientConfigOverview {
  const claude: ClientConfigStatus = {
    client: "claude",
    wsl: null,
    target: null,
    detected: true,
    home: "/Users/me",
    dir: "/Users/me/.claude",
    paths: ["/Users/me/.claude/settings.json"],
    exists: [tokenId !== null],
    state: tokenId === null ? "not_configured" : setUp,
    token_id: tokenId,
    models: {},
    notes: [],
    paste_since_unix: null,
    paste_into: [],
  };
  return {
    clients: [claude],
    wsl_unchecked: [],
    wsl_localhost: false,
    installed: [],
  };
}

/**
 * Makes writing a client report success and later status reads list what
 * the write named, like the host's config record.
 */
function recordClientWrites(): void {
  bridgeMocks.getClientConfigStatus.mockResolvedValue(claudeOverview(null));
  bridgeMocks.applyClientConfigs.mockImplementation(
    async ({
      tokenId,
      items,
    }: {
      tokenId: string;
      items: ClientConfigItem[];
    }) => {
      bridgeMocks.getClientConfigStatus.mockResolvedValue(
        claudeOverview(tokenId),
      );
      return {
        status: "done",
        results: items.map((item) => ({
          client: item.client,
          wsl: item.wsl,
          target: item.target,
          action: item.action,
          ok: true,
          error: null,
        })),
      };
    },
  );
}

function agentStatus(
  installed: readonly AgentSkillId[],
  codex: readonly AgentSkillId[] = installed,
): AgentInstallStatus {
  return {
    cli_binary:
      installed.includes("astrlink-debug") || codex.includes("astrlink-debug"),
    shared_paths: [],
    wsl_unchecked: [],
    tools: (["cursor", "codex"] as const).map((id) => ({
      id,
      wsl: null,
      detected: true,
      skills: SKILL_IDS.map((skill) => ({
        id: skill,
        installed: (id === "codex" ? codex : installed).includes(skill),
        preview_paths: [`/tmp/.${id}/skills/${skill}`],
      })),
      cli_access: id === "codex" ? "exec_policy" : "prompt",
      cli_access_installed: id === "codex" && codex.includes("astrlink-debug"),
      guard: id === "codex" ? "instructions" : "skill_only",
      guard_installed: id === "codex" && codex.includes("astrlink-debug"),
    })),
  };
}

/** The bootstrap token and one created later, listed newest first. */
const defaultToken = {
  id: "access_token_bootstrap",
  name: "默认令牌",
  hint: "astr_…B00T",
  source: "system_default",
  created_at: "2026-10-24T08:00:00Z",
};
const laptopToken = {
  id: "token_laptop",
  name: "Work laptop",
  hint: "astr_…L4PT",
  source: "user",
  created_at: "2026-10-25T08:00:00Z",
};

/** Lets the bridge calls a step started settle. */
async function settle(): Promise<void> {
  await act(async () => {
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
  });
}

function dialogButton(label: string): HTMLButtonElement {
  const match = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'),
  ].find((candidate) => candidate.textContent?.trim() === label);
  if (!match) throw new Error(`Missing dialog button: ${label}`);
  return match;
}

function dialogCheckbox(label: string): HTMLButtonElement {
  const match = document.querySelector<HTMLButtonElement>(
    `[role="dialog"] [role="checkbox"][aria-label="${label}"]`,
  );
  if (!match) throw new Error(`Missing dialog checkbox: ${label}`);
  return match;
}

function tokenRow(name: string): HTMLElement {
  const match = [
    ...document.querySelectorAll<HTMLElement>(
      '[data-testid="access-token-row"]',
    ),
  ].find((row) => row.textContent?.includes(name));
  if (!match) throw new Error(`Missing token row: ${name}`);
  return match;
}

const readySnapshot: AppSnapshot = {
  app_version: "0.1.0",
  phase: "ready",
  pid: 42,
  ready: {
    event: "ready",
    core_version: "0.1.0",
    control_api_version: "v1",
    protocol_contract_version: "v1",
    inference_url: "http://127.0.0.1:8317",
    client_inference_url: "http://localhost:8317",
    control_url: "http://127.0.0.1:43117",
  },
  health: { status: "ok" },
  version: {
    core_version: "0.1.0",
    control_api_version: "v1",
    protocol_contract_version: "v1",
    build_commit: "unknown",
  },
  capabilities: {
    protocol_contract_version: "v1",
    protocols: [
      {
        id: "openai.responses",
        phase: "alpha",
        primary: true,
        streaming: true,
      },
    ],
    plan_types: [
      {
        id: "native",
        available_in_alpha: true,
        uses_local_conversion: false,
      },
    ],
    conversion_engine: {
      name: "relaykit",
      version: null,
      available: false,
      edges: [],
    },
  },
  last_error: null,
  inference_port_fallback: null,
  inference_listen_active: null,
  restart_pending: false,
  recovery_attempt: 0,
  recovery_scheduled_in_ms: null,
};

function button(label: string): HTMLButtonElement {
  const match = [...document.querySelectorAll("button")].find(
    (candidate) =>
      (candidate.getAttribute("aria-label") ??
        candidate.textContent?.trim()) === label,
  );
  if (!(match instanceof HTMLButtonElement)) {
    throw new Error(`Missing button: ${label}`);
  }
  return match;
}

function workspaceHeading(): HTMLHeadingElement {
  const headings = [
    ...document.querySelectorAll<HTMLHeadingElement>(
      '[data-slot="workspace"] h1',
    ),
  ];
  if (headings.length !== 1) {
    throw new Error(`Expected one workspace heading, found ${headings.length}`);
  }
  return headings[0];
}

async function setInput(selector: string, value: string): Promise<void> {
  const input = document.querySelector<HTMLInputElement>(selector);
  if (!input) throw new Error(`Missing input: ${selector}`);
  const valueSetter = Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    "value",
  )?.set;
  if (!valueSetter) throw new Error("Missing HTMLInputElement value setter");
  await act(async () => {
    valueSetter.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

/** Picks a card in the open provider-type dialog. */
async function chooseKindCard(option: string): Promise<void> {
  const card = [
    ...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button'),
  ].find(
    (candidate) =>
      candidate.querySelector('[data-slot="dialog-picker-label"]')
        ?.textContent === option,
  );
  if (!card) throw new Error(`Missing API provider type: ${option}`);
  await act(async () => {
    card.click();
    await Promise.resolve();
  });
  // The closed dialog returns focus in a timeout. Let it land now: on a slow
  // runner it could land after a popover opens and close it as focus outside.
  await settleClosedLayer();
}

/** A raw password unless `overrides` says otherwise. */
function rawSealing(overrides: Record<string, unknown> = {}) {
  return {
    raw_available: true,
    configured: true,
    password_set: true,
    password_required: false,
    envelopes: ["password"],
    key_verified: true,
    unlocked: false,
    unlock_expires_at: null,
    unlock_idle_seconds: 900,
    retry_after_seconds: 0,
    password_min_length: 8,
    password_max_length: 128,
    ...overrides,
  };
}

/** Nothing opens the raw key yet: no password, no keychain key. */
const noRawPassword = rawSealing({
  raw_available: false,
  configured: false,
  password_set: false,
  password_required: true,
  envelopes: [],
  key_verified: false,
});

function proofDialog(): HTMLElement | null {
  return document.querySelector('[data-slot="proof-confirm-dialog"]');
}

async function pressEscape(): Promise<void> {
  await act(async () => {
    document.activeElement?.dispatchEvent(
      new KeyboardEvent("keydown", { bubbles: true, key: "Escape" }),
    );
  });
}

describe("tray navigation targets", () => {
  it("opens known pages and today's failed requests and ignores the rest", () => {
    expect(trayNavigationTarget("records")).toEqual({ kind: "records" });
    expect(trayNavigationTarget("settings")).toEqual({ kind: "settings" });
    // The pets page exists only where the pets do.
    expect(trayNavigationTarget("desktopToys")).toBeNull();
    window.__ASTRLINK_DESKTOP_PLATFORM__ = "windows";
    presence.native = true;
    // A Wayland session has no pets either.
    expect(trayNavigationTarget("desktopToys")).toBeNull();
    window.__ASTRLINK_DESKTOP_TOYS__ = true;
    try {
      expect(trayNavigationTarget("desktopToys")).toEqual({
        kind: "desktopToys",
      });
    } finally {
      delete window.__ASTRLINK_DESKTOP_PLATFORM__;
      delete window.__ASTRLINK_DESKTOP_TOYS__;
      presence.native = false;
    }
    expect(trayNavigationTarget("privacyOverview")).toEqual({
      kind: "safety",
      view: "overview",
    });
    expect(trayNavigationTarget("acpActivity")).toEqual({
      kind: "acpRelay",
      view: "activity",
    });
    const now = new Date(2026, 9, 12, 15, 30);
    expect(trayNavigationTarget("failedToday", now)).toEqual({
      kind: "records",
      target: {
        status: "failed",
        range: { from: "2026-10-12", to: "2026-10-12" },
      },
    });
    for (const payload of [
      "explode",
      "failed",
      "",
      null,
      3,
      { kind: "records" },
    ]) {
      expect(trayNavigationTarget(payload)).toBeNull();
    }
  });

  it("takes the page left before the window listened, then each one announced", async () => {
    let announce = () => {};
    eventMocks.listen.mockImplementationOnce(
      async (_event: string, handler: () => void) => {
        announce = handler;
        return () => {};
      },
    );
    bridgeMocks.takeTrayNavigation
      .mockResolvedValueOnce("records")
      .mockResolvedValueOnce("settings")
      .mockResolvedValueOnce(null);
    const open = vi.fn();
    const stop = followTrayNavigation(open);

    await vi.waitFor(() =>
      expect(open).toHaveBeenCalledWith({ kind: "records" }),
    );
    announce();
    await vi.waitFor(() =>
      expect(open).toHaveBeenLastCalledWith({ kind: "settings" }),
    );
    // Another take already answered this announcement.
    announce();
    await vi.waitFor(() =>
      expect(bridgeMocks.takeTrayNavigation).toHaveBeenCalledTimes(3),
    );
    expect(open).toHaveBeenCalledTimes(2);
    stop();
  });
});

describe("App workspace navigation", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    updateMocks.get.mockReset().mockResolvedValue(browserUpdateSnapshot());
    updateMocks.listen.mockReset().mockResolvedValue(() => {});
    updateMocks.info.mockReset();
    updateMocks.warning.mockReset();
    updateMocks.dismiss.mockReset();
    modelUpdate.current = null;

    localStorage.removeItem(ONBOARDING_STORAGE_KEY);
    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
    (
      globalThis as typeof globalThis & {
        IS_REACT_ACT_ENVIRONMENT?: boolean;
      }
    ).IS_REACT_ACT_ENVIRONMENT = true;
    vi.clearAllMocks();
    // The conversation reads the same content the audit mock serves.
    bridgeMocks.getRequestConversationContent.mockImplementation((id: string) =>
      bridgeMocks.getRequestAuditContent(id),
    );
    bridgeMocks.getLocalDataStatus.mockResolvedValue({
      unreadable_credentials: 0,
      unreadable_access_tokens: 0,
      audit_key_missing: false,
    });
    // A raw password is set, so the required dialog stays away (D11).
    bridgeMocks.getRawSealingStatus.mockResolvedValue(rawSealing());
    bridgeMocks.getRoutingSettings.mockResolvedValue({
      default_failure_policy: defaultFailurePolicy(),
      allow_unmatched_failover: false,
      strategy: "retry_first",
      max_attempts: 6,
    });
    bridgeMocks.getCoreStatus.mockResolvedValue(readySnapshot);
    bridgeMocks.listServices.mockResolvedValue({
      items: [
        {
          id: "service_gateway_01",
          name: "Primary gateway",
          kind: "newapi",
          enabled: true,
          models: ["gpt-5"],
          capabilities: [
            {
              protocol: "openai.responses",
              mode: "delegated",
              streaming: true,
            },
          ],
          http: {
            base_url: "https://gateway.example",
            auth: { scheme: "bearer" },
            credential_ref: "local://service/service_gateway_01",
          },
          created_at: "2026-07-28T08:00:00Z",
          updated_at: "2026-07-28T08:00:00Z",
        },
        {
          id: "service_codex_01",
          name: "Codex 订阅",
          kind: "codex_subscription",
          enabled: true,
          models: [],
          capabilities: [
            {
              protocol: "openai.responses",
              mode: "native",
              streaming: true,
            },
          ],
          subscription: {
            provider: "openai_codex",
            status: "disconnected",
          },
          created_at: "2026-07-28T08:00:00Z",
          updated_at: "2026-07-28T08:00:00Z",
        },
      ],
      next_cursor: null,
    });
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [
        {
          id: "token_01",
          name: "VS Code",
          hint: "astr_…K8Q2",
          created_at: "2026-07-24T10:30:00Z",
        },
      ],
      next_cursor: null,
    });
    bridgeMocks.getPrivacyPolicy.mockResolvedValue({
      policy: {
        id: "policy_privacy_default",
        name: "隐私保护",
        enabled: false,
        priority: 0,
        detector: "regex",
        local_model_id: null,
        min_confidence: 0.6,
        regex_source: "builtin",
        custom_regex_rules: [],
        request_action: "redact",
        response_action: "allow",
        response_restore: true,
        kind_rules: defaultPrivacyKindRules(),
        allowlist_rules: [],
        restore_tool_arguments: true,
        placeholder_notice: true,
        skip_tool_declarations: false,
        inspect_additional_tools: false,
        match: {},
      },
      etag: `"sha256:${"a".repeat(64)}"`,
    });
    bridgeMocks.getPrivacyModelCatalog.mockResolvedValue({
      items: [
        {
          id: "catalog_sheltron_ettin_32m",
          name: "Ettin Privacy 32M",
          summary: "轻量隐私检测模型。",
          source: "community",
          repo_id: "sheltron-ai/privacy-filter-ettin-32m",
          revision: "53d55aa8dbb28efaa4e9cf6b4b6015d00e43c088",
          license: "apache-2.0",
          languages: ["en"],
          adapter: "hf_token_classification",
          variants: [
            {
              id: "cpu_int8",
              name: "CPU INT8",
              quantization: "int8",
              bytes_total: 180_000_000,
              estimated_ram_bytes: 420_000_000,
              recommended: true,
              supported: true,
              unsupported_reason: null,
            },
          ],
        },
      ],
    });
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValue({ items: [] });
    bridgeMocks.getClientCatalog.mockResolvedValue({
      clients: [
        {
          id: "claude",
          name: "Claude Code",
          kind: "file",
          targets: [],
          protocols: ["anthropic.messages"],
          list: false,
        },
      ],
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue({
      clients: [],
      wsl_unchecked: [],
      wsl_localhost: false,
    });
    bridgeMocks.previewClientConfigChanges.mockResolvedValue({
      files: [],
      replaced: 0,
      restored: 0,
    });
    bridgeMocks.checkClientProxy.mockResolvedValue({
      client: { route: "direct" },
      numeric: null,
    });
    bridgeMocks.listRequestRecords.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    bridgeMocks.getUsageSummary.mockImplementation(async (window) => ({
      window,
      totals: {
        requests: 0,
        failed_requests: 0,
        input_tokens: 0,
        output_tokens: 0,
        total_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
      status_counts: {
        succeeded: 0,
        failed: 0,
        blocked: 0,
        cancelled: 0,
        pending: 0,
      },
      by_day: [],
      by_hour: [],
      by_hour_model: [],
      by_service: [],
      by_model: [],
      by_token: [],
      by_client: [],
      by_route: [],
      by_plugin: [],
      scanned_records: 0,
      capped: false,
    }));
    bridgeMocks.getModelStats.mockImplementation(async (model, window) =>
      emptyModelStats(model, window),
    );
    bridgeMocks.listRequestSessions.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    bridgeMocks.getServiceAuthorization.mockRejectedValue(
      new Error("no active authorization session"),
    );
    bridgeMocks.getAuditSettings.mockResolvedValue({
      request_body_enabled: false,
      response_content_enabled: false,
      request_body_max_bytes: 4096,
      response_content_max_bytes: 8192,
      metadata_retention_days: 30,
      content_retention_days: 7,
      agent_raw_access_enabled: true,
    });
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(
      agentStatus([], ["astrlink-debug"]),
    );
    container = document.createElement("div");
    document.body.append(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    localStorage.removeItem(ONBOARDING_STORAGE_KEY);
    localStorage.removeItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY);
    await act(async () => {
      root.unmount();
    });
    vi.restoreAllMocks();
    setConnectTransportForTest(null);
    await applyLocale("zh-CN");
    vi.useRealTimers();
    container.remove();
  });

  async function renderApp(): Promise<void> {
    await act(async () => {
      root.render(<App />);
      await Promise.resolve();
    });
    await act(async () => {
      await Promise.resolve();
    });
  }

  it.each([
    { revision: 3, pending: false, reads: 2 },
    { revision: 3, pending: true, reads: 2 },
    { revision: 0, pending: false, reads: 1 },
  ])(
    "handles a late first Connect snapshot (revision $revision, provider read pending: $pending)",
    async ({ revision, pending, reads }) => {
      let deliver!: () => void;
      setConnectTransportForTest({
        getConnectSnapshot: () =>
          new Promise((resolve) => {
            deliver = () =>
              resolve({
                ...disabledConnectSnapshot(),
                enabled: true,
                group_id: "group",
                key_gen: 1,
                sync_revision: revision,
              });
          }),
      });
      const { listServices, listAccessTokens } = bridgeMocks;
      let finish!: () => void;
      if (pending) {
        listServices.mockReturnValueOnce(
          new Promise((resolve) => {
            finish = () => resolve({ items: [] });
          }),
        );
      }
      await renderApp();
      expect(listServices).toHaveBeenCalledTimes(1);
      expect(listAccessTokens).toHaveBeenCalledTimes(1);
      await act(async () => deliver());
      if (pending) {
        expect(listServices).toHaveBeenCalledTimes(1);
        await act(async () => finish());
      }
      expect(listServices).toHaveBeenCalledTimes(reads);
      expect(listAccessTokens).toHaveBeenCalledTimes(reads);
    },
  );

  it("silently refreshes providers and tokens once per applied Connect snapshot", async () => {
    const initial = {
      ...disabledConnectSnapshot(),
      enabled: true,
      group_id: "group",
      key_gen: 1,
      sync_revision: 4,
    };
    const native = await import("./native-host/core");
    vi.spyOn(native, "isDesktopHost").mockReturnValue(true);
    vi.spyOn(native, "invoke").mockResolvedValue(initial);
    eventMocks.listen.mockResolvedValue(() => {});
    await renderApp();
    const emit = eventMocks.listen.mock.calls.find(
      ([name]) => name === "connect-snapshot-changed",
    )![1];
    const { listServices, listAccessTokens } = bridgeMocks;
    expect(listServices).toHaveBeenCalledTimes(1);
    expect(listAccessTokens).toHaveBeenCalledTimes(1);
    await act(async () => button("提供商").click());
    const [service] = (await listServices.mock.results[0].value).items;
    const [token] = (await listAccessTokens.mock.results[0].value).items;
    let finish!: (result: unknown) => void;
    listServices.mockReturnValueOnce(
      new Promise((resolve) => {
        finish = resolve;
      }),
    );
    listAccessTokens.mockResolvedValueOnce({
      items: [{ ...token, name: "Synced token" }],
    });

    const synced = { ...initial, sync_revision: 5 };
    await act(async () => emit({ payload: synced }));
    expect(listServices).toHaveBeenCalledTimes(2);
    expect(listAccessTokens).toHaveBeenCalledTimes(2);
    expect(button("刷新列表").disabled).toBe(false);
    expect(container.textContent).toContain("Primary gateway");
    await act(async () =>
      finish({ items: [{ ...service, name: "Synced provider" }] }),
    );
    expect(container.textContent).toContain("Synced provider");
    await act(async () => button("令牌").click());
    expect(container.textContent).toContain("Synced token");

    await act(async () => emit({ payload: { ...synced, paused: true } }));
    expect(listServices).toHaveBeenCalledTimes(2);
    expect(listAccessTokens).toHaveBeenCalledTimes(2);

    const rotated = { ...synced, key_gen: 2 };
    await act(async () => emit({ payload: rotated }));
    await act(async () =>
      emit({ payload: { ...rotated, group_id: "another-group" } }),
    );
    expect(listServices).toHaveBeenCalledTimes(4);
    expect(listAccessTokens).toHaveBeenCalledTimes(4);
    await act(async () => emit({ payload: disabledConnectSnapshot() }));
    expect(listServices).toHaveBeenCalledTimes(4);
    expect(listAccessTokens).toHaveBeenCalledTimes(4);
  });

  it("keeps a numeric update status in the Japanese devices navigation", async () => {
    const s = disabledConnectSnapshot();
    s.enabled = true;
    s.local_version = "1.2.0";
    s.peers = Array.from({ length: 12 }, (_, i) => ({
      ...localDevice(s),
      device_id: String(i),
      version: "1.0.0",
      allow_remote_update: true,
      install_capability: "unattended",
    }));
    setConnectTransportForTest({ getConnectSnapshot: async () => s });
    await renderApp();
    await act(async () => applyLocale("ja"));
    const badge = button("マイデバイス").querySelector("[role=status]");
    expect(badge?.textContent).toBe("12");
    expect(badge?.getAttribute("aria-label")).toBe(
      "12 台のデバイスで更新が可能です",
    );
  });

  it("places My Devices in the core group below Private input without a running Connect host", async () => {
    await renderApp();
    expect(button("隐私输入").nextElementSibling).toBe(button("我的设备"));
    await act(async () => button("我的设备").click());
    expect(workspaceHeading().textContent).toBe("我的设备");
    expect(button("我的设备").getAttribute("aria-current")).toBe("page");
    expect(
      container.querySelector('main[data-page="devices"]')?.className,
    ).toContain("overflow-hidden");
    expect(container.textContent).toContain("仅直连模式");
    expect(button("开始使用").disabled).toBe(true);
  });

  it("gives the desktop pets their own top-level item in the main sidebar, not inside settings", async () => {
    await renderApp();
    expect(() => button("桌宠")).toThrow();
    await act(async () => root.unmount());
    root = createRoot(container);

    window.__ASTRLINK_DESKTOP_PLATFORM__ = "linux";
    window.__ASTRLINK_DESKTOP_TOYS__ = true;
    presence.native = true;
    try {
      bridgeMocks.getPreferences.mockReturnValue(new Promise(() => {}));
      await renderApp();
      await act(async () => button("桌宠").click());
      expect(workspaceHeading().textContent).toBe("桌宠");
      expect(button("桌宠").getAttribute("aria-current")).toBe("page");
      await act(async () => button("设置").click());
      expect(
        container.querySelector('[data-slot="sidebar-navigation"]')
          ?.textContent,
      ).not.toContain("桌宠");
      expect(container.querySelector('[role="tablist"]')).toBeNull();
    } finally {
      delete window.__ASTRLINK_DESKTOP_PLATFORM__;
      delete window.__ASTRLINK_DESKTOP_TOYS__;
      presence.native = false;
    }
  });

  it("opens About inside settings mode independently of gateway readiness", async () => {
    await renderApp();
    await act(async () => button("设置").click());
    await act(async () => button("关于").click());
    expect(workspaceHeading().textContent).toBe("关于");
    expect(
      container.querySelector('[data-slot="about-update-panel"]'),
    ).not.toBeNull();
    const appUpdates = container.querySelector(
      '[data-slot="about-update-panel"]',
    )!;
    expect(appUpdates.querySelector("h2")?.textContent).toBe("AstrLink");
    expect(appUpdates.textContent).toContain("更新设置");
    const localClients = container.querySelector(
      '[data-slot="local-clients"]',
    )!;
    expect(appUpdates.contains(localClients)).toBe(false);
    expect(
      appUpdates.compareDocumentPosition(localClients) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).not.toBe(0);
    expect(container.querySelector('[role="tablist"]')).toBeNull();
  });

  it("keeps receiving updates across navigation, shows the main sidebar update banner, and routes notifications to About", async () => {
    let listener: ((snapshot: UpdateSnapshot) => void) | undefined;
    updateMocks.listen.mockImplementation(async (callback) => {
      listener = callback;
      return () => {};
    });
    await renderApp();
    await act(async () => button("设置").click());
    await act(async () => button("关于").click());
    await act(async () => button("返回 AstrLink").click());
    const ready: UpdateSnapshot = {
      ...browserUpdateSnapshot(),
      revision: 2,
      phase: "ready",
      release: {
        version: "1.1.0",
        notes: "New release",
        published_at: null,
        url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.1.0",
      },
    };
    await act(async () => listener!(ready));
    expect(updateMocks.info).toHaveBeenCalledOnce();
    const banner = container.querySelector<HTMLButtonElement>(
      '[data-slot="sidebar-update-banner"]',
    );
    expect(banner?.textContent).toContain("1.1.0");
    expect(button("设置").querySelector('[role="status"]')).not.toBeNull();
    await act(async () => listener!({ ...ready, revision: 3 }));
    expect(updateMocks.info).toHaveBeenCalledOnce();
    await act(async () => updateMocks.info.mock.calls[0][1].action.onClick());
    expect(workspaceHeading().textContent).toBe("关于");
    expect(button("关于").querySelector('[role="status"]')).not.toBeNull();
    expect(container.textContent).toContain("1.1.0");
    // Late command results must not overwrite a newer event.
    await act(async () =>
      listener!({ ...ready, revision: 1, phase: "downloading" }),
    );
    expect(container.textContent).toContain("更新已就绪");
  });

  it("announces downloads and manual upgrades that wait on the operator", async () => {
    let listener: ((snapshot: UpdateSnapshot) => void) | undefined;
    updateMocks.listen.mockImplementation(async (callback) => {
      listener = callback;
      return () => {};
    });
    await renderApp();
    const release = {
      version: "1.1.0",
      notes: "New release",
      published_at: null,
      url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.1.0",
    };
    const base = browserUpdateSnapshot();
    // Automatic download moves on to "ready" by itself; nothing to announce yet.
    await act(async () =>
      listener!({ ...base, revision: 2, phase: "available", release }),
    );
    expect(updateMocks.info).not.toHaveBeenCalled();
    expect(
      container.querySelector('[data-slot="sidebar-update-banner"]'),
    ).toBeNull();
    expect(button("设置").querySelector('[role="status"]')).toBeNull();
    const waiting: UpdateSnapshot = {
      ...base,
      revision: 3,
      phase: "available",
      release,
      preferences: { ...base.preferences, auto_download: false },
    };
    await act(async () => listener!(waiting));
    expect(updateMocks.info).toHaveBeenCalledOnce();
    expect(updateMocks.info.mock.calls[0][0]).toContain("可以下载");
    expect(
      button("设置")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label"),
    ).toBe("发现新版本");
    // A periodic re-check of the same version stays quiet.
    await act(async () => listener!({ ...waiting, revision: 4 }));
    expect(updateMocks.info).toHaveBeenCalledOnce();
    await act(async () =>
      listener!({
        ...base,
        revision: 5,
        phase: "manual",
        release: { ...release, version: "1.2.0" },
      }),
    );
    expect(updateMocks.info).toHaveBeenCalledTimes(2);
    expect(updateMocks.info.mock.calls[1][0]).toContain("版本页面");
    expect(
      button("设置")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label"),
    ).toBe("有新版本可用");
    // Clicking the sidebar update banner jumps straight to About inside settings mode.
    await act(async () =>
      container
        .querySelector<HTMLButtonElement>('[data-slot="sidebar-update-banner"]')
        ?.click(),
    );
    expect(workspaceHeading().textContent).toBe("关于");
    expect(
      button("关于")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label"),
    ).toBe("有新版本可用");
  });

  it("announces a failed automatic download once and opens its recovery details", async () => {
    let listener: ((snapshot: UpdateSnapshot) => void) | undefined;
    updateMocks.listen.mockImplementation(async (callback) => {
      listener = callback;
      return () => {};
    });
    await renderApp();
    const base = browserUpdateSnapshot();
    await act(async () =>
      listener!({
        ...base,
        revision: 1,
        phase: "error",
        error_code: "network",
      }),
    );
    expect(updateMocks.info).not.toHaveBeenCalled();
    const failed: UpdateSnapshot = {
      ...base,
      revision: 2,
      phase: "error",
      error_code: "download",
      release: {
        version: "1.1.0",
        notes: "New release",
        published_at: null,
        url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.1.0",
      },
    };
    await act(async () => listener!(failed));
    expect(updateMocks.info).toHaveBeenCalledOnce();
    expect(updateMocks.info.mock.calls[0][0]).toContain("1.1.0 更新未完成");
    expect(
      button("设置")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label"),
    ).toBe("更新失败");
    await act(async () =>
      listener!({
        ...failed,
        revision: 3,
        phase: "checking",
        error_code: null,
      }),
    );
    await act(async () => listener!({ ...failed, revision: 4 }));
    expect(updateMocks.info).toHaveBeenCalledOnce();
    await act(async () => updateMocks.info.mock.calls[0][1].action.onClick());
    expect(workspaceHeading().textContent).toBe("关于");
    expect(
      button("关于")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label"),
    ).toBe("更新失败");
    expect(container.textContent).toContain("下载失败");
    expect(button("查看版本与下载")).toBeDefined();
  });

  it("does not toast an update state already shown on About", async () => {
    let listener: ((snapshot: UpdateSnapshot) => void) | undefined;
    updateMocks.listen.mockImplementation(async (callback) => {
      listener = callback;
      return () => {};
    });
    await renderApp();
    await act(async () => button("设置").click());
    await act(async () => button("关于").click());
    const ready: UpdateSnapshot = {
      ...browserUpdateSnapshot(),
      revision: 2,
      phase: "ready",
      release: {
        version: "1.1.0",
        notes: "New release",
        published_at: null,
        url: "https://github.com/Calcium-Ion/AstrLink/releases/tag/v1.1.0",
      },
    };
    await act(async () => listener!(ready));
    await act(async () => button("返回 AstrLink").click());
    expect(updateMocks.info).not.toHaveBeenCalled();
    expect(button("设置").querySelector('[role="status"]')).not.toBeNull();
  });

  it("starts a confirmed empty workspace with a resumable guide", async () => {
    bridgeMocks.listServices.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    await renderApp();
    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    expect(container.textContent).toContain("已完成 0 / 4 步");
    expect(container.textContent).toContain("安装 Agent Skill");
    expect(container.querySelector("#usage-heading")).toBeNull();
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    await act(async () => button("添加 API 提供商").click());
    expect(container.querySelector('[data-page="create"]')).toBeNull();
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
      "选择 API 提供商类型",
    );
    await chooseKindCard("Codex 订阅");
    expect(container.querySelector('[data-page="create"]')).not.toBeNull();
    await act(async () => button("返回上手引导").click());
    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    await act(async () => button("稍后设置").click());
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("dismissed");
    expect(container.querySelector("#usage-heading")).not.toBeNull();
    expect(container.textContent).not.toContain("欢迎使用 AstrLink");
    const footer = container.querySelector('[data-slot="overview-footer"]');
    expect(footer?.contains(button("上手引导"))).toBe(true);
    expect(footer?.querySelector("#system-details-heading")).not.toBeNull();
    expect(document.body.textContent).toContain("稍后可点击右下角");
    await act(async () => button("上手引导").click());
    expect(document.body.textContent).not.toContain("稍后可点击右下角");
    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    vi.useFakeTimers();
    await act(async () => button("稍后设置").click());
    expect(document.body.textContent).toContain("稍后可点击右下角");
    await act(async () => vi.advanceTimersByTime(6500));
    expect(document.body.textContent).not.toContain("稍后可点击右下角");
    expect(button("上手引导")).toBeTruthy();
  });

  it("opens the guide on a fresh install, whose only token Core issued itself", async () => {
    bridgeMocks.listServices.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    // What a real first start lists: the bootstrap token, nothing else.
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [
        {
          id: "access_token_bootstrap",
          name: "默认令牌",
          hint: "astr_…B00T",
          source: "system_default",
          created_at: "2026-10-24T08:00:00Z",
        },
      ],
      next_cursor: null,
    });
    // Nothing raw is kept without a password, so the first run asks for none.
    bridgeMocks.getRawSealingStatus.mockResolvedValue(noRawPassword);
    await renderApp();

    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    expect(container.textContent).toContain("已完成 1 / 4 步");
    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("接入 API 提供商");
    expect(container.textContent).not.toContain("保护请求原文");
    expect(proofDialog()).toBeNull();

    await act(async () => button("添加 API 提供商").click());
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(
      "选择 API 提供商类型",
    );
    expect(bridgeMocks.setRawPassword).not.toHaveBeenCalled();
  });

  it("keeps the guide closed once someone created a token", async () => {
    bridgeMocks.listServices.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [
        {
          id: "token_laptop",
          name: "laptop",
          hint: "astr_…L4PT",
          source: "user",
          created_at: "2026-10-24T08:00:00Z",
        },
      ],
      next_cursor: null,
    });
    await renderApp();
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBeNull();
  });

  it("leaves an upgraded workspace without a raw password as it was", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "complete");
    bridgeMocks.getRawSealingStatus.mockResolvedValue(noRawPassword);
    await renderApp();

    // No dialog stands in front; the password waits for capture or Settings.
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(proofDialog()).toBeNull();
    expect(bridgeMocks.setRawPassword).not.toHaveBeenCalled();
  });

  it("resumes at token creation and continues to client setup after saving", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    const created = {
      id: "token_setup",
      name: "My assistant",
      hint: "astr_…setup",
      created_at: "2026-09-25T08:00:00Z",
    };
    // The saved token is listed by later reads, like the real control API.
    bridgeMocks.createAccessToken.mockImplementation(async () => {
      bridgeMocks.listAccessTokens.mockResolvedValue({
        items: [created],
        next_cursor: null,
      });
      return { token: created, access_token: "test-secret" };
    });
    await renderApp();
    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("确认访问令牌");
    await act(async () => button("前往创建访问令牌").click());
    await act(async () => button("创建令牌").click());
    await setInput("#access-token-name", "My assistant");
    const form = document.querySelector('[role="dialog"] form');
    expect(form).not.toBeNull();
    await act(async () =>
      form?.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      ),
    );
    expect(bridgeMocks.createAccessToken).toHaveBeenCalledWith("My assistant");
    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("连接客户端");
    expect(button("配置客户端").dataset.variant).toBe("default");
    expect(button("检查连接结果").dataset.variant).toBe("outline");
    expect(
      container.querySelector('[data-slot="onboarding-token"]')?.textContent,
    ).toContain("My assistant");
    expect(bridgeMocks.previewClientConfigSnippet).toHaveBeenLastCalledWith(
      expect.objectContaining({ tokenId: "token_setup", client: "claude" }),
    );
    expect(container.textContent).not.toContain("test-secret");
  });

  it("sets up a client, then offers every skill for confirmation before finishing", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    const success = vi.spyOn(notify, "success");
    // Listed newest first, as right after creating a token.
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [laptopToken, defaultToken],
      next_cursor: null,
    });
    recordClientWrites();
    await renderApp();
    await settle();

    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("连接客户端");
    expect(
      container.querySelector('[data-slot="onboarding-token"]')?.textContent,
    ).toContain("默认令牌");
    expect(button("配置客户端").dataset.variant).toBe("default");
    expect(bridgeMocks.previewClientConfigSnippet).toHaveBeenLastCalledWith(
      expect.objectContaining({ tokenId: defaultToken.id, client: "claude" }),
    );

    await act(async () => button("配置客户端").click());
    await settle();
    // Nothing starts checked for a client this token has not set up.
    await act(async () => dialogCheckbox("写入 Claude Code 的配置").click());
    await act(async () => dialogButton("写入 1 个客户端").click());
    await settle();
    expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledWith(
      expect.objectContaining({ tokenId: defaultToken.id }),
    );
    // The write results stay readable until the dialog closes.
    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    await act(async () => dialogButton("完成").click());
    await settleClosedLayer();
    await settle();
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    expect(container.textContent).toContain("已完成 3 / 4 步");
    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("安装 Agent Skill");
    const skillRows = [
      ...container.querySelectorAll(
        '[data-slot="onboarding-content"] [data-slot="data-row"]',
      ),
    ];
    expect(skillRows[0].textContent).toContain("1 / 2 个 Agent 已完成安装");
    expect(skillRows[1].textContent).toContain("0 / 2 个 Agent 已完成安装");
    expect(container.textContent).toContain("默认勾选全部 Skill");
    await act(async () => button("访问权限说明").click());
    const permissions = document.querySelector(
      '[data-slot="popover-content"]',
    )!;
    expect(permissions.textContent).toContain("读取原文还需单独授权");
    expect(permissions.textContent).toContain(
      "默认由发起任务的 AI 确认工具操作",
    );
    expect(permissions.textContent).toContain("私密输入会启用本地请求服务");
    await act(async () => button("访问权限说明").click());
    await settleClosedLayer();
    expect(button("选择并安装 Skill").dataset.variant).toBe("default");
    await act(async () => button("选择并安装 Skill").click());
    const dialog = document.querySelector('[role="alertdialog"]')!;
    const skills = [
      "astrlink-debug",
      "redaction-placeholders",
      "acp-delegate",
      "astrlink-private-input",
    ];
    for (const id of skills) {
      expect(
        dialog
          .querySelector(`#agent-skill-${id}`)
          ?.getAttribute("aria-checked"),
      ).toBe("true");
    }
    expect(dialog.textContent).toContain("默认由发起任务的 AI 确认工具操作");
    expect(bridgeMocks.installAgentDebug).not.toHaveBeenCalled();
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus(SKILL_IDS));
    await act(async () => button("安装到 2 个 Agent").click());
    await settleClosedLayer();
    expect(bridgeMocks.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      skills,
      [
        { id: "cursor", wsl: null },
        { id: "codex", wsl: null },
      ],
    );
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("complete");
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(success).toHaveBeenCalledWith(
      "已为 2 个 Agent 安装所选的 4 项 Skill。新开会话即可使用。",
    );

    await act(async () => button("令牌").click());
    await settle();
    expect(
      tokenRow("默认令牌").querySelector('[aria-label="已配置到 Claude Code"]'),
    ).not.toBeNull();
    expect(
      tokenRow("Work laptop").querySelector('[aria-label^="已配置到"]'),
    ).toBeNull();
  });

  it("keeps the skill selection on failure and finishes with only the confirmed subset", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    const success = vi.spyOn(notify, "success");
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      claudeOverview("token_01"),
    );
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus([]));
    await renderApp();
    await act(async () => button("选择并安装 Skill").click());
    await act(async () => button("取消").click());
    await settleClosedLayer();
    expect(bridgeMocks.installAgentDebug).not.toHaveBeenCalled();
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");

    await act(async () => button("选择并安装 Skill").click());
    for (const id of [
      "agent-skill-astrlink-debug",
      "agent-skill-redaction-placeholders",
      "agent-install-cursor",
    ]) {
      await act(async () => document.getElementById(id)!.click());
    }
    const dialog = document.querySelector('[role="alertdialog"]')!;
    expect(dialog.textContent).toContain("/tmp/.codex/skills/acp-delegate");
    expect(dialog.textContent).not.toContain(
      "/tmp/.codex/skills/astrlink-debug",
    );
    bridgeMocks.installAgentDebug.mockRejectedValueOnce(
      new Error("Install failed"),
    );
    await act(async () => button("安装到 1 个 Agent").click());
    expect(dialog.textContent).toContain("Install failed");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");

    // A write that leaves a skill missing must not dismiss the guide either.
    await act(async () => button("安装到 1 个 Agent").click());
    expect(dialog.textContent).toContain("部分 Skill 未安装或未更新");
    expect(dialog.textContent).not.toContain("缺失的调试组件");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(
      agentStatus([], ["acp-delegate", "astrlink-private-input"]),
    );
    await act(async () => button("安装到 1 个 Agent").click());
    await settleClosedLayer();
    expect(bridgeMocks.installAgentDebug).toHaveBeenLastCalledWith(
      ["acp-delegate", "astrlink-private-input"],
      [{ id: "codex", wsl: null }],
    );
    expect(success).toHaveBeenCalledWith(
      "已为 1 个 Agent 安装所选的 2 项 Skill。新开会话即可使用。",
    );
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("complete");
    expect(workspaceHeading().textContent).toBe("运行概览");
  });

  it("only reports a custom selection as complete while it is still installed", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus([]));
    await renderApp();
    // Visit the optional step before connecting the client.
    const step = container.querySelectorAll<HTMLButtonElement>(
      '[aria-label="接入步骤"] button',
    )[3];
    await act(async () => step.click());
    await act(async () => button("选择并安装 Skill").click());
    await act(async () =>
      document.getElementById("agent-skill-astrlink-debug")!.click(),
    );
    const subset = SKILL_IDS.filter((id) => id !== "astrlink-debug");
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus(subset));
    await act(async () => button("安装到 2 个 Agent").click());
    await settleClosedLayer();
    expect(container.textContent).toContain(
      "已为 2 个 Agent 安装所选的 3 项 Skill",
    );
    expect(container.textContent).toContain("已完成 3 / 4 步");
    expect(container.textContent).not.toContain("都已安装全部 Skill");
    expect(container.textContent).not.toContain("缺少调试命令行工具");

    // A fresh snapshot taken on reopening can supersede the successful write.
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus([], subset));
    await act(async () => button("安装 / 更新").click());
    await act(async () => button("取消").click());
    await settleClosedLayer();
    expect(container.textContent).toContain("已完成 2 / 4 步");
    expect(container.textContent).not.toContain("已为 2 个 Agent 安装");
    expect(container.textContent).toContain("1 / 2 个 Agent 已完成安装");
  });

  it("lets users finish without skills when no agent is detected", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      claudeOverview("token_01"),
    );
    bridgeMocks.getAgentDebugStatus.mockResolvedValue({
      ...agentStatus([]),
      tools: [],
      wsl_unchecked: ["Ubuntu"],
    });
    await renderApp();
    expect(container.textContent).toContain("暂未检测到支持的 Agent");
    expect(container.textContent).not.toContain("0 / 0 个 Agent");
    await act(async () => button("选择并安装 Skill").click());
    expect(button("安装 Skill").disabled).toBe(true);
    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).not.toContain("安装到 0 个 Agent");
    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).toContain("暂未检测到支持的工具");
    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).toContain("Ubuntu 未运行");
    await act(async () =>
      document.getElementById("agent-skill-astrlink-debug")!.click(),
    );
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus([]));
    await act(async () => button("重新检测").click());
    expect(button("安装到 2 个 Agent").disabled).toBe(false);
    expect(
      document
        .getElementById("agent-skill-astrlink-debug")!
        .getAttribute("aria-checked"),
    ).toBe("false");
    await act(async () => button("取消").click());
    await settleClosedLayer();
    expect(container.textContent).not.toContain("暂未检测到支持的 Agent");
    expect(container.textContent).toContain("0 / 2 个 Agent 已完成安装");
    await act(async () => button("跳过并进入概览").click());
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("complete");
    expect(bridgeMocks.installAgentDebug).not.toHaveBeenCalled();
  });

  it("distinguishes a failed check from no agents and preserves choices when rechecking", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      claudeOverview("token_01"),
    );
    bridgeMocks.getAgentDebugStatus.mockRejectedValueOnce(
      new Error("Unavailable"),
    );
    await renderApp();
    expect(container.textContent).toContain("暂时无法获取安装状态");
    expect(container.textContent).not.toContain("暂未检测到支持的 Agent");
    await act(async () => button("选择并安装 Skill").click());
    const dialog = document.querySelector('[role="alertdialog"]')!;
    expect(dialog.textContent).toContain("在此窗口点击「重新检测」");
    await act(async () =>
      document.getElementById("agent-install-cursor")!.click(),
    );
    await act(async () =>
      document.getElementById("agent-skill-acp-delegate")!.click(),
    );
    bridgeMocks.getAgentDebugStatus.mockRejectedValueOnce(
      new Error("Unavailable"),
    );
    await act(async () => button("重新检测").click());
    expect(dialog.textContent).toContain("无法检测 Agent 和 Skill 的安装状态");
    expect(button("安装到 1 个 Agent").disabled).toBe(true);
    await act(async () => button("重新检测").click());
    expect(button("安装到 1 个 Agent").disabled).toBe(false);
    expect(dialog.textContent).toContain("选择 Skill（3 / 4）");
    expect(dialog.textContent).not.toContain(
      "无法检测 Agent 和 Skill 的安装状态",
    );
    await act(async () => button("取消").click());
    await settleClosedLayer();
    expect(container.textContent).toContain("1 / 2 个 Agent 已完成安装");
    expect(bridgeMocks.installAgentDebug).not.toHaveBeenCalled();
  });

  it("offers the remaining skills after a debug install and checks the host rules after writing", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      claudeOverview("token_01"),
    );
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(
      agentStatus(["astrlink-debug", "redaction-placeholders"]),
    );
    await renderApp();
    expect(container.textContent).toContain("已完成 3 / 4 步");
    await act(async () => button("选择并安装 Skill").click());
    const partial = agentStatus(SKILL_IDS);
    partial.tools[1].guard_installed = false;
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(partial);
    await act(async () => button("安装到 2 个 Agent").click());
    expect(
      document.querySelector('[role="alertdialog"]')?.textContent,
    ).toContain("部分 Skill 未安装或未更新");
    expect(
      document.getElementById("agent-install-cursor")!.closest("label")
        ?.textContent,
    ).toContain("已安装");
    await act(async () => button("取消").click());
    await settleClosedLayer();
    expect(container.textContent).toContain("1 / 2 个 Agent 已完成安装");
    expect(container.textContent).toContain("缺少文件访问说明");
    expect(container.textContent).not.toContain("都已安装全部 Skill");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
  });

  it("points back to skills when the token list sets a client up with another token", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [defaultToken, laptopToken],
      next_cursor: null,
    });
    recordClientWrites();
    const focus = vi.fn();
    window.addEventListener("focus", focus);
    try {
      await renderApp();
      await settle();
      expect(container.textContent).toContain("已完成 2 / 4 步");

      await act(async () => button("令牌").click());
      await settle();
      expect(
        container.querySelector('[data-slot="onboarding-return"]')?.textContent,
      ).toContain("连接客户端");
      await act(async () => button("为“Work laptop”配置客户端").click());
      await settle();
      await act(async () => dialogCheckbox("写入 Claude Code 的配置").click());
      await act(async () => dialogButton("写入 1 个客户端").click());
      await settle();
      expect(bridgeMocks.applyClientConfigs).toHaveBeenCalledWith(
        expect.objectContaining({ tokenId: laptopToken.id }),
      );

      expect(
        container.querySelector('[data-slot="onboarding-return"]')?.textContent,
      ).toContain("安装 Agent Skill");
      expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
      expect(
        tokenRow("Work laptop").querySelector(
          '[aria-label="已配置到 Claude Code"]',
        ),
      ).not.toBeNull();
      await act(async () => dialogButton("完成").click());
      await settleClosedLayer();
      await act(async () => button("概览").click());
      await settle();
      await act(async () => button("跳过并进入概览").click());
      expect(bridgeMocks.installAgentDebug).not.toHaveBeenCalled();
      expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("complete");
      expect(workspaceHeading().textContent).toBe("运行概览");
      expect(focus).not.toHaveBeenCalled();
    } finally {
      window.removeEventListener("focus", focus);
    }
  });

  it("offers skills once a config pasted from the manual setup appears", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [defaultToken, laptopToken],
      next_cursor: null,
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(claudeOverview(null));
    const success = vi.spyOn(notify, "success");
    await renderApp();
    await settle();
    expect(container.textContent).toContain("已完成 2 / 4 步");

    // The user pastes the snippet into Claude Code and comes back. The
    // host's answer goes through the same check as a real one.
    bridgeMocks.getClientConfigStatus.mockImplementation(
      async (_url: string | null, catalog: ClientCatalog) =>
        parseClientConfigOverview(
          claudeOverview(defaultToken.id, "manual"),
          catalog,
        ),
    );
    await act(async () => {
      window.dispatchEvent(new Event("focus"));
    });
    await settle();
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("安装 Agent Skill");
    expect(success).not.toHaveBeenCalledWith("首次接入已完成");

    await act(async () => button("令牌").click());
    await settle();
    expect(
      tokenRow("默认令牌").querySelector('[aria-label="已配置到 Claude Code"]'),
    ).not.toBeNull();
    expect(
      tokenRow("Work laptop").querySelector('[aria-label^="已配置到"]'),
    ).toBeNull();
  });

  it("closes a guide left open by an earlier run once its steps are done", async () => {
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus(SKILL_IDS));
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [defaultToken],
      next_cursor: null,
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      claudeOverview(defaultToken.id),
    );
    const success = vi.spyOn(notify, "success");
    await renderApp();
    await settle();

    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("complete");
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(success).toHaveBeenCalledWith("首次接入已完成");
  });

  it("keeps a guide reopened after setup open until the user leaves it", async () => {
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(agentStatus(SKILL_IDS));
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "complete");
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [defaultToken],
      next_cursor: null,
    });
    bridgeMocks.getClientConfigStatus.mockResolvedValue(
      claudeOverview(defaultToken.id),
    );
    const success = vi.spyOn(notify, "success");
    await renderApp();
    await settle();
    expect(workspaceHeading().textContent).toBe("运行概览");

    await act(async () => button("上手引导").click());
    await settle();
    expect(workspaceHeading().textContent).toBe("开始使用 AstrLink");
    expect(container.textContent).toContain("已完成 4 / 4 步");
    expect(container.textContent).toContain(
      "所有已检测到的 Agent 都已安装全部 Skill",
    );
    expect(button("安装 / 更新").dataset.variant).toBe("outline");
    expect(button("进入运行概览").dataset.variant).toBe("default");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    expect(success).not.toHaveBeenCalledWith("首次接入已完成");

    await act(async () => button("进入运行概览").click());
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("complete");
    expect(workspaceHeading().textContent).toBe("运行概览");
  });

  it("uses protocol-specific client URLs and offers skills after a successful request", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    await renderApp();
    await act(async () => button("其他工具").click());
    expect(container.textContent).toContain("http://localhost:8317/v1");
    await act(async () => button("Anthropic 兼容").click());
    expect(container.textContent).toContain("http://localhost:8317");
    expect(container.textContent).not.toContain("http://localhost:8317/v1");
    const summary = await bridgeMocks.getUsageSummary.mock.results[0].value;
    bridgeMocks.getUsageSummary.mockResolvedValue({
      ...summary,
      scanned_records: 1,
      totals: { ...summary.totals, failed_requests: 1 },
    });
    await act(async () => button("检查连接结果").click());
    expect(container.textContent).toContain("已收到请求，但尚未成功");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    bridgeMocks.getUsageSummary.mockResolvedValue({
      ...summary,
      scanned_records: 2,
      totals: { ...summary.totals, requests: 1, failed_requests: 1 },
    });
    await act(async () => button("检查连接结果").click());
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
    expect(
      container.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("安装 Agent Skill");
  });

  it("does not mistake an unread or failed catalog for a first launch", async () => {
    bridgeMocks.listServices.mockRejectedValue(
      new Error("catalog unavailable"),
    );
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    await renderApp();
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBeNull();
  });

  it("preserves a skipped guide across remounts", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "dismissed");
    bridgeMocks.listServices.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    bridgeMocks.listAccessTokens.mockResolvedValue({
      items: [],
      next_cursor: null,
    });
    await renderApp();
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(button("上手引导")).toBeTruthy();
    expect(document.body.textContent).not.toContain("稍后可点击右下角");
  });

  it.each(["disabled", "no-models", "unauthorized"])(
    "keeps an %s provider on the first setup step",
    async (state) => {
      localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
      const result = await bridgeMocks.listServices();
      const service =
        state === "unauthorized" ? result.items[1] : result.items[0];
      bridgeMocks.listServices.mockResolvedValue({
        items: [
          {
            ...service,
            enabled: state !== "disabled",
            models: state === "no-models" ? [] : ["model"],
          },
        ],
        next_cursor: null,
      });
      await renderApp();
      expect(
        container.querySelector('[aria-current="step"]')?.textContent,
      ).toContain("接入 API 提供商");
      expect(container.textContent).toContain("提供商还未准备好");
      expect(container.textContent).not.toContain("复制访问令牌");
    },
  );

  it("has the host copy a setup token without verification", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.spyOn(navigator.clipboard, "writeText").mockImplementation(writeText);
    bridgeMocks.copyAccessToken.mockResolvedValue(true);
    bridgeMocks.getRawSealingStatus.mockResolvedValue(rawSealing());
    await renderApp();
    expect(bridgeMocks.copyAccessToken).not.toHaveBeenCalled();
    await act(async () => button("其他工具").click());
    await act(async () => button("复制访问令牌").click());
    expect(
      document.querySelector('[data-slot="proof-confirm-dialog"]'),
    ).toBeNull();
    expect(bridgeMocks.copyAccessToken).toHaveBeenCalledExactlyOnceWith(
      "token_01",
    );
    expect(writeText).not.toHaveBeenCalled();
    expect(localStorage.getItem(ONBOARDING_STORAGE_KEY)).toBe("active");
  });

  it("has the host fill the token into a client's config snippet", async () => {
    localStorage.setItem(ONBOARDING_STORAGE_KEY, "active");
    bridgeMocks.getRawSealingStatus.mockResolvedValue(rawSealing());
    bridgeMocks.previewClientConfigSnippet.mockImplementation(
      async ({ client }: { client: string }) =>
        client === "codex"
          ? [
              {
                path: "~/.codex/config.toml",
                contents: 'model_provider = "astrlink"\n',
              },
            ]
          : client === "pi"
            ? [
                { path: "~/.pi/agent/models.json", contents: "{}\n" },
                {
                  path: "~/.pi/agent/settings.json",
                  contents: '{ "defaultProvider": "astrlink" }\n',
                },
              ]
            : [
                {
                  path: "~/.claude/settings.json",
                  contents:
                    '{ "env": { "ANTHROPIC_AUTH_TOKEN": "astr_…abcd" } }',
                },
              ],
    );
    bridgeMocks.copyClientConfigSnippet.mockResolvedValue(true);
    await renderApp();
    expect(container.textContent).toContain("ANTHROPIC_AUTH_TOKEN");
    expect(container.textContent).toContain("~/.claude/settings.json");
    await act(async () => button("Codex").click());
    expect(container.textContent).toContain('model_provider = "astrlink"');
    expect(bridgeMocks.previewClientConfigSnippet).toHaveBeenLastCalledWith({
      tokenId: "token_01",
      client: "codex",
      models: { model: "gpt-5" },
      inferenceUrl: "http://localhost:8317",
    });
    await act(async () => button("复制配置：~/.codex/config.toml").click());
    expect(bridgeMocks.copyClientConfigSnippet).toHaveBeenCalledExactlyOnceWith(
      {
        tokenId: "token_01",
        client: "codex",
        models: { model: "gpt-5" },
        inferenceUrl: "http://localhost:8317",
        file: 0,
      },
    );

    // A client with two files gets a block and a copy button for each.
    await act(async () => button("Pi").click());
    expect(container.textContent).toContain("~/.pi/agent/models.json");
    expect(container.textContent).toContain('"defaultProvider": "astrlink"');
    await act(async () =>
      button("复制配置：~/.pi/agent/settings.json").click(),
    );
    expect(bridgeMocks.copyClientConfigSnippet).toHaveBeenLastCalledWith(
      expect.objectContaining({ client: "pi", file: 1 }),
    );
  });

  it("keeps loaded page content visible while revisits revalidate slowly", async () => {
    await renderApp();
    const pages = [
      {
        nav: "提供商",
        read: bridgeMocks.getServiceOrder,
        content: "Primary gateway",
      },
      {
        nav: "路由",
        read: bridgeMocks.getRoutingSettings,
        content: "请求图片压缩",
      },
      {
        nav: "安全",
        read: bridgeMocks.getPrivacyPolicy,
        content: "Regex 覆盖邮箱",
      },
      {
        nav: "Agent 工具",
        read: bridgeMocks.getAgentDebugStatus,
        content: "Cursor",
      },
    ];
    for (const page of pages) {
      await act(async () => button(page.nav).click());
      expect(
        container.querySelector('[data-slot="workspace"]')?.textContent,
      ).toContain(page.content);
      const calls = page.read.mock.calls.length;
      await act(async () => button("概览").click());
      page.read.mockReturnValueOnce(new Promise(() => {}));
      await act(async () => button(page.nav).click());
      expect(page.read).toHaveBeenCalledTimes(calls + 1);
      expect(
        container.querySelector('[data-slot="workspace"]')?.textContent,
      ).toContain(page.content);
      expect(
        container.querySelector('[data-slot="workspace"]')?.textContent,
      ).not.toContain("加载中");
      await act(async () => button("概览").click());
    }
  });

  it("keeps a cached empty records list stable and stops polling when away", async () => {
    vi.useFakeTimers();
    await renderApp();
    await act(async () => button("请求").click());
    const before = container.querySelector(
      '[data-slot="workspace"]',
    )?.textContent;
    await act(async () => button("概览").click());
    const calls = bridgeMocks.listRequestSessions.mock.calls.length;
    await act(async () => vi.advanceTimersByTimeAsync(5_000));
    expect(bridgeMocks.listRequestSessions).toHaveBeenCalledTimes(calls);
    bridgeMocks.listRequestSessions.mockReturnValueOnce(new Promise(() => {}));
    await act(async () => button("请求").click());
    expect(
      container.querySelector('[data-slot="workspace"]')?.textContent,
    ).toBe(before);
    expect(bridgeMocks.listRequestSessions).toHaveBeenCalledTimes(calls + 1);
  });

  it("restores saved preferences, discards abandoned drafts, and protects edits during revalidation", async () => {
    const preferences = {
      values: {
        close_behavior: "hide_to_tray",
        autostart: false,
        autostart_hidden: false,
        core_auto_start: true,
        core_auto_recover: true,
        use_system_proxy: true,
        inference_port: 8317,
        max_concurrent_inspections: 16,
        response_start_timeout_seconds: 0,
        max_request_body_mib: 0,
        locale: "zh-CN",
        theme: "system",
        quota_display_mode: "remaining" as const,
        display_currency: "auto" as const,
        tray: defaultTrayPreferences(),
        updates: defaultUpdatePreferences(),
        desktop_toys: defaultDesktopToys(),
      },
      load_warning: null,
      autostart_actual: false,
      autostart_error: null,
      data_backups: [],
      local_key_storage: null,
    };
    bridgeMocks.getPreferences.mockResolvedValue(preferences);
    await renderApp();
    await act(async () => button("设置").click());
    await act(async () => button("网关与网络").click());
    await setInput('input[type="number"]', "9123");
    await act(async () => button("返回 AstrLink").click());
    await act(async () => button("放弃修改并离开").click());
    let finishRefresh!: (value: typeof preferences) => void;
    bridgeMocks.getPreferences.mockReturnValueOnce(
      new Promise((resolve) => {
        finishRefresh = resolve;
      }),
    );
    await act(async () => button("设置").click());
    await act(async () => button("网关与网络").click());
    const port = container.querySelector<HTMLInputElement>(
      'input[type="number"]',
    );
    expect(port?.value).toBe("8317");
    await setInput('input[type="number"]', "9000");
    await act(async () => finishRefresh(preferences));
    expect(port?.value).toBe("9000");
    await act(async () => button("返回 AstrLink").click());
    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
  });

  it("invalidates page snapshots when Core changes sessions", async () => {
    vi.useFakeTimers();
    await renderApp();
    await act(async () => button("提供商").click());
    expect(container.textContent).toContain("Primary gateway");
    await act(async () => button("概览").click());
    bridgeMocks.getCoreStatus.mockResolvedValue({ ...readySnapshot, pid: 84 });
    await act(async () => vi.advanceTimersByTimeAsync(1_500));
    bridgeMocks.getServiceOrder.mockReturnValueOnce(new Promise(() => {}));
    await act(async () => button("提供商").click());
    expect(
      container.querySelector('[data-testid="service-list-scroller"]'),
    ).toBeNull();
  });

  it("marks Safety for a model update until the policy switches to it", async () => {
    const guard = {
      catalog_id: "astrlink-guard",
      name: "AstrLink Guard",
      version: "0.1.1",
    };
    modelUpdate.current = { ...guard, phase: "available" };
    await renderApp();
    const available =
      "AstrLink Guard v0.1.1 已发布，可以在「安全 → 模型」中更新。";
    const mark = () =>
      button("安全")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label");
    expect(mark()).toBe(available);
    expect(updateMocks.info).toHaveBeenCalledOnce();
    expect(updateMocks.info.mock.calls[0][0]).toBe(available);
    expect(updateMocks.info.mock.calls[0][1].action.label).toBe("去更新");

    // The finished download announces the switch as the next step.
    modelUpdate.current = { ...guard, phase: "ready" };
    await act(async () => button("令牌").click());
    const ready = "AstrLink Guard v0.1.1 已下载，可以在「安全 → 模型」中切换。";
    expect(mark()).toBe(ready);
    expect(updateMocks.info).toHaveBeenCalledTimes(2);
    expect(updateMocks.info.mock.calls[1][0]).toBe(ready);
    expect(updateMocks.info.mock.calls[1][1].action.label).toBe("去切换");
    await act(async () => updateMocks.info.mock.calls[1][1].action.onClick());
    expect(workspaceHeading().textContent).toBe("隐私保护");
    const modelsTab = [
      ...container.querySelectorAll<HTMLElement>('[role="tab"]'),
    ].find((tab) => tab.textContent?.trim() === "模型");
    expect(modelsTab?.getAttribute("aria-selected")).toBe("true");

    modelUpdate.current = null;
    await act(async () => button("概览").click());
    expect(mark()).toBeUndefined();
    expect(updateMocks.info).toHaveBeenCalledTimes(2);
  });

  it("warns at the shell when AstrLink Guard is enabled below 0.80 and syncs fix or dismiss", async () => {
    const guardID = "model_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    const guardPolicy = (minConfidence: number) => ({
      policy: {
        id: "policy_privacy_default",
        name: "隐私保护",
        enabled: true,
        priority: 0,
        detector: "local_model" as const,
        local_model_id: guardID,
        min_confidence: minConfidence,
        regex_source: "builtin" as const,
        custom_regex_rules: [],
        request_action: "redact" as const,
        response_action: "allow" as const,
        response_restore: true,
        kind_rules: defaultPrivacyKindRules(),
        allowlist_rules: [],
        restore_tool_arguments: true,
        placeholder_notice: true,
        skip_tool_declarations: false,
        inspect_additional_tools: false,
        match: {},
      },
      etag: `"sha256:${"a".repeat(64)}"`,
    });
    const guardInstall = {
      id: guardID,
      source: "catalog" as const,
      catalog_id: ASTRLINK_GUARD_CATALOG_ID,
      catalog_source: "official" as const,
      name: "AstrLink Guard",
      license: "Apache-2.0",
      languages: ["zh", "en"],
      repo_id: ASTRLINK_GUARD_REPO_ID,
      revision: "a".repeat(40),
      variant_id: "cpu_int8",
      variant_name: "CPU INT8",
      quantization: "int8",
      adapter: "hf_token_classification" as const,
      status: "ready" as const,
      bytes_downloaded: 38_971_636,
      bytes_total: 38_971_636,
      estimated_ram_bytes: 268_435_456,
      error: null,
      label_mapping: {},
      installed_at: "2026-12-22T00:00:00Z",
      preparation: null,
    };
    bridgeMocks.getPrivacyPolicy.mockResolvedValue(guardPolicy(0.6));
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValue({
      items: [guardInstall],
    });
    bridgeMocks.updatePrivacyPolicy.mockResolvedValue(guardPolicy(0.8));

    await renderApp();

    const expected =
      "AstrLink Guard 按 0.80 置信度设计，当前最低置信度为 0.60，偏低容易引起误报。";
    const safetyMark = () =>
      button("安全")
        .querySelector('[role="status"]')
        ?.getAttribute("aria-label");

    expect(safetyMark()).toBe(expected);
    expect(updateMocks.warning).toHaveBeenCalledOnce();
    expect(updateMocks.warning.mock.calls[0][0]).toBe(expected);
    expect(updateMocks.warning.mock.calls[0][1].action.label).toBe("去调整");
    expect(updateMocks.warning.mock.calls[0][1].cancel.label).toBe("不再提醒");

    // Clicking Adjust opens Safety directly on Detection & Restore and dismisses the toast.
    await act(async () =>
      updateMocks.warning.mock.calls[0][1].action.onClick(),
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(workspaceHeading().textContent).toBe("隐私保护");
    const detectionTab = [
      ...container.querySelectorAll<HTMLElement>('[role="tab"]'),
    ].find((tab) => tab.textContent?.trim() === "检测与还原");
    expect(detectionTab?.getAttribute("aria-selected")).toBe("true");
    expect(updateMocks.dismiss).toHaveBeenCalledWith(
      GUARD_LOW_CONFIDENCE_TOAST_ID,
    );
    expect(
      container.querySelector('[data-testid="guard-low-confidence-warning"]'),
    ).not.toBeNull();

    // Raising to 0.80 on Safety immediately clears the sidebar mark too.
    await act(async () => {
      button("设为 0.80").click();
      await Promise.resolve();
    });
    await act(async () => {
      await Promise.resolve();
    });
    expect(safetyMark()).toBeUndefined();
    expect(
      container.querySelector('[data-testid="guard-low-confidence-warning"]'),
    ).toBeNull();
  });

  it("lets the shell toast dismiss the Guard low-confidence reminder permanently", async () => {
    const guardID = "model_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    bridgeMocks.getPrivacyPolicy.mockResolvedValue({
      policy: {
        id: "policy_privacy_default",
        name: "隐私保护",
        enabled: true,
        priority: 0,
        detector: "local_model",
        local_model_id: guardID,
        min_confidence: 0.6,
        regex_source: "builtin",
        custom_regex_rules: [],
        request_action: "redact",
        response_action: "allow",
        response_restore: true,
        kind_rules: defaultPrivacyKindRules(),
        allowlist_rules: [],
        restore_tool_arguments: true,
        placeholder_notice: true,
        skip_tool_declarations: false,
        inspect_additional_tools: false,
        match: {},
      },
      etag: `"sha256:${"a".repeat(64)}"`,
    });
    bridgeMocks.listPrivacyModelInstallations.mockResolvedValue({
      items: [
        {
          id: guardID,
          source: "catalog",
          catalog_id: ASTRLINK_GUARD_CATALOG_ID,
          catalog_source: "official",
          name: "AstrLink Guard",
          license: "Apache-2.0",
          languages: ["zh", "en"],
          repo_id: ASTRLINK_GUARD_REPO_ID,
          revision: "a".repeat(40),
          variant_id: "cpu_int8",
          variant_name: "CPU INT8",
          quantization: "int8",
          adapter: "hf_token_classification",
          status: "ready",
          bytes_downloaded: 38_971_636,
          bytes_total: 38_971_636,
          estimated_ram_bytes: 268_435_456,
          error: null,
          label_mapping: {},
          installed_at: "2026-12-22T00:00:00Z",
          preparation: null,
        },
      ],
    });

    await renderApp();

    expect(updateMocks.warning).toHaveBeenCalledOnce();
    await act(async () =>
      updateMocks.warning.mock.calls[0][1].cancel.onClick(),
    );
    expect(localStorage.getItem(GUARD_LOW_CONFIDENCE_DISMISSED_KEY)).toBe("1");
    expect(button("安全").querySelector('[role="status"]')).toBeNull();

    // Opening Safety does not show the banner either.
    await act(async () => button("安全").click());
    await act(async () => {
      await Promise.resolve();
    });
    expect(
      container.querySelector('[data-testid="guard-low-confidence-warning"]'),
    ).toBeNull();
  });

  it("switches between overview, token manager, safety, service list, and create pages", async () => {
    await renderApp();

    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("概览");
    expect(
      container.querySelectorAll('[data-slot="page-header"]'),
    ).toHaveLength(1);
    expect(workspaceHeading().textContent).toBe("运行概览");
    expect(container.textContent).toContain("API 地址");
    expect(container.textContent).toContain("用量概览");
    expect(
      container.querySelector("[data-slot='usage-star-trail']"),
    ).not.toBeNull();
    expect(container.textContent).toContain("按 API 提供商");
    expect(container.textContent).toContain("按模型");
    expect(container.textContent).not.toContain("Primary gateway");
    expect(container.textContent).toContain("所选区间没有成功请求");

    await act(async () => {
      button("令牌").click();
      await Promise.resolve();
    });
    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("令牌");
    expect(workspaceHeading().textContent).toBe("管理访问令牌");
    expect(container.textContent).toContain("VS Code");

    await act(async () => {
      button("安全").click();
      await Promise.resolve();
    });
    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("安全");
    expect(workspaceHeading().textContent).toBe("隐私保护");
    expect(container.textContent).toContain("启用隐私保护");
    expect(container.textContent).toContain("Regex 覆盖邮箱");

    await act(async () => {
      button("提供商").click();
    });
    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("提供商");
    expect(workspaceHeading().textContent).toBe("提供商");
    expect(container.textContent).toContain("Primary gateway");
    expect(container.textContent).toContain("Codex 订阅");
    expect(
      container.querySelector('[aria-label="更多 Codex 订阅 操作"]'),
    ).not.toBeNull();
    expect(container.textContent).not.toContain("ADR 0009");

    await act(async () => {
      button("添加 API 提供商").click();
    });
    expect(workspaceHeading().textContent).toBe("提供商");
    await chooseKindCard("New API");
    expect(workspaceHeading().textContent).toBe("添加 API 提供商");
    expect(
      container.querySelector('[data-testid="service-form"]'),
    ).not.toBeNull();
    expect(
      container.querySelector('button[aria-label="API 提供商类型"]')
        ?.textContent,
    ).toContain("New API");
    expect(
      container.querySelector('[data-slot="workspace"]')?.className,
    ).toContain("overflow-hidden");

    const back = container.querySelector<HTMLButtonElement>(
      'button[aria-label="返回 API 提供商列表"]',
    );
    expect(back).not.toBeNull();
    await act(async () => {
      back?.click();
    });
    expect(workspaceHeading().textContent).toBe("提供商");
  });

  it("opens a provider's requests from its usage row and its settings from the gear", async () => {
    bridgeMocks.getUsageSummary.mockImplementation(async (window) => {
      const summary = emptyUsageSummary(window);
      const totals = {
        ...emptyUsageTotals(),
        requests: 1,
        input_tokens: 32,
        output_tokens: 8,
        total_tokens: 40,
      };
      return {
        ...summary,
        totals,
        status_counts: { ...summary.status_counts, succeeded: 1 },
        by_service: [{ id: "service_gateway_01", ...totals }],
        scanned_records: 1,
      };
    });
    bridgeMocks.getService.mockResolvedValue({
      service: {
        id: "service_gateway_01",
        name: "Primary gateway",
        kind: "newapi",
        enabled: true,
        models: ["gpt-5"],
        capabilities: [
          {
            protocol: "openai.responses",
            mode: "delegated",
            streaming: true,
          },
        ],
        http: {
          base_url: "https://gateway.example",
          auth: { scheme: "bearer" },
          credential_ref: "local://service/service_gateway_01",
        },
        created_at: "2026-07-28T08:00:00Z",
        updated_at: "2026-07-28T08:00:00Z",
      },
      etag: `"sha256:${"c".repeat(64)}"`,
    });
    await renderApp();

    const serviceRow = [
      ...container.querySelectorAll("[data-slot='breakdown-row'] button"),
    ].find((candidate) => candidate.textContent?.includes("Primary gateway"));
    if (!(serviceRow instanceof HTMLButtonElement)) {
      throw new Error("Missing overview service usage row");
    }
    await act(async () => {
      serviceRow.click();
      await Promise.resolve();
    });
    // The row narrows the request records to the provider over the
    // overview's range, a year by default.
    expect(workspaceHeading().textContent).toBe("请求记录");
    expect(
      container.querySelector('[data-slot="filter-chips"]')?.textContent,
    ).toContain("Primary gateway");
    await act(async () => button("更多筛选").click());
    expect(button("提供商筛选").textContent).toContain("Primary gateway");
    await pressEscape();
    await settleClosedLayer();
    expect(bridgeMocks.listRequestSessions).toHaveBeenLastCalledWith(
      expect.objectContaining({
        kind: "inference",
        from: expect.any(String),
        to: expect.any(String),
      }),
    );

    await act(async () => button("概览").click());
    await act(async () => {
      container
        .querySelector<HTMLButtonElement>(
          'button[aria-label="Primary gateway 的设置"]',
        )!
        .click();
      await Promise.resolve();
    });

    expect(workspaceHeading().textContent).toBe("编辑 API 提供商");
    expect(bridgeMocks.getService).toHaveBeenCalledWith("service_gateway_01");
  });

  it("keeps Codex subscription inside API services instead of the sidebar", async () => {
    await renderApp();

    expect(
      container.querySelector('[data-slot="sidebar-navigation"]')?.textContent,
    ).not.toContain("Codex 订阅");

    await act(async () => {
      button("提供商").click();
      await Promise.resolve();
    });

    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("提供商");
    expect(workspaceHeading().textContent).toBe("提供商");
    expect(container.textContent).toContain("Codex 订阅");
    expect(
      container.querySelector('[aria-label="更多 Codex 订阅 操作"]'),
    ).not.toBeNull();
    expect(container.textContent).not.toContain("ADR 0009");
    expect(bridgeMocks.listServices).toHaveBeenCalled();
  });

  it("opens the desktop settings center and follows the Connect shortcut", async () => {
    bridgeMocks.getSyncConfig.mockResolvedValue(defaultSyncConfig());
    bridgeMocks.getSyncStatus.mockResolvedValue({ force_push_armed: false });
    bridgeMocks.getPreferences.mockResolvedValue({
      values: {
        close_behavior: "hide_to_tray",
        autostart: false,
        autostart_hidden: false,
        core_auto_start: true,
        core_auto_recover: true,
        use_system_proxy: true,
        inference_port: 8317,
        max_concurrent_inspections: 16,
        response_start_timeout_seconds: 0,
        max_request_body_mib: 0,
        locale: "zh-CN",
        theme: "system",
        quota_display_mode: "remaining" as const,
        display_currency: "auto" as const,
        tray: defaultTrayPreferences(),
        updates: defaultUpdatePreferences(),
        desktop_toys: defaultDesktopToys(),
      },
      load_warning: null,
      autostart_actual: false,
      autostart_error: null,
      data_backups: [],
      local_key_storage: null,
    });
    await renderApp();

    expect(button("路由").disabled).toBe(false);
    expect(button("安全").disabled).toBe(false);
    expect(button("请求").disabled).toBe(false);
    await act(async () => {
      button("设置").click();
      await Promise.resolve();
    });
    expect(workspaceHeading().textContent).toBe("常规");
    expect(container.querySelector('[role="tablist"]')).toBeNull();
    expect(container.textContent).toContain("外观");
    expect(container.textContent).toContain("关闭主窗口时");
    expect(container.textContent).toContain("网关与网络");
    expect(container.textContent).not.toContain("工具接入");
    expect(
      container.querySelector('[data-slot="local-data-notice"]'),
    ).toBeNull();
    await act(async () => button("同步与备份").click());
    expect(workspaceHeading().textContent).toBe("同步与备份");
    await act(async () => button("管理我的设备").click());
    expect(workspaceHeading().textContent).toBe("我的设备");
  });

  it("points to providers when saved credentials no longer decrypt", async () => {
    bridgeMocks.getPreferences.mockResolvedValue({
      values: {
        close_behavior: "hide_to_tray",
        autostart: false,
        autostart_hidden: false,
        core_auto_start: true,
        core_auto_recover: true,
        use_system_proxy: true,
        inference_port: 8317,
        max_concurrent_inspections: 16,
        response_start_timeout_seconds: 0,
        max_request_body_mib: 0,
        locale: "zh-CN",
        theme: "system",
        quota_display_mode: "remaining" as const,
        display_currency: "auto" as const,
        tray: defaultTrayPreferences(),
        updates: defaultUpdatePreferences(),
        desktop_toys: defaultDesktopToys(),
      },
      load_warning: null,
      autostart_actual: false,
      autostart_error: null,
      data_backups: [],
      local_key_storage: null,
    });
    bridgeMocks.getLocalDataStatus.mockResolvedValue({
      unreadable_credentials: 3,
      unreadable_access_tokens: 1,
      audit_key_missing: true,
    });
    await renderApp();
    const openSettings = async () => {
      await act(async () => {
        button("设置").click();
        await Promise.resolve();
        await Promise.resolve();
      });
    };
    const notice = () =>
      container.querySelector('[data-slot="local-data-notice"]');

    await openSettings();
    expect(notice()?.textContent).toContain("有 3 项本地凭据无法解密");
    expect(notice()?.textContent).not.toContain("密钥");
    await act(async () => {
      button("前往提供商").click();
      await Promise.resolve();
    });
    expect(workspaceHeading().textContent).toBe("提供商");

    await openSettings();
    await act(async () => {
      button("本次不再提示").click();
      await Promise.resolve();
    });
    expect(notice()).toBeNull();
    const reads = bridgeMocks.getLocalDataStatus.mock.calls.length;
    // Hiding lasts across pages until the app restarts.
    await act(async () => {
      button("返回 AstrLink").click();
      await Promise.resolve();
    });
    expect(workspaceHeading().textContent).toBe("提供商");
    await openSettings();
    expect(notice()).toBeNull();
    expect(bridgeMocks.getLocalDataStatus).toHaveBeenCalledTimes(reads);
  });

  it("installs only private input and stays on the broker when cancelling or confirming", async () => {
    const native = await import("./native-host/core");
    vi.spyOn(native, "invoke").mockResolvedValue({
      enabled: false,
      grants: [],
      receipts: [],
      sources: ["manual"],
    });
    await renderApp();
    eventMocks.listen.mockResolvedValue(() => {});
    await act(async () => button("隐私输入").click());
    const open = async () => {
      await act(async () => button("安装「私密输入」Skill").click());
      const dialog = document.querySelector<HTMLElement>(
        '[role="alertdialog"]',
      )!;
      expect(workspaceHeading().textContent).toBe("隐私输入");
      expect(dialog.querySelector("[id^='agent-skill-']")).toBeNull();
      expect(
        dialog.querySelector("#agent-install-codex")?.closest("label")
          ?.textContent,
      ).toContain("未安装");
      return dialog;
    };
    const action = (dialog: HTMLElement, label: string) =>
      [...dialog.querySelectorAll("button")].find(
        (b) => b.textContent === label,
      )!;
    const first = await open();
    await act(async () => action(first, "取消").click());
    await settleClosedLayer();
    expect(bridgeMocks.installAgentDebug).not.toHaveBeenCalled();
    const second = await open();
    await act(async () =>
      second.querySelector<HTMLButtonElement>("#agent-install-cursor")!.click(),
    );
    await act(async () => action(second, "安装到 1 个 Agent").click());
    await settleClosedLayer();
    expect(bridgeMocks.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["astrlink-private-input"],
      [{ id: "codex", wsl: null }],
    );
    expect(workspaceHeading().textContent).toBe("隐私输入");
  });

  it("opens the credential broker directly from the sidebar and from agent tools", async () => {
    await renderApp();
    eventMocks.listen.mockResolvedValue(() => {});
    const reads = bridgeMocks.getPrivacyPolicy.mock.calls.length;
    const nav = container.querySelector('[data-slot="sidebar-navigation"]')!;
    expect(nav.querySelector('button[aria-label="隐私输入"]')).not.toBeNull();
    await act(async () => button("隐私输入").click());
    expect(workspaceHeading().textContent).toBe("隐私输入");
    expect(bridgeMocks.getPrivacyPolicy).toHaveBeenCalledTimes(reads);
    await act(async () => button("Agent 工具").click());
    const shortcut = [
      ...container.querySelectorAll<HTMLButtonElement>(
        '[data-slot="workspace"] button',
      ),
    ].find((b) => b.textContent === "隐私输入");
    expect(shortcut).toBeDefined();
    await act(async () => shortcut?.click());
    expect(workspaceHeading().textContent).toBe("隐私输入");
  });

  it.each(["updated", "available", "modified", "renamed"])(
    "announces a %s skill update outside the tools page",
    async (scenario) => {
      const renamed = scenario === "renamed";
      const state = renamed ? "updated" : scenario;
      const to = renamed ? "0.7.1" : "0.7.0";
      const oldKey = "astrlink.skill.seen.api-authorization";
      if (renamed) localStorage.setItem(oldKey, to);
      const key = "astrlink.skill.seen.astrlink-private-input";
      localStorage.removeItem(key);
      const tool = {
        wsl: null,
        detected: true,
        skills: [
          {
            id: "astrlink-private-input",
            installed: true,
            preview_paths: [],
            update: { from: renamed ? to : "0.6.0", to, state },
          },
        ],
        cli_access: "prompt",
        guard: "skill_only",
        guard_installed: false,
        cli_access_installed: false,
      };
      bridgeMocks.getAgentDebugStatus.mockResolvedValue({
        cli_binary: false,
        tools: [
          { ...tool, id: "claude" },
          { ...tool, id: "codex" },
        ],
        shared_paths: [],
        wsl_unchecked: [],
      });
      await renderApp();
      const badge = () => button("Agent 工具").querySelector('[role="status"]');
      expect(badge()?.textContent).toBe("1");
      const notice = updateMocks.info.mock.calls[0][0];
      expect(notice).toContain("「私密输入」Skill");
      expect(notice).toContain(
        renamed
          ? "已从 api-authorization 更名为 astrlink-private-input"
          : state === "modified"
            ? "已跳过更新"
            : to,
      );
      await act(async () => updateMocks.info.mock.calls[0][1].action.onClick());
      const panel = container.querySelector('[aria-label="查看 Skill 更新"]')!;
      expect(panel.textContent).toContain(
        renamed
          ? "api-authorization → astrlink-private-input"
          : "0.6.0 → 0.7.0",
      );
      if (renamed) {
        expect(panel.textContent).toContain("登录服务器、安装软件");
        expect(panel.textContent).toContain("不用发给 Agent");
      } else if (state !== "modified")
        expect(panel.textContent).toContain(
          "路径超出批准范围或查询参数改变时会停止请求",
        );
      expect(panel.textContent).toContain("Claude Code、Codex");
      if (state === "updated") {
        expect(panel.textContent).toContain("新开 Agent 会话后生效");
        expect(badge()).toBeNull();
        expect(localStorage.getItem(key)).toBe(to);
        await act(async () => root.unmount());
        root = createRoot(container);
        await renderApp();
        expect(badge()).toBeNull();
        expect(updateMocks.info).toHaveBeenCalledTimes(1);
      } else {
        expect(badge()?.textContent).toBe("1");
        expect(panel.textContent).toContain(
          state === "modified" ? "保留了本地修改" : "更新 Skill",
        );
        expect(localStorage.getItem(key)).toBeNull();
      }
      localStorage.removeItem(key);
      localStorage.removeItem(oldKey);
    },
  );
  it("offers a delegation update in ACP Link and refreshes only its own notice", async () => {
    const delegateKey = "astrlink.skill.seen.acp-delegate";
    const otherKey = "astrlink.skill.seen.astrlink-debug";
    localStorage.removeItem(delegateKey);
    localStorage.removeItem(otherKey);
    const status = (state: "available" | "updated") => ({
      cli_binary: true,
      shared_paths: [],
      wsl_unchecked: [],
      tools: [
        {
          id: "pi",
          wsl: null,
          detected: true,
          cli_access: "unrestricted",
          cli_access_installed: false,
          guard: "skill_only",
          guard_installed: false,
          skills: [
            {
              id: "acp-delegate",
              installed: true,
              approval: "manual",
              pi_extension: true,
              preview_paths: [],
              update: { state, from: "0.2.0", to: "0.3.1" },
            },
            {
              id: "astrlink-debug",
              installed: true,
              preview_paths: [],
              update: { state: "updated", from: "0.1.0", to: "0.2.0" },
            },
          ],
        },
      ],
    });
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(status("available"));
    await renderApp();
    const badge = () => button("Agent 工具").querySelector('[role="status"]');
    expect(badge()?.textContent).toBe("2");
    await act(async () => button("ACP Link").click());
    const update = button("更新 Pi 的委派 Skill");
    expect(update.closest("li")?.textContent).toContain("0.2.0 → 0.3.1");
    expect(update.closest("li")?.querySelector("[aria-expanded]")).toBeNull();
    await act(async () => update.click());
    const dialog = document.querySelector('[role="alertdialog"]')!;
    expect(dialog.textContent).toContain("更新 Pi 的委派 Skill");
    expect(button("我来确认").getAttribute("aria-checked")).toBe("true");
    expect(
      dialog.querySelector('[role="checkbox"]')?.getAttribute("aria-checked"),
    ).toBe("true");
    bridgeMocks.getAgentDebugStatus.mockResolvedValue(status("updated"));
    await act(async () => button("更新 Skill").click());
    await settleClosedLayer();
    expect(bridgeMocks.installAgentDebug).toHaveBeenCalledExactlyOnceWith(
      ["acp-delegate"],
      [{ id: "pi", wsl: null, approval: "manual" }],
    );
    expect(badge()?.textContent).toBe("1");
    expect(localStorage.getItem(delegateKey)).toBe("0.3.1");
    expect(localStorage.getItem(otherKey)).toBeNull();
    localStorage.removeItem(delegateKey);
  });
  it("opens the agent tools page directly from the main sidebar", async () => {
    await renderApp();

    await act(async () => {
      button("Agent 工具").click();
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("Agent 工具");
    expect(workspaceHeading().textContent).toBe("Agent 工具");
    expect(container.textContent).toContain("工具接入");
    expect(container.textContent).toContain("Cursor");
    expect(container.textContent).toContain("Codex");
    // Claude Code is not detected, so it folds away until opened.
    expect(container.textContent).toContain("未检测到的工具");
    expect(container.textContent).not.toContain("Claude Code");
    expect(bridgeMocks.getAgentDebugStatus).toHaveBeenCalled();
  });

  it("protects unsaved desktop preferences during navigation", async () => {
    bridgeMocks.getPreferences.mockResolvedValue({
      values: {
        close_behavior: "hide_to_tray",
        autostart: false,
        autostart_hidden: false,
        core_auto_start: true,
        core_auto_recover: true,
        use_system_proxy: true,
        inference_port: 8317,
        max_concurrent_inspections: 16,
        response_start_timeout_seconds: 0,
        max_request_body_mib: 0,
        locale: "zh-CN",
        theme: "system",
        quota_display_mode: "remaining" as const,
        display_currency: "auto" as const,
        tray: defaultTrayPreferences(),
        updates: defaultUpdatePreferences(),
        desktop_toys: defaultDesktopToys(),
      },
      load_warning: null,
      autostart_actual: false,
      autostart_error: null,
      data_backups: [],
      local_key_storage: null,
    });
    await renderApp();
    await act(async () => {
      button("设置").click();
      await Promise.resolve();
    });
    await act(async () => button("网关与网络").click());
    const port = container.querySelector<HTMLInputElement>(
      'input[type="number"]',
    );
    if (!port) throw new Error("missing settings port input");
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        "value",
      )?.set;
      setter?.call(port, "9123");
      port.dispatchEvent(new Event("input", { bubbles: true }));
      port.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await act(async () => button("返回 AstrLink").click());
    expect(document.body.textContent).toContain("放弃未保存的修改？");
    expect(workspaceHeading().textContent).toBe("网关与网络");
  });

  it("opens default routing policy without retired routing tabs", async () => {
    await renderApp();
    const serviceCalls = bridgeMocks.listServices.mock.calls.length;
    const requestCalls = bridgeMocks.getUsageSummary.mock.calls.length;

    await act(async () => {
      button("路由").click();
      await Promise.resolve();
    });

    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("路由");
    expect(workspaceHeading().textContent).toBe("路由");
    expect(
      container.querySelector('[data-testid="routing-defaults-panel"]'),
    ).not.toBeNull();
    expect(container.textContent).not.toContain("astrlink/auto");
    expect(container.textContent).not.toContain("通过验收前不可启用");
    expect(container.textContent).not.toContain("训练中 · 不可启用");
    expect(container.textContent).not.toContain("固定路由与别名");
    expect(container.textContent).not.toContain("还没有固定路由");
    expect(
      [...container.querySelectorAll('[role="tab"]')].map(
        (tab) => tab.textContent,
      ),
    ).toEqual(["请求处理", "工具映射", "故障处理", "会话与身份"]);
    expect(container.textContent).not.toContain("mmBERT");
    expect(bridgeMocks.listServices).toHaveBeenCalledTimes(serviceCalls);
    expect(bridgeMocks.getUsageSummary).toHaveBeenCalledTimes(requestCalls);
  });

  it("reads the last 24 hours once when the overview first opens", async () => {
    await renderApp();
    await act(async () => {
      await Promise.resolve();
    });

    // The request sky is hidden by default and reads nothing.
    expect(container.querySelector('[data-slot="request-sky"]')).toBeNull();
    const query = bridgeMocks.getUsageSummary.mock.calls[0]?.[0];
    // Then the last 7 days, which the star trail draws as day rings.
    expect(
      bridgeMocks.getUsageSummary.mock.calls.map(([window]) => window.preset),
    ).toEqual(["1d", "7d"]);
    expect(bridgeMocks.listRequestRecords).not.toHaveBeenCalled();
    expect(query).toMatchObject({ preset: "1d" });
    const from = new Date(query.from as string);
    const to = new Date(query.to as string);
    // 24 local hours, ending with the current one.
    expect(to.getTime() - from.getTime()).toBe(24 * 3_600_000);
    expect(to.getMinutes()).toBe(0);
    expect(from.getTime()).toBeLessThanOrEqual(Date.now());
    expect(to.getTime()).toBeGreaterThan(Date.now());
  });

  it("revalidates the overview silently on return, on a timer, and when shown again", async () => {
    vi.useFakeTimers();
    await renderApp();
    const base = await bridgeMocks.getUsageSummary.mock.results[0].value;
    const usageSection = () =>
      container.querySelector('[aria-labelledby="usage-heading"]');
    // The star trail reads the week again after each new summary; this
    // counts the overview's own 24-hour reads.
    const calls = () => ({
      usage: bridgeMocks.getUsageSummary.mock.calls.filter(
        ([window]) => window.preset === "1d",
      ).length,
      services: bridgeMocks.listServices.mock.calls.length,
      tokens: bridgeMocks.listAccessTokens.mock.calls.length,
    });
    const tick = () =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(60_000);
      });
    let before = calls();
    expect(before.usage).toBe(1);

    // An in-flight background read keeps the panels exactly as they were.
    let resolveSummary: (value: unknown) => void = () => {};
    bridgeMocks.getUsageSummary.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveSummary = resolve;
      }),
    );
    await tick();
    expect(calls()).toEqual({
      usage: before.usage + 1,
      services: before.services + 1,
      tokens: before.tokens + 1,
    });
    expect(usageSection()?.getAttribute("aria-busy")).toBe("false");
    expect(container.querySelector('[data-slot="usage-loading"]')).toBeNull();
    expect(container.textContent).not.toContain("等待刷新");
    await act(async () => {
      resolveSummary({ ...base, totals: { ...base.totals, requests: 987 } });
    });
    expect(usageSection()?.textContent).toContain("987");

    // A failed background read keeps the last good numbers without an error.
    bridgeMocks.getUsageSummary.mockRejectedValueOnce(new Error("offline"));
    await tick();
    expect(usageSection()?.textContent).toContain("987");
    expect(container.textContent).not.toContain("offline");

    // A hidden window skips the timer and catches up once it is shown.
    before = calls();
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    await tick();
    expect(calls()).toEqual(before);
    hidden.mockReturnValue(false);
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    expect(calls().usage).toBe(before.usage + 1);

    // Other pages stop the timer; returning to the overview reads again.
    await act(async () => button("请求").click());
    before = calls();
    await tick();
    expect(calls()).toEqual(before);
    await act(async () => button("概览").click());
    expect(calls()).toEqual({
      usage: before.usage + 1,
      services: before.services + 1,
      tokens: before.tokens + 1,
    });
  });

  it("navigates to the request records page", async () => {
    await renderApp();

    await act(async () => {
      button("请求").click();
      await Promise.resolve();
    });
    expect(
      document.querySelector('[aria-current="page"]')?.textContent,
    ).toContain("请求");
    expect(workspaceHeading().textContent).toBe("请求记录");
  });

  it("ignores an access-token catalog response from an old Core session", async () => {
    vi.useFakeTimers();
    const secondSession: AppSnapshot = {
      ...readySnapshot,
      pid: 84,
      ready: {
        ...readySnapshot.ready!,
        control_url: "http://127.0.0.1:43118",
      },
    };
    bridgeMocks.getCoreStatus
      .mockResolvedValueOnce(readySnapshot)
      .mockResolvedValue(secondSession);

    let resolveOldList:
      | ((value: {
          items: Array<{
            id: string;
            name: string;
            hint: string;
            created_at: string;
          }>;
          next_cursor: null;
        }) => void)
      | undefined;
    bridgeMocks.listAccessTokens
      .mockReturnValueOnce(
        new Promise((resolve) => {
          resolveOldList = resolve;
        }),
      )
      .mockResolvedValue({
        items: [
          {
            id: "token_new",
            name: "New session token",
            hint: "astr_…NEW2",
            created_at: "2026-07-24T10:32:00Z",
          },
        ],
        next_cursor: null,
      });

    await renderApp();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
      await Promise.resolve();
    });
    await act(async () => {
      resolveOldList?.({
        items: [
          {
            id: "token_old",
            name: "Old session token",
            hint: "astr_…OLD1",
            created_at: "2026-07-24T10:30:00Z",
          },
        ],
        next_cursor: null,
      });
      await Promise.resolve();
    });
    await act(async () => button("令牌").click());

    expect(container.textContent).toContain("New session token");
    expect(container.textContent).not.toContain("Old session token");
  });

  it("returns to the service list without an unsaved-changes dialog after saving", async () => {
    bridgeMocks.createService.mockResolvedValue({
      service: {
        id: "service_newapi_saved",
        name: "new-api",
        kind: "newapi",
        enabled: true,
        models: ["gpt-5"],
        capabilities: [
          {
            protocol: "openai.responses",
            mode: "delegated",
            streaming: true,
          },
        ],
        http: {
          base_url: "https://saved.example",
          auth: { scheme: "bearer" },
          credential_ref: "local://service/service_newapi_saved",
        },
        created_at: "2026-07-28T09:00:00Z",
        updated_at: "2026-07-28T09:00:00Z",
      },
      etag: `"sha256:${"b".repeat(64)}"`,
    });
    // Saving without models lists the upstream's first.
    bridgeMocks.probeDraftServiceModels.mockResolvedValue({
      service_id: "",
      protocol: "openai.models",
      model_ids: ["gpt-5"],
    });
    await renderApp();

    await act(async () => button("提供商").click());
    await act(async () => button("添加 API 提供商").click());
    await chooseKindCard("New API");
    await setInput(
      '[data-testid="service-form"] input[type="url"]',
      "https://saved.example",
    );
    await setInput(
      '[data-testid="service-form"] input[type="password"]',
      "secret-key",
    );
    await act(async () => {
      button("保存 API 提供商").click();
      await new Promise<void>((resolve) => setTimeout(resolve, 0));
    });

    expect(bridgeMocks.createService).toHaveBeenCalledOnce();
    expect(bridgeMocks.createService.mock.calls[0]?.[0].models).toEqual([
      "gpt-5",
    ]);
    expect(workspaceHeading().textContent).toBe("提供商");
    expect(container.textContent).not.toContain("放弃未保存的修改？");
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
  });

  it("uses an in-app dialog before leaving an editor with unsaved changes", async () => {
    await renderApp();

    await act(async () => {
      button("提供商").click();
    });
    await act(async () => {
      button("添加 API 提供商").click();
    });
    await chooseKindCard("Codex 订阅");
    await setInput("#service-name", "Unfinished service");
    // Unsaved edits keep the window when it is hidden to the tray.
    expect(bridgeMocks.setMainWindowUnsaved).toHaveBeenLastCalledWith(true);

    const back = container.querySelector<HTMLButtonElement>(
      'button[aria-label="返回 API 提供商列表"]',
    );
    await act(async () => {
      back?.click();
    });

    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
    expect(document.body.textContent).toContain("放弃未保存的修改？");
    expect(workspaceHeading().textContent).toBe("添加 API 提供商");

    await act(async () => {
      button("继续编辑").click();
    });
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(workspaceHeading().textContent).toBe("添加 API 提供商");

    await act(async () => {
      button("路由").click();
    });
    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();

    await act(async () => {
      button("放弃修改并离开").click();
    });
    expect(document.querySelector('[role="alertdialog"]')).toBeNull();
    expect(workspaceHeading().textContent).toBe("路由");
    expect(bridgeMocks.setMainWindowUnsaved).toHaveBeenLastCalledWith(false);
  });
  it("protects default-policy drafts when leaving routing", async () => {
    // The routing panel autosaves 500 ms after an edit. The draft must stay
    // unsaved however slowly a runner moves through the steps below.
    vi.useFakeTimers();
    await renderApp();
    await act(async () => button("路由").click());
    await act(async () => button("故障处理").click());
    const label = "最多重试几次";
    const input = [...container.querySelectorAll("label")]
      .find(
        (item) => item.querySelector(":scope > span")?.textContent === label,
      )
      ?.querySelector("input");
    if (!input) throw new Error(`Missing input: ${label}`);
    await act(async () => {
      Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        "value",
      )!.set!.call(input, "4");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await act(async () => button("概览").click());
    expect(document.querySelector('[role="alertdialog"]')).not.toBeNull();
    expect(workspaceHeading().textContent).toBe("路由");
    await act(async () => button("继续编辑").click());
    expect(input.value).toBe("4");
    await act(async () => button("概览").click());
    await act(async () => button("放弃修改并离开").click());
    expect(workspaceHeading().textContent).toBe("运行概览");
  });

  it("navigates from overview to model statistics and back while keeping overview active in sidebar", async () => {
    const modelPerf = {
      cache_hit_rate: 0.8,
      output_tokens_per_second: 70.5,
      average_ttft_ms: 420,
      average_latency_ms: 1800,
      cache_samples: 10,
      speed_samples: 10,
      ttft_samples: 8,
      latency_samples: 10,
    };
    bridgeMocks.getUsageSummary.mockImplementation(async (window) => {
      const summary = emptyUsageSummary(window);
      summary.totals = {
        ...emptyUsageTotals(),
        requests: 10,
        total_tokens: 12_000,
      };
      summary.by_model = [
        {
          id: "claude-sonnet-4",
          ...emptyUsageTotals(),
          requests: 10,
          total_tokens: 12_000,
          performance: modelPerf,
        },
      ];
      return summary;
    });
    bridgeMocks.getModelStats.mockImplementation(async (model, window) => {
      const stats = emptyModelStats(model, window);
      stats.totals = {
        ...emptyUsageTotals(),
        requests: 10,
        total_tokens: 12_000,
      };
      stats.performance = modelPerf;
      stats.scanned_records = 10;
      return stats;
    });

    await renderApp();

    // Open the native model performance popover and click Compare providers.
    const perfTrigger = container.querySelector<HTMLButtonElement>(
      '[data-testid="model-performance"]',
    )!;
    await act(async () => perfTrigger.click());
    const dialog = document.querySelector('[role="dialog"]')!;
    expect(dialog).toBeTruthy();
    const compareBtn = [...dialog.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("按提供商对比"),
    )!;
    await act(async () => compareBtn.click());
    await settleClosedLayer();

    const workspace = container.querySelector<HTMLElement>(
      '[data-slot="workspace"]',
    )!;
    expect(workspace.getAttribute("data-page")).toBe("modelStats");
    expect(workspace.className).toContain("overflow-hidden");
    expect(workspaceHeading().textContent).toBe("模型统计");
    expect(bridgeMocks.getModelStats).toHaveBeenCalledWith(
      "claude-sonnet-4",
      expect.anything(),
    );

    // Overview remains highlighted in the sidebar while viewing model statistics.
    expect(button("概览").getAttribute("aria-current")).toBe("page");

    // Back button returns to Overview cleanly.
    const backBtn = container.querySelector<HTMLButtonElement>(
      'button[aria-label="运行概览"]',
    )!;
    await act(async () => backBtn.click());
    expect(workspace.getAttribute("data-page")).toBe("overview");
    expect(workspaceHeading().textContent).toBe("运行概览");

    // Footer link in the By model panel also navigates to ModelStats.
    const modelCard = container.querySelector<HTMLElement>(
      '[aria-labelledby="usage-by-model-heading"]',
    )!;
    const footerLink = [...modelCard.querySelectorAll("button")].find((btn) =>
      btn.textContent?.includes("模型统计"),
    )!;
    await act(async () => footerLink.click());
    expect(workspace.getAttribute("data-page")).toBe("modelStats");
    expect(button("概览").getAttribute("aria-current")).toBe("page");
  });

  it("opens subscription accounts workspace, keeps Providers active, and stays on page after toggling an account", async () => {
    const codexA = {
      id: "service_codex_a",
      name: "Codex A",
      kind: "codex_subscription" as const,
      enabled: true,
      models: ["gpt-5"],
      capabilities: [],
      subscription: {
        provider: "openai_codex" as const,
        status: "connected" as const,
        account_hint: "work-a",
      },
      created_at: "2026-10-01T00:00:00Z",
      updated_at: "2026-10-01T00:00:00Z",
    };
    const codexB = {
      ...codexA,
      id: "service_codex_b",
      name: "Codex B",
      subscription: {
        provider: "openai_codex" as const,
        status: "connected" as const,
        account_hint: "work-b",
      },
    };
    bridgeMocks.listServices.mockResolvedValue({
      items: [codexA, codexB],
      next_cursor: null,
    });
    bridgeMocks.getServiceOrder.mockResolvedValue({
      service_ids: [codexA.id, codexB.id],
      etag: '"ord"',
    });
    bridgeMocks.getServicePackages.mockResolvedValue([
      {
        id: "subscription:codex",
        kind: "subscription",
        provider: "openai_codex",
        service_ids: [codexA.id, codexB.id],
        strategy: "auto",
      },
    ]);
    bridgeMocks.getServiceUsage.mockImplementation(async (id: string) => ({
      service_id: id,
      fetched_at: "2026-10-01T12:00:00Z",
      plan_type: id === codexA.id ? "pro" : "plus",
      primary: { used_percent: 25, limit_window_seconds: 18_000 },
    }));
    bridgeMocks.getService.mockResolvedValueOnce({
      service: codexB,
      etag: '"e1"',
    });
    bridgeMocks.updateService.mockResolvedValueOnce({
      service: { ...codexB, enabled: false },
      etag: '"e2"',
    });

    await renderApp();
    await act(async () => button("提供商").click());
    for (let i = 0; i < 4; i++) {
      await act(async () => {
        await Promise.resolve();
      });
    }

    const manageAll = container.querySelector<HTMLButtonElement>(
      '[data-testid="subscription-manage-all"]',
    );
    if (!manageAll) throw new Error("Missing subscription-manage-all button");
    await act(async () => manageAll.click());

    const workspace = container.querySelector<HTMLElement>(
      '[data-slot="workspace"]',
    )!;
    expect(workspace.getAttribute("data-page")).toBe("subscriptionAccounts");
    expect(workspace.className).toContain("overflow-hidden");
    expect(workspaceHeading().textContent).toBe("订阅账号");
    expect(button("提供商").getAttribute("aria-current")).toBe("page");

    // Toggling an account switch must keep the user on SubscriptionAccountsView.
    const switchBtn = container.querySelector<HTMLButtonElement>(
      '[data-testid="package-account"][aria-label="Codex B"] [role="switch"]',
    )!;
    await act(async () => switchBtn.click());
    for (let i = 0; i < 4; i++) {
      await act(async () => {
        await Promise.resolve();
      });
    }
    expect(workspace.getAttribute("data-page")).toBe("subscriptionAccounts");

    // Clicking back returns to the Services list cleanly.
    const backBtn = container.querySelector<HTMLButtonElement>(
      'button[aria-label="提供商"]',
    )!;
    await act(async () => backBtn.click());
    expect(workspace.getAttribute("data-page")).toBe("list");
    expect(button("提供商").getAttribute("aria-current")).toBe("page");
  });

  it("organizes the main sidebar into core 5, gateway 3, and ecosystem 4 and switches into dedicated settings mode", async () => {
    window.__ASTRLINK_DESKTOP_PLATFORM__ = "macos";
    window.__ASTRLINK_DESKTOP_TOYS__ = true;
    presence.native = true;
    try {
      await renderApp();
      const nav = container.querySelector('[data-slot="sidebar-navigation"]')!;
      expect(nav.getAttribute("data-mode")).toBe("main");
      const groups = [...nav.querySelectorAll('[role="group"]')].map((group) =>
        [...group.querySelectorAll<HTMLButtonElement>("button")].map(
          (item) => item.getAttribute("aria-label") ?? item.textContent?.trim(),
        ),
      );
      expect(groups).toEqual([
        ["概览", "请求", "安全", "隐私输入", "我的设备"],
        ["提供商", "令牌", "路由"],
        ["Agent 工具", "ACP Link", "插件", "桌宠"],
      ]);

      // Visit My Devices, then open Settings Mode via Cmd+, and return back to My Devices.
      await act(async () => button("我的设备").click());
      expect(workspaceHeading().textContent).toBe("我的设备");

      await act(async () => {
        window.dispatchEvent(
          new KeyboardEvent("keydown", { key: ",", metaKey: true }),
        );
      });
      const settingsNav = container.querySelector(
        '[data-slot="sidebar-navigation"]',
      )!;
      expect(settingsNav.getAttribute("data-mode")).toBe("settings");
      expect(workspaceHeading().textContent).toBe("常规");
      expect(container.querySelector('[role="tablist"]')).toBeNull();
      const settingsGroups = [
        ...settingsNav.querySelectorAll('[role="group"]'),
      ].map((group) =>
        [...group.querySelectorAll<HTMLButtonElement>("button")].map(
          (item) => item.getAttribute("aria-label") ?? item.textContent?.trim(),
        ),
      );
      expect(settingsGroups).toEqual([
        ["常规", "托盘面板"],
        ["网关与网络", "同步与备份", "元信息"],
        ["关于"],
      ]);

      await act(async () => button("返回 AstrLink").click());
      expect(workspaceHeading().textContent).toBe("我的设备");
      expect(
        container
          .querySelector('[data-slot="sidebar-navigation"]')
          ?.getAttribute("data-mode"),
      ).toBe("main");
    } finally {
      delete window.__ASTRLINK_DESKTOP_PLATFORM__;
      delete window.__ASTRLINK_DESKTOP_TOYS__;
      presence.native = false;
    }
  });
});
