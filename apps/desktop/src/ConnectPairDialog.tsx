import { useEffect, useRef, useState } from "react";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyableValue } from "@/components/CopyableValue";
import { Field } from "@/components/Field";
import { FormMessage } from "@/components/FormMessage";
import { QRCode } from "@/components/QRCode";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SettingSwitchRow } from "@/components/SettingRow";
import { ConnectRelayChoice } from "./ConnectRelayChoice";
import { SetupSteps } from "@/components/SetupSteps";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { RoleCards, ScopeFields } from "./ConnectScope";
import {
  cancelConnectPair,
  confirmConnectPair,
  updateConnectSettings,
  joinConnectWithPairUri,
  startConnectPairInvite,
  type ConnectMode,
} from "./connect-bridge";
import {
  customRelay,
  validRelayUrl,
  readyPair,
  parsePairUriPreview,
  rolePresetScope,
  scopeKeys,
  type ConnectRole,
  type ConnectSnapshot,
  type PairInviteView,
  type PairJoinView,
} from "./connect-model";
import { useT } from "./i18n";
import { activateConnect, connectFailure, refreshConnect } from "./use-connect";

export type PairMode = "invite" | "join";

export function ConnectPairDialog({
  snapshot,
  initialMode,
  connectionMode,
  initialRelay,
  onClose,
}: {
  snapshot: ConnectSnapshot;
  initialMode: PairMode;
  connectionMode: ConnectMode;
  initialRelay: string | null;
  onClose: () => void;
}) {
  const t = useT();
  const [mode, setMode] = useState(initialMode);
  const [role, setRole] = useState<ConnectRole>("primary");
  const [scope, setScope] = useState(() => rolePresetScope(role));
  const [uri, setUri] = useState("");
  const [attempt, setAttempt] = useState<{
    view: PairInviteView | PairJoinView;
    before: ConnectSnapshot;
  }>();
  const [ended, setEnded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<ReturnType<typeof connectFailure>>();
  const [relayDraft, setRelayDraft] = useState(initialRelay);
  const [confirmWrite, setConfirmWrite] = useState(
    snapshot.local_confirm_before_sync,
  );
  const [now, setNow] = useState(Date.now);
  const active = useRef(false);
  const mounted = useRef(false);
  const locked = useRef(false);
  const latest = useRef(snapshot);
  const preview = parsePairUriPreview(uri);
  const directOnly = snapshot.enabled
    ? !snapshot.transports.relay
    : connectionMode === "direct_only";
  const requiresRelay = preview && !preview.direct && directOnly;
  const chooseRelay = !snapshot.enabled && !directOnly && !preview?.direct;
  const relay = snapshot.enabled
    ? customRelay(snapshot.transports)
    : relayDraft;
  const validRelay =
    !chooseRelay || relay === null || validRelayUrl(relay.trim());
  const view = attempt?.view;
  const invite = view && "uri" in view ? view : undefined;
  const deadline = view?.expires_at;
  const seconds = deadline
    ? Math.max(0, Math.ceil((Date.parse(deadline) - now) / 1000))
    : 0;
  // The command response may precede the first host snapshot. Once the host
  // has answered again, its deadline identifies the single current attempt.
  const pending = snapshot.pending_pair;
  const replaced =
    !!attempt &&
    snapshot !== attempt.before &&
    pending?.expires_at !== deadline;
  const expired = ended || replaced || (!!view && !seconds);
  const candidate =
    view && "code" in view
      ? view
      : deadline && pending?.expires_at === deadline
        ? pending
        : null;
  const verifying = !expired && readyPair(candidate) ? candidate : null;
  const waiting = !!invite && !verifying && !expired;
  const step = verifying ? 2 : invite ? 1 : 0;
  const inviting = mode === "invite";
  const canInvite =
    snapshot.enabled &&
    (!snapshot.group_id || snapshot.local_role === "primary");
  const valid =
    expired ||
    !!verifying ||
    (!view &&
      (inviting ? canInvite : !!preview && !requiresRelay && validRelay));
  const submitLabel = verifying ? "confirm" : inviting ? "generate" : "connect";

  useEffect(() => {
    latest.current = snapshot;
    if (replaced) {
      // Do not cancel a newer attempt owned by the host.
      active.current = false;
      setAttempt(undefined);
      setEnded(true);
    }
  }, [snapshot, replaced]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      if (active.current)
        void cancelConnectPair().then(refreshConnect, () => {});
    };
  }, []);
  useEffect(() => {
    if (!deadline || expired) return;
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [deadline, expired]);
  useEffect(() => {
    if (!waiting) return;
    let reading = false;
    const timer = window.setInterval(async () => {
      if (reading || locked.current) return;
      reading = true;
      try {
        await refreshConnect();
      } finally {
        reading = false;
      }
    }, 1500);
    return () => window.clearInterval(timer);
  }, [waiting]);

  const reset = async (next: PairMode) => {
    if (locked.current) return;
    locked.current = true;
    setBusy(true);
    try {
      if (active.current) {
        await cancelConnectPair();
        active.current = false;
        await refreshConnect();
      }
      setAttempt(undefined);
      setEnded(false);
      setUri("");
      setFailure(undefined);
      setMode(next);
    } catch (error) {
      setFailure(connectFailure(error));
    } finally {
      setBusy(false);
      locked.current = false;
    }
  };
  const submit = async () => {
    if (locked.current) return;
    if (expired || (deadline && Date.parse(deadline) <= Date.now()))
      return reset(mode);
    if (!valid || waiting) return;
    locked.current = true;
    setBusy(true);
    setFailure(undefined);
    try {
      if (verifying) {
        if (!inviting) {
          try {
            const saved = await updateConnectSettings({
              local_confirm_before_sync: confirmWrite,
            });
            if (
              saved.pending_pair?.expires_at !== deadline ||
              saved.pending_pair?.code !== verifying.code
            ) {
              active.current = false;
              setEnded(true);
              return;
            }
            if (saved.local_confirm_before_sync !== confirmWrite) {
              setFailure("connect.failed");
              return;
            }
          } catch (error) {
            setFailure(connectFailure(error));
            return;
          }
          if (!mounted.current) return;
        }
        await confirmConnectPair(true);
        active.current = false;
        onClose();
        await refreshConnect();
        return;
      }
      if (!inviting) {
        setUri("");
        if (!snapshot.enabled) {
          await activateConnect(
            preview?.direct ? "direct_only" : connectionMode,
            relayDraft,
          );
          await refreshConnect();
          if (!mounted.current) return;
        }
        // A join may wait for its peer before the command resolves.
        active.current = true;
      }
      const result = inviting
        ? await startConnectPairInvite(role, scope)
        : await joinConnectWithPairUri(uri);
      if (!mounted.current) {
        await cancelConnectPair();
        await refreshConnect();
        return;
      }
      active.current = true;
      if (!inviting)
        setConfirmWrite(
          result.role === "restricted" ||
            latest.current.local_confirm_before_sync,
        );
      setAttempt({ view: result, before: latest.current });
      setNow(Date.now());
      void refreshConnect();
    } catch (error) {
      if (!mounted.current) return;
      active.current = false;
      setAttempt(undefined);
      setUri("");
      setFailure(connectFailure(error));
      await refreshConnect();
    } finally {
      setBusy(false);
      locked.current = false;
    }
  };
  const timer = (
    <span className="font-mono tabular-nums" role="timer">
      {t("connect.pair.expires", {
        time: `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`,
      })}
    </span>
  );

  return (
    <ConfirmDialog
      open
      scrollBody
      title={t("connect.add")}
      confirmDisabled={busy || !valid}
      pendingLabel={waiting ? t("connect.pair.waiting") : undefined}
      secondaryAction={
        waiting && (
          <Button
            variant="outline"
            disabled={busy}
            onClick={() => void reset("invite")}
          >
            {t("connect.pair.edit")}
          </Button>
        )
      }
      confirmLabel={
        busy
          ? t("common.processing")
          : expired
            ? t("common.retry")
            : t(`connect.pair.${submitLabel}`)
      }
      onConfirm={() => void submit()}
      onCancel={onClose}
      description={
        <div className="grid gap-3">
          <SegmentedControl
            label={t("connect.add")}
            value={mode}
            disabled={busy}
            onValueChange={(next: PairMode) => void reset(next)}
            options={[
              { value: "invite", label: t("connect.pair.invite") },
              { value: "join", label: t("connect.pair.join") },
            ]}
          />
          {inviting && (
            <SetupSteps
              label={t("connect.pair.invite")}
              current={step}
              completeLabel={t("common.confirm")}
              steps={["role", "scan", "verify"].map((key, i) => ({
                title: t(`connect.pair.${key}`),
                complete: i < step,
                disabled: busy || (i > 0 && i !== step),
              }))}
              onSelect={(i) => {
                if (i === 0 && step > 0) void reset("invite");
              }}
            />
          )}
          {expired ? (
            <FormMessage tone="warning">
              {t("connect.pair.expired")}
            </FormMessage>
          ) : verifying ? (
            <>
              <div className="flex flex-wrap items-center gap-2">
                <strong className="break-all text-sm">
                  {verifying.peer_name}
                </strong>
                {"platform" in verifying &&
                  typeof verifying.platform === "string" &&
                  verifying.platform}
                <Badge variant="accent">
                  {t(`connect.role.${verifying.role}`)}
                </Badge>
                {timer}
              </div>
              <p>
                {t("connect.pair.scope")} ·{" "}
                {scopeKeys
                  .filter((key) => verifying.scope[key])
                  .map((key) => t(`settings.sync.scope.${key}`))
                  .join(" · ")}
              </p>
              <output
                aria-label={t("connect.pair.code")}
                className="rounded-md bg-accent py-4 text-center font-mono text-2xl font-semibold tracking-widest text-accent-foreground"
              >
                {verifying.code}
              </output>
              <p>{t("connect.pair.compare")}</p>
              {!inviting && (
                <SettingSwitchRow
                  label={t("connect.confirmWrite")}
                  checked={confirmWrite}
                  disabled={busy}
                  onCheckedChange={setConfirmWrite}
                />
              )}
            </>
          ) : invite ? (
            <>
              <div className="grid items-center gap-2 sm:grid-cols-[auto_minmax(0,1fr)]">
                <div className="flex justify-center">
                  <QRCode label={t("connect.pair.scan")} value={invite.uri} />
                </div>
                <div className="grid gap-3">
                  <div className="flex items-center justify-between gap-2">
                    <Badge variant="accent">
                      {t(`connect.role.${invite.role}`)}
                    </Badge>
                    {timer}
                  </div>
                  <CopyableValue
                    label={t("connect.pair.uri")}
                    placeholder=""
                    value={invite.uri}
                    copyLabel={t("connect.pair.copy")}
                  />
                </div>
              </div>
              <p>{t("connect.pair.hint")}</p>
            </>
          ) : inviting ? (
            <>
              <RoleCards
                role={role}
                disabled={busy || !canInvite}
                onChange={(next) => {
                  setRole(next);
                  setScope(rolePresetScope(next));
                }}
              />
              <Field group label={t("connect.pair.scope")}>
                <ScopeFields
                  invite
                  scope={scope}
                  onChange={setScope}
                  disabled={busy || !canInvite}
                />
              </Field>
              {!canInvite && (
                <FormMessage>{t("connect.pair.enableFirst")}</FormMessage>
              )}
            </>
          ) : (
            <>
              <Field label={t("connect.pair.uri")}>
                <Textarea
                  autoComplete="off"
                  placeholder="astrlink://pair?…"
                  className="font-mono text-xs"
                  maxLength={512}
                  disabled={busy}
                  value={uri}
                  onChange={(e) => setUri(e.target.value.trim())}
                />
              </Field>
              {uri && !preview && (
                <FormMessage tone="error">
                  {t("connect.pair.invalid")}
                </FormMessage>
              )}
              {preview && (
                <p className="break-all">
                  {t(`connect.role.${preview.role}`)} · {preview.fingerprint}
                </p>
              )}
              {chooseRelay && (
                <ConnectRelayChoice
                  value={relayDraft}
                  savedUrl={snapshot.transports.custom_relay_url}
                  disabled={busy}
                  onChange={setRelayDraft}
                />
              )}
              {preview &&
                !preview.direct &&
                !requiresRelay &&
                relay &&
                validRelay && (
                  <p className="break-all">
                    {t("connect.custom")} · {relay}
                  </p>
                )}
              {requiresRelay && (
                <FormMessage tone="warning">
                  {t("connect.pair.relayOff")}
                </FormMessage>
              )}
              {!snapshot.enabled && preview && !requiresRelay && (
                <p>
                  {t(
                    preview.direct
                      ? "connect.start.directHint"
                      : "connect.start.officialHint",
                  )}
                </p>
              )}
            </>
          )}
          {failure && <FormMessage tone="error">{t(failure)}</FormMessage>}
        </div>
      }
    />
  );
}
