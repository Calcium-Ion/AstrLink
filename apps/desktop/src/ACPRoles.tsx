import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type ReactNode,
} from "react";
import type {
  RelayEditorChange,
  RelayStatus,
  RelayAction,
  RelayRole,
  RelaySelectOption,
  RelayOptions,
  RelayRoute,
  RoleRun,
  ConfigChange,
} from "./acp-relay-model";
import { applyRelayEditor } from "./bridge";
import { changeDiff } from "./ACPEditorDialog";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { FileDiff } from "@/components/FileDiff";
import { useT } from "./i18n";
import { SegmentedControl } from "@/components/SegmentedControl";
import { Checkbox } from "@/components/ui/checkbox";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { Panel, PanelBody, PanelHeader, PanelFooter } from "@/components/Panel";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectItem,
  SelectContent,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableHeader,
  TableHead,
  TableRow,
  TableBody,
  TableCell,
} from "@/components/ui/table";
import { DataRow } from "@/components/DataRow";
import { StatusBadge } from "@/components/StatusBadge";
import { Field } from "@/components/Field";
import { ClientMark } from "@/components/ClientMark";
import { FormMessage } from "@/components/FormMessage";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { cn } from "@/lib/utils";
import {
  RefreshCw,
  Boxes,
  Plus,
  ChevronRight,
  ArrowLeft,
  ShieldCheck,
  Terminal,
} from "@/components/icons";

const split =
  "flex-1 grid-rows-[minmax(0,1fr)] overflow-hidden @[720px]:grid-cols-[minmax(14.75rem,0.85fr)_minmax(0,2fr)]";
const shell = "flex min-h-0 flex-col";
const title = "flex min-w-0 items-center gap-2 text-sm font-semibold";
const sub = "text-xs text-text-secondary";
const row =
  "flex h-auto w-full items-center justify-start rounded-none border-b px-3 py-3 text-left font-normal whitespace-normal last:border-b-0 aria-[current=true]:bg-accent";
const pair = "grid grid-cols-1 items-end gap-3 @[430px]/editor:grid-cols-2";
const cell = "whitespace-pre-wrap break-words [overflow-wrap:anywhere] text-xs";
const tableCell = cn(cell, "align-top");
const groupSettings = {
  executor: "",
  model: "",
  effort: "",
  mode: "",
  approval: "manual",
  allowTuning: false,
} as const;
const start = (executor: string): RelayRole => ({
  ...groupSettings,
  id: "role-" + Date.now().toString(36),
  name: "",
  whenToUse: "",
  instructions: "",
  executor,
  enabled: true,
  revision: "",
});

function approvalLabel(value: RelayRole["approval"]) {
  return value === "auto"
    ? "acpRelay.roles.approvalAuto"
    : "acpRelay.roles." + value;
}

function Pick({
  label,
  value,
  choices,
  onChange,
  disabled = false,
  action,
}: {
  label: string;
  value: string;
  choices: [string, string, RelaySelectOption?][];
  onChange: (v: string) => void;
  disabled?: boolean;
  action?: ReactNode;
}) {
  return (
    <Field group label={label}>
      <div className="flex min-w-0 items-center gap-2">
        <Select value={value} onValueChange={onChange} disabled={disabled}>
          <SelectTrigger aria-label={label} className="min-w-0 flex-1">
            <SelectValue>
              <span className="truncate">
                {choices.find(([id]) => id === value)?.[1]}
              </span>
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            {choices.map(([id, name, option]) => (
              <SelectItem key={id} value={id} textValue={name}>
                <span className="grid min-w-0 max-w-[min(26rem,75vw)] gap-0.5 [overflow-wrap:anywhere]">
                  <span>
                    {name}
                    {option &&
                      name.toLowerCase() !== option.value.toLowerCase() && (
                        <span className="ml-2 text-xs text-muted-foreground">
                          {option.value}
                        </span>
                      )}
                  </span>
                  {option?.description && (
                    <span className="text-xs text-muted-foreground">
                      {option.description}
                    </span>
                  )}
                </span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {action}
      </div>
    </Field>
  );
}
function Setting({
  label,
  value,
  options,
  richOptions,
  loading,
  unsupported,
  disabled,
  onChange,
}: {
  label: string;
  value: string;
  options?: string[];
  richOptions?: RelaySelectOption[];
  loading?: boolean;
  unsupported?: boolean;
  disabled?: boolean;
  onChange: (v: string) => void;
}) {
  const t = useT();
  const id = useId();
  const inherit = t("acpRelay.roles.inherit");
  // Preserve the legacy order and take the first descriptor for each ID.
  const merged = new Map<string, RelaySelectOption | undefined>();
  for (const id of options ?? []) if (id) merged.set(id, undefined);
  for (const option of richOptions ?? []) {
    if (option.value && !merged.get(option.value))
      merged.set(option.value, option);
  }
  if (!merged.size || (value && !merged.has(value)))
    return (
      <Field label={label} htmlFor={id}>
        <Input
          id={id}
          disabled={disabled || (!value && (loading || unsupported))}
          placeholder={
            !value && loading
              ? t("acpRelay.roles.probing")
              : !value && unsupported
                ? t("acpRelay.roles.unsupportedOption")
                : inherit
          }
          value={value}
          maxLength={256}
          onChange={(e) => onChange(e.target.value)}
        />
      </Field>
    );
  return (
    <Pick
      label={label}
      disabled={disabled}
      value={value ? "id:" + value : "inherit"}
      choices={[
        ["inherit", inherit],
        ...Array.from(
          merged,
          ([id, option]): [string, string, RelaySelectOption?] => [
            "id:" + id,
            option?.name || id,
            option,
          ],
        ),
      ]}
      onChange={(v) => onChange(v === "inherit" ? "" : v.slice(3))}
    />
  );
}

type Props = {
  onDirtyChange?: (dirty: boolean) => void;
  active: boolean;
  onProbe: (agent: string, model: string, force?: boolean) => Promise<void>;
  requestedRole?: { id: string };
  status: RelayStatus | null;
  busy: boolean;
  onSave: (action: RelayAction) => Promise<void>;
  onSetup: () => void;
};

function routePrefix(route: RelayRoute) {
  return route.id + "|" + route.revision + "|";
}

type OptionCache = {
  status: RelayStatus | null;
  options: Map<string, RelayOptions>;
  failedKeys: Set<string>;
};

function rememberFailure(keys: Set<string>, key: string) {
  keys.delete(key);
  keys.add(key);
  if (keys.size > 32) keys.delete(keys.values().next().value!);
}

// Core exposes only the latest probe per executor. Retain up to eight
// requested models per revision. Resolve the default model only at lookup.
function cacheOptions(
  status: RelayStatus | null,
  previous?: OptionCache,
): OptionCache {
  const options = new Map(previous?.options);
  const failedKeys = new Set(previous?.failedKeys);
  const agents = status?.agents ?? [];
  const prefixes = agents.map(routePrefix);
  for (const entries of [options, failedKeys]) {
    for (const key of entries.keys()) {
      if (!prefixes.some((prefix) => key.startsWith(prefix)))
        entries.delete(key);
    }
  }
  const prevAgents = new Map(
    (previous?.status?.agents ?? []).map((route) => [
      routePrefix(route),
      route,
    ]),
  );
  for (const route of agents) {
    const prefix = routePrefix(route);
    const probe = route.optionProbe;
    const prevProbe = prevAgents.get(prefix)?.optionProbe;
    const probeKey = prefix + (probe?.model ?? "");
    if (probe?.state === "failed") rememberFailure(failedKeys, probeKey);
    if (
      !status?.sessionOptions ||
      !Object.hasOwn(status.sessionOptions, route.id)
    )
      continue;
    const caps = status.sessionOptions[route.id];
    if (!caps) continue;
    const key = prefix + (caps.requestedModel ?? "");
    const hadKey = options.has(key);
    options.delete(key);
    options.set(key, caps);
    const keys = [...options.keys()].filter((k) => k.startsWith(prefix));
    if (keys.length > 8) options.delete(keys[0]);
    // Only clear a remembered failure on new data or a fresh transition to ok,
    // not when a later poll repeats an older snapshot after a bridge failure.
    const freshOk =
      probe?.state === "ok" &&
      (prevProbe?.state !== "ok" || prevProbe.model !== probe.model);
    if (
      probe?.state !== "failed" &&
      (!hadKey || (freshOk && key === probeKey))
    ) {
      failedKeys.delete(key);
    }
    if (freshOk && !caps.requestedModel && caps.current.model === probe.model) {
      failedKeys.delete(probeKey);
    }
  }
  return { status, options, failedKeys };
}

function useSessionOptions(
  status: RelayStatus | null,
  executor: RelayRoute | undefined,
  model: string,
  active: boolean,
  typing: boolean,
  onProbe: Props["onProbe"],
) {
  const [cache, setCache] = useState(() => cacheOptions(status));
  if (cache.status !== status) setCache(cacheOptions(status, cache));

  const agent = executor?.id ?? "";
  const prefix = executor ? routePrefix(executor) : "";
  const probeKey = prefix + model;
  const exact = cache.options.get(probeKey);
  const defaultCaps = cache.options.get(prefix);
  const probedCaps =
    exact ??
    (model && defaultCaps?.current.model === model ? defaultCaps : undefined);
  let modelCaps = probedCaps ?? defaultCaps;
  if (!modelCaps && model && prefix) {
    for (const [key, caps] of cache.options) {
      if (key.startsWith(prefix)) modelCaps = caps;
    }
  }

  // The bridge request ends before Core's asynchronous check. A new model
  // preempts only this route's request, including when returning to A from B.
  const [pending, setPending] = useState(new Map<string, { key: string }>());
  const activeProbeRef = useRef(pending);
  const request = pending.get(prefix);
  const handshake =
    executor?.probe?.state === "checking" ||
    executor?.probe?.state === "preparing";
  const optionProbe =
    (executor?.optionProbe?.model ?? "") === model
      ? executor?.optionProbe
      : undefined;
  const checking =
    optionProbe?.state === "checking" || optionProbe?.state === "preparing";
  const probing = handshake || (request ? request.key === probeKey : checking);
  const optionFailed =
    optionProbe?.state === "failed" || cache.failedKeys.has(probeKey);
  const available = active && executor?.enabled && executor.available;
  const debounce = typing && !!model && !modelCaps?.models.includes(model);

  const probe = useCallback(
    async (force: boolean) => {
      if (activeProbeRef.current.get(prefix)?.key === probeKey) return;
      const token = { key: probeKey };
      activeProbeRef.current = new Map(activeProbeRef.current).set(
        prefix,
        token,
      );
      setPending(activeProbeRef.current);
      if (force) {
        setCache((prev) => {
          const failedKeys = new Set(prev.failedKeys);
          failedKeys.delete(probeKey);
          return { ...prev, failedKeys };
        });
      }
      try {
        await onProbe(agent, model, force);
      } catch (cause) {
        if (activeProbeRef.current.get(prefix) !== token) return;
        setCache((prev) => {
          if (
            !prev.status?.agents.some((route) => routePrefix(route) === prefix)
          )
            return prev;
          const failedKeys = new Set(prev.failedKeys);
          rememberFailure(failedKeys, probeKey);
          return { ...prev, failedKeys };
        });
        throw cause;
      } finally {
        if (activeProbeRef.current.get(prefix) === token) {
          const next = new Map(activeProbeRef.current);
          next.delete(prefix);
          activeProbeRef.current = next;
          setPending(next);
        }
      }
    },
    [agent, model, prefix, probeKey, onProbe],
  );

  useEffect(() => {
    if (!available || probedCaps || optionFailed || handshake) return;
    const inFlight = activeProbeRef.current.get(prefix);
    if (inFlight ? inFlight.key === probeKey : checking) return;
    const load = () => {
      void probe(false).catch(() => {});
    };
    if (!debounce) return load();
    const timer = setTimeout(load, 350);
    return () => clearTimeout(timer);
  }, [
    available,
    probedCaps,
    optionFailed,
    handshake,
    checking,
    prefix,
    probeKey,
    debounce,
    probe,
  ]);

  return {
    modelCaps,
    probedCaps,
    probing,
    optionFailed,
    optionProbe,
    probeKey,
    refresh: () => probe(true),
  };
}

export function ACPRoles({
  onDirtyChange,
  active,
  onProbe,
  status,
  busy,
  onSave,
  onSetup,
  requestedRole,
}: Props) {
  const t = useT();
  const [selected, select] = useState("");
  const [handledRequest, setHandledRequest] =
    useState<Props["requestedRole"]>();
  const [draft, edit] = useState<RelayRole | null>(null);
  const dirty = draft !== null;
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);
  const [narrow, show] = useState(false);
  const [idEdited, setIdEdited] = useState(false);
  const fallbackId = useRef("");
  const [typingModel, setTypingModel] = useState(false);
  const [confirm, setConfirm] = useState<
    | { kind: "delete"; role: RelayRole }
    | { kind: "discard"; destination?: RelayRole }
    | null
  >(null);
  const [error, setError] = useState("");
  const agents = status?.agents ?? [];
  const roles = status?.roles ?? [];
  const singleRoles = roles.filter((role) => !role.members?.length);
  const defaultExecutor =
    (agents.find((a) => a.enabled && a.available) ?? agents[0])?.id ?? "";
  const roleNames = new Map(singleRoles.map((role) => [role.id, role.name]));
  const current =
    confirm?.kind === "delete"
      ? confirm.role
      : (roles.find((role) => role.id === selected) ?? roles[0]);
  const item = draft ?? current;
  // An empty member list is valid while editing, even for a saved group.
  const isGroup = draft
    ? draft.members !== undefined
    : !!current?.members?.length;
  const members = item?.members ?? [];
  const missingMembers = members.filter((id) => !roleNames.has(id));
  const executor = agents.find((a) => a.id === item?.executor);
  const {
    modelCaps,
    probedCaps,
    probing,
    optionFailed,
    optionProbe,
    probeKey,
    refresh,
  } = useSessionOptions(
    status,
    executor,
    item?.model ?? "",
    active && requestedRole === handledRequest && !isGroup && !!item,
    typingModel,
    onProbe,
  );
  const editorTarget =
    (item ? `${item.revision || "new"}|${item.id}` : "") + "|" + probeKey;
  const currentEditorRef = useRef(editorTarget);
  currentEditorRef.current = editorTarget;
  const modeDescription = probedCaps?.modeOptions?.find(
    (option) => option.value === (item?.mode || probedCaps.current.mode),
  )?.description;
  const modeUnsupported =
    !optionFailed &&
    probedCaps?.modes.length === 0 &&
    !probedCaps.modeOptions?.length;
  // A role may still have a mode from a previous adapter. Never silently
  // discard it or present it as an active file access setting.
  const staleMode = modeUnsupported && !probedCaps.current.mode && !!item?.mode;
  const conflict =
    !!draft?.revision &&
    roles.find((r) => r.id === draft.id)?.revision !== draft.revision;
  function choose(role?: RelayRole) {
    if (draft) {
      setConfirm({ kind: "discard", destination: role });
      return;
    }
    openRole(role);
  }
  // Navigation always goes through the same draft-discard confirmation.
  useEffect(() => {
    setHandledRequest(requestedRole);
    if (!requestedRole) return;
    const found = roles.find((role) => role.id === requestedRole.id);
    if (found) choose(found);
  }, [requestedRole]);
  function openRole(role?: RelayRole) {
    setError("");
    show(true);
    if (role) select(role.id);
    else {
      const next = start(defaultExecutor);
      setIdEdited(false);
      fallbackId.current = next.id;
      if (!agents.length) next.members = [];
      edit(next);
    }
  }
  function change(patch: Partial<RelayRole>) {
    if (busy) return;
    setError("");
    edit({ ...item, members: isGroup ? members : undefined, ...patch });
  }
  function reset() {
    edit(null);
    setTypingModel(false);
    setError("");
    setConfirm(null);
  }
  async function submit(action: RelayAction) {
    setError("");
    try {
      await onSave(action);
      select(action.action === "deleteRole" ? "" : item.id);
      reset();
      if (action.action === "deleteRole") show(false);
    } catch (e) {
      setError(String(e));
      setConfirm(null);
    }
  }
  const canSave =
    !!draft &&
    !conflict &&
    !staleMode &&
    (isGroup
      ? members.length >= 2 &&
        members.length <= 8 &&
        missingMembers.length === 0
      : !!executor) &&
    !!draft.name.trim() &&
    !!draft.whenToUse.trim() &&
    /^[a-z0-9][a-z0-9_-]{0,63}$/.test(draft.id);
  function roleInfo(role: RelayRole) {
    const summary = role.members?.length
      ? t("acpRelay.roles.groupSummary", {
          count: role.members.length,
          names: role.members.map((id) => roleNames.get(id) ?? id).join(" + "),
        })
      : `${role.executor} · ${role.model || t("acpRelay.roles.inherit")} ${role.effort}`.trim();
    return (
      <>
        {role.members?.length ? (
          <Boxes aria-hidden="true" className="size-5 text-text-secondary" />
        ) : (
          <ClientMark
            client={
              agents.find((a) => a.id === role.executor)?.clientId ??
              role.executor
            }
            size={20}
          />
        )}
        <span className="grid min-w-0 flex-1 gap-0.5">
          <span className="truncate text-sm font-medium" title={role.name}>
            {role.name}
          </span>
          <span
            className="truncate text-xs font-normal text-text-secondary"
            title={summary}
          >
            {summary}
          </span>
        </span>
        {(!role.enabled || !role.available) && (
          <StatusBadge tone="pending">
            {t(
              role.enabled
                ? "acpRelay.roles.offline"
                : "acpRelay.roles.disabled",
            )}
          </StatusBadge>
        )}
      </>
    );
  }
  function memberRow(id: string, role?: RelayRole) {
    const checked = members.includes(id);
    const disabled = busy || (!checked && members.length >= 8);
    return (
      <DataRow asChild key={id} className="gap-2 px-3 py-1.5">
        <Label
          className={cn(
            "leading-normal",
            !disabled && "cursor-pointer hover:bg-accent",
          )}
        >
          <Checkbox
            aria-label={role?.name ?? id}
            checked={checked}
            disabled={disabled}
            onCheckedChange={(next) =>
              change({
                members:
                  next === true
                    ? [...members, id]
                    : members.filter((member) => member !== id),
              })
            }
          />
          {role ? (
            roleInfo(role)
          ) : (
            <>
              <span className="min-w-0 flex-1 truncate font-mono" title={id}>
                {id}
              </span>
              <StatusBadge tone="negative">
                {t("acpRelay.roles.missingMember")}
              </StatusBadge>
            </>
          )}
          {role?.approval === "auto" && (
            <StatusBadge tone="pending">{t(approvalLabel("auto"))}</StatusBadge>
          )}
        </Label>
      </DataRow>
    );
  }
  const routeChecks = executor?.probe;
  const add = (
    <Button
      type="button"
      size="sm"
      variant="outline"
      onClick={() => choose()}
      disabled={busy || (agents.length === 0 && singleRoles.length < 2)}
    >
      <Plus />
      {t("acpRelay.roles.new")}
    </Button>
  );
  return (
    <SplitWorkspace className={split} data-slot="acp-roles">
      <Panel className={cn(shell, narrow && item && "@max-[720px]:hidden")}>
        <PanelHeader size="sm" actions={add}>
          <h2 className={title}>
            {t("acpRelay.roles.mine")}
            <Badge variant="secondary">{roles.length}</Badge>
          </h2>
        </PanelHeader>
        <PanelBody className="p-0">
          {roles.map((role) => (
            <DataRow asChild key={role.id}>
              <Button
                type="button"
                variant="ghost"
                disabled={busy}
                className={row}
                aria-current={role.id === item?.id ? "true" : undefined}
                onClick={() => choose(role)}
              >
                {roleInfo(role)}
                {role.available && <ChevronRight />}
              </Button>
            </DataRow>
          ))}
          {!roles.length && (
            <div className="grid gap-3 p-4 text-sm text-text-secondary">
              {!item && error && (
                <FormMessage tone="error">{error}</FormMessage>
              )}
              {t("acpRelay.roles.empty")}
              {!agents.length && (
                <Button variant="outline" size="sm" onClick={onSetup}>
                  {t("acpRelay.views.setup")}
                </Button>
              )}
            </div>
          )}
        </PanelBody>
      </Panel>
      <Panel
        className={cn(
          shell,
          "@container/editor",
          (!narrow || !item) && "@max-[720px]:hidden",
        )}
      >
        {item ? (
          <>
            <PanelHeader
              size="sm"
              actions={
                <div className="flex items-center gap-2 text-xs">
                  {t("acpRelay.roles.enabled")}
                  <Switch
                    aria-label={t("acpRelay.roles.enabled")}
                    checked={item.enabled}
                    onCheckedChange={(enabled) => change({ enabled })}
                    disabled={busy}
                  />
                </div>
              }
            >
              <div className={title}>
                <Button
                  className="@[720px]/workspace-surface:hidden"
                  size="icon-xs"
                  variant="ghost"
                  aria-label={t("acpRelay.roles.back")}
                  onClick={() => show(false)}
                >
                  <ArrowLeft />
                </Button>
                <h2>
                  {t(
                    item.revision
                      ? "acpRelay.roles.edit"
                      : "acpRelay.roles.new",
                  )}
                </h2>
                {item.revision && (
                  <code
                    className="truncate rounded bg-muted px-1.5 py-0.5 text-xs font-normal text-muted-foreground"
                    title={item.id}
                  >
                    {item.id}
                  </code>
                )}
                {draft && (
                  <StatusBadge tone="pending">
                    {t("acpRelay.roles.draft")}
                  </StatusBadge>
                )}
              </div>
            </PanelHeader>
            <PanelBody key={item.revision || "new"} className="space-y-3 py-3">
              {!item.revision && (
                <div>
                  <SegmentedControl
                    label={t("acpRelay.roles.type")}
                    value={isGroup ? "group" : "single"}
                    disabled={busy}
                    options={[
                      { value: "single", label: t("acpRelay.roles.single") },
                      {
                        value: "group",
                        label: t("acpRelay.roles.group"),
                        icon: <Boxes />,
                      },
                    ]}
                    onValueChange={(type) =>
                      change(
                        type === "group"
                          ? { ...groupSettings, members: [] }
                          : { executor: defaultExecutor, members: undefined },
                      )
                    }
                  />
                </div>
              )}
              <div className={item.revision ? undefined : pair}>
                <Field label={t("acpRelay.roles.name")} htmlFor="role-name">
                  <Input
                    id="role-name"
                    value={item.name}
                    maxLength={80}
                    disabled={busy}
                    onChange={(e) => {
                      const name = e.target.value;
                      if (item.revision || idEdited) return change({ name });
                      const slug = name
                        .toLowerCase()
                        .replace(/[^a-z0-9]+/g, "-")
                        .replace(/^-+|-+$/g, "")
                        .slice(0, 64);
                      change({ name, id: slug || fallbackId.current });
                    }}
                  />
                </Field>
                {!item.revision && (
                  <Field label={t("acpRelay.roles.id")} htmlFor="role-id">
                    <Input
                      id="role-id"
                      disabled={busy}
                      maxLength={64}
                      value={item.id}
                      onChange={(e) => {
                        setIdEdited(true);
                        change({ id: e.target.value });
                      }}
                    />
                  </Field>
                )}
              </div>
              <Field label={t("acpRelay.roles.use")} htmlFor="role-use">
                <Textarea
                  id="role-use"
                  className="min-h-14"
                  rows={2}
                  disabled={busy}
                  value={item.whenToUse}
                  placeholder={t("acpRelay.roles.example")}
                  onChange={(e) => change({ whenToUse: e.target.value })}
                />
              </Field>
              {isGroup ? (
                <Field
                  group
                  label={
                    t("acpRelay.roles.members") +
                    " · " +
                    t("acpRelay.roles.memberCount", { count: members.length })
                  }
                >
                  {singleRoles.length < 2 && (
                    <FormMessage>{t("acpRelay.roles.needMembers")}</FormMessage>
                  )}
                  {(singleRoles.length > 0 || missingMembers.length > 0) && (
                    <Panel
                      className="max-h-56 overflow-y-auto"
                      data-slot="acp-group-members"
                    >
                      {missingMembers.map((id) => memberRow(id))}
                      {singleRoles.map((role) => memberRow(role.id, role))}
                    </Panel>
                  )}
                </Field>
              ) : (
                <>
                  <Pick
                    label={t("acpRelay.roles.executor")}
                    value={item.executor}
                    disabled={busy}
                    choices={agents.map((a) => [a.id, a.name + " · " + a.id])}
                    onChange={(executor) => {
                      setTypingModel(false);
                      change({ executor, model: "", effort: "", mode: "" });
                    }}
                    action={
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="outline"
                        aria-label={t("acpRelay.roles.probe")}
                        title={t(
                          probing
                            ? "acpRelay.roles.probing"
                            : "acpRelay.roles.probeHint",
                        )}
                        disabled={
                          busy ||
                          probing ||
                          !executor?.enabled ||
                          !executor.available
                        }
                        onClick={() => {
                          setError("");
                          const origin = editorTarget;
                          void refresh().catch((e) => {
                            if (currentEditorRef.current === origin)
                              setError(String(e));
                          });
                        }}
                      >
                        <RefreshCw className={cn(probing && "animate-spin")} />
                      </Button>
                    }
                  />
                  {!executor?.enabled || !executor.available ? (
                    <FormMessage tone="warning">
                      {t("acpRelay.roles.unavailable")}
                    </FormMessage>
                  ) : routeChecks?.state === "failed" ? (
                    <FormMessage tone="error">{routeChecks.detail}</FormMessage>
                  ) : optionProbe?.state === "failed" ? (
                    <FormMessage tone="error">{optionProbe.detail}</FormMessage>
                  ) : null}
                  <div className={pair}>
                    <Setting
                      label={t("acpRelay.roles.model")}
                      value={item.model}
                      disabled={busy}
                      loading={probing}
                      options={modelCaps?.models}
                      richOptions={modelCaps?.modelOptions}
                      onChange={(model) => {
                        setTypingModel(true);
                        change({ model, effort: "" });
                      }}
                    />
                    <Setting
                      label={t("acpRelay.roles.effort")}
                      value={item.effort}
                      disabled={busy}
                      loading={probing && !probedCaps}
                      unsupported={
                        !optionFailed && probedCaps?.efforts.length === 0
                      }
                      options={probedCaps?.efforts}
                      richOptions={probedCaps?.effortOptions}
                      onChange={(effort) => change({ effort })}
                    />
                  </div>
                  <div className={pair}>
                    <Setting
                      label={t("acpRelay.roles.mode")}
                      value={staleMode ? "" : item.mode}
                      disabled={busy}
                      loading={probing && !probedCaps}
                      unsupported={modeUnsupported}
                      options={probedCaps?.modes}
                      richOptions={probedCaps?.modeOptions}
                      onChange={(mode) => change({ mode })}
                    />
                    <Pick
                      label={t("acpRelay.roles.approval")}
                      value={item.approval}
                      disabled={busy}
                      choices={[
                        ["manual", t(approvalLabel("manual"))],
                        ["caller", t(approvalLabel("caller"))],
                        ["auto", t(approvalLabel("auto"))],
                      ]}
                      onChange={(v) =>
                        change({
                          approval:
                            v === "caller" || v === "auto" ? v : "manual",
                        })
                      }
                    />
                  </div>
                  {staleMode && (
                    <FormMessage
                      tone="warning"
                      className="flex flex-wrap items-center justify-between gap-2"
                    >
                      <span className="min-w-0 [overflow-wrap:anywhere]">
                        {t("acpRelay.roles.staleMode", { mode: item.mode })}
                      </span>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={busy}
                        onClick={() => change({ mode: "" })}
                      >
                        {t("acpRelay.roles.clearMode")}
                      </Button>
                    </FormMessage>
                  )}
                  <p className={sub}>
                    {modeDescription && (
                      <span className="block [overflow-wrap:anywhere]">
                        {modeDescription}
                      </span>
                    )}
                    {t("acpRelay.roles.check")}
                  </p>
                </>
              )}
              <Field
                label={t(
                  isGroup
                    ? "acpRelay.roles.groupInstructions"
                    : "acpRelay.roles.instructions",
                )}
                htmlFor="role-instructions"
              >
                <Textarea
                  id="role-instructions"
                  rows={3}
                  className="min-h-16"
                  placeholder={
                    isGroup ? t("acpRelay.roles.groupPlaceholder") : undefined
                  }
                  value={item.instructions}
                  disabled={busy}
                  onChange={(e) => change({ instructions: e.target.value })}
                />
              </Field>
              {!isGroup && (
                <Label className="flex items-center justify-between gap-2 text-xs">
                  <span>{t("acpRelay.roles.tuning")}</span>
                  <Switch
                    checked={item.allowTuning}
                    disabled={busy}
                    onCheckedChange={(allowTuning) => change({ allowTuning })}
                  />
                </Label>
              )}
            </PanelBody>
            {(conflict || error) && (
              <FormMessage tone="error">
                {conflict ? t("acpRelay.roles.staleDraft") : error}
              </FormMessage>
            )}
            <PanelFooter
              className="gap-1 py-2"
              actions={
                <div className="flex flex-wrap justify-end gap-2">
                  {draft && (
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={busy}
                      onClick={reset}
                    >
                      {t("common.cancel")}
                    </Button>
                  )}
                  <Button
                    size="sm"
                    disabled={!canSave || busy}
                    onClick={() =>
                      void submit({
                        action: "saveRole",
                        role: rolePayload(item),
                        revision: item.revision,
                      })
                    }
                  >
                    {t("common.save")}
                  </Button>
                </div>
              }
            >
              {item.revision && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="text-danger-foreground"
                  disabled={!!draft || busy}
                  onClick={() => setConfirm({ kind: "delete", role: item })}
                >
                  {t("common.delete")}
                </Button>
              )}
            </PanelFooter>
            <ConfirmDialog
              open={!!confirm}
              title={t(
                confirm?.kind === "delete"
                  ? "acpRelay.roles.delete"
                  : "acpRelay.roles.discard",
              )}
              description={
                confirm?.kind === "delete"
                  ? confirm.role.name
                  : t("acpRelay.roles.unsaved")
              }
              confirmLabel={t(
                confirm?.kind === "delete"
                  ? "common.delete"
                  : "acpRelay.roles.drop",
              )}
              disabled={busy}
              destructive
              onCancel={() => setConfirm(null)}
              onConfirm={() => {
                if (!confirm) return;
                if (confirm.kind === "discard") {
                  reset();
                  openRole(confirm.destination);
                  return;
                }
                const { role } = confirm;
                if (
                  roles.find((r) => r.id === role.id)?.revision !==
                  role.revision
                ) {
                  setConfirm(null);
                  setError(t("acpRelay.roles.staleDraft"));
                  return;
                }
                void submit({
                  action: "deleteRole",
                  role: rolePayload(role),
                  revision: role.revision,
                });
              }}
            />
          </>
        ) : (
          <PanelBody className="grid content-center justify-items-center gap-3 text-sm text-text-secondary">
            {t("acpRelay.roles.intro")}
          </PanelBody>
        )}
      </Panel>
    </SplitWorkspace>
  );
}
function rolePayload(role: RelayRole) {
  const next = { ...role };
  delete next.available;
  if (role.members?.length) return { ...next, ...groupSettings };
  delete next.members;
  return next;
}

function Value({ field, value }: { field: string; value: unknown }) {
  const t = useT();
  let text: string;
  if (value === undefined || value === null) text = "—";
  else if (
    field === "approval" &&
    (value === "manual" || value === "caller" || value === "auto")
  )
    text = t(approvalLabel(value));
  else if (typeof value === "boolean")
    text = t(value ? "acpRelay.roles.enabled" : "acpRelay.roles.disabled");
  else if (typeof value === "string") text = value || '""';
  else if (field === "members" && Array.isArray(value))
    text = value.join(", ") || "—";
  else text = JSON.stringify(value);
  return (
    <span className="whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</span>
  );
}

function changeLabel(field: string, resource: ConfigChange["resource"]) {
  const labels: Record<string, string> = {
    caller: "roles.delegateAccess",
    members: "roles.members",
    executor: resource === "role" ? "roles.executor" : "roles.runAccess",
    skillId: "roles.skill",
    projects: "roles.projects",
    routes: "roles.editorRoutes",
    command: "command",
    args: "args",
    name: resource === "role" ? "roles.name" : "name",
    whenToUse: "roles.purpose",
    instructions: "roles.rolePrompt",
    model: "roles.model",
    effort: "roles.effort",
    mode: "roles.mode",
    approval: "roles.approval",
    enabled: "roles.enabled",
  };
  return labels[field] ? "acpRelay." + labels[field] : "";
}

// Show exactly what the desktop editor writer would change. A launcher
// cannot supply a fake file diff or mark a failed preview as safe to apply.
function useEditorPreview(entry?: ConfigChange) {
  const [result, setResult] = useState<{
    id: string;
    change?: RelayEditorChange;
    error?: string;
  }>();
  const id = entry?.changeId;
  const editor =
    entry?.status === "pending_approval" &&
    entry.operation === "editor" &&
    (entry.target === "zed" || entry.target === "jetbrains")
      ? entry.target
      : null;
  const routes = entry?.after?.routes;
  const routeKey = JSON.stringify(routes);
  useEffect(() => {
    if (!id || !editor || !Array.isArray(routes)) return;
    let active = true;
    applyRelayEditor(editor, routes, false)
      .then((change) => {
        if (active) setResult({ id, change });
      })
      .catch((e) => {
        if (active) setResult({ id, error: String(e) });
      });
    return () => {
      active = false;
    };
  }, [id, editor, routeKey]);
  const preview = result?.id === id ? result : undefined;
  return { editor, preview } as const;
}

function hasAutoApproval(change: ConfigChange) {
  return change.autoApproval || change.after?.approval === "auto";
}

function ApproveAllButton({
  pendingItems,
  busy,
  onApprove,
}: {
  pendingItems: ConfigChange[];
  busy: boolean;
  onApprove: () => void;
}) {
  const t = useT();
  const [confirmAll, setConfirmAll] = useState(false);
  const includesAccess = pendingItems.some((v) => v.resource === "access");
  const includesAuto = pendingItems.some(hasAutoApproval);
  const approveAll = t("acpRelay.roles.approveAll", {
    count: pendingItems.length,
  });
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={busy}
        onClick={() => {
          if (includesAccess || includesAuto) setConfirmAll(true);
          else onApprove();
        }}
      >
        {approveAll}
      </Button>
      <ConfirmDialog
        open={confirmAll}
        title={approveAll}
        tone="warning"
        description={
          <>
            {includesAccess && <p>{t("acpRelay.roles.batchAccess")}</p>}
            {includesAuto && <p>{t("acpRelay.roles.batchAuto")}</p>}
          </>
        }
        confirmLabel={approveAll}
        disabled={busy}
        onCancel={() => setConfirmAll(false)}
        onConfirm={() => {
          setConfirmAll(false);
          onApprove();
        }}
      />
    </>
  );
}

export function ACPConfigChanges({
  changes,
  busy,
  onAction,
}: {
  changes: ConfigChange[];
  busy: boolean;
  onAction: (a: RelayAction) => void;
}) {
  const t = useT();
  // Only the initial empty selection may follow the first pending proposal.
  // null means the reviewed proposal disappeared and requires a fresh click.
  const [selected, select] = useState<string | null>("");
  const [narrow, show] = useState(false);
  const pendingItems = changes.filter((v) => v.status === "pending_approval");
  // Editor writes require an individual review of the host-generated diff.
  const approvableItems = pendingItems.filter(
    (v) => !(v.resource === "access" && v.operation === "editor"),
  );
  const changeIds = approvableItems.map((v) => v.changeId);
  const entry =
    selected === ""
      ? (pendingItems[0] ?? changes[0])
      : changes.find((v) => v.changeId === selected);
  const entryId = entry?.changeId;
  useEffect(() => {
    if (selected === "" && entryId) select(entryId);
    else if (selected && !entryId) select(null);
  }, [entryId, selected]);
  const { editor, preview } = useEditorPreview(entry);
  if (!entry && selected === "")
    return <FormMessage>{t("acpRelay.roles.noChanges")}</FormMessage>;
  const pending = entry?.status === "pending_approval";
  const canApproveAll = !!entry && approvableItems.length > 1;
  const fields = Array.from(
    new Set([
      ...Object.keys(entry?.before ?? {}),
      ...Object.keys(entry?.after ?? {}),
    ]),
  );
  function badge(v: ConfigChange) {
    return (
      <StatusBadge
        tone={
          v.status === "applied"
            ? "positive"
            : v.status === "pending_approval"
              ? "pending"
              : v.status === "failed" || v.status === "conflict"
                ? "negative"
                : "neutral"
        }
      >
        {t("acpRelay.roles." + v.status)}
      </StatusBadge>
    );
  }
  return (
    <SplitWorkspace className={split} data-slot="acp-changes">
      <Panel className={cn(shell, narrow && "@max-[720px]:hidden")}>
        <PanelHeader
          size="sm"
          actions={
            canApproveAll && (
              <ApproveAllButton
                // A poll that changes the batch invalidates the open confirmation.
                key={JSON.stringify(changeIds)}
                pendingItems={approvableItems}
                busy={busy}
                onApprove={() =>
                  onAction({ action: "approveAllChanges", changeIds })
                }
              />
            )
          }
        >
          <h2 className={title}>
            {!canApproveAll && <Terminal className="size-4" />}
            <span className="truncate">{t("acpRelay.roles.changes")}</span>
          </h2>
        </PanelHeader>
        <PanelBody className="p-0">
          {!changes.length && (
            <FormMessage>{t("acpRelay.roles.noChanges")}</FormMessage>
          )}
          {changes.map((v) => (
            <DataRow asChild key={v.changeId}>
              <Button
                className={row}
                variant="ghost"
                aria-current={v === entry ? "true" : undefined}
                onClick={() => {
                  select(v.changeId);
                  show(true);
                }}
              >
                <span className="grid min-w-0 flex-1 gap-1">
                  <span className="truncate text-sm font-medium">
                    {v.target}
                  </span>
                  <span className={cn(sub, "truncate")}>
                    {v.client} · {v.resource} {v.operation}
                  </span>
                </span>
                {badge(v)}
              </Button>
            </DataRow>
          ))}
        </PanelBody>
      </Panel>
      <Panel className={cn(shell, !narrow && "@max-[720px]:hidden")}>
        <PanelHeader size="sm" actions={entry && badge(entry)}>
          <div className={title}>
            <Button
              size="icon-xs"
              variant="ghost"
              className="@[720px]/workspace-surface:hidden"
              aria-label={t("acpRelay.roles.back")}
              onClick={() => show(false)}
            >
              <ArrowLeft />
            </Button>
            <h2 className="truncate">
              {entry
                ? `${entry.client} · ${entry.target}`
                : t("acpRelay.roles.changes")}
            </h2>
          </div>
        </PanelHeader>
        {!entry ? (
          <PanelBody>
            <FormMessage tone="warning">
              {t("acpRelay.roles.changeUnavailable")}
            </FormMessage>
          </PanelBody>
        ) : (
          <PanelBody key={entry.changeId} className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <code className="text-xs break-all">
                astrlink-acp {entry.resource} {entry.operation} {entry.target}
              </code>
              <span className={sub}>
                {new Date(entry.created).toLocaleString()}
              </span>
            </div>
            {entry.error && (
              <FormMessage tone="error">{entry.error}</FormMessage>
            )}
            {pending && (
              <FormMessage tone="warning">
                {hasAutoApproval(entry) && (
                  <strong className="block">
                    {t("acpRelay.roles.autoWarning")}
                  </strong>
                )}
                {t(
                  entry.operation === "editor"
                    ? "acpRelay.roles.editorWarning"
                    : entry.resource === "access" &&
                        entry.after?.executor === false &&
                        entry.before?.executor === true
                      ? "acpRelay.roles.pauseWarning"
                      : "acpRelay.roles.changeWarning",
                )}
              </FormMessage>
            )}
            <Panel>
              <Table className="table-fixed text-xs">
                <TableHeader className="bg-muted/40">
                  <TableRow>
                    {["param", "before", "after"].map((k) => (
                      <TableHead key={k} className="whitespace-normal">
                        {t("acpRelay.roles." + k)}
                      </TableHead>
                    ))}
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {fields.map((k) => (
                    <TableRow key={k}>
                      <TableCell className={tableCell}>
                        {changeLabel(k, entry.resource)
                          ? t(changeLabel(k, entry.resource))
                          : k}
                      </TableCell>
                      <TableCell className={tableCell}>
                        <Value field={k} value={entry.before?.[k]} />
                      </TableCell>
                      <TableCell
                        className={cn(tableCell, "font-medium text-primary")}
                      >
                        <Value field={k} value={entry.after?.[k]} />
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </Panel>
            {editor &&
              (preview?.change ? (
                <FileDiff
                  path={preview.change.path}
                  lines={changeDiff(editor, preview.change)}
                />
              ) : preview?.error ? (
                <FormMessage tone="error">{preview.error}</FormMessage>
              ) : (
                <p className={sub}>{t("common.checking")}</p>
              ))}
            {!!entry.activeTasks && (
              <p className={sub}>
                {t("acpRelay.roles.active", { count: entry.activeTasks })}
              </p>
            )}
            {!!entry.affected?.length && (
              <p className="text-xs break-words text-text-secondary">
                {t("acpRelay.roles.affected")} · {entry.affected.join(", ")}
              </p>
            )}
            <p className={cn(sub, "break-all")}>{entry.changeId}</p>
          </PanelBody>
        )}
        {pending && (
          <PanelFooter
            className="py-2"
            actions={
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  onClick={() =>
                    onAction({
                      action: "rejectChange",
                      changeId: entry.changeId,
                    })
                  }
                >
                  {t("acpRelay.roles.reject")}
                </Button>
                <Button
                  disabled={busy || (!!editor && !preview?.change)}
                  size="sm"
                  onClick={() =>
                    onAction({
                      action: "approveChange",
                      changeId: entry.changeId,
                    })
                  }
                >
                  {t("acpRelay.roles.approve")}
                </Button>
              </div>
            }
          />
        )}
      </Panel>
    </SplitWorkspace>
  );
}

export function RoleReceipt({
  run,
  roles,
  onRole,
}: {
  run: RoleRun;
  roles?: RelayRole[];
  onRole?: (id: string) => void;
}) {
  const t = useT();
  const saved = roles?.find((r) => r.id === run.id);
  const group = roles?.find((r) => r.id === run.groupId);
  const groupLabel = run.groupName && (
    <>
      <Boxes aria-hidden="true" />
      <span className="truncate">{run.groupName}</span>
    </>
  );
  return (
    <section data-slot="acp-role-receipt" className="min-w-0 space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <ShieldCheck className="size-4" />
        {saved && onRole ? (
          <Button
            type="button"
            size="sm"
            variant="secondary"
            className="max-w-full"
            onClick={() => onRole(run.id)}
            title={t("acpRelay.roles.openCurrent")}
          >
            <span className="truncate">{run.name}</span>
            <ChevronRight />
          </Button>
        ) : (
          <h3 className="break-all text-sm font-semibold">{run.name}</h3>
        )}
        {groupLabel &&
          (group && onRole ? (
            <Button
              size="xs"
              variant="outline"
              className="max-w-full"
              title={t("acpRelay.roles.openCurrent")}
              onClick={() => onRole(group.id)}
            >
              {groupLabel}
            </Button>
          ) : (
            <Badge variant="secondary" className="max-w-full">
              {groupLabel}
            </Badge>
          ))}
        <span className={sub}>{run.executor}</span>
        <Badge variant="secondary">
          {t("acpRelay.roles." + run.selection)}
        </Badge>
        <StatusBadge
          tone={
            run.state === "verified"
              ? "positive"
              : run.state === "blocked"
                ? "negative"
                : "pending"
          }
        >
          {t(
            run.state === "verified" &&
              !Object.values(run.requested).some(Boolean)
              ? "acpRelay.roles.inherit"
              : "acpRelay.roles." + run.state,
          )}
        </StatusBadge>
      </div>
      {run.reason && <p className="text-sm break-words">{run.reason}</p>}
      {run.error && <FormMessage tone="error">{run.error}</FormMessage>}
      {!!run.candidates?.length && (
        <HelpDisclosure
          title={t("acpRelay.roles.atDispatch") + " · " + run.candidates.length}
        >
          <div className="grid gap-2">
            {run.candidates.map((candidate) => {
              const active = roles?.find(
                (r) =>
                  r.id === candidate.id && r.revision === candidate.revision,
              );
              return (
                <div key={candidate.id} className="grid gap-1 break-words">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-medium text-foreground">
                      {candidate.name}
                    </span>
                    {(run.groupId ?? run.id) === candidate.id && (
                      <StatusBadge tone="positive">
                        {t("acpRelay.roles.chosen")}
                      </StatusBadge>
                    )}
                    {active ? (
                      <span>
                        {[
                          active.executor,
                          active.model,
                          active.effort,
                          active.mode,
                        ]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    ) : (
                      <code>{candidate.id}</code>
                    )}
                  </div>
                  {active && <span>{active.whenToUse}</span>}
                </div>
              );
            })}
          </div>
        </HelpDisclosure>
      )}
      {run.approval && (
        <span className={sub}>
          {t("acpRelay.roles.approval")} · {t(approvalLabel(run.approval))}
        </span>
      )}
      <Panel>
        <Table className="table-fixed text-xs">
          <TableHeader className="bg-muted/40">
            <TableRow>
              {["param", "configured", "requested", "reported"].map((h) => (
                <TableHead key={h} className={cell}>
                  {t("acpRelay.roles." + h)}
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {(["model", "effort", "mode"] as const).map((k) => (
              <TableRow key={k}>
                <TableCell className={tableCell}>
                  {t("acpRelay.roles." + k)}
                </TableCell>
                <TableCell className={tableCell}>
                  {run.configured[k] || t("acpRelay.roles.inherit")}
                </TableCell>
                <TableCell className={tableCell}>
                  {run.requested[k] || t("acpRelay.roles.inherit")}
                </TableCell>
                <TableCell
                  className={cn(
                    tableCell,
                    run.state === "blocked" &&
                      run.requested[k] &&
                      run.requested[k] !== run.reported[k] &&
                      "text-danger-foreground",
                  )}
                >
                  {run.reported[k] || "—"}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Panel>
    </section>
  );
}
