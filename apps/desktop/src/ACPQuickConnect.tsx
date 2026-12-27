import { useEffect, useId, useState } from "react";
import { pickTerminalDirectory, relayClient } from "./bridge";
import { useT } from "./i18n";
import {
  launcherSuffix,
  stdioClients,
  type RelayRole,
  type RelayStatus,
  type StdioPreset,
} from "./acp-relay-model";
import { routeReady, StatusLine } from "./ACPRelayStatus";
import type {
  ConnectionRequest,
  ConnectionStatus,
} from "./native-host/bindings";
import { ClientHostMark, clientHostName } from "@/components/ClientTypeIcon";
import { ChoiceCard } from "@/components/ChoiceCard";
import { DataRow } from "@/components/DataRow";
import { FilterSelect } from "@/components/FilterSelect";
import { FormMessage } from "@/components/FormMessage";
import { StatusBadge } from "@/components/StatusBadge";
import { Button } from "@/components/ui/button";
import { RadioGroup } from "@/components/ui/radio-group";
import {
  Bot,
  CircleCheck,
  Ellipsis,
  Link,
  LoaderCircle,
  MessageCircle,
  ShieldCheck,
} from "@/components/icons";

type Client = ConnectionRequest["client"];
type Mode = ConnectionRequest["mode"];
type Provider = NonNullable<ConnectionRequest["provider"]>;

export function ACPQuickConnect({
  status,
  refresh,
  onRoles,
  onAdvanced,
  busy,
  setBusy,
}: {
  status: RelayStatus;
  refresh: number;
  busy: boolean;
  setBusy: (value: boolean) => void;
  onRoles: () => void;
  onAdvanced: (client: StdioPreset) => void;
}) {
  const t = useT();
  const id = useId();
  const [mode, setMode] = useState<Mode>("mcp");
  const [selection, setSelection] = useState("");

  const roles = (status.roles ?? []).filter(
    (role) =>
      role.enabled &&
      role.available &&
      (mode === "mcp" ||
        (!role.members?.length &&
          status.agents.some(
            (route) =>
              route.id === role.executor &&
              routeReady(route) &&
              !route.projects?.length,
          ))),
  );
  const role = roles.find((item) => item.id === selection) ?? roles[0];
  const hasAutoApproval =
    mode === "mcp" &&
    role &&
    (role.approval === "auto" ||
      roles.some(
        (item) => role.members?.includes(item.id) && item.approval === "auto",
      ));
  const label = t(
    mode === "acp" ? "acpRelay.other.agent" : "acpRelay.mcp.roles",
  );
  return (
    <>
      <div className="grid min-w-0 gap-2 border-b px-4 py-3">
        <RadioGroup
          value={mode}
          disabled={busy}
          aria-label={t("acpRelay.guide.choose")}
          onValueChange={(value) => setMode(value === "mcp" ? "mcp" : "acp")}
          className="grid-cols-2 gap-0 rounded-md border"
        >
          {(["mcp", "acp"] as const).map((m) => (
            <ChoiceCard
              key={m}
              id={id + m}
              layout="compact"
              value={m}
              selected={mode === m}
              disabled={busy}
              className="h-auto min-h-8 gap-1.5 px-1.5 py-1 text-center whitespace-normal"
              label={t(
                m === "mcp" ? "acpRelay.quick.assist" : "acpRelay.quick.chat",
              )}
              icon={
                m === "mcp" ? (
                  <Bot className="size-4" />
                ) : (
                  <MessageCircle className="size-4" />
                )
              }
            />
          ))}
        </RadioGroup>
        {role ? (
          <FilterSelect
            label={label}
            ariaLabel={label}
            value={role.id}
            onChange={setSelection}
            disabled={busy}
            className="w-full"
            options={roles.map((item) => ({
              value: item.id,
              label: roles.some(
                (other) => other.id !== item.id && other.name === item.name,
              )
                ? item.name + " · " + item.id
                : item.name,
            }))}
          />
        ) : (
          <div className="flex items-center justify-between gap-1 text-xs text-text-secondary">
            {t(mode === "mcp" ? "acpRelay.mcp.empty" : "acpRelay.quick.single")}
            <Button
              variant="outline"
              size="sm"
              onClick={onRoles}
              disabled={busy}
            >
              {t("acpRelay.guide.roles")}
            </Button>
          </div>
        )}
        {hasAutoApproval && (
          <FormMessage tone="warning">
            {t("acpRelay.guide.approvals")}
          </FormMessage>
        )}
      </div>
      <ul>
        {stdioClients.map((client) => (
          <ConnectionRow
            key={client + mode}
            client={client}
            mode={mode}
            role={role}
            status={status}
            refresh={refresh}
            busy={busy}
            setBusy={setBusy}
            onAdvanced={() => onAdvanced(client)}
          />
        ))}
      </ul>
      <p className="flex items-center gap-1.5 border-y bg-muted/40 px-4 py-2 text-xs text-text-secondary">
        <ShieldCheck className="size-3.5 shrink-0" />
        {t("acpRelay.quick.backup")}
      </p>
    </>
  );
}

// Remember only the folder chosen for each local provider. Always re-read
// the underlying configuration before offering to undo an installation.
function lastProject(key: string) {
  try {
    return localStorage.getItem(key) ?? "";
  } catch {
    return "";
  }
}

function ConnectionRow({
  client,
  mode,
  role,
  status,
  refresh,
  busy,
  setBusy,
  onAdvanced,
}: {
  client: Client;
  mode: Mode;
  role?: RelayRole;
  status: RelayStatus;
  refresh: number;
  busy: boolean;
  setBusy: (value: boolean) => void;
  onAdvanced: () => void;
}) {
  const t = useT();
  const name = clientHostName(client);
  const [provider, setProvider] = useState<Provider>("codex");
  const [workspace, setWorkspace] = useState("");
  const isProject = client === "paseo" && mode === "mcp";
  const storageKey = (target: Provider) =>
    "astrlink:acp-project:" + status.instance + ":" + target;
  const [directory, setProject] = useState(() =>
    isProject ? lastProject(storageKey("codex")) : "",
  );
  const [saved, setSaved] = useState<ConnectionStatus>();
  const [failed, setFailed] = useState(false);
  const [pending, setPending] = useState(false);
  const [success, setSuccess] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const state = saved?.state;
  const missing = state === "missing" || state === "missingCLI";
  const linked = state === "connected";
  const linkedRole = status.roles?.find((item) => item.id === saved?.roleId);
  const roleName = linkedRole?.name || saved?.roleId || "";
  const workspaceList = saved?.workspaces ?? [];
  const unavailable = linked && (!linkedRole?.enabled || !linkedRole.available);
  const otherRole = linked && !!role && saved?.roleId !== role.id;
  const loading = !saved && !failed;
  const canConnect = state === "ready" || state === "project";

  useEffect(() => {
    let mounted = true;
    setFailed(false);
    setSaved(undefined);
    async function read() {
      try {
        const result = await relayClient({
          action: "status",
          client,
          mode,
          ...(client === "lody" ? { workspace } : {}),
          ...(isProject ? { provider, project: directory } : {}),
        });
        if (mounted) setSaved(result);
      } catch {
        if (mounted) setFailed(true);
      }
    }
    void read();
    return () => {
      mounted = false;
    };
  }, [
    client,
    mode,
    refresh,
    workspace,
    provider,
    isProject,
    directory,
    attempt,
  ]);

  async function change(pick = false) {
    if (busy) return;
    setBusy(true);
    setPending(true);
    setSuccess(false);
    setFailed(false);
    try {
      const chosen = pick
        ? await pickTerminalDirectory(directory || null)
        : directory;
      if (chosen === null) return;
      if (pick && directory) {
        setProject(chosen);
        return;
      }
      const result = await relayClient({
        action: linked ? "undo" : "connect",
        client,
        mode,
        roleId: linked ? saved?.roleId : role?.id,
        ...(client === "lody"
          ? { workspace: saved?.workspace ?? workspace }
          : {}),
        ...(isProject ? { provider, project: chosen } : {}),
      });
      if (isProject && chosen) {
        setProject(chosen);
        try {
          localStorage.setItem(storageKey(provider), chosen);
        } catch {
          /* Folder selection still works without storage. */
        }
      }
      setSaved(result);
      setSuccess(
        !linked && result.state === "connected" && result.roleId === role?.id,
      );
    } catch {
      setFailed(true);
    } finally {
      setPending(false);
      setBusy(false);
    }
  }

  const message = failed
    ? t("acpRelay.quick.error")
    : saved?.notice
      ? t("acpRelay.quick." + saved.notice)
      : unavailable
        ? t("acpRelay.quick.unavailable")
        : otherRole
          ? t("acpRelay.quick.change", { role: roleName })
          : state && !canConnect && !linked && state !== "workspace"
            ? t("acpRelay.quick." + state)
            : "";
  const action = linked
    ? t("acpRelay.quick.undo")
    : state === "project"
      ? t("acpRelay.quick.pick")
      : t("acpRelay.quick.connect");
  return (
    <DataRow asChild className="flex-wrap gap-x-2 gap-y-1.5">
      <li>
        <span className="flex size-6 shrink-0 items-center justify-center">
          <ClientHostMark clientHost={client} size={20} />
        </span>
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-medium">{name}</p>
          <div className="flex min-w-0 flex-wrap items-center gap-x-1 text-xs text-text-secondary">
            {client === "lody" && workspaceList.length > 0 && (
              <FilterSelect
                label=""
                className="h-6 max-w-full border-none px-0 text-xs shadow-none"
                ariaLabel={t("acpRelay.quick.workspace")}
                disabled={busy}
                value={saved?.workspace ?? ""}
                onChange={(value) => {
                  setSuccess(false);
                  setWorkspace(value);
                }}
                options={[
                  ...(!saved?.workspace
                    ? [{ value: "", label: t("acpRelay.quick.workspace") }]
                    : []),
                  ...workspaceList.map((w) => ({ value: w.id, label: w.name })),
                ]}
              />
            )}
            {isProject && !loading && !missing && (
              <>
                <FilterSelect
                  label=""
                  className="h-6 max-w-full border-none px-0 text-xs shadow-none"
                  disabled={busy}
                  ariaLabel={t("acpRelay.guide.paseoAgent")}
                  value={provider}
                  options={[
                    { value: "codex", label: "Codex" },
                    { value: "claude", label: "Claude Code" },
                  ]}
                  onChange={(value) => {
                    setSuccess(false);
                    setProvider(value === "claude" ? "claude" : "codex");
                    setProject(
                      lastProject(
                        storageKey(value === "claude" ? "claude" : "codex"),
                      ),
                    );
                  }}
                />
                {directory && (
                  <Button
                    size="xs"
                    variant="link"
                    className="h-6 min-w-0 max-w-full px-0 text-xs text-text-secondary"
                    title={directory}
                    onClick={() => void change(true)}
                    disabled={busy}
                  >
                    <span className="truncate">
                      {directory.split(/[\\/]/).filter(Boolean).pop() ||
                        directory}
                    </span>
                  </Button>
                )}
              </>
            )}
            {missing ? (
              <StatusLine line={{ tone: "neutral", text: message }} />
            ) : linked ? (
              <span className="max-w-full truncate">
                {roleName} · {t("acpRelay.quick.newChat")}
              </span>
            ) : client === "lody" && workspaceList.length > 0 ? (
              <span>{t("acpRelay.quick.shared")}</span>
            ) : state === "project" ? (
              <span>{t("acpRelay.quick.projectHint")}</span>
            ) : !message && !isProject && !loading ? (
              <span>{t("acpRelay.quick.local")}</span>
            ) : null}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {linked && (
            <StatusBadge
              tone={unavailable || saved?.notice ? "pending" : "positive"}
            >
              {t("acpRelay.quick.configured")}
            </StatusBadge>
          )}
          {loading ? (
            <LoaderCircle className="size-4 animate-spin text-text-secondary" />
          ) : failed ||
            state === "login" ||
            state === "catalog" ||
            state === "invalid" ||
            state === "conflict" ||
            state === "unavailable" ? (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => setAttempt((n) => n + 1)}
            >
              {t("common.retry")}
            </Button>
          ) : (
            (linked || canConnect) && (
              <Button
                size="sm"
                variant={linked || state === "project" ? "outline" : "default"}
                disabled={busy || (!linked && !role)}
                aria-label={action + " " + name}
                onClick={() => void change(state === "project")}
              >
                {pending ? (
                  <LoaderCircle className="animate-spin" />
                ) : (
                  !linked && <Link />
                )}
                {action}
              </Button>
            )
          )}
          <Button
            variant="ghost"
            size="icon-sm"
            disabled={busy}
            onClick={onAdvanced}
            title={t("acpRelay.quick.more")}
            aria-label={t("acpRelay.guide.open", { name })}
          >
            <Ellipsis />
          </Button>
        </div>
        {message && !missing && (
          <FormMessage
            className="basis-full"
            tone={state === "unsupported" ? "notice" : "warning"}
          >
            {message}
          </FormMessage>
        )}
        {success && linked && !message && (
          <div className="grid basis-full gap-1.5">
            <FormMessage tone="success" className="flex items-center gap-2">
              <CircleCheck className="size-4 shrink-0" />
              {mode === "acp"
                ? t("acpRelay.quick.directDone", {
                    name,
                    role: roleName + launcherSuffix(status.instance),
                  })
                : isProject
                  ? t(
                      provider === "codex"
                        ? "acpRelay.quick.codexDone"
                        : "acpRelay.quick.claudeDone",
                      { role: roleName },
                    )
                  : t("acpRelay.quick.done", { role: roleName })}
            </FormMessage>
            {mode === "mcp" && (
              <div className="grid gap-1.5 text-xs">
                <p className="text-text-secondary">
                  {t("acpRelay.quick.try", { name })}
                </p>
                <p className="rounded-md bg-accent px-3 py-2 text-accent-foreground select-text">
                  {t("acpRelay.quick.example", { role: roleName })}
                </p>
              </div>
            )}
          </div>
        )}
      </li>
    </DataRow>
  );
}
