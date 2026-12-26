import { useEffect, useId, useState, type ReactNode } from "react";
import { getRelayLauncher, pickTerminalDirectory } from "./bridge";
import { useT } from "./i18n";
import {
  launcherSuffix,
  mcpServerName,
  setupClients,
  type LauncherTarget,
  type RelayLauncher,
  type RelayRole,
  type RelayRoute,
  type StdioPreset,
} from "./acp-relay-model";
import {
  ACPClientInstructions,
  type PaseoAgent,
} from "./ACPClientInstructions";
import { ClientHostMark, clientHostName } from "@/components/ClientTypeIcon";
import { ChoiceCard } from "@/components/ChoiceCard";
import { CopyableValue } from "@/components/CopyableValue";
import { EmptyState } from "@/components/EmptyState";
import { FilterSelect } from "@/components/FilterSelect";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { LoadingState } from "@/components/LoadingState";
import { SetupSteps } from "@/components/SetupSteps";
import {
  ArrowLeft,
  ArrowRight,
  Bot,
  MessageCircle,
  Terminal,
} from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { RadioGroup } from "@/components/ui/radio-group";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

function targetKey(target: LauncherTarget) {
  return target.role ? "role:" + target.id : target.id;
}

export function ACPStdioDialog({
  initialPreset,
  editorSettings,
  routes,
  roles = [],
  onClose,
  onRoles,
  onTasks,
}: {
  initialPreset: StdioPreset;
  editorSettings: ReactNode;
  routes: RelayRoute[];
  roles?: RelayRole[];
  onClose: () => void;
  onRoles: () => void;
  onTasks: () => void;
}) {
  const t = useT();
  const id = useId();
  const available = roles.filter((role) => role.enabled && role.available);
  const targets: { target: LauncherTarget; label: string }[] = [];
  for (const role of available) {
    const executor = routes.find((r) => r.id === role.executor);
    if (!executor || role.members?.length) continue;
    const name = t("acpRelay.other.roleName", { name: role.name });
    targets.push({
      target: { id: role.id, name, role: true },
      label: [name, executor.name || executor.id].join(" · "),
    });
  }
  for (const route of routes) {
    targets.push({
      target: route,
      label:
        route.name && route.name !== route.id
          ? route.name + " · " + route.id
          : route.id,
    });
  }
  const [host, setHost] = useState(initialPreset);
  const [step, setStep] = useState(0);
  const [mode, setMode] = useState<"acp" | "mcp">("acp");
  const [selected, setSelected] = useState<string | undefined>(
    () => targets[0] && targetKey(targets[0].target),
  );
  const [provider, setProvider] = useState<PaseoAgent>("claude");
  const [roleID, setRoleID] = useState("");
  const [folder, setFolder] = useState("");
  const [launcher, setLauncher] = useState<RelayLauncher | null>(null);
  const [error, setError] = useState("");
  const mcp = mode === "mcp";
  const target =
    selected === undefined
      ? targets[0]?.target
      : targets.find((item) => targetKey(item.target) === selected)?.target;
  const role = available.find((item) => item.id === roleID);
  const directory = folder.trim();
  const invalidPath =
    !!directory && !/^(?:\/|[a-z]:[\\/]|\\\\[^\\]+\\)/i.test(directory);
  const blocked = mcp
    ? !available.length || (!!roleID && !role) || invalidPath
    : !target;
  const clientName = (client: StdioPreset) =>
    client === "generic" ? t("acpRelay.other.title") : clientHostName(client);
  const client =
    host === "generic" ? t("acpRelay.guide.app") : clientName(host);
  const steps = [
    t("acpRelay.guide.choose"),
    t("acpRelay.guide.add"),
    t("acpRelay.guide.test"),
  ];

  // Opening the guide should not install anything. Prepare the launcher
  // only once the user asks for concrete values for the chosen client.
  useEffect(() => {
    if (step !== 1 || blocked || launcher || error) return;
    let active = true;
    getRelayLauncher()
      .then((value) => active && setLauncher(value))
      .catch((cause) => active && setError(String(cause)));
    return () => {
      active = false;
    };
  }, [step, blocked, launcher, error]);

  const switchStep = (next: number) => {
    setError("");
    setStep(next);
  };
  const invalidated = step !== 0 && blocked;
  const canContinue = !blocked && (step === 0 || !!launcher);
  const agent =
    target && launcher
      ? (target.name || target.id) + launcherSuffix(launcher.instance)
      : "";
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent variant="workspace" className="sm:max-w-xl max-h-[34rem]">
        <DialogHeader className="shrink-0 gap-3 border-b px-5 pt-4 pb-3 text-left">
          <div className="flex items-center gap-3 pr-7">
            <DialogTitle>{t("acpRelay.guide.title")}</DialogTitle>
            <FilterSelect
              label=""
              ariaLabel={t("acpRelay.other.client")}
              value={host}
              className="max-w-[55%]"
              onChange={(value) => {
                const next = setupClients.find((item) => item === value);
                if (next && next !== host) {
                  setHost(next);
                  if (step === 2) switchStep(1);
                }
              }}
              options={setupClients.map((value) => ({
                value,
                label: clientName(value),
                displayLabel: (
                  <span className="flex min-w-0 items-center gap-2">
                    {value === "generic" ? (
                      <Terminal className="size-3.5" />
                    ) : (
                      <ClientHostMark clientHost={value} />
                    )}
                    <span className="truncate">{clientName(value)}</span>
                  </span>
                ),
              }))}
            />
          </div>
          <DialogDescription className="sr-only">
            {t("acpRelay.guide.intro")}
          </DialogDescription>
          <SetupSteps
            label={t("acpRelay.guide.title")}
            current={step}
            steps={steps.map((title, index) => ({
              title,
              complete: index < step,
              disabled: index > step && (!canContinue || index > step + 1),
            }))}
            onSelect={switchStep}
            completeLabel={t("acpRelay.guide.done")}
          />
        </DialogHeader>
        <div
          key={host + step}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 py-4"
          data-slot="acp-setup-step"
        >
          {step === 0 ? (
            <div className="grid gap-3">
              <p className="text-sm">{t("acpRelay.guide.intro")}</p>
              <RadioGroup
                aria-label={steps[0]}
                value={mode}
                onValueChange={(value) =>
                  setMode(value === "mcp" ? "mcp" : "acp")
                }
                className="gap-2"
              >
                <ChoiceCard
                  id={id + "-acp"}
                  value="acp"
                  selected={!mcp}
                  label={t("acpRelay.guide.chat")}
                  description={t("acpRelay.guide.chatExample", { client })}
                  icon={<MessageCircle className="size-4" />}
                />
                <ChoiceCard
                  id={id + "-mcp"}
                  value="mcp"
                  selected={mcp}
                  label={t("acpRelay.guide.assist")}
                  description={t("acpRelay.guide.assistExample")}
                  icon={<Bot className="size-4" />}
                />
              </RadioGroup>
              {mcp ? (
                available.length ? (
                  <div className="grid gap-2">
                    <FilterSelect
                      ariaLabel={t("acpRelay.mcp.roles")}
                      label={t("acpRelay.mcp.roles")}
                      className="w-full"
                      value={roleID}
                      onChange={setRoleID}
                      options={[
                        { value: "", label: t("acpRelay.mcp.all") },
                        ...(roleID && !role
                          ? [{ value: roleID, label: roleID }]
                          : []),
                        ...available.map((item) => ({
                          value: item.id,
                          label: [item.name, item.id].join(" · "),
                        })),
                      ]}
                    />
                    {roleID && !role && (
                      <FormMessage tone="error">
                        {t("acpRelay.other.unavailable")}
                      </FormMessage>
                    )}
                    <WorkspaceFolder
                      value={folder}
                      onChange={setFolder}
                      invalid={invalidPath}
                    />
                    <p className="text-xs leading-relaxed text-text-secondary">
                      {!roleID && t("acpRelay.guide.future")}{" "}
                      {t("acpRelay.guide.approvals")}
                    </p>
                  </div>
                ) : (
                  <EmptyState
                    variant="inline"
                    title={t("acpRelay.mcp.empty")}
                    description={t("acpRelay.guide.needRole")}
                    action={
                      <Button size="sm" variant="outline" onClick={onRoles}>
                        {t("acpRelay.guide.roles")}
                      </Button>
                    }
                  />
                )
              ) : (
                <>
                  {targets.length > 0 && (
                    <FilterSelect
                      ariaLabel={t("acpRelay.other.agent")}
                      label={t("acpRelay.other.agent")}
                      className="w-full"
                      value={target ? targetKey(target) : ""}
                      onChange={setSelected}
                      options={targets.map((item) => ({
                        value: targetKey(item.target),
                        label: item.label,
                      }))}
                    />
                  )}
                  {!targets.length ? (
                    <FormMessage>{t("acpRelay.other.noRoutes")}</FormMessage>
                  ) : !target ? (
                    <FormMessage tone="error">
                      {t("acpRelay.other.unavailable")}
                    </FormMessage>
                  ) : (
                    <p className="text-xs leading-relaxed text-text-secondary">
                      {t(
                        target.role
                          ? "acpRelay.other.roleHint"
                          : "acpRelay.guide.agentHint",
                        { client },
                      )}
                    </p>
                  )}
                  {!targets.some((item) => item.target.role) && (
                    <Button
                      variant="link"
                      className="h-auto w-fit p-0 text-xs"
                      onClick={onRoles}
                    >
                      {t("acpRelay.guide.roles")}
                    </Button>
                  )}
                  {host === "generic" && editorSettings}
                </>
              )}
            </div>
          ) : invalidated ? (
            <FormMessage tone="error">
              {t("acpRelay.guide.changed")}
            </FormMessage>
          ) : error ? (
            <div className="grid gap-3">
              <FormMessage tone="error">{error}</FormMessage>
              <Button size="sm" variant="outline" onClick={() => setError("")}>
                {t("common.retry")}
              </Button>
            </div>
          ) : !launcher ? (
            <LoadingState label={t("common.checking")} className="py-6" />
          ) : step === 1 ? (
            <ACPClientInstructions
              host={host}
              launcher={launcher}
              target={mcp ? undefined : target}
              roleID={roleID}
              directory={directory}
              agent={agent}
              provider={provider}
              setProvider={setProvider}
            />
          ) : (
            <VerifyConnection
              client={
                mcp && host === "paseo"
                  ? provider === "claude"
                    ? "Paseo · Claude Code"
                    : "Paseo · Codex"
                  : client
              }
              launcher={launcher}
              agent={mcp ? undefined : agent}
              role={role}
              onTasks={onTasks}
            />
          )}
        </div>
        <DialogFooter className="shrink-0 flex-row items-center justify-between border-t px-5 py-3 sm:justify-between">
          {step === 0 ? (
            <Button variant="ghost" onClick={onClose}>
              {t("common.close")}
            </Button>
          ) : (
            <Button variant="outline" onClick={() => switchStep(step - 1)}>
              <ArrowLeft />
              {t("common.back")}
            </Button>
          )}
          {step === 2 ? (
            <Button onClick={onClose}>{t("acpRelay.guide.done")}</Button>
          ) : (
            <Button
              disabled={!canContinue}
              onClick={() => switchStep(step + 1)}
            >
              {t(step === 0 ? "acpRelay.guide.next" : "acpRelay.guide.verify")}
              <ArrowRight />
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function WorkspaceFolder({
  value,
  onChange,
  invalid,
}: {
  value: string;
  onChange: (value: string) => void;
  invalid: boolean;
}) {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function browse() {
    setBusy(true);
    setError("");
    try {
      const path = await pickTerminalDirectory(
        invalid ? null : value.trim() || null,
      );
      if (path) onChange(path);
    } catch (cause) {
      setError(String(cause));
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <div className="flex items-center gap-2">
        <Input
          className="h-7 min-w-0 text-xs"
          aria-label={t("acpRelay.mcp.cwd")}
          aria-invalid={invalid}
          placeholder={t("acpRelay.mcp.cwd")}
          value={value}
          onChange={(event) => {
            setError("");
            onChange(event.target.value);
          }}
        />
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => void browse()}
        >
          {t("acpRelay.guide.browse")}
        </Button>
      </div>
      {(error || invalid) && (
        <FormMessage tone="error">
          {error || t("acpRelay.mcp.absolute")}
        </FormMessage>
      )}
    </>
  );
}

function VerifyConnection({
  agent,
  role,
  client,
  launcher,
  onTasks,
}: {
  agent?: string;
  role?: RelayRole;
  client: string;
  launcher: RelayLauncher;
  onTasks: () => void;
}) {
  const t = useT();
  const server = mcpServerName(launcher);
  return (
    <div className="grid gap-3 text-sm leading-relaxed">
      <p>
        {agent
          ? t("acpRelay.guide.testChat", { client, agent })
          : t("acpRelay.guide.testTools", { client, server })}
      </p>
      <div className="rounded-md border bg-muted/40 p-3">
        <CopyableValue
          variant="block"
          label={t("acpRelay.guide.testLabel")}
          copyLabel={t("acpRelay.guide.copyTest")}
          placeholder=""
          value={
            agent
              ? t("acpRelay.guide.ping")
              : t("acpRelay.guide.list", { server })
          }
        />
      </div>
      <p>
        {agent
          ? t("acpRelay.guide.chatOK")
          : role
            ? t("acpRelay.guide.roleOK", { role: role.name })
            : t("acpRelay.guide.listOK")}
      </p>
      {!agent && (
        <CopyableValue
          variant="block"
          label={t("acpRelay.guide.tryRole")}
          copyLabel={t("acpRelay.guide.copyExample")}
          placeholder=""
          value={t("acpRelay.guide.task", {
            server,
            role: role?.id || t("acpRelay.guide.pick"),
          })}
        />
      )}
      <HelpDisclosure title={t("acpRelay.guide.trouble")}>
        <p>
          {t(
            agent ? "acpRelay.guide.chatTrouble" : "acpRelay.guide.toolTrouble",
            { client },
          )}
        </p>
        {!agent && <p>{t("acpRelay.mcp.how")}</p>}
        <Button className="w-fit" size="sm" variant="outline" onClick={onTasks}>
          {t("acpRelay.guide.tasks")}
        </Button>
      </HelpDisclosure>
    </div>
  );
}
