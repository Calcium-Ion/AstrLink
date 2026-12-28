import { useCallback, useEffect, useRef, useState } from "react";
import { ConfirmWindow } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { Field } from "@/components/Field";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { LoadingState } from "@/components/LoadingState";
import { Panel, PanelBody, PanelHeader } from "@/components/Panel";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import {
  ArrowUpRight,
  Key,
  LockKeyhole,
  ShieldCheck,
} from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { i18n, useT } from "./i18n";
import { PageHeader } from "./PageHeader";
import type {
  BrokerAnswer,
  BrokerApproval,
  BrokerChoice,
  BrokerState,
} from "./native-host/bindings";
import { invoke, isDesktopHost } from "./native-host/core";
import { getCurrentWindow } from "./native-host/window";
import { listen, type UnlistenFn } from "./native-host/event";
function message(error: unknown) {
  const key = "broker.errors." + String(error);
  return i18n.t(i18n.exists(key) ? key : "broker.errors.failed");
}

// Mirrors ui.CredentialApprovalPrefix. The native bridge verifies the
// calling window and request independently of this rendering decision.
export function isCredentialApprovalWindow() {
  return (
    isDesktopHost() &&
    getCurrentWindow().label.startsWith("credential-approval-")
  );
}

// Subscribe before taking a snapshot, including on a main window recreated
// from the tray. This subscription only refreshes history and active grants.
function useBroker() {
  const [value, setValue] = useState<BrokerState | null>(null);
  const [error, setError] = useState<string | null>(null);
  const version = useRef(0);
  const reload = useCallback(async () => {
    const current = ++version.current;
    try {
      const next = await invoke<BrokerState>("credential_broker_state");
      if (current === version.current) {
        setValue(next);
        setError(null);
      }
    } catch (err) {
      if (current === version.current) {
        setValue(null);
        setError(message(err));
      }
    }
  }, []);
  useEffect(() => {
    let stop: UnlistenFn | undefined;
    let disposed = false;
    void listen("credential-broker-changed", () => void reload())
      .then((unlisten) => {
        if (disposed) {
          unlisten();
          return;
        }
        stop = unlisten;
        void reload();
      })
      .catch((err) => {
        if (!disposed) setError(message(err));
      });
    return () => {
      disposed = true;
      version.current++;
      stop?.();
    };
  }, [reload]);
  return { value, error, reload };
}

function clock(ms: number) {
  return new Date(ms).toLocaleTimeString();
}

const managerApp = (name: string) =>
  !["manual", "keychain", "onepassword"].includes(name);
const sourceLabel = (name: string) =>
  managerApp(name)
    ? name === "Passwords"
      ? i18n.t("broker.passwords")
      : name
    : i18n.t("broker." + name);
const headerLabel = (scheme: BrokerApproval["scheme"]) =>
  scheme === "fields"
    ? i18n.t("broker.customFields")
    : {
        bearer: "Authorization · Bearer",
        basic: "Authorization · Basic",
        "api-key": "X-API-Key",
      }[scheme];

export function CredentialApprovalWindow() {
  const t = useT();
  const [pending, setPending] = useState<BrokerApproval | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let live = true;
    void invoke<BrokerApproval | null>("credential_broker_pending")
      .then((request) => {
        if (live) setPending(request);
      })
      .catch(() => {
        if (live) setFailed(true);
      });
    return () => {
      live = false;
    };
  }, []);
  if (failed)
    return (
      <EmptyState
        title={t("broker.errors.unavailable")}
        action={
          <Button
            variant="outline"
            onClick={() => void getCurrentWindow().close()}
          >
            {t("broker.deny")}
          </Button>
        }
      />
    );
  if (!pending)
    return (
      <LoadingState className="h-dvh w-full" label={t("common.loading")} />
    );
  return (
    <CredentialPrompt pending={pending} onSettled={() => setPending(null)} />
  );
}

function CredentialPrompt({
  pending,
  onSettled,
}: {
  pending: BrokerApproval;
  onSettled: () => void;
}) {
  const t = useT();
  const [source, setSource] = useState<BrokerAnswer["source"]>("manual");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [choices, setChoices] = useState<BrokerChoice[]>([]);
  const [choice, setChoice] = useState("");
  const [remember, setRemember] = useState(false);
  const [opened, setOpened] = useState("");
  // Uncontrolled inputs keep the value out of React state and snapshots.
  const secret = useRef<HTMLInputElement>(null);
  const username = useRef<HTMLInputElement>(null);
  const fields = pending.fields ?? [];
  const inputs = useRef<(HTMLInputElement | null)[]>([]);
  const selections = useRef<string[]>([]);
  const [generation, setGeneration] = useState(0);
  const basic = pending.scheme === "basic";
  const customOnly = pending.scheme === "fields";
  const clear = () => {
    if (secret.current) secret.current.value = "";
  };
  const choose = async (next: BrokerAnswer["source"]) => {
    clear();
    setSource(next);
    setError("");
    setOpened("");
    setChoice("");
    if (next !== "onepassword") return;
    setLoading(true);
    setChoices([]);
    try {
      const items = await invoke<BrokerChoice[]>("credential_broker_choices", {
        id: pending.id,
      });
      const matched = items.filter((item) => item.matched);
      setChoices([...matched, ...items.filter((item) => !item.matched)]);
      if (matched.length === 1) setChoice(matched[0].id);
      if (items.length === 0) setError(t("broker.noItems"));
    } catch (err) {
      setError(message(err));
    } finally {
      setLoading(false);
    }
  };
  const openManager = async (name: string) => {
    setError("");
    try {
      (
        secret.current ??
        inputs.current.find((input) => input?.type === "password")
      )?.focus();
      await invoke("credential_broker_open_manager", { id: pending.id, name });
      setOpened(name);
    } catch (err) {
      setError(message(err));
    }
  };
  const decide = async (allow: boolean) => {
    if (busy) return;
    const values = allow
      ? fields.map((field, i) =>
          field.type === "select"
            ? (selections.current[i] ?? "")
            : (inputs.current[i]?.value ?? ""),
        )
      : [];
    const answer: BrokerAnswer = {
      ...(values.length ? { values } : {}),
      remember: allow && remember && Boolean(pending.session),
      source: allow ? source : "deny",
      username: allow && basic ? (username.current?.value ?? "") : "",
      secret: allow && source === "manual" ? (secret.current?.value ?? "") : "",
      choice: allow && source === "onepassword" ? choice : "",
    };
    if (
      allow &&
      ((basic && !answer.username) ||
        (!customOnly && source === "manual" && !answer.secret) ||
        values.some(
          (value, i) =>
            !value.trim() ||
            value.trim() !== value ||
            (fields[i].type === "number" &&
              !/^-?[0-9]+(\.[0-9]+)?$/.test(value)),
        ))
    ) {
      setError(t("broker.errors.invalid_input"));
      return;
    }
    clear();
    if (username.current) username.current.value = "";
    for (const input of inputs.current) if (input) input.value = "";
    selections.current = [];
    setGeneration((n) => n + 1);
    setBusy(true);
    try {
      await invoke("credential_broker_decide", { id: pending.id, answer });
      onSettled();
    } catch (err) {
      setError(message(err));
      setBusy(false);
    }
  };
  const providers = pending.sources.filter((name) => !managerApp(name));
  const apps = pending.sources.filter(managerApp);
  return (
    <ConfirmWindow
      title={
        pending.agent
          ? t("broker.agentRequest", { agent: pending.agent })
          : t(
              customOnly
                ? "broker.needsFields"
                : basic
                  ? "broker.needsPassword"
                  : "broker.needsKey",
            )
      }
      disabled={busy}
      confirmDisabled={source === "onepassword" && (!choice || loading)}
      cancelLabel={t("broker.deny")}
      confirmLabel={t(remember ? "broker.allow15" : "broker.allow")}
      onCancel={() => void decide(false)}
      onConfirm={() => void decide(true)}
      description={
        <div className="grid min-w-0 gap-3 text-left [@media(max-height:680px)]:gap-2">
          <div className="grid gap-0.5">
            <span className="text-xs font-medium text-muted-foreground">
              {t("broker.reason")}
            </span>
            <p
              className="select-text text-sm leading-snug text-foreground [overflow-wrap:anywhere]"
              dir="auto"
            >
              {pending.reason}
            </p>
          </div>
          <Panel
            tone="inset"
            className="grid gap-1 p-3 [@media(max-height:680px)]:py-2"
          >
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-foreground">
              <LockKeyhole className="size-4 shrink-0" />
              <strong className="min-w-0 select-text break-all font-mono text-sm">
                https://{pending.host}
              </strong>
              {!customOnly && (
                <span className="ml-auto shrink-0 text-xs text-muted-foreground">
                  {headerLabel(pending.scheme)}
                </span>
              )}
            </div>
            <code className="max-h-20 select-text overflow-y-auto break-all text-xs">
              GET {pending.resource}
            </code>
          </Panel>
          {pending.switch_account && pending.session && (
            <FormMessage tone="warning">
              {t("broker.switchAccount")}
            </FormMessage>
          )}
          {fields.map((field, i) => (
            <Field
              key={field.header}
              group={field.type === "select"}
              label={
                <span className="inline-flex max-w-full flex-wrap items-baseline gap-x-2 [overflow-wrap:anywhere]">
                  <bdi>{field.label}</bdi>
                  <code className="font-normal text-muted-foreground">
                    {field.header}
                  </code>
                  {field.hint && (
                    <bdi className="font-normal leading-snug text-muted-foreground [overflow-wrap:anywhere]">
                      {field.hint}
                    </bdi>
                  )}
                </span>
              }
            >
              {field.type === "select" ? (
                <Select
                  key={generation}
                  disabled={busy}
                  onValueChange={(value) => {
                    selections.current[i] = value;
                  }}
                >
                  <SelectTrigger
                    className="w-full min-w-0"
                    aria-label={field.label}
                  >
                    <SelectValue placeholder={t("broker.select")} />
                  </SelectTrigger>
                  <SelectContent>
                    {field.options?.map((value) => (
                      <SelectItem key={value} value={value}>
                        {value}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              ) : (
                <Input
                  ref={(element) => {
                    inputs.current[i] = element;
                  }}
                  disabled={busy}
                  autoComplete="off"
                  aria-label={field.label}
                  inputMode={field.type === "number" ? "decimal" : undefined}
                  type={field.type === "secret" ? "password" : "text"}
                  maxLength={
                    field.type === "secret"
                      ? 8192
                      : field.type === "number"
                        ? 64
                        : 512
                  }
                  placeholder={
                    field.type === "secret" ? t("broker.enter") : undefined
                  }
                />
              )}
            </Field>
          ))}
          {providers.length > 1 && (
            <div
              role="group"
              aria-label={t("broker.source")}
              className="flex flex-wrap gap-2"
            >
              {providers.map((name) => (
                <Button
                  type="button"
                  size="sm"
                  key={name}
                  aria-pressed={source === name}
                  variant={source === name ? "default" : "outline"}
                  disabled={busy || loading}
                  onClick={() => void choose(name as BrokerAnswer["source"])}
                >
                  {sourceLabel(name)}
                </Button>
              ))}
            </div>
          )}
          {basic && (
            <Field label={t("broker.username")}>
              <Input
                ref={username}
                disabled={busy}
                autoComplete="off"
                maxLength={512}
              />
            </Field>
          )}
          {source === "manual" && (
            <>
              {!customOnly && (
                <Field label={t(basic ? "broker.password" : "broker.key")}>
                  <Input
                    ref={secret}
                    type="password"
                    autoComplete="off"
                    disabled={busy}
                    maxLength={8192}
                    placeholder={t("broker.enter")}
                  />
                </Field>
              )}
              {apps.length > 0 &&
                (!customOnly ||
                  fields.some((field) => field.type === "secret")) && (
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-xs">{t("broker.open")}</span>
                    {apps.map((name) => (
                      <Button
                        key={name}
                        disabled={busy}
                        size="sm"
                        type="button"
                        variant="outline"
                        onClick={() => void openManager(name)}
                      >
                        {sourceLabel(name)}
                        <ArrowUpRight />
                      </Button>
                    ))}
                  </div>
                )}
              {opened && (
                <p>{t("broker.opened", { name: sourceLabel(opened) })}</p>
              )}
            </>
          )}
          {source === "onepassword" &&
            (loading ? (
              <LoadingState label={t("common.loading")} />
            ) : (
              <Field label={t("broker.item")} group hint={t("broker.itemHint")}>
                <Select value={choice} onValueChange={setChoice}>
                  <SelectTrigger
                    aria-label={t("broker.item")}
                    className="w-full min-w-0"
                  >
                    <SelectValue placeholder={t("broker.choose")} />
                  </SelectTrigger>
                  <SelectContent>
                    {choices.map((item) => (
                      <SelectItem key={item.id} value={item.id}>
                        {item.title} · {item.vault} ·{" "}
                        {t(item.matched ? "broker.match" : "broker.unlinked")}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
            ))}
          {source === "keychain" && <p>{t("broker.keychainHint")}</p>}
          {error && <FormMessage tone="error">{error}</FormMessage>}
          {pending.session && (
            <Label className="flex items-start gap-2 rounded-md border p-3 [@media(max-height:680px)]:py-2">
              <Checkbox
                checked={remember}
                disabled={busy}
                aria-label={t("broker.remember")}
                onCheckedChange={(value) => setRemember(value === true)}
              />
              <span className="min-w-0 space-y-1">
                <span className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
                  <strong className="text-xs">{t("broker.remember")}</strong>
                  <span className="text-xs font-normal text-muted-foreground">
                    {pending.session}
                  </span>
                </span>
                <span className="block break-all text-xs font-normal leading-relaxed text-muted-foreground">
                  {t(
                    pending.reuse_path?.endsWith("/*")
                      ? "broker.scope"
                      : "broker.exactScope",
                    {
                      path:
                        pending.reuse_path ?? pending.resource.split("?")[0],
                    },
                  )}
                </span>
              </span>
            </Label>
          )}
          <p className="text-xs leading-relaxed">
            {t(remember ? "broker.rememberWarning" : "broker.warning")}
          </p>
        </div>
      }
    />
  );
}

function ActiveGrants({
  grants,
  reload,
}: {
  grants: BrokerState["grants"];
  reload: () => Promise<void>;
}) {
  const t = useT();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const revoke = async (id: string) => {
    setBusy(id);
    try {
      await invoke("credential_broker_revoke", { id });
      await reload();
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy("");
    }
  };
  if (!grants.length) return null;
  return (
    <section className="mb-3 space-y-2 border-b pb-3 text-xs">
      <strong>{t("broker.active")}</strong>
      {grants.map((g) => (
        <div key={g.id} className="flex items-center gap-2">
          <div className="min-w-0 flex-1 leading-relaxed">
            <div className="break-all font-medium">{g.host}</div>
            <p className="text-muted-foreground">
              {g.session} · {headerLabel(g.scheme)}
            </p>
            <p className="text-muted-foreground">
              {t("broker.expires", { time: clock(g.expires) })}
            </p>
          </div>
          <Button
            size="sm"
            variant="outline"
            disabled={!!busy}
            onClick={() => void revoke(g.id)}
          >
            {t("broker.revoke")}
          </Button>
        </div>
      ))}
      {error && <FormMessage tone="error">{error}</FormMessage>}
    </section>
  );
}

export function CredentialBrokerPanel({
  onInstall,
}: {
  onInstall?: () => void;
}) {
  const t = useT();
  return (
    <div className="@container flex h-full min-h-0 flex-col overflow-hidden">
      <PageHeader title={t("broker.tab")} variant="compact" />
      <div className="min-h-0 flex-1">
        <BrokerContent onInstall={onInstall} />
      </div>
    </div>
  );
}

function BrokerContent({ onInstall }: { onInstall?: () => void }) {
  const t = useT();
  const { value: state, error, reload } = useBroker();
  if (error)
    return (
      <EmptyState
        title={error}
        action={
          <Button variant="outline" onClick={() => void reload()}>
            {t("common.retry")}
          </Button>
        }
      />
    );
  if (!state)
    return <LoadingState className="h-full" label={t("common.loading")} />;
  return (
    <SplitWorkspace className="auto-rows-max">
      <Panel className="flex min-h-0 flex-col">
        <PanelHeader
          size="sm"
          icon={<Key />}
          actions={
            <StatusBadge tone={state.enabled ? "positive" : "neutral"}>
              {t(state.enabled ? "broker.ready" : "broker.off")}
            </StatusBadge>
          }
        >
          <h2 className="text-sm font-semibold">{t("broker.title")}</h2>
        </PanelHeader>
        <PanelBody className="space-y-4 text-xs leading-relaxed">
          <p className="text-text-secondary">
            {t(state.enabled ? "broker.enabledIntro" : "broker.intro")}
          </p>
          {onInstall && (
            <Button
              variant={state.enabled ? "outline" : "default"}
              size="sm"
              onClick={onInstall}
            >
              {t(state.enabled ? "broker.manage" : "broker.install", {
                name: t("agentDebug.skills.api-authorization.name"),
              })}
            </Button>
          )}
          <div className="grid gap-2">
            <strong>{t("broker.source")}</strong>
            <div className="flex flex-wrap gap-2">
              {state.sources
                .filter((name) => !managerApp(name))
                .map((name) => (
                  <StatusBadge key={name}>{sourceLabel(name)}</StatusBadge>
                ))}
            </div>
            {state.sources.some(managerApp) && (
              <p className="text-muted-foreground">
                {t("broker.shortcuts", {
                  apps: state.sources
                    .filter(managerApp)
                    .map(sourceLabel)
                    .join(" · "),
                })}
              </p>
            )}
          </div>
          <Panel tone="inset" className="space-y-1 p-3">
            <strong>{t("broker.ask")}</strong>
            <p className="select-text text-sm">{t("broker.example")}</p>
          </Panel>
          <HelpDisclosure title={t("broker.limits")}>
            <p>{t("broker.filter")}</p>
            <p>{t("broker.reuseHint")}</p>
            <p>{t("broker.warning")}</p>
          </HelpDisclosure>
        </PanelBody>
      </Panel>
      <Panel className="flex min-h-0 flex-col">
        <PanelHeader size="sm" icon={<ShieldCheck />}>
          <h2 className="text-sm font-semibold">{t("broker.recent")}</h2>
        </PanelHeader>
        <PanelBody>
          <ActiveGrants grants={state.grants} reload={reload} />
          {state.receipts.length === 0 ? (
            <EmptyState
              illustration={<LockKeyhole />}
              title={t("broker.waiting")}
              description={t("broker.waitingHint")}
            />
          ) : (
            <ol className="divide-y text-xs">
              {state.receipts
                .slice()
                .reverse()
                .map((entry, index) => (
                  <li
                    key={entry.time + "-" + index}
                    className="grid grid-cols-[1fr_auto] items-center gap-1 py-3"
                  >
                    <strong className="break-all">{entry.host}</strong>
                    <StatusBadge
                      tone={entry.status < 400 ? "positive" : "negative"}
                    >
                      {entry.status}
                    </StatusBadge>
                    <span className="col-span-2 text-muted-foreground">
                      {clock(entry.time)} ·{" "}
                      {entry.reused && t("broker.reused") + " · "}
                      {t("broker.results." + entry.result)}
                    </span>
                  </li>
                ))}
            </ol>
          )}
        </PanelBody>
      </Panel>
    </SplitWorkspace>
  );
}
