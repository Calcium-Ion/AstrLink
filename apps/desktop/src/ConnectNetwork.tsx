import { useState } from "react";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { Field } from "@/components/Field";
import { Panel, PanelBody, PanelFooter, PanelHeader } from "@/components/Panel";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SettingSwitchRow } from "@/components/SettingRow";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  disableConnect,
  manualConnectRekey,
  updateConnectSettings,
} from "./connect-bridge";
import {
  mailboxActive,
  relayOnlyPeers,
  validRelayUrl,
  type ConnectSettingsPatch,
} from "./connect-model";
import { SelfHostRelayGuide } from "./ConnectRelayChoice";
import { activateConnect, type ConnectActions } from "./use-connect";
import { useT } from "./i18n";

type Confirmation = "turnOff" | "rekey" | "disable" | "custom" | "official";

export function ConnectNetwork({
  snapshot,
  busy,
  transportBusy,
  forgetBusy,
  run,
  onOpenSyncSettings,
}: ConnectActions & {
  transportBusy: boolean;
  forgetBusy: boolean;
  onOpenSyncSettings?: () => void;
}) {
  const t = useT();
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null);
  const [url, setUrl] = useState("");
  const { transports } = snapshot;
  const patch = (settings: ConnectSettingsPatch) =>
    run(() => updateConnectSettings(settings));
  const mode = transports.relay_mode || "official";
  const editRelay = (next: "official" | "custom") => {
    setUrl(transports.custom_relay_url);
    setConfirmation(next);
  };
  const relayNames = relayOnlyPeers(snapshot)
    .map((peer) => peer.name)
    .join(" · ");
  const apply = async () => {
    let success = false;
    switch (confirmation) {
      case "custom":
        success = await patch({
          relay_mode: "custom",
          custom_relay_url: url.trim(),
        });
        break;
      case "official":
        success = await patch({ relay_mode: "official" });
        break;
      case "turnOff":
        success = await patch({ relay: false });
        break;
      case "disable":
        success = await run(() => disableConnect(true));
        break;
      case "rekey":
        success = await run(() => manualConnectRekey());
        break;
    }
    if (success) setConfirmation(null);
  };
  return (
    <PanelBody className="h-full p-0">
      <div className="grid items-start gap-3 @[700px]/workspace-surface:grid-cols-2">
        <div className="grid min-w-0 gap-3">
          <Panel>
            <PanelHeader size="sm">
              <strong>{t("connect.policy")}</strong>
            </PanelHeader>
            <SettingSwitchRow
              label={t("connect.autoSync")}
              checked={snapshot.auto_sync_on_save}
              disabled={busy}
              onCheckedChange={(auto_sync_on_save) =>
                void patch({ auto_sync_on_save })
              }
            />
            <SettingSwitchRow
              label={t("connect.mailbox")}
              checked={mailboxActive(snapshot)}
              hint={t(
                transports.relay ? "connect.mailboxHint" : "connect.needsRelay",
              )}
              disabled={busy || !transports.relay}
              onCheckedChange={(sync_box_enabled) =>
                void patch({ sync_box_enabled })
              }
            />
            <PanelFooter className="px-2 py-1">
              <Button
                size="sm"
                variant="link"
                onClick={onOpenSyncSettings}
                disabled={!onOpenSyncSettings}
              >
                {t("connect.settings.link")}
              </Button>
            </PanelFooter>
          </Panel>
          <Panel>
            <PanelHeader size="sm">
              <strong>{t("connect.routes")}</strong>
            </PanelHeader>
            <SettingSwitchRow
              label={t("connect.lan")}
              checked={transports.lan}
              disabled={busy}
              onCheckedChange={(lan) => void patch({ lan })}
            />
            <SettingSwitchRow
              label={t("connect.route.tailscale")}
              checked={transports.tailscale}
              disabled={busy}
              onCheckedChange={(tailscale) => void patch({ tailscale })}
            />
            <SettingSwitchRow
              label={t("connect.relay")}
              checked={transports.relay}
              disabled={transportBusy}
              onCheckedChange={(checked) =>
                checked
                  ? void patch({ relay: true })
                  : setConfirmation("turnOff")
              }
            />
            <div className="grid gap-2 p-3">
              <SegmentedControl
                label={t("connect.relayType")}
                disabled={transportBusy}
                options={[
                  { value: "official", label: t("connect.official") },
                  { value: "custom", label: t("connect.custom") },
                ]}
                value={mode}
                onValueChange={editRelay}
              />
              {mode === "custom" && (
                <>
                  <SelfHostRelayGuide />
                  <Button
                    className="min-w-0 justify-start"
                    variant="outline"
                    disabled={transportBusy}
                    onClick={() => editRelay("custom")}
                  >
                    <span className="truncate">
                      {transports.custom_relay_url}
                    </span>
                  </Button>
                </>
              )}
            </div>
          </Panel>
        </div>
        <Panel>
          <PanelHeader
            size="sm"
            actions={
              snapshot.key_gen > 0 && (
                <Badge variant="accent">
                  {t("connect.keyGen", { gen: snapshot.key_gen })}
                </Badge>
              )
            }
          >
            <strong>{t("connect.security")}</strong>
          </PanelHeader>
          <div className="grid gap-1.5 border-b p-3 text-sm">
            <p>
              {t(
                !snapshot.group_id
                  ? "connect.securityEmpty"
                  : transports.relay
                    ? "connect.securityRelay"
                    : "connect.securityDirect",
              )}
            </p>
            {snapshot.local_key_file_fallback && (
              <p className="text-xs text-muted-foreground">
                {t("connect.securityLocalFile")}
              </p>
            )}
          </div>
          <SettingSwitchRow
            label={t("connect.pause")}
            checked={snapshot.paused || !snapshot.enabled}
            disabled={transportBusy || !snapshot.group_id}
            onCheckedChange={(checked) =>
              void run(() =>
                checked
                  ? disableConnect(false)
                  : activateConnect(transports.relay ? "relay" : "direct_only"),
              )
            }
          />
          <PanelFooter className="gap-1 p-2">
            <Button
              variant="outline"
              size="sm"
              disabled={busy || snapshot.local_role !== "primary"}
              onClick={() => setConfirmation("rekey")}
            >
              {t("connect.rekey")}
            </Button>
            <Button
              variant="ghost"
              size="sm"
              className="text-destructive"
              disabled={forgetBusy}
              onClick={() => setConfirmation("disable")}
            >
              {t("connect.disable")}
            </Button>
          </PanelFooter>
        </Panel>
      </div>
      <ConfirmDialog
        open={confirmation !== null}
        onCancel={() => setConfirmation(null)}
        onConfirm={() => void apply()}
        disabled={
          confirmation === "disable"
            ? forgetBusy
            : confirmation === "rekey"
              ? busy
              : transportBusy
        }
        title={confirmation ? t(`connect.${confirmation}`) : ""}
        confirmLabel={
          confirmation === "custom" || confirmation === "official"
            ? t("common.save")
            : confirmation
              ? t(`connect.${confirmation}`)
              : ""
        }
        confirmDisabled={
          confirmation === "custom" && !validRelayUrl(url.trim())
        }
        destructive={confirmation === "disable"}
        tone="warning"
        scrollBody
        description={
          <div className="grid gap-3 [overflow-wrap:anywhere]">
            {confirmation && <p>{t(`connect.${confirmation}Body`)}</p>}
            {confirmation === "custom" && (
              <div className="grid min-w-0 gap-1">
                <Field
                  label={t("connect.relayUrl")}
                  hint={
                    url && !validRelayUrl(url.trim())
                      ? t("connect.invalidRelay")
                      : undefined
                  }
                >
                  <Input
                    type="url"
                    value={url}
                    placeholder="wss://"
                    onChange={(event) => setUrl(event.target.value)}
                  />
                </Field>
                <SelfHostRelayGuide />
              </div>
            )}
            {transports.relay &&
              (confirmation === "turnOff" ||
                confirmation === "custom" ||
                confirmation === "official") &&
              relayNames && (
                <p>{t("connect.disconnected", { names: relayNames })}</p>
              )}
          </div>
        }
      />
    </PanelBody>
  );
}
