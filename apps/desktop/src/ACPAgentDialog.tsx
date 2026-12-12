import { useState, type ReactNode } from "react";
import { useT } from "./i18n";
import {
  type RelayCaller,
  type RelayAction,
  type RelayRoute,
} from "./acp-relay-model";
import { routeLine, StatusLine } from "./ACPRelayStatus";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { ClientMark } from "@/components/ClientMark";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyableValue } from "@/components/CopyableValue";
import { HelpDisclosure } from "@/components/HelpDisclosure";

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid gap-1 border-b py-3 last:border-b-0 sm:grid-cols-[6.5rem_minmax(0,1fr)] sm:gap-4">
      <dt className="text-xs font-medium text-muted-foreground sm:pt-0.5">
        {label}
      </dt>
      <dd className="grid min-w-0 gap-1 text-sm">{children}</dd>
    </div>
  );
}

export function ACPAgentDialog({
  route,
  users,
  sessions,
  busy,
  onChange,
  onEdit,
  onOpenActivity,
  onClose,
}: {
  route: RelayRoute;
  users: RelayCaller[];
  sessions: number;
  busy: boolean;
  onChange: (action: RelayAction) => void;
  onEdit: () => void;
  onOpenActivity: () => void;
  onClose: () => void;
}) {
  const t = useT();
  const [remove, setRemove] = useState(false);
  const probing =
    route.probe?.state === "checking" || route.probe?.state === "preparing";
  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open) onClose();
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 pr-8">
              <ClientMark client={route.clientId ?? route.name} size={22} />
              <span className="truncate">{route.name}</span>
            </DialogTitle>
            <DialogDescription>
              {t("acpRelay.agentDialog.description")}
            </DialogDescription>
          </DialogHeader>
          <Label className="justify-between gap-3 rounded-md bg-muted px-3 py-2 text-sm leading-normal font-normal">
            <span className="grid gap-0.5">
              <span className="font-medium">
                {t("acpRelay.agentDialog.share")}
              </span>
              <StatusLine line={routeLine(route, t)} />
            </span>
            <Switch
              checked={route.enabled}
              disabled={busy || (!route.enabled && !route.available)}
              onCheckedChange={(enabled) =>
                onChange({
                  action: "enable",
                  agent: route.id,
                  revision: route.revision,
                  enabled,
                })
              }
            />
          </Label>
          <dl className="min-w-0">
            <Row label={t("acpRelay.callName")}>
              <CopyableValue
                label={t("acpRelay.callName")}
                value={route.id}
                placeholder=""
                copyLabel={t("acpRelay.agentDialog.copyCallName")}
              />
              <p className="text-xs text-text-secondary">
                {t("acpRelay.agentDialog.callNameHint")}
              </p>
            </Row>
            <Row label={t("acpRelay.agentDialog.users")}>
              {users.length ? (
                <ul className="flex flex-wrap gap-1.5">
                  {users.map((user) => (
                    <li
                      key={user.id}
                      className="inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs"
                    >
                      <ClientMark client={user.id} size={14} />
                      {user.name}
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-xs text-text-secondary">
                  {t("acpRelay.agentDialog.noUsers")}
                </p>
              )}
              {sessions > 0 && (
                <p className="text-xs text-text-secondary">
                  {t("acpRelay.agentDialog.sessions", { count: sessions })}{" "}
                  <Button
                    type="button"
                    variant="link"
                    className="h-auto p-0 text-xs"
                    onClick={onOpenActivity}
                  >
                    {t("acpRelay.agentDialog.viewActivity")}
                  </Button>
                </p>
              )}
            </Row>
            <Row label={t("acpRelay.agentDialog.launch")}>
              <p>
                {t(
                  route.managed
                    ? "acpRelay.agentDialog.managed"
                    : "acpRelay.agentDialog.custom",
                )}
              </p>
              <code
                className="block truncate text-xs text-text-secondary"
                title={route.path || route.command}
              >
                {route.managed
                  ? route.path || route.command
                  : [route.command, ...route.args].join(" ")}
              </code>
            </Row>
            <Row label={t("acpRelay.agentDialog.test")}>
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span className="min-w-0 flex-1">
                  {route.probe ? (
                    <StatusLine line={routeLine(route, t)} />
                  ) : (
                    <span className="text-xs text-text-secondary">
                      {t("acpRelay.agentDialog.untested")}
                    </span>
                  )}
                </span>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy || probing || !route.available}
                  onClick={() => onChange({ action: "probe", agent: route.id })}
                >
                  {t("acpRelay.agentDialog.retest")}
                </Button>
              </div>
            </Row>
          </dl>
          <HelpDisclosure title={t("acpRelay.agentDialog.advanced")}>
            <p className="text-xs text-text-secondary">
              {t(
                route.managed
                  ? "acpRelay.agentDialog.advancedManaged"
                  : "acpRelay.agentDialog.advancedCustom",
              )}
            </p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="w-fit"
              onClick={onEdit}
            >
              {t("acpRelay.editRoute")}
            </Button>
          </HelpDisclosure>
          <DialogFooter className="sm:justify-between">
            <Button
              type="button"
              variant="ghost"
              className="text-danger-foreground hover:text-danger-foreground"
              disabled={busy}
              onClick={() => setRemove(true)}
            >
              {t("acpRelay.agentDialog.remove")}
            </Button>
            <Button type="button" onClick={onClose}>
              {t("acpRelay.agentDialog.done")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={remove}
        destructive
        title={t("acpRelay.agentDialog.removeTitle", { name: route.name })}
        description={t("acpRelay.agentDialog.removeHint", { id: route.id })}
        confirmLabel={t("acpRelay.agentDialog.removeConfirm")}
        onCancel={() => setRemove(false)}
        onConfirm={() => {
          setRemove(false);
          onChange({
            action: "remove",
            agent: route.id,
            revision: route.revision,
          });
          onClose();
        }}
      />
    </>
  );
}
