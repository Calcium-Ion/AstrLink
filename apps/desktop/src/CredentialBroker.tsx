import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { CopyValueButton } from "@/components/CopyableValue";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { HelpPopover } from "@/components/HelpPopover";
import { LoadingState } from "@/components/LoadingState";
import { Panel, PanelBody, PanelHeader } from "@/components/Panel";
import { ScrollWorkspace } from "@/components/ScrollWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import { Hourglass, Key, LockKeyhole, ShieldCheck } from "@/components/icons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { i18n, useT } from "./i18n";
import { PageHeader } from "./PageHeader";
import type { BrokerState } from "./native-host/bindings";
import { invoke } from "./native-host/core";
import { listen, type UnlistenFn } from "./native-host/event";

function message(error: unknown) {
  const key = "broker.errors." + String(error);
  return i18n.t(i18n.exists(key) ? key : "broker.errors.failed");
}

// Subscribe before taking a snapshot, including on a main window recreated
// from the tray. This subscription only refreshes history, pending summary
// and active grants — never credentials.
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

function useLiveNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active]);
  return now;
}

function clock(ms: number) {
  return new Date(ms).toLocaleTimeString();
}

function formatCountdown(remainingMs: number) {
  const totalSeconds = Math.max(0, Math.ceil(remainingMs / 1000));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, "0")}`;
}

const managerApp = (name: string) =>
  !["manual", "keychain", "onepassword"].includes(name);
const sourceLabel = (name: string) =>
  managerApp(name)
    ? name === "Passwords"
      ? i18n.t("broker.passwords")
      : name
    : i18n.t("broker." + name);
const headerLabel = (scheme: BrokerState["grants"][number]["scheme"]) =>
  scheme === "fields"
    ? i18n.t("broker.customFields")
    : {
        placeholder: i18n.t("broker.placeholder"),
        bearer: "Authorization · Bearer",
        basic: "Authorization · Basic",
        "api-key": "X-API-Key",
      }[scheme];
const targetLabel = (host: string) =>
  host === "placeholder" || host === "process" || host === "terminal"
    ? i18n.t("broker." + host)
    : host;

function PendingBanner({
  pending,
  now,
}: {
  pending: NonNullable<BrokerState["pending"]>;
  now: number;
}) {
  const t = useT();
  const [opening, setOpening] = useState(false);
  const [error, setError] = useState("");
  const remaining = Math.max(0, pending.expires - now);
  const urgent = remaining <= 30_000;
  const unknown = !pending.agent;
  const localKind = Boolean(pending.kind);
  const targetText = localKind
    ? targetLabel(pending.host || pending.kind || "")
    : `https://${pending.host}`;

  const openWindow = async () => {
    setOpening(true);
    setError("");
    try {
      await invoke("credential_broker_open_pending");
    } catch (err) {
      setError(message(err));
    } finally {
      setOpening(false);
    }
  };

  return (
    <Panel
      className={cn(
        "border p-3",
        unknown
          ? "border-destructive/35 bg-danger-wash/60"
          : "border-primary/25 bg-accent/60",
      )}
      data-testid="broker-pending-banner"
    >
      <div className="flex flex-wrap items-center gap-3">
        <span
          aria-hidden="true"
          className={cn(
            "flex size-7 shrink-0 items-center justify-center rounded-md text-xs font-bold",
            unknown
              ? "bg-danger-wash text-danger-foreground"
              : "bg-primary/15 text-primary",
          )}
        >
          {unknown ? "!" : pending.agent!.trim().charAt(0).toUpperCase()}
        </span>
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <strong
              className={cn(
                "text-sm",
                unknown ? "text-danger-foreground" : "text-accent-foreground",
              )}
            >
              {unknown
                ? t("broker.pendingUnknownTitle")
                : t("broker.pendingTitle", { agent: pending.agent })}
            </strong>
            {pending.expires > 0 && (
              <Badge
                variant="secondary"
                className={cn(
                  "gap-1 font-mono text-[11px] tabular-nums",
                  urgent && "bg-warning-wash text-warning-foreground",
                )}
              >
                <Hourglass className="size-3" aria-hidden="true" />
                {formatCountdown(remaining)}
              </Badge>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-text-secondary">
            <code className="break-all font-medium text-foreground">
              {targetText}
            </code>
            <Badge variant="outline" className="text-[11px]">
              {pending.kind
                ? targetLabel(pending.kind)
                : headerLabel(pending.scheme)}
            </Badge>
            {pending.field_count ? (
              <span>
                {t("broker.pendingFields", { count: pending.field_count })}
              </span>
            ) : null}
          </div>
          <p className="text-xs text-muted-foreground">
            {t("broker.pendingHint")}
          </p>
        </div>
        <Button size="sm" disabled={opening} onClick={() => void openWindow()}>
          {t("broker.pendingOpen")}
        </Button>
      </div>
      {error && (
        <FormMessage className="mt-2" tone="error">
          {error}
        </FormMessage>
      )}
    </Panel>
  );
}

function ActiveGrantsPanel({
  grants,
  now,
  reload,
}: {
  grants: BrokerState["grants"];
  now: number;
  reload: () => Promise<void>;
}) {
  const t = useT();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");

  const active = useMemo(
    () => grants.filter((g) => g.expires > now),
    [grants, now],
  );

  const revoke = async (id: string) => {
    setBusy(id);
    setError("");
    try {
      await invoke("credential_broker_revoke", { id });
      await reload();
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy("");
    }
  };

  const revokeAll = async () => {
    setBusy("__all__");
    setError("");
    try {
      for (const g of active) {
        await invoke("credential_broker_revoke", { id: g.id });
      }
      await reload();
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy("");
    }
  };

  if (active.length === 0) return null;

  return (
    <Panel className="shrink-0">
      <PanelHeader
        size="sm"
        icon={<Key />}
        actions={
          active.length > 1 ? (
            <Button
              size="xs"
              variant="ghost"
              className="text-danger-foreground"
              disabled={!!busy}
              onClick={() => void revokeAll()}
            >
              {t("broker.revokeAll")}
            </Button>
          ) : null
        }
      >
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-semibold">{t("broker.active")}</h2>
          <Badge variant="secondary" className="tabular-nums">
            {active.length}
          </Badge>
        </div>
      </PanelHeader>
      <PanelBody className="divide-y p-0">
        {active.map((g) => {
          const remaining = Math.max(0, g.expires - now);
          return (
            <div
              key={g.id}
              className="flex flex-wrap items-center gap-3 px-3 py-2.5 text-xs"
            >
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-1.5">
                  <strong className="break-all font-mono text-sm">
                    {g.host}
                  </strong>
                  {g.reuse_path && (
                    <Badge
                      variant="secondary"
                      className="font-mono text-[11px]"
                    >
                      GET {g.reuse_path}
                    </Badge>
                  )}
                  <Badge variant="outline" className="text-[11px]">
                    {headerLabel(g.scheme)}
                  </Badge>
                </div>
                <p className="text-muted-foreground tabular-nums">
                  {g.session} ·{" "}
                  {t("broker.remaining", {
                    time: formatCountdown(remaining),
                  })}{" "}
                  · {t("broker.expires", { time: clock(g.expires) })}
                </p>
              </div>
              <Button
                size="xs"
                variant="outline"
                disabled={!!busy}
                onClick={() => void revoke(g.id)}
              >
                {t("broker.revoke")}
              </Button>
            </div>
          );
        })}
        {error && (
          <div className="p-3">
            <FormMessage tone="error">{error}</FormMessage>
          </div>
        )}
      </PanelBody>
    </Panel>
  );
}

const SCOPE_RULE_KEYS = ["clients", "uses", "privacy", "approval"] as const;

function ScopeRulesList() {
  const t = useT();
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-xs leading-relaxed">
      {SCOPE_RULE_KEYS.map((key) => (
        <Fragment key={key}>
          <dt className="text-muted-foreground">
            {t(`broker.rules.${key}.label`)}
          </dt>
          <dd className="text-foreground">{t(`broker.rules.${key}.value`)}</dd>
        </Fragment>
      ))}
    </dl>
  );
}

function ExampleCard({ compact = false }: { compact?: boolean }) {
  const t = useT();
  return (
    <Panel tone="inset" className={cn("space-y-1", compact ? "p-2.5" : "p-3")}>
      <div className="flex items-center justify-between gap-2">
        <strong className="text-xs text-foreground">{t("broker.ask")}</strong>
        <CopyValueButton
          className="-my-1 -mr-1 size-6 text-muted-foreground"
          copyLabel={t("broker.copyExample")}
          label={t("broker.ask")}
          value={t("broker.example")}
        />
      </div>
      <p
        className={cn(
          "select-text text-text-secondary",
          compact ? "text-xs" : "text-sm",
        )}
      >
        {t("broker.example")}
      </p>
    </Panel>
  );
}

function ScopePopoverContent({ state }: { state: BrokerState }) {
  const t = useT();
  const providers = state.sources.filter((name) => !managerApp(name));
  const managers = state.sources.filter(managerApp);
  return (
    <div className="space-y-3 text-xs leading-relaxed">
      <section className="space-y-1.5">
        <h3 className="font-semibold text-foreground">{t("broker.source")}</h3>
        <div className="flex flex-wrap gap-1.5">
          {providers.map((name) => (
            <StatusBadge key={name}>{sourceLabel(name)}</StatusBadge>
          ))}
        </div>
        {managers.length > 0 && (
          <p className="text-muted-foreground">
            {t("broker.shortcuts", {
              apps: managers.map(sourceLabel).join(" · "),
            })}
          </p>
        )}
      </section>
      <ExampleCard compact />
      <section className="space-y-1.5 border-t pt-3">
        <h3 className="font-semibold text-foreground">{t("broker.limits")}</h3>
        <ScopeRulesList />
      </section>
    </div>
  );
}

export function CredentialBrokerPanel({
  onInstall,
}: {
  onInstall?: () => void;
}) {
  const t = useT();
  const { value: state, error, reload } = useBroker();
  const hasTimers = Boolean(
    state?.pending || (state && state.grants.length > 0),
  );
  const now = useLiveNow(hasTimers);

  const header = (
    <PageHeader
      title={t("broker.tab")}
      description={state?.enabled ? t("broker.enabledIntro") : undefined}
      titleSuffix={
        state ? (
          <div className="flex items-center gap-1.5">
            <StatusBadge tone={state.enabled ? "positive" : "neutral"}>
              {t(state.enabled ? "broker.ready" : "broker.off")}
            </StatusBadge>
            {state.enabled && (
              <HelpPopover label={t("broker.helpAndExample")} size="wide">
                <ScopePopoverContent state={state} />
              </HelpPopover>
            )}
          </div>
        ) : undefined
      }
      actions={
        state?.enabled && onInstall ? (
          <Button variant="outline" size="xs" onClick={onInstall}>
            {t("broker.manage", {
              name: t("agentDebug.skills.astrlink-private-input.name"),
            })}
          </Button>
        ) : undefined
      }
      variant="compact"
    />
  );

  if (error) {
    return (
      <ScrollWorkspace header={header}>
        <EmptyState
          title={error}
          action={
            <Button variant="outline" onClick={() => void reload()}>
              {t("common.retry")}
            </Button>
          }
        />
      </ScrollWorkspace>
    );
  }

  if (!state) {
    return (
      <ScrollWorkspace header={header}>
        <LoadingState className="h-full" label={t("common.loading")} />
      </ScrollWorkspace>
    );
  }

  if (
    !state.enabled &&
    !state.pending &&
    state.grants.length === 0 &&
    state.receipts.length === 0
  ) {
    const providers = state.sources.filter((name) => !managerApp(name));
    const managers = state.sources.filter(managerApp);
    return (
      <ScrollWorkspace header={header} contentClassName="pb-4">
        <div className="mx-auto max-w-2xl">
          <Panel>
            <PanelHeader size="sm" icon={<Key />}>
              <h2 className="text-sm font-semibold">{t("broker.title")}</h2>
            </PanelHeader>
            <PanelBody className="space-y-4 text-xs leading-relaxed">
              <p className="text-text-secondary">{t("broker.intro")}</p>
              {onInstall && (
                <Button variant="default" size="sm" onClick={onInstall}>
                  {t("broker.install", {
                    name: t("agentDebug.skills.astrlink-private-input.name"),
                  })}
                </Button>
              )}
              <div className="grid gap-2">
                <strong>{t("broker.source")}</strong>
                <div className="flex flex-wrap gap-2">
                  {providers.map((name) => (
                    <StatusBadge key={name}>{sourceLabel(name)}</StatusBadge>
                  ))}
                </div>
                {managers.length > 0 && (
                  <p className="text-muted-foreground">
                    {t("broker.shortcuts", {
                      apps: managers.map(sourceLabel).join(" · "),
                    })}
                  </p>
                )}
              </div>
              <ExampleCard />
              <HelpDisclosure title={t("broker.limits")}>
                <ScopeRulesList />
              </HelpDisclosure>
            </PanelBody>
          </Panel>
        </div>
      </ScrollWorkspace>
    );
  }

  return (
    <ScrollWorkspace
      header={header}
      contentClassName="flex flex-col gap-3 pb-4"
    >
      {state.pending && <PendingBanner pending={state.pending} now={now} />}
      <ActiveGrantsPanel grants={state.grants} now={now} reload={reload} />
      <Panel className="flex min-h-0 flex-1 flex-col">
        <PanelHeader
          size="sm"
          icon={<ShieldCheck />}
          actions={
            <span className="text-xs text-muted-foreground">
              {t("broker.summaryHint")}
            </span>
          }
        >
          <h2 className="text-sm font-semibold">{t("broker.recent")}</h2>
        </PanelHeader>
        <PanelBody className="flex-1 p-0">
          {state.receipts.length === 0 ? (
            <div className="p-4">
              <EmptyState
                illustration={<LockKeyhole />}
                title={t("broker.waiting")}
                description={t("broker.waitingHint")}
              />
            </div>
          ) : (
            <ol className="divide-y text-xs">
              {state.receipts
                .slice()
                .reverse()
                .map((entry, index) => (
                  <li
                    key={`${entry.time}-${entry.host}-${index}`}
                    className="flex flex-wrap items-center gap-3 px-3 py-2.5"
                  >
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                        <strong className="break-all font-mono text-sm">
                          {targetLabel(entry.host)}
                        </strong>
                        {entry.path && (
                          <code className="break-all text-xs text-muted-foreground">
                            GET {entry.path}
                          </code>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-muted-foreground">
                        <span className="tabular-nums">
                          {clock(entry.time)}
                        </span>
                        {entry.agent && <span>· {entry.agent}</span>}
                        {entry.reused && (
                          <Badge variant="secondary" className="text-[10px]">
                            {t("broker.reused")}
                          </Badge>
                        )}
                        <span>· {t("broker.results." + entry.result)}</span>
                      </div>
                    </div>
                    <StatusBadge
                      tone={entry.status < 400 ? "positive" : "negative"}
                    >
                      {entry.status}
                    </StatusBadge>
                  </li>
                ))}
            </ol>
          )}
        </PanelBody>
      </Panel>
    </ScrollWorkspace>
  );
}
