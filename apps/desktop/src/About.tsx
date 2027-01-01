import { useEffect, useId, useState } from "react";
import { isDesktopHost } from "./native-host/core";
import { ActionGroup } from "@/components/ActionGroup";
import { Panel, PanelHeader } from "@/components/Panel";
import { SettingSwitchRow } from "@/components/SettingRow";
import { DataField, DataRow } from "@/components/DataRow";
import { Badge } from "@/components/ui/badge";
import { StatusBadge } from "@/components/StatusBadge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { Label } from "@/components/ui/label";
import { Progress } from "@/components/ui/progress";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  ArrowDown,
  ArrowUpRight,
  ChevronDown,
  RefreshCw,
  SlidersHorizontal,
} from "@/components/icons";
import { FormMessage } from "@/components/FormMessage";
import { MarkdownContent } from "@/components/MarkdownContent";
import { DisclosureRow } from "@/components/DisclosureRow";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { ScrollWorkspace } from "@/components/ScrollWorkspace";
import { cn } from "@/lib/utils";
import { PageHeader } from "./PageHeader";
import { LocalClientUpdates } from "./LocalClientUpdates";
import { openExternalURL } from "./bridge";
import {
  checkAppUpdate,
  downloadAppUpdate,
  getAppUpdateHistory,
  installAppUpdate,
  saveUpdatePreferences,
} from "./update-bridge";
import {
  localizeReleaseNotes,
  updateBusy,
  updateRetryWait,
  type UpdatePreferences,
  type UpdateRelease,
  type UpdateSnapshot,
} from "./update-model";
import { i18n, useLocale, useT } from "./i18n";
import { getAppBranding } from "./app-branding";
import { DevelopmentBadge } from "./components/DevelopmentBadge";

export function About({
  snapshot,
  onSnapshot,
  loadError,
  hasUnsavedChanges,
}: {
  snapshot: UpdateSnapshot;
  onSnapshot: (snapshot: UpdateSnapshot) => void;
  loadError: string | null;
  hasUnsavedChanges: () => boolean;
}) {
  const t = useT();
  const branding = getAppBranding();
  const id = useId();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirm, setConfirm] = useState(false);
  const [preferencesOpen, setPreferencesOpen] = useState<boolean | null>(null);
  const [now, setNow] = useState(() => Date.now());
  const native = isDesktopHost();
  const working = busy || updateBusy(snapshot);
  const retryWait = updateRetryWait(snapshot, now);
  const retryAt = snapshot.retry_at;
  useEffect(() => {
    if (!retryAt) return;
    setNow(Date.now());
    const timer = setInterval(() => {
      const current = Date.now();
      setNow(current);
      if (current >= Date.parse(retryAt)) clearInterval(timer);
    }, 1000);
    return () => clearInterval(timer);
  }, [retryAt]);
  const expanded = preferencesOpen ?? false;
  const mode = snapshot.install_capability?.mode ?? "manual_only";
  const idleHint =
    mode !== "unattended"
      ? mode
      : snapshot.preferences.auto_check
        ? "unattended"
        : "checks_off";
  const preferencesDisabled =
    !native || busy || snapshot.phase === "installing";

  async function run(action: () => Promise<UpdateSnapshot>) {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      onSnapshot(await action());
    } catch (error) {
      setError(error instanceof Error ? error.message : String(error));
    } finally {
      setBusy(false);
    }
  }
  function save(patch: Partial<UpdatePreferences>) {
    void run(() =>
      saveUpdatePreferences({ ...snapshot.preferences, ...patch }),
    );
  }
  function switchToMirror() {
    void run(async () => {
      await saveUpdatePreferences({
        ...snapshot.preferences,
        official_mirror: true,
      });
      return checkAppUpdate();
    });
  }
  async function open(url: string) {
    try {
      await openExternalURL(url);
    } catch (error) {
      setError(String(error));
    }
  }

  const progress = snapshot.total_bytes
    ? Math.min(100, (snapshot.downloaded_bytes / snapshot.total_bytes) * 100)
    : null;
  const canInstall =
    native &&
    !snapshot.development &&
    snapshot.install_supported &&
    snapshot.configured;
  const hasDownload =
    canInstall &&
    snapshot.release &&
    ["available", "error"].includes(snapshot.phase);
  const canRetryWithAnotherSource =
    hasDownload &&
    snapshot.phase === "error" &&
    (snapshot.error_code === "download" ||
      snapshot.error_code === "verification");
  const retrySource = snapshot.preferences.official_mirror
    ? "github"
    : "download_site";
  const ready = canInstall && snapshot.phase === "ready";
  const successful =
    snapshot.phase === "up_to_date" || snapshot.phase === "ready";
  const platform =
    (
      {
        macos: "macOS",
        windows: "Windows",
        linux: "Linux",
        browser: t("about.browser"),
      } as Record<string, string>
    )[snapshot.platform] ?? snapshot.platform;
  const arch =
    snapshot.arch === "aarch64"
      ? snapshot.platform === "macos"
        ? "Apple Silicon"
        : "ARM64"
      : snapshot.arch === "x86_64"
        ? "x64"
        : snapshot.arch;
  const device =
    snapshot.platform === "browser" || arch === "—"
      ? platform
      : `${platform} · ${arch}`;
  const notice = !native
    ? t("about.browserPreview")
    : snapshot.development
      ? t("about.development")
      : !snapshot.install_supported
        ? t("about.manualInstall")
        : !snapshot.configured
          ? t("about.unconfigured")
          : null;
  const checkButton = (
    <Button
      variant={snapshot.release ? "ghost" : "default"}
      size={snapshot.release ? "icon" : "default"}
      aria-label={t("about.check")}
      title={t("about.check")}
      disabled={!native || working || retryWait > 0}
      onClick={() => void run(checkAppUpdate)}
    >
      <RefreshCw
        aria-hidden="true"
        className={cn(
          snapshot.phase === "checking" && "motion-safe:animate-spin",
        )}
      />
      {snapshot.release ? null : t("about.check")}
    </Button>
  );

  return (
    <>
      <ScrollWorkspace
        className="gap-0"
        contentSlot="about-workspace"
        data-slot="about-page"
        header={<PageHeader title={t("about.title")} />}
      >
        {/* Center the column inside the full-width scrollport, so its scrollbar
            stays at the workspace edge like every other page. */}
        <div className="mx-auto flex w-full max-w-5xl flex-col gap-3">
          <Panel data-slot="about-update-panel">
            <PanelHeader
              className="flex-wrap items-center gap-3 px-5 py-4"
              actions={
                <>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() =>
                      void open("https://github.com/Calcium-Ion/AstrLink")
                    }
                  >
                    {t("about.project")}
                    <ArrowUpRight aria-hidden="true" />
                  </Button>
                  {!snapshot.release ? checkButton : null}
                </>
              }
            >
              <div
                className="flex items-center gap-4"
                aria-label={t("about.application")}
              >
                <img src={branding.logo} alt="" className="size-14 shrink-0" />
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <h2 className="text-xl font-semibold tracking-tight">
                      AstrLink
                    </h2>
                    {branding.development ? (
                      <DevelopmentBadge />
                    ) : snapshot.development ? (
                      <Badge variant="secondary">
                        {t("about.developmentBadge")}
                      </Badge>
                    ) : null}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                    <span>{device}</span>
                  </div>
                </div>
              </div>
            </PanelHeader>
            {/* Not PanelBody: its contained overscroll keeps the wheel from
                reaching the page scrollport even when it has nothing to scroll. */}
            <div
              className={cn("space-y-3 px-5 pt-3", snapshot.release && "pb-4")}
              data-slot="about-update-content"
            >
              <div
                className="grid grid-cols-2 gap-x-6 gap-y-4 @min-[640px]/workspace-surface:grid-cols-3"
                aria-live="polite"
              >
                <DataField
                  label={t("about.currentVersion")}
                  value={
                    <span className="font-mono text-xl font-medium">
                      {snapshot.current_version}
                    </span>
                  }
                />
                <DataField
                  label={t("about.latestVersion")}
                  value={
                    <span className="font-mono text-xl font-medium">
                      {snapshot.latest_version ??
                        snapshot.release?.version ??
                        "—"}
                    </span>
                  }
                />
                <DataField
                  className="col-span-2 @min-[640px]/workspace-surface:col-span-1"
                  label={t("about.updateStatus")}
                  value={
                    <StatusBadge
                      tone={
                        snapshot.phase === "error"
                          ? "negative"
                          : successful
                            ? "positive"
                            : working || snapshot.release
                              ? "pending"
                              : "neutral"
                      }
                    >
                      {t(`about.phase.${snapshot.phase}`)}
                    </StatusBadge>
                  }
                />
              </div>
              {loadError || error ? (
                <FormMessage tone="error">{loadError || error}</FormMessage>
              ) : null}
              {snapshot.error_code ? (
                <FormMessage tone="error">
                  <p>{t(`about.errors.${snapshot.error_code}`)}</p>
                  {retryWait > 0 ? (
                    <p>
                      {t("about.retryAt", { time: formatRetryWait(retryWait) })}
                    </p>
                  ) : null}
                  {snapshot.error_code === "rate_limit" &&
                  !snapshot.preferences.official_mirror ? (
                    <Button
                      variant="outline"
                      size="sm"
                      className="my-1.5"
                      disabled={!native || working}
                      onClick={switchToMirror}
                    >
                      {t("about.useOfficialMirror")}
                    </Button>
                  ) : null}
                  {snapshot.error_detail ? (
                    <details className="mt-1 text-xs">
                      <summary className="cursor-pointer">
                        {t("about.errorDetails")}
                      </summary>
                      <p className="mt-2 break-words">
                        {snapshot.error_detail}
                      </p>
                    </details>
                  ) : null}
                </FormMessage>
              ) : null}
              {snapshot.phase === "downloading" ? (
                <div className="space-y-2">
                  <Progress
                    value={progress}
                    aria-label={t("about.phase.downloading")}
                  />
                  <p className="font-mono text-xs text-muted-foreground">
                    {(snapshot.downloaded_bytes / 1024 / 1024).toFixed(1)} MB
                    {snapshot.total_bytes
                      ? ` / ${(snapshot.total_bytes / 1024 / 1024).toFixed(1)} MB`
                      : ""}
                  </p>
                  {snapshot.download_source ? (
                    <p className="text-xs text-muted-foreground">
                      {t("about.downloadSource.current", {
                        source: t(
                          `about.downloadSource.${snapshot.download_source}`,
                        ),
                      })}
                    </p>
                  ) : null}
                </div>
              ) : null}
              {snapshot.release ? (
                <div className="flex flex-wrap items-center gap-2">
                  {ready ? (
                    <Button disabled={working} onClick={() => setConfirm(true)}>
                      {t("about.install")}
                    </Button>
                  ) : null}
                  {hasDownload ? (
                    <Button
                      disabled={working || retryWait > 0}
                      onClick={() =>
                        void run(
                          [
                            "network",
                            "manifest",
                            "missing_artifact",
                            "rate_limit",
                          ].includes(snapshot.error_code ?? "")
                            ? checkAppUpdate
                            : downloadAppUpdate,
                        )
                      }
                    >
                      <ArrowDown aria-hidden="true" />
                      {t(
                        snapshot.phase === "error"
                          ? "about.retry"
                          : "about.download",
                      )}
                    </Button>
                  ) : null}
                  {canRetryWithAnotherSource ? (
                    <Button
                      variant="outline"
                      title={t("about.retryWithSourceHint")}
                      disabled={working || retryWait > 0}
                      onClick={() =>
                        void run(() => downloadAppUpdate(retrySource))
                      }
                    >
                      {t(`about.retryWithSource.${retrySource}`)}
                    </Button>
                  ) : null}
                  <ActionGroup className="ml-0 justify-start">
                    <Button
                      variant={canInstall ? "ghost" : "default"}
                      onClick={() => void open(snapshot.release!.url)}
                    >
                      {t("about.releasePage")}
                      <ArrowUpRight aria-hidden="true" />
                    </Button>
                    {checkButton}
                  </ActionGroup>
                </div>
              ) : null}
              <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 text-xs leading-relaxed text-muted-foreground">
                {notice ? <p>{notice}</p> : null}
                {snapshot.last_checked_at ? (
                  <p>
                    {t("about.lastChecked", {
                      time: new Date(snapshot.last_checked_at).toLocaleString(
                        undefined,
                        {
                          month: "short",
                          day: "numeric",
                          hour: "2-digit",
                          minute: "2-digit",
                        },
                      ),
                    })}
                  </p>
                ) : null}
              </div>
              <div className="-mx-5 border-t" data-slot="about-preferences">
                <Button
                  variant="ghost"
                  className="h-auto w-full justify-start gap-2 rounded-none px-5 py-2"
                  aria-label={t("about.preferences")}
                  aria-expanded={expanded}
                  aria-controls={`${id}-preferences`}
                  onClick={() => setPreferencesOpen(!expanded)}
                >
                  <SlidersHorizontal
                    aria-hidden="true"
                    className="text-muted-foreground"
                  />
                  <span className="text-sm font-medium">
                    {t("about.preferences")}
                  </span>
                  {!expanded ? (
                    <span className="ml-auto text-xs font-normal text-muted-foreground">
                      {t(`about.${snapshot.preferences.channel}`)}
                    </span>
                  ) : null}
                  <ChevronDown
                    aria-hidden="true"
                    className={cn(
                      "transition-transform",
                      expanded && "ml-auto rotate-180",
                    )}
                  />
                </Button>
                {expanded ? (
                  <div id={`${id}-preferences`} className="border-t">
                    <DataRow>
                      <div className="min-w-0 flex-1">
                        <Label
                          htmlFor={`${id}-channel`}
                          className="text-sm font-normal"
                        >
                          {t("about.channel")}
                        </Label>
                        <p className="mt-1 text-xs text-muted-foreground">
                          {t(
                            `about.channelHint.${snapshot.preferences.channel}`,
                          )}
                        </p>
                      </div>
                      <Select
                        value={snapshot.preferences.channel}
                        disabled={preferencesDisabled}
                        onValueChange={(channel) =>
                          save({
                            channel: channel as UpdatePreferences["channel"],
                          })
                        }
                      >
                        <SelectTrigger
                          id={`${id}-channel`}
                          aria-label={t("about.channel")}
                          className="w-28 shrink-0"
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="stable">
                            {t("about.stable")}
                          </SelectItem>
                          <SelectItem value="preview">
                            {t("about.preview")}
                          </SelectItem>
                        </SelectContent>
                      </Select>
                    </DataRow>
                    <DataRow>
                      <div className="min-w-0 flex-1">
                        <Label
                          htmlFor={`${id}-official-mirror`}
                          className="text-sm font-normal"
                        >
                          {t("about.officialMirror")}
                        </Label>
                        <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                          {t("about.preferenceHint.official_mirror")}
                        </p>
                      </div>
                      <Switch
                        id={`${id}-official-mirror`}
                        checked={snapshot.preferences.official_mirror}
                        disabled={preferencesDisabled}
                        onCheckedChange={(official_mirror) =>
                          save({ official_mirror })
                        }
                      />
                    </DataRow>
                    {(["auto_check", "auto_download"] as const).map((key) => (
                      <DataRow key={key}>
                        <div className="min-w-0 flex-1">
                          <Label
                            htmlFor={`${id}-${key}`}
                            className="text-sm font-normal"
                          >
                            {t(`about.${key}`)}
                          </Label>
                          <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                            {t(`about.preferenceHint.${key}`)}
                          </p>
                        </div>
                        <Switch
                          id={`${id}-${key}`}
                          checked={snapshot.preferences[key]}
                          disabled={preferencesDisabled}
                          onCheckedChange={(value) => save({ [key]: value })}
                        />
                      </DataRow>
                    ))}
                    <SettingSwitchRow
                      label={t("about.idle_auto_update")}
                      hint={t(`about.idleHint.${idleHint}`)}
                      checked={snapshot.preferences.idle_auto_update ?? false}
                      disabled={
                        preferencesDisabled ||
                        mode !== "unattended" ||
                        (!snapshot.preferences.auto_check &&
                          !snapshot.preferences.idle_auto_update)
                      }
                      onCheckedChange={(idle_auto_update) =>
                        save({ idle_auto_update })
                      }
                    />
                  </div>
                ) : null}
              </div>{" "}
              {snapshot.release ? (
                <ReleaseNotes
                  key={`${snapshot.release.url}-${snapshot.preferences.channel}-${snapshot.preferences.official_mirror}`}
                  release={snapshot.release}
                  checking={snapshot.phase === "checking"}
                />
              ) : null}
            </div>
          </Panel>
          <LocalClientUpdates compact={Boolean(snapshot.release)} />
        </div>
      </ScrollWorkspace>
      <ConfirmDialog
        open={confirm}
        title={t("about.install")}
        confirmLabel={t("about.install")}
        confirmDisabled={hasUnsavedChanges()}
        description={
          <>
            <p>{t("about.installHint")}</p>
            {hasUnsavedChanges() ? <p>{t("about.unsaved")}</p> : null}
          </>
        }
        onCancel={() => setConfirm(false)}
        onConfirm={() => {
          if (hasUnsavedChanges()) return;
          setConfirm(false);
          void run(installAppUpdate);
        }}
      />
    </>
  );
}

function ReleaseNotes({
  release,
  checking,
}: {
  release: UpdateRelease;
  checking: boolean;
}) {
  const t = useT();
  const locale = useLocale();
  const [history, setHistory] = useState<UpdateRelease[] | "loading" | "error">(
    "loading",
  );
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (checking) return;
    let active = true;
    getAppUpdateHistory(release.version).then(
      (entries) => {
        if (active) setHistory(entries);
      },
      () => {
        if (active) setHistory("error");
      },
    );
    return () => {
      active = false;
    };
  }, [release.version, checking, attempt]);

  return (
    <div className="space-y-3 border-t pt-4" data-slot="release-notes">
      <h4 className="text-xs font-medium text-muted-foreground">
        {t("about.releaseNotes")}
        {history === "loading" ? (
          <span role="status" className="ms-2 font-normal">
            {t("common.loading")}
          </span>
        ) : null}
      </h4>
      {Array.isArray(history) && history.length ? (
        <ul className="-mx-3 divide-y">
          {[release, ...history].map((entry, index) => {
            const date = entry.published_at
              ? Date.parse(entry.published_at)
              : NaN;
            return (
              <li key={entry.version}>
                <DisclosureRow
                  defaultOpen={index === 0 || history.length <= 2}
                  summary={
                    <span className="flex flex-wrap items-baseline gap-x-2">
                      <span className="break-all text-sm font-semibold">
                        v{entry.version}
                      </span>
                      {Number.isFinite(date) ? (
                        <span className="text-xs text-muted-foreground">
                          {new Date(date).toLocaleDateString(i18n.language)}
                        </span>
                      ) : null}
                    </span>
                  }
                >
                  <MarkdownContent
                    className="px-3 pb-3"
                    content={
                      localizeReleaseNotes(entry.notes, locale) ||
                      t("about.noNotes")
                    }
                  />
                </DisclosureRow>
              </li>
            );
          })}
        </ul>
      ) : (
        <MarkdownContent
          content={
            localizeReleaseNotes(release.notes, locale) || t("about.noNotes")
          }
        />
      )}
      {history === "error" ? (
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          {t("about.historyUnavailable")}
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setHistory("loading");
              setAttempt((n) => n + 1);
            }}
          >
            {t("common.retry")}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

function formatRetryWait(seconds: number) {
  const [value, unit] =
    seconds < 60
      ? [seconds, "second" as const]
      : seconds < 3600
        ? [Math.ceil(seconds / 60), "minute" as const]
        : [Math.ceil(seconds / 3600), "hour" as const];
  return new Intl.RelativeTimeFormat(i18n.language).format(value, unit);
}
