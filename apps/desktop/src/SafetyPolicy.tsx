import { isWebEdition } from "./edition";
import {
  useConnectSyncRefreshKey,
  useWorkspaceSnapshot,
} from "./workspace-snapshots";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  ArrowUpRight,
  BadgeAlert,
  Boxes,
  Flask as FlaskConical,
  LoaderCircle,
  LockKeyhole,
  Plus,
  RotateCcw,
  ScanText as ScanLine,
  ShieldCheck,
  SlidersHorizontal,
  type AnimatedIcon,
} from "@/components/icons";
import { Panel, PanelBody, PanelFooter, PanelHeader } from "@/components/Panel";
import { ChoiceCard } from "@/components/ChoiceCard";
import { Field } from "@/components/Field";
import { ListToolbar } from "@/components/ListToolbar";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { HelpPopover } from "@/components/HelpPopover";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { UsageRangeSelect } from "@/components/UsageRangeSelect";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { LoadingState } from "@/components/LoadingState";
import { IconButton } from "@/components/IconButton";
import { StatusBadge } from "@/components/StatusBadge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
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
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Progress } from "@/components/ui/progress";
import { RadioGroup } from "@/components/ui/radio-group";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea, selectTextareaRange } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

import {
  cancelPrivacyModelInstallation,
  deletePrivacyModelInstallation,
  dryRunPrivacyPolicy,
  getPrivacyModelCatalog,
  getPrivacyModelInstallation,
  getPrivacyModelReleases,
  getPrivacyPolicy,
  getPrivacyRegexBuiltinRules,
  getPrivacySummary,
  installPrivacyModel,
  listPrivacyModelInstallations,
  pausePrivacyModelInstallation,
  resumePrivacyModelInstallation,
  probeLocalPrivacyModel,
  probePrivacyModel,
  updatePrivacyPolicy,
} from "./bridge";
import { i18n, useT } from "./i18n";
import { notify } from "./notify";
import {
  compareReleaseVersions,
  CUSTOM_PRIVACY_KIND_PREFIX,
  customPrivacyKindMarker,
  customPrivacyKindRules,
  DEFAULT_PRIVACY_RESTORE_SETTINGS,
  defaultPrivacyKindRules,
  isAcceleratedVariantID,
  isCustomPrivacyKind,
  isCoreMLVariantID,
  isDirectMLVariantID,
  isResourceHeavyVariant,
  localModelActive,
  MAX_PRIVACY_ALLOWLIST_RULES,
  MAX_PRIVACY_ALLOWLIST_VALUE_CHARS,
  MAX_PRIVACY_CUSTOM_KIND_ID_CHARS,
  MAX_PRIVACY_CUSTOM_KIND_LABEL_CHARS,
  MAX_PRIVACY_CUSTOM_KINDS,
  MAX_PRIVACY_CUSTOM_REGEX_RULES,
  MAX_PRIVACY_DRY_RUN_SAMPLE_BYTES,
  MAX_PRIVACY_REGEX_PATTERN_CHARS,
  missingDefaultPrivacyAllowlistRules,
  patchUnloadsLocalModel,
  PLACEHOLDER_STYLE_LOCKED_KINDS,
  PRIVACY_KINDS,
  PRIVACY_REGEX_DETECTOR_KINDS,
  privacyKindRulesAreDefault,
  privacyRestoreSettingsAreDefault,
  resetPrivacyKindRules,
  utf8ByteLength,
  validCustomPrivacyKindLabel,
  validateLocalProbeInput,
  validatePrivacyModelProbeInput,
  type CanonicalPrivacyKind,
  type CustomPrivacyKind,
  type PlaceholderStyle,
  type PolicyPrivacyKind,
  type PrivacyAction,
  type PrivacyAllowlistRule,
  type PrivacyAllowlistType,
  type PrivacyCatalogModel,
  type PrivacyDryRunProtocol,
  type PrivacyDryRunResult as PrivacyDryRunResultData,
  type PrivacyKindRule,
  type PrivacyLabelMapping,
  type PrivacyModelInstallation,
  type PrivacyModelInstallInput,
  type PrivacyModelPreparation,
  type PrivacyModelProbe,
  type PrivacyModelVariant,
  type PrivacyPolicy,
  type PrivacyPolicyPatch,
  type PrivacyPolicyRecord,
  type PrivacyRegexRule,
  type PrivacyRegexRuleKind,
  type PrivacyRegexSource,
} from "./privacy-policy-model";
import {
  privacyKindLabel,
  rememberCustomPrivacyKindLabels,
} from "./privacy-kind";
import { PageHeader } from "./PageHeader";
import { PrivacyOverview } from "./PrivacyOverview";
import { hasPrivacyActivity } from "./privacy-summary-model";
import { resolveUsageWindow, type UsageRangePreset } from "./usage-range";
import { RawPasswordEntry } from "./RawSealingControls";
import {
  privacyDryRunError,
  privacyModelOperationError,
  type PrivacyModelOperationError,
} from "./privacy-model-errors";
import {
  PrivacyDryRunResult,
  type CompletedPrivacyDryRun,
} from "./PrivacyDryRunResult";
import {
  formatGuardConfidence,
  guardLowConfidenceWarning,
  useGuardLowConfidenceDismissed,
  type GuardLowConfidenceWarning,
} from "./privacy-guard-confidence";
import type { DryRunTextSpan } from "./privacy-dry-run-model";

type SafetyPolicyStatus = "blocked" | "loading" | "ready" | "error";
type WorkspaceView =
  | "overview"
  | "detection"
  | "redaction"
  | "dryRun"
  | "models";
type ModelView = "catalog" | "installed" | "custom" | "local";
type ProbeView = Extract<ModelView, "custom" | "local">;
type PolicyReset = "kind_rules" | "restore" | "allowlist";

// Core replies once the worker has exited, which is usually instant; keep the
// unload notice up long enough to read.
const MODEL_UNLOAD_MIN_VISIBLE_MS = 800;

// With protection on and nothing checked yet, look again for the first
// checked call so the overview tab appears without a manual refresh.
const OVERVIEW_RECHECK_MS = 30_000;

interface CatalogPreparation {
  catalogID: string;
  probe: PrivacyModelProbe;
  variant: PrivacyModelVariant;
  labelMapping: PrivacyLabelMapping;
  touchedLabels: string[];
}

interface PendingInstallation {
  key: string;
  name: string;
  variant: PrivacyModelVariant;
  input: PrivacyModelInstallInput;
}

type PendingModelAction =
  | {
      kind: "activate";
      installationID: string;
      patch: PrivacyPolicyPatch;
    }
  | {
      kind: "remove";
      installationID: string;
    };

export interface SafetyPolicyProps {
  onDirtyChange?: (dirty: boolean) => void;
  onRegexDirtyChange?: (dirty: boolean) => void;
  coreSessionKey: string | null;
  /**
   * Opens on a specific tab, as when following a low-confidence warning, a
   * model update reminder, or the tray's privacy statistics link.
   */
  initialView?: "detection" | "models" | "overview";
  isReady: boolean;
  /** Keeps the shell reminder in sync with edits made on this page. */
  onGuardLowConfidenceChange?: (
    warning: GuardLowConfidenceWarning | null,
  ) => void;
  /** Opens the agent tools page to install the placeholder skill. */
  onInstallPlaceholderSkill?: () => void;
}

function actionLabel(action: PrivacyAction): string {
  return i18n.t(`privacy.${action}`);
}

const dryRunProtocolOptions: ReadonlyArray<{
  value: PrivacyDryRunProtocol;
  label: string;
}> = [
  { value: "openai.chat", label: "OpenAI Chat Completions" },
  { value: "openai.completions", label: "OpenAI Completions" },
  { value: "openai.responses", label: "OpenAI Responses" },
  { value: "openai.responses.compact", label: "OpenAI Responses Compact" },
  { value: "anthropic.messages", label: "Anthropic Messages" },
  { value: "google.generate_content", label: "Google Generate Content" },
];

interface DryRunSamplePreset {
  id: string;
  text: string;
}

function dryRunSampleLabel(id: string): string {
  return i18n.t(`safety.sample.${id}.label`);
}

function dryRunSampleDescription(id: string): string {
  return i18n.t(`safety.sample.${id}.description`);
}

// Contact examples must use reserved fictional phone ranges and example.com.
// NANP 555-0100–0199 and UK 07700 900000–900999 are reserved for fictional use;
// never substitute random plausible mobile numbers or public mailbox domains.
const dryRunSamplePresets: ReadonlyArray<DryRunSamplePreset> = [
  {
    id: "mixed-contact",
    text: `请帮我整理这条售后工单，并拟一封回复邮件。

客户：陈宇
联系邮箱：chen.yu@example.com
联系电话：+1 202 555 0101
订单号：SO-20260918-0472
客户反馈：上周收到的显示器右下角有亮点，重启和更换线缆后仍然存在。请先通过邮件确认换货流程，工作日 18 点后可以电话联系。`,
  },
  {
    id: "account",
    text: `请从下面的付款邮件中提取收款信息，整理成财务审批摘要。

Hi Finance,
Please reimburse GBP 486.50 for my train tickets and hotel stay. The receipts are attached.
Beneficiary: Olivia Bennett
Bank: NatWest
Account number: 31926819
IBAN: GB29NWBK60161331926819
Card used for the booking: 5200 8282 8282 8210
Please email the remittance advice to olivia.bennett@example.com once the transfer is complete.
Thanks,
Olivia`,
  },
  {
    id: "network",
    text: `订单服务发布后间歇性返回 502，请根据这段日志分析可能的原因，并给出排查顺序。

2026-09-19T09:42:18+08:00 ERROR upstream request timed out
service=order-api instance=order-api-7c8f6b
client_ip=10.24.8.16
upstream=http://172.16.12.8:8080/api/orders
callback_url=https://hooks.example.com/payments/notify?merchant_id=M839204
request_id=req_82f194ab3c7d
connect_time_ms=8 response_time_ms=30000 retry_count=3`,
  },
  {
    id: "secret",
    text: `这份应用配置部署后一直报数据库连接失败，帮我检查字段和连接参数是否有问题。

openai:
  base_url: https://api.openai.com/v1
  api_key: sk-proj-8Qm2V7n4R9p6X3k5L1c8D4s7H2w9F6j3
database:
  host: 10.24.6.12
  port: 5432
  user: billing_service
  password: R7n4Q2v8K6m9X3p5
  database: billing
webhook:
  secret: whsec_L2m8Q4v7N9c3R6p1X5k8D2s4`,
  },
  {
    id: "zh-profile",
    text: `请根据下面的信息生成入职登记表，并列出还需要补充的材料。

姓名：周雨桐
出生日期：1993 年 7 月 16 日
手机：+1 202 555 0102
邮箱：yutong.zhou@example.com
现住址：杭州市西湖区文三路 268 号 3 幢 602 室
入职日期：2026 年 10 月 12 日
紧急联系人：周建国（父亲）
紧急联系电话：+1 202 555 0103
岗位：产品设计师，入职当天需要领取电脑和门禁卡。`,
  },
  {
    id: "en-profile",
    text: `Draft a hotel check-in email using the booking details below. Ask whether early check-in and luggage storage are available.

Guest: Emily Carter
Date of birth: 12 March 1988
Home address: 27 Willow Lane, Bristol BS8 2JQ, United Kingdom
Email: emily.carter@example.com
Mobile: +44 7700 900742
Booking reference: HTL-928471
Arrival: 18 October 2026, around 10:30 a.m.
Departure: 21 October 2026
The guest would prefer a quiet room away from the lift.`,
  },
  {
    id: "mixed-language",
    text: `把下面的客户会议记录整理成一封英文跟进邮件，保留报价和交付时间的要求。

9 月 19 日，陈宇与 Sophie Martin 讨论了下一批设备的采购安排。
Sophie: Please send the revised quote to sophie.martin@example.com and cc daniel.ross@example.com. We need delivery before October 15.
陈宇：先按 120 台出报价，运费单独列出来。交付时间如果有变化，直接打我手机 +1 202 555 0101。
跟进链接：https://crm.example.com/deals/D-928471
待办：周三前确认库存，再由 Sophie 审核采购单。`,
  },
  {
    id: "clean",
    text: `请将下面的更新说明整理成一段面向用户的发布公告，语气简洁，不要添加原文没有的功能。

本次更新支持将多份文档合并导出，导出时可以选择是否保留目录和页码。搜索结果新增按文件类型筛选，并优化了大文件的打开速度。
修复了离线状态下编辑内容偶尔无法自动保存的问题。已打开的文档会继续保留，更新完成后无需重新导入。`,
  },
  {
    id: "numeric-boundary",
    text: `请分析这段批处理日志的性能瓶颈，重点看耗时、吞吐量和重试次数。

job_id=batch-20260919-0842
订单流水号：2026091900014827
version=2.18.3
http_status=504
elapsed_ms=30000 retry_count=3
processed_rows=128000 failed_rows=42
batch_size=500 memory_limit_mb=2048
unit_price=129.90 total_amount=15588.00
任务在第三次重试后完成，但平均每秒处理行数比上一批下降了约两成。`,
  },
];

const defaultDryRunSample = dryRunSamplePresets[0].text;

function installationStatusLabel(
  status: PrivacyModelInstallation["status"],
): string {
  if (status === "error") return i18n.t("safety.unavailableStatus");
  return i18n.t(`safety.${status}`);
}

function installationErrorLabel(
  error: NonNullable<PrivacyModelInstallation["error"]>,
  source: PrivacyModelInstallation["source"],
): string {
  switch (error) {
    case "download_failed":
      return i18n.t(
        source === "local"
          ? "safety.localImportFailed"
          : "safety.downloadFailed",
      );
    case "integrity_failed":
      return i18n.t("safety.integrityFailed");
    case "incompatible_model":
      return i18n.t("safety.incompatible");
  }
}

const CANONICAL_KIND_VALUES: readonly CanonicalPrivacyKind[] = [
  "email",
  "phone",
  "account",
  "payment_card",
  "ip_address",
  "url",
  "common_secret",
  "private_address",
  "private_date",
  "private_person",
];

function canonicalKindOptions(): ReadonlyArray<{
  value: CanonicalPrivacyKind;
  label: string;
}> {
  return CANONICAL_KIND_VALUES.map((value) => ({
    value,
    label: i18n.t(`privacy.${value}`),
  }));
}

function regexKindOptions(): ReadonlyArray<{
  value: CanonicalPrivacyKind;
  label: string;
}> {
  return canonicalKindOptions().filter((option) =>
    (PRIVACY_REGEX_DETECTOR_KINDS as readonly string[]).includes(option.value),
  );
}

function canonicalKindLabel(kind: PolicyPrivacyKind): string {
  return isCustomPrivacyKind(kind)
    ? privacyKindLabel(kind)
    : i18n.t(`privacy.${kind}`);
}

/** Only produced by the local model, so a Regex policy cannot hit these. */
const localModelOnlyKinds: ReadonlySet<CanonicalPrivacyKind> = new Set([
  "private_person",
  "private_address",
  "private_date",
]);

function placeholderStyleLabel(style: PlaceholderStyle): string {
  return i18n.t(`privacy.${style}`);
}

/**
 * Shown as a tooltip on rows whose style cannot be changed. The shape of these
 * placeholders is a safety property, not a preference.
 */
function placeholderStyleLockReason(
  kind: PolicyPrivacyKind,
): string | undefined {
  if (isCustomPrivacyKind(kind)) return i18n.t("safety.customKindLock");
  switch (kind) {
    case "common_secret":
      return i18n.t("safety.secretLock");
    case "private_person":
      return i18n.t("safety.personLock");
    case "private_address":
      return i18n.t("safety.addressLock");
    case "private_date":
      return i18n.t("safety.dateLock");
    case "payment_card":
    case "account":
    case "phone":
      return i18n.t("safety.numberLock");
    default:
      return undefined;
  }
}

/** Locked kinds in canonical order, merged where they share a reason. */
function lockedKindGroups(): {
  kinds: CanonicalPrivacyKind[];
  reason: string;
}[] {
  const groups: { kinds: CanonicalPrivacyKind[]; reason: string }[] = [];
  for (const kind of PRIVACY_KINDS) {
    const reason = placeholderStyleLockReason(kind);
    if (!reason) continue;
    const group = groups.find((item) => item.reason === reason);
    if (group) group.kinds.push(kind);
    else groups.push({ kinds: [kind], reason });
  }
  return groups;
}

const ALLOWLIST_TYPES: readonly PrivacyAllowlistType[] = [
  "literal",
  "domain_suffix",
  "cidr",
];

function allowlistTypeLabel(type: PrivacyAllowlistType): string {
  return i18n.t(`privacy.${type}`);
}

const allowlistTypePlaceholders: Record<PrivacyAllowlistType, string> = {
  literal: "ops@your-company.example",
  domain_suffix: "github.com",
  cidr: "10.0.0.0/8",
};

function defaultAllowlistRule(): PrivacyAllowlistRule {
  return { type: "domain_suffix", value: "" };
}

function defaultCustomRegexRule(): PrivacyRegexRule {
  return {
    kind: "email",
    pattern: `(?i)\\b[A-Z0-9._%+-]+@[A-Z0-9.-]+\\.[A-Z]{2,}\\b`,
  };
}

/**
 * The custom regex editor's unsaved state: the rules and the custom kinds
 * they may name. Nothing in it reaches the policy until the user saves.
 */
interface RegexDraft {
  rules: PrivacyRegexRule[];
  kinds: CustomKindDraft[];
}

interface CustomKindDraft {
  kind: CustomPrivacyKind;
  label: string;
}

function savedRegexDraft(policy: PrivacyPolicy): RegexDraft {
  return {
    rules: policy.custom_regex_rules,
    kinds: customPrivacyKindRules(policy.kind_rules).map(({ kind, label }) => ({
      kind,
      label,
    })),
  };
}

function regexDraftMatches(draft: RegexDraft, policy: PrivacyPolicy): boolean {
  return JSON.stringify(draft) === JSON.stringify(savedRegexDraft(policy));
}
function messageOf(error: unknown, fallback: string): string {
  return error instanceof Error ? error.message : fallback;
}

function formatBytes(bytes: number): string {
  if (bytes === 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const unit = Math.min(
    Math.floor(Math.log(bytes) / Math.log(1024)),
    units.length - 1,
  );
  const value = bytes / 1024 ** unit;
  return `${value >= 10 || unit === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[unit]}`;
}

// Core names variants in English. The Core ML and DirectML variants it
// offers are shown in the user's language, by id; any other id keeps the
// name Core sent.
function variantName(id: string, name: string): string {
  switch (id) {
    case "coreml_fp16_gpu":
      return i18n.t("safety.coreMLVariantGPU");
    case "coreml_fp16_ane":
      return i18n.t("safety.coreMLVariantNeuralEngine");
    case "coreml_fp16_all":
      return i18n.t("safety.coreMLVariantAllUnits");
    case "directml_fp16_gpu":
      return i18n.t("safety.directMLVariantGPU");
    default:
      return name;
  }
}

// The catalog and repository probes supply the recommendation separately.
// Use the plain GPU name so the suffix appears only once.
function remoteVariantLabel(variant: PrivacyModelVariant): string {
  const name =
    variant.id === "coreml_fp16_gpu"
      ? i18n.t("safety.coreMLVariantGPUInCatalog")
      : variantName(variant.id, variant.name);
  const recommendation = variant.recommended
    ? i18n.t("safety.recommended")
    : "";
  return name + recommendation + unsupportedVariantSuffix(variant);
}

// What happens when the policy starts using an accelerated variant: Core ML
// compiles the model for this Mac, DirectML loads it onto the GPU.
function enableHint(variantID: string): string | null {
  if (isCoreMLVariantID(variantID)) {
    return i18n.t("safety.coreMLCompileOnEnable");
  }
  if (isDirectMLVariantID(variantID)) {
    return i18n.t("safety.directMLLoadOnEnable");
  }
  return null;
}

function unsupportedVariantSuffix(variant: PrivacyModelVariant): string {
  if (variant.supported) return "";
  return variant.unsupported_reason === "requires_macos_26"
    ? i18n.t("safety.unsupportedRequiresMacOS26")
    : i18n.t("safety.unsupported");
}

function summarizeDryRunFindings(result: PrivacyDryRunResultData): string {
  if (result.findings.length === 0) {
    return i18n.t("privacy.noHit");
  }
  const counts = new Map<PolicyPrivacyKind, number>();
  for (const finding of result.findings) {
    counts.set(finding.kind, (counts.get(finding.kind) ?? 0) + 1);
  }
  // Built-in kinds in their order, then custom kinds by name.
  const custom = [...counts.keys()].filter(isCustomPrivacyKind).sort();
  return [
    ...canonicalKindOptions()
      .filter((option) => counts.has(option.value))
      .map((option) => `${option.label} × ${counts.get(option.value)}`),
    ...custom.map((kind) => `${privacyKindLabel(kind)} × ${counts.get(kind)}`),
  ].join(" · ");
}

function dryRunLiveSummary(result: PrivacyDryRunResultData): string {
  return i18n.t("safety.dryRunDone", {
    action: actionLabel(result.decision),
    summary: summarizeDryRunFindings(result),
  });
}

function recommendedVariant(
  variants: PrivacyModelVariant[],
): PrivacyModelVariant | null {
  return (
    variants.find((variant) => variant.supported && variant.recommended) ??
    variants.find((variant) => variant.supported) ??
    null
  );
}

function mergeInstallation(
  current: PrivacyModelInstallation[],
  next: PrivacyModelInstallation,
): PrivacyModelInstallation[] {
  const index = current.findIndex((item) => item.id === next.id);
  if (index < 0) return [...current, next];
  return current.map((item) => (item.id === next.id ? next : item));
}

function ModelInstallationStatus({
  installation,
  selected = false,
}: {
  installation: PrivacyModelInstallation;
  selected?: boolean;
}) {
  const t = useT();
  return (
    <StatusBadge
      tone={
        installation.status === "ready"
          ? "positive"
          : installation.status === "error"
            ? "negative"
            : "pending"
      }
    >
      {selected
        ? t("safety.policySelected")
        : installation.source === "local" &&
            installation.status === "downloading"
          ? t("safety.importing")
          : installationStatusLabel(installation.status)}
    </StatusBadge>
  );
}

function ModelInstallationProgress({
  installation,
}: {
  installation: PrivacyModelInstallation;
}) {
  const t = useT();
  const hasDownloadTotal = installation.bytes_total > 0;
  const progress = hasDownloadTotal
    ? Math.min(
        100,
        Math.round(
          (installation.bytes_downloaded / installation.bytes_total) * 100,
        ),
      )
    : 0;

  return (
    <>
      {installation.status === "downloading" ||
      installation.status === "paused" ? (
        <div className="grid gap-1.5">
          <div className="flex items-center justify-between text-xs text-muted-foreground tabular-nums">
            <span>
              {hasDownloadTotal
                ? `${formatBytes(
                    installation.bytes_downloaded,
                  )} / ${formatBytes(installation.bytes_total)}`
                : installation.source === "local"
                  ? t("safety.preparingImport")
                  : t("safety.preparingDownload")}
            </span>
            <strong>
              {hasDownloadTotal ? `${progress}%` : t("safety.preparing")}
            </strong>
          </div>
          <Progress
            aria-label={t("safety.progressAria", {
              name: installation.name,
              action:
                installation.source === "local"
                  ? t("safety.import")
                  : t("safety.download"),
            })}
            value={progress}
          />
        </div>
      ) : (
        <p className="text-xs leading-relaxed text-muted-foreground">
          {installation.error === null
            ? t("safety.diskAndRam", {
                disk: formatBytes(installation.bytes_total),
                ram: formatBytes(installation.estimated_ram_bytes),
              })
            : installationErrorLabel(installation.error, installation.source)}
        </p>
      )}
    </>
  );
}

function initialLabelMapping(probe: PrivacyModelProbe): PrivacyLabelMapping {
  return Object.fromEntries(
    probe.labels.map((label) => [label.label, label.suggested_kind]),
  );
}

// A newer tagged release replaces the pinned catalog entry for new installs.
function latestCatalogModel(
  model: PrivacyCatalogModel,
  release: PrivacyCatalogModel | undefined,
): PrivacyCatalogModel {
  return release !== undefined &&
    release.repo_id === model.repo_id &&
    release.revision !== model.revision &&
    release.version !== null &&
    model.version !== null &&
    compareReleaseVersions(release.version, model.version) > 0
    ? release
    : model;
}

function variantForCatalog(
  model: PrivacyCatalogModel,
  selectedVariants: Record<string, string>,
): PrivacyModelVariant | null {
  const selected = selectedVariants[model.id];
  return (
    model.variants.find(
      (variant) => variant.id === selected && variant.supported,
    ) ?? recommendedVariant(model.variants)
  );
}

interface LabelMappingDialogProps {
  title: string;
  labels: PrivacyModelProbe["labels"];
  mapping: PrivacyLabelMapping;
  touchedLabels: string[];
  summary: string;
  confirmLabel: string;
  confirmDisabled: boolean;
  onCancel: () => void;
  onChange: (label: string, kind: CanonicalPrivacyKind | null) => void;
  onConfirm: () => void;
}

/** An error with its technical details one click away. */
function OperationErrorMessage({
  className,
  error,
}: {
  className?: string;
  error: string | PrivacyModelOperationError;
}) {
  const t = useT();
  return (
    <FormMessage
      className={cn("flex items-center gap-2", className)}
      tone="error"
    >
      <span className="min-w-0 flex-1">
        {typeof error === "string" ? error : error.message}
      </span>
      {typeof error !== "string" && error.details ? (
        <HelpPopover label={t("safety.modelErrorDetails")}>
          <pre className="max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-xs">
            {error.details}
          </pre>
        </HelpPopover>
      ) : null}
    </FormMessage>
  );
}

function LabelMappingDialog({
  title,
  labels,
  mapping,
  touchedLabels,
  summary,
  confirmLabel,
  confirmDisabled,
  onCancel,
  onChange,
  onConfirm,
}: LabelMappingDialogProps) {
  const t = useT();
  return (
    <Dialog open onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="max-w-xl sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{t("safety.mappingHint")}</DialogDescription>
        </DialogHeader>
        <div className="grid max-h-[52vh] gap-2 overflow-auto pr-1">
          {labels.map((label, index) => {
            const unresolved =
              label.suggested_kind === null &&
              !label.suggested_ignore &&
              !touchedLabels.includes(label.label);
            const selectID = `privacy-label-mapping-${index}`;
            return (
              <Label
                className="grid grid-cols-[minmax(0,1fr)_180px] items-center gap-3 rounded-lg border bg-muted px-3 py-2 max-[520px]:grid-cols-1"
                htmlFor={selectID}
                key={label.label}
              >
                <code className="overflow-hidden text-sm text-ellipsis whitespace-nowrap">
                  {label.label}
                </code>
                <Select
                  onValueChange={(value) => {
                    onChange(
                      label.label,
                      value === "__ignore__"
                        ? null
                        : (value as CanonicalPrivacyKind),
                    );
                  }}
                  value={
                    unresolved
                      ? "__unresolved__"
                      : (mapping[label.label] ?? "__ignore__")
                  }
                >
                  <SelectTrigger
                    aria-label={t("safety.labelMapping", {
                      label: label.label,
                    })}
                    className="w-full"
                    id={selectID}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {unresolved ? (
                      <SelectItem disabled value="__unresolved__">
                        {t("safety.pleaseSelect")}
                      </SelectItem>
                    ) : null}
                    <SelectItem value="__ignore__">
                      {t("safety.ignoreLabel")}
                    </SelectItem>
                    {canonicalKindOptions().map((kind) => (
                      <SelectItem key={kind.value} value={kind.value}>
                        {kind.label}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Label>
            );
          })}
        </div>
        <div className="rounded-lg bg-muted px-3 py-2 text-sm text-text-secondary">
          {summary}
        </div>
        <DialogFooter>
          <Button variant="outline" onClick={onCancel} type="button">
            {t("common.cancel")}
          </Button>
          <Button disabled={confirmDisabled} onClick={onConfirm} type="button">
            {confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Names a new custom kind for the regex editor. The kind joins the unsaved
 * draft; the policy changes only when the editor is saved. The name the user
 * types into the marker field becomes the kind's permanent ID.
 */
function CustomKindDialog({
  existing,
  onCancel,
  onAdd,
}: {
  existing: readonly CustomKindDraft[];
  onCancel: () => void;
  onAdd: (kind: CustomKindDraft) => void;
}) {
  const t = useT();
  const [label, setLabel] = useState("");
  const [name, setName] = useState("");
  const trimmedLabel = label.trim();
  const kind = `${CUSTOM_PRIVACY_KIND_PREFIX}${name}`;
  const nameError =
    name === ""
      ? null
      : !isCustomPrivacyKind(kind)
        ? t("safety.customKindIdInvalid", {
            max:
              MAX_PRIVACY_CUSTOM_KIND_ID_CHARS -
              CUSTOM_PRIVACY_KIND_PREFIX.length,
          })
        : existing.some((item) => item.kind === kind)
          ? t("safety.customKindIdTaken")
          : null;
  const labelError =
    trimmedLabel !== "" &&
    existing.some(
      (item) => item.label.trim().toLowerCase() === trimmedLabel.toLowerCase(),
    )
      ? t("safety.customKindNameTaken")
      : null;
  const valid =
    validCustomPrivacyKindLabel(trimmedLabel) &&
    name !== "" &&
    nameError === null &&
    labelError === null;
  const add = () => {
    if (valid) onAdd({ kind: kind as CustomPrivacyKind, label: trimmedLabel });
  };
  return (
    <Dialog open onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="max-w-md sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t("safety.addCustomKind")}</DialogTitle>
          <DialogDescription>{t("safety.customKindHint")}</DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            add();
          }}
        >
          <Field
            hint={labelError ?? undefined}
            htmlFor="privacy-custom-kind-label"
            label={t("safety.customKindLabel")}
          >
            <Input
              aria-invalid={labelError !== null}
              autoFocus
              id="privacy-custom-kind-label"
              maxLength={MAX_PRIVACY_CUSTOM_KIND_LABEL_CHARS}
              onChange={(event) => setLabel(event.currentTarget.value)}
              placeholder={t("safety.customKindLabelPlaceholder")}
              value={label}
            />
          </Field>
          <Field
            hint={
              nameError ??
              t("safety.customKindIdHint", {
                marker:
                  name !== "" && nameError === null
                    ? customPrivacyKindMarker(kind as CustomPrivacyKind)
                    : "<PRIVATE_CUSTOM_…>",
              })
            }
            htmlFor="privacy-custom-kind-id"
            label={t("safety.customKindId")}
          >
            <Input
              aria-invalid={nameError !== null}
              autoCapitalize="off"
              autoComplete="off"
              className="font-mono"
              id="privacy-custom-kind-id"
              maxLength={
                MAX_PRIVACY_CUSTOM_KIND_ID_CHARS -
                CUSTOM_PRIVACY_KIND_PREFIX.length
              }
              onChange={(event) =>
                setName(event.currentTarget.value.trim().toLowerCase())
              }
              placeholder="company"
              spellCheck={false}
              value={name}
            />
          </Field>
          <DialogFooter>
            <Button onClick={onCancel} type="button" variant="outline">
              {t("common.cancel")}
            </Button>
            <Button disabled={!valid} type="submit">
              {t("safety.addCustomKindConfirm")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/**
 * How Core is getting the policy's accelerated model ready: a Core ML model
 * compiles for this Mac, a DirectML model loads onto the GPU. Meanwhile the
 * previous detector keeps checking requests, or requests wait.
 */
function ModelPreparationNotice({
  variantID,
  preparation,
  retrying,
  onRetry,
}: {
  variantID: string;
  preparation: PrivacyModelPreparation;
  retrying: boolean;
  onRetry: () => void;
}) {
  const t = useT();
  const gpu = isDirectMLVariantID(variantID);
  if (preparation.state === "preparing") {
    return (
      <div className="grid gap-0.5" data-testid="model-preparation">
        <LoadingState
          className="justify-start text-xs"
          label={t(gpu ? "safety.modelLoadingOnGPU" : "safety.modelCompiling")}
        />
        <p className="pl-5.5 text-xs text-muted-foreground">
          {preparation.fallback === "local_model"
            ? t("safety.modelCompilingLocalFallback")
            : preparation.fallback === "regex"
              ? t("safety.modelCompilingRegexFallback")
              : t("safety.modelCompilingWait")}
        </p>
      </div>
    );
  }
  if (preparation.state === "ready") {
    return (
      <FormMessage data-testid="model-preparation" tone="success">
        {t(gpu ? "safety.modelReadyOnGPU" : "safety.modelReadyOnMac")}
      </FormMessage>
    );
  }
  return (
    <FormMessage
      asChild
      className="flex flex-wrap items-center justify-between gap-2"
      data-testid="model-preparation"
      tone="error"
    >
      <div>
        <span>
          {preparation.fallback === "local_model"
            ? t(
                gpu
                  ? "safety.modelLoadFailedOnGPULocalFallback"
                  : "safety.modelPrepareFailedLocalFallback",
              )
            : preparation.fallback === "regex"
              ? t(
                  gpu
                    ? "safety.modelLoadFailedOnGPURegexFallback"
                    : "safety.modelPrepareFailedRegexFallback",
                )
              : t(
                  gpu
                    ? "safety.modelLoadFailedOnGPUBlocked"
                    : "safety.modelPrepareFailedBlocked",
                )}
        </span>
        <Button
          disabled={retrying}
          onClick={onRetry}
          size="sm"
          type="button"
          variant="outline"
        >
          {t("safety.retryPrepare")}
        </Button>
      </div>
    </FormMessage>
  );
}

interface ModelActionDialogProps {
  action: PendingModelAction;
  installation: PrivacyModelInstallation;
  /** Variant and release, which tell apart installs that share a name. */
  summary: string;
  onCancel: () => void;
  onConfirm: () => void;
}

function ModelActionDialog({
  action,
  installation,
  summary,
  onCancel,
  onConfirm,
}: ModelActionDialogProps) {
  const t = useT();
  const activating = action.kind === "activate";
  const downloading = installation.status === "downloading";
  const local = installation.source === "local";
  const heavy = isResourceHeavyVariant(installation);
  const title = activating
    ? t("safety.confirmUse")
    : downloading
      ? local
        ? t("safety.cancelImport")
        : t("safety.cancelDownload")
      : t("safety.deleteModel");
  const confirmLabel = activating
    ? t("safety.confirmForPolicy")
    : downloading
      ? local
        ? t("safety.confirmCancelImport")
        : t("safety.confirmCancelDownload")
      : t("safety.confirmDelete");
  const transferAction = local
    ? t("safety.importAction")
    : t("safety.downloadAction");

  const description = (
    <>
      <p>
        {activating
          ? t("safety.useBody", {
              name: installation.name,
              variant: summary,
            })
          : downloading
            ? t("safety.stopBody", {
                name: installation.name,
                action: transferAction,
              })
            : t("safety.deleteBody", {
                name: installation.name,
                variant: summary,
                action: transferAction,
              })}
      </p>
      {activating ? (
        <>
          <dl className="grid grid-cols-2 gap-2.5">
            <div className="rounded-lg bg-muted p-3">
              <dt className="text-sm text-muted-foreground">
                {t("safety.diskUsage")}
              </dt>
              <dd className="mt-1 text-sm font-medium">
                {formatBytes(installation.bytes_total)}
              </dd>
            </div>
            <div className="rounded-lg bg-muted p-3">
              <dt className="text-sm text-muted-foreground">
                {t("safety.estimatedRam")}
              </dt>
              <dd className="mt-1 text-sm font-medium">
                {formatBytes(installation.estimated_ram_bytes)}
              </dd>
            </div>
          </dl>
          <FormMessage tone={heavy ? "warning" : "notice"}>
            {heavy ? t("safety.heavyConfirm") : t("safety.normalConfirm")}
          </FormMessage>
          {enableHint(installation.variant_id) !== null ? (
            <FormMessage tone="notice">
              {enableHint(installation.variant_id)}
            </FormMessage>
          ) : null}
        </>
      ) : null}
    </>
  );
  return (
    <ConfirmDialog
      cancelLabel={t("safety.back")}
      confirmLabel={confirmLabel}
      description={description}
      destructive={!activating}
      onCancel={onCancel}
      onConfirm={onConfirm}
      open
      title={title}
    />
  );
}

function InstalledModelPicker({
  installations,
  summary,
  currentID,
  saving,
  error,
  onClose,
  onConfirm,
  onManage,
}: {
  installations: PrivacyModelInstallation[];
  /** Variant and release, which tell apart installs that share a name. */
  summary: (installation: PrivacyModelInstallation) => string;
  currentID: string | null;
  saving: boolean;
  error: string | null;
  onClose: () => void;
  onConfirm: (installation: PrivacyModelInstallation) => void;
  onManage: () => void;
}) {
  const t = useT();
  const [selection, setSelection] = useState(currentID ?? "");
  const ready = installations.filter((item) => item.status === "ready");
  const selected = ready.find((item) => item.id === selection);
  const heavy = selected !== undefined && isResourceHeavyVariant(selected);

  return (
    <Dialog open onOpenChange={(open) => !open && !saving && onClose()}>
      <DialogContent
        className="flex max-h-[calc(100dvh-4rem)] flex-col gap-3 overflow-hidden p-4 sm:max-w-xl"
        showCloseButton={!saving}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          document
            .getElementById("privacy-detector-local-model")
            ?.focus({ preventScroll: true });
        }}
      >
        <DialogHeader className="shrink-0 gap-1 pr-6">
          <DialogTitle>{t("safety.selectInstalledModel")}</DialogTitle>
          <DialogDescription className="text-xs">
            {t("safety.selectInstalledHint")}
          </DialogDescription>
        </DialogHeader>
        <div
          className="min-h-0 flex-1 overflow-y-auto"
          data-testid="installed-model-options"
        >
          {ready.length > 0 ? (
            <RadioGroup
              aria-label={t("safety.selectInstalledModel")}
              className="gap-2 p-1"
              disabled={saving}
              value={selection}
              onValueChange={setSelection}
            >
              {ready.map((item) => (
                <ChoiceCard
                  className="break-words"
                  key={item.id}
                  id={`privacy-model-choice-${item.id}`}
                  label={item.name}
                  disabled={saving}
                  selected={selection === item.id}
                  value={item.id}
                  description={
                    <>
                      <span className="block">
                        {summary(item)}
                        {item.id === currentID
                          ? ` · ${t("safety.currentModel")}`
                          : ""}
                      </span>
                      <span className="block">
                        {t("safety.diskAndRam", {
                          disk: formatBytes(item.bytes_total),
                          ram: formatBytes(item.estimated_ram_bytes),
                        })}
                      </span>
                    </>
                  }
                />
              ))}
            </RadioGroup>
          ) : (
            <EmptyState
              title={t("safety.noReadyModels")}
              description={t("safety.noReadyModelsHint")}
            />
          )}
        </div>
        {selected ? (
          <FormMessage tone={heavy ? "warning" : "notice"}>
            {t(heavy ? "safety.heavyConfirm" : "safety.normalConfirm")}
          </FormMessage>
        ) : null}
        {selected && enableHint(selected.variant_id) !== null ? (
          <FormMessage tone="notice">
            {enableHint(selected.variant_id)}
          </FormMessage>
        ) : null}
        {error ? <FormMessage tone="error">{error}</FormMessage> : null}
        <DialogFooter className="shrink-0 flex-row flex-wrap items-center">
          <Button
            className="mr-auto"
            disabled={saving}
            onClick={onManage}
            variant="ghost"
          >
            {t("safety.goToModels")}
          </Button>
          <Button disabled={saving} onClick={onClose} variant="outline">
            {t("common.cancel")}
          </Button>
          <Button
            disabled={saving || !selected}
            onClick={() => selected && onConfirm(selected)}
          >
            {t(saving ? "common.saving" : "safety.useSelectedModel")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function InstallationResourceDialog({
  pending,
  onCancel,
  onConfirm,
}: {
  pending: PendingInstallation;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const t = useT();
  const local = pending.key === "local";
  return (
    <ConfirmDialog
      cancelLabel={t("safety.back")}
      confirmLabel={t("safety.continueInstall")}
      description={
        <>
          <p>
            {t("safety.heavyResource", {
              name: pending.name,
              variant: variantName(pending.variant.id, pending.variant.name),
            })}
          </p>
          <dl className="grid grid-cols-2 gap-2.5">
            <div className="rounded-lg bg-muted p-3">
              <dt className="text-sm text-muted-foreground">
                {local ? t("safety.importSize") : t("safety.downloadSize")}
              </dt>
              <dd className="mt-1 text-sm font-medium">
                {formatBytes(pending.variant.bytes_total)}
              </dd>
            </div>
            <div className="rounded-lg bg-muted p-3">
              <dt className="text-sm text-muted-foreground">
                {t("safety.estimatedRam")}
              </dt>
              <dd className="mt-1 text-sm font-medium">
                {formatBytes(pending.variant.estimated_ram_bytes)}
              </dd>
            </div>
          </dl>
          <FormMessage tone="warning">{t("safety.slowDevice")}</FormMessage>
        </>
      }
      onCancel={onCancel}
      onConfirm={onConfirm}
      open
      title={t("safety.confirmInstallTitle")}
    />
  );
}

interface StreamingRestoreDemoDialogProps {
  onClose: () => void;
}

function StreamingRestoreDemoDialog({
  onClose,
}: StreamingRestoreDemoDialogProps) {
  const t = useT();
  const [replayKey, setReplayKey] = useState(0);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100dvh-36px)] max-w-[720px] overflow-auto sm:max-w-[720px]">
        <DialogHeader>
          <DialogTitle id="streaming-restore-demo-title">
            {t("safety.demoTitle")}
          </DialogTitle>
          <DialogDescription>
            {t("safety.demoDescriptionLead")}
            <code>stream: true</code>
            {t("safety.demoDescriptionTail")}
          </DialogDescription>
        </DialogHeader>
        <p className="rounded-lg bg-muted px-3 py-2.5 text-sm leading-relaxed text-text-secondary">
          {t("safety.demoFixedNote")}
        </p>
        <div
          aria-label={t("safety.flowTitle")}
          className="grid gap-2.5 rounded-xl border bg-card p-3"
          data-streaming-demo
          data-testid="streaming-restore-demo"
          key={replayKey}
        >
          <div className="grid grid-cols-3 gap-2.5" aria-hidden="true">
            <div className="relative z-2 flex min-h-[58px] flex-col items-center justify-center gap-0.5 rounded-md border border-input bg-card px-2.5 py-2 text-center [&>strong]:text-sm [&>span]:text-xs [&>span]:text-muted-foreground">
              <strong>{t("safety.demoClient")}</strong>
              <span>OpenAI Responses</span>
            </div>
            <div className="relative z-2 flex min-h-[58px] flex-col items-center justify-center gap-0.5 rounded-md border border-primary/40 bg-accent/70 px-2.5 py-2 text-center [&>strong]:text-sm [&>span:last-child]:text-xs [&>span:last-child]:text-muted-foreground">
              <span className="pointer-events-none absolute -inset-1 animate-[streaming-restore-demo-shield_12s_linear_infinite] rounded-md opacity-0" />
              <strong>AstrLink</strong>
              <span>{t("safety.demoGateway")}</span>
            </div>
            <div className="relative z-2 flex min-h-[58px] flex-col items-center justify-center gap-0.5 rounded-md border border-input bg-card px-2.5 py-2 text-center [&>strong]:text-sm [&>span]:text-xs [&>span]:text-muted-foreground">
              <strong>{t("safety.demoUpstream")}</strong>
              <span>{t("safety.demoSse")}</span>
            </div>
          </div>

          <div
            aria-hidden="true"
            className="relative z-1 -order-1 mx-1 h-10"
            data-lane="request"
          >
            <div className="absolute inset-x-[17%] top-1/2 h-0.5 -translate-y-1/2 overflow-hidden rounded-full bg-primary/20">
              <span className="absolute inset-0 animate-[streaming-restore-demo-dots-ltr_4.2s_linear_infinite] border-t-2 border-dashed border-current text-primary opacity-70" />
              <span className="absolute -top-3.5 left-1/2 -translate-x-1/2 text-xs font-medium tracking-[0.02em] whitespace-nowrap text-accent-foreground">
                {t("safety.demoRequest")}
              </span>
            </div>
            <span
              className="pointer-events-none absolute top-1/2 left-[17%] z-3 max-w-[min(168px,42%)] -translate-1/2 animate-[streaming-restore-demo-plain_12s_linear_infinite] overflow-hidden rounded-full border border-primary/35 bg-accent px-[7px] py-1 font-mono text-xs leading-tight font-semibold text-accent-foreground text-ellipsis whitespace-nowrap shadow-sm"
              data-packet="plain"
            >
              alice@example.com
            </span>
            <span
              className="pointer-events-none absolute top-1/2 left-[17%] z-3 max-w-[min(168px,42%)] -translate-1/2 animate-[streaming-restore-demo-redacted_12s_linear_infinite] overflow-hidden rounded-full border border-primary/35 bg-accent px-[7px] py-1 font-mono text-xs leading-tight font-semibold text-accent-foreground text-ellipsis whitespace-nowrap shadow-sm"
              data-packet="redacted"
            >
              &lt;PRIVATE_EMAIL_7f3a91c04d28be56&gt;
            </span>
          </div>

          <div
            aria-hidden="true"
            className="relative z-1 order-0 mx-1 h-10"
            data-lane="response"
          >
            <div className="absolute inset-x-[17%] top-1/2 h-0.5 -translate-y-1/2 overflow-hidden rounded-full bg-success/20">
              <span className="absolute inset-0 animate-[streaming-restore-demo-dots-rtl_4.2s_linear_infinite] border-t-2 border-dashed border-current text-success opacity-70" />
              <span className="absolute -top-3.5 left-1/2 -translate-x-1/2 text-xs font-medium tracking-[0.02em] whitespace-nowrap text-success-foreground">
                {t("safety.demoResponse")}
              </span>
            </div>
            <span
              className="pointer-events-none absolute top-1/2 left-[17%] z-3 max-w-[min(168px,42%)] -translate-1/2 animate-[streaming-restore-demo-chunk-a_12s_linear_infinite] overflow-hidden rounded-full border border-warning/40 bg-warning-wash px-[7px] py-1 font-mono text-xs leading-tight font-semibold text-warning-foreground text-ellipsis whitespace-nowrap shadow-sm"
              data-packet="chunk-a"
            >
              {
                'data: {"type":"response.output_text.delta","item_id":"item_1","content_index":0,"delta":"<PRIVATE_EMAIL_7f3a"}'
              }
            </span>
            <span
              className="pointer-events-none absolute top-1/2 left-[17%] z-3 max-w-[min(168px,42%)] -translate-1/2 animate-[streaming-restore-demo-chunk-b_12s_linear_infinite] overflow-hidden rounded-full border border-warning/40 bg-warning-wash px-[7px] py-1 font-mono text-xs leading-tight font-semibold text-warning-foreground text-ellipsis whitespace-nowrap shadow-sm"
              data-packet="chunk-b"
            >
              {
                'data: {"type":"response.output_text.delta","item_id":"item_1","content_index":0,"delta":"91c04d28be56>"}'
              }
            </span>
            <span
              className="pointer-events-none absolute top-1/2 left-[17%] z-3 max-w-[min(168px,42%)] -translate-1/2 animate-[streaming-restore-demo-restored_12s_linear_infinite] overflow-hidden rounded-full border border-success/40 bg-success-wash px-[7px] py-1 font-mono text-xs leading-tight font-semibold text-success-foreground text-ellipsis whitespace-nowrap shadow-sm"
              data-packet="restored"
            >
              {t("safety.demoBody", { email: "alice@example.com" })}
            </span>
          </div>

          <ol className="mt-1 grid list-none gap-1 p-0 [&>li]:flex [&>li]:items-center [&>li]:gap-[7px] [&>li]:text-xs [&>li]:leading-snug [&>li]:text-text-secondary">
            <li>
              <span className="size-[9px] shrink-0 rounded-full bg-primary" />
              {t("safety.demoStepRedact")}
              <code>&lt;PRIVATE_EMAIL_7f3a91c04d28be56&gt;</code>
            </li>
            <li>
              <span className="size-[9px] shrink-0 rounded-full bg-warning" />
              {t("safety.demoStepSplit")}
            </li>
            <li>
              <span className="size-[9px] shrink-0 rounded-full bg-success" />
              {t("safety.demoStepRestore")}
            </li>
          </ol>
        </div>
        <DialogFooter>
          <Button
            variant="outline"
            onClick={() => setReplayKey((current) => current + 1)}
            type="button"
          >
            {t("safety.replay")}
          </Button>
          <Button autoFocus onClick={onClose} type="button">
            {t("common.close")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function PolicySection({
  title,
  icon: Icon,
  actions,
  description,
  children,
  className,
}: {
  title: string;
  icon: AnimatedIcon;
  className?: string;
  actions?: ReactNode;
  description?: string;
  children: ReactNode;
}) {
  return (
    <Panel
      className={cn(
        "@container flex min-h-0 flex-col @[720px]/privacy:max-h-full",
        className,
      )}
    >
      <PanelHeader
        actions={actions}
        className="shrink-0 flex-wrap gap-2"
        size="sm"
      >
        <div className="flex min-w-0 items-center gap-1">
          <h2 className="flex items-center gap-2 text-sm font-semibold">
            <Icon aria-hidden="true" className="size-4 shrink-0 text-primary" />
            {title}
          </h2>
          {description ? (
            <HelpPopover label={title}>{description}</HelpPopover>
          ) : null}
        </div>
      </PanelHeader>
      <PanelBody className="flex flex-col gap-4 overflow-visible @[720px]/privacy:overflow-y-auto [&>fieldset]:shrink-0 [&>div]:shrink-0">
        {children}
      </PanelBody>
    </Panel>
  );
}

export function SafetyPolicy({
  onDirtyChange,
  onRegexDirtyChange,
  coreSessionKey,
  initialView,
  isReady,
  onGuardLowConfidenceChange,
  onInstallPlaceholderSkill,
}: SafetyPolicyProps) {
  const t = useT();
  const [lowConfidenceDismissed, dismissLowConfidence] =
    useGuardLowConfidenceDismissed();
  const [savedRecord, cacheRecord] =
    useWorkspaceSnapshot<PrivacyPolicyRecord | null>(
      `privacy-policy:${coreSessionKey}`,
      null,
    );
  const [record, setRecord] = useState(savedRecord);
  const policyMutationVersion = useRef(0);
  const [catalog, setCatalog] = useWorkspaceSnapshot<PrivacyCatalogModel[]>(
    `privacy-catalog:${coreSessionKey}`,
    [],
  );
  // Newest release per catalog ID; present only once an update check succeeded.
  const [releases, setReleases] = useWorkspaceSnapshot<
    Record<string, PrivacyCatalogModel>
  >(`privacy-releases:${coreSessionKey}`, {});
  const [installations, setInstallations] = useWorkspaceSnapshot<
    PrivacyModelInstallation[]
  >(`privacy-installations:${coreSessionKey}`, []);
  const [status, setStatus] = useState<SafetyPolicyStatus>(
    record ? "ready" : "blocked",
  );
  // The overview tab exists only once a call in the last year went through the
  // privacy check; null until the first check answers.
  const [overviewAvailable, cacheOverviewAvailable] = useWorkspaceSnapshot<
    boolean | null
  >(`privacy-activity:${coreSessionKey}`, null);
  // The tray offers its statistics link only once today has checked calls, so
  // that request shows the tab before this visit's own check confirms it.
  const overviewRequested = initialView === "overview";
  const showOverview = overviewAvailable === true || overviewRequested;
  const initialWorkspace: WorkspaceView =
    initialView ?? (overviewAvailable ? "overview" : "detection");
  const [workspace, setWorkspace] = useState<WorkspaceView>(initialWorkspace);
  const [statsRange, setStatsRange] = useWorkspaceSnapshot<UsageRangePreset>(
    "privacy-summary-range",
    "7d",
    "desktop",
  );
  const [allowlistQuery, setAllowlistQuery] = useState("");
  const [view, setView] = useState<ModelView>("catalog");
  const [selectedVariants, setSelectedVariants] = useState<
    Record<string, string>
  >({});
  const [customRepoID, setCustomRepoID] = useState("");
  const [customRevision, setCustomRevision] = useState("main");
  const [localPath, setLocalPath] = useState("");
  const [probe, setProbe] = useState<PrivacyModelProbe | null>(null);
  const [probeView, setProbeView] = useState<ProbeView | null>(null);
  const [customMappingOpen, setCustomMappingOpen] = useState(false);
  const [probeVariantID, setProbeVariantID] = useState("");
  const [labelMapping, setLabelMapping] = useState<PrivacyLabelMapping>({});
  const [labelMappingTouched, setLabelMappingTouched] = useState<string[]>([]);
  const [catalogPreparation, setCatalogPreparation] =
    useState<CatalogPreparation | null>(null);
  const [error, setError] = useState<
    string | PrivacyModelOperationError | null
  >(null);
  const [saving, setSaving] = useState(false);
  const [unloadingModel, setUnloadingModel] = useState(false);
  const [operationBusy, setOperationBusy] = useState<string | null>(null);
  const [probing, setProbing] = useState(false);
  const [catalogProbeBusy, setCatalogProbeBusy] = useState<string | null>(null);
  const [dryRunProtocol, setDryRunProtocol] =
    useState<PrivacyDryRunProtocol>("openai.chat");
  const [dryRunSample, setDryRunSample] = useState(defaultDryRunSample);
  const [dryRunBusy, setDryRunBusy] = useState(false);
  const [dryRunError, setDryRunError] = useState<
    string | PrivacyModelOperationError | null
  >(null);
  const [dryRunResult, setDryRunResult] =
    useState<CompletedPrivacyDryRun | null>(null);
  const [minConfidenceDraft, setMinConfidenceDraft] = useState(
    () => record?.policy.min_confidence.toFixed(2) ?? "",
  );
  const [pendingModelAction, setPendingModelAction] =
    useState<PendingModelAction | null>(null);
  const [modelPickerOpen, setModelPickerOpen] = useState(false);
  const [confirmFillBuiltinRules, setConfirmFillBuiltinRules] = useState(false);
  const [pendingReset, setPendingReset] = useState<PolicyReset | null>(null);
  // Custom regex rules and custom kinds are edited as one draft (null while
  // it matches the policy) that only Save writes, so adding or changing a rule
  // never alters live protection by itself. It is kept per Core session, so
  // leaving the page and coming back keeps unsaved edits.
  const [regexDraft, setRegexDraft] = useWorkspaceSnapshot<RegexDraft | null>(
    `privacy-regex-draft:${coreSessionKey}`,
    null,
  );
  const [customKindDialogOpen, setCustomKindDialogOpen] = useState(false);
  const [allowlistDrafts, setAllowlistDrafts] = useState<string[]>(
    () => record?.policy.allowlist_rules.map((rule) => rule.value) ?? [],
  );
  // A new allowlist row is held locally until it has a value, because an empty
  // value would be rejected by the contract.
  const [allowlistPending, setAllowlistPending] = useState(false);
  const [allowlistPendingType, setAllowlistPendingType] =
    useState<PrivacyAllowlistType>(defaultAllowlistRule().type);
  const [fillingBuiltinRules, setFillingBuiltinRules] = useState(false);
  const [pendingInstallation, setPendingInstallation] =
    useState<PendingInstallation | null>(null);
  const [streamingDemoOpen, setStreamingDemoOpen] = useState(false);
  const generationRef = useRef(0);
  const operationRequestRef = useRef(0);
  const probeRequestRef = useRef(0);
  const pollRequestRef = useRef(0);
  const dryRunRequestRef = useRef(0);
  const dryRunResultHeadingRef = useRef<HTMLHeadingElement>(null);
  const dryRunWorkspaceRef = useRef<HTMLDivElement>(null);
  const dryRunInputRef = useRef<HTMLTextAreaElement>(null);
  const persistedMinConfidence = record?.policy.min_confidence;
  const persistedAllowlistRules = record?.policy.allowlist_rules;
  const persistedKindRules = record?.policy.kind_rules;
  // Records and statistics elsewhere name a custom kind by its saved label.
  useMemo(
    () => rememberCustomPrivacyKindLabels(persistedKindRules ?? []),
    [persistedKindRules],
  );
  const savedCustomKinds = customPrivacyKindRules(persistedKindRules ?? []);
  const regexEditor: RegexDraft =
    regexDraft ??
    (record === null
      ? { rules: [], kinds: [] }
      : savedRegexDraft(record.policy));
  const regexDraftDirty =
    record !== null &&
    regexDraft !== null &&
    !regexDraftMatches(regexDraft, record.policy);

  // A regex draft must keep the ETag it was edited against. Advancing the
  // record underneath it could let Save overwrite rules synced in the meantime.
  const policyDraftDirtyRef = useRef(false);
  policyDraftDirtyRef.current =
    record !== null &&
    (regexDraftDirty ||
      minConfidenceDraft !== record.policy.min_confidence.toFixed(2) ||
      JSON.stringify(allowlistDrafts) !==
        JSON.stringify(
          record.policy.allowlist_rules.map((rule) => rule.value),
        ) ||
      allowlistPending);

  const policyDirty = policyDraftDirtyRef.current;
  useEffect(() => {
    onDirtyChange?.(policyDirty);
  }, [onDirtyChange, policyDirty]);
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);
  // This draft is retained by the workspace when Safety is unmounted.
  useEffect(() => {
    onRegexDirtyChange?.(
      regexDraft !== null && (record === null || regexDraftDirty || saving),
    );
  }, [onRegexDirtyChange, record, regexDraft, regexDraftDirty, saving]);

  useEffect(() => {
    setMinConfidenceDraft(
      persistedMinConfidence === undefined
        ? ""
        : persistedMinConfidence.toFixed(2),
    );
  }, [persistedMinConfidence]);

  // A draft that came to match the policy, by an edit or by a save from
  // elsewhere, has nothing left to save. While a save is in flight the record
  // shows the draft optimistically, and a failed save must find it intact.
  useEffect(() => {
    if (saving || regexDraft === null || record === null) return;
    if (regexDraftMatches(regexDraft, record.policy)) setRegexDraft(null);
  }, [record, regexDraft, saving, setRegexDraft]);

  useEffect(() => {
    setAllowlistDrafts(
      persistedAllowlistRules === undefined
        ? []
        : persistedAllowlistRules.map((rule) => rule.value),
    );
    setAllowlistPending(false);
  }, [persistedAllowlistRules]);

  useEffect(() => {
    if (dryRunResult === null) return;
    const heading = dryRunResultHeadingRef.current;
    heading?.focus({ preventScroll: true });
    const workspace = dryRunWorkspaceRef.current;
    const panel = heading?.closest<HTMLElement>('[data-slot="panel"]');
    const resultScroller = panel?.querySelector<HTMLElement>(
      "[data-tab-scroller]",
    );
    if (resultScroller) resultScroller.scrollTop = 0;
    // Stacked panels need to reveal the completed result. Only move their inner
    // scroller; keep the page header and navigation fixed.
    if (workspace && panel && workspace.scrollHeight > workspace.clientHeight) {
      workspace.scrollTop +=
        panel.getBoundingClientRect().top -
        workspace.getBoundingClientRect().top;
    }
  }, [dryRunResult]);

  const loadReleases = async (generation: number, refresh: boolean) => {
    try {
      const next = await getPrivacyModelReleases(refresh);
      if (generationRef.current !== generation) return;
      setReleases(
        Object.fromEntries(next.items.map((model) => [model.id, model])),
      );
    } catch {
      // Update checks are best effort; the pinned catalog stays installable.
    }
  };

  /**
   * Whether any call in the last year went through the privacy check, or null
   * when Core could not say. The rest of the page never waits on a failure.
   */
  const loadOverviewAvailability = async (): Promise<boolean | null> => {
    try {
      const summary = await getPrivacySummary(
        resolveUsageWindow("1y", new Date()),
      );
      return hasPrivacyActivity(summary.totals);
    } catch {
      return null;
    }
  };

  /**
   * Shows or hides the overview tab. `pickDefault` is set only while the page
   * is still loading for the first time, so opening on the overview never
   * pulls the operator away from a tab already on screen.
   */
  const applyOverviewAvailability = (
    available: boolean | null,
    pickDefault: boolean,
  ) => {
    if (available === null) return;
    cacheOverviewAvailable(available);
    setWorkspace((current) => {
      if (!available && current === "overview" && !overviewRequested) {
        return "detection";
      }
      if (available && pickDefault && current === "detection") {
        return "overview";
      }
      return current;
    });
  };

  const connectSyncRefreshKey = useConnectSyncRefreshKey();
  const lastPolicySync = useRef<number | null>(connectSyncRefreshKey);
  const acceptPolicy = useCallback(
    (next: PrivacyPolicyRecord) => {
      if (policyDraftDirtyRef.current) {
        // A retained draft can block the mount read even when the sync key
        // hasn't changed since mounting. Revalidate once the draft clears.
        lastPolicySync.current = null;
        return;
      }
      lastPolicySync.current = connectSyncRefreshKey;
      cacheRecord(next);
      setRecord((current) =>
        JSON.stringify(current) === JSON.stringify(next) ? current : next,
      );
    },
    [cacheRecord, connectSyncRefreshKey],
  );

  // Only the operator's refresh skips Core's release cache.
  const load = async (
    generation: number,
    refreshReleases = false,
    pickDefault = false,
  ) => {
    const version = policyMutationVersion.current;
    void loadReleases(generation, refreshReleases);
    try {
      const [nextRecord, nextCatalog, nextInstallations, available] =
        await Promise.all([
          getPrivacyPolicy(),
          getPrivacyModelCatalog(),
          listPrivacyModelInstallations(),
          loadOverviewAvailability(),
        ]);
      if (generationRef.current !== generation) return;
      if (policyMutationVersion.current === version) {
        acceptPolicy(nextRecord);
      }
      setCatalog(nextCatalog.items);
      setInstallations(nextInstallations.items);
      // Only track explicit choices. A newer release may recommend a
      // different variant from the pinned catalog.
      setSelectedVariants({});
      applyOverviewAvailability(available, pickDefault);
      setStatus("ready");
    } catch (loadError) {
      if (
        generationRef.current !== generation ||
        policyMutationVersion.current !== version
      )
        return;
      setStatus("error");
      setError(privacyModelOperationError(loadError, t("safety.readFailed")));
    }
  };

  useEffect(() => {
    const generation = generationRef.current + 1;
    generationRef.current = generation;
    operationRequestRef.current += 1;
    probeRequestRef.current += 1;
    pollRequestRef.current += 1;
    dryRunRequestRef.current += 1;
    setError(null);
    setSaving(false);
    setUnloadingModel(false);
    setOperationBusy(null);
    setProbing(false);
    setCatalogProbeBusy(null);
    setDryRunBusy(false);
    setDryRunError(null);
    setDryRunResult(null);
    setPendingModelAction(null);
    setModelPickerOpen(false);
    setPendingInstallation(null);
    setStreamingDemoOpen(false);
    setWorkspace(initialWorkspace);
    setAllowlistQuery("");
    setProbe(null);
    setProbeView(null);
    setCustomMappingOpen(false);
    setLabelMapping({});
    setLabelMappingTouched([]);
    setCatalogPreparation(null);

    if (!isReady || coreSessionKey === null) {
      setStatus("blocked");
      setRecord(null);
      setCatalog([]);
      setReleases({});
      setInstallations([]);
      return () => {
        if (generationRef.current === generation) {
          generationRef.current += 1;
        }
      };
    }

    setRecord(savedRecord);
    setStatus(savedRecord ? "ready" : "loading");
    // Without a cached record the tabs are not on screen yet, so the first
    // load may still open the page on the overview.
    void load(generation, false, savedRecord === null && !initialView);

    return () => {
      if (generationRef.current === generation) {
        generationRef.current += 1;
      }
    };
  }, [coreSessionKey, isReady]);

  // A sync changes only the policy. Keep the selected tab, model operations
  // and drafts intact, and defer the read while an edit or save is pending.
  useEffect(() => {
    if (
      lastPolicySync.current === connectSyncRefreshKey ||
      !isReady ||
      !coreSessionKey ||
      status !== "ready" ||
      policyDirty ||
      saving
    )
      return;
    const version = ++policyMutationVersion.current;
    let cancelled = false;
    void getPrivacyPolicy().then(
      (next) => {
        if (cancelled || version !== policyMutationVersion.current) return;
        acceptPolicy(next);
      },
      () => {
        // A failed background read leaves the last good policy on screen.
      },
    );
    return () => {
      cancelled = true;
    };
  }, [
    connectSyncRefreshKey,
    coreSessionKey,
    isReady,
    status,
    policyDirty,
    saving,
    acceptPolicy,
  ]);

  const privacyEnabled = record?.policy.enabled ?? false;
  useEffect(() => {
    if (
      !isReady ||
      coreSessionKey === null ||
      !privacyEnabled ||
      overviewAvailable === true
    ) {
      return;
    }
    let cancelled = false;
    const recheck = () => {
      if (document.hidden) return;
      void loadOverviewAvailability().then((available) => {
        // The tab appears beside the one in use; it does not take focus.
        if (!cancelled && available === true) cacheOverviewAvailable(true);
      });
    };
    const timer = window.setInterval(recheck, OVERVIEW_RECHECK_MS);
    document.addEventListener("visibilitychange", recheck);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", recheck);
    };
  }, [coreSessionKey, isReady, privacyEnabled, overviewAvailable]);

  // A tray link can name a tab while this page is already open.
  useEffect(() => {
    if (initialView) setWorkspace(initialView);
  }, [initialView]);

  // Downloads report progress, and Core reports when the policy's
  // accelerated model is ready, only when asked.
  const pollingIDs = useMemo(
    () =>
      installations
        .filter(
          (installation) =>
            installation.status === "downloading" ||
            installation.preparation?.state === "preparing",
        )
        .map((installation) => installation.id)
        .sort(),
    [installations],
  );
  const pollingSignature = pollingIDs.join(",");

  useEffect(() => {
    if (!isReady || coreSessionKey === null || pollingIDs.length === 0) {
      return;
    }
    const generation = generationRef.current;
    const pollRequest = pollRequestRef.current + 1;
    pollRequestRef.current = pollRequest;
    let cancelled = false;
    let timer: number | null = null;
    const stillCurrent = () =>
      !cancelled &&
      generationRef.current === generation &&
      pollRequestRef.current === pollRequest;
    const schedule = () => {
      if (!stillCurrent()) return;
      timer = window.setTimeout(() => {
        void poll();
      }, 900);
    };
    const poll = async () => {
      try {
        const updates = await Promise.all(
          pollingIDs.map((id) => getPrivacyModelInstallation(id)),
        );
        if (!stillCurrent()) return;
        setInstallations((current) =>
          updates.reduce(
            // A poll only merges whole records; anything else (a dropped
            // response, a partial payload) must leave the row untouched rather
            // than clear the download the user is watching.
            (items, update) =>
              update &&
              typeof update.id === "string" &&
              items.some((item) => item.id === update.id)
                ? mergeInstallation(items, update)
                : items,
            current,
          ),
        );
      } catch (pollError) {
        if (!stillCurrent()) return;
        setError(
          privacyModelOperationError(pollError, t("safety.progressFailed")),
        );
      } finally {
        schedule();
      }
    };
    schedule();
    return () => {
      cancelled = true;
      if (timer !== null) window.clearTimeout(timer);
    };
  }, [coreSessionKey, pollingSignature, isReady]);

  const refresh = () => {
    if (
      !isReady ||
      coreSessionKey === null ||
      saving ||
      operationBusy !== null ||
      probing ||
      catalogProbeBusy !== null
    ) {
      return;
    }
    const generation = generationRef.current + 1;
    generationRef.current = generation;
    operationRequestRef.current += 1;
    probeRequestRef.current += 1;
    pollRequestRef.current += 1;
    setStatus("loading");
    setRecord(null);
    setCatalog([]);
    setInstallations([]);
    setError(null);
    setProbe(null);
    setProbeView(null);
    setCustomMappingOpen(false);
    setCatalogPreparation(null);
    setPendingModelAction(null);
    void load(generation, true);
  };

  // Core reports a preparation only for the policy's accelerated model, and
  // starts it as the policy changes, so read that model again after a save.
  const syncPreparation = (
    policy: PrivacyPolicyRecord["policy"],
    generation: number,
  ) => {
    const active = localModelActive(policy) ? policy.local_model_id : null;
    setInstallations((items) =>
      items.map((item) =>
        item.id !== active && item.preparation !== null
          ? { ...item, preparation: null }
          : item,
      ),
    );
    if (active === null) return;
    void (async () => {
      try {
        const update = await getPrivacyModelInstallation(active);
        if (generationRef.current !== generation) return;
        if (!update || typeof update.id !== "string") return;
        setInstallations((items) =>
          items.some((item) => item.id === update.id)
            ? mergeInstallation(items, update)
            : items,
        );
      } catch {
        // The policy saved; the page shows the state on its next load.
      }
    })();
  };

  const patchPolicy = async (
    patch: PrivacyPolicyPatch,
    successNotice = i18n.t("safety.saved"),
  ): Promise<boolean> => {
    if (record === null || saving || status !== "ready") return false;
    const generation = generationRef.current;
    const previous = record;
    policyMutationVersion.current += 1;
    const nextPolicy = { ...record.policy, ...patch };
    // Core keeps the previous detector while an accelerated model gets
    // ready.
    const unloadsModel =
      patchUnloadsLocalModel(record.policy, patch) &&
      !(
        localModelActive(nextPolicy) &&
        installations.some(
          (installation) =>
            installation.id === nextPolicy.local_model_id &&
            isAcceleratedVariantID(installation.variant_id),
        )
      );
    setRecord({
      ...record,
      policy: nextPolicy,
    });
    setSaving(true);
    setUnloadingModel(unloadsModel);
    setError(null);
    setDryRunResult(null);
    setDryRunError(null);

    try {
      const [next] = await Promise.all([
        updatePrivacyPolicy(record.etag, patch),
        unloadsModel
          ? new Promise((resolve) =>
              window.setTimeout(resolve, MODEL_UNLOAD_MIN_VISIBLE_MS),
            )
          : null,
      ]);
      if (generationRef.current !== generation) return false;
      cacheRecord(next);
      setRecord(next);
      syncPreparation(next.policy, generation);
      notify.success(
        unloadsModel && !localModelActive(next.policy)
          ? t("safety.modelClosed")
          : successNotice,
      );
      return true;
    } catch (patchError) {
      if (generationRef.current !== generation) return false;
      let authoritative = previous;
      let reconciled = false;
      try {
        authoritative = await getPrivacyPolicy();
        reconciled = true;
      } catch {
        // Keep the last known-good record when Core cannot be queried.
      }
      if (generationRef.current !== generation) return false;
      if (reconciled) cacheRecord(authoritative);
      setRecord(authoritative);
      const failure = messageOf(patchError, t("safety.saveFailed"));
      setError(
        reconciled
          ? t("safety.saveFailedReread", { failure })
          : t("safety.saveFailedRestore", { failure }),
      );
      return false;
    } finally {
      if (generationRef.current === generation) {
        setSaving(false);
        setUnloadingModel(false);
      }
    }
  };

  const selectedInstallation =
    record?.policy.local_model_id === null ||
    record?.policy.local_model_id === undefined
      ? null
      : (installations.find(
          (installation) => installation.id === record.policy.local_model_id,
        ) ?? null);
  const selectedModelReady = selectedInstallation?.status === "ready";
  const persistedPolicy = record?.policy ?? null;
  const lowConfidenceWarning = useMemo(
    () =>
      lowConfidenceDismissed
        ? null
        : guardLowConfidenceWarning(persistedPolicy, selectedInstallation),
    [lowConfidenceDismissed, persistedPolicy, selectedInstallation],
  );
  useEffect(() => {
    if (status !== "ready" || persistedPolicy === null) return;
    onGuardLowConfidenceChange?.(
      guardLowConfidenceWarning(persistedPolicy, selectedInstallation, {
        requireEnabled: true,
      }),
    );
  }, [
    onGuardLowConfidenceChange,
    persistedPolicy,
    selectedInstallation,
    status,
  ]);
  const activePreparation =
    record !== null && localModelActive(record.policy)
      ? (selectedInstallation?.preparation ?? null)
      : null;
  const retryPreparation = () => {
    const id = record?.policy.local_model_id;
    if (id) void patchPolicy({ local_model_id: id });
  };

  const requestModelActivation = (
    installation: PrivacyModelInstallation,
    patch: PrivacyPolicyPatch,
  ) => {
    setError(null);
    setPendingModelAction({
      kind: "activate",
      installationID: installation.id,
      patch,
    });
  };

  const changeEnabled = (enabled: boolean) => {
    if (
      enabled &&
      record?.policy.detector === "local_model" &&
      !selectedModelReady
    ) {
      setError(t("safety.needModel"));
      setView("installed");
      return;
    }
    if (
      enabled &&
      record?.policy.detector === "local_model" &&
      selectedInstallation !== null
    ) {
      requestModelActivation(selectedInstallation, { enabled });
      return;
    }
    void patchPolicy({ enabled });
  };

  const useRegex = () => {
    void patchPolicy({ detector: "regex", local_model_id: null });
  };

  const changeRegexSource = (source: PrivacyRegexSource) => {
    if (record === null || saving) return;
    if (source === "custom" && record.policy.custom_regex_rules.length === 0) {
      void (async () => {
        setFillingBuiltinRules(true);
        setError(null);
        try {
          const catalog = await getPrivacyRegexBuiltinRules();
          await patchPolicy({
            regex_source: "custom",
            custom_regex_rules: catalog.rules,
          });
        } catch (fillError) {
          setError(messageOf(fillError, t("safety.switchCustomFailed")));
        } finally {
          setFillingBuiltinRules(false);
        }
      })();
      return;
    }
    void patchPolicy({ regex_source: source });
  };

  // Every edit lands in the draft; one that brings it back to the policy
  // clears it.
  const editRegexDraft = (change: (draft: RegexDraft) => RegexDraft) => {
    if (record === null) return;
    const next = change(regexDraft ?? savedRegexDraft(record.policy));
    setRegexDraft(regexDraftMatches(next, record.policy) ? null : next);
  };

  const addCustomRegexRule = () => {
    if (record === null) return;
    if (regexEditor.rules.length >= MAX_PRIVACY_CUSTOM_REGEX_RULES) {
      setError(
        t("safety.tooManyCustom", { max: MAX_PRIVACY_CUSTOM_REGEX_RULES }),
      );
      return;
    }
    editRegexDraft((draft) => ({
      ...draft,
      rules: [...draft.rules, defaultCustomRegexRule()],
    }));
  };

  const removeCustomRegexRule = (index: number) => {
    if (record === null) return;
    if (
      record.policy.regex_source === "custom" &&
      regexEditor.rules.length <= 1
    ) {
      setError(t("safety.needOneCustom"));
      return;
    }
    editRegexDraft((draft) => ({
      ...draft,
      rules: draft.rules.filter((_, position) => position !== index),
    }));
  };

  const changeCustomRegexKind = (index: number, kind: PrivacyRegexRuleKind) => {
    editRegexDraft((draft) => ({
      ...draft,
      rules: draft.rules.map((rule, position) =>
        position === index ? { ...rule, kind } : rule,
      ),
    }));
  };

  const changeCustomRegexPattern = (index: number, pattern: string) => {
    editRegexDraft((draft) => ({
      ...draft,
      rules: draft.rules.map((rule, position) =>
        position === index ? { ...rule, pattern } : rule,
      ),
    }));
  };

  const addCustomKind = (kind: CustomKindDraft) => {
    setCustomKindDialogOpen(false);
    editRegexDraft((draft) => ({ ...draft, kinds: [...draft.kinds, kind] }));
  };

  const renameCustomKind = (kind: CustomPrivacyKind, label: string) => {
    editRegexDraft((draft) => ({
      ...draft,
      kinds: draft.kinds.map((item) =>
        item.kind === kind ? { ...item, label } : item,
      ),
    }));
  };

  // A kind a rule still names stays: removing it would leave the rule
  // detecting values no switch governs, and Core refuses that.
  const removeCustomKind = (kind: CustomPrivacyKind) => {
    const users = regexEditor.rules.filter((rule) => rule.kind === kind);
    if (users.length > 0) {
      const label =
        regexEditor.kinds.find((item) => item.kind === kind)?.label ?? kind;
      setError(
        t("safety.customKindInUse", { name: label, count: users.length }),
      );
      return;
    }
    setError(null);
    editRegexDraft((draft) => ({
      ...draft,
      kinds: draft.kinds.filter((item) => item.kind !== kind),
    }));
  };

  const discardRegexDraft = () => {
    setRegexDraft(null);
    setError(null);
  };

  // Checks the draft the way Core will, so a mistake is named here instead
  // of coming back as a rejected save.
  const regexDraftProblem = (draft: RegexDraft): string | null => {
    const labels = new Set<string>();
    for (const item of draft.kinds) {
      const label = item.label.trim();
      if (!validCustomPrivacyKindLabel(label)) {
        return t("safety.customKindLabelLength", {
          max: MAX_PRIVACY_CUSTOM_KIND_LABEL_CHARS,
        });
      }
      if (labels.has(label.toLowerCase())) {
        return t("safety.customKindNameTaken");
      }
      labels.add(label.toLowerCase());
    }
    if (draft.kinds.length > MAX_PRIVACY_CUSTOM_KINDS) {
      return t("safety.tooManyCustomKinds", { max: MAX_PRIVACY_CUSTOM_KINDS });
    }
    for (const rule of draft.rules) {
      const length = [...rule.pattern].length;
      if (length < 1 || length > MAX_PRIVACY_REGEX_PATTERN_CHARS) {
        return t("safety.regexLength", {
          max: MAX_PRIVACY_REGEX_PATTERN_CHARS,
        });
      }
    }
    return null;
  };

  const saveRegexDraft = async () => {
    if (record === null || regexDraft === null) return;
    const problem = regexDraftProblem(regexDraft);
    if (problem !== null) {
      setError(problem);
      return;
    }
    const saved = savedRegexDraft(record.policy);
    const kinds = regexDraft.kinds.map((item) => ({
      ...item,
      label: item.label.trim(),
    }));
    const patch: PrivacyPolicyPatch = {};
    if (JSON.stringify(regexDraft.rules) !== JSON.stringify(saved.rules)) {
      patch.custom_regex_rules = regexDraft.rules;
    }
    if (JSON.stringify(kinds) !== JSON.stringify(saved.kinds)) {
      // A kind keeps its switches; a new one starts on and notifying.
      patch.kind_rules = [
        ...record.policy.kind_rules.filter(
          (rule) => !isCustomPrivacyKind(rule.kind),
        ),
        ...kinds.map((item) => {
          const current = savedCustomKinds.find(
            (rule) => rule.kind === item.kind,
          );
          return {
            kind: item.kind,
            enabled: current?.enabled ?? true,
            style: "token" as const,
            notify: current?.notify ?? true,
            label: item.label,
          };
        }),
      ];
    }
    if (Object.keys(patch).length === 0) {
      setRegexDraft(null);
      return;
    }
    if (await patchPolicy(patch)) setRegexDraft(null);
  };

  const kindRuleFor = (kind: PolicyPrivacyKind): PrivacyKindRule =>
    record?.policy.kind_rules.find((rule) => rule.kind === kind) ?? {
      kind,
      enabled: false,
      style: "token",
      notify: true,
    };
  const kindRulesWarn = record?.policy.request_action === "warn";
  const kindRulesTitle = t(
    kindRulesWarn ? "safety.perKindWarn" : "safety.perKindRedact",
  );

  const saveKindRule = (
    kind: PolicyPrivacyKind,
    patch: Partial<PrivacyKindRule>,
  ) => {
    if (record === null) return;
    // The whole list is sent because kind_rules is replaced, not merged;
    // custom kinds go along so a switch never drops their declaration.
    const next = [...PRIVACY_KINDS.map(kindRuleFor), ...savedCustomKinds].map(
      (rule) => (rule.kind === kind ? { ...rule, ...patch } : rule),
    );
    void patchPolicy({ kind_rules: next });
  };

  const saveAllowlistRules = (rules: PrivacyAllowlistRule[]) => {
    void patchPolicy({ allowlist_rules: rules });
  };

  const addAllowlistRule = () => {
    if (record === null) return;
    if (record.policy.allowlist_rules.length >= MAX_PRIVACY_ALLOWLIST_RULES) {
      setError(
        t("safety.tooManyAllowlist", { max: MAX_PRIVACY_ALLOWLIST_RULES }),
      );
      return;
    }
    setAllowlistQuery("");
    setAllowlistDrafts((current) => [...current, ""]);
    setAllowlistPending(true);
  };

  const removeAllowlistRule = (index: number) => {
    if (record === null) return;
    if (allowlistPending && index === record.policy.allowlist_rules.length) {
      setAllowlistPending(false);
      setAllowlistDrafts(
        record.policy.allowlist_rules.map((rule) => rule.value),
      );
      return;
    }
    saveAllowlistRules(
      record.policy.allowlist_rules.filter((_, position) => position !== index),
    );
  };

  const changeAllowlistType = (index: number, type: PrivacyAllowlistType) => {
    if (record === null) return;
    if (allowlistPending && index === record.policy.allowlist_rules.length) {
      setAllowlistPendingType(type);
      return;
    }
    saveAllowlistRules(
      record.policy.allowlist_rules.map((rule, position) =>
        position === index ? { ...rule, type } : rule,
      ),
    );
  };

  const commitAllowlistValue = (index: number) => {
    if (record === null) return;
    const rules = record.policy.allowlist_rules;
    const draft = (allowlistDrafts[index] ?? "").trim();
    const isNew = allowlistPending && index === rules.length;
    if (draft.length === 0) {
      if (isNew) return;
      setAllowlistDrafts(rules.map((rule) => rule.value));
      return;
    }
    if ([...draft].length > MAX_PRIVACY_ALLOWLIST_VALUE_CHARS) {
      setError(
        t("safety.allowlistLength", { max: MAX_PRIVACY_ALLOWLIST_VALUE_CHARS }),
      );
      return;
    }
    if (isNew) {
      setAllowlistPending(false);
      saveAllowlistRules([
        ...rules,
        { type: allowlistPendingType, value: draft },
      ]);
      return;
    }
    if (draft === rules[index]?.value) return;
    saveAllowlistRules(
      rules.map((rule, position) =>
        position === index ? { ...rule, value: draft } : rule,
      ),
    );
  };

  const fillBuiltinRules = async () => {
    if (record === null || fillingBuiltinRules) return;
    setConfirmFillBuiltinRules(false);
    setFillingBuiltinRules(true);
    setError(null);
    try {
      const catalog = await getPrivacyRegexBuiltinRules();
      // Filling replaces the whole list, unsaved edits included.
      if (
        await patchPolicy(
          {
            regex_source: "custom",
            custom_regex_rules: catalog.rules,
          },
          t("safety.filledBuiltin"),
        )
      ) {
        setRegexDraft(null);
      }
    } catch (fillError) {
      setError(messageOf(fillError, t("safety.fillBuiltinFailed")));
    } finally {
      setFillingBuiltinRules(false);
    }
  };

  const confirmPendingReset = () => {
    const reset = pendingReset;
    setPendingReset(null);
    if (record === null) return;
    if (reset === "kind_rules") {
      void patchPolicy({
        kind_rules: resetPrivacyKindRules(record.policy.kind_rules),
      });
    } else if (reset === "restore") {
      void patchPolicy({ ...DEFAULT_PRIVACY_RESTORE_SETTINGS });
    } else if (reset === "allowlist") {
      const rules = record.policy.allowlist_rules;
      const missing = missingDefaultPrivacyAllowlistRules(rules);
      if (missing.length === 0) return;
      if (rules.length + missing.length > MAX_PRIVACY_ALLOWLIST_RULES) {
        setError(
          t("safety.tooManyAllowlist", { max: MAX_PRIVACY_ALLOWLIST_RULES }),
        );
        return;
      }
      setAllowlistQuery("");
      void patchPolicy(
        { allowlist_rules: [...rules, ...missing] },
        t("safety.restoredDefaultAllowlist", { count: missing.length }),
      );
    }
  };

  const chooseInstallation = (installation: PrivacyModelInstallation) => {
    if (installation.status !== "ready") {
      setError(t("safety.modelNotReady"));
      return;
    }
    if (
      record?.policy.enabled === true &&
      record.policy.local_model_id !== installation.id
    ) {
      requestModelActivation(installation, {
        detector: "local_model",
        local_model_id: installation.id,
      });
      return;
    }
    void patchPolicy({
      detector: "local_model",
      local_model_id: installation.id,
    });
  };

  const changeAction = (action: string) => {
    if (action === "warn" || action === "block" || action === "redact") {
      void patchPolicy({ request_action: action });
    }
  };

  const commitMinConfidence = () => {
    if (record === null) return;
    const minConfidence = Number(minConfidenceDraft);
    if (
      minConfidenceDraft.trim() === "" ||
      !Number.isFinite(minConfidence) ||
      minConfidence < 0 ||
      minConfidence > 1
    ) {
      setMinConfidenceDraft(record.policy.min_confidence.toFixed(2));
      setError(t("safety.confidenceRange"));
      return;
    }
    setMinConfidenceDraft(minConfidence.toFixed(2));
    if (minConfidence !== record.policy.min_confidence) {
      void patchPolicy({ min_confidence: minConfidence });
    }
  };

  const dryRunSampleBytes = utf8ByteLength(dryRunSample);
  const dryRunSampleOverLimit =
    dryRunSampleBytes > MAX_PRIVACY_DRY_RUN_SAMPLE_BYTES;
  const selectedDryRunPreset =
    dryRunSamplePresets.find((preset) => preset.text === dryRunSample) ?? null;

  const changeDryRunSample = (sample: string) => {
    setDryRunSample(sample);
    setDryRunError(null);
    setDryRunResult(null);
  };

  const locateDryRunSpan = (span: DryRunTextSpan) => {
    const input = dryRunInputRef.current;
    if (!input || input.value !== span.text) return;
    if (dryRunWorkspaceRef.current) dryRunWorkspaceRef.current.scrollTop = 0;
    selectTextareaRange(input, span.start, span.end);
  };

  const runDryRun = async () => {
    if (
      !isReady ||
      coreSessionKey === null ||
      record === null ||
      dryRunBusy ||
      saving ||
      status !== "ready"
    ) {
      return;
    }
    const sample = dryRunSample;
    if (sample.trim() === "") {
      setDryRunError(t("privacy.sampleRequired"));
      return;
    }
    if (utf8ByteLength(sample) > MAX_PRIVACY_DRY_RUN_SAMPLE_BYTES) {
      const message = t("safety.sampleTooLongKib", {
        kib: MAX_PRIVACY_DRY_RUN_SAMPLE_BYTES / 1024,
      });
      setDryRunError(message);
      return;
    }
    if (record.policy.detector === "local_model" && !selectedModelReady) {
      setDryRunError(t("safety.dryRunModelNotReady"));
      return;
    }
    if (record.policy.detector === "local_model" && !record.policy.enabled) {
      setDryRunError(t("safety.dryRunNeedsProtection"));
      return;
    }
    const generation = generationRef.current;
    const request = dryRunRequestRef.current + 1;
    dryRunRequestRef.current = request;
    setDryRunBusy(true);
    setDryRunError(null);
    setError(null);
    try {
      const result = await dryRunPrivacyPolicy({
        protocol: dryRunProtocol,
        sample_text: sample,
        policy: {
          // Enable detection for this preview without changing the live policy.
          enabled: true,
          detector: record.policy.detector,
          local_model_id: record.policy.local_model_id,
          min_confidence: record.policy.min_confidence,
          request_action: record.policy.request_action,
        },
      });
      if (
        generationRef.current !== generation ||
        dryRunRequestRef.current !== request
      ) {
        return;
      }
      setDryRunResult({
        ...result,
        protocol: dryRunProtocol,
        detector: record.policy.detector,
        minConfidence: record.policy.min_confidence,
      });
      setDryRunError(null);
      setWorkspace("dryRun");
    } catch (caught) {
      if (
        generationRef.current !== generation ||
        dryRunRequestRef.current !== request
      ) {
        return;
      }
      setDryRunResult(null);
      setDryRunError(privacyDryRunError(caught));
    } finally {
      if (
        generationRef.current === generation &&
        dryRunRequestRef.current === request
      ) {
        setDryRunBusy(false);
      }
    }
  };

  const performInstallation = async ({
    key,
    variant,
    input,
  }: PendingInstallation) => {
    if (
      !isReady ||
      coreSessionKey === null ||
      operationBusy !== null ||
      !variant.supported
    ) {
      return;
    }
    const generation = generationRef.current;
    const request = operationRequestRef.current + 1;
    operationRequestRef.current = request;
    // The policy keeps its model, so an update must be switched to manually.
    const updating = installations.some(
      (installation) =>
        installation.source === "catalog" &&
        installation.repo_id === input.repo_id &&
        installation.variant_id === input.variant_id &&
        installation.revision !== input.revision,
    );
    setOperationBusy(key);
    setError(null);
    try {
      const installation = await installPrivacyModel(input);
      if (
        generationRef.current !== generation ||
        operationRequestRef.current !== request
      ) {
        return;
      }
      setInstallations((current) => mergeInstallation(current, installation));
      setCatalogPreparation(null);
      setCustomMappingOpen(false);
      if (key === "custom" || key === "local") {
        setProbe(null);
        setProbeView(null);
        if (key === "custom" && installation.source === "catalog")
          setView("catalog");
      }
      notify.success(
        key === "local"
          ? t("safety.importStarted")
          : updating
            ? t("safety.updateStarted")
            : t("safety.installStarted"),
      );
    } catch (installError) {
      if (
        generationRef.current !== generation ||
        operationRequestRef.current !== request
      ) {
        return;
      }
      setError(
        privacyModelOperationError(installError, t("safety.installFailed")),
      );
    } finally {
      if (
        generationRef.current === generation &&
        operationRequestRef.current === request
      ) {
        setOperationBusy(null);
      }
    }
  };

  const startInstallation = (
    key: string,
    name: string,
    variant: PrivacyModelVariant,
    input: PrivacyModelInstallInput,
  ) => {
    if (
      !isReady ||
      coreSessionKey === null ||
      operationBusy !== null ||
      pendingInstallation !== null ||
      !variant.supported
    ) {
      return;
    }
    const pending = { key, name, variant, input };
    if (isResourceHeavyVariant(variant)) {
      setPendingInstallation(pending);
      return;
    }
    void performInstallation(pending);
  };

  const prepareCatalogInstallation = async (
    model: PrivacyCatalogModel,
    variant: PrivacyModelVariant,
    configureLabels = false,
  ) => {
    if (
      probing ||
      catalogProbeBusy !== null ||
      operationBusy !== null ||
      !variant.supported
    ) {
      return;
    }
    const generation = generationRef.current;
    const request = probeRequestRef.current + 1;
    probeRequestRef.current = request;
    setCatalogProbeBusy(model.id);
    setCatalogPreparation(null);
    setError(null);
    try {
      const result = await probePrivacyModel({
        repo_id: model.repo_id,
        revision: model.revision,
      });
      if (
        generationRef.current !== generation ||
        probeRequestRef.current !== request
      ) {
        return;
      }
      if (
        result.repo_id !== model.repo_id ||
        result.requested_revision !== model.revision ||
        result.revision !== model.revision
      ) {
        setError(t("safety.probeMismatch"));
        return;
      }
      const probedVariant = result.variants.find(
        (candidate) => candidate.id === variant.id && candidate.supported,
      );
      if (probedVariant === undefined) {
        setError(t("safety.variantIncompatible"));
        return;
      }
      if (!configureLabels && !result.requires_label_mapping) {
        startInstallation(model.id, model.name, probedVariant, {
          repo_id: result.repo_id,
          revision: result.revision,
          variant_id: probedVariant.id,
          label_mapping: initialLabelMapping(result),
        });
        return;
      }
      setCatalogPreparation({
        catalogID: model.id,
        probe: result,
        variant: probedVariant,
        labelMapping: initialLabelMapping(result),
        touchedLabels: [],
      });
      notify.success(t("safety.probeReady"));
    } catch (probeError) {
      if (
        generationRef.current !== generation ||
        probeRequestRef.current !== request
      ) {
        return;
      }
      setError(privacyModelOperationError(probeError, t("safety.probeFailed")));
    } finally {
      if (
        generationRef.current === generation &&
        probeRequestRef.current === request
      ) {
        setCatalogProbeBusy(null);
      }
    }
  };

  const changeDownloadState = async (
    installation: PrivacyModelInstallation,
  ) => {
    if (!isReady || coreSessionKey === null || operationBusy !== null) return;
    const pausing = installation.status === "downloading";
    const generation = generationRef.current;
    const request = ++operationRequestRef.current;
    setOperationBusy(installation.id);
    setError(null);
    try {
      const updated = await (pausing
        ? pausePrivacyModelInstallation(installation.id)
        : resumePrivacyModelInstallation(installation.id));
      if (
        generationRef.current !== generation ||
        operationRequestRef.current !== request
      )
        return;
      // Invalidate progress requests issued before this action completed.
      pollRequestRef.current += 1;
      setInstallations((current) => mergeInstallation(current, updated));
    } catch (actionError) {
      if (
        generationRef.current !== generation ||
        operationRequestRef.current !== request
      )
        return;
      setError(
        privacyModelOperationError(
          actionError,
          t(pausing ? "safety.pauseFailed" : "safety.resumeFailed"),
        ),
      );
    } finally {
      if (
        generationRef.current === generation &&
        operationRequestRef.current === request
      ) {
        setOperationBusy(null);
      }
    }
  };

  const removeInstallation = (installation: PrivacyModelInstallation) => {
    if (operationBusy !== null) return;
    if (record?.policy.local_model_id === installation.id) {
      setError(t("safety.inUseSwitch"));
      return;
    }
    setError(null);
    setPendingModelAction({
      kind: "remove",
      installationID: installation.id,
    });
  };

  const confirmPendingModelAction = () => {
    if (pendingModelAction === null) return;
    const installation = installations.find(
      (item) => item.id === pendingModelAction.installationID,
    );
    if (installation === undefined) {
      setPendingModelAction(null);
      setError(t("safety.statusChanged"));
      return;
    }
    if (pendingModelAction.kind === "activate") {
      if (installation.status !== "ready") {
        setPendingModelAction(null);
        setError(t("safety.modelNotReady"));
        return;
      }
      const patch = pendingModelAction.patch;
      setPendingModelAction(null);
      void patchPolicy(patch);
      return;
    }
    if (record?.policy.local_model_id === installation.id) {
      setPendingModelAction(null);
      setError(t("safety.inUseSwitch"));
      return;
    }
    setPendingModelAction(null);
    void performRemoveInstallation(installation);
  };

  const performRemoveInstallation = async (
    installation: PrivacyModelInstallation,
  ) => {
    const downloading = installation.status === "downloading";
    const generation = generationRef.current;
    const request = operationRequestRef.current + 1;
    operationRequestRef.current = request;
    setOperationBusy(installation.id);
    setError(null);
    try {
      if (downloading) {
        await cancelPrivacyModelInstallation(installation.id);
      } else {
        await deletePrivacyModelInstallation(installation.id);
      }
      if (
        generationRef.current !== generation ||
        operationRequestRef.current !== request
      ) {
        return;
      }
      pollRequestRef.current += 1;
      setInstallations((current) =>
        current.filter((item) => item.id !== installation.id),
      );
      notify.success(
        downloading ? t("safety.downloadCancelled") : t("safety.modelDeleted"),
      );
    } catch (removeError) {
      if (
        generationRef.current !== generation ||
        operationRequestRef.current !== request
      ) {
        return;
      }
      setError(
        privacyModelOperationError(removeError, t("safety.cancelDeleteFailed")),
      );
    } finally {
      if (
        generationRef.current === generation &&
        operationRequestRef.current === request
      ) {
        setOperationBusy(null);
      }
    }
  };

  const resetProbedModel = () => {
    setProbe(null);
    setProbeView(null);
    setCustomMappingOpen(false);
    setProbeVariantID("");
    setLabelMapping({});
    setLabelMappingTouched([]);
  };

  const runProbe = async () => {
    if (probing || catalogProbeBusy !== null || operationBusy !== null) {
      return;
    }
    const requestedRepoID = customRepoID.trim();
    const requestedRevision = customRevision.trim();
    try {
      validatePrivacyModelProbeInput({
        repo_id: requestedRepoID,
        revision: requestedRevision,
      });
    } catch {
      setError(t("safety.modelErrors.source"));
      return;
    }
    const generation = generationRef.current;
    const request = probeRequestRef.current + 1;
    probeRequestRef.current = request;
    setProbing(true);
    resetProbedModel();
    setError(null);
    try {
      const result = await probePrivacyModel({
        repo_id: requestedRepoID,
        revision: requestedRevision,
      });
      if (
        generationRef.current !== generation ||
        probeRequestRef.current !== request
      ) {
        return;
      }
      if (
        result.repo_id !== requestedRepoID ||
        result.requested_revision !== requestedRevision
      ) {
        setError(t("safety.customProbeMismatch"));
        return;
      }
      setProbe(result);
      setProbeView("custom");
      setCustomMappingOpen(result.requires_label_mapping);
      setLabelMapping(initialLabelMapping(result));
      setLabelMappingTouched([]);
      setProbeVariantID(recommendedVariant(result.variants)?.id ?? "");
      notify.success(t("safety.customProbed"));
    } catch (probeError) {
      if (
        generationRef.current !== generation ||
        probeRequestRef.current !== request
      ) {
        return;
      }
      setError(
        privacyModelOperationError(probeError, t("safety.customProbeFailed")),
      );
    } finally {
      if (
        generationRef.current === generation &&
        probeRequestRef.current === request
      ) {
        setProbing(false);
      }
    }
  };

  const runLocalProbe = async () => {
    if (probing || catalogProbeBusy !== null || operationBusy !== null) {
      return;
    }
    let input: ReturnType<typeof validateLocalProbeInput>;
    try {
      input = validateLocalProbeInput({ path: localPath });
    } catch (validationError) {
      setError(
        validationError instanceof Error &&
          validationError.message.includes("not a URI")
          ? t("safety.localNoUri")
          : t("safety.localPathRequired"),
      );
      return;
    }
    const generation = generationRef.current;
    const request = probeRequestRef.current + 1;
    probeRequestRef.current = request;
    setProbing(true);
    resetProbedModel();
    setError(null);
    try {
      const result = await probeLocalPrivacyModel(input);
      if (
        generationRef.current !== generation ||
        probeRequestRef.current !== request
      ) {
        return;
      }
      setProbe(result);
      setProbeView("local");
      setCustomMappingOpen(result.requires_label_mapping);
      setLabelMapping(initialLabelMapping(result));
      setLabelMappingTouched([]);
      setProbeVariantID(recommendedVariant(result.variants)?.id ?? "");
      notify.success(t("safety.localProbed"));
    } catch (probeError) {
      if (
        generationRef.current !== generation ||
        probeRequestRef.current !== request
      ) {
        return;
      }
      setError(
        privacyModelOperationError(probeError, t("safety.localProbeFailed")),
      );
    } finally {
      if (
        generationRef.current === generation &&
        probeRequestRef.current === request
      ) {
        setProbing(false);
      }
    }
  };

  if (status === "blocked") {
    return (
      <div className="gutter-frame flex h-full min-h-0 w-full min-w-0 flex-col">
        <PageHeader
          description={t("safety.pageDescription")}
          title={t("safety.title")}
          titleId="safety-policy-heading"
        />
        <EmptyState
          description={t("safety.readyHint")}
          title={t("safety.waiting")}
        />
      </div>
    );
  }

  const policy = record?.policy ?? null;
  const normalizedAllowlistQuery = allowlistQuery.trim().toLocaleLowerCase();
  const visibleAllowlistRules = [
    ...(policy?.allowlist_rules ?? []),
    ...(allowlistPending ? [{ type: allowlistPendingType, value: "" }] : []),
  ]
    // Keep the persisted index: filtering must never redirect an edit or removal.
    .map((rule, index) => ({ rule, index }))
    .filter(
      ({ rule, index }) =>
        index === policy?.allowlist_rules.length ||
        !normalizedAllowlistQuery ||
        `${allowlistTypeLabel(rule.type)} ${rule.value}`
          .toLocaleLowerCase()
          .includes(normalizedAllowlistQuery),
    );
  const missingAllowlistDefaults =
    policy === null
      ? []
      : missingDefaultPrivacyAllowlistRules(policy.allowlist_rules);
  const restoreDefaults = [
    {
      label: t("safety.restore"),
      on: DEFAULT_PRIVACY_RESTORE_SETTINGS.response_restore,
    },
    {
      label: t("safety.restoreTools"),
      on: DEFAULT_PRIVACY_RESTORE_SETTINGS.restore_tool_arguments,
    },
    {
      label: t("safety.injectNotice"),
      on: DEFAULT_PRIVACY_RESTORE_SETTINGS.placeholder_notice,
    },
    {
      label: t("safety.skipToolDeclarations"),
      on: DEFAULT_PRIVACY_RESTORE_SETTINGS.skip_tool_declarations,
    },
    {
      label: t("safety.skipAdditionalTools"),
      on: !DEFAULT_PRIVACY_RESTORE_SETTINGS.inspect_additional_tools,
    },
  ];
  const cannotEnableLocalModel =
    policy?.enabled === false &&
    policy.detector === "local_model" &&
    !selectedModelReady;
  const completedInstallations = installations.filter(
    (installation) =>
      installation.status === "ready" || installation.installed_at !== null,
  );
  const readyCount = installations.filter(
    (installation) => installation.status === "ready",
  ).length;
  const probeVariant =
    probe?.variants.find(
      (variant) => variant.id === probeVariantID && variant.supported,
    ) ?? null;
  // A system offers one kind of accelerated variant, so one hint covers them.
  const importHint =
    probe?.variants
      .filter((variant) => variant.supported)
      .map((variant) => enableHint(variant.id))
      .find((hint) => hint !== null) ?? null;
  const unresolvedCustomLabels =
    probe?.labels.filter(
      (label) =>
        label.suggested_kind === null &&
        !label.suggested_ignore &&
        !labelMappingTouched.includes(label.label),
    ) ?? [];
  const catalogVersions = new Map<string, string>();
  for (const model of [...catalog, ...Object.values(releases)]) {
    if (model.version !== null) {
      catalogVersions.set(`${model.repo_id}\n${model.revision}`, model.version);
    }
  }
  const installationVersion = (installation: PrivacyModelInstallation) =>
    installation.source === "catalog"
      ? (catalogVersions.get(
          `${installation.repo_id}\n${installation.revision}`,
        ) ?? null)
      : null;
  // Installs of one model share a name, so they need their release to tell
  // apart; the short revision stands in when the catalog has no version.
  const installationRelease = (installation: PrivacyModelInstallation) => {
    const version = installationVersion(installation);
    if (version !== null) return `v${version}`;
    const revision = installation.revision.slice(0, 8);
    return installation.name.includes(revision)
      ? null
      : t("safety.shortRevision", { revision });
  };
  const installationSummary = (installation: PrivacyModelInstallation) => {
    const release = installationRelease(installation);
    return release === null
      ? variantName(installation.variant_id, installation.variant_name)
      : `${variantName(installation.variant_id, installation.variant_name)} · ${release}`;
  };
  // The update check reports the newest compatible release, so every other
  // catalog revision of that model is older. Once installed, the newer
  // revision waits for the policy to switch to it.
  const installationUpdate = (installation: PrivacyModelInstallation) => {
    const model = catalog.find(
      (candidate) => candidate.id === installation.catalog_id,
    );
    if (
      installation.source !== "catalog" ||
      model === undefined ||
      releases[model.id] === undefined
    ) {
      return null;
    }
    const latest = latestCatalogModel(model, releases[model.id]);
    const variant = latest.variants.find(
      (candidate) =>
        candidate.id === installation.variant_id && candidate.supported,
    );
    if (
      latest.version === null ||
      latest.repo_id !== installation.repo_id ||
      latest.revision === installation.revision ||
      variant === undefined
    ) {
      return null;
    }
    const downloaded =
      installations.find(
        (candidate) =>
          candidate.repo_id === latest.repo_id &&
          candidate.revision === latest.revision &&
          candidate.variant_id === variant.id,
      ) ?? null;
    return { model: latest, variant, version: latest.version, downloaded };
  };
  const selectedUpdate =
    selectedInstallation === null
      ? null
      : installationUpdate(selectedInstallation);
  // The installed newer revision of the policy's model, ready to switch to.
  const switchTarget =
    selectedUpdate?.downloaded?.status === "ready"
      ? {
          installation: selectedUpdate.downloaded,
          version: selectedUpdate.version,
        }
      : null;
  const catalogPreparationModel =
    catalogPreparation === null
      ? null
      : (catalog.find((model) => model.id === catalogPreparation.catalogID) ??
        null);
  const unresolvedCatalogLabels =
    catalogPreparation?.probe.labels.filter(
      (label) =>
        label.suggested_kind === null &&
        !label.suggested_ignore &&
        !catalogPreparation.touchedLabels.includes(label.label),
    ) ?? [];
  const pendingActionInstallation =
    pendingModelAction === null
      ? null
      : (installations.find(
          (installation) =>
            installation.id === pendingModelAction.installationID,
        ) ?? null);

  const renderInstallationActions = (
    installation: PrivacyModelInstallation,
    activateLabel?: string,
  ) => {
    const selected = policy?.local_model_id === installation.id;
    return (
      <>
        {installation.status === "ready" ? (
          <Button
            disabled={saving || selected}
            onClick={() => chooseInstallation(installation)}
            size="sm"
            type="button"
            variant={selected ? "secondary" : "default"}
          >
            {selected
              ? t("safety.currentModel")
              : (activateLabel ?? t("safety.usedByPolicy"))}
          </Button>
        ) : null}
        {installation.source !== "local" && installation.status !== "ready" ? (
          <Button
            disabled={operationBusy !== null}
            onClick={() => void changeDownloadState(installation)}
            size="sm"
            type="button"
            variant="outline"
          >
            {operationBusy === installation.id
              ? t("common.processing")
              : installation.status === "downloading"
                ? t("safety.pauseDownload")
                : installation.status === "paused"
                  ? t("safety.resumeDownload")
                  : t("safety.retry")}
          </Button>
        ) : null}
        <Button
          disabled={operationBusy !== null || selected}
          onClick={() => void removeInstallation(installation)}
          size="sm"
          type="button"
          variant="destructive"
        >
          {operationBusy === installation.id
            ? t("common.processing")
            : installation.status === "downloading"
              ? t("common.cancel")
              : t("common.delete")}
        </Button>
      </>
    );
  };

  const renderDownload = (installation: PrivacyModelInstallation) => (
    <Panel className="grid gap-2 p-3" key={installation.id} tone="inset">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs font-medium">
          {installationSummary(installation)}
        </span>
        <ModelInstallationStatus installation={installation} />
      </div>
      <ModelInstallationProgress installation={installation} />
      <div className="flex flex-wrap justify-end gap-2">
        {renderInstallationActions(installation)}
      </div>
    </Panel>
  );

  const renderInstallationCard = (installation: PrivacyModelInstallation) => {
    const selected = policy?.local_model_id === installation.id;
    const sourceLabel =
      installation.source === "local"
        ? t("safety.localImport")
        : installation.catalog_source === "official"
          ? t("safety.officialCatalog")
          : installation.catalog_source === "community"
            ? t("safety.communityCatalog")
            : t("safety.customRepo");
    const licenseLabel = installation.license ?? t("safety.licenseUnknown");
    const languageLabel =
      installation.languages.length > 0
        ? installation.languages.join(" / ")
        : t("safety.languageUnknown");
    const release = installationRelease(installation);
    const update = installationUpdate(installation);
    const download =
      update !== null && update.downloaded === null ? update : null;
    const rowSwitch = selected ? switchTarget : null;
    return (
      <Panel
        asChild
        className={cn(
          "flex h-full flex-col",
          selected && "border-primary/40 bg-accent/50 ring-1 ring-primary/10",
        )}
        key={installation.id}
      >
        <article aria-label={installation.name}>
          <div className="grid gap-3 p-4">
            <div className="flex min-w-0 flex-wrap items-start justify-between gap-2.5">
              <div className="min-w-0">
                <strong className="block text-sm font-semibold break-words">
                  {installation.name}
                </strong>
                <span className="mt-1 block text-xs leading-snug text-muted-foreground">
                  {variantName(
                    installation.variant_id,
                    installation.variant_name,
                  )}{" "}
                  · {installation.quantization}
                  {release === null ? null : ` · ${release}`}
                </span>
              </div>
              <ModelInstallationStatus
                installation={installation}
                selected={selected}
              />
            </div>
            <div className="space-y-1 text-xs leading-relaxed text-muted-foreground">
              <p>
                {sourceLabel} · {licenseLabel} · {languageLabel}
              </p>
              <p className="break-all">{installation.repo_id}</p>
            </div>
            {download === null ? null : (
              <StatusBadge tone="pending">
                {t("safety.updateAvailableHint", {
                  version: download.version,
                })}
              </StatusBadge>
            )}
            {rowSwitch === null ? null : (
              <StatusBadge tone="pending">
                {t("safety.updateDownloadedHint", {
                  version: rowSwitch.version,
                })}
              </StatusBadge>
            )}
            {update?.downloaded && update.downloaded.status !== "ready"
              ? renderDownload(update.downloaded)
              : null}
            <ModelInstallationProgress installation={installation} />
            {selected && activePreparation !== null ? (
              <ModelPreparationNotice
                variantID={installation.variant_id}
                preparation={activePreparation}
                retrying={saving}
                onRetry={retryPreparation}
              />
            ) : null}
            {Object.keys(installation.label_mapping).length > 0 ? (
              <details className="rounded-md border bg-muted/40 px-3 py-2 text-xs">
                <summary className="cursor-pointer font-semibold">
                  {t("safety.labelMappingCount", {
                    count: Object.keys(installation.label_mapping).length,
                  })}
                </summary>
                <div className="mt-2 grid gap-1 text-xs text-muted-foreground">
                  {Object.entries(installation.label_mapping).map(
                    ([label, kind]) => (
                      <span key={label}>
                        <code>{label}</code>
                        {" → "}
                        {kind ?? t("safety.ignore")}
                      </span>
                    ),
                  )}
                </div>
              </details>
            ) : null}
          </div>
          <PanelFooter
            actions={
              <>
                {renderInstallationActions(installation)}
                {download === null ? null : (
                  <Button
                    disabled={
                      operationBusy !== null ||
                      catalogProbeBusy !== null ||
                      probing
                    }
                    onClick={() =>
                      void prepareCatalogInstallation(
                        download.model,
                        download.variant,
                      )
                    }
                    size="sm"
                    type="button"
                    variant="outline"
                  >
                    {catalogProbeBusy === download.model.id
                      ? t("common.checking")
                      : t("safety.updateTo", {
                          version: download.version,
                        })}
                  </Button>
                )}
                {rowSwitch === null ? null : (
                  <Button
                    disabled={saving}
                    onClick={() => chooseInstallation(rowSwitch.installation)}
                    size="sm"
                    type="button"
                    variant="outline"
                  >
                    {t("safety.switchTo", {
                      version: rowSwitch.version,
                    })}
                  </Button>
                )}
              </>
            }
          />
        </article>
      </Panel>
    );
  };

  return (
    <div
      className="@container/privacy gutter-frame flex h-full min-h-0 w-full min-w-0 flex-col overflow-hidden"
      data-testid="safety-policy"
    >
      <PageHeader
        variant="compact"
        className="flex-wrap gap-y-2"
        actions={
          <>
            {record !== null && saving && unloadingModel ? (
              <span
                aria-busy="true"
                className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"
                data-testid="privacy-model-unloading"
                role="status"
              >
                <LoaderCircle
                  animateOnHover={false}
                  aria-hidden="true"
                  className="size-3.5 animate-spin motion-reduce:animate-none"
                />
                {t("safety.closingModel")}
              </span>
            ) : record !== null && saving ? (
              <span className="text-xs text-muted-foreground">
                {t("common.saving")}
              </span>
            ) : activePreparation?.state === "preparing" ? (
              <LoadingState
                className="gap-1.5 text-xs text-muted-foreground"
                label={t("safety.preparingModel")}
              />
            ) : null}
            {policy !== null ? (
              <>
                <Label className="inline-flex cursor-pointer items-center gap-2.5 border-r pr-3 text-xs font-medium">
                  <span>{t("safety.enable")}</span>
                  <Switch
                    aria-label={t("safety.enable")}
                    checked={policy.enabled}
                    disabled={saving || cannotEnableLocalModel}
                    id="privacy-enabled"
                    onCheckedChange={changeEnabled}
                    size="sm"
                    title={
                      cannotEnableLocalModel
                        ? t("safety.needReadyModel")
                        : undefined
                    }
                  />
                </Label>
              </>
            ) : null}
            <RawPasswordEntry
              coreSessionKey={coreSessionKey}
              isReady={isReady}
            />
            <Button
              disabled={
                status === "loading" ||
                saving ||
                operationBusy !== null ||
                probing ||
                catalogProbeBusy !== null
              }
              onClick={refresh}
              size="sm"
              variant="outline"
              type="button"
            >
              {status === "loading"
                ? t("common.refreshing")
                : t("common.refresh")}
            </Button>
          </>
        }
        description={t("safety.pageDescription")}
        title={t("safety.title")}
        titleId="safety-policy-heading"
      />

      {error ? (
        <OperationErrorMessage className="mb-2.5" error={error} />
      ) : null}

      {status === "ready" && lowConfidenceWarning !== null ? (
        <FormMessage
          asChild
          className="mb-2.5 flex flex-wrap items-center gap-x-2 gap-y-1.5 py-1.5"
          data-testid="guard-low-confidence-warning"
          tone="warning"
        >
          <div>
            <span className="flex min-w-0 flex-1 items-center gap-1.5">
              <BadgeAlert aria-hidden="true" className="size-3.5 shrink-0" />
              <span className="min-w-0">
                {t("safety.lowConfidenceWarning.message", {
                  current: formatGuardConfidence(
                    lowConfidenceWarning.currentConfidence,
                  ),
                  recommended: formatGuardConfidence(
                    lowConfidenceWarning.recommendedConfidence,
                  ),
                })}
              </span>
            </span>
            <span className="ml-auto flex shrink-0 items-center gap-1">
              <Button
                disabled={saving}
                onClick={() =>
                  void patchPolicy({
                    min_confidence: lowConfidenceWarning.recommendedConfidence,
                  })
                }
                size="xs"
                type="button"
              >
                {t("safety.lowConfidenceWarning.applyRecommended", {
                  recommended: formatGuardConfidence(
                    lowConfidenceWarning.recommendedConfidence,
                  ),
                })}
              </Button>
              <Button
                onClick={dismissLowConfidence}
                size="xs"
                type="button"
                variant="ghost"
              >
                {t("safety.lowConfidenceWarning.dismiss")}
              </Button>
            </span>
          </div>
        </FormMessage>
      ) : null}

      {status === "loading" && record === null ? (
        <div
          className="grid min-w-0 gap-3 rounded-lg border bg-card p-5"
          aria-label={t("safety.loading")}
        >
          <span className="h-4 w-36 animate-pulse rounded bg-muted" />
          <span className="h-20 animate-pulse rounded-lg bg-muted" />
        </div>
      ) : null}

      {status === "error" && record === null ? (
        <EmptyState
          action={
            <Button variant="outline" onClick={refresh} type="button">
              {t("safety.retry")}
            </Button>
          }
          description={t("safety.unavailableHint")}
          title={t("safety.unavailable")}
        />
      ) : null}

      {status === "ready" && policy !== null ? (
        <Tabs
          className="flex min-h-0 min-w-0 flex-1 flex-col gap-3"
          onValueChange={(value) => setWorkspace(value as WorkspaceView)}
          value={workspace}
        >
          <div className="flex min-w-0 shrink-0 items-center justify-between gap-2">
            <TabsList
              aria-label={t("safety.workspace")}
              className="shrink-0"
              scrollable
            >
              {/* Without any checked call there is nothing to chart yet. */}
              {showOverview ? (
                <TabsTrigger value="overview">
                  <ShieldCheck aria-hidden="true" />
                  {t("safety.tabOverview")}
                </TabsTrigger>
              ) : null}
              <TabsTrigger value="detection">
                <ScanLine aria-hidden="true" />
                {t("safety.detectionAndRestore")}
              </TabsTrigger>
              <TabsTrigger value="redaction">
                <SlidersHorizontal aria-hidden="true" />
                {t("safety.redactionRules")}
              </TabsTrigger>
              <TabsTrigger
                aria-label={t("safety.run")}
                onClick={() => setWorkspace("dryRun")}
                value="dryRun"
              >
                <FlaskConical aria-hidden="true" />
                {t("safety.run")}
              </TabsTrigger>
              <TabsTrigger
                onClick={() => setWorkspace("models")}
                value="models"
              >
                <Boxes aria-hidden="true" />
                {t("safety.tabModels")}
              </TabsTrigger>
            </TabsList>
            {/* The range scopes the whole overview, so it sits above it. */}
            {showOverview && workspace === "overview" ? (
              <UsageRangeSelect
                label={t("privacyStats.range")}
                onChange={setStatsRange}
                preset={statsRange}
              />
            ) : null}
          </div>

          {showOverview ? (
            <TabsContent
              className="min-h-0 min-w-0 flex-1 overflow-y-clip"
              forceMount
              hidden={workspace !== "overview"}
              value="overview"
            >
              <PrivacyOverview
                active={workspace === "overview"}
                coreSessionKey={coreSessionKey}
                enabled={policy.enabled}
                isReady={isReady}
                preset={statsRange}
              />
            </TabsContent>
          ) : null}

          <TabsContent
            className="min-h-0 min-w-0 flex-1 overflow-y-clip"
            forceMount
            hidden={workspace !== "detection"}
            value="detection"
          >
            <SplitWorkspace className="gutter-scroller auto-rows-max items-start @[720px]:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
              <PolicySection
                title={t("safety.detector")}
                description={t("safety.description")}
                icon={ScanLine}
                actions={
                  !selectedModelReady ? (
                    <Button
                      className="h-auto gap-1 px-0 py-0 text-xs font-medium"
                      onClick={() => {
                        setWorkspace("models");
                        setView(
                          completedInstallations.length > 0
                            ? "installed"
                            : "catalog",
                        );
                      }}
                      size="sm"
                      type="button"
                      variant="link"
                    >
                      {t("safety.goToModels")}
                      <ArrowUpRight aria-hidden="true" className="size-3.5" />
                    </Button>
                  ) : null
                }
              >
                <fieldset className="min-w-0 border-0 p-0" disabled={saving}>
                  <legend className="sr-only">{t("safety.detector")}</legend>
                  <RadioGroup
                    className="grid min-w-0 grid-cols-2 gap-2"
                    disabled={saving}
                    onValueChange={(value) => {
                      if (value === "regex") {
                        useRegex();
                      }
                    }}
                    value={policy.detector}
                  >
                    <ChoiceCard
                      className="items-center"
                      id="privacy-detector-regex"
                      label="Regex"
                      description={t("safety.regexAlways")}
                      selected={policy.detector === "regex"}
                      disabled={saving}
                      value="regex"
                    />
                    <ChoiceCard
                      className="items-center"
                      id="privacy-detector-local-model"
                      aria-haspopup="dialog"
                      aria-expanded={modelPickerOpen}
                      onClick={() => {
                        setError(null);
                        setModelPickerOpen(true);
                      }}
                      label={t("safety.localModels")}
                      description={
                        selectedInstallation === null
                          ? t("safety.chooseInstalled")
                          : `${selectedInstallation.name} · ${installationSummary(selectedInstallation)}`
                      }
                      selected={policy.detector === "local_model"}
                      disabled={saving}
                      value="local_model"
                    />
                  </RadioGroup>
                  {activePreparation === null ? null : (
                    <div className="mt-2">
                      <ModelPreparationNotice
                        variantID={selectedInstallation?.variant_id ?? ""}
                        preparation={activePreparation}
                        retrying={saving}
                        onRetry={retryPreparation}
                      />
                    </div>
                  )}
                </fieldset>

                {policy.detector === "regex" ? (
                  <fieldset
                    className="min-w-0 border-0 p-0"
                    disabled={saving || fillingBuiltinRules}
                  >
                    <legend className="mb-2 px-0 text-xs font-medium text-text-secondary">
                      {t("safety.regexSource")}
                    </legend>
                    <RadioGroup
                      className="grid min-w-0 grid-cols-2 gap-2"
                      disabled={saving || fillingBuiltinRules}
                      onValueChange={(value) => {
                        if (value === "builtin" || value === "custom") {
                          changeRegexSource(value);
                        }
                      }}
                      value={policy.regex_source}
                    >
                      <ChoiceCard
                        className="items-center"
                        id="privacy-regex-source-builtin"
                        label={t("safety.builtinRules")}
                        description={t("safety.builtinFixed")}
                        selected={policy.regex_source === "builtin"}
                        disabled={saving || fillingBuiltinRules}
                        value="builtin"
                      />
                      <ChoiceCard
                        className="items-center"
                        id="privacy-regex-source-custom"
                        label={t("safety.customRules")}
                        description={t("safety.customListOnly")}
                        selected={policy.regex_source === "custom"}
                        disabled={saving || fillingBuiltinRules}
                        value="custom"
                      />
                    </RadioGroup>

                    {policy.regex_source === "builtin" ? (
                      <div className="mt-3">
                        <HelpDisclosure title={t("safety.ruleCoverage")} open>
                          <p className="text-xs leading-relaxed">
                            {t("safety.builtinCoverage", {
                              kinds: regexKindOptions()
                                .map((option) => option.label)
                                .join(t("safety.listJoin")),
                            })}
                          </p>
                          <p>{t("safety.builtinHint")}</p>
                        </HelpDisclosure>
                      </div>
                    ) : (
                      <div className="mt-3 grid min-w-0 gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <Button
                            disabled={saving || fillingBuiltinRules}
                            onClick={addCustomRegexRule}
                            size="sm"
                            type="button"
                            variant="outline"
                          >
                            {t("safety.addRule")}
                          </Button>
                          <Button
                            disabled={
                              saving ||
                              fillingBuiltinRules ||
                              regexEditor.kinds.length >=
                                MAX_PRIVACY_CUSTOM_KINDS
                            }
                            onClick={() => setCustomKindDialogOpen(true)}
                            size="sm"
                            type="button"
                            variant="outline"
                          >
                            {t("safety.addCustomKind")}
                          </Button>
                          <Button
                            disabled={saving || fillingBuiltinRules}
                            onClick={() => {
                              if (regexEditor.rules.length > 0) {
                                setConfirmFillBuiltinRules(true);
                              } else {
                                void fillBuiltinRules();
                              }
                            }}
                            size="sm"
                            type="button"
                            variant="outline"
                          >
                            {t("safety.fillBuiltin")}
                          </Button>
                          <span className="text-sm text-muted-foreground">
                            {regexEditor.rules.length}/
                            {MAX_PRIVACY_CUSTOM_REGEX_RULES}
                          </span>
                          {regexDraftDirty ? (
                            <span className="ml-auto flex items-center gap-2">
                              <Button
                                disabled={saving || fillingBuiltinRules}
                                onClick={discardRegexDraft}
                                size="sm"
                                type="button"
                                variant="ghost"
                              >
                                {t("safety.discardChanges")}
                              </Button>
                              <Button
                                disabled={saving || fillingBuiltinRules}
                                onClick={() => void saveRegexDraft()}
                                size="sm"
                                type="button"
                              >
                                {t("common.save")}
                              </Button>
                            </span>
                          ) : null}
                        </div>
                        {regexEditor.kinds.length > 0 ? (
                          <ul
                            aria-label={t("safety.customKinds")}
                            className="grid min-w-0 gap-2"
                          >
                            {regexEditor.kinds.map((item, index) => {
                              const saved = savedCustomKinds.some(
                                (rule) => rule.kind === item.kind,
                              );
                              return (
                                <li
                                  className="grid min-w-0 gap-2 rounded-md border bg-card p-2.5 @[400px]:grid-cols-[minmax(0,1fr)_auto] @[400px]:items-center"
                                  key={item.kind}
                                >
                                  <span className="grid min-w-0 gap-1">
                                    <Input
                                      aria-label={t("safety.customKindName", {
                                        index: index + 1,
                                      })}
                                      className="h-9 min-w-0 text-sm md:text-sm"
                                      disabled={saving || fillingBuiltinRules}
                                      maxLength={
                                        MAX_PRIVACY_CUSTOM_KIND_LABEL_CHARS
                                      }
                                      onChange={(event) =>
                                        renameCustomKind(
                                          item.kind,
                                          event.currentTarget.value,
                                        )
                                      }
                                      onKeyDown={(event) => {
                                        if (event.key === "Enter") {
                                          event.preventDefault();
                                          void saveRegexDraft();
                                        }
                                      }}
                                      value={item.label}
                                    />
                                    <small className="flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
                                      <code
                                        className="truncate font-mono"
                                        title={t("safety.customKindIdFixed")}
                                      >
                                        {customPrivacyKindMarker(item.kind)}
                                      </code>
                                      {saved ? null : (
                                        <Badge
                                          className="shrink-0"
                                          variant="outline"
                                        >
                                          {t("safety.unsaved")}
                                        </Badge>
                                      )}
                                    </small>
                                  </span>
                                  <Button
                                    aria-label={t("safety.removeCustomKind", {
                                      name: item.label || item.kind,
                                    })}
                                    disabled={saving || fillingBuiltinRules}
                                    onClick={() => removeCustomKind(item.kind)}
                                    size="sm"
                                    type="button"
                                    variant="ghost"
                                  >
                                    {t("common.delete")}
                                  </Button>
                                </li>
                              );
                            })}
                          </ul>
                        ) : null}
                        {regexEditor.rules.length === 0 ? (
                          <p className="text-sm text-muted-foreground">
                            {t("safety.noCustomRules")}
                          </p>
                        ) : (
                          <ul className="grid min-w-0 gap-2">
                            {regexEditor.rules.map((rule, index) => (
                              <li
                                className="grid min-w-0 gap-2 rounded-md border bg-card p-2.5 @[400px]:grid-cols-[7rem_minmax(0,1fr)_auto] @[400px]:items-start"
                                key={`regex-rule-${index}`}
                              >
                                <Select
                                  disabled={saving || fillingBuiltinRules}
                                  onValueChange={(value) => {
                                    // Radix reports "" while its options
                                    // change under it; that is no choice.
                                    if (value === "") return;
                                    changeCustomRegexKind(
                                      index,
                                      value as PrivacyRegexRuleKind,
                                    );
                                  }}
                                  value={rule.kind}
                                >
                                  <SelectTrigger
                                    aria-label={t("safety.ruleKind", {
                                      index: index + 1,
                                    })}
                                    className="h-9 w-full px-3 text-sm"
                                    size="sm"
                                    title={
                                      regexEditor.kinds.find(
                                        (item) => item.kind === rule.kind,
                                      )?.label
                                    }
                                  >
                                    <SelectValue />
                                  </SelectTrigger>
                                  <SelectContent>
                                    {regexKindOptions().map((option) => (
                                      <SelectItem
                                        key={option.value}
                                        value={option.value}
                                      >
                                        {option.label}
                                      </SelectItem>
                                    ))}
                                    {regexEditor.kinds.map((item) => (
                                      <SelectItem
                                        key={item.kind}
                                        value={item.kind}
                                      >
                                        {/* A long name ends in an ellipsis
                                            in the narrow trigger. */}
                                        <span className="min-w-0 truncate">
                                          {item.label.trim() || item.kind}
                                        </span>
                                      </SelectItem>
                                    ))}
                                  </SelectContent>
                                </Select>
                                <Input
                                  aria-label={t("safety.rulePattern", {
                                    index: index + 1,
                                  })}
                                  className="h-9 min-w-0 font-mono text-sm md:text-sm"
                                  disabled={saving || fillingBuiltinRules}
                                  onChange={(event) =>
                                    changeCustomRegexPattern(
                                      index,
                                      event.currentTarget.value,
                                    )
                                  }
                                  onKeyDown={(event) => {
                                    if (event.key === "Enter") {
                                      event.preventDefault();
                                      void saveRegexDraft();
                                    }
                                  }}
                                  placeholder={t("safety.re2Hint")}
                                  value={rule.pattern}
                                />
                                <Button
                                  disabled={saving || fillingBuiltinRules}
                                  onClick={() => removeCustomRegexRule(index)}
                                  size="sm"
                                  type="button"
                                  variant="ghost"
                                >
                                  {t("common.delete")}
                                </Button>
                              </li>
                            ))}
                          </ul>
                        )}
                      </div>
                    )}
                  </fieldset>
                ) : null}

                <div className="border-t pt-3">
                  <Field
                    hint={
                      policy.request_action === "warn"
                        ? t("safety.warnNotifyHint")
                        : undefined
                    }
                    htmlFor="privacy-request-action"
                    label={t("safety.requestAction")}
                  >
                    <Select
                      disabled={saving}
                      onValueChange={changeAction}
                      value={policy.request_action}
                    >
                      <SelectTrigger
                        aria-label={t("safety.requestAction")}
                        className="h-9 w-full px-3 text-sm"
                        id="privacy-request-action"
                        size="sm"
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {policy.request_action === "allow" ? (
                          <SelectItem disabled value="allow">
                            {t("safety.allowCompat")}
                          </SelectItem>
                        ) : null}
                        <SelectItem value="redact">
                          {actionLabel("redact")}
                        </SelectItem>
                        <SelectItem value="block">
                          {actionLabel("block")}
                        </SelectItem>
                        <SelectItem value="warn">
                          {actionLabel("warn")}
                        </SelectItem>
                      </SelectContent>
                    </Select>
                  </Field>
                </div>

                <div className="border-t pt-3">
                  <HelpDisclosure title={t("safety.advancedDetection")} open>
                    <Field
                      htmlFor="privacy-min-confidence"
                      label={t("safety.minConfidence")}
                      hint={t("safety.minConfidenceHint")}
                    >
                      <Input
                        aria-label={t("safety.minConfidence")}
                        className="h-9 w-28 px-3 text-sm md:text-sm"
                        disabled={saving}
                        id="privacy-min-confidence"
                        max="1"
                        min="0"
                        onBlur={commitMinConfidence}
                        onChange={(event) =>
                          setMinConfidenceDraft(event.currentTarget.value)
                        }
                        onKeyDown={(event) => {
                          if (event.key === "Enter") {
                            event.currentTarget.blur();
                          } else if (event.key === "Escape") {
                            event.preventDefault();
                            setMinConfidenceDraft(
                              policy.min_confidence.toFixed(2),
                            );
                          }
                        }}
                        step="0.01"
                        type="number"
                        value={minConfidenceDraft}
                      />
                    </Field>
                  </HelpDisclosure>
                </div>
              </PolicySection>

              <PolicySection
                title={t("safety.requestAndResponse")}
                icon={RotateCcw}
                actions={
                  <>
                    <Button
                      className="h-auto w-fit gap-1 px-0 py-0 text-xs font-medium"
                      onClick={() => setStreamingDemoOpen(true)}
                      size="sm"
                      type="button"
                      variant="link"
                    >
                      {t("safety.viewStreamingDemo")}
                      <ArrowUpRight aria-hidden="true" className="size-3.5" />
                    </Button>
                    <IconButton
                      className="text-muted-foreground"
                      disabled={
                        saving || privacyRestoreSettingsAreDefault(policy)
                      }
                      label={t("safety.resetSection")}
                      onClick={() => setPendingReset("restore")}
                      size="icon-xs"
                      type="button"
                    >
                      <RotateCcw aria-hidden="true" />
                    </IconButton>
                  </>
                }
              >
                <fieldset className="min-w-0 border-0 p-0" disabled={saving}>
                  <legend className="sr-only">
                    {t("safety.restoreScope")}
                  </legend>
                  <div className="grid min-w-0 divide-y">
                    <Label className="flex min-w-0 cursor-pointer items-center justify-between gap-3 py-4 font-normal first:pt-0">
                      <span className="flex min-w-0 flex-col gap-1">
                        <strong className="text-sm font-medium">
                          {t("safety.restore")}
                        </strong>
                        <small className="text-xs leading-relaxed text-muted-foreground">
                          {t("safety.responseRestoreDetail")}
                        </small>
                      </span>
                      <Switch
                        aria-label={t("safety.restore")}
                        checked={policy.response_restore}
                        disabled={saving || policy.request_action !== "redact"}
                        id="privacy-response-restore"
                        onCheckedChange={(checked) =>
                          void patchPolicy({
                            response_restore: checked,
                          })
                        }
                        size="sm"
                        title={
                          policy.request_action !== "redact"
                            ? t("safety.restoreHint")
                            : undefined
                        }
                      />
                    </Label>
                    <Label className="flex min-w-0 cursor-pointer items-center justify-between gap-3 py-4 font-normal last:pb-0">
                      <span className="flex min-w-0 flex-col gap-0.5">
                        <strong className="text-sm font-medium leading-snug">
                          {t("safety.restoreTools")}
                        </strong>
                        <small
                          className="text-xs leading-relaxed text-muted-foreground"
                          title={t("safety.restoreToolsDetail")}
                        >
                          {t("safety.restoreToolsShort")}
                          <span className="sr-only">
                            {t("safety.restoreToolsDetail")}
                          </span>
                        </small>
                      </span>
                      <Switch
                        aria-label={t("safety.restoreTools")}
                        checked={policy.restore_tool_arguments}
                        disabled={saving || !policy.response_restore}
                        onCheckedChange={(checked) =>
                          void patchPolicy({
                            restore_tool_arguments: checked,
                          })
                        }
                        size="sm"
                        title={
                          policy.response_restore
                            ? undefined
                            : t("safety.restoreToolsHint")
                        }
                      />
                    </Label>
                    <div className="grid min-w-0 gap-2 py-4 last:pb-0">
                      <Label className="flex min-w-0 cursor-pointer items-center justify-between gap-3 font-normal">
                        <span className="flex min-w-0 flex-col gap-0.5">
                          <strong className="text-sm font-medium leading-snug">
                            {t("safety.injectNotice")}
                          </strong>
                          <small className="text-xs leading-relaxed text-muted-foreground">
                            {t("safety.injectNoticeHint", {
                              style: placeholderStyleLabel("token"),
                            })}
                          </small>
                        </span>
                        <Switch
                          aria-label={t("safety.injectNotice")}
                          checked={policy.placeholder_notice}
                          disabled={saving}
                          onCheckedChange={(checked) =>
                            void patchPolicy({ placeholder_notice: checked })
                          }
                          size="sm"
                        />
                      </Label>
                      {onInstallPlaceholderSkill ? (
                        <div className="flex min-w-0 items-center justify-between gap-3">
                          <small className="text-xs leading-relaxed text-muted-foreground">
                            {t("safety.placeholderSkillHint")}
                          </small>
                          <Button
                            className="shrink-0"
                            onClick={onInstallPlaceholderSkill}
                            size="xs"
                            type="button"
                            variant="outline"
                          >
                            {t("safety.placeholderSkillInstall")}
                          </Button>
                        </div>
                      ) : null}
                    </div>
                  </div>
                </fieldset>
                <div className="grid min-w-0 divide-y border-t">
                  <Label className="flex min-w-0 cursor-pointer items-center justify-between gap-3 py-4 font-normal last:pb-0">
                    <span className="flex min-w-0 flex-col gap-0.5">
                      <strong className="text-sm font-medium leading-snug">
                        {t("safety.skipToolDeclarations")}
                      </strong>
                      <small
                        className="text-xs leading-relaxed text-muted-foreground"
                        title={t("safety.skipToolDeclarationsDetail")}
                      >
                        {t("safety.skipToolDeclarationsShort")}
                        <span className="sr-only">
                          {t("safety.skipToolDeclarationsDetail")}
                        </span>
                      </small>
                    </span>
                    <Switch
                      aria-label={t("safety.skipToolDeclarations")}
                      checked={policy.skip_tool_declarations}
                      disabled={saving}
                      onCheckedChange={(checked) =>
                        void patchPolicy({ skip_tool_declarations: checked })
                      }
                      size="sm"
                    />
                  </Label>
                  <Label className="flex min-w-0 cursor-pointer items-center justify-between gap-3 py-4 font-normal last:pb-0">
                    <span className="flex min-w-0 flex-col gap-0.5">
                      <strong className="text-sm font-medium leading-snug">
                        {t("safety.skipAdditionalTools")}
                      </strong>
                      <small className="text-xs leading-relaxed text-muted-foreground">
                        {t("safety.skipAdditionalToolsHint")}
                      </small>
                    </span>
                    <Switch
                      aria-label={t("safety.skipAdditionalTools")}
                      checked={!policy.inspect_additional_tools}
                      disabled={saving}
                      onCheckedChange={(checked) =>
                        void patchPolicy({ inspect_additional_tools: !checked })
                      }
                      size="sm"
                    />
                  </Label>
                </div>
              </PolicySection>
            </SplitWorkspace>
          </TabsContent>
          <TabsContent
            className="min-h-0 min-w-0 flex-1 overflow-y-clip"
            data-tab-scroller
            forceMount
            hidden={workspace !== "redaction"}
            value="redaction"
          >
            <SplitWorkspace className="gutter-scroller @[720px]:grid-cols-[minmax(0,0.95fr)_minmax(0,1.15fr)]">
              <Panel className="@container flex min-h-0 flex-col">
                <PanelHeader
                  className="shrink-0 items-center px-3 py-2"
                  actions={
                    <>
                      <HelpPopover label={t("safety.placeholderGuide")}>
                        <div className="grid gap-3">
                          <p>
                            {t(
                              kindRulesWarn
                                ? "safety.warnKindsHint"
                                : "safety.redactTypesHint",
                            )}
                          </p>
                          <p className="text-xs leading-relaxed">
                            {t("safety.styleHintLead", {
                              natural: placeholderStyleLabel("natural"),
                              token: placeholderStyleLabel("token"),
                            })}
                            <code className="font-mono">&lt;PRIVATE_…&gt;</code>
                            {t("safety.styleHintTail")}
                          </p>
                          <ul className="grid gap-2">
                            {lockedKindGroups().map(({ kinds, reason }) => (
                              <li key={kinds.join()}>
                                <strong className="font-medium text-foreground">
                                  {kinds
                                    .map(canonicalKindLabel)
                                    .join(t("safety.listJoin"))}
                                  ：
                                </strong>
                                {reason}
                              </li>
                            ))}
                          </ul>
                        </div>
                      </HelpPopover>
                      <Badge variant="secondary">
                        {t("safety.enabledTypes", {
                          count:
                            PRIVACY_KINDS.filter(
                              (kind) => kindRuleFor(kind).enabled,
                            ).length +
                            savedCustomKinds.filter((rule) => rule.enabled)
                              .length,
                          total: PRIVACY_KINDS.length + savedCustomKinds.length,
                        })}
                      </Badge>
                      <IconButton
                        className="text-muted-foreground"
                        disabled={
                          saving ||
                          privacyKindRulesAreDefault(policy.kind_rules)
                        }
                        label={t("safety.resetSection")}
                        onClick={() => setPendingReset("kind_rules")}
                        size="icon-xs"
                        type="button"
                      >
                        <RotateCcw aria-hidden="true" />
                      </IconButton>
                    </>
                  }
                >
                  <h2 className="text-sm font-semibold">{kindRulesTitle}</h2>
                </PanelHeader>
                <fieldset
                  className="flex min-h-0 flex-1 flex-col border-0 px-3"
                  disabled={saving}
                >
                  <legend className="sr-only">{kindRulesTitle}</legend>
                  <ul
                    className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain pr-1"
                    data-tab-scroller
                  >
                    {[
                      ...PRIVACY_KINDS,
                      ...savedCustomKinds.map((rule) => rule.kind),
                    ].map((kind: PolicyPrivacyKind) => {
                      const rule = kindRuleFor(kind);
                      const custom = isCustomPrivacyKind(kind);
                      const styleLocked =
                        !kindRulesWarn &&
                        (custom || PLACEHOLDER_STYLE_LOCKED_KINDS.has(kind));
                      const lockReason = styleLocked
                        ? placeholderStyleLockReason(kind)
                        : undefined;
                      // A custom kind comes only from custom regex rules.
                      const unreachable = custom
                        ? policy.detector !== "regex" ||
                          policy.regex_source !== "custom"
                        : policy.detector === "regex" &&
                          localModelOnlyKinds.has(kind);
                      const kindLabel = custom
                        ? (rule.label ?? kind)
                        : canonicalKindLabel(kind);
                      return (
                        <li
                          className="grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-3 border-b py-2.5"
                          data-testid={`privacy-kind-rule-${kind}`}
                          key={kind}
                        >
                          <span className="flex min-w-0 flex-col gap-1">
                            <strong className="text-sm font-medium leading-snug">
                              {kindLabel}
                            </strong>
                            {unreachable ? (
                              <small className="text-xs text-muted-foreground">
                                {t(
                                  custom
                                    ? "safety.customRulesOnlyShort"
                                    : "safety.localOnlyShort",
                                )}
                              </small>
                            ) : styleLocked ? (
                              <small
                                className="flex items-center gap-1 text-xs text-muted-foreground"
                                title={lockReason}
                              >
                                <LockKeyhole
                                  aria-hidden="true"
                                  className="size-3"
                                />
                                {t("safety.fixedStyle")}
                              </small>
                            ) : null}
                            {lockReason || unreachable ? (
                              <span
                                className="sr-only"
                                id={`privacy-kind-hint-${kind}`}
                              >
                                {unreachable
                                  ? t(
                                      custom
                                        ? "safety.customRulesOnlyKind"
                                        : "safety.localOnlyKind",
                                    )
                                  : null}{" "}
                                {lockReason}
                              </span>
                            ) : null}
                          </span>
                          <span className="flex shrink-0 items-center gap-2">
                            {kindRulesWarn ? (
                              <Select
                                disabled={saving || !rule.enabled}
                                onValueChange={(value) =>
                                  saveKindRule(kind, {
                                    notify: value === "notify",
                                  })
                                }
                                value={rule.notify ? "notify" : "record"}
                              >
                                <SelectTrigger
                                  aria-label={t("safety.notifyFor", {
                                    kind: kindLabel,
                                  })}
                                  aria-describedby={
                                    unreachable
                                      ? `privacy-kind-hint-${kind}`
                                      : undefined
                                  }
                                  className="h-8 w-32 px-2 text-xs @[400px]:w-36"
                                  size="sm"
                                >
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  <SelectItem value="notify">
                                    {t("safety.notifyOn")}
                                  </SelectItem>
                                  <SelectItem value="record">
                                    {t("safety.notifyOff")}
                                  </SelectItem>
                                </SelectContent>
                              </Select>
                            ) : (
                              <Select
                                disabled={
                                  saving || styleLocked || !rule.enabled
                                }
                                onValueChange={(value) =>
                                  saveKindRule(kind, {
                                    style: value as PlaceholderStyle,
                                  })
                                }
                                value={rule.style}
                              >
                                <SelectTrigger
                                  aria-label={t("safety.styleFor", {
                                    kind: kindLabel,
                                  })}
                                  aria-describedby={
                                    lockReason || unreachable
                                      ? `privacy-kind-hint-${kind}`
                                      : undefined
                                  }
                                  className="h-8 w-32 px-2 text-xs @[400px]:w-36"
                                  size="sm"
                                  title={
                                    styleLocked
                                      ? lockReason
                                      : placeholderStyleLabel(rule.style)
                                  }
                                >
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  <SelectItem value="natural">
                                    {placeholderStyleLabel("natural")}
                                  </SelectItem>
                                  <SelectItem value="token">
                                    {placeholderStyleLabel("token")}
                                  </SelectItem>
                                </SelectContent>
                              </Select>
                            )}
                            <Switch
                              aria-label={t(
                                kindRulesWarn
                                  ? "safety.detectKind"
                                  : "safety.redactKind",
                                { kind: kindLabel },
                              )}
                              checked={rule.enabled}
                              disabled={saving}
                              onCheckedChange={(enabled) =>
                                saveKindRule(kind, { enabled })
                              }
                              size="sm"
                            />
                          </span>
                        </li>
                      );
                    })}
                  </ul>
                </fieldset>
              </Panel>
              <Panel className="@container flex min-h-0 flex-col gap-2 p-3">
                <ListToolbar
                  title={t("safety.allowlist")}
                  count={`${policy.allowlist_rules.length} / ${MAX_PRIVACY_ALLOWLIST_RULES}`}
                  query={allowlistQuery}
                  onQueryChange={setAllowlistQuery}
                  searchLabel={t("safety.searchAllowlist")}
                  placeholder={t("safety.searchAllowlist")}
                  clearLabel={t("safety.clearAllowlistSearch")}
                  help={{
                    label: t("safety.allowlistHelp"),
                    content: t("safety.allowlistHint"),
                  }}
                  actions={
                    <>
                      <IconButton
                        className="text-muted-foreground"
                        disabled={
                          saving ||
                          allowlistPending ||
                          missingAllowlistDefaults.length === 0
                        }
                        label={t("safety.restoreDefaultAllowlist")}
                        onClick={() => setPendingReset("allowlist")}
                        type="button"
                      >
                        <RotateCcw aria-hidden="true" />
                      </IconButton>
                      <Button
                        disabled={
                          saving ||
                          allowlistPending ||
                          policy.allowlist_rules.length >=
                            MAX_PRIVACY_ALLOWLIST_RULES
                        }
                        onClick={addAllowlistRule}
                        size="sm"
                        type="button"
                        variant="outline"
                      >
                        <Plus aria-hidden="true" />
                        {t("safety.addAllowlist")}
                      </Button>
                    </>
                  }
                />
                <fieldset
                  className="flex min-h-0 min-w-0 flex-1 flex-col border-0 p-0"
                  disabled={saving}
                >
                  <legend className="sr-only">{t("safety.allowlist")}</legend>
                  {visibleAllowlistRules.length === 0 ? (
                    <EmptyState
                      title={t(
                        normalizedAllowlistQuery
                          ? "safety.noAllowlistMatches"
                          : "safety.allowlistEmpty",
                      )}
                      description={
                        normalizedAllowlistQuery
                          ? t("safety.tryAnotherAllowlistSearch")
                          : undefined
                      }
                    />
                  ) : (
                    <ul
                      className="grid min-h-0 min-w-0 flex-1 content-start gap-2 overflow-y-auto overscroll-contain pr-1"
                      data-tab-scroller
                    >
                      {visibleAllowlistRules.map(({ rule, index }) => (
                        <li
                          className="grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-2 @[340px]:grid-cols-[112px_minmax(0,1fr)_auto] @[440px]:grid-cols-[128px_minmax(0,1fr)_auto]"
                          key={`${rule.type}-${index}`}
                        >
                          <Select
                            disabled={saving}
                            onValueChange={(value) =>
                              changeAllowlistType(
                                index,
                                value as PrivacyAllowlistType,
                              )
                            }
                            value={rule.type}
                          >
                            <SelectTrigger
                              aria-label={t("safety.allowlistKind", {
                                index: index + 1,
                              })}
                              className="h-9 w-full px-2.5 text-xs"
                              size="sm"
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {ALLOWLIST_TYPES.map((type) => (
                                <SelectItem key={type} value={type}>
                                  {allowlistTypeLabel(type)}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                          <Input
                            aria-label={t("safety.allowlistValue", {
                              index: index + 1,
                            })}
                            autoFocus={
                              allowlistPending &&
                              index === policy.allowlist_rules.length
                            }
                            className="col-span-2 row-start-2 h-9 min-w-0 font-mono text-sm md:text-sm @[340px]:col-span-1 @[340px]:row-start-auto"
                            disabled={saving}
                            onBlur={() => commitAllowlistValue(index)}
                            onChange={(event) => {
                              const value = event.currentTarget.value;
                              setAllowlistDrafts((current) => {
                                const next = [...current];
                                next[index] = value;
                                return next;
                              });
                            }}
                            onKeyDown={(event) => {
                              if (event.key === "Enter") {
                                event.currentTarget.blur();
                              } else if (event.key === "Escape") {
                                event.preventDefault();
                                setAllowlistDrafts(
                                  policy.allowlist_rules.map(
                                    (item) => item.value,
                                  ),
                                );
                                setAllowlistPending(false);
                              }
                            }}
                            placeholder={allowlistTypePlaceholders[rule.type]}
                            value={allowlistDrafts[index] ?? rule.value}
                          />
                          <Button
                            disabled={saving}
                            onClick={() => removeAllowlistRule(index)}
                            size="sm"
                            type="button"
                            variant="ghost"
                          >
                            {t("safety.remove")}
                          </Button>
                        </li>
                      ))}
                    </ul>
                  )}
                </fieldset>
              </Panel>
            </SplitWorkspace>
          </TabsContent>

          <TabsContent
            className="min-h-0 min-w-0 flex-1 overflow-y-clip"
            forceMount
            hidden={workspace !== "dryRun"}
            onKeyDown={(event) => {
              if (
                (event.metaKey || event.ctrlKey) &&
                event.key === "Enter" &&
                !event.nativeEvent.isComposing
              ) {
                event.preventDefault();
                void runDryRun();
              }
            }}
            value="dryRun"
          >
            <SplitWorkspace
              className="gutter-scroller"
              ref={dryRunWorkspaceRef}
            >
              <Panel
                className="flex min-h-0 flex-col"
                data-testid="dry-run-input-panel"
              >
                <PanelHeader
                  className="shrink-0 flex-wrap items-center gap-2 px-3 py-2"
                  actions={
                    <Select
                      disabled={dryRunBusy}
                      onValueChange={(id) => {
                        const preset = dryRunSamplePresets.find(
                          (item) => item.id === id,
                        );
                        if (preset) changeDryRunSample(preset.text);
                      }}
                      value={selectedDryRunPreset?.id ?? "custom"}
                    >
                      <SelectTrigger
                        aria-label={t("safety.loadSample")}
                        className="w-auto min-w-36 text-xs"
                        size="sm"
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem disabled value="custom">
                          {t("safety.customInput")}
                        </SelectItem>
                        {dryRunSamplePresets.map((preset) => (
                          <SelectItem key={preset.id} value={preset.id}>
                            {dryRunSampleLabel(preset.id)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  }
                >
                  <div className="flex items-center gap-1 whitespace-nowrap">
                    <Label
                      htmlFor="privacy-dry-run-sample"
                      className="text-sm font-semibold"
                    >
                      {t("safety.sampleTextShort")}
                    </Label>
                    <HelpPopover label={t("safety.testHelp")}>
                      <div className="grid gap-2">
                        <p>{t("safety.dryRunHint")}</p>
                        <p>{t("safety.testShortcut")}</p>
                        <p>
                          {t("safety.sampleCount", {
                            count: dryRunSamplePresets.length,
                          })}
                        </p>
                        <p>
                          {selectedDryRunPreset
                            ? dryRunSampleDescription(selectedDryRunPreset.id)
                            : t("safety.customSample")}
                        </p>
                      </div>
                    </HelpPopover>
                  </div>
                </PanelHeader>
                <Textarea
                  aria-label={t("safety.sampleText")}
                  aria-invalid={dryRunSampleOverLimit}
                  className="h-0 min-h-0 flex-1 resize-none field-sizing-fixed rounded-none border-0 p-3 text-sm leading-relaxed focus-visible:ring-inset"
                  id="privacy-dry-run-sample"
                  ref={dryRunInputRef}
                  disabled={dryRunBusy}
                  onChange={(event) =>
                    changeDryRunSample(event.currentTarget.value)
                  }
                  placeholder={t("safety.inputPlaceholder")}
                  value={dryRunSample}
                />
                <PanelFooter
                  className="gap-2 px-3 py-2"
                  actions={
                    <>
                      <Button
                        disabled={dryRunBusy || !dryRunSample}
                        onClick={() => {
                          changeDryRunSample("");
                          if (dryRunWorkspaceRef.current)
                            dryRunWorkspaceRef.current.scrollTop = 0;
                          dryRunInputRef.current?.focus({
                            preventScroll: true,
                          });
                        }}
                        size="xs"
                        type="button"
                        variant="ghost"
                      >
                        {t("safety.clearSample")}
                      </Button>
                      <Button
                        aria-keyshortcuts="Meta+Enter Control+Enter"
                        title={t("safety.testShortcut")}
                        aria-busy={dryRunBusy}
                        disabled={
                          dryRunBusy ||
                          saving ||
                          dryRunSample.trim() === "" ||
                          dryRunSampleOverLimit ||
                          (policy.detector === "local_model" &&
                            (!selectedModelReady || !policy.enabled))
                        }
                        onClick={() => void runDryRun()}
                        size="sm"
                        type="button"
                      >
                        <FlaskConical aria-hidden="true" />
                        {dryRunBusy
                          ? t("safety.running")
                          : t("safety.startTest")}
                      </Button>
                    </>
                  }
                >
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <Popover>
                      <PopoverTrigger asChild>
                        <Button
                          disabled={dryRunBusy}
                          size="xs"
                          title={
                            dryRunProtocolOptions.find(
                              (option) => option.value === dryRunProtocol,
                            )?.label
                          }
                          type="button"
                          variant="ghost"
                        >
                          <SlidersHorizontal aria-hidden="true" />
                          {t("safety.protocolSettings")}
                        </Button>
                      </PopoverTrigger>
                      <PopoverContent align="start">
                        <Field
                          label={t("safety.protocol")}
                          hint={t("safety.protocolHint")}
                          htmlFor="privacy-dry-run-protocol"
                        >
                          <Select
                            disabled={dryRunBusy}
                            onValueChange={(value) => {
                              setDryRunProtocol(value as PrivacyDryRunProtocol);
                              setDryRunError(null);
                              setDryRunResult(null);
                            }}
                            value={dryRunProtocol}
                          >
                            <SelectTrigger
                              aria-label={t("safety.dryRunProtocol")}
                              className="w-full"
                              id="privacy-dry-run-protocol"
                              size="sm"
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {dryRunProtocolOptions.map((option) => (
                                <SelectItem
                                  key={option.value}
                                  value={option.value}
                                >
                                  {option.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </Field>
                      </PopoverContent>
                    </Popover>
                    <span
                      className={cn(
                        "text-xs tabular-nums text-muted-foreground",
                        dryRunSampleOverLimit && "text-destructive",
                      )}
                      title={t("safety.sampleBytes", {
                        used: dryRunSampleBytes.toLocaleString(),
                        max: MAX_PRIVACY_DRY_RUN_SAMPLE_BYTES.toLocaleString(),
                      })}
                    >
                      {formatBytes(dryRunSampleBytes)} /{" "}
                      {formatBytes(MAX_PRIVACY_DRY_RUN_SAMPLE_BYTES)}
                    </span>
                  </div>
                </PanelFooter>
              </Panel>

              <Panel
                className="flex min-h-0 flex-col"
                data-testid="dry-run-output-panel"
              >
                <PanelHeader
                  className="shrink-0 items-center px-3 py-2"
                  actions={
                    <>
                      <Button
                        className="@[720px]:hidden"
                        onClick={() => {
                          if (dryRunWorkspaceRef.current)
                            dryRunWorkspaceRef.current.scrollTop = 0;
                          dryRunInputRef.current?.focus({
                            preventScroll: true,
                          });
                        }}
                        size="xs"
                        type="button"
                        variant="ghost"
                      >
                        {t("safety.backToInput")}
                      </Button>
                      <Badge variant="secondary">
                        {t("safety.localPreviewOnly")}
                      </Badge>
                    </>
                  }
                >
                  <h2
                    className="text-sm font-semibold outline-none"
                    id="dry-run-result-heading"
                    ref={dryRunResultHeadingRef}
                    tabIndex={-1}
                  >
                    {t("safety.dryRunResult")}
                  </h2>
                </PanelHeader>
                <p aria-live="polite" className="sr-only">
                  {dryRunBusy
                    ? t("safety.running")
                    : dryRunResult
                      ? dryRunLiveSummary(dryRunResult)
                      : ""}
                </p>
                <div
                  className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain p-3"
                  data-tab-scroller
                  data-testid="dry-run-output-scroll"
                >
                  {dryRunError ? (
                    <OperationErrorMessage error={dryRunError} />
                  ) : null}
                  {dryRunBusy ? (
                    <EmptyState
                      className="flex-1 border-0"
                      title={t("safety.running")}
                      description={t("safety.runningHint")}
                    />
                  ) : dryRunResult ? (
                    <PrivacyDryRunResult
                      result={dryRunResult}
                      summary={summarizeDryRunFindings(dryRunResult)}
                      sample={dryRunSample}
                      onLocate={locateDryRunSpan}
                    />
                  ) : dryRunError ? null : (
                    <EmptyState
                      className="flex-1 border-0"
                      title={t(
                        dryRunSampleOverLimit
                          ? "safety.sampleTooLongTitle"
                          : "safety.notYetRun",
                      )}
                      description={t(
                        dryRunSampleOverLimit
                          ? "safety.sampleTooLongHint"
                          : policy.detector === "local_model" &&
                              !selectedModelReady
                            ? "safety.needReadyModelHint"
                            : policy.detector === "local_model" &&
                                !policy.enabled
                              ? "safety.dryRunNeedsProtection"
                              : "safety.testEmptyHint",
                      )}
                    />
                  )}
                </div>
              </Panel>
            </SplitWorkspace>
          </TabsContent>

          <TabsContent
            className="@container/models flex min-h-0 min-w-0 flex-1 flex-col overflow-y-clip"
            forceMount
            hidden={workspace !== "models"}
            value="models"
          >
            <h3 className="sr-only">{t("safety.localPrivacyModels")}</h3>
            <Tabs
              className="flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-y-clip"
              onValueChange={(value) => setView(value as ModelView)}
              value={view}
            >
              <div className="flex min-w-0 shrink-0 items-center gap-2 border-b">
                <TabsList
                  className="min-w-0 flex-1 justify-start"
                  aria-label={t("safety.modelView")}
                  scrollable
                  variant="line"
                >
                  <TabsTrigger
                    onClick={() => setView("catalog")}
                    value="catalog"
                  >
                    {t("safety.builtin")}
                  </TabsTrigger>
                  <TabsTrigger
                    onClick={() => setView("installed")}
                    value="installed"
                  >
                    {t("safety.installedCount", {
                      count: completedInstallations.length,
                    })}
                  </TabsTrigger>
                  <TabsTrigger onClick={() => setView("local")} value="local">
                    {t("safety.localImport")}
                  </TabsTrigger>
                  <TabsTrigger onClick={() => setView("custom")} value="custom">
                    {t("safety.custom")}
                  </TabsTrigger>
                </TabsList>
                <StatusBadge
                  className="shrink-0"
                  tone={readyCount > 0 ? "positive" : "neutral"}
                >
                  {t("safety.readyCount", { count: readyCount })}
                </StatusBadge>
                <HelpPopover label={t("safety.localPrivacyModels")}>
                  {t("safety.modelsStayLocal")}
                </HelpPopover>
              </div>
              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto"
                value="catalog"
              >
                <div className="grid items-stretch gap-3 pb-3 pr-1 @[760px]/models:grid-cols-2">
                  {catalog.map((pinned) => {
                    const model = latestCatalogModel(
                      pinned,
                      releases[pinned.id],
                    );
                    const variant = variantForCatalog(model, selectedVariants);
                    const existing =
                      variant === null
                        ? null
                        : (installations.find(
                            (installation) =>
                              installation.repo_id === model.repo_id &&
                              installation.revision === model.revision &&
                              installation.variant_id === variant.id,
                          ) ?? null);
                    const update =
                      existing === null && variant !== null
                        ? (installations
                            .map(installationUpdate)
                            .find(
                              (candidate) =>
                                candidate?.model.id === model.id &&
                                candidate.variant.id === variant.id,
                            ) ?? null)
                        : null;
                    const otherDownloads = installations.filter(
                      (installation) =>
                        installation.repo_id === model.repo_id &&
                        installation.id !== existing?.id &&
                        installation.status !== "ready" &&
                        installation.installed_at === null,
                    );
                    const cardSwitch =
                      existing !== null &&
                      switchTarget?.installation.id === existing.id
                        ? switchTarget
                        : null;
                    const variantSelectID = `privacy-catalog-variant-${model.id.replace(/[^A-Za-z0-9_-]/g, "-")}`;
                    const variantHint =
                      variant === null ? null : enableHint(variant.id);
                    return (
                      <Panel asChild className="flex flex-col" key={model.id}>
                        <article aria-label={model.name}>
                          <div className="flex flex-1 flex-col gap-3 p-4">
                            <div className="min-w-0">
                              <div className="flex min-w-0 flex-wrap items-center gap-2">
                                <h4 className="min-w-0 text-sm font-semibold leading-snug break-words">
                                  {model.name}
                                </h4>
                                {model.recommended ? (
                                  <Badge variant="accent">
                                    {t("safety.recommendedModel")}
                                  </Badge>
                                ) : null}
                              </div>
                              <div className="mt-2 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                                <span>
                                  {model.source === "official"
                                    ? t("safety.official")
                                    : t("safety.community")}{" "}
                                  · {model.license}
                                  {model.version === null
                                    ? null
                                    : ` · v${model.version}`}
                                </span>
                                {model.languages.map((language) => (
                                  <Badge key={language} variant="secondary">
                                    {language}
                                  </Badge>
                                ))}
                              </div>
                            </div>
                            <p className="text-xs leading-relaxed text-text-secondary">
                              {t(`safety.modelSummaries.${model.repo_id}`, {
                                defaultValue: model.summary,
                              })}
                            </p>
                            {update === null ? null : (
                              <StatusBadge tone="pending">
                                {t("safety.updateAvailableHint", {
                                  version: update.version,
                                })}
                              </StatusBadge>
                            )}
                            {cardSwitch === null ? null : (
                              <StatusBadge tone="pending">
                                {t("safety.updateDownloadedHint", {
                                  version: cardSwitch.version,
                                })}
                              </StatusBadge>
                            )}
                            <Field
                              className="mt-auto"
                              htmlFor={variantSelectID}
                              label={t("safety.version")}
                            >
                              <Select
                                onValueChange={(variantID) => {
                                  setSelectedVariants((current) => ({
                                    ...current,
                                    [model.id]: variantID,
                                  }));
                                  if (
                                    catalogPreparation?.catalogID === model.id
                                  ) {
                                    setCatalogPreparation(null);
                                  }
                                }}
                                value={variant?.id ?? ""}
                              >
                                <SelectTrigger
                                  aria-label={t("safety.versionsFor", {
                                    name: model.name,
                                  })}
                                  className="w-full"
                                  id={variantSelectID}
                                  size="sm"
                                >
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  {model.variants.map((candidate) => (
                                    <SelectItem
                                      disabled={!candidate.supported}
                                      key={candidate.id}
                                      value={candidate.id}
                                    >
                                      {remoteVariantLabel(candidate)}
                                    </SelectItem>
                                  ))}
                                </SelectContent>
                              </Select>
                            </Field>
                            {variantHint === null ? null : (
                              <FormMessage tone="notice">
                                {variantHint}
                              </FormMessage>
                            )}
                            {existing === null ? null : (
                              <div className="grid gap-2">
                                <ModelInstallationStatus
                                  installation={existing}
                                  selected={
                                    policy.local_model_id === existing.id
                                  }
                                />
                                {existing.status === "ready" ? null : (
                                  <ModelInstallationProgress
                                    installation={existing}
                                  />
                                )}
                                {policy.local_model_id === existing.id &&
                                activePreparation !== null ? (
                                  <ModelPreparationNotice
                                    variantID={existing.variant_id}
                                    preparation={activePreparation}
                                    retrying={saving}
                                    onRetry={retryPreparation}
                                  />
                                ) : null}
                              </div>
                            )}
                            {otherDownloads.map(renderDownload)}
                          </div>
                          <PanelFooter
                            actions={
                              existing === null ? (
                                <>
                                  <Button
                                    aria-label={t("safety.configureLabels", {
                                      name: model.name,
                                    })}
                                    disabled={
                                      variant === null ||
                                      operationBusy !== null ||
                                      catalogProbeBusy !== null ||
                                      probing
                                    }
                                    onClick={() => {
                                      if (variant === null) return;
                                      void prepareCatalogInstallation(
                                        model,
                                        variant,
                                        true,
                                      );
                                    }}
                                    size="sm"
                                    type="button"
                                    variant="ghost"
                                  >
                                    {t("safety.configureLabelsShort")}
                                  </Button>
                                  <Button
                                    disabled={
                                      variant === null ||
                                      operationBusy !== null ||
                                      catalogProbeBusy !== null ||
                                      probing
                                    }
                                    onClick={() => {
                                      if (variant === null) return;
                                      void prepareCatalogInstallation(
                                        model,
                                        variant,
                                      );
                                    }}
                                    size="sm"
                                    type="button"
                                  >
                                    {catalogProbeBusy === model.id
                                      ? t("common.checking")
                                      : update === null
                                        ? t("safety.checkAndInstall")
                                        : t("safety.updateTo", {
                                            version: update.version,
                                          })}
                                  </Button>
                                </>
                              ) : (
                                renderInstallationActions(
                                  existing,
                                  cardSwitch === null
                                    ? undefined
                                    : t("safety.switchTo", {
                                        version: cardSwitch.version,
                                      }),
                                )
                              )
                            }
                          >
                            <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted-foreground tabular-nums">
                              <span>
                                {t("safety.downloadSizeInline", {
                                  size: formatBytes(variant?.bytes_total ?? 0),
                                })}
                              </span>
                              <span>
                                {t("safety.memoryInline", {
                                  size: formatBytes(
                                    variant?.estimated_ram_bytes ?? 0,
                                  ),
                                })}
                              </span>
                            </div>
                          </PanelFooter>
                        </article>
                      </Panel>
                    );
                  })}
                  {installations
                    .filter(
                      (installation) =>
                        installation.source === "catalog" &&
                        !catalog.some(
                          (model) => model.repo_id === installation.repo_id,
                        ),
                    )
                    .map(renderInstallationCard)}
                  {catalog.length === 0 &&
                  !installations.some(
                    (installation) => installation.source === "catalog",
                  ) ? (
                    <EmptyState
                      className="col-span-full"
                      title={t("safety.catalogEmpty")}
                    />
                  ) : null}
                </div>
              </TabsContent>

              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto"
                value="installed"
              >
                <div className="grid items-start gap-3 pb-3 pr-1 @[760px]/models:grid-cols-2">
                  {completedInstallations.map(renderInstallationCard)}
                  {completedInstallations.length === 0 ? (
                    <EmptyState
                      className="col-span-full"
                      title={t("safety.noneInstalled")}
                    />
                  ) : null}
                </div>
              </TabsContent>

              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto"
                value="local"
              >
                <div className="grid gap-3 pb-3 pr-1 empty:hidden @[760px]/models:grid-cols-2">
                  {installations
                    .filter((installation) => installation.source === "local")
                    .map(renderInstallationCard)}
                </div>
                <Panel className="grid max-w-3xl gap-4 p-4">
                  <div className="grid gap-3 @[560px]:grid-cols-[minmax(0,1fr)_auto] @[560px]:items-end">
                    <Label
                      className="grid gap-1.5 text-xs font-medium"
                      htmlFor="privacy-local-model-path"
                    >
                      <span>{t("safety.localPathField")}</span>
                      {isWebEdition && (
                        <p className="text-xs text-muted-foreground">
                          {t("webConsole.serverPath")}
                        </p>
                      )}
                      <Input
                        aria-describedby="local-model-mount-note"
                        aria-label={t("safety.localPath")}
                        autoComplete="off"
                        disabled={probing}
                        id="privacy-local-model-path"
                        maxLength={4096}
                        onChange={(event) => {
                          setLocalPath(event.currentTarget.value);
                          resetProbedModel();
                        }}
                        placeholder={t("safety.localPathPlaceholder")}
                        value={localPath}
                      />
                    </Label>
                    <Button
                      disabled={
                        probing ||
                        operationBusy !== null ||
                        localPath.trim() === ""
                      }
                      onClick={() => void runLocalProbe()}
                      type="button"
                      variant="outline"
                    >
                      {probing ? t("common.checking") : t("safety.checkLocal")}
                    </Button>
                  </div>
                  <p
                    className="rounded-md bg-muted px-3 py-2.5 text-xs leading-relaxed text-muted-foreground"
                    id="local-model-mount-note"
                  >
                    {t("safety.localMountNoteLead")}
                    <code>smb://</code>、<code>file://</code>
                    {t("safety.localMountNoteTail")}
                  </p>

                  {probe !== null && probeView === "local" ? (
                    <div className="grid gap-3 rounded-md border border-primary/20 bg-accent/40 p-3.5">
                      <div className="flex items-start justify-between gap-3">
                        <div>
                          <strong className="block text-sm">
                            {probe.name}
                          </strong>
                          <span className="mt-0.5 block text-xs text-muted-foreground">
                            {t("safety.pathChecked", {
                              license:
                                probe.license === null
                                  ? t("safety.licenseUnknown")
                                  : probe.license,
                            })}
                          </span>
                        </div>
                        <Badge variant="secondary">
                          {probe.languages.join(" / ")}
                        </Badge>
                      </div>
                      <Label
                        className="grid gap-1.5 text-xs font-medium"
                        htmlFor="privacy-local-model-variant"
                      >
                        <span>{t("safety.localRunVersion")}</span>
                        <Select
                          onValueChange={setProbeVariantID}
                          value={probeVariant?.id ?? ""}
                        >
                          <SelectTrigger
                            aria-label={t("safety.localVersion")}
                            className="w-full"
                            id="privacy-local-model-variant"
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {probe.variants.map((variant) => (
                              <SelectItem
                                disabled={!variant.supported}
                                key={variant.id}
                                value={variant.id}
                              >
                                {variantName(variant.id, variant.name)}
                                {variant.recommended
                                  ? t("safety.recommended")
                                  : ""}
                                {unsupportedVariantSuffix(variant)}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </Label>
                      {importHint !== null ? (
                        <FormMessage tone="notice">{importHint}</FormMessage>
                      ) : null}

                      <div className="flex flex-wrap items-center justify-end gap-2">
                        <span className="mr-auto text-sm leading-relaxed text-muted-foreground">
                          {probeVariant === null
                            ? t("safety.noSupportedVariant")
                            : `${t("safety.importAndRam", {
                                size: formatBytes(probeVariant.bytes_total),
                                ram: formatBytes(
                                  probeVariant.estimated_ram_bytes,
                                ),
                              })}${
                                unresolvedCustomLabels.length > 0
                                  ? t("safety.labelsPending", {
                                      count: unresolvedCustomLabels.length,
                                    })
                                  : ""
                              }`}
                        </span>
                        <Button
                          onClick={() => setCustomMappingOpen(true)}
                          type="button"
                          variant="outline"
                        >
                          {t("safety.configureLabelsShort")}
                        </Button>
                        <Button
                          disabled={
                            probeVariant === null ||
                            unresolvedCustomLabels.length > 0 ||
                            operationBusy !== null
                          }
                          onClick={() => {
                            if (probeVariant === null) return;
                            void startInstallation(
                              "local",
                              probe.name,
                              probeVariant,
                              {
                                repo_id: probe.repo_id,
                                revision: probe.revision,
                                variant_id: probeVariant.id,
                                label_mapping: labelMapping,
                              },
                            );
                          }}
                          type="button"
                        >
                          {operationBusy === "local"
                            ? t("common.processing")
                            : t("safety.importLocal")}
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <p className="text-xs leading-5 text-muted-foreground">
                      {t("safety.localOnnxHint")}
                    </p>
                  )}
                </Panel>
              </TabsContent>

              <TabsContent
                className="gutter-scroller min-h-0 min-w-0 flex-1 overflow-y-auto"
                value="custom"
              >
                <div className="grid gap-3 pb-3 pr-1 empty:hidden @[760px]/models:grid-cols-2">
                  {installations
                    .filter((installation) => installation.source === "custom")
                    .map(renderInstallationCard)}
                </div>
                <Panel className="grid max-w-3xl gap-4 p-4">
                  <div className="grid gap-3 @[560px]:grid-cols-2">
                    <Label
                      className="grid gap-1.5 text-xs font-medium"
                      htmlFor="privacy-custom-repository"
                    >
                      <span>{t("safety.hfRepo")}</span>
                      <Input
                        aria-label={t("safety.hfRepo")}
                        disabled={probing}
                        id="privacy-custom-repository"
                        onChange={(event) => {
                          setCustomRepoID(event.currentTarget.value);
                          resetProbedModel();
                        }}
                        placeholder={t("safety.orgModel")}
                        value={customRepoID}
                      />
                    </Label>
                    <Label
                      className="grid gap-1.5 text-xs font-medium"
                      htmlFor="privacy-custom-revision"
                    >
                      <span>Revision</span>
                      <Input
                        aria-label={t("safety.revision")}
                        disabled={probing}
                        id="privacy-custom-revision"
                        onChange={(event) => {
                          setCustomRevision(event.currentTarget.value);
                          resetProbedModel();
                        }}
                        placeholder={t("safety.revisionPlaceholder")}
                        value={customRevision}
                      />
                    </Label>
                    <Button
                      className="justify-self-end @[560px]:col-span-2"
                      disabled={
                        probing ||
                        operationBusy !== null ||
                        customRepoID.trim() === "" ||
                        customRevision.trim() === ""
                      }
                      onClick={() => void runProbe()}
                      size="sm"
                      type="button"
                      variant="outline"
                    >
                      {probing ? t("common.checking") : t("safety.checkCompat")}
                    </Button>
                  </div>

                  {probe !== null && probeView === "custom" ? (
                    <div className="grid gap-3 rounded-md border border-primary/20 bg-accent/40 p-3.5">
                      <div className="flex items-start justify-between gap-3">
                        <div>
                          <strong className="block text-sm">
                            {probe.name}
                          </strong>
                          <span className="mt-0.5 block text-xs text-muted-foreground">
                            {probe.repo_id} ·{" "}
                            {probe.license === null
                              ? t("safety.licenseUnknown")
                              : probe.license}
                          </span>
                        </div>
                        <Badge variant="secondary">
                          {probe.languages.join(" / ")}
                        </Badge>
                      </div>
                      <Label
                        className="grid gap-1.5 text-xs font-medium"
                        htmlFor="privacy-custom-model-variant"
                      >
                        <span>{t("safety.localRunVersion")}</span>
                        <Select
                          onValueChange={setProbeVariantID}
                          value={probeVariant?.id ?? ""}
                        >
                          <SelectTrigger
                            aria-label={t("safety.customVersion")}
                            className="w-full"
                            id="privacy-custom-model-variant"
                          >
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {probe.variants.map((variant) => (
                              <SelectItem
                                disabled={!variant.supported}
                                key={variant.id}
                                value={variant.id}
                              >
                                {remoteVariantLabel(variant)}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </Label>

                      <div className="flex flex-wrap items-center justify-end gap-2">
                        <span className="mr-auto text-sm leading-relaxed text-muted-foreground">
                          {probeVariant === null
                            ? t("safety.noSupportedVariant")
                            : `${t("safety.downloadAndRam", {
                                size: formatBytes(probeVariant.bytes_total),
                                ram: formatBytes(
                                  probeVariant.estimated_ram_bytes,
                                ),
                              })}${
                                unresolvedCustomLabels.length > 0
                                  ? t("safety.labelsPending", {
                                      count: unresolvedCustomLabels.length,
                                    })
                                  : ""
                              }`}
                        </span>
                        <Button
                          onClick={() => setCustomMappingOpen(true)}
                          type="button"
                          variant="outline"
                        >
                          {t("safety.configureLabelsShort")}
                        </Button>
                        <Button
                          disabled={
                            probeVariant === null ||
                            unresolvedCustomLabels.length > 0 ||
                            operationBusy !== null
                          }
                          onClick={() => {
                            if (probeVariant === null) return;
                            void startInstallation(
                              "custom",
                              probe.name,
                              probeVariant,
                              {
                                repo_id: probe.repo_id,
                                revision: probe.revision,
                                variant_id: probeVariant.id,
                                label_mapping: labelMapping,
                              },
                            );
                          }}
                          type="button"
                        >
                          {operationBusy === "custom"
                            ? t("common.processing")
                            : t("safety.installCustom")}
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <p className="text-xs leading-5 text-muted-foreground">
                      {t("safety.customProbeHint")}
                    </p>
                  )}
                </Panel>
              </TabsContent>
            </Tabs>
          </TabsContent>
        </Tabs>
      ) : null}
      {catalogPreparation !== null && catalogPreparationModel !== null ? (
        <LabelMappingDialog
          confirmDisabled={
            unresolvedCatalogLabels.length > 0 || operationBusy !== null
          }
          confirmLabel={
            operationBusy === catalogPreparation.catalogID
              ? t("common.processing")
              : t("safety.confirmInstall")
          }
          labels={catalogPreparation.probe.labels}
          mapping={catalogPreparation.labelMapping}
          onCancel={() => setCatalogPreparation(null)}
          onChange={(label, kind) => {
            setCatalogPreparation((current) =>
              current === null
                ? null
                : {
                    ...current,
                    labelMapping: {
                      ...current.labelMapping,
                      [label]: kind,
                    },
                    touchedLabels: [
                      ...new Set([...current.touchedLabels, label]),
                    ],
                  },
            );
          }}
          onConfirm={() => {
            void startInstallation(
              catalogPreparation.catalogID,
              catalogPreparationModel.name,
              catalogPreparation.variant,
              {
                repo_id: catalogPreparation.probe.repo_id,
                revision: catalogPreparation.probe.revision,
                variant_id: catalogPreparation.variant.id,
                label_mapping: catalogPreparation.labelMapping,
              },
            );
          }}
          summary={`${t("safety.downloadAndRam", {
            size: formatBytes(catalogPreparation.variant.bytes_total),
            ram: formatBytes(catalogPreparation.variant.estimated_ram_bytes),
          })}${
            unresolvedCatalogLabels.length > 0
              ? t("safety.labelsPending", {
                  count: unresolvedCatalogLabels.length,
                })
              : ""
          }`}
          title={t("safety.configureLabels", {
            name: catalogPreparationModel.name,
          })}
          touchedLabels={catalogPreparation.touchedLabels}
        />
      ) : null}
      {customMappingOpen && probe !== null ? (
        <LabelMappingDialog
          confirmDisabled={unresolvedCustomLabels.length > 0}
          confirmLabel={t("safety.applyMapping")}
          labels={probe.labels}
          mapping={labelMapping}
          onCancel={() => setCustomMappingOpen(false)}
          onChange={(label, kind) => {
            setLabelMapping((current) => ({
              ...current,
              [label]: kind,
            }));
            setLabelMappingTouched((current) => [
              ...new Set([...current, label]),
            ]);
          }}
          onConfirm={() => setCustomMappingOpen(false)}
          summary={`${t("safety.labelCount", { count: probe.labels.length })}${
            unresolvedCustomLabels.length > 0
              ? t("safety.labelsPending", {
                  count: unresolvedCustomLabels.length,
                })
              : t("safety.mappingComplete")
          }`}
          title={t("safety.configureLabels", { name: probe.name })}
          touchedLabels={labelMappingTouched}
        />
      ) : null}
      {modelPickerOpen ? (
        <InstalledModelPicker
          installations={installations}
          summary={installationSummary}
          currentID={record?.policy.local_model_id ?? null}
          saving={saving}
          error={typeof error === "string" ? error : (error?.message ?? null)}
          onClose={() => setModelPickerOpen(false)}
          onManage={() => {
            setModelPickerOpen(false);
            setWorkspace("models");
            setView(
              completedInstallations.length > 0 ? "installed" : "catalog",
            );
          }}
          onConfirm={(installation) => {
            if (saving) return;
            if (record?.policy.local_model_id === installation.id) {
              setModelPickerOpen(false);
              return;
            }
            void (async () => {
              if (
                await patchPolicy({
                  detector: "local_model",
                  local_model_id: installation.id,
                })
              )
                setModelPickerOpen(false);
            })();
          }}
        />
      ) : null}
      {customKindDialogOpen ? (
        <CustomKindDialog
          existing={regexEditor.kinds}
          onAdd={addCustomKind}
          onCancel={() => setCustomKindDialogOpen(false)}
        />
      ) : null}
      {confirmFillBuiltinRules ? (
        <ConfirmDialog
          confirmLabel={t("safety.overwriteFill")}
          description={t("safety.overwriteHint")}
          onCancel={() => setConfirmFillBuiltinRules(false)}
          onConfirm={() => {
            void fillBuiltinRules();
          }}
          open={confirmFillBuiltinRules}
          title={t("safety.fillBuiltin")}
        />
      ) : null}
      <ConfirmDialog
        confirmLabel={t(
          pendingReset === "allowlist"
            ? "safety.restoreDefaultAllowlistConfirm"
            : "safety.resetConfirm",
        )}
        description={
          pendingReset === "kind_rules" ? (
            <p>
              {t("safety.resetKindRulesHint", {
                on: defaultPrivacyKindRules()
                  .filter((rule) => rule.enabled)
                  .map((rule) => canonicalKindLabel(rule.kind))
                  .join(t("safety.listJoin")),
              })}
              {savedCustomKinds.length > 0
                ? t("safety.resetKindRulesCustomHint")
                : null}
            </p>
          ) : pendingReset === "restore" ? (
            <>
              <p>{t("safety.resetRestoreHint")}</p>
              <ul className="grid gap-1.5">
                {restoreDefaults.map(({ label, on }) => (
                  <li
                    className="flex items-center justify-between gap-3"
                    key={label}
                  >
                    <span>{label}</span>
                    <Badge variant={on ? "secondary" : "outline"}>
                      {t(on ? "safety.defaultOn" : "safety.defaultOff")}
                    </Badge>
                  </li>
                ))}
              </ul>
            </>
          ) : pendingReset === "allowlist" ? (
            <>
              <p>
                {t("safety.restoreDefaultAllowlistHint", {
                  count: missingAllowlistDefaults.length,
                })}
              </p>
              <ul className="flex flex-wrap gap-1.5">
                {missingAllowlistDefaults.map((rule) => (
                  <li key={`${rule.type}:${rule.value}`}>
                    <Badge className="font-mono" variant="outline">
                      {rule.value}
                    </Badge>
                  </li>
                ))}
              </ul>
            </>
          ) : null
        }
        disabled={saving}
        onCancel={() => setPendingReset(null)}
        onConfirm={confirmPendingReset}
        open={pendingReset !== null}
        title={
          pendingReset === "kind_rules"
            ? t(
                kindRulesWarn
                  ? "safety.resetKindRulesWarnTitle"
                  : "safety.resetKindRulesTitle",
              )
            : pendingReset === "restore"
              ? t("safety.resetRestoreTitle")
              : t("safety.restoreDefaultAllowlistTitle")
        }
      />
      {pendingModelAction !== null && pendingActionInstallation !== null ? (
        <ModelActionDialog
          action={pendingModelAction}
          installation={pendingActionInstallation}
          summary={installationSummary(pendingActionInstallation)}
          onCancel={() => setPendingModelAction(null)}
          onConfirm={confirmPendingModelAction}
        />
      ) : null}
      {pendingInstallation !== null ? (
        <InstallationResourceDialog
          onCancel={() => setPendingInstallation(null)}
          onConfirm={() => {
            const pending = pendingInstallation;
            setPendingInstallation(null);
            void performInstallation(pending);
          }}
          pending={pendingInstallation}
        />
      ) : null}
      {streamingDemoOpen ? (
        <StreamingRestoreDemoDialog
          onClose={() => setStreamingDemoOpen(false)}
        />
      ) : null}
    </div>
  );
}
