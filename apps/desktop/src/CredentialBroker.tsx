import { useCallback, useEffect, useRef, useState } from "react";
import { EmptyState } from "@/components/EmptyState";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { LoadingState } from "@/components/LoadingState";
import { Panel, PanelBody, PanelHeader } from "@/components/Panel";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { StatusBadge } from "@/components/StatusBadge";
import { Key, LockKeyhole, ShieldCheck } from "@/components/icons";
import { Button } from "@/components/ui/button";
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
const headerLabel = (scheme: BrokerState["grants"][number]["scheme"]) =>
  scheme === "fields"
    ? i18n.t("broker.customFields")
    : {
        placeholder: i18n.t("broker.placeholder"),
        bearer: "Authorization · Bearer",
        basic: "Authorization · Basic",
        "api-key": "X-API-Key",
      }[scheme];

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
                name: t("agentDebug.skills.astrlink-private-input.name"),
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
                    <strong className="break-all">
                      {entry.host === "placeholder" ||
                      entry.host === "process" ||
                      entry.host === "terminal"
                        ? t("broker." + entry.host)
                        : entry.host}
                    </strong>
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
