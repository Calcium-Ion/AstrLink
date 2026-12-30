import { KeyFileInput } from "./components/KeyFileInput";
import { useWorkspaceSnapshot } from "./workspace-snapshots";
import { ServiceProxyFields } from "./components/ServiceProxyFields";
import {
  proxyDraft,
  proxyInput,
  validProxyDraft,
  type ProxyDraft,
} from "./service-proxy-model";
import { isWebEdition } from "./edition";
import { ServiceKeysEditor } from "./ServiceKeysEditor";
import { ServiceTerminalDialog } from "./ServiceTerminalDialog";
import { ServiceTestDialog } from "./ServiceTestDialog";
import { PricingWorkspace } from "./PricingWorkspace";
import { useServiceOrder } from "./use-service-order";
import { useServicePerformance } from "./use-service-performance";
import { UsageRangeSelect } from "./components/UsageRangeSelect";
import { resolveUsageWindow, type UsageRangePreset } from "./usage-range";
import { ServiceOrderHelp } from "./ServiceOrderHelp";
import { ClaudeCLINotice } from "./ClaudeCLINotice";
import {
  ServicePackageGrid,
  type CardBilling,
  type ServiceCardActions,
  type StrategyControl,
} from "./ServicePackageGrid";
import { SubscriptionAccountsView } from "./SubscriptionAccountsView";
import { useQuotaEstimates } from "./use-quota-estimates";
import { useCooldownClock } from "./use-cooldown-clock";
import { useServicePackages } from "./use-service-packages";
import {
  cardEnabled,
  nextSubscriptionAccountName,
  packageCards,
  subscriptionPackageIdForKind,
  subscriptionProviderBrands,
  type ServiceFilter,
} from "./service-package-model";
import { useBillingSummary } from "./BillingOverview";
import { ServiceRiskBadge } from "./ServiceRiskBadge";
import { ProtocolModeHelp } from "./ProtocolModeHelp";
import { ServiceEditorTour } from "./ServiceEditorTour";
import { HelpPopover } from "./components/HelpPopover";
import { ClientTypeIcons } from "./components/ClientTypeIcon";
import { useGatewayResponseTimeout } from "./use-gateway-response-timeout";
import { useRoutingDefaults } from "./use-routing-defaults";
import { FailurePolicyEditor } from "./components/FailurePolicyEditor";
import {
  modelRedirectIssues,
  parseFailurePolicy,
  type FailurePolicy,
  type ModelRedirect,
} from "./failure-policy-model";
import { ModelRedirectEditor } from "./components/ModelRedirectEditor";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ClipboardEvent as ReactClipboardEvent } from "react";
import {
  BadgeAlert,
  Boxes,
  ChevronRight,
  Connect as Cable,
  Key as KeyRound,
  Plus,
  RefreshCw,
  Route,
  ScanText,
  SlidersHorizontal,
  SquareStack,
} from "@/components/icons";

import { ChoiceCard } from "@/components/ChoiceCard";
import {
  DialogPicker,
  PickerDialog,
  type DialogPickerGroup,
  type DialogPickerOption,
} from "@/components/DialogPicker";
import { SubscriptionResetDialog } from "./SubscriptionResetDialog";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { ModelBrandIcon } from "@/components/ModelBrandIcon";
import { FormMessage } from "@/components/FormMessage";
import { Field } from "@/components/Field";
import { IconButton } from "@/components/IconButton";
import { SegmentedControl } from "@/components/SegmentedControl";
import { CapabilityToggle } from "@/components/CapabilityToggle";
import { Panel, PanelHeader } from "@/components/Panel";
import { DataRow } from "@/components/DataRow";
import { ServiceKindIcon } from "@/components/ServiceKindIcon";
import { ServiceKindLabel } from "@/components/ServiceKindLabel";
import { StatusBadge } from "@/components/StatusBadge";
import { StatusDot, type StatusTone } from "@/components/StatusDot";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { SearchInput } from "@/components/SearchInput";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import { Switch } from "@/components/ui/switch";
import { PluginIcon, pluginAvatar } from "@/components/PluginIcon";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { RadioGroup } from "@/components/ui/radio-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useExitSnapshot } from "@/lib/exit-snapshot";
import { cn } from "@/lib/utils";

import {
  beginServiceAuthorization,
  cancelServiceAuthorization,
  clearServiceKeyRisk,
  clearServiceRisk,
  completeServiceAuthorization,
  createService,
  deleteService,
  fetchCustomModelList,
  getService,
  getServiceAuthorization,
  getServiceUsage,
  listPlugins,
  logoutService,
  resetServiceUsage,
  openAuthorizationURL,
  probeDraftServiceModels,
  probeServiceModels,
  probeServiceProxy,
  updateService,
} from "./bridge";
import { copyButtonLabel, useCopyFeedback } from "./copy-feedback";
import { currentLocale, i18n, useT } from "./i18n";
import type { AccessTokenSummary } from "./access-token-model";
import type { ConversionEngineCapability } from "./core-model";
import {
  conversionQualityLabels,
  codingPlanPresetIDs,
  httpServicePreset,
  httpServicePresetIDs,
  payAsYouGoPresetIDs,
  localConversionPassthrough,
  localConversionTargets,
  protocolDescriptors,
  protocolEntryPath,
  protocolClients,
  protocolClientTypes,
  protocolLabel,
  serviceAuthLabels,
  serviceSiteForBaseURL,
  supportsLocalConversion,
  vertexExpressCapabilities,
  type HTTPServicePresetID,
  type ProtocolDescriptor,
  type ServiceSiteID,
} from "./service-presets";
import { notify } from "./notify";
import { PageHeader } from "./PageHeader";
import {
  localImportPickerGroup,
  localImportPickerValue,
} from "./LocalImportDialog";
import { decodeModelEditorValue, encodeModelEditorValue } from "./model-editor";
import { modelDiscoveryFailureReason } from "./model-discovery-error";
import { filterModels } from "./model-groups";
import {
  newAPIChannelConnectionFilledFields,
  nextNameForNewAPIChannelConnection,
  parseNewAPIChannelConnection,
  type NewAPIChannelConnection,
  type NewAPIChannelConnectionErrorReason,
} from "./newapi-connection-model";
import { PluginSlot } from "./plugin-ui";
import { PluginLoginField } from "./PluginLogin";
import { PluginProviderStateField } from "./PluginProviderState";
import {
  ConfigSchemaFields,
  schemaProperties,
  startingConfig,
} from "./RequestPluginInstances";
import {
  ServiceModelsEditor,
  type UpstreamModelSnapshot,
} from "./ServiceModelsEditor";
import {
  createDraftKeyClientID,
  draftKeysFromService,
  effectiveKeyStrategy,
  hasServiceKeyPool,
  isMultiLineKeyPaste,
  keyDisplayLabel,
  MAX_SERVICE_KEYS,
  parseBatchKeysInput,
  serviceKeyInputsFromDraft,
  supportsMultiKeyPool,
  validateDraftKeys,
  type DraftServiceKey,
} from "./service-key-pool-model";
import {
  activeServiceRisk,
  validVertexConnection,
  vertexBaseURL,
  vertexLocation,
  serviceAccountSummary,
  responsesWebSocketEnabled,
  serviceBuiltinRedirects,
  withClaudeCodeRedirects,
  pruneModelProtocols,
  sameModelProtocols,
  serviceBuiltinModelProtocol,
  serviceModelFormats,
  withDiscoveredModelProtocols,
  withModelProtocols,
  supportsResponsesWebSocket,
  serviceKindLabel,
  hasPlanUsage,
  bestConversionTarget,
  isModelFormat,
  isSubscriptionKind,
  subscriptionConversionTargets,
  subscriptionKinds,
  subscriptionKindProviders,
  subscriptionNativeCapabilities,
  type HTTPServiceKind,
  type KeyRotationStrategy,
  type ModelDiscoveryProtocol,
  type ModelProtocol,
  type Service,
  type ServiceAuthScheme,
  type ServiceCapability,
  type ServiceCreateInput,
  type ServiceKind,
  type ServicePatchInput,
  type ServicePlugin,
  type ServiceRecord,
  type SubscriptionServiceCreateInput,
  type SubscriptionServiceKind,
} from "./service-model";
import type { PluginList, PluginProvider, PluginTask } from "./plugin-model";
import type { SubscriptionUsageStatus } from "./SubscriptionUsageMeter";
import {
  accountAuthorizationFlows,
  type AuthorizationFlow,
  type AuthorizationSession,
  type SubscriptionMode,
  type SubscriptionProvider,
} from "./subscription-model";
import {
  formatSubscriptionUsageError,
  usageFailureReason,
  resetOutcomeMessage,
  type SubscriptionUsage,
} from "./subscription-usage-model";

/** Tabs of the service editor; `models` is the per-provider model list. */
export type ServiceEditorTab =
  | "connection"
  | "models"
  | "redirects"
  | "protocols"
  | "failure";

/** A kind of provider a plugin adapts, as the add-provider picker offers it. */
export interface PluginProviderChoice {
  plugin: string;
  pluginName: string;
  provider: PluginProvider;
  /** The plugin's icon, as a data URL. */
  icon?: string;
  /** What a task plugin declares: its provider runs generation tasks. */
  task?: PluginTask;
}

/** The kinds of provider the enabled plugins adapt, a task plugin's among them. */
export function pluginProviderChoices(
  list: PluginList,
): PluginProviderChoice[] {
  return list.plugins.flatMap((plugin) =>
    plugin.enabled &&
    (plugin.kind === "task" ||
      plugin.kind === "provider" ||
      plugin.granted_capabilities.includes("provider")) &&
    plugin.providers
      ? plugin.providers.map((provider) => ({
          plugin: plugin.key,
          pluginName: plugin.name,
          provider,
          ...(plugin.icon ? { icon: plugin.icon } : {}),
          ...(plugin.task ? { task: plugin.task } : {}),
        }))
      : [],
  );
}

export type ServiceManagerView =
  | { kind: "list" }
  | {
      kind: "subscriptionAccounts";
      /** Optional package ID to focus when opening the accounts workspace. */
      packageId?: string;
    }
  /** The provider type is picked in a dialog before the editor opens. */
  | {
      kind: "create";
      serviceKind: ServiceKind;
      plugin?: PluginProviderChoice;
      /** Pre-filled from a pasted New API channel connection payload. */
      initialConnection?: NewAPIChannelConnection;
    }
  | {
      kind: "edit";
      serviceId: string;
      /** Editor tab to land on; defaults to the connection tab. */
      tab?: ServiceEditorTab;
    };

export type ServiceCatalogStatus = "blocked" | "loading" | "ready" | "error";

export interface ServiceManagerProps {
  isReady: boolean;
  protocols: ProtocolDescriptor[];
  conversionEngine?: ConversionEngineCapability | null;
  view: ServiceManagerView;
  services: Service[];
  catalogStatus: ServiceCatalogStatus;
  catalogError: string | null;
  onRefresh: () => void | Promise<void>;
  onViewChange: (view: ServiceManagerView) => void;
  onServiceSaved: (service: Service) => void;
  onServiceRemoved: (id: string) => void;
  onDirtyChange: (dirty: boolean) => void;
  /** The gateway address a terminal opened for a provider connects to. */
  inferenceURL?: string;
  /** Opens the import from agent tool configs; omitted where none is readable. */
  onLocalImport?: () => void;
  /** Access tokens, so deleting a provider can warn the ones it strands. */
  accessTokens?: AccessTokenSummary[];
}

/** Limited tokens that would have no provider left once `serviceID` is gone. */
function tokensStrandedBy(
  serviceID: string,
  tokens: AccessTokenSummary[],
  services: Service[],
): AccessTokenSummary[] {
  const live = new Set(services.map((service) => service.id));
  return tokens.filter(
    (token) =>
      token.service_scope === "selected" &&
      token.service_ids.includes(serviceID) &&
      !token.service_ids.some((id) => id !== serviceID && live.has(id)),
  );
}

type Draft = {
  proxy: ProxyDraft;
  failurePolicy?: FailurePolicy;
  kind: ServiceKind;
  name: string;
  enabled: boolean;
  responsesWebSocket: boolean;
  privacyTrusted: boolean;
  baseURL: string;
  authScheme: ServiceAuthScheme;
  headerName: string;
  secret: string;
  removeCredential: boolean;
  keyPoolEnabled: boolean;
  keyStrategy: KeyRotationStrategy;
  keys: DraftServiceKey[];
  models: string[];
  /** This provider's own redirect rules. */
  modelRedirects: ModelRedirect[];
  /** Models pinned to an upstream format. Other models stay automatic. */
  modelProtocols: ModelProtocol[];
  capabilities: ServiceCapability[];
  authorizationFlow: AuthorizationFlow | null;
  modelListPath: string;
  /** The plugin that adapts a provider of kind plugin. */
  plugin?: ServicePlugin;
  /** What the task plugin of a new provider declares. */
  pluginTask?: PluginTask;
  vertexProjectID: string;
  vertexLocation: string;
  vertexImplicitProject: boolean;
};

type ConfirmAction =
  | { kind: "delete"; service: Service }
  | { kind: "logout"; service: Service }
  | { kind: "reset-usage"; service: Service }
  | { kind: "clear-risk"; service: Service }
  | null;

type AuthorizationDialog = {
  service: Service;
  requestedFlow: AuthorizationFlow;
  session: AuthorizationSession;
};

type EditorTab = ServiceEditorTab;

function serviceTypeOptionLabel(kind: ServiceKind): string {
  if (kind === "codex_subscription") return i18n.t("services.codexKind");
  if (kind === "grok_subscription") return i18n.t("services.grokKind");
  return serviceKindLabel(kind);
}

function serviceKindPickerHint(kind: ServiceKind, existingCount = 0): string {
  if (isSubscriptionKind(kind)) {
    const auth = subscriptionOauthLabel(kind);
    const multi =
      existingCount > 0
        ? i18n.t("services.kindPickerSubscriptionExisting", {
            count: existingCount,
          })
        : i18n.t("services.kindPickerSubscriptionMulti");
    return `${auth} · ${multi}`;
  }
  if (kind === "newapi") return i18n.t("services.kindPickerNewapiHint");
  if (kind === "magpie") return i18n.t("services.kindPickerMagpieHint");
  if (kind === "openai_compatible") return "Chat · Completions · Models";
  if (kind === "custom") return i18n.t("services.kindPickerCustomHint");
  return httpServicePreset(kind)
    .sites.map(({ baseURL }) => new URL(baseURL).host)
    .join(" · ");
}

function serviceKindPickerOption(
  kind: ServiceKind,
  countsByKind?: ReadonlyMap<ServiceKind, number>,
): DialogPickerOption<ServiceKind> {
  return {
    value: kind,
    label: serviceKindLabel(kind),
    description: serviceKindPickerHint(kind, countsByKind?.get(kind) ?? 0),
    icon: <ServiceKindIcon kind={kind} size={20} />,
  };
}

const subscriptionPlanKinds: ServiceKind[] = [
  ...subscriptionKinds,
  ...codingPlanPresetIDs,
];

/** Gateways that front other providers' accounts behind one address. */
const gatewayKinds: ServiceKind[] = ["newapi", "magpie"];

function serviceKindPickerGroups(
  services?: readonly Service[],
): DialogPickerGroup<ServiceKind>[] {
  const countsByKind = new Map<ServiceKind, number>();
  for (const service of services ?? []) {
    countsByKind.set(service.kind, (countsByKind.get(service.kind) ?? 0) + 1);
  }
  const toOption = (kind: ServiceKind) =>
    serviceKindPickerOption(kind, countsByKind);
  return [
    {
      label: i18n.t("services.groupSubscription"),
      options: subscriptionPlanKinds.map(toOption),
    },
    {
      label: i18n.t("services.groupGateway"),
      options: gatewayKinds.map(toOption),
    },
    {
      label: i18n.t("services.groupPayAsYouGo"),
      options: payAsYouGoPresetIDs.map(toOption),
    },
    {
      label: i18n.t("services.groupAdvanced"),
      options: httpServicePresetIDs
        .filter(
          (kind) =>
            !gatewayKinds.includes(kind) &&
            !codingPlanPresetIDs.includes(kind) &&
            !payAsYouGoPresetIDs.includes(kind),
        )
        .map(toOption),
    },
  ];
}

function siblingAccountDotTone(service: Service, now: Date): StatusTone {
  if (!service.enabled) return "neutral";
  const risk = activeServiceRisk(service, now);
  if (risk?.state === "suspended") return "negative";
  const status = service.subscription?.status;
  if (status === "needs_reauth" || status === "error") return "negative";
  if (risk || status === "authorizing" || status === "disconnected")
    return "pending";
  return "positive";
}

/** What the picker calls a plugin's provider. */
function pluginChoiceValue(choice: PluginProviderChoice): string {
  return `plugin:${choice.plugin}/${choice.provider.id}`;
}

function newAPIConnectionFillNotice(
  connection: NewAPIChannelConnection,
): string {
  const filled = newAPIChannelConnectionFilledFields(connection);
  if (filled === "both") return i18n.t("services.newapiQuickFillFilledBoth");
  return filled === "url"
    ? i18n.t("services.newapiQuickFillFilledUrl")
    : i18n.t("services.newapiQuickFillFilledKey");
}

function newAPIConnectionErrorNotice(
  reason: NewAPIChannelConnectionErrorReason,
): string {
  if (reason === "invalid_url") {
    return i18n.t("services.newapiQuickFillInvalidUrl");
  }
  if (reason === "invalid_key") {
    return i18n.t("services.newapiQuickFillInvalidKey");
  }
  if (reason === "too_long") {
    return i18n.t("services.newapiQuickFillTooLong");
  }
  return i18n.t("services.newapiQuickFillEmpty");
}

function isEditablePasteTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  if (target instanceof HTMLElement && target.isContentEditable) return true;
  return Boolean(
    target.closest(
      'input, textarea, select, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"]',
    ),
  );
}

function hasOpenModalDialog(): boolean {
  return (
    document.querySelector(
      '[data-slot="dialog-content"], [data-slot="alert-dialog-content"], [role="alertdialog"]',
    ) !== null
  );
}

function applyNewAPIConnectionToDraft(
  current: Draft,
  connection: NewAPIChannelConnection,
  options: { allowAutoName: boolean },
): Draft {
  const defaultName = isSubscriptionKind(current.kind)
    ? ""
    : httpServicePreset(current.kind as HTTPServicePresetID).defaultName;
  return {
    ...current,
    name: nextNameForNewAPIChannelConnection({
      allowAutoName: options.allowAutoName,
      connection,
      currentBaseURL: current.baseURL,
      currentName: current.name,
      defaultName,
    }),
    ...(connection.url ? { baseURL: connection.url } : {}),
    ...(connection.key
      ? current.keyPoolEnabled
        ? {
            keys: current.keys.some(
              (item) => item.secret.trim() === connection.key,
            )
              ? current.keys
              : current.keys.length < MAX_SERVICE_KEYS
                ? [
                    ...current.keys,
                    {
                      clientKey: createDraftKeyClientID(),
                      label: "",
                      enabled: true,
                      secret: connection.key,
                    },
                  ]
                : current.keys,
          }
        : { secret: connection.key, removeCredential: false }
      : {}),
  };
}

/** Asks for the provider type before the add-provider editor opens. */
export function ServiceKindPickerDialog({
  onLocalImport,
  onOpenChange,
  onSelect,
  open,
  services,
}: {
  /** Lists importing from agent tool configs first when given. */
  onLocalImport?: () => void;
  onOpenChange: (open: boolean) => void;
  /** plugin is set for a provider a plugin adapts. */
  onSelect: (
    kind: ServiceKind,
    plugin?: PluginProviderChoice,
    initialConnection?: NewAPIChannelConnection,
  ) => void;
  open: boolean;
  /** Existing services used to show per-provider subscription account counts. */
  services?: readonly Service[];
}) {
  const t = useT();
  // The providers the enabled plugins adapt, read each time the picker opens.
  const [choices, setChoices] = useState<PluginProviderChoice[]>([]);
  useEffect(() => {
    if (!open) return;
    let current = true;
    // Without plugins the picker offers the other kinds alone.
    void Promise.resolve()
      .then(() => listPlugins())
      .then((list) => {
        if (current) setChoices(pluginProviderChoices(list));
      })
      .catch(() => {
        if (current) setChoices([]);
      });
    return () => {
      current = false;
    };
  }, [open]);
  useEffect(() => {
    if (!open) return;
    const onPaste = (event: ClipboardEvent) => {
      if (event.defaultPrevented || isEditablePasteTarget(event.target)) return;
      const parsed = parseNewAPIChannelConnection(
        event.clipboardData?.getData("text") ?? "",
      );
      if (!parsed.matched) return;
      event.preventDefault();
      if (!parsed.ok) {
        notify.error(newAPIConnectionErrorNotice(parsed.reason));
        return;
      }
      onOpenChange(false);
      onSelect("newapi", undefined, parsed.connection);
      notify.success(newAPIConnectionFillNotice(parsed.connection));
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  }, [onOpenChange, onSelect, open]);
  const groups: DialogPickerGroup<string>[] = serviceKindPickerGroups(services);
  if (choices.length > 0)
    groups.push({
      label: t("services.groupPlugins"),
      options: choices.map((choice) => ({
        value: pluginChoiceValue(choice),
        label: choice.provider.name,
        description: t("services.kindPickerPluginHint", {
          plugin: choice.pluginName,
        }),
        icon:
          choice.icon || choice.task ? (
            <PluginIcon
              className="size-5 rounded-sm"
              icon={choice.icon}
              label={pluginAvatar({
                name: choice.pluginName,
                task: choice.task,
              })}
            />
          ) : (
            <ServiceKindIcon kind="plugin" size={20} />
          ),
      })),
    });
  return (
    <PickerDialog<string>
      description={t("services.kindPickerDescription")}
      groups={
        onLocalImport
          ? [localImportPickerGroup(t) as DialogPickerGroup<string>, ...groups]
          : groups
      }
      onOpenChange={onOpenChange}
      onValueChange={(value) => {
        if (value === localImportPickerValue) {
          onLocalImport?.();
          return;
        }
        const choice = choices.find(
          (candidate) => pluginChoiceValue(candidate) === value,
        );
        if (choice) onSelect("plugin", choice);
        else onSelect(value as ServiceKind);
      }}
      open={open}
      title={t("services.kindPickerTitle")}
    />
  );
}

/**
 * A new provider of a kind a plugin adapts: its address, key, protocols and
 * models as the plugin declares them, the protocols it does not serve
 * converted into one it does when it allows that.
 */
function pluginProviderDraft(
  choice: PluginProviderChoice,
  conversionEngine?: ConversionEngineCapability | null,
): Draft {
  const { provider } = choice;
  const declared = provider.protocols.map((entry) => entry.protocol);
  const capabilities: ServiceCapability[] = provider.protocols.map((entry) => ({
    protocol: entry.protocol,
    mode: "native",
    streaming: entry.stream,
  }));
  if (provider.convert) {
    for (const protocol of [
      "openai.responses",
      "openai.chat",
      "anthropic.messages",
      "google.generate_content",
    ]) {
      if (declared.includes(protocol)) continue;
      const target = bestConversionTarget(protocol, declared, conversionEngine);
      if (target)
        capabilities.push({
          protocol,
          mode: "native",
          streaming:
            provider.protocols.find((entry) => entry.protocol === target)
              ?.stream ?? false,
          convert_to: target,
        });
    }
  }
  const scheme = provider.auth.scheme as ServiceAuthScheme;
  return {
    kind: "plugin",
    plugin: { key: choice.plugin, provider: provider.id },
    ...(choice.task ? { pluginTask: choice.task } : {}),
    name: provider.name,
    enabled: true,
    responsesWebSocket: false,
    privacyTrusted: false,
    baseURL: provider.base_url ?? "",
    authScheme: scheme,
    headerName: provider.auth.header_name ?? "",
    secret: "",
    removeCredential: false,
    keyPoolEnabled: false,
    keyStrategy: "priority",
    keys: [],
    proxy: proxyDraft(),
    models: [...(provider.models ?? [])],
    modelRedirects: [],
    modelProtocols: [],
    capabilities,
    authorizationFlow: null,
    modelListPath: "",
    vertexProjectID: "",
    vertexLocation: "",
    vertexImplicitProject: false,
  };
}

/**
 * The only login transport an account offers; null when the user must pick.
 * Pass "official" for a new account: new Claude accounts start official.
 */
function defaultAuthorizationFlow(
  kind: ServiceKind,
  mode: SubscriptionMode | undefined,
): AuthorizationFlow | null {
  if (!isSubscriptionKind(kind)) return null;
  const flows = accountAuthorizationFlows(
    subscriptionKindProviders[kind],
    mode,
  );
  return flows.length === 1 ? flows[0] : null;
}

/**
 * Authorization flow for direct "+ Add account" cloning: uses the provider's
 * single flow when unambiguous, or its primary flow (e.g. browser OAuth for
 * Codex, which automatically falls back to Device Code if loopback is busy).
 */
function quickAddAuthorizationFlow(
  kind: SubscriptionServiceKind,
  mode: SubscriptionMode | undefined,
): AuthorizationFlow {
  return (
    defaultAuthorizationFlow(kind, mode) ??
    accountAuthorizationFlows(subscriptionKindProviders[kind], mode)[0]!
  );
}

function officialClaude(service: Service | null | undefined): boolean {
  return (
    service?.kind === "claude_subscription" &&
    service.subscription?.mode === "official"
  );
}

function subscriptionDefaultName(kind: SubscriptionServiceKind): string {
  if (kind === "antigravity_subscription") return "Antigravity";
  if (kind === "claude_subscription") return "Claude Code";
  if (kind === "grok_subscription") return i18n.t("services.grokName");
  if (kind === "copilot_subscription") return i18n.t("services.copilotName");
  if (kind === "droid_subscription") return i18n.t("services.droidName");
  return i18n.t("services.codexName");
}

function subscriptionKindHint(kind: SubscriptionServiceKind): string {
  if (kind === "antigravity_subscription")
    return i18n.t("services.antigravityHint");
  if (kind === "claude_subscription") return i18n.t("services.claudeKindHint");
  if (kind === "grok_subscription") return i18n.t("services.grokHint");
  if (kind === "copilot_subscription") return i18n.t("services.copilotHint");
  if (kind === "droid_subscription") return i18n.t("services.droidHint");
  return i18n.t("services.codexHint");
}

function subscriptionOauthLabel(kind: ServiceKind): string {
  if (kind === "antigravity_subscription") return "Antigravity OAuth";
  if (kind === "claude_subscription") return "Claude Code OAuth";
  if (kind === "grok_subscription") return i18n.t("services.xaiGrokOauth");
  if (kind === "copilot_subscription") return i18n.t("services.copilotOauth");
  if (kind === "droid_subscription") return i18n.t("services.droidOauth");
  return i18n.t("services.openaiCodexOauth");
}

/** The line under a card's name: the account, or the host of the address. */
function serviceCardDetail(service: Service): string {
  if (!service.http) {
    const hint = service.subscription?.account_hint;
    return hint
      ? subscriptionAccountLabel(service.kind, hint)
      : subscriptionOauthLabel(service.kind);
  }
  const baseURL = service.http.base_url;
  try {
    return new URL(baseURL).host || baseURL;
  } catch {
    return baseURL;
  }
}

function subscriptionAccountLabel(kind: ServiceKind, hint: string): string {
  if (kind === "antigravity_subscription")
    return i18n.t("services.googleAccount", { hint });
  if (kind === "claude_subscription")
    return i18n.t("services.claudeAccount", { hint });
  if (kind === "grok_subscription")
    return i18n.t("services.xaiAccount", { hint });
  if (kind === "copilot_subscription")
    return i18n.t("services.githubAccount", { hint });
  if (kind === "droid_subscription")
    return i18n.t("services.factoryAccount", { hint });
  return i18n.t("services.openaiAccount", { hint });
}

function deviceCodeDescription(
  provider: SubscriptionProvider | undefined,
): string {
  if (provider === "github_copilot")
    return i18n.t("services.copilotDeviceCodeDescription");
  if (provider === "factory_droid")
    return i18n.t("services.droidDeviceCodeDescription");
  return provider === "xai_grok"
    ? i18n.t("services.grokDeviceCodeDescription")
    : i18n.t("services.deviceCodeDescription");
}

/** Kinds whose sign-in waits for a risk confirmation. */
const riskNoticeKinds: ReadonlySet<ServiceKind> = new Set<ServiceKind>([
  "copilot_subscription",
  "droid_subscription",
]);

/** A sign-in to a kind with a risk notice; null when none is pending. */
type RiskStart =
  | { kind: "create"; serviceKind: ServiceKind }
  | { kind: "login"; service: Service; flow: AuthorizationFlow }
  | { kind: "quickAdd"; service: Service }
  | null;

/** The notice for a kind: the consequence first, why, then the rest. */
function riskNoticeCopy(kind: ServiceKind | undefined): {
  title: string;
  consequence: string;
  why: string;
  notes: string[];
  confirm: string;
} {
  if (kind === "droid_subscription") {
    return {
      title: i18n.t("services.droidRiskTitle"),
      consequence: i18n.t("services.droidRiskConsequence"),
      why: i18n.t("services.droidRiskWhy"),
      notes: [
        i18n.t("services.droidRiskOwnAccount"),
        i18n.t("services.droidRiskPrompt"),
      ],
      confirm: i18n.t("services.droidRiskConfirm"),
    };
  }
  return {
    title: i18n.t("services.copilotRiskTitle"),
    consequence: i18n.t("services.copilotRiskConsequence"),
    why: i18n.t("services.copilotRiskWhy"),
    notes: [i18n.t("services.copilotRiskOwnAccount")],
    confirm: i18n.t("services.copilotRiskConfirm"),
  };
}

/** Device-code hint for the kinds that sign in only that way. */
function deviceCodeKindHint(kind: ServiceKind | undefined): string {
  if (kind === "copilot_subscription")
    return i18n.t("services.copilotDeviceCodeHint");
  if (kind === "droid_subscription")
    return i18n.t("services.droidDeviceCodeHint");
  return i18n.t("services.grokDeviceCodeHint");
}

function deviceCodeOnlyKind(kind: ServiceKind | undefined): boolean {
  return (
    kind === "grok_subscription" ||
    kind === "copilot_subscription" ||
    kind === "droid_subscription"
  );
}

function mergeDiscoveredServiceModels(
  current: { models: readonly string[] },
  discovered: readonly string[],
): string[] | null {
  const models = [...new Set([...current.models, ...discovered])].sort();
  if (models.length > 2_000) return null;
  return models;
}

// Applying the preview replaces the whole allowlist, so a service that already
// has models must open with only those checked — never the fresh discoveries.
function initialModelPreviewSelection(
  current: readonly string[],
  preview: readonly string[],
): string[] {
  if (current.length === 0) return [...preview];
  const allowed = new Set(preview);
  return current.filter((model) => allowed.has(model)).sort();
}

type ModelPreview = {
  models: string[];
  selected: string[];
  /** Current allowlist entries the upstream did not return. */
  missing: string[];
  warnings: string[];
  /** Upstream formats the fetched lists named, for models that name one. */
  protocols?: ModelProtocol[];
};

function modelDiscoveryProtocols(draft: Draft): ModelDiscoveryProtocol[] {
  if (draft.kind === "vertex")
    return draft.authScheme === "google_api_key" ? [] : ["openai.models"];
  // A plugin lists its provider's models; Core ignores the protocol.
  if (isSubscriptionKind(draft.kind) || draft.kind === "plugin")
    return ["openai.models"];
  return (["openai.models", "google.models"] as const).filter((protocol) =>
    draft.capabilities.some((capability) => capability.protocol === protocol),
  );
}

// An upstream model list only describes the connection it was fetched with.
function modelDiscoveryKey(draft: Draft): string {
  return JSON.stringify([
    draft.kind,
    draft.baseURL.trim(),
    authForDraft(draft),
    draft.keyPoolEnabled ? null : draft.secret,
    draft.keyPoolEnabled ? draft.keyStrategy : null,
    draft.keyPoolEnabled ? serviceKeyInputsFromDraft(draft.keys) : null,
    draft.removeCredential,
    draft.proxy,
    draft.modelListPath,
    vertexForDraft(draft),
    modelDiscoveryProtocols(draft),
  ]);
}

/**
 * Whether the draft's connection can ask the upstream for its models. A
 * plugin's provider lists its models once it is saved; a task plugin's
 * models are the ones it declares.
 */
function canListModels(draft: Draft, editing: ServiceRecord | null): boolean {
  if (
    draft.kind === "plugin" &&
    (draft.plugin?.provider === "task" || editing === null)
  )
    return false;
  return (
    (draft.kind === "custom" && draft.modelListPath.trim() !== "") ||
    modelDiscoveryProtocols(draft).length > 0
  );
}

/** A failed model list request: the protocol it used, if any, and why. */
type ModelListFailure = { label: string | null; reason: string };

type UpstreamModelList =
  | {
      ok: true;
      models: string[];
      protocols: ModelProtocol[];
      warnings: string[];
      /** Whether this list can flag configured models absent from the upstream. */
      snapshot: boolean;
    }
  | { ok: false; failures: ModelListFailure[] };

function modelListFailureLine(failure: ModelListFailure): string {
  return failure.label ? `${failure.label}：${failure.reason}` : failure.reason;
}

/**
 * Asks the upstream for the draft's models with the requests 「获取模型列表」
 * makes. Callers check `canListModels` first.
 */
async function fetchUpstreamModels(
  draft: Draft,
  editing: ServiceRecord | null,
): Promise<UpstreamModelList> {
  const proxy =
    draft.proxy.mode !== "inherit" || editing?.service.proxy
      ? { proxy: proxyInput(draft.proxy) }
      : {};
  const serviceID = editing ? { service_id: editing.service.id } : {};
  const http = {
    base_url: draft.baseURL.trim(),
    ...vertexForDraft(draft),
    auth: authForDraft(draft),
    ...(draft.keyPoolEnabled
      ? {
          key_strategy: draft.keyStrategy,
          keys: serviceKeyInputsFromDraft(draft.keys),
        }
      : draft.secret.trim()
        ? { credential: { secret: draft.secret } }
        : {}),
  };
  if (draft.kind === "custom" && draft.modelListPath.trim() !== "") {
    try {
      const result = await fetchCustomModelList({
        ...proxy,
        ...serviceID,
        kind: draft.kind,
        http: { ...http, model_list_path: draft.modelListPath.trim() },
      });
      return {
        ok: true,
        models: result.model_ids,
        protocols: [],
        warnings: result.warnings ?? [],
        snapshot: false,
      };
    } catch (cause) {
      return {
        ok: false,
        failures: [{ label: null, reason: modelDiscoveryFailureReason(cause) }],
      };
    }
  }
  const discoveryProtocols = modelDiscoveryProtocols(draft);
  const attempts = await Promise.allSettled(
    discoveryProtocols.map((protocol) =>
      isSubscriptionKind(draft.kind) || draft.kind === "plugin"
        ? probeServiceModels(editing!.service.id, protocol)
        : probeDraftServiceModels({
            ...proxy,
            ...serviceID,
            kind: draft.kind as HTTPServiceKind,
            http,
            protocol,
          }),
    ),
  );
  const models: string[] = [];
  const protocols: ModelProtocol[] = [];
  const failures: ModelListFailure[] = [];
  attempts.forEach((attempt, index) => {
    if (attempt.status === "fulfilled") {
      models.push(...attempt.value.model_ids);
      protocols.push(...(attempt.value.model_protocols ?? []));
    } else {
      failures.push({
        label: protocolLabel(discoveryProtocols[index] ?? "models"),
        reason: modelDiscoveryFailureReason(attempt.reason),
      });
    }
  });
  if (failures.length === attempts.length) return { ok: false, failures };
  return {
    ok: true,
    models,
    protocols,
    warnings: failures.map(modelListFailureLine),
    // The bundled Droid catalog cannot tell whether an account serves a manual ID.
    snapshot: draft.kind !== "droid_subscription",
  };
}

/**
 * The draft listing exactly `selected`, as applying a fetched list does:
 * Claude Code redirects follow the list, and newly listed models take the
 * format the fetched list names.
 */
function withAppliedModels(
  current: Draft,
  selected: readonly string[],
  fetchedProtocols: readonly ModelProtocol[],
): Draft {
  const models = [...new Set(selected)].sort();
  return {
    ...current,
    models,
    modelRedirects: withClaudeCodeRedirects(
      current.kind,
      current.modelRedirects,
      current.models,
      models,
    ),
    modelProtocols: withDiscoveredModelProtocols(
      current.kind,
      pruneModelProtocols(current.modelProtocols, models),
      current.models,
      models,
      [...fetchedProtocols],
    ),
  };
}

/** Why a new provider without models was not saved. */
type ModelFetchNotice =
  | { kind: "failed"; reason: string }
  | { kind: "empty" }
  | { kind: "too_many" }
  | { kind: "unavailable" };

function draftForKind(
  kind: ServiceKind,
  protocols: readonly ProtocolDescriptor[],
  conversionEngine?: ConversionEngineCapability | null,
): Draft {
  if (isSubscriptionKind(kind)) {
    return {
      kind,
      name: subscriptionDefaultName(kind),
      enabled: true,
      responsesWebSocket: kind === "codex_subscription",
      privacyTrusted: false,
      baseURL: "",
      authScheme: "none",
      headerName: "",
      secret: "",
      removeCredential: false,
      keyPoolEnabled: false,
      keyStrategy: "priority",
      keys: [],
      proxy: proxyDraft(),
      models: [],
      modelRedirects: [],
      modelProtocols: [],
      capabilities: subscriptionNativeCapabilities[kind].map((capability) => ({
        ...capability,
      })),
      authorizationFlow: defaultAuthorizationFlow(kind, "official"),
      modelListPath: "",
      vertexProjectID: "",
      vertexLocation: "global",
      vertexImplicitProject: false,
    };
  }
  const preset = httpServicePreset(
    kind as HTTPServicePresetID,
    protocols,
    conversionEngine,
  );
  return {
    kind,
    name: preset.defaultName,
    enabled: true,
    responsesWebSocket: false,
    privacyTrusted: false,
    baseURL: preset.baseURL,
    authScheme: preset.authScheme,
    headerName: preset.headerName,
    secret: "",
    removeCredential: false,
    keyPoolEnabled: false,
    keyStrategy: "priority",
    keys: [],
    proxy: proxyDraft(),
    models: [...(preset.models ?? [])],
    modelRedirects: [],
    modelProtocols: [],
    capabilities: preset.capabilities.map((capability) => ({ ...capability })),
    authorizationFlow: null,
    modelListPath: "",
    vertexProjectID: "",
    vertexLocation: "global",
    vertexImplicitProject: false,
  };
}

function draftFromRecord(record: ServiceRecord): Draft {
  const { service } = record;
  if (isSubscriptionKind(service.kind)) {
    return {
      ...draftForKind(service.kind, []),
      name: service.name,
      proxy: proxyDraft(service.proxy),
      failurePolicy: service.failure_policy,
      enabled: service.enabled,
      responsesWebSocket: responsesWebSocketEnabled(service),
      privacyTrusted: service.privacy_trusted === true,
      models: [...service.models],
      modelRedirects: (service.model_redirects ?? []).map((redirect) => ({
        ...redirect,
      })),
      modelProtocols: (service.model_protocols ?? []).map((entry) => ({
        ...entry,
      })),
      capabilities: service.capabilities.map((capability) => ({
        ...capability,
      })),
    };
  }
  if (!service.http) throw new Error(i18n.t("services.missingHttp"));
  const hasPool = hasServiceKeyPool(service);
  return {
    kind: service.kind,
    name: service.name,
    proxy: proxyDraft(service.proxy),
    failurePolicy: service.failure_policy,
    enabled: service.enabled,
    responsesWebSocket: responsesWebSocketEnabled(service),
    privacyTrusted: service.privacy_trusted === true,
    baseURL: service.http.base_url,
    authScheme: service.http.auth.scheme,
    headerName: service.http.auth.header_name ?? "",
    secret: "",
    removeCredential: false,
    keyPoolEnabled: hasPool,
    keyStrategy: effectiveKeyStrategy(service.http.key_strategy),
    keys: hasPool ? draftKeysFromService(service) : [],
    models: [...service.models],
    modelRedirects: (service.model_redirects ?? []).map((redirect) => ({
      ...redirect,
    })),
    modelProtocols: (service.model_protocols ?? []).map((entry) => ({
      ...entry,
    })),
    authorizationFlow: null,
    capabilities: service.capabilities.map((capability) =>
      wireCapability(capability),
    ),
    modelListPath: service.http.model_list_path ?? "",
    ...(service.plugin ? { plugin: { ...service.plugin } } : {}),
    vertexProjectID: service.http.vertex?.project_id ?? "",
    vertexLocation:
      service.http.vertex?.location ?? vertexLocation(service.http.base_url),
    vertexImplicitProject:
      service.kind === "vertex" &&
      service.http.auth.scheme === "google_service_account" &&
      !service.http.vertex,
  };
}

function wireCapability(capability: ServiceCapability): ServiceCapability {
  return {
    protocol: capability.protocol,
    mode: "native",
    streaming: capability.streaming,
    ...(capability.convert_to ? { convert_to: capability.convert_to } : {}),
  };
}

/** An edit sends the redirect rules only when they changed. */
function redirectPatchFields(
  draft: Draft,
  saved: Service,
): Pick<ServicePatchInput, "model_redirects"> {
  return JSON.stringify(draft.modelRedirects) !==
    JSON.stringify(saved.model_redirects ?? [])
    ? { model_redirects: draft.modelRedirects }
    : {};
}

/** A new service sends its redirect rules only when it has some. */
function redirectCreateFields(
  draft: Draft,
): Pick<ServiceCreateInput, "model_redirects"> {
  return draft.modelRedirects.length > 0
    ? { model_redirects: draft.modelRedirects }
    : {};
}

/** An edit sends the model formats when they changed. `[]` clears them. */
function modelProtocolPatchFields(
  draft: Draft,
  saved: Service,
): Pick<ServicePatchInput, "model_protocols"> {
  const listed = pruneModelProtocols(draft.modelProtocols, draft.models);
  return sameModelProtocols(listed, saved.model_protocols ?? [])
    ? {}
    : { model_protocols: listed };
}

/** A new service sends the formats of the models it lists, if any. */
function modelProtocolCreateFields(
  draft: Draft,
): Pick<ServiceCreateInput, "model_protocols"> {
  const listed = pruneModelProtocols(draft.modelProtocols, draft.models);
  return listed.length > 0 ? { model_protocols: listed } : {};
}

function draftSignature(draft: Draft): string {
  return JSON.stringify({
    ...draft,
    keys: draft.keys.map((item) => ({
      id: item.id ?? null,
      label: item.label,
      enabled: item.enabled,
      secret: item.secret,
      keepSingleCredential: Boolean(item.keepSingleCredential),
      clearRisk: Boolean(item.clearRisk),
    })),
  });
}

function errorMessage(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

function authForDraft(draft: Draft) {
  return draft.authScheme === "custom_header"
    ? { scheme: draft.authScheme, header_name: draft.headerName.trim() }
    : { scheme: draft.authScheme };
}

function vertexForDraft(draft: Draft) {
  return draft.kind === "vertex" &&
    draft.authScheme === "google_service_account" &&
    !draft.vertexImplicitProject
    ? {
        vertex: {
          project_id: draft.vertexProjectID.trim(),
          location: draft.vertexLocation.trim(),
        },
      }
    : {};
}

function vertexDraftIssue(draft: Draft): string | null {
  if (draft.kind !== "vertex") return null;
  if (draft.authScheme === "google_api_key") {
    const candidates = draft.keyPoolEnabled
      ? draft.keys.map((item) => item.secret.trim())
      : [draft.secret.trim()];
    return candidates.some((value) => value.startsWith("{"))
      ? i18n.t("services.vertexUseServiceAccount")
      : null;
  }
  if (
    !draft.vertexImplicitProject &&
    !validVertexConnection(vertexForDraft(draft).vertex!)
  )
    return i18n.t("services.vertexInvalidConfig");
  if (draft.secret.trim()) {
    try {
      const json = JSON.parse(draft.secret);
      if (
        json?.type !== "service_account" ||
        typeof json.project_id !== "string" ||
        !json.project_id ||
        typeof json.client_email !== "string" ||
        !json.client_email ||
        typeof json.private_key !== "string" ||
        !json.private_key
      )
        return i18n.t("services.vertexInvalidCredential");
    } catch {
      return i18n.t("services.vertexInvalidCredential");
    }
  }
  return null;
}

function validateDraft(
  draft: Draft,
  editing: ServiceRecord | null,
): string | null {
  const vertexIssue = vertexDraftIssue(draft);
  if (vertexIssue) return vertexIssue;
  if (!validProxyDraft(draft.proxy)) return i18n.t("serviceProxy.invalid");
  if (draft.name.trim().length === 0 || [...draft.name.trim()].length > 128) {
    return i18n.t("services.nameInvalid");
  }
  if (draft.models.length > 2_000) {
    return i18n.t("services.tooManyModels");
  }
  if (
    draft.models.some(
      (model) => [...model].length < 1 || [...model].length > 256,
    ) ||
    new Set(draft.models).size !== draft.models.length
  ) {
    return i18n.t("services.modelIdsInvalid");
  }
  if (modelRedirectIssues(draft.modelRedirects).some(Boolean)) {
    return i18n.t("services.redirectsInvalid");
  }
  if (isSubscriptionKind(draft.kind)) {
    if (!editing && draft.authorizationFlow === null) {
      return i18n.t("services.chooseLogin");
    }
    return null;
  }
  let parsed: URL;
  try {
    parsed = new URL(draft.baseURL.trim());
  } catch {
    return i18n.t("services.invalidUrl");
  }
  if (
    (parsed.protocol !== "http:" && parsed.protocol !== "https:") ||
    parsed.username !== "" ||
    parsed.password !== "" ||
    parsed.search !== "" ||
    parsed.hash !== ""
  ) {
    return i18n.t("services.urlRules");
  }
  if (draft.authScheme === "custom_header" && draft.headerName.trim() === "") {
    return i18n.t("services.headerRequired");
  }
  if (draft.keyPoolEnabled) {
    if (!supportsMultiKeyPool(draft.kind, draft.authScheme)) {
      return i18n.t("services.keyPool.validation.unsupported");
    }
    const keysIssue = validateDraftKeys(draft.keys);
    if (keysIssue) return keysIssue;
  } else {
    const hasStoredCredential = Boolean(
      editing?.service.http?.credential_ref &&
        editing.service.http.auth.scheme === draft.authScheme,
    );
    if (
      draft.authScheme !== "none" &&
      draft.secret.trim() === "" &&
      !hasStoredCredential
    ) {
      return i18n.t(
        draft.kind === "vertex"
          ? "services.vertexInvalidCredential"
          : "services.keyRequired",
      );
    }
  }
  if (draft.capabilities.length === 0) {
    return i18n.t("services.capabilityRequired");
  }
  return null;
}

/** Subscriptions refresh while the list is visible so risk state stays current. */
const SERVICE_RISK_POLL_INTERVAL_MS = 30_000;

function ModelPreviewDialog({
  preview,
  query,
  onQueryChange,
  onSelectedChange,
  onApply,
  onClose,
}: {
  preview: ModelPreview;
  query: string;
  onQueryChange: (value: string) => void;
  onSelectedChange: (selected: string[]) => void;
  onApply: () => void;
  onClose: () => void;
}) {
  const t = useT();
  const [missingOnly, setMissingOnly] = useState(false);
  const source = missingOnly ? preview.missing : preview.models;
  const filtered = useMemo(() => filterModels(source, query), [source, query]);
  const selectedSet = useMemo(
    () => new Set(preview.selected),
    [preview.selected],
  );
  const missingSet = useMemo(() => new Set(preview.missing), [preview.missing]);
  const filteredSelectedCount = filtered.reduce(
    (count, model) => count + (selectedSet.has(model) ? 1 : 0),
    0,
  );
  const selectedMissingCount = preview.missing.reduce(
    (count, model) => count + (selectedSet.has(model) ? 1 : 0),
    0,
  );
  const hasQuery = query.trim().length > 0;
  const narrowed = hasQuery || missingOnly;

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="flex w-[min(620px,calc(100vw-40px))] max-w-none flex-col sm:max-w-none">
        <DialogHeader>
          <DialogTitle>{t("services.selectModelsTitle")}</DialogTitle>
          <DialogDescription>
            {t("services.selectModelsHint")}
          </DialogDescription>
        </DialogHeader>
        {preview.warnings.length > 0 ? (
          <FormMessage tone="warning">
            {t("services.partialFetchFailed", {
              warnings: preview.warnings.join("；"),
            })}
          </FormMessage>
        ) : null}
        {preview.missing.length > 0 ? (
          <FormMessage
            className="flex flex-wrap items-center gap-x-3 gap-y-1"
            data-testid="model-preview-missing"
            tone="warning"
          >
            <span className="min-w-0 flex-[1_1_240px]">
              {t(
                preview.warnings.length > 0
                  ? "services.previewMissingPartial"
                  : "services.previewMissing",
                { count: preview.missing.length },
              )}
            </span>
            <span className="flex shrink-0 items-center gap-3">
              <Button
                className="h-auto px-0 text-xs"
                onClick={() => setMissingOnly((value) => !value)}
                type="button"
                variant="link"
              >
                {missingOnly
                  ? t("services.showAllModels")
                  : t("services.showMissingOnly")}
              </Button>
              <Button
                className="h-auto px-0 text-xs"
                disabled={selectedMissingCount === 0}
                onClick={() =>
                  onSelectedChange(
                    preview.selected.filter((model) => !missingSet.has(model)),
                  )
                }
                type="button"
                variant="link"
              >
                {t("services.uncheckMissing")}
              </Button>
            </span>
          </FormMessage>
        ) : null}
        {preview.models.length > 0 ? (
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <SearchInput
              className="flex-[1_1_160px]"
              clearLabel={t("common.clearSearch")}
              label={t("services.searchUpstream")}
              onValueChange={onQueryChange}
              placeholder={t("services.searchModels")}
              value={query}
            />
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <Button
                variant="outline"
                disabled={filtered.length === 0}
                onClick={() =>
                  onSelectedChange(
                    [...new Set([...preview.selected, ...filtered])].sort(),
                  )
                }
                type="button"
              >
                {narrowed
                  ? t("services.selectAllMatches", { count: filtered.length })
                  : t("services.selectAll")}
              </Button>
              <Button
                variant="outline"
                disabled={filteredSelectedCount === 0}
                onClick={() => {
                  if (!narrowed) {
                    onSelectedChange([]);
                    return;
                  }
                  const drop = new Set(filtered);
                  onSelectedChange(
                    preview.selected.filter((model) => !drop.has(model)),
                  );
                }}
                type="button"
              >
                {narrowed
                  ? t("services.clearMatches")
                  : t("services.selectNone")}
              </Button>
            </div>
          </div>
        ) : null}
        {/* Only the list shrinks, so notices never push the actions off short windows. */}
        <div className="my-2 grid max-h-[460px] min-h-0 gap-1 overflow-auto">
          {preview.models.length === 0 ? (
            <p>{t("services.emptyUpstream")}</p>
          ) : filtered.length === 0 ? (
            <p>{t("models.noMatch", { query: query.trim() })}</p>
          ) : (
            filtered.map((model) => (
              <Label
                className="flex items-center gap-2 rounded-lg border px-2 py-1.5"
                key={model}
              >
                <Checkbox
                  checked={selectedSet.has(model)}
                  onCheckedChange={(checked) => {
                    const selected =
                      checked === true
                        ? [...new Set([...preview.selected, model])].sort()
                        : preview.selected.filter((item) => item !== model);
                    onSelectedChange(selected);
                  }}
                />
                <ModelBrandIcon model={model} />
                <code className="min-w-0 truncate font-mono text-xs">
                  {encodeModelEditorValue(model)}
                </code>
                {missingSet.has(model) ? (
                  <StatusBadge className="ml-auto" tone="pending">
                    {t("models.missingUpstream")}
                  </StatusBadge>
                ) : null}
              </Label>
            ))
          )}
        </div>
        <small className="mb-2 block text-xs text-muted-foreground">
          {t("services.selectedCount", {
            selected: preview.selected.length,
            total: preview.models.length,
          })}
          {narrowed
            ? t("services.showingFiltered", {
                shown: filtered.length,
                total: preview.models.length,
              })
            : ""}
        </small>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} type="button">
            {t("common.cancel")}
          </Button>
          <Button onClick={onApply} type="button">
            {t("services.applySelected", { count: preview.selected.length })}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ServiceManager({
  isReady,
  protocols,
  conversionEngine = null,
  view,
  services,
  catalogStatus,
  catalogError,
  onRefresh,
  onViewChange,
  onServiceSaved,
  onServiceRemoved,
  onDirtyChange,
  inferenceURL = "",
  onLocalImport,
  accessTokens = [],
}: ServiceManagerProps) {
  const isOverviewView =
    view.kind === "list" || view.kind === "subscriptionAccounts";
  const routingDefaults = useRoutingDefaults(isReady);
  const gatewayTimeout = useGatewayResponseTimeout();
  const serviceOrder = useServiceOrder(
    services,
    isReady && isOverviewView && catalogStatus === "ready",
    onRefresh,
  );
  const t = useT();
  const descriptors = useMemo(
    () => protocolDescriptors(protocols),
    [protocols],
  );
  const [query, setQuery] = useState("");
  const [serviceFilter, setServiceFilter] = useState<ServiceFilter>("all");
  const [kindPickerOpen, setKindPickerOpen] = useState(false);
  const [draft, setDraft] = useState<Draft>(() =>
    draftForKind("codex_subscription", protocols),
  );
  const [editing, setEditing] = useState<ServiceRecord | null>(null);
  const pluginProvider = usePluginProvider(draft.plugin);
  const [baseline, setBaseline] = useState<string | null>(null);
  // A preset address stays read-only until the user asks to type their own.
  const [customSite, setCustomSite] = useState(false);
  const [loadingRecord, setLoadingRecord] = useState(false);
  const [saving, setSaving] = useState(false);
  const [actionID, setActionID] = useState<string | null>(null);
  const addingAccountRef = useRef(false);
  const [error, setError] = useState<string | null>(null);
  const [confirmAction, setConfirmAction] = useState<ConfirmAction>(null);
  const strandedTokens =
    confirmAction?.kind === "delete"
      ? tokensStrandedBy(confirmAction.service.id, accessTokens, services)
      : [];
  const [loginChoice, setLoginChoice] = useState<Service | null>(null);
  const [riskStart, setRiskStart] = useState<RiskStart>(null);
  const [loginChoiceFlow, setLoginChoiceFlow] =
    useState<AuthorizationFlow | null>(null);
  // Closing clears the choice; keep the exit animation on the last one.
  const shownLoginChoice = useExitSnapshot(loginChoice, loginChoice !== null);
  const shownLoginChoiceFlow = useExitSnapshot(
    loginChoiceFlow,
    loginChoice !== null,
  );
  const [authorizationDialog, setAuthorizationDialog] =
    useState<AuthorizationDialog | null>(null);
  const [authorizationCode, setAuthorizationCode] = useState("");
  useEffect(
    () => setAuthorizationCode(""),
    [authorizationDialog?.session.id, authorizationDialog?.session.status],
  );
  const [modelEditor, setModelEditor] = useState("");
  const [probingModels, setProbingModels] = useState(false);
  const [modelPreview, setModelPreview] = useState<ModelPreview | null>(null);
  const [modelPreviewQuery, setModelPreviewQuery] = useState("");
  const currentDiscoveryKey = useRef("");
  currentDiscoveryKey.current = modelDiscoveryKey(draft);
  // Saving a new provider without models fetches them first.
  const [fetchingOnSave, setFetchingOnSave] = useState(false);
  const [modelNotice, setModelNotice] = useState<{
    key: string;
    notice: ModelFetchNotice;
  } | null>(null);
  const [modelAddRequest, setModelAddRequest] = useState(0);
  // Listed models or another connection answer the notice.
  if (
    modelNotice &&
    (modelNotice.key !== currentDiscoveryKey.current || draft.models.length > 0)
  )
    setModelNotice(null);
  const [upstreamModels, setUpstreamModels] = useState<{
    key: string;
    snapshot: UpstreamModelSnapshot;
  } | null>(null);
  const [editorTab, setEditorTab] = useState<EditorTab>("connection");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const editorTabs = useRef<HTMLDivElement>(null);
  const [usageByService, setUsageByService] = useWorkspaceSnapshot<
    Record<
      string,
      {
        status: SubscriptionUsageStatus;
        usage?: SubscriptionUsage;
        error?: string;
      }
    >
  >("service-usage", {});
  const [usageEpoch, setUsageEpoch] = useState(0);
  const [performancePreset, setPerformancePreset] =
    useWorkspaceSnapshot<UsageRangePreset>("service-performance-preset", "7d");
  const performance = useServicePerformance(
    isReady && view.kind === "list",
    performancePreset,
    usageEpoch,
  );
  const servicePackages = useServicePackages(
    isReady && isOverviewView && catalogStatus === "ready",
    services,
    usageByService,
  );
  const quotaEstimates = useQuotaEstimates(
    isReady && isOverviewView,
    usageByService,
  );
  // A refresh moves the window's end to now, like the other list reads.
  const billingWindow = useMemo(
    () => resolveUsageWindow(performancePreset, new Date()),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [performancePreset, usageEpoch],
  );
  const billingSummary = useBillingSummary({
    from: billingWindow.from,
    to: billingWindow.to,
    ready: isReady && view.kind === "list",
    revision: usageEpoch,
  });
  const cardBilling = useMemo<CardBilling>(
    () => ({
      status: billingSummary.status,
      byService: new Map(
        (billingSummary.summary?.by_service ?? []).map((group) => [
          group.service_id,
          group,
        ]),
      ),
    }),
    [billingSummary.status, billingSummary.summary],
  );
  const [refreshingUsageIDs, setRefreshingUsageIDs] = useState<Set<string>>(
    () => new Set(),
  );
  const pendingUsageIDs = useRef(new Set<string>());
  const [testingService, setTestingService] = useState<Service | null>(null);
  const [testingKeyID, setTestingKeyID] = useState<string | null>(null);
  const [clearingKeyID, setClearingKeyID] = useState<string | null>(null);
  const [focusKeyToken, setFocusKeyToken] = useState(0);
  const pendingAddKeyServiceID = useRef<string | null>(null);
  const activeCooldownUntils = useMemo(
    () =>
      isOverviewView
        ? services.flatMap((service) =>
            (service.http?.keys ?? []).map((key) => key.cooldown_until),
          )
        : draft.keyPoolEnabled
          ? draft.keys.map((item) =>
              item.clearRisk ? undefined : item.cooldownUntil,
            )
          : [],
    [draft.keyPoolEnabled, draft.keys, isOverviewView, services],
  );
  const now = useCooldownClock(activeCooldownUntils);
  const [terminalService, setTerminalService] = useState<Service | null>(null);
  const [billingService, setBillingService] = useState<string | null>(null);
  const copyFeedback = useCopyFeedback();
  const loadGeneration = useRef(0);
  const usageGeneration = useRef(0);
  const importedAfterLogin = useRef(new Set<string>());
  const protocolsRef = useRef(protocols);
  protocolsRef.current = protocols;
  const conversionEngineRef = useRef(conversionEngine);
  conversionEngineRef.current = conversionEngine;
  const viewKind = view.kind;
  const createServiceKind = view.kind === "create" ? view.serviceKind : null;
  const createPlugin = view.kind === "create" ? view.plugin : undefined;
  const createPluginKey = createPlugin
    ? `${createPlugin.plugin}/${createPlugin.provider.id}`
    : "";
  const createInitialConnection =
    view.kind === "create" ? view.initialConnection : undefined;
  const editingServiceID = view.kind === "edit" ? view.serviceId : null;
  const requestedEditorTab =
    view.kind === "edit" ? (view.tab ?? "connection") : "connection";
  const connectedUsageIDs = useMemo(
    () =>
      services
        .filter((service) => hasPlanUsage(service))
        .map((service) => service.id)
        .sort()
        .join("\0"),
    [services],
  );

  const loadServiceUsage = useCallback(
    async (id: string, fresh: boolean) => {
      if (pendingUsageIDs.current.has(id)) return;
      const generation = usageGeneration.current;
      pendingUsageIDs.current.add(id);
      setRefreshingUsageIDs((current) => new Set(current).add(id));
      try {
        const usage = await getServiceUsage(id, { fresh });
        if (usageGeneration.current !== generation) return;
        setUsageByService((current) => ({
          ...current,
          [id]: { status: "ready", usage },
        }));
      } catch (cause) {
        const message = formatSubscriptionUsageError(cause);
        const reason = usageFailureReason(cause);
        console.error("AstrLink failed to load subscription usage", id, cause);
        if (usageGeneration.current !== generation) return;
        setUsageByService((current) => ({
          ...current,
          [id]: {
            status: "error",
            usage: current[id]?.usage,
            error: message,
            reason,
          },
        }));
      } finally {
        if (usageGeneration.current === generation) {
          pendingUsageIDs.current.delete(id);
          setRefreshingUsageIDs((current) => {
            const next = new Set(current);
            next.delete(id);
            return next;
          });
        }
      }
    },
    [setUsageByService],
  );

  useEffect(() => {
    pendingUsageIDs.current.clear();
    setRefreshingUsageIDs(new Set());
    if (!isOverviewView || !isReady) return;
    const ids = connectedUsageIDs === "" ? [] : connectedUsageIDs.split("\0");
    const generation = usageGeneration.current + 1;
    usageGeneration.current = generation;
    setUsageByService((current) => {
      const next: Record<
        string,
        {
          status: SubscriptionUsageStatus;
          usage?: SubscriptionUsage;
          error?: string;
        }
      > = {};
      for (const id of ids) {
        // Keep both cached data and cached errors visible during revalidation.
        next[id] = current[id] ?? { status: "loading" };
      }
      return next;
    });
    if (ids.length === 0) return;
    // Entering the page (epoch 0) is fine with Core's 30s snapshot; a bumped
    // epoch is the operator pressing refresh or resetting a window, and they
    // expect the provider's current numbers.
    const fresh = usageEpoch > 0;
    void Promise.all(ids.map((id) => loadServiceUsage(id, fresh)));
    return () => {
      usageGeneration.current += 1;
    };
  }, [
    connectedUsageIDs,
    isOverviewView,
    isReady,
    usageEpoch,
    setUsageByService,
    loadServiceUsage,
  ]);

  const dirty =
    !isOverviewView && baseline !== null && draftSignature(draft) !== baseline;

  useEffect(() => {
    onDirtyChange(dirty);
  }, [dirty, onDirtyChange]);

  useEffect(() => {
    const generation = loadGeneration.current + 1;
    loadGeneration.current = generation;
    setError(null);
    setModelEditor("");
    setModelPreview(null);
    setModelPreviewQuery("");
    setUpstreamModels(null);
    setModelNotice(null);
    // A fetch still running for the editor that was left must not lock this one.
    setFetchingOnSave(false);
    setEditorTab(requestedEditorTab);
    setCustomSite(false);
    setClearingKeyID(null);
    if (isOverviewView) {
      pendingAddKeyServiceID.current = null;
      setFocusKeyToken(0);
      setEditing(null);
      setBaseline(null);
      setLoadingRecord(false);
      return;
    }
    if (view.kind === "create") {
      const base =
        view.serviceKind === "plugin" && view.plugin
          ? pluginProviderDraft(view.plugin, conversionEngineRef.current)
          : draftForKind(
              view.serviceKind,
              protocolsRef.current,
              conversionEngineRef.current,
            );
      const next = view.initialConnection
        ? applyNewAPIConnectionToDraft(base, view.initialConnection, {
            allowAutoName: view.serviceKind === "newapi",
          })
        : base;
      setDraft(next);
      setEditing(null);
      setBaseline(draftSignature(base));
      setLoadingRecord(false);
      return;
    }
    setLoadingRecord(true);
    void getService(view.serviceId)
      .then((record) => {
        if (loadGeneration.current !== generation) return;
        const base = draftFromRecord(record);
        let next = base;
        if (
          pendingAddKeyServiceID.current === record.service.id &&
          supportsMultiKeyPool(base.kind, base.authScheme) &&
          base.keys.length < MAX_SERVICE_KEYS
        ) {
          pendingAddKeyServiceID.current = null;
          next = {
            ...base,
            keyPoolEnabled: true,
            keys: [
              ...base.keys,
              {
                clientKey: createDraftKeyClientID(),
                label: "",
                enabled: true,
                secret: "",
              },
            ],
          };
          setFocusKeyToken((token) => token + 1);
        } else if (pendingAddKeyServiceID.current === record.service.id) {
          pendingAddKeyServiceID.current = null;
        }
        setEditing(record);
        setDraft(next);
        setAdvancedOpen(next.modelListPath.trim() !== "");
        setBaseline(draftSignature(base));
      })
      .catch((cause) => {
        if (loadGeneration.current !== generation) return;
        pendingAddKeyServiceID.current = null;
        setEditing(null);
        setError(errorMessage(cause, t("services.readFailed")));
      })
      .finally(() => {
        if (loadGeneration.current === generation) setLoadingRecord(false);
      });
  }, [
    createInitialConnection,
    createServiceKind,
    createPluginKey,
    editingServiceID,
    requestedEditorTab,
    t,
    viewKind,
  ]);

  const importCodexModelsAfterLogin = useCallback(
    async (service: Service) => {
      if (importedAfterLogin.current.has(service.id)) return;
      importedAfterLogin.current.add(service.id);
      try {
        const [record, probe] = await Promise.all([
          getService(service.id),
          probeServiceModels(service.id, "openai.models"),
        ]);
        const merged = mergeDiscoveredServiceModels(
          { models: record.service.models },
          probe.model_ids,
        );
        if (!merged) {
          notify.error(t("services.loggedInTooMany", { name: service.name }));
          return;
        }
        const unchanged =
          merged.join("\0") === record.service.models.join("\0");
        if (!unchanged) {
          const redirects = record.service.model_redirects ?? [];
          const withRules = withClaudeCodeRedirects(
            record.service.kind,
            redirects,
            record.service.models,
            merged,
          );
          await updateService(service.id, record.etag, {
            models: merged,
            ...(withRules.length !== redirects.length
              ? { model_redirects: withRules }
              : {}),
          });
        }
        notify.success(
          probe.model_ids.length === 0
            ? t("services.loggedInNone", { name: service.name })
            : t("services.loggedInFetched", {
                name: service.name,
                failurePolicy: service.failure_policy,
                count: merged.length,
              }),
        );
        await onRefresh();
      } catch (cause) {
        importedAfterLogin.current.delete(service.id);
        notify.warning(
          errorMessage(
            cause,
            t("services.loggedInFetchFailed", { name: service.name }),
          ),
        );
      }
    },
    [onRefresh, t],
  );

  useEffect(() => {
    const authorizing = services.filter(
      (service) => service.subscription?.status === "authorizing",
    );
    if (!isReady || authorizing.length === 0) return;
    let cancelled = false;
    const check = async () => {
      let completed = false;
      const connected: Service[] = [];
      await Promise.all(
        authorizing.map(async (service) => {
          try {
            const session = await getServiceAuthorization(service.id);
            if (session.status === "completed") {
              completed = true;
              connected.push(service);
            } else if (session.status !== "pending") {
              completed = true;
            }
          } catch {
            completed = true;
          }
        }),
      );
      if (cancelled) return;
      if (completed) await onRefresh();
      for (const service of connected) {
        if (cancelled) return;
        await importCodexModelsAfterLogin(service);
      }
    };
    const timer = window.setInterval(() => void check(), 1_500);
    void check();
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [importCodexModelsAfterLogin, isReady, onRefresh, services]);

  useEffect(() => {
    const active = authorizationDialog;
    if (!isReady || active === null || active.session.status !== "pending") {
      return;
    }
    let stopped = false;
    const check = async () => {
      try {
        const session = await getServiceAuthorization(active.service.id);
        if (stopped) return;
        if (session.status === "completed") {
          setAuthorizationDialog(null);
          await onRefresh();
          await importCodexModelsAfterLogin(active.service);
          return;
        }
        setAuthorizationDialog((current) =>
          current?.service.id === active.service.id
            ? { ...current, session }
            : current,
        );
        if (session.status !== "pending") await onRefresh();
      } catch (cause) {
        if (!stopped) {
          setError(errorMessage(cause, t("services.authStatusFailed")));
        }
      }
    };
    const timer = window.setInterval(() => void check(), 1_500);
    void check();
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [
    authorizationDialog?.service.id,
    authorizationDialog?.session.status,
    importCodexModelsAfterLogin,
    isReady,
    onRefresh,
    t,
  ]);

  const hasRiskPolledServices = services.some(
    (service) => isSubscriptionKind(service.kind) || hasServiceKeyPool(service),
  );
  const serviceListScrollerRef = useRef<HTMLDivElement>(null);
  const riskPollState = useRef({
    actionID,
    catalogStatus,
    onRefresh,
    savingOrder: serviceOrder.saving,
  });
  riskPollState.current = {
    actionID,
    catalogStatus,
    onRefresh,
    savingOrder: serviceOrder.saving,
  };
  useEffect(() => {
    if (!isOverviewView || !isReady || !hasRiskPolledServices) return;
    const timer = window.setInterval(() => {
      const current = riskPollState.current;
      if (document.visibilityState !== "visible") return;
      // A refresh marks the catalog busy, which would cancel a drag in
      // progress and disable row actions mid-click; wait for the next tick.
      if (
        current.catalogStatus === "loading" ||
        current.actionID !== null ||
        current.savingOrder ||
        serviceListScrollerRef.current?.querySelector('[data-sorting="true"]')
      ) {
        return;
      }
      void current.onRefresh();
    }, SERVICE_RISK_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [hasRiskPolledServices, isOverviewView, isReady]);

  const selectKind = (kind: ServiceKind) => {
    const next = draftForKind(kind, protocols, conversionEngine);
    setDraft(next);
    setCustomSite(false);
    setError(null);
  };

  const selectSite = (value: ServiceSiteID | "custom") => {
    if (value === "custom") {
      setCustomSite(true);
      return;
    }
    setCustomSite(false);
    setDraft((current) => {
      if (isSubscriptionKind(current.kind)) return current;
      const preset = httpServicePreset(
        current.kind as HTTPServicePresetID,
        protocols,
        conversionEngine,
      );
      // A saved vendor path on the same site (e.g. /anthropic) is kept.
      if (serviceSiteForBaseURL(preset, current.baseURL) === value) {
        return current;
      }
      const site = preset.sites.find(({ id }) => id === value);
      return site ? { ...current, baseURL: site.baseURL } : current;
    });
  };

  const setConvertTo = (protocol: string, value: string) => {
    setDraft((current) => ({
      ...current,
      capabilities: current.capabilities.map((item) =>
        item.protocol === protocol
          ? {
              protocol: item.protocol,
              mode: "native",
              streaming: item.streaming,
              ...(value !== localConversionPassthrough
                ? { convert_to: value }
                : {}),
            }
          : item,
      ),
    }));
  };

  const toggleCapability = (
    descriptor: ProtocolDescriptor,
    checked: boolean,
    convertTo?: string,
  ) => {
    setDraft((current) => {
      if (!checked) {
        return {
          ...current,
          capabilities: current.capabilities.filter(
            (capability) => capability.protocol !== descriptor.id,
          ),
        };
      }
      if (
        current.capabilities.some(
          (capability) => capability.protocol === descriptor.id,
        )
      ) {
        return current;
      }
      return {
        ...current,
        capabilities: [
          ...current.capabilities,
          {
            protocol: descriptor.id,
            mode: "native",
            streaming: descriptor.streaming,
            ...(convertTo ? { convert_to: convertTo } : {}),
          },
        ],
      };
    });
  };

  const addModels = () => {
    const additions = modelEditor
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean)
      .map(decodeModelEditorValue);
    if (additions.length === 0) {
      setError(t("services.needModelIds"));
      return;
    }
    if (additions.some((model) => [...model].length > 256)) {
      setError(t("services.modelIdTooLong"));
      return;
    }
    const models = [...new Set([...draft.models, ...additions])].sort();
    if (models.length > 2_000) {
      setError(t("services.tooManyModels"));
      return;
    }
    setDraft((current) => ({
      ...current,
      models,
      modelRedirects: withClaudeCodeRedirects(
        current.kind,
        current.modelRedirects,
        current.models,
        models,
      ),
    }));
    setModelEditor("");
    setError(null);
  };

  const discoverModels = async () => {
    const key = currentDiscoveryKey.current;
    const generation = loadGeneration.current;
    const isCurrent = () =>
      currentDiscoveryKey.current === key &&
      loadGeneration.current === generation;
    const vertexIssue = vertexDraftIssue(draft);
    if (vertexIssue) {
      setError(vertexIssue);
      return;
    }
    if (
      draft.kind === "vertex" &&
      draft.removeCredential &&
      !draft.secret.trim()
    ) {
      setError(t("services.vertexInvalidCredential"));
      return;
    }
    if (isSubscriptionKind(draft.kind) && !editing) {
      setError(t("services.saveBeforeFetch"));
      return;
    }
    if (!canListModels(draft, editing)) {
      setError(t("services.enableDiscovery"));
      return;
    }
    setProbingModels(true);
    setError(null);
    try {
      const result = await fetchUpstreamModels(draft, editing);
      if (!isCurrent()) return;
      if (!result.ok) {
        setError(
          t("services.fetchFailedDetail", {
            warnings: result.failures.map(modelListFailureLine).join("；"),
          }),
        );
        return;
      }
      const upstream = new Set(result.models);
      const models = [...new Set([...draft.models, ...upstream])].sort();
      if (models.length > 2_000) {
        setError(t("services.mergeTooMany"));
        return;
      }
      if (result.snapshot) {
        setUpstreamModels({
          key: modelDiscoveryKey(draft),
          snapshot: { models: upstream, partial: result.warnings.length > 0 },
        });
      }
      setModelPreviewQuery("");
      setModelPreview({
        models,
        selected: initialModelPreviewSelection(draft.models, models),
        missing: result.snapshot
          ? draft.models.filter((model) => !upstream.has(model)).sort()
          : [],
        warnings: result.warnings,
        ...(result.snapshot ? { protocols: result.protocols } : {}),
      });
    } finally {
      setProbingModels(false);
    }
  };

  /**
   * Lists the upstream models on a new provider saved without any. Returns
   * the draft to create, or null after telling the operator why it was not
   * saved.
   */
  const fetchModelsBeforeCreate = async (): Promise<Draft | null> => {
    const key = currentDiscoveryKey.current;
    const generation = loadGeneration.current;
    const isCurrent = () =>
      currentDiscoveryKey.current === key &&
      loadGeneration.current === generation;
    const block = (notice: ModelFetchNotice) => {
      setModelNotice({ key, notice });
      setEditorTab("models");
      return null;
    };
    setError(null);
    if (!canListModels(draft, null)) return block({ kind: "unavailable" });
    setFetchingOnSave(true);
    try {
      const result = await fetchUpstreamModels(draft, null);
      if (!isCurrent()) return null;
      if (!result.ok) {
        const reasons = new Set(result.failures.map(({ reason }) => reason));
        return block({
          kind: "failed",
          reason:
            reasons.size === 1
              ? [...reasons][0]!
              : result.failures.map(modelListFailureLine).join("；"),
        });
      }
      const upstream = new Set(result.models);
      if (upstream.size === 0) return block({ kind: "empty" });
      if (upstream.size > 2_000) return block({ kind: "too_many" });
      if (result.snapshot) {
        setUpstreamModels({
          key,
          snapshot: { models: upstream, partial: result.warnings.length > 0 },
        });
      }
      const next = withAppliedModels(draft, [...upstream], result.protocols);
      setDraft(next);
      return next;
    } catch (cause) {
      if (!isCurrent()) return null;
      return block({
        kind: "failed",
        reason: modelDiscoveryFailureReason(cause),
      });
    } finally {
      if (loadGeneration.current === generation) setFetchingOnSave(false);
    }
  };

  const removeDraftModels = (removals: string[]) => {
    if (removals.length === 0) return;
    const drop = new Set(removals);
    setDraft((current) => {
      const models = current.models.filter((model) => !drop.has(model));
      return {
        ...current,
        models,
        modelProtocols: pruneModelProtocols(current.modelProtocols, models),
      };
    });
  };

  const presentAuthorization = (
    service: Service,
    requestedFlow: AuthorizationFlow,
    session: AuthorizationSession,
  ) => {
    if (
      session.flow === "authorization_code" ||
      session.flow === "claude_cli"
    ) {
      setAuthorizationDialog({ service, requestedFlow, session });
      return;
    }
    if (session.flow === "device_code") {
      setAuthorizationDialog({ service, requestedFlow, session });
      notify.success(
        requestedFlow === "browser"
          ? t("services.portsBusy")
          : t("services.deviceStarted"),
      );
      return;
    }
    setAuthorizationDialog(null);
    notify.success(t("services.browserOpened", { name: service.name }));
  };

  const submit = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void save(false);
  };

  const save = async (riskAccepted: boolean) => {
    try {
      if (draft.failurePolicy) parseFailurePolicy(draft.failurePolicy);
    } catch {
      setError(t("failure.invalid"));
      return;
    }
    const issue = validateDraft(draft, editing);
    if (issue) {
      setError(issue);
      return;
    }
    // A new service of these kinds signs in right after it is created, so
    // the risk is confirmed before anything is saved.
    if (!editing && riskNoticeKinds.has(draft.kind) && !riskAccepted) {
      setRiskStart({ kind: "create", serviceKind: draft.kind });
      return;
    }
    // A provider without models never serves a request, so a new one lists
    // the upstream's models before it is created. A plugin's provider lists
    // its models once it is saved.
    let fetched: Draft | null = null;
    if (
      !editing &&
      !isSubscriptionKind(draft.kind) &&
      draft.kind !== "plugin" &&
      draft.models.length === 0
    ) {
      fetched = await fetchModelsBeforeCreate();
      if (!fetched) return;
    }
    const created = fetched ?? draft;
    setSaving(true);
    setError(null);
    try {
      let record: ServiceRecord;
      if (editing) {
        const patch: ServicePatchInput = {
          ...(draft.proxy.mode !== "inherit" || editing?.service.proxy
            ? { proxy: proxyInput(draft.proxy) }
            : {}),
          name: draft.name.trim(),
          enabled: draft.enabled,
          responses_websocket_enabled: draft.responsesWebSocket,
          privacy_trusted: draft.privacyTrusted,
          models: draft.models,
          ...redirectPatchFields(draft, editing.service),
          ...modelProtocolPatchFields(draft, editing.service),
          failure_policy: draft.failurePolicy ?? null,
        };
        if (!isSubscriptionKind(draft.kind)) {
          const hadKeyPool = hasServiceKeyPool(editing.service);
          patch.http = {
            base_url: draft.baseURL.trim(),
            ...vertexForDraft(draft),
            ...(draft.kind === "vertex" && draft.authScheme === "google_api_key"
              ? { vertex: null }
              : {}),
            auth: authForDraft(draft),
            ...(draft.keyPoolEnabled
              ? {
                  key_strategy: draft.keyStrategy,
                  keys: serviceKeyInputsFromDraft(draft.keys),
                }
              : {
                  ...(hadKeyPool ? { keys: null, key_strategy: null } : {}),
                  ...(draft.secret.trim()
                    ? { credential: { secret: draft.secret } }
                    : draft.removeCredential
                      ? { credential: null }
                      : {}),
                }),
            ...(draft.kind === "custom"
              ? { model_list_path: draft.modelListPath.trim() || null }
              : {}),
          };
        }
        patch.capabilities = isSubscriptionKind(draft.kind)
          ? draft.capabilities.map((capability) => ({ ...capability }))
          : draft.capabilities.map(wireCapability);
        record = await updateService(editing.service.id, editing.etag, patch);
        notify.success(t("services.updated"));
      } else {
        let input: ServiceCreateInput;
        if (isSubscriptionKind(draft.kind)) {
          input = {
            ...(draft.proxy.mode !== "inherit"
              ? { proxy: proxyInput(draft.proxy) }
              : {}),
            name: draft.name.trim(),
            kind: draft.kind,
            ...(draft.kind === "claude_subscription"
              ? {
                  subscription_mode:
                    draft.authorizationFlow === "claude_cli"
                      ? "official"
                      : "legacy",
                }
              : {}),
            enabled: draft.enabled,
            responses_websocket_enabled: draft.responsesWebSocket,
            ...(draft.privacyTrusted ? { privacy_trusted: true } : {}),
            models: draft.models,
            ...redirectCreateFields(draft),
            ...modelProtocolCreateFields(draft),
            ...(draft.failurePolicy
              ? { failure_policy: draft.failurePolicy }
              : {}),
            // Omitted capabilities default to the provider's native set.
            ...(draft.capabilities.some((capability) => capability.convert_to)
              ? {
                  capabilities: draft.capabilities.map((capability) => ({
                    ...capability,
                  })),
                }
              : {}),
          };
        } else {
          input = {
            ...(draft.proxy.mode !== "inherit"
              ? { proxy: proxyInput(draft.proxy) }
              : {}),
            name: draft.name.trim(),
            kind: draft.kind as HTTPServiceKind,
            enabled: draft.enabled,
            responses_websocket_enabled: draft.responsesWebSocket,
            ...(draft.privacyTrusted ? { privacy_trusted: true } : {}),
            models: created.models,
            ...redirectCreateFields(created),
            ...modelProtocolCreateFields(created),
            ...(draft.failurePolicy
              ? { failure_policy: draft.failurePolicy }
              : {}),
            http: {
              base_url: draft.baseURL.trim(),
              ...vertexForDraft(draft),
              auth: authForDraft(draft),
              ...(draft.keyPoolEnabled
                ? {
                    key_strategy: draft.keyStrategy,
                    keys: serviceKeyInputsFromDraft(draft.keys),
                  }
                : draft.secret.trim()
                  ? { credential: { secret: draft.secret } }
                  : {}),
              ...(draft.kind === "custom" && draft.modelListPath.trim()
                ? { model_list_path: draft.modelListPath.trim() }
                : {}),
            },
            capabilities: draft.capabilities.map(wireCapability),
            ...(draft.kind === "plugin" && draft.plugin
              ? { plugin: draft.plugin }
              : {}),
          };
        }
        record = await createService(input);
        if (isSubscriptionKind(record.service.kind)) {
          try {
            const flow = draft.authorizationFlow;
            if (flow === null) {
              throw new Error(t("services.chooseLogin"));
            }
            importedAfterLogin.current.delete(record.service.id);
            const authorization = await beginServiceAuthorization(
              record.service.id,
              flow,
            );
            presentAuthorization(record.service, flow, authorization.session);
          } catch (cause) {
            notify.success(t("services.addedLaterLogin"));
            setError(errorMessage(cause, t("services.addedOauthFailed")));
          }
        } else {
          notify.success(
            fetched
              ? t("services.addedWithModels", { count: fetched.models.length })
              : t("services.addedKey"),
          );
        }
      }
      onServiceSaved(record.service);
      setEditing(null);
      setBaseline(null);
      onDirtyChange(false);
      onViewChange({ kind: "list" });
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.saveFailed")));
    } finally {
      setSaving(false);
      setDraft((current) => ({ ...current, secret: "" }));
    }
  };

  const authorize = async (
    service: Service,
    flow: AuthorizationFlow,
    riskAccepted = false,
  ) => {
    setLoginChoice(null);
    setLoginChoiceFlow(null);
    if (riskNoticeKinds.has(service.kind) && !riskAccepted) {
      setRiskStart({ kind: "login", service, flow });
      return;
    }
    setActionID(service.id);
    setError(null);
    try {
      importedAfterLogin.current.delete(service.id);
      const result = await beginServiceAuthorization(service.id, flow);
      presentAuthorization(service, flow, result.session);
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.beginLoginFailed")));
    } finally {
      setActionID(null);
    }
  };

  /**
   * Clones an existing subscription account's configuration (models, redirects,
   * protocols, capabilities, proxy, trust, failure policy, and Claude mode) and
   * starts OAuth immediately right over the current list/accounts view.
   */
  const quickAddSubscriptionAccount = async (
    templateService: Service,
    riskAccepted = false,
  ) => {
    if (
      !isReady ||
      !isSubscriptionKind(templateService.kind) ||
      addingAccountRef.current
    ) {
      return;
    }
    if (riskNoticeKinds.has(templateService.kind) && !riskAccepted) {
      setRiskStart({ kind: "quickAdd", service: templateService });
      return;
    }
    addingAccountRef.current = true;
    setActionID(templateService.id);
    setError(null);
    try {
      const templateRecord = await getService(templateService.id);
      const source = templateRecord.service;
      if (!isSubscriptionKind(source.kind)) return;
      const mode: SubscriptionMode | undefined =
        source.kind === "claude_subscription"
          ? officialClaude(source)
            ? "official"
            : "legacy"
          : undefined;
      const proxyDraftValue = proxyDraft(source.proxy);
      const droppedProxyCredentials =
        source.proxy?.mode === "custom" && Boolean(source.proxy.credential_ref);
      const input: SubscriptionServiceCreateInput = {
        ...(proxyDraftValue.mode !== "inherit"
          ? { proxy: proxyInput(proxyDraftValue) }
          : {}),
        name: nextSubscriptionAccountName(source.kind, services),
        kind: source.kind,
        ...(mode ? { subscription_mode: mode } : {}),
        enabled: true,
        ...(source.responses_websocket_enabled !== undefined
          ? { responses_websocket_enabled: source.responses_websocket_enabled }
          : {}),
        ...(source.privacy_trusted ? { privacy_trusted: true } : {}),
        models: [...source.models],
        ...(source.model_redirects && source.model_redirects.length > 0
          ? {
              model_redirects: source.model_redirects.map((redirect) => ({
                ...redirect,
              })),
            }
          : {}),
        ...(source.model_protocols && source.model_protocols.length > 0
          ? {
              model_protocols: source.model_protocols.map((entry) => ({
                ...entry,
              })),
            }
          : {}),
        ...(source.failure_policy
          ? { failure_policy: source.failure_policy }
          : {}),
        // Omitted capabilities default to the provider's canonical native set.
        ...(source.capabilities.some((capability) => capability.convert_to)
          ? {
              capabilities: source.capabilities.map((capability) => ({
                ...capability,
              })),
            }
          : {}),
      };
      const record = await createService(input);
      if (droppedProxyCredentials) {
        notify.warning(
          t("services.quickAddProxyCredentialsNotice", {
            name: record.service.name,
          }),
        );
      }
      const flow = quickAddAuthorizationFlow(source.kind, mode);
      try {
        importedAfterLogin.current.delete(record.service.id);
        const authorization = await beginServiceAuthorization(
          record.service.id,
          flow,
        );
        presentAuthorization(record.service, flow, authorization.session);
      } catch (cause) {
        notify.success(t("services.addedLaterLogin"));
        setError(errorMessage(cause, t("services.addedOauthFailed")));
      }
      onServiceSaved(record.service);
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.saveFailed")));
    } finally {
      addingAccountRef.current = false;
      setActionID(null);
    }
  };

  const cancelAuthorization = async (service: Service) => {
    setActionID(service.id);
    setError(null);
    try {
      await cancelServiceAuthorization(service.id);
      setAuthorizationDialog((current) =>
        current?.service.id === service.id ? null : current,
      );
      notify.success(t("services.cancelledLogin", { name: service.name }));
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.cancelLoginFailed")));
    } finally {
      setActionID(null);
    }
  };

  const showAuthorization = async (service: Service) => {
    setActionID(service.id);
    setError(null);
    try {
      const session = await getServiceAuthorization(service.id);
      if (
        session.flow === "device_code" ||
        session.flow === "authorization_code" ||
        session.flow === "claude_cli"
      ) {
        setAuthorizationDialog({
          service,
          requestedFlow: session.flow,
          session,
        });
      } else {
        notify.success(t("services.waitingCallback", { name: service.name }));
      }
    } catch (cause) {
      setError(errorMessage(cause, t("services.authStatusFailed")));
    } finally {
      setActionID(null);
    }
  };

  const reopenAuthorizationPage = async () => {
    const url =
      authorizationDialog?.session.device_code?.verification_url ??
      authorizationDialog?.session.authorization_url;
    if (!url) return;
    setError(null);
    try {
      await openAuthorizationURL(url);
    } catch (cause) {
      setError(errorMessage(cause, t("services.openDeviceFailed")));
    }
  };

  const toggleEnabled = async (service: Service) => {
    setActionID(service.id);
    setError(null);
    try {
      const record = await getService(service.id);
      const updated = await updateService(service.id, record.etag, {
        enabled: !record.service.enabled,
      });
      onServiceSaved(updated.service);
      notify.success(
        updated.service.enabled
          ? t("services.enabledToast")
          : t("services.disabledToast"),
      );
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.statusFailed")));
    } finally {
      setActionID(null);
    }
  };

  const clearPoolKeyRiskInList = async (service: Service, keyId: string) => {
    const keys = service.http?.keys ?? [];
    const index = keys.findIndex((item) => item.id === keyId);
    const keyName = index >= 0 ? keyDisplayLabel(keys[index], index) : keyId;
    setActionID(service.id);
    setError(null);
    try {
      const record = await clearServiceKeyRisk(service.id, keyId);
      onServiceSaved(record.service);
      notify.success(t("services.keyPool.riskClearedToast", { name: keyName }));
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.keyPool.riskClearFailed")));
    } finally {
      setActionID(null);
    }
  };

  const togglePoolKeyInList = async (
    service: Service,
    keyId: string,
    enabled: boolean,
  ) => {
    setActionID(service.id);
    setError(null);
    try {
      const record = await getService(service.id);
      const existingKeys = record.service.http?.keys ?? [];
      const index = existingKeys.findIndex((item) => item.id === keyId);
      if (index < 0) {
        setError(t("services.keyPool.keyToggleFailed"));
        await onRefresh();
        return;
      }
      const keyName = keyDisplayLabel(existingKeys[index], index);
      const nextKeys = existingKeys.map((item) => ({
        id: item.id,
        ...(item.label ? { label: item.label } : {}),
        enabled: item.id === keyId ? enabled : item.enabled,
      }));
      const updated = await updateService(service.id, record.etag, {
        http: { keys: nextKeys },
      });
      onServiceSaved(updated.service);
      notify.success(
        t(
          enabled
            ? "services.keyPool.keyEnabledToast"
            : "services.keyPool.keyDisabledToast",
          { name: keyName },
        ),
      );
      await onRefresh();
    } catch (cause) {
      setError(errorMessage(cause, t("services.keyPool.keyToggleFailed")));
    } finally {
      setActionID(null);
    }
  };

  const clearPoolKeyRiskInEditor = async (keyId: string) => {
    if (!editing) return;
    const generation = loadGeneration.current;
    const index = draft.keys.findIndex((item) => item.id === keyId);
    const keyName =
      index >= 0 ? keyDisplayLabel(draft.keys[index], index) : keyId;
    setClearingKeyID(keyId);
    setError(null);
    try {
      const record = await clearServiceKeyRisk(editing.service.id, keyId);
      if (loadGeneration.current !== generation) return;
      setEditing(record);
      setDraft((current) => ({
        ...current,
        keys: current.keys.map((item) =>
          item.id === keyId
            ? {
                ...item,
                clearRisk: false,
                cooldownUntil: undefined,
                risk: undefined,
              }
            : item,
        ),
      }));
      onServiceSaved(record.service);
      notify.success(t("services.keyPool.riskClearedToast", { name: keyName }));
      void onRefresh();
    } catch (cause) {
      if (loadGeneration.current !== generation) return;
      setError(errorMessage(cause, t("services.keyPool.riskClearFailed")));
    } finally {
      if (loadGeneration.current === generation) {
        setClearingKeyID(null);
      }
    }
  };

  const confirmDestructiveAction = async () => {
    if (!confirmAction) return;
    const { service } = confirmAction;
    setConfirmAction(null);
    setActionID(service.id);
    setError(null);
    try {
      if (confirmAction.kind === "reset-usage") {
        const result = await resetServiceUsage(service.id);
        notify.success(resetOutcomeMessage(result.outcome));
        setUsageEpoch((current) => current + 1);
        return;
      }
      if (confirmAction.kind === "logout") {
        const record = await logoutService(service.id);
        onServiceSaved(record.service);
        notify.success(t("services.loggedOut", { name: service.name }));
      } else if (confirmAction.kind === "clear-risk") {
        const record = await clearServiceRisk(service.id);
        onServiceSaved(record.service);
        notify.success(t("services.riskRestored", { name: service.name }));
      } else {
        const record = await getService(service.id);
        await deleteService(service.id, record.etag);
        onServiceRemoved(service.id);
        notify.success(t("services.deleted", { name: service.name }));
      }
      await onRefresh();
    } catch (cause) {
      if (confirmAction.kind === "reset-usage") {
        console.error(
          "AstrLink failed to reset subscription usage",
          service.id,
          cause,
        );
        notify.error(formatSubscriptionUsageError(cause));
        return;
      }
      setError(
        errorMessage(
          cause,
          confirmAction.kind === "logout"
            ? t("services.logoutFailed")
            : confirmAction.kind === "clear-risk"
              ? t("services.riskRestoreFailed")
              : t("services.deleteFailed"),
        ),
      );
    } finally {
      setActionID(null);
    }
  };

  const supportsNewAPIChannelConn =
    draft.kind === "newapi" || draft.plugin?.upstream === "new_api";
  const acceptsNewAPIChannelConnInFields =
    supportsNewAPIChannelConn ||
    ((draft.kind === "openai_compatible" || draft.kind === "custom") &&
      draft.authScheme !== "none");
  const editorAllowAutoName =
    editing === null &&
    (draft.kind === "newapi" ||
      draft.kind === "openai_compatible" ||
      draft.kind === "custom");

  const applyNewAPIConnection = useCallback(
    (connection: NewAPIChannelConnection) => {
      setDraft((current) =>
        applyNewAPIConnectionToDraft(current, connection, {
          allowAutoName: editorAllowAutoName,
        }),
      );
      setError(null);
      notify.success(newAPIConnectionFillNotice(connection));
    },
    [editorAllowAutoName],
  );

  const tryQuickFillFromPaste = (
    event: ReactClipboardEvent,
    enabled: boolean,
  ) => {
    if (!enabled) return;
    const parsed = parseNewAPIChannelConnection(
      event.clipboardData?.getData("text") ?? "",
    );
    if (!parsed.matched) return;
    event.preventDefault();
    if (!parsed.ok) {
      notify.error(newAPIConnectionErrorNotice(parsed.reason));
      return;
    }
    applyNewAPIConnection(parsed.connection);
  };

  const tryQuickFillFromValue = (raw: string, enabled: boolean): boolean => {
    if (!enabled) return false;
    const parsed = parseNewAPIChannelConnection(raw);
    if (!parsed.matched || !parsed.ok) return false;
    applyNewAPIConnection(parsed.connection);
    return true;
  };

  const canPasteNewAPIInList =
    view.kind === "list" &&
    isReady &&
    catalogStatus !== "loading" &&
    billingService === null &&
    testingService === null &&
    terminalService === null &&
    confirmAction === null &&
    loginChoice === null &&
    authorizationDialog === null &&
    riskStart === null &&
    !kindPickerOpen;

  const canPasteNewAPIInEditor =
    !isOverviewView &&
    editorTab === "connection" &&
    supportsNewAPIChannelConn &&
    isReady &&
    !saving &&
    !fetchingOnSave &&
    !loadingRecord &&
    !(view.kind === "edit" && !editing) &&
    riskStart === null;

  useEffect(() => {
    if (!canPasteNewAPIInList && !canPasteNewAPIInEditor) return;
    const onPaste = (event: ClipboardEvent) => {
      if (
        event.defaultPrevented ||
        isEditablePasteTarget(event.target) ||
        hasOpenModalDialog()
      ) {
        return;
      }
      const parsed = parseNewAPIChannelConnection(
        event.clipboardData?.getData("text") ?? "",
      );
      if (!parsed.matched) return;
      event.preventDefault();
      if (!parsed.ok) {
        notify.error(newAPIConnectionErrorNotice(parsed.reason));
        return;
      }
      if (canPasteNewAPIInList) {
        onViewChange({
          kind: "create",
          serviceKind: "newapi",
          initialConnection: parsed.connection,
        });
        notify.success(newAPIConnectionFillNotice(parsed.connection));
        return;
      }
      applyNewAPIConnection(parsed.connection);
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  }, [
    applyNewAPIConnection,
    canPasteNewAPIInEditor,
    canPasteNewAPIInList,
    onViewChange,
  ]);

  // Both the editor ("Add and sign in") and the list ("Sign in") start a
  // sign-in, so either view can show the risk confirmation.
  const riskNotice = riskNoticeCopy(
    riskStart?.kind === "create"
      ? riskStart.serviceKind
      : riskStart?.service.kind,
  );
  const riskConfirm = (
    <ConfirmDialog
      confirmLabel={riskNotice.confirm}
      description={
        <>
          <FormMessage asChild tone="warning">
            <div className="space-y-1 p-3">
              <p className="text-sm font-semibold">{riskNotice.consequence}</p>
              <p>{riskNotice.why}</p>
            </div>
          </FormMessage>
          <ul className="list-disc space-y-1 pl-4">
            {riskNotice.notes.map((note) => (
              <li key={note}>{note}</li>
            ))}
          </ul>
        </>
      }
      onCancel={() => setRiskStart(null)}
      onConfirm={() => {
        const start = riskStart;
        setRiskStart(null);
        if (start?.kind === "create") void save(true);
        else if (start?.kind === "login")
          void authorize(start.service, start.flow, true);
        else if (start?.kind === "quickAdd")
          void quickAddSubscriptionAccount(start.service, true);
      }}
      open={riskStart !== null}
      title={riskNotice.title}
      tone="warning"
    />
  );

  // Rendered in both overview and editor views so quick-adding a sibling account
  // from inside Create/Edit opens the OAuth/Device Code/Claude CLI dialog right away.
  const authorizationModal = authorizationDialog ? (
    <Dialog open onOpenChange={(open) => !open && setAuthorizationDialog(null)}>
      <DialogContent className="max-w-[460px] sm:max-w-[460px]">
        <DialogHeader>
          <DialogTitle>
            {authorizationDialog.session.flow === "claude_cli"
              ? t("services.claudeCLI.loginTitle")
              : authorizationDialog.session.flow === "authorization_code"
                ? t("services.claudeOauth")
                : t("services.deviceCodeTitle")}
          </DialogTitle>
          <DialogDescription>
            {authorizationDialog.session.flow === "claude_cli"
              ? isWebEdition
                ? t("services.claudeCLI.loginHintServer")
                : t("services.claudeCLI.loginHintDesktop")
              : authorizationDialog.session.flow === "authorization_code"
                ? t("services.claudeOauthHint")
                : deviceCodeDescription(authorizationDialog.session.provider)}
          </DialogDescription>
        </DialogHeader>
        {authorizationDialog.requestedFlow === "browser" ? (
          <FormMessage tone="warning">
            {t("services.portsBusyAuto")}
          </FormMessage>
        ) : null}
        {authorizationDialog.session.status === "pending" &&
        (authorizationDialog.session.flow === "authorization_code" ||
          authorizationDialog.session.flow === "claude_cli") ? (
          <form
            className="grid gap-4"
            onSubmit={async (event) => {
              event.preventDefault();
              const active = authorizationDialog;
              setActionID(active.service.id);
              setError(null);
              const code = authorizationCode;
              setAuthorizationCode("");
              try {
                const session = await completeServiceAuthorization(
                  active.service.id,
                  active.session.id,
                  code,
                );
                setAuthorizationDialog((current) =>
                  current?.session.id === active.session.id
                    ? { ...current, session }
                    : current,
                );
                await onRefresh();
              } catch (cause) {
                setError(errorMessage(cause, t("services.codeExchangeFailed")));
              } finally {
                setActionID(null);
              }
            }}
          >
            <Field
              htmlFor="claude-authorization-code"
              label={t("services.authorizationCode")}
            >
              <Input
                id="claude-authorization-code"
                aria-label={t("services.authorizationCode")}
                type="password"
                autoComplete="off"
                placeholder={
                  authorizationDialog.session.flow === "claude_cli"
                    ? undefined
                    : "code#state"
                }
                value={authorizationCode}
                maxLength={8192}
                onChange={(event) => setAuthorizationCode(event.target.value)}
              />
            </Field>
            {error ? <FormMessage tone="error">{error}</FormMessage> : null}
            <DialogFooter>
              <Button
                variant="outline"
                type="button"
                disabled={actionID === authorizationDialog.service.id}
                onClick={() =>
                  void cancelAuthorization(authorizationDialog.service)
                }
              >
                {t("services.cancelLogin")}
              </Button>
              <Button
                variant="outline"
                type="button"
                onClick={() => void reopenAuthorizationPage()}
              >
                {t("services.reopenLogin")}
              </Button>
              <Button
                type="submit"
                disabled={
                  !authorizationCode.trim() ||
                  actionID === authorizationDialog.service.id
                }
              >
                {t("services.completeLogin")}
              </Button>
            </DialogFooter>
          </form>
        ) : authorizationDialog.session.status === "pending" &&
          authorizationDialog.session.device_code ? (
          <>
            <p className="text-sm leading-6 text-muted-foreground">
              {authorizationDialog.session.provider === "xai_grok"
                ? t("services.grokEnterDeviceCode")
                : authorizationDialog.session.provider === "github_copilot"
                  ? t("services.copilotEnterDeviceCode")
                  : authorizationDialog.session.provider === "factory_droid"
                    ? t("services.droidEnterDeviceCode")
                    : t("services.enterDeviceCode")}
            </p>
            <div className="flex items-center justify-between gap-3 rounded-md border border-primary/20 bg-accent p-3">
              <code className="font-mono text-xl font-semibold tracking-[0.08em] text-accent-foreground select-all">
                {authorizationDialog.session.device_code.user_code}
              </code>
              <Button
                variant="outline"
                onClick={() =>
                  copyFeedback.copy(
                    "codex-device-code",
                    authorizationDialog.session.device_code?.user_code ?? "",
                  )
                }
                type="button"
              >
                {copyButtonLabel(
                  copyFeedback,
                  "codex-device-code",
                  t("services.copyCode"),
                )}
              </Button>
            </div>
            <small className="mt-2 block text-xs text-muted-foreground">
              {authorizationDialog.session.provider === "xai_grok"
                ? t("services.grokDeviceHint")
                : authorizationDialog.session.provider === "github_copilot"
                  ? t("services.copilotDeviceHint")
                  : authorizationDialog.session.provider === "factory_droid"
                    ? t("services.droidDeviceHint")
                    : t("services.deviceDisabledHint")}
            </small>
            <DialogFooter>
              <Button
                variant="outline"
                disabled={actionID === authorizationDialog.service.id}
                onClick={() =>
                  void cancelAuthorization(authorizationDialog.service)
                }
                type="button"
              >
                {t("services.cancelLogin")}
              </Button>
              <Button
                onClick={() => void reopenAuthorizationPage()}
                type="button"
              >
                {t("services.reopenLogin")}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <>
            <p className="text-sm text-muted-foreground" role="status">
              {authorizationDialog.session.status === "failed"
                ? authorizationDialog.session.error?.code ===
                  "copilot_not_entitled"
                  ? t("services.copilotNotEntitled")
                  : authorizationDialog.session.error?.code ===
                      "factory_no_organization"
                    ? t("services.droidNoOrganization")
                    : (authorizationDialog.session.error?.message ??
                      t("services.deviceFailed"))
                : authorizationDialog.session.status === "expired"
                  ? t("services.deviceExpired")
                  : authorizationDialog.session.status === "cancelled"
                    ? t("services.deviceCancelled")
                    : t("services.loginDone")}
            </p>
            <DialogFooter>
              <Button
                onClick={() => setAuthorizationDialog(null)}
                type="button"
              >
                {t("common.close")}
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  ) : null;

  if (view.kind === "list" || view.kind === "subscriptionAccounts") {
    const busy = catalogStatus === "loading";
    const suspendedCount = services.filter(
      (service) =>
        service.enabled &&
        activeServiceRisk(service, now)?.state === "suspended",
    ).length;
    const suspendedKeyCount = services.reduce(
      (count, service) =>
        service.enabled
          ? count +
            (service.http?.keys?.filter(
              (key) => key.enabled && key.risk?.state === "suspended",
            ).length ?? 0)
          : count,
      0,
    );
    const cards = packageCards(serviceOrder.ordered, servicePackages.packages);
    const enabledCards = cards.filter(cardEnabled).length;
    const filtered = !!query.trim() || serviceFilter !== "all";
    const startLogin = (service: Service) => {
      setLoginChoice(service);
      setLoginChoiceFlow(
        defaultAuthorizationFlow(service.kind, service.subscription?.mode),
      );
      setError(null);
    };
    const serviceMenu = (service: Service) => {
      const subscription = service.subscription;
      const acting = actionID === service.id;
      return (
        <>
          <DropdownMenuItem
            disabled={acting}
            onSelect={() =>
              onViewChange({ kind: "edit", serviceId: service.id })
            }
          >
            {t("services.editAction")}
          </DropdownMenuItem>
          {isSubscriptionKind(service.kind) ? (
            <DropdownMenuItem
              disabled={acting || !isReady || actionID !== null}
              onSelect={() => void quickAddSubscriptionAccount(service)}
            >
              {t("packages.addSameProviderAccount")}
            </DropdownMenuItem>
          ) : null}
          {subscription?.status === "authorizing" ? (
            <>
              <DropdownMenuItem
                disabled={acting}
                onSelect={() => void showAuthorization(service)}
              >
                {acting ? t("common.processing") : t("services.viewLogin")}
              </DropdownMenuItem>
              <DropdownMenuItem
                disabled={acting}
                onSelect={() => void cancelAuthorization(service)}
              >
                {t("services.cancelLogin")}
              </DropdownMenuItem>
            </>
          ) : subscription ? (
            <DropdownMenuItem
              disabled={acting}
              onSelect={() => startLogin(service)}
            >
              {acting
                ? t("common.processing")
                : subscription.status === "connected"
                  ? t("services.resignIn")
                  : t("services.signIn")}
            </DropdownMenuItem>
          ) : null}
          {subscription?.status === "connected" ? (
            <DropdownMenuItem
              disabled={acting}
              onSelect={() => setConfirmAction({ kind: "logout", service })}
            >
              {t("services.signOut")}
            </DropdownMenuItem>
          ) : null}
          {isWebEdition ? null : (
            <DropdownMenuItem
              disabled={acting || !isReady || !inferenceURL}
              onSelect={() => setTerminalService(service)}
            >
              {t("services.openInTerminal")}
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem
            disabled={acting}
            onSelect={() => setConfirmAction({ kind: "delete", service })}
            variant="destructive"
          >
            {acting ? t("common.processing") : t("common.delete")}
          </DropdownMenuItem>
        </>
      );
    };
    const strategyControl: StrategyControl = {
      savingID: servicePackages.savingID,
      error: servicePackages.strategyError,
      onChange: (id, strategy) =>
        void servicePackages.setStrategy(id, strategy),
      onSetPreferred: (packageId, serviceId, strategy) =>
        void servicePackages.setPreferred(packageId, serviceId, strategy),
    };
    const cardActions: ServiceCardActions = {
      menu: serviceMenu,
      risk: (service) => {
        const risk = activeServiceRisk(service, now);
        return risk ? (
          <ServiceRiskBadge
            disabled={!isReady || actionID === service.id}
            now={now}
            onRestore={() => setConfirmAction({ kind: "clear-risk", service })}
            risk={risk}
            serviceId={service.id}
            serviceName={service.name}
          />
        ) : null;
      },
      detail: serviceCardDetail,
      edit: (service) => onViewChange({ kind: "edit", serviceId: service.id }),
      reset: (service) => setConfirmAction({ kind: "reset-usage", service }),
      test: (service) => {
        setTestingKeyID(null);
        setTestingService(service);
      },
      testKey: (service, keyId) => {
        setTestingKeyID(keyId);
        setTestingService(service);
      },
      clearKeyRisk: (service, keyId) =>
        void clearPoolKeyRiskInList(service, keyId),
      toggleKey: (service, keyId, enabled) =>
        void togglePoolKeyInList(service, keyId, enabled),
      addKey: (service) => {
        pendingAddKeyServiceID.current = service.id;
        onViewChange({
          kind: "edit",
          serviceId: service.id,
          tab: "connection",
        });
      },
      toggle: (service) => void toggleEnabled(service),
      login: startLogin,
      billing: (service) => setBillingService(service.id),
      retryUsage: (members) => {
        for (const service of members)
          if (hasPlanUsage(service)) void loadServiceUsage(service.id, true);
      },
      addAccount: (service) => void quickAddSubscriptionAccount(service),
      managePackage: (packageId) =>
        onViewChange({
          kind: "subscriptionAccounts",
          ...(packageId ? { packageId } : {}),
        }),
      addSubscription: () => setKindPickerOpen(true),
      addRelay: () => setKindPickerOpen(true),
      clearFilters: () => {
        setQuery("");
        setServiceFilter("all");
      },
    };
    const refreshAll = () => {
      setUsageEpoch((value) => value + 1);
      void onRefresh();
    };
    return (
      <div className="flex min-h-0 w-full min-w-0 flex-1 flex-col overflow-hidden">
        {billingService !== null ? (
          <PricingWorkspace
            services={services}
            initialServiceId={billingService}
            onClose={() => setBillingService(null)}
          />
        ) : null}
        <ServiceKindPickerDialog
          onLocalImport={onLocalImport}
          onOpenChange={setKindPickerOpen}
          onSelect={(serviceKind, plugin, initialConnection) =>
            onViewChange({
              kind: "create",
              serviceKind,
              ...(plugin ? { plugin } : {}),
              ...(initialConnection ? { initialConnection } : {}),
            })
          }
          open={kindPickerOpen}
          services={services}
        />
        {view.kind === "subscriptionAccounts" ? (
          <SubscriptionAccountsView
            actingID={actionID}
            actions={cardActions}
            busy={busy}
            error={error}
            estimates={quotaEstimates}
            initialPackageId={view.packageId}
            now={now}
            onAddAccount={(service) =>
              void quickAddSubscriptionAccount(service)
            }
            onAddSubscription={() => setKindPickerOpen(true)}
            onBack={() => onViewChange({ kind: "list" })}
            onRefresh={refreshAll}
            onReloadPackages={servicePackages.reload}
            packages={servicePackages.packages}
            packagesError={servicePackages.error}
            ready={isReady}
            refreshing={refreshingUsageIDs}
            services={serviceOrder.ordered}
            strategy={strategyControl}
            usage={usageByService}
          />
        ) : (
          <section
            className="@container gutter-frame flex min-h-0 w-full min-w-0 flex-1 flex-col overflow-hidden"
            aria-labelledby="service-heading"
          >
            <PageHeader
              variant="compact"
              className="flex-wrap gap-y-2 @max-[360px]:gap-2"
              title={t("services.title")}
              titleId="service-heading"
              titleSuffix={
                <SegmentedControl<ServiceFilter>
                  label={t("services.filterStatus")}
                  onValueChange={setServiceFilter}
                  options={[
                    {
                      value: "all",
                      label: t("services.filterAll"),
                      count: cards.length,
                    },
                    {
                      value: "enabled",
                      label: t("services.filterEnabled"),
                      count: enabledCards,
                    },
                    {
                      value: "disabled",
                      label: t("services.filterDisabled"),
                      count: cards.length - enabledCards,
                    },
                  ]}
                  value={serviceFilter}
                />
              }
              actionsClassName="ml-auto min-w-0 shrink flex-wrap justify-end gap-1.5"
              actions={
                <>
                  <SearchInput
                    className="w-56 @max-[720px]:w-44"
                    clearLabel={t("common.clearSearch")}
                    label={t("services.searchServices")}
                    onValueChange={setQuery}
                    placeholder={t("services.searchServicesPlaceholder")}
                    value={query}
                  />
                  <UsageRangeSelect
                    label={t("services.performanceRange")}
                    preset={performancePreset}
                    onChange={setPerformancePreset}
                    size="default"
                  />
                  <ServiceOrderHelp
                    providerCount={services.length}
                    ready={isReady && catalogStatus === "ready"}
                  />
                  <IconButton
                    label={
                      busy ? t("common.refreshing") : t("services.refreshList")
                    }
                    disabled={!isReady || busy}
                    onClick={() => {
                      setUsageEpoch((value) => value + 1);
                      void onRefresh();
                    }}
                    size="icon"
                    type="button"
                  >
                    <RefreshCw
                      aria-hidden="true"
                      className={cn(
                        "motion-reduce:animate-none",
                        // Cards keep their settled quota while it reloads, so the
                        // header is where a refresh in flight shows.
                        (busy || refreshingUsageIDs.size > 0) &&
                          "animate-spin motion-reduce:animate-none",
                      )}
                    />
                  </IconButton>
                  <Button
                    aria-label={t("services.add")}
                    disabled={!isReady || busy}
                    onClick={() => setKindPickerOpen(true)}
                    type="button"
                  >
                    <Plus aria-hidden="true" />
                    {t("overview.add")}
                  </Button>
                </>
              }
            />
            {!isReady || catalogStatus === "blocked" ? (
              <FormMessage className="mb-3" tone="notice">
                {t("services.gatewayNotReady")}
              </FormMessage>
            ) : null}
            {catalogStatus === "error" && catalogError ? (
              <FormMessage className="mb-3" tone="error">
                {catalogError}
              </FormMessage>
            ) : null}
            {error ? (
              <FormMessage className="mb-3" tone="error">
                {error}
              </FormMessage>
            ) : null}
            {suspendedCount > 0 ? (
              <FormMessage
                className="mb-3 truncate"
                data-testid="service-risk-summary"
                tone="warning"
              >
                {t("services.riskSuspendedSummary", { count: suspendedCount })}
              </FormMessage>
            ) : null}
            {suspendedKeyCount > 0 ? (
              <FormMessage
                className="mb-3 truncate"
                data-testid="service-key-risk-summary"
                tone="warning"
              >
                {t("services.keyPool.suspendedSummary", {
                  count: suspendedKeyCount,
                })}
              </FormMessage>
            ) : null}
            <p className="sr-only" aria-live="polite">
              {serviceOrder.saving
                ? t("services.orderSaving")
                : filtered
                  ? t("services.orderFiltered")
                  : ""}
            </p>
            {serviceOrder.error ? (
              <FormMessage className="mb-3" tone="error">
                {serviceOrder.error}
                <Button
                  type="button"
                  variant="ghost"
                  onClick={serviceOrder.reload}
                >
                  {t("common.retry")}
                </Button>
              </FormMessage>
            ) : null}
            {servicePackages.error && services.length > 0 ? (
              <FormMessage
                className="mb-3"
                data-testid="service-packages-error"
                tone="warning"
              >
                {t("packages.loadFailed", { message: servicePackages.error })}
                <Button
                  type="button"
                  variant="ghost"
                  onClick={servicePackages.reload}
                >
                  {t("common.retry")}
                </Button>
              </FormMessage>
            ) : null}
            <div
              className="flex min-h-0 min-w-0 flex-1 flex-col"
              aria-label={t("services.listLabel")}
            >
              {catalogStatus === "loading" && services.length === 0 ? (
                <EmptyState title={t("services.loading")} />
              ) : services.length === 0 ? (
                <EmptyState
                  action={
                    <div className="flex flex-wrap items-center justify-center gap-2.5">
                      <Button
                        disabled={!isReady || busy}
                        onClick={() => setKindPickerOpen(true)}
                        size="lg"
                        type="button"
                      >
                        <Plus aria-hidden="true" />
                        {t("services.add")}
                      </Button>
                      {onLocalImport ? (
                        <Button
                          disabled={!isReady || busy}
                          onClick={onLocalImport}
                          size="lg"
                          type="button"
                          variant="outline"
                        >
                          <ScanText aria-hidden="true" />
                          {t("localImport.pickerOption")}
                        </Button>
                      ) : null}
                    </div>
                  }
                  className="flex-1"
                  description={t("services.emptyHint")}
                  title={t("services.empty")}
                  variant="page"
                />
              ) : !serviceOrder.hasOrder && !serviceOrder.error ? (
                <EmptyState title={t("services.loading")} />
              ) : !serviceOrder.hasOrder ? null : (
                <ServicePackageGrid
                  actingID={actionID}
                  actions={cardActions}
                  billing={cardBilling}
                  estimates={quotaEstimates}
                  filter={serviceFilter}
                  now={now}
                  onReorder={(next) => void serviceOrder.save(next)}
                  packages={servicePackages.packages}
                  performance={performance}
                  preset={performancePreset}
                  query={query}
                  ready={isReady}
                  refreshing={refreshingUsageIDs}
                  reorderDisabled={
                    !isReady ||
                    busy ||
                    serviceOrder.saving ||
                    !serviceOrder.complete
                  }
                  scrollerRef={serviceListScrollerRef}
                  services={serviceOrder.ordered}
                  strategy={strategyControl}
                  usage={usageByService}
                />
              )}
            </div>
          </section>
        )}
        {testingService ? (
          <ServiceTestDialog
            key={`${testingService.id}:${testingKeyID ?? ""}`}
            initialKeyId={testingKeyID}
            service={testingService}
            onClose={() => {
              setTestingService(null);
              setTestingKeyID(null);
            }}
          />
        ) : null}
        {terminalService ? (
          <ServiceTerminalDialog
            key={terminalService.id}
            service={terminalService}
            inferenceURL={inferenceURL}
            onClose={() => setTerminalService(null)}
          />
        ) : null}
        {confirmAction?.kind === "reset-usage" ? (
          <SubscriptionResetDialog
            key={confirmAction.service.id}
            serviceId={confirmAction.service.id}
            serviceName={confirmAction.service.name}
            onCancel={() => setConfirmAction(null)}
            onConfirm={() => void confirmDestructiveAction()}
          />
        ) : null}
        <ConfirmDialog
          confirmLabel={
            confirmAction?.kind === "clear-risk"
              ? t("services.riskRestore")
              : t("common.confirm")
          }
          description={
            <>
              <p>
                {confirmAction?.kind === "delete"
                  ? t("services.deleteBody", {
                      name: confirmAction.service.name,
                    })
                  : confirmAction?.kind === "clear-risk"
                    ? t("services.riskRestoreBody", {
                        name: confirmAction.service.name,
                      })
                    : t("services.logoutBody", {
                        name: confirmAction?.service.name ?? "",
                      })}
              </p>
              {confirmAction?.kind === "delete" && strandedTokens.length > 0 ? (
                <p className="text-danger-foreground">
                  {t("services.deleteScopeWarning", {
                    count: strandedTokens.length,
                    name: confirmAction.service.name,
                    tokens: new Intl.ListFormat(currentLocale()).format(
                      strandedTokens.map((token) => `“${token.name}”`),
                    ),
                  })}
                </p>
              ) : null}
            </>
          }
          destructive={confirmAction?.kind !== "clear-risk"}
          onCancel={() => setConfirmAction(null)}
          onConfirm={() => void confirmDestructiveAction()}
          open={confirmAction !== null && confirmAction.kind !== "reset-usage"}
          title={
            confirmAction?.kind === "delete"
              ? t("services.confirmDelete")
              : confirmAction?.kind === "clear-risk"
                ? t("services.confirmRiskRestore")
                : t("services.confirmLogout")
          }
        />
        {riskConfirm}
        <Dialog
          open={loginChoice !== null}
          onOpenChange={(open) => {
            if (!open) {
              setLoginChoice(null);
              setLoginChoiceFlow(null);
            }
          }}
        >
          <DialogContent>
            <DialogHeader>
              <DialogTitle>
                {t("services.loginNamed", {
                  name: shownLoginChoice?.name ?? "",
                })}
              </DialogTitle>
              <DialogDescription>
                {deviceCodeOnlyKind(shownLoginChoice?.kind)
                  ? deviceCodeKindHint(shownLoginChoice?.kind)
                  : officialClaude(shownLoginChoice)
                    ? t("services.claudeOfficialHint")
                    : shownLoginChoice?.kind === "claude_subscription"
                      ? t("services.claudeOauthHint")
                      : shownLoginChoice?.kind === "antigravity_subscription"
                        ? t("services.antigravityHint")
                        : t("services.chooseOauthHint")}
              </DialogDescription>
            </DialogHeader>
            <RadioGroup
              aria-label={t("services.loginMethod")}
              className="grid grid-cols-2 gap-2 max-[520px]:grid-cols-1"
              onValueChange={(value) =>
                setLoginChoiceFlow(value as AuthorizationFlow)
              }
              value={shownLoginChoiceFlow ?? ""}
            >
              {officialClaude(shownLoginChoice) ? (
                <ChoiceCard
                  label={t("services.claudeOfficial")}
                  description={t("services.claudeOfficialHint")}
                  selected={shownLoginChoiceFlow === "claude_cli"}
                  value="claude_cli"
                />
              ) : shownLoginChoice?.kind === "claude_subscription" ? (
                <ChoiceCard
                  label={t("services.claudeOauth")}
                  description={t("services.claudeOauthHint")}
                  selected={shownLoginChoiceFlow === "authorization_code"}
                  value="authorization_code"
                />
              ) : deviceCodeOnlyKind(shownLoginChoice?.kind) ? (
                <ChoiceCard
                  label="Device Code"
                  description={deviceCodeKindHint(shownLoginChoice?.kind)}
                  selected={shownLoginChoiceFlow === "device_code"}
                  value="device_code"
                />
              ) : shownLoginChoice?.kind === "antigravity_subscription" ? (
                <ChoiceCard
                  label={t("services.browserOauth")}
                  description={t("services.antigravityHint")}
                  selected={shownLoginChoiceFlow === "browser"}
                  value="browser"
                />
              ) : (
                <>
                  <ChoiceCard
                    description={t("services.browserOauthHint")}
                    label={t("services.browserOauth")}
                    selected={shownLoginChoiceFlow === "browser"}
                    value="browser"
                  />
                  <ChoiceCard
                    description={t("services.deviceCodeHint")}
                    label="Device Code"
                    selected={shownLoginChoiceFlow === "device_code"}
                    value="device_code"
                  />
                </>
              )}
            </RadioGroup>
            {officialClaude(shownLoginChoice) ? <ClaudeCLINotice /> : null}
            <DialogFooter>
              <Button
                variant="outline"
                onClick={() => {
                  setLoginChoice(null);
                  setLoginChoiceFlow(null);
                }}
                type="button"
              >
                {t("common.cancel")}
              </Button>
              <Button
                disabled={shownLoginChoiceFlow === null}
                onClick={() => {
                  if (loginChoice && loginChoiceFlow) {
                    void authorize(loginChoice, loginChoiceFlow);
                  }
                }}
                type="button"
              >
                {t("services.startLogin")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
        {authorizationModal}
      </div>
    );
  }

  const editingKind = editing?.service.kind;
  // A task plugin's provider serves the protocols its plugin claims, which
  // the gateway sets; it has no protocols to choose.
  const taskProvider = draft.plugin?.provider === "task";
  const canKeepCredential = Boolean(
    editing?.service.http?.credential_ref &&
      editing.service.http.auth.scheme === draft.authScheme,
  );
  const vertexExpress =
    draft.kind === "vertex" && draft.authScheme === "google_api_key";
  const loadedVertexKey =
    draft.kind === "vertex" && !vertexExpress
      ? serviceAccountSummary(draft.secret)
      : null;
  const savedKeyHint = editing?.service.http?.credential_hint;
  const canUseMultiKey = supportsMultiKeyPool(draft.kind, draft.authScheme);
  const canExitMultiKey = !hasServiceKeyPool(
    editing?.service ?? { http: undefined },
  );
  const enableMultiKeyPool = () => {
    if (!canUseMultiKey) return;
    const firstRow: DraftServiceKey = draft.secret.trim()
      ? {
          clientKey: createDraftKeyClientID(),
          label: "",
          enabled: true,
          secret: draft.secret.trim(),
        }
      : canKeepCredential && !draft.removeCredential
        ? {
            clientKey: createDraftKeyClientID(),
            label: "",
            enabled: true,
            secret: "",
            ...(savedKeyHint ? { credentialHint: savedKeyHint } : {}),
            keepSingleCredential: true,
          }
        : {
            clientKey: createDraftKeyClientID(),
            label: "",
            enabled: true,
            secret: "",
          };
    const secondRow: DraftServiceKey = {
      clientKey: createDraftKeyClientID(),
      label: "",
      enabled: true,
      secret: "",
    };
    setDraft((current) => ({
      ...current,
      secret: "",
      removeCredential: false,
      keyPoolEnabled: true,
      keys: [firstRow, secondRow],
    }));
    setFocusKeyToken((token) => token + 1);
    setError(null);
  };
  const exitMultiKeyPool = () => {
    if (!canExitMultiKey) return;
    const preservedLegacy = draft.keys.some(
      (item) => item.keepSingleCredential && !item.secret.trim(),
    );
    const firstSecret =
      draft.keys.find((item) => item.secret.trim())?.secret.trim() ?? "";
    setDraft((current) => ({
      ...current,
      keyPoolEnabled: false,
      keyStrategy: "priority",
      keys: [],
      secret: preservedLegacy ? "" : firstSecret,
    }));
    setError(null);
  };
  const handleSingleKeyPaste = (event: ReactClipboardEvent) => {
    tryQuickFillFromPaste(event, acceptsNewAPIChannelConnInFields);
    if (event.defaultPrevented || !canUseMultiKey) return;
    const pasted = event.clipboardData?.getData("text") ?? "";
    if (!isMultiLineKeyPaste(pasted)) return;
    event.preventDefault();
    const baseRows: DraftServiceKey[] = draft.secret.trim()
      ? [
          {
            clientKey: createDraftKeyClientID(),
            label: "",
            enabled: true,
            secret: draft.secret.trim(),
          },
        ]
      : canKeepCredential && !draft.removeCredential
        ? [
            {
              clientKey: createDraftKeyClientID(),
              label: "",
              enabled: true,
              secret: "",
              ...(savedKeyHint ? { credentialHint: savedKeyHint } : {}),
              keepSingleCredential: true,
            },
          ]
        : [];
    const parsed = parseBatchKeysInput(
      pasted,
      baseRows.map((item) => item.secret).filter(Boolean),
      MAX_SERVICE_KEYS - baseRows.length,
    );
    if (parsed.secrets.length === 0) {
      notify.warning(t("services.keyPool.batchNoneValidToast"));
      return;
    }
    const additions: DraftServiceKey[] = parsed.secrets.map((secret) => ({
      clientKey: createDraftKeyClientID(),
      label: "",
      enabled: true,
      secret,
    }));
    setDraft((current) => ({
      ...current,
      secret: "",
      removeCredential: false,
      keyPoolEnabled: true,
      keys: [...baseRows, ...additions],
    }));
    setError(null);
    const skipped = parsed.duplicateCount + parsed.truncatedCount;
    notify.success(
      skipped > 0
        ? t("services.keyPool.batchImportedWithSkipsToast", {
            count: additions.length,
            skipped,
          })
        : t("services.keyPool.batchImportedToast", {
            count: additions.length,
          }),
    );
  };
  const draftSubscriptionKind = isSubscriptionKind(draft.kind)
    ? draft.kind
    : null;
  const draftBrand = draftSubscriptionKind
    ? subscriptionProviderBrands[
        subscriptionKindProviders[draftSubscriptionKind]
      ]
    : "";
  const draftPackageId = draftSubscriptionKind
    ? subscriptionPackageIdForKind(draftSubscriptionKind)
    : undefined;
  const sameKindServices = draftSubscriptionKind
    ? services.filter((service) => service.kind === draftSubscriptionKind)
    : [];
  const selectedPreset = isSubscriptionKind(draft.kind)
    ? null
    : httpServicePreset(
        draft.kind as HTTPServicePresetID,
        protocols,
        conversionEngine,
      );
  const presetSites = selectedPreset?.sites ?? [];
  const presetSite =
    selectedPreset && !customSite
      ? serviceSiteForBaseURL(selectedPreset, draft.baseURL)
      : null;
  const baseURLInput = (
    <Input
      aria-label={t("services.apiAddress")}
      maxLength={2048}
      placeholder={
        selectedPreset?.baseURLPlaceholder ?? "https://api.example.com"
      }
      required
      type="url"
      value={draft.baseURL}
      onPaste={(event) =>
        tryQuickFillFromPaste(event, acceptsNewAPIChannelConnInFields)
      }
      onChange={(event) => {
        const value = event.target.value;
        if (tryQuickFillFromValue(value, acceptsNewAPIChannelConnInFields)) {
          return;
        }
        setDraft((current) => ({
          ...current,
          baseURL: value,
        }));
      }}
    />
  );
  const modelsEditor = (
    <>
      <ServiceModelsEditor
        key={editingServiceID ?? "create"}
        builtinProtocol={(model) =>
          serviceBuiltinModelProtocol(draft.kind, model)
        }
        formats={serviceModelFormats(draft.kind, draft.authScheme)}
        modelEditor={modelEditor}
        modelProtocols={draft.modelProtocols}
        models={draft.models}
        probingModels={probingModels || fetchingOnSave}
        addRequest={modelAddRequest}
        onAddModels={addModels}
        onClearModels={() =>
          setDraft((current) => ({
            ...current,
            models: [],
            modelProtocols: [],
          }))
        }
        onDiscoverModels={
          canListModels(draft, editing)
            ? () => void discoverModels()
            : undefined
        }
        onModelEditorChange={setModelEditor}
        onModelProtocolsChange={(models, protocol) =>
          setDraft((current) => ({
            ...current,
            modelProtocols: withModelProtocols(
              current.modelProtocols,
              models,
              protocol,
            ),
          }))
        }
        onRemoveModels={removeDraftModels}
        upstream={
          upstreamModels?.key === modelDiscoveryKey(draft)
            ? upstreamModels.snapshot
            : null
        }
      />
    </>
  );
  // Subscriptions keep their native protocols fixed; any other entry protocol
  // must convert into one of the provider's egress formats.
  const subscriptionKind = isSubscriptionKind(draft.kind) ? draft.kind : null;
  const nativeProtocols = new Set(
    subscriptionKind
      ? subscriptionNativeCapabilities[subscriptionKind].map(
          ({ protocol }) => protocol,
        )
      : vertexExpress
        ? ["google.generate_content"]
        : [],
  );
  const egressTargets = subscriptionKind
    ? subscriptionConversionTargets[subscriptionKind]
    : vertexExpress
      ? ["google.generate_content"]
      : null;
  // Every OpenCode model has an upstream format. Its chat entry rows decide
  // which clients get in, and the model decides the upstream format.
  const formatRoutedKind =
    draft.kind === "opencode_go" || draft.kind === "opencode_zen";
  // Re-enabling a protocol the preset's upstream serves natively passes it through.
  const presetUpstreamProtocols = new Set(
    selectedPreset?.capabilities
      .filter((capability) => !capability.convert_to)
      .map((capability) => capability.protocol),
  );
  const protocolRows = subscriptionKind
    ? descriptors.filter(
        ({ id }) => nativeProtocols.has(id) || supportsLocalConversion(id),
      )
    : draft.kind === "vertex"
      ? descriptors.filter(
          ({ id }) =>
            supportsLocalConversion(id) ||
            id === "openai.models" ||
            id === "google.models",
        )
      : descriptors;
  const protocolEditor = (
    <Panel asChild>
      <section aria-labelledby="service-capabilities-heading">
        <PanelHeader actions={<ProtocolModeHelp />}>
          <div className="grid min-w-0 gap-0.5">
            <strong
              className="text-sm font-semibold"
              id="service-capabilities-heading"
            >
              {t("services.capabilitiesTitle")}
            </strong>
            <p className="text-xs text-muted-foreground">
              {egressTargets
                ? conversionEngine?.available
                  ? t("services.capabilityHintSubscription", {
                      targets: egressTargets
                        .map((target) => protocolLabel(target))
                        .join(" / "),
                    })
                  : t("services.capabilityHintSubscriptionUnavailable")
                : conversionEngine?.available
                  ? formatRoutedKind
                    ? t("services.capabilityHintPerModel")
                    : t("services.capabilityHintConvert")
                  : t("services.capabilityHintPassthrough")}
            </p>
          </div>
        </PanelHeader>

        <div>
          {protocolRows.map((descriptor) => {
            const capability = draft.capabilities.find(
              (item) => item.protocol === descriptor.id,
            );
            const native = nativeProtocols.has(descriptor.id);
            const followsModelFormat =
              formatRoutedKind && isModelFormat(descriptor.id);
            const convertible =
              !native &&
              !followsModelFormat &&
              supportsLocalConversion(descriptor.id);
            const targets = convertible
              ? localConversionTargets(descriptor.id, conversionEngine).filter(
                  (target) =>
                    (egressTargets === null ||
                      egressTargets.includes(target.id)) &&
                    (draft.kind !== "vertex" ||
                      serviceModelFormats("vertex", draft.authScheme).some(
                        (format) => format === target.id,
                      )),
                )
              : [];
            const selected = targets.find(
              (target) => target.id === capability?.convert_to,
            );
            const passthroughAllowed =
              egressTargets === null &&
              !(
                draft.kind === "vertex" && descriptor.id === "openai.responses"
              );
            const defaultTarget = !passthroughAllowed
              ? ((draft.kind === "vertex"
                  ? targets.find(
                      (target) =>
                        target.id === "google.generate_content" &&
                        target.enabled,
                    )?.id
                  : undefined) ?? targets.find((target) => target.enabled)?.id)
              : followsModelFormat || presetUpstreamProtocols.has(descriptor.id)
                ? undefined
                : bestConversionTarget(
                    descriptor.id,
                    draft.capabilities
                      .filter((row) => !row.convert_to)
                      .map((row) => row.protocol),
                    conversionEngine,
                  );
            const locked =
              native || (!passthroughAllowed && !capability && !defaultTarget);
            return (
              <DataRow
                className="grid grid-cols-1 gap-3 py-3 @[640px]:grid-cols-[minmax(0,1fr)_232px]"
                data-testid="service-capability-row"
                key={descriptor.id}
              >
                <Label className="flex min-w-0 items-center gap-3 text-xs text-text-secondary">
                  <Switch
                    checked={Boolean(capability)}
                    disabled={locked}
                    onCheckedChange={(checked) =>
                      toggleCapability(descriptor, checked, defaultTarget)
                    }
                    size="sm"
                  />
                  <span className="grid min-w-0 gap-1">
                    <span className="font-medium text-foreground">
                      {protocolLabel(descriptor.id)}
                    </span>
                    <code className="min-w-0 truncate font-mono text-micro text-muted-foreground">
                      {protocolEntryPath(descriptor.id)}
                    </code>
                    {protocolClients[descriptor.id] ? (
                      <span className="flex min-w-0 items-center gap-1.5 text-micro text-muted-foreground">
                        {protocolClientTypes[descriptor.id] ? (
                          <ClientTypeIcons
                            clientTypes={protocolClientTypes[descriptor.id]}
                          />
                        ) : null}
                        <span className="truncate">
                          {t(protocolClients[descriptor.id])}
                        </span>
                      </span>
                    ) : null}
                    {selected ? (
                      <span className="text-micro text-warning-foreground">
                        {t("services.protocolModes.rowCaveat")}
                      </span>
                    ) : null}
                  </span>
                  {selected?.quality ? (
                    <Badge
                      className="shrink-0 px-1.5 py-0 text-micro"
                      variant={
                        selected.quality === "discouraged"
                          ? "destructive"
                          : "secondary"
                      }
                    >
                      {conversionQualityLabels[selected.quality]}
                      {selected.streaming ? "" : t("services.noStreaming")}
                    </Badge>
                  ) : null}
                </Label>
                {capability && convertible ? (
                  <Select
                    value={capability.convert_to ?? localConversionPassthrough}
                    onValueChange={(value) =>
                      setConvertTo(descriptor.id, value)
                    }
                  >
                    <SelectTrigger
                      aria-label={t("services.localConvert", {
                        protocol: protocolLabel(descriptor.id),
                      })}
                      className="h-8 w-full"
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {passthroughAllowed ? (
                        <SelectItem value={localConversionPassthrough}>
                          {t("services.passthrough")}
                        </SelectItem>
                      ) : null}
                      {targets.map((target) => (
                        <SelectItem
                          disabled={!target.enabled}
                          key={target.id}
                          value={target.id}
                        >
                          {t("services.convertTo", {
                            protocol: protocolLabel(target.id),
                          })}
                          {/* The row badge already shows the chosen target's quality. */}
                          {target.enabled ? "" : t("services.notEnabled")}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                ) : (
                  <span className="hidden text-xs text-muted-foreground @[640px]:block">
                    {capability
                      ? native
                        ? t("services.subscriptionNative")
                        : followsModelFormat
                          ? t("services.perModelFormat")
                          : t("services.passthrough")
                      : ""}
                  </span>
                )}
              </DataRow>
            );
          })}
        </div>
      </section>
    </Panel>
  );
  const redirectBuiltins = serviceBuiltinRedirects(draft.kind);
  const redirectRowCount =
    redirectBuiltins.length +
    draft.modelRedirects.filter(
      (redirect) =>
        !redirectBuiltins.some((builtin) => builtin.from === redirect.from),
    ).length;
  const proxyTestTarget =
    draft.kind === "codex_subscription"
      ? "https://chatgpt.com"
      : draft.kind === "claude_subscription"
        ? "https://api.anthropic.com"
        : draft.kind === "grok_subscription"
          ? "https://api.x.ai"
          : draft.kind === "antigravity_subscription"
            ? "https://daily-cloudcode-pa.googleapis.com"
            : draft.kind === "copilot_subscription"
              ? "https://api.githubcopilot.com"
              : draft.kind === "droid_subscription"
                ? "https://api.factory.ai"
                : draft.baseURL.trim();
  const connectionFields = (
    <div className="grid min-w-0 gap-4 pb-2 @[760px]:grid-cols-2">
      <Panel>
        <PanelHeader>
          <h2 className="flex items-center gap-2 text-sm font-semibold">
            <SlidersHorizontal
              aria-hidden="true"
              className="size-4 text-primary"
            />
            {t("services.basicInformation")}
          </h2>
          <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
            {t("services.basicInformationHint")}
          </p>
        </PanelHeader>
        <div className="grid gap-4 p-4">
          <Field
            label={t("services.serviceType")}
            hint={
              isSubscriptionKind(draft.kind)
                ? subscriptionKindHint(draft.kind)
                : selectedPreset?.description
            }
          >
            <DialogPicker
              aria-label={t("services.serviceType")}
              description={t("services.kindPickerDescription")}
              disabled={view.kind === "edit"}
              groups={serviceKindPickerGroups(services)}
              onValueChange={selectKind}
              title={t("services.kindPickerTitle")}
              value={draft.kind}
              valueLabel={
                <ServiceKindLabel kind={draft.kind}>
                  {serviceTypeOptionLabel(draft.kind)}
                </ServiceKindLabel>
              }
            />
          </Field>
          <Field htmlFor="service-name" label={t("services.serviceName")}>
            <Input
              id="service-name"
              maxLength={128}
              placeholder={
                draft.kind === "grok_subscription"
                  ? t("services.namePlaceholderGrok")
                  : draft.kind === "copilot_subscription"
                    ? t("services.namePlaceholderCopilot")
                    : draft.kind === "droid_subscription"
                      ? t("services.namePlaceholderDroid")
                      : draft.kind === "antigravity_subscription"
                        ? "Antigravity"
                        : isSubscriptionKind(draft.kind)
                          ? t("services.namePlaceholderCodex")
                          : t("services.namePlaceholderHttp")
              }
              required
              value={draft.name}
              onPaste={(event) =>
                tryQuickFillFromPaste(event, supportsNewAPIChannelConn)
              }
              onChange={(event) =>
                setDraft((current) => ({
                  ...current,
                  name: event.target.value,
                }))
              }
            />
          </Field>
          <Label className="flex items-center gap-2 border-t pt-4 text-xs font-medium">
            <Checkbox
              checked={draft.enabled}
              onCheckedChange={(checked) =>
                setDraft((current) => ({
                  ...current,
                  enabled: checked === true,
                }))
              }
            />
            <span>{t("services.enableThis")}</span>
          </Label>
          {supportsResponsesWebSocket(draft) ? (
            <div className="border-t pt-4">
              <CapabilityToggle
                label={t("services.responsesWebSocket")}
                description={t("services.responsesWebSocketHint")}
                checked={draft.responsesWebSocket}
                onCheckedChange={(checked) =>
                  setDraft((current) => ({
                    ...current,
                    responsesWebSocket: checked,
                  }))
                }
              />
            </div>
          ) : null}
          <div className="border-t pt-4">
            <CapabilityToggle
              label={t("services.privacyTrusted")}
              description={t("services.privacyTrustedHint")}
              status={
                draft.privacyTrusted
                  ? t("services.privacyTrustedOn")
                  : undefined
              }
              checked={draft.privacyTrusted}
              onCheckedChange={(checked) =>
                setDraft((current) => ({
                  ...current,
                  privacyTrusted: checked,
                }))
              }
            />
          </div>
        </div>
      </Panel>
      <Panel>
        <PanelHeader>
          <h2 className="flex items-center gap-2 text-sm font-semibold">
            <KeyRound aria-hidden="true" className="size-4 text-primary" />
            {isSubscriptionKind(draft.kind)
              ? t("services.accountAuthorization")
              : t("services.connectionAuthentication")}
          </h2>
          <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
            {isSubscriptionKind(draft.kind)
              ? t("services.independentAccounts")
              : supportsNewAPIChannelConn
                ? t("services.connectionAuthenticationHintNewapi")
                : t("services.connectionAuthenticationHint")}
          </p>
        </PanelHeader>
        <div className="grid min-w-0 gap-4 p-4">
          {isSubscriptionKind(draft.kind) ? (
            <>
              {view.kind === "create" ? (
                <fieldset className="min-w-0 border-0 p-0">
                  <legend className="sr-only">
                    {t("services.loginMethod")}
                  </legend>
                  <RadioGroup
                    aria-label={t("services.newLoginMethod")}
                    className="grid gap-2"
                    onValueChange={(value) =>
                      setDraft((current) => ({
                        ...current,
                        authorizationFlow: value as AuthorizationFlow,
                      }))
                    }
                    value={draft.authorizationFlow ?? ""}
                  >
                    {draft.kind === "claude_subscription" ? (
                      <>
                        <ChoiceCard
                          label={t("services.claudeOfficial")}
                          description={t("services.claudeOfficialHint")}
                          selected={draft.authorizationFlow === "claude_cli"}
                          value="claude_cli"
                        />
                        <ChoiceCard
                          label={t("services.claudeLegacy")}
                          description={t("services.claudeOauthHint")}
                          selected={
                            draft.authorizationFlow === "authorization_code"
                          }
                          value="authorization_code"
                        />
                      </>
                    ) : deviceCodeOnlyKind(draft.kind) ? (
                      <ChoiceCard
                        label="Device Code"
                        description={deviceCodeKindHint(draft.kind)}
                        selected
                        value="device_code"
                      />
                    ) : draft.kind === "antigravity_subscription" ? (
                      <ChoiceCard
                        label={t("services.browserOauth")}
                        description={t("services.antigravityHint")}
                        selected
                        value="browser"
                      />
                    ) : (
                      <>
                        <ChoiceCard
                          description={t("services.browserOauthCreateHint")}
                          label={t("services.browserOauth")}
                          selected={draft.authorizationFlow === "browser"}
                          value="browser"
                        />
                        <ChoiceCard
                          description={t("services.deviceCodeCreateHint")}
                          label="Device Code"
                          selected={draft.authorizationFlow === "device_code"}
                          value="device_code"
                        />
                      </>
                    )}
                  </RadioGroup>
                  {draft.authorizationFlow === null ? (
                    <small className="mt-2 block text-warning-foreground">
                      {t("services.chooseLoginContinue")}
                    </small>
                  ) : null}
                  {draft.authorizationFlow === "claude_cli" ? (
                    <div className="mt-2">
                      <ClaudeCLINotice />
                    </div>
                  ) : null}
                </fieldset>
              ) : null}
              {view.kind === "create" ? (
                <>
                  <div className="flex items-start gap-2 rounded-md border border-success/20 bg-success-wash px-3 py-2.5 text-text-secondary">
                    <StatusDot className="mt-1.5" tone="positive" />
                    <div>
                      <strong className="text-sm font-medium text-success-foreground">
                        {t("services.saveThenLogin")}
                      </strong>
                      <p className="mt-0.5 text-xs">
                        {sameKindServices.length > 0
                          ? t("services.saveThenLoginMergeHint", {
                              brand: draftBrand,
                              count: sameKindServices.length + 1,
                            })
                          : t("services.saveThenLoginFirstHint", {
                              brand: draftBrand,
                            })}
                      </p>
                    </div>
                  </div>
                  {sameKindServices.length > 0 ? (
                    <div
                      className="grid gap-2.5 rounded-lg border bg-muted/30 p-3"
                      data-testid="subscription-editor-siblings"
                    >
                      <div className="flex min-w-0 items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-1.5 text-xs font-semibold text-foreground">
                          <SquareStack
                            aria-hidden="true"
                            className="size-3.5 shrink-0 text-primary"
                          />
                          <span className="truncate">
                            {t(
                              "services.subscriptionMultiAccount.existingTitle",
                              {
                                brand: draftBrand,
                                count: sameKindServices.length,
                              },
                            )}
                          </span>
                        </div>
                        <Button
                          className="h-auto shrink-0 p-0 text-xs font-medium"
                          data-testid="editor-manage-subscription-accounts"
                          onClick={() =>
                            onViewChange({
                              kind: "subscriptionAccounts",
                              packageId: draftPackageId,
                            })
                          }
                          type="button"
                          variant="link"
                        >
                          {t("packages.manageAccounts")}
                        </Button>
                      </div>
                      <div className="grid max-h-36 gap-1 overflow-y-auto overscroll-contain">
                        {sameKindServices.map((sibling) => {
                          const hint =
                            sibling.subscription?.account_hint?.trim();
                          const showHint =
                            Boolean(hint) &&
                            hint!.toLocaleLowerCase() !==
                              sibling.name.trim().toLocaleLowerCase();
                          return (
                            <div
                              className="flex min-w-0 items-center gap-2 rounded-md border bg-card px-2.5 py-1.5 text-xs"
                              key={sibling.id}
                            >
                              <StatusDot
                                tone={siblingAccountDotTone(sibling, now)}
                              />
                              <span className="min-w-0 truncate font-medium text-foreground">
                                {sibling.name}
                              </span>
                              {showHint ? (
                                <span className="min-w-0 truncate text-micro text-muted-foreground">
                                  {hint}
                                </span>
                              ) : null}
                            </div>
                          );
                        })}
                      </div>
                      <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                        <p className="min-w-0 flex-1 text-xs text-muted-foreground">
                          {t(
                            "services.subscriptionMultiAccount.createReuseHint",
                            { brand: draftBrand },
                          )}
                        </p>
                        <Button
                          data-testid="editor-quick-add-same-provider"
                          disabled={!isReady || saving || actionID !== null}
                          onClick={() =>
                            void quickAddSubscriptionAccount(
                              sameKindServices[0],
                            )
                          }
                          size="xs"
                          type="button"
                          variant="outline"
                        >
                          <Plus aria-hidden="true" className="size-3" />
                          {t(
                            "services.subscriptionMultiAccount.cloneAndLogin",
                            {
                              brand: draftBrand,
                            },
                          )}
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <div
                      className="grid gap-1.5 rounded-lg border bg-muted/30 px-3 py-2.5"
                      data-testid="subscription-multi-account-guide"
                    >
                      <div className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                        <SquareStack
                          aria-hidden="true"
                          className="size-3.5 shrink-0 text-primary"
                        />
                        {t("services.subscriptionMultiAccount.guideTitle")}
                      </div>
                      <p className="text-xs leading-relaxed text-muted-foreground">
                        {t("services.subscriptionMultiAccount.guideBody", {
                          brand: draftBrand,
                        })}
                      </p>
                    </div>
                  )}
                </>
              ) : (
                <>
                  <div
                    className="grid gap-2.5 rounded-lg border bg-muted/30 p-3"
                    data-testid="subscription-editor-siblings"
                  >
                    <div className="flex min-w-0 items-center justify-between gap-2">
                      <div className="flex min-w-0 items-center gap-1.5 text-xs font-semibold text-foreground">
                        <SquareStack
                          aria-hidden="true"
                          className="size-3.5 shrink-0 text-primary"
                        />
                        <span className="truncate">
                          {t("services.subscriptionMultiAccount.groupTitle", {
                            brand: draftBrand,
                            count: Math.max(sameKindServices.length, 1),
                          })}
                        </span>
                      </div>
                      <Button
                        className="h-auto shrink-0 p-0 text-xs font-medium"
                        data-testid="editor-manage-subscription-accounts"
                        onClick={() =>
                          onViewChange({
                            kind: "subscriptionAccounts",
                            packageId: draftPackageId,
                          })
                        }
                        type="button"
                        variant="link"
                      >
                        {t("packages.manageAccounts")}
                      </Button>
                    </div>
                    {sameKindServices.length > 0 ? (
                      <div className="grid max-h-40 gap-1 overflow-y-auto overscroll-contain">
                        {sameKindServices.map((sibling) => {
                          const isCurrent = sibling.id === editing?.service.id;
                          const hint =
                            sibling.subscription?.account_hint?.trim();
                          const showHint =
                            Boolean(hint) &&
                            hint!.toLocaleLowerCase() !==
                              sibling.name.trim().toLocaleLowerCase();
                          return (
                            <div
                              className={cn(
                                "flex min-w-0 items-center gap-2 rounded-md border bg-card px-2.5 py-1.5 text-xs",
                                isCurrent && "border-primary/40",
                              )}
                              key={sibling.id}
                            >
                              <StatusDot
                                tone={siblingAccountDotTone(sibling, now)}
                              />
                              {isCurrent ? (
                                <span className="min-w-0 truncate font-medium text-foreground">
                                  {sibling.name}
                                </span>
                              ) : (
                                <Button
                                  className="block h-auto min-w-0 truncate rounded-sm p-0 text-left text-xs font-medium text-foreground"
                                  onClick={() =>
                                    onViewChange({
                                      kind: "edit",
                                      serviceId: sibling.id,
                                    })
                                  }
                                  type="button"
                                  variant="link"
                                >
                                  {sibling.name}
                                </Button>
                              )}
                              {isCurrent ? (
                                <Badge
                                  className="shrink-0 px-1.5 py-0 text-micro font-medium"
                                  variant="accent"
                                >
                                  {t(
                                    "services.subscriptionMultiAccount.currentBadge",
                                  )}
                                </Badge>
                              ) : null}
                              {showHint ? (
                                <span className="ml-auto min-w-0 truncate text-micro text-muted-foreground">
                                  {hint}
                                </span>
                              ) : null}
                            </div>
                          );
                        })}
                      </div>
                    ) : null}
                    <p className="text-xs leading-relaxed text-muted-foreground">
                      {sameKindServices.length <= 1
                        ? t(
                            "services.subscriptionMultiAccount.singleEditHint",
                            { brand: draftBrand },
                          )
                        : t("services.subscriptionMultiAccount.multiEditHint")}
                    </p>
                    <div className="flex flex-wrap items-center gap-2">
                      <Button
                        data-testid="editor-add-same-provider-account"
                        disabled={
                          !isReady ||
                          saving ||
                          dirty ||
                          actionID !== null ||
                          !editing
                        }
                        onClick={() =>
                          editing &&
                          void quickAddSubscriptionAccount(editing.service)
                        }
                        size="xs"
                        type="button"
                        variant="outline"
                      >
                        <Plus aria-hidden="true" className="size-3" />
                        {t("services.subscriptionMultiAccount.addAnother", {
                          brand: draftBrand,
                        })}
                      </Button>
                      {dirty ? (
                        <span className="text-xs text-muted-foreground">
                          {t("services.subscriptionMultiAccount.saveFirstHint")}
                        </span>
                      ) : null}
                    </div>
                  </div>
                  <div className="flex items-start gap-2 rounded-md border border-success/20 bg-success-wash px-3 py-2.5 text-text-secondary">
                    <StatusDot className="mt-1.5" tone="positive" />
                    <div>
                      <strong className="text-sm font-medium text-success-foreground">
                        {t("services.loginInList")}
                      </strong>
                      <p className="mt-0.5 text-xs">
                        {t(
                          "services.subscriptionMultiAccount.loginManagedHint",
                        )}
                      </p>
                    </div>
                  </div>
                </>
              )}
            </>
          ) : (
            <>
              {draft.kind === "vertex" ? (
                <>
                  <Field
                    group
                    label={t("services.authScheme")}
                    hint={
                      vertexExpress
                        ? t("services.vertexExpressHint")
                        : undefined
                    }
                  >
                    <SegmentedControl<ServiceAuthScheme>
                      label={t("services.authScheme")}
                      value={draft.authScheme}
                      options={[
                        {
                          value: "google_service_account",
                          label: t("services.vertexServiceAccount"),
                        },
                        { value: "google_api_key", label: "Express API Key" },
                      ]}
                      onValueChange={(authScheme) =>
                        setDraft((current) => ({
                          ...current,
                          authScheme,
                          vertexImplicitProject: false,
                          secret: "",
                          removeCredential: false,
                          ...(authScheme === "google_service_account"
                            ? {
                                keyPoolEnabled: false,
                                keyStrategy: "priority" as KeyRotationStrategy,
                                keys: [],
                              }
                            : {}),
                          baseURL: vertexBaseURL(
                            authScheme === "google_api_key"
                              ? "global"
                              : current.vertexLocation,
                          ),
                          capabilities:
                            authScheme === "google_api_key"
                              ? vertexExpressCapabilities(conversionEngine)
                              : httpServicePreset(
                                  "vertex",
                                  protocols,
                                  conversionEngine,
                                ).capabilities,
                          modelProtocols:
                            authScheme === "google_api_key"
                              ? current.modelProtocols.filter(
                                  (entry) =>
                                    entry.protocol ===
                                    "google.generate_content",
                                )
                              : current.modelProtocols,
                        }))
                      }
                    />
                  </Field>
                  {!vertexExpress ? (
                    draft.vertexImplicitProject ? (
                      <Field label={t("services.apiAddress")}>
                        {baseURLInput}
                      </Field>
                    ) : (
                      <div className="grid gap-3 sm:grid-cols-2">
                        <Field label={t("services.vertexProject")}>
                          <Input
                            aria-label={t("services.vertexProject")}
                            maxLength={254}
                            value={draft.vertexProjectID}
                            onChange={(event) =>
                              setDraft((current) => ({
                                ...current,
                                vertexProjectID: event.target.value,
                              }))
                            }
                          />
                        </Field>
                        <Field
                          label={t("services.vertexLocation")}
                          hint={t("services.vertexLocationHint")}
                        >
                          <Input
                            aria-label={t("services.vertexLocation")}
                            maxLength={64}
                            value={draft.vertexLocation}
                            placeholder="global"
                            onChange={(event) =>
                              setDraft((current) => ({
                                ...current,
                                vertexLocation: event.target.value,
                                baseURL: vertexBaseURL(
                                  event.target.value.trim(),
                                ),
                              }))
                            }
                          />
                        </Field>
                      </div>
                    )
                  ) : null}
                </>
              ) : presetSites.length > 0 ? (
                <Field
                  group
                  label={t("services.apiAddress")}
                  hint={
                    presetSite ? (
                      <span className="break-all">
                        {t("services.siteAddressHint", {
                          url: draft.baseURL.trim(),
                        })}
                      </span>
                    ) : undefined
                  }
                >
                  <SegmentedControl<ServiceSiteID | "custom">
                    label={t("services.apiSite")}
                    options={[
                      ...presetSites.map(({ id }) => ({
                        value: id,
                        label: t(`services.site.${id}`),
                      })),
                      { value: "custom", label: t("services.site.custom") },
                    ]}
                    value={presetSite ?? "custom"}
                    onValueChange={selectSite}
                  />
                  {presetSite ? null : baseURLInput}
                </Field>
              ) : (
                <Field label={t("services.apiAddress")}>{baseURLInput}</Field>
              )}
              {/* Presets use the vendor's documented auth; only a custom
                  provider declares its own. */}
              {draft.kind === "custom" ? (
                <>
                  <Field label={t("services.authScheme")}>
                    <Select
                      value={draft.authScheme}
                      onValueChange={(value) => {
                        const nextScheme = value as ServiceAuthScheme;
                        setDraft((current) => ({
                          ...current,
                          authScheme: nextScheme,
                          ...(supportsMultiKeyPool(current.kind, nextScheme)
                            ? {}
                            : {
                                keyPoolEnabled: false,
                                keyStrategy: "priority" as KeyRotationStrategy,
                                keys: [],
                              }),
                        }));
                      }}
                    >
                      <SelectTrigger
                        aria-label={t("services.authScheme")}
                        className="w-full"
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {Object.entries(serviceAuthLabels)
                          .filter(
                            ([scheme]) => scheme !== "google_service_account",
                          )
                          .map(([scheme, label]) => (
                            <SelectItem key={scheme} value={scheme}>
                              {label}
                            </SelectItem>
                          ))}
                      </SelectContent>
                    </Select>
                  </Field>
                  {draft.authScheme === "custom_header" ? (
                    <Field label={t("services.headerName")}>
                      <Input
                        maxLength={128}
                        placeholder="X-Api-Key"
                        value={draft.headerName}
                        onChange={(event) =>
                          setDraft((current) => ({
                            ...current,
                            headerName: event.target.value,
                          }))
                        }
                      />
                    </Field>
                  ) : null}
                </>
              ) : null}
              {draft.pluginTask?.new_api && !editingKind ? (
                <Field
                  label={t("services.taskUpstream")}
                  tooltip={t("services.taskUpstreamHelp")}
                >
                  <Switch
                    aria-label={t("services.taskUpstream")}
                    checked={draft.plugin?.upstream === "new_api"}
                    onCheckedChange={(on) =>
                      setDraft((current) =>
                        current.plugin
                          ? {
                              ...current,
                              plugin: on
                                ? { ...current.plugin, upstream: "new_api" }
                                : {
                                    key: current.plugin.key,
                                    provider: current.plugin.provider,
                                    ...(current.plugin.settings
                                      ? { settings: current.plugin.settings }
                                      : {}),
                                  },
                            }
                          : current,
                      )
                    }
                  />
                </Field>
              ) : null}
              {draft.kind === "vertex" && !vertexExpress ? (
                <Field
                  group
                  label={t("services.vertexCredential")}
                  hint={
                    canKeepCredential
                      ? t("services.vertexCredentialKeep")
                      : t("services.vertexCredentialHint")
                  }
                >
                  <KeyFileInput
                    label={t("services.vertexCredential")}
                    accept=".json,application/json"
                    chooseLabel={t("services.keyFileChoose")}
                    replaceLabel={t("services.keyFileReplace")}
                    loaded={
                      loadedVertexKey ? (
                        <div className="grid min-w-0 gap-0.5">
                          <span className="truncate">
                            {loadedVertexKey.email}
                          </span>
                          <span className="text-xs text-muted-foreground">
                            {t("services.vertexKeyProject", {
                              project: loadedVertexKey.project,
                            })}
                          </span>
                        </div>
                      ) : null
                    }
                    saved={
                      canKeepCredential && !draft.removeCredential
                        ? t("services.vertexCredentialSaved")
                        : null
                    }
                    maxLength={16_384}
                    value={draft.secret}
                    placeholder={
                      canKeepCredential
                        ? t("services.vertexCredentialKeep")
                        : t("services.vertexCredential")
                    }
                    onChange={(secret) => {
                      let project = "";
                      try {
                        const account = JSON.parse(secret);
                        if (typeof account?.project_id === "string")
                          project = account.project_id;
                      } catch {
                        /* Incomplete pasted JSON is validated on save. */
                      }
                      setDraft((current) => ({
                        ...current,
                        secret,
                        vertexProjectID: current.vertexProjectID || project,
                      }));
                    }}
                  />
                </Field>
              ) : pluginProvider?.login && draft.plugin ? (
                <PluginLoginField
                  pluginKey={draft.plugin.key}
                  serviceId={editing?.service.id}
                />
              ) : draft.authScheme !== "none" && !draft.keyPoolEnabled ? (
                <Field
                  group={canUseMultiKey}
                  label={
                    editingKind
                      ? canKeepCredential
                        ? t("services.apiKeyKeep")
                        : t("services.apiKeyRequired")
                      : draft.pluginTask?.auth === "oauth2_jwt" &&
                          draft.plugin?.upstream !== "new_api"
                        ? t("services.serviceAccountKey")
                        : "API Key"
                  }
                  tooltip={
                    draft.pluginTask?.auth === "oauth2_jwt" &&
                    draft.plugin?.upstream !== "new_api"
                      ? t("services.serviceAccountKeyHelp")
                      : undefined
                  }
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <Input
                      autoComplete="new-password"
                      aria-label={
                        editingKind
                          ? canKeepCredential
                            ? t("services.apiKeyKeep")
                            : t("services.apiKeyRequired")
                          : "API Key"
                      }
                      className="min-w-0 flex-1"
                      maxLength={16_384}
                      placeholder={
                        canKeepCredential
                          ? savedKeyHint
                            ? t("services.apiKeySavedHint", {
                                hint: savedKeyHint,
                              })
                            : t("services.apiKeySaved")
                          : (pluginProvider?.key_hint ??
                            t("services.apiKeyPaste"))
                      }
                      type="password"
                      value={draft.secret}
                      onPaste={handleSingleKeyPaste}
                      onChange={(event) => {
                        const value = event.target.value;
                        if (
                          tryQuickFillFromValue(
                            value,
                            acceptsNewAPIChannelConnInFields,
                          )
                        ) {
                          return;
                        }
                        setDraft((current) => ({
                          ...current,
                          secret: value,
                        }));
                      }}
                    />
                    {canUseMultiKey ? (
                      <Button
                        className="shrink-0"
                        data-testid="enable-multi-key"
                        onClick={enableMultiKeyPool}
                        size="sm"
                        type="button"
                        variant="outline"
                      >
                        {t("services.keyPool.enableMode")}
                      </Button>
                    ) : null}
                  </div>
                </Field>
              ) : null}
              {pluginProvider && draft.plugin && editing?.service.id ? (
                <PluginProviderStateField
                  pluginKey={draft.plugin.key}
                  readsBalance={pluginProvider.balance === true}
                  serviceId={editing.service.id}
                />
              ) : null}
              {pluginProvider &&
              schemaProperties(pluginProvider.config_schema).length > 0 ? (
                <section
                  className="grid gap-4 border-t pt-4"
                  data-testid="plugin-provider-settings"
                >
                  <h4 className="text-xs font-medium text-muted-foreground">
                    {t("services.pluginSettings")}
                  </h4>
                  <ConfigSchemaFields
                    idPrefix="plugin-provider-settings"
                    onChange={(key, value) =>
                      setDraft((current) =>
                        current.plugin
                          ? {
                              ...current,
                              plugin: {
                                ...current.plugin,
                                settings: {
                                  ...startingConfig(
                                    pluginProvider.config_schema,
                                    current.plugin.settings,
                                  ),
                                  [key]: value,
                                },
                              },
                            }
                          : current,
                      )
                    }
                    schema={pluginProvider.config_schema}
                    value={startingConfig(
                      pluginProvider.config_schema,
                      draft.plugin?.settings,
                    )}
                  />
                </section>
              ) : null}
              {editing?.service.http?.credential_ref &&
              !draft.keyPoolEnabled ? (
                <Label className="flex items-start gap-2 border-t pt-4 text-xs font-normal text-muted-foreground">
                  <Checkbox
                    checked={draft.removeCredential}
                    onCheckedChange={(checked) =>
                      setDraft((current) => ({
                        ...current,
                        removeCredential: checked === true,
                      }))
                    }
                  />
                  <span>
                    {t(
                      editing?.service.http?.auth.scheme ===
                        "google_service_account"
                        ? "services.vertexRemoveCredential"
                        : "services.removeStoredKey",
                    )}
                  </span>
                </Label>
              ) : null}
            </>
          )}
        </div>
      </Panel>
      {canUseMultiKey && draft.keyPoolEnabled ? (
        <ServiceKeysEditor
          key={editing?.service.id ?? "create"}
          className="@[760px]:col-span-2"
          clearingKeyId={clearingKeyID}
          disabled={!isReady || saving || fetchingOnSave}
          focusLatestToken={focusKeyToken}
          keys={draft.keys}
          now={now}
          onChange={(keys) => setDraft((current) => ({ ...current, keys }))}
          onClearKeyRisk={
            editing
              ? (keyId) => void clearPoolKeyRiskInEditor(keyId)
              : undefined
          }
          onExitPool={canExitMultiKey ? exitMultiKeyPool : undefined}
          onStrategyChange={(keyStrategy) =>
            setDraft((current) => ({ ...current, keyStrategy }))
          }
          onTestKey={
            editing
              ? (keyId) => {
                  setTestingKeyID(keyId);
                  setTestingService(editing.service);
                }
              : undefined
          }
          strategy={draft.keyStrategy}
        />
      ) : null}
      <ServiceProxyFields
        value={draft.proxy}
        onChange={(proxy) => setDraft((current) => ({ ...current, proxy }))}
        hasCredential={Boolean(editing?.service.proxy?.credential_ref)}
        testDisabled={!isReady || saving}
        testTarget={proxyTestTarget}
        onTest={() =>
          probeServiceProxy({
            ...(editing ? { service_id: editing.service.id } : {}),
            proxy: proxyInput(draft.proxy)!,
            target_url: proxyTestTarget,
          })
        }
      />
      {draft.kind === "custom" ? (
        <Panel className="@[760px]:col-span-2" data-testid="service-advanced">
          <details className="group/advanced min-w-0" open={advancedOpen}>
            <summary
              className="flex cursor-pointer list-none items-center gap-2 p-4 text-sm font-semibold transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring [&::-webkit-details-marker]:hidden"
              onClick={(event) => {
                event.preventDefault();
                setAdvancedOpen((current) => !current);
              }}
            >
              <ChevronRight
                aria-hidden="true"
                className="size-4 shrink-0 text-primary transition-transform group-open/advanced:rotate-90"
              />
              {t("services.advancedSettings")}
            </summary>
            <div className="grid min-w-0 gap-4 px-4 pb-4">
              <Field
                label={t("services.modelListPath")}
                hint={t("services.modelListPathHint")}
              >
                <Input
                  maxLength={512}
                  placeholder="/v1/models"
                  value={draft.modelListPath}
                  onChange={(event) =>
                    setDraft((current) => ({
                      ...current,
                      modelListPath: event.target.value,
                    }))
                  }
                />
              </Field>
            </div>
          </details>
        </Panel>
      ) : null}
    </div>
  );
  return (
    <section
      className="@container gutter-frame flex min-h-0 w-full min-w-0 flex-1 flex-col overflow-hidden"
      aria-labelledby="service-editor-heading"
    >
      <PageHeader
        back={{
          label: t("services.back"),
          onClick: () => onViewChange({ kind: "list" }),
        }}
        title={view.kind === "edit" ? t("services.edit") : t("services.add")}
        titleId="service-editor-heading"
        variant="compact"
        className="[@media(max-height:680px)]:mb-1 [@media(max-height:680px)]:py-1.5"
      />
      {riskConfirm}
      {authorizationModal}
      {!isReady ? (
        <FormMessage className="mb-3 shrink-0" tone="notice">
          {t("services.gatewayNotReady")}
        </FormMessage>
      ) : null}
      {error ? (
        <FormMessage className="mb-3 shrink-0" tone="error">
          {error}
        </FormMessage>
      ) : null}
      {loadingRecord ? (
        <FormMessage className="mb-3 shrink-0" aria-busy="true" tone="notice">
          {t("services.loadingRecord")}
        </FormMessage>
      ) : view.kind === "edit" && !editing ? (
        <FormMessage className="mb-3 shrink-0" tone="error">
          {t("services.loadRecordFailed")}
        </FormMessage>
      ) : (
        <form
          aria-busy={saving || fetchingOnSave}
          className="flex min-h-0 w-full min-w-0 flex-1 flex-col overflow-y-clip"
          data-testid="service-form"
          noValidate
          onSubmit={submit}
        >
          <fieldset
            className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-clip border-0 p-0 disabled:pointer-events-none disabled:opacity-70"
            disabled={!isReady || saving || fetchingOnSave}
          >
            <Tabs
              className="min-h-0 flex-1 gap-3 [@media(max-height:680px)]:gap-2"
              onValueChange={(value) => setEditorTab(value as EditorTab)}
              value={editorTab}
            >
              <div className="flex min-w-0 shrink-0 items-center gap-1 border-b">
                <TabsList
                  ref={editorTabs}
                  aria-label={t("services.tabsAria")}
                  scrollable
                  className="min-w-0 max-w-full justify-start"
                  variant="line"
                >
                  <TabsTrigger
                    data-testid="service-editor-tab-connection"
                    data-tour-target="connection"
                    onClick={() => setEditorTab("connection")}
                    type="button"
                    value="connection"
                  >
                    <Cable aria-hidden="true" />
                    {t("services.tabConnection")}
                  </TabsTrigger>
                  <TabsTrigger
                    data-testid="service-editor-tab-models"
                    data-tour-target="models"
                    onClick={() => setEditorTab("models")}
                    type="button"
                    value="models"
                  >
                    <Boxes aria-hidden="true" />
                    {t("services.tabModels")}
                    <Badge
                      className="px-1.5 py-0 text-micro tabular-nums"
                      title={t("services.modelCount", {
                        count: draft.models.length,
                      })}
                      variant="secondary"
                    >
                      {draft.models.length}
                    </Badge>
                  </TabsTrigger>
                  <TabsTrigger
                    data-testid="service-editor-tab-redirects"
                    onClick={() => setEditorTab("redirects")}
                    type="button"
                    value="redirects"
                  >
                    <Route aria-hidden="true" />
                    {t("services.tabRedirects")}
                    {redirectRowCount > 0 ? (
                      <Badge
                        className="px-1.5 py-0 text-micro tabular-nums"
                        variant="secondary"
                      >
                        {redirectRowCount}
                      </Badge>
                    ) : null}
                  </TabsTrigger>
                  <TabsTrigger
                    className={taskProvider ? "hidden" : undefined}
                    data-testid="service-editor-tab-protocols"
                    data-tour-target="protocols"
                    disabled={taskProvider}
                    onClick={() => setEditorTab("protocols")}
                    type="button"
                    value="protocols"
                  >
                    <SlidersHorizontal aria-hidden="true" />
                    {t("services.tabProtocols")}
                    <Badge
                      className="px-1.5 py-0 text-micro tabular-nums"
                      title={t("services.enabledItems", {
                        count: draft.capabilities.length,
                      })}
                      variant="secondary"
                    >
                      {draft.capabilities.length}
                    </Badge>
                  </TabsTrigger>
                  <TabsTrigger
                    data-testid="service-editor-tab-failure"
                    data-tour-target="failure"
                    onClick={() => setEditorTab("failure")}
                    type="button"
                    value="failure"
                  >
                    <BadgeAlert aria-hidden="true" />
                    {t("failure.title")}
                  </TabsTrigger>
                </TabsList>
                {draft.kind === "vertex" && editorTab === "models" ? (
                  <HelpPopover label={t("services.vertexModelsHelp")}>
                    <p>{t("models.hint")}</p>
                    <p className="mt-2">
                      {t(
                        vertexExpress
                          ? "services.vertexExpressHint"
                          : "services.vertexCatalogHint",
                      )}
                    </p>
                    <p className="mt-2">{t("models.formatHint")}</p>
                  </HelpPopover>
                ) : null}
                <ServiceEditorTour
                  modelCount={draft.models.length}
                  protocols={draft.capabilities.map(
                    (capability) => capability.protocol,
                  )}
                  root={editorTabs}
                />
              </div>
              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto pr-4 pb-1"
                data-tab-scroller=""
                data-testid="service-editor-tab-panel"
                value="connection"
              >
                {connectionFields}
                {/* What plugins' interfaces show of the provider. */}
                {editingServiceID ? (
                  <PluginSlot
                    className="mt-4 grid gap-3"
                    context={{ service: editingServiceID }}
                    name="service.section"
                  />
                ) : null}
              </TabsContent>
              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto pr-4 pb-1"
                data-tab-scroller=""
                data-testid="service-editor-tab-panel"
                value="models"
              >
                {modelNotice ? (
                  <FormMessage
                    className="mb-3 flex flex-wrap items-center gap-x-3 gap-y-1"
                    data-testid="service-model-fetch-notice"
                    tone="error"
                  >
                    <span className="min-w-0 flex-[1_1_240px]">
                      {modelNotice.notice.kind === "failed"
                        ? t("services.autoFetchFailed", {
                            reason: modelNotice.notice.reason,
                          })
                        : modelNotice.notice.kind === "empty"
                          ? t("services.autoFetchEmpty")
                          : modelNotice.notice.kind === "too_many"
                            ? t("services.autoFetchTooMany")
                            : t("services.autoFetchUnavailable")}
                    </span>
                    <span className="flex shrink-0 items-center gap-3">
                      {/* The same upstream would list the same models again. */}
                      {modelNotice.notice.kind === "failed" ||
                      modelNotice.notice.kind === "empty" ? (
                        <Button
                          className="h-auto px-0 text-xs"
                          onClick={() => void save(false)}
                          type="button"
                          variant="link"
                        >
                          {t("services.autoFetchRetry")}
                        </Button>
                      ) : null}
                      <Button
                        className="h-auto px-0 text-xs"
                        onClick={() =>
                          setModelAddRequest((request) => request + 1)
                        }
                        type="button"
                        variant="link"
                      >
                        {t("services.autoFetchManual")}
                      </Button>
                    </span>
                  </FormMessage>
                ) : null}
                {modelsEditor}
              </TabsContent>
              <TabsContent
                className="gutter-scroller flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-y-auto pr-4 pb-1"
                data-tab-scroller=""
                data-testid="service-editor-tab-panel"
                value="redirects"
              >
                <p className="shrink-0 text-sm text-text-secondary">
                  {draft.kind === "copilot_subscription"
                    ? t("services.redirectsCopilotHint")
                    : t("services.redirectsScopeHint")}
                </p>
                <ModelRedirectEditor
                  scope="service"
                  builtins={redirectBuiltins}
                  value={draft.modelRedirects}
                  modelOptions={draft.models}
                  emptyMessage={t("services.redirectsEmpty")}
                  disabled={!isReady || saving}
                  onChange={(modelRedirects) =>
                    setDraft((current) => ({ ...current, modelRedirects }))
                  }
                />
              </TabsContent>
              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto pr-4 pb-1"
                data-tab-scroller=""
                data-testid="service-editor-tab-panel"
                value="protocols"
              >
                {protocolEditor}
              </TabsContent>
              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto pr-4 pb-1"
                data-tab-scroller=""
                data-testid="service-editor-tab-panel"
                value="failure"
              >
                <Panel className="mb-3 grid gap-3 p-4">
                  <p className="text-sm">{t("failure.serviceGlobalHint")}</p>
                  {!routingDefaults.loaded ? (
                    <p className="text-xs text-muted-foreground">
                      {t("failure.defaultsUnavailable")}
                      <Button
                        type="button"
                        variant="ghost"
                        onClick={routingDefaults.reload}
                      >
                        {t("common.retry")}
                      </Button>
                    </p>
                  ) : null}
                  <Label className="flex items-center gap-2">
                    <Switch
                      disabled={!routingDefaults.loaded}
                      checked={draft.failurePolicy !== undefined}
                      onCheckedChange={(checked) =>
                        setDraft((current) => ({
                          ...current,
                          failurePolicy: checked
                            ? structuredClone(
                                routingDefaults.default_failure_policy,
                              )
                            : undefined,
                        }))
                      }
                    />
                    {t("failure.serviceOverride")}
                  </Label>
                </Panel>
                {draft.failurePolicy ? (
                  <FailurePolicyEditor
                    value={draft.failurePolicy}
                    gatewayTimeoutSeconds={gatewayTimeout}
                    onChange={(failurePolicy) =>
                      setDraft((current) => ({ ...current, failurePolicy }))
                    }
                  />
                ) : null}
              </TabsContent>
            </Tabs>
          </fieldset>
          <div className="mt-3 flex shrink-0 items-center justify-between gap-3 border-t pt-3 pb-1 [@media(max-height:680px)]:mt-2 [@media(max-height:680px)]:pt-2">
            <span className="text-xs text-muted-foreground">
              {view.kind === "create" &&
              !isSubscriptionKind(draft.kind) &&
              draft.models.length === 0 &&
              canListModels(draft, editing)
                ? t("services.autoFetchHint")
                : dirty
                  ? t("services.unsavedChanges")
                  : t("services.saveHint")}
            </span>
            <div className="flex shrink-0 items-center gap-2">
              <Button
                type="button"
                variant="outline"
                disabled={saving}
                onClick={() => onViewChange({ kind: "list" })}
              >
                {t("common.cancel")}
              </Button>
              <Button
                className="min-w-28"
                data-testid="service-submit"
                disabled={
                  !isReady ||
                  saving ||
                  fetchingOnSave ||
                  (view.kind === "create" &&
                    isSubscriptionKind(draft.kind) &&
                    draft.authorizationFlow === null)
                }
                type="submit"
              >
                {fetchingOnSave
                  ? t("services.autoFetching")
                  : saving
                    ? t("common.saving")
                    : view.kind === "edit"
                      ? t("services.saveChanges")
                      : isSubscriptionKind(draft.kind)
                        ? t("services.addAndLogin")
                        : t("services.saveService")}
              </Button>
            </div>
          </div>
        </form>
      )}
      {modelPreview ? (
        <ModelPreviewDialog
          preview={modelPreview}
          query={modelPreviewQuery}
          onClose={() => {
            setModelPreview(null);
            setModelPreviewQuery("");
          }}
          onQueryChange={setModelPreviewQuery}
          onSelectedChange={(selected) =>
            setModelPreview((current) =>
              current ? { ...current, selected } : current,
            )
          }
          onApply={() => {
            setDraft((current) =>
              withAppliedModels(
                current,
                modelPreview.selected,
                modelPreview.protocols ?? [],
              ),
            );
            setModelPreview(null);
            setModelPreviewQuery("");
          }}
        />
      ) : null}
      {testingService ? (
        <ServiceTestDialog
          key={`${testingService.id}:${testingKeyID ?? ""}`}
          initialKeyId={testingKeyID}
          service={testingService}
          onClose={() => {
            setTestingService(null);
            setTestingKeyID(null);
          }}
        />
      ) : null}
    </section>
  );
}

/**
 * The provider a plugin offers for a provider of kind plugin, as the
 * plugin describes it now: its settings' schema, key hint, and whether it
 * logs in or reads a balance. null until it is read, and for any other
 * provider.
 */
function usePluginProvider(
  plugin: ServicePlugin | undefined,
): PluginProvider | null {
  const [provider, setProvider] = useState<PluginProvider | null>(null);
  const key = plugin?.key;
  const id = plugin?.provider;
  useEffect(() => {
    setProvider(null);
    if (!key || !id || id === "task") return;
    let current = true;
    void Promise.resolve()
      .then(() => listPlugins())
      .then((list) => {
        const found = list.plugins
          .find((candidate) => candidate.key === key)
          ?.providers?.find((candidate) => candidate.id === id);
        if (current) setProvider(found ?? null);
      })
      .catch(() => {
        if (current) setProvider(null);
      });
    return () => {
      current = false;
    };
  }, [key, id]);
  return provider;
}
