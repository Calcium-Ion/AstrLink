import { useState, useId } from "react";
import {
  defaultDelegateApproval,
  type ApprovalPolicy,
} from "./agent-install-model";
import { ACPDelegateOptions } from "./ACPDelegateOptions";
import { useT } from "./i18n";
import { consoleRequest } from "./web-transport";
import {
  catalogClientName,
  acpClientIds,
  skillToolIds,
  skillClientId,
  sharedSkillTools,
} from "./client-catalog";
import type { RelayStatus } from "./acp-relay-model";
import {
  remoteCall,
  validAlias,
  shellURL,
  type RemoteGrant,
  type RemoteWorker,
  type AccessAction,
  type AccessResult,
} from "./remote-acp-model";
import { SplitWorkspace } from "@/components/SplitWorkspace";
import { Panel, PanelHeader, PanelBody } from "@/components/Panel";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
  DialogFooter,
} from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectTrigger,
  SelectValue,
  SelectItem,
} from "@/components/ui/select";
import { StatusBadge } from "@/components/StatusBadge";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { EmptyState } from "@/components/EmptyState";
import { Field } from "@/components/Field";
import { CopyableValue } from "@/components/CopyableValue";
import { FormMessage } from "@/components/FormMessage";
import { SegmentedControl } from "@/components/SegmentedControl";
import { ClientMark } from "@/components/ClientMark";
import { Server, Key, Plus } from "@/components/icons";

function Picker({
  label,
  items,
  value,
  onChange,
  client = false,
}: {
  label: string;
  items: string[];
  value: string;
  onChange: (value: string) => void;
  client?: boolean;
}) {
  const id = useId();
  return (
    <Field htmlFor={id} label={label}>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger className="w-full" id={id}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {items.map((id) => (
            <SelectItem key={id} value={id}>
              {client ? catalogClientName(id) : id}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );
}

type SetupDialog =
  | { kind: "worker" | "grant" }
  | { kind: "connect"; access: RemoteGrant | RemoteWorker; secret?: string };
function ConnectionGuide({
  access,
  secret,
}: {
  access: RemoteGrant | RemoteWorker;
  secret?: string;
}) {
  const t = useT();
  const grant = "agent" in access ? access : undefined;
  const [tool, setTool] = useState<(typeof skillToolIds)[number]>("pi");
  const [policy, setPolicy] = useState<ApprovalPolicy>(
    grant?.review ? defaultDelegateApproval : "manual",
  );
  const [watch, setWatch] = useState(false);
  const [project, setProject] = useState(
    ("projects" in access && access.projects[0]) || "project",
  );
  const [agent, setAgent] = useState(
    ("agents" in access && access.agents[0]) || "codex",
  );
  const file = "acp-" + access.name + ".token";
  const origin = shellURL(
    window.location.origin,
    /Windows/i.test(navigator.userAgent) ? "windows" : "posix",
  );
  const download = () => {
    if (!secret) return;
    const url = URL.createObjectURL(
      new Blob([secret + "\n"], { type: "text/plain" }),
    );
    const link = document.createElement("a");
    link.download = file;
    link.href = url;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };
  return (
    <>
      <DialogTitle className="[overflow-wrap:anywhere]">
        {t("remoteACP.connect", { name: access.name })}
      </DialogTitle>
      <DialogDescription>
        {t(grant ? "remoteACP.loginHint" : "remoteACP.workerHint")}
      </DialogDescription>
      {secret && (
        <div className="grid min-w-0 grid-cols-1 gap-2 rounded-md bg-muted p-3">
          <p className="text-xs leading-relaxed">{t("remoteACP.once")}</p>
          <Button
            type="button"
            size="sm"
            className="h-auto max-w-full justify-self-start py-1.5 whitespace-normal [overflow-wrap:anywhere]"
            onClick={download}
          >
            {t("remoteACP.download", { file })}
          </Button>
        </div>
      )}
      {!grant && (
        <div className="grid grid-cols-2 gap-3">
          <Picker
            label={t("remoteACP.agent")}
            items={[
              ...new Set([
                ...acpClientIds,
                ...("agents" in access ? access.agents : []),
              ]),
            ]}
            value={agent}
            onChange={setAgent}
            client
          />
          <Field label={t("remoteACP.project")}>
            <Input
              value={project}
              maxLength={64}
              onChange={(e) => setProject(e.target.value)}
            />
          </Field>
        </div>
      )}
      <CopyableValue
        variant="block"
        label={t(grant ? "remoteACP.login" : "remoteACP.start")}
        value={
          grant
            ? "astrlink-acp login " +
              origin +
              " --name " +
              grant.name +
              " --token-file ./" +
              file
            : validAlias(project)
              ? "astrlink-acp worker --server " +
                origin +
                " --token-file ./" +
                file +
                " --project " +
                project +
                "=/workspace/" +
                project +
                " --agent " +
                agent
              : ""
        }
        placeholder={t("remoteACP.aliasHint")}
        copyLabel={t("common.copy")}
      />
      {grant && (
        <>
          <CopyableValue
            variant="block"
            label={t(
              grant.mode === "stdio" ? "remoteACP.editor" : "remoteACP.try",
            )}
            value={remoteCall({
              ...grant,
              review: !!grant.review && policy === "caller",
            })}
            placeholder=""
            copyLabel={t("common.copy")}
          />
          {grant.mode === "run" && (
            <>
              <p className="text-xs text-muted-foreground">
                {t("acpRelay.delegate.afterStart", { name: grant.name })}
              </p>
              <Picker
                label={t("remoteACP.caller")}
                items={skillToolIds.map(skillClientId)}
                value={skillClientId(
                  skillToolIds.find((id) => id === tool) ?? "pi",
                )}
                onChange={(id) =>
                  setTool(
                    skillToolIds.find((k) => skillClientId(k) === id) ?? "pi",
                  )
                }
                client
              />
              <ACPDelegateOptions
                policy={policy}
                onPolicy={setPolicy}
                client={tool}
                watch={watch}
                onWatch={setWatch}
                allowReview={!!grant.review}
                shared={sharedSkillTools.includes(tool)}
              />
              <CopyableValue
                variant="block"
                label={t("remoteACP.skill")}
                value={
                  "astrlink-acp --remote " +
                  grant.name +
                  " install-skill acp-delegate --client " +
                  tool +
                  " --approval " +
                  policy +
                  (tool === "pi" && watch ? " --pi-extension" : "")
                }
                placeholder=""
                copyLabel={t("common.copy")}
              />
            </>
          )}
        </>
      )}
      <p className="text-xs leading-relaxed text-muted-foreground">
        {t("remoteACP.transport")}
      </p>
    </>
  );
}

function AccessForm({
  kind,
  workers,
  busy,
  submit,
}: {
  kind: "worker" | "grant";
  workers: RemoteWorker[];
  busy: boolean;
  submit: (action: AccessAction) => void;
}) {
  const t = useT();
  const [name, setName] = useState("");
  const [worker, setWorker] = useState(workers[0]?.name ?? "");
  const current = workers.find((w) => w.name === worker);
  const [agent, setAgent] = useState(current?.agents[0] ?? "");
  const [project, setProject] = useState(current?.projects[0] ?? "");
  const [mode, setMode] = useState<"run" | "stdio">("run");
  const [review, setReview] = useState(defaultDelegateApproval === "caller");
  const valid =
    validAlias(name) &&
    (kind === "worker" ||
      (!!current?.projects.includes(project) &&
        current.agents.includes(agent)));
  return (
    <>
      <DialogTitle>
        {t(kind === "worker" ? "remoteACP.addWorker" : "remoteACP.addGrant")}
      </DialogTitle>
      <DialogDescription>
        {t(kind === "worker" ? "remoteACP.workerBody" : "remoteACP.grantBody")}
      </DialogDescription>
      <form
        className="grid min-w-0 gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (valid && !busy)
            submit(
              kind === "worker"
                ? { action: "worker", name }
                : {
                    action: "grant",
                    name,
                    worker,
                    agent,
                    project,
                    mode,
                    review: mode === "run" && review,
                  },
            );
        }}
      >
        <Field
          label={t(
            kind === "worker" ? "remoteACP.workerName" : "remoteACP.device",
          )}
          hint={t("remoteACP.aliasHint")}
        >
          <Input
            autoFocus
            value={name}
            maxLength={64}
            placeholder={kind === "worker" ? "dev-server" : "my-laptop"}
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
        {kind === "grant" && (
          <>
            <Picker
              label={t("remoteACP.worker")}
              items={workers.map((w) => w.name)}
              value={worker}
              onChange={(id) => {
                const next = workers.find((w) => w.name === id);
                setWorker(id);
                setProject(next?.projects[0] ?? "");
                setAgent(next?.agents[0] ?? "");
              }}
            />
            {current ? (
              <div className="grid min-w-0 grid-cols-2 gap-3">
                <Picker
                  label={t("remoteACP.project")}
                  items={current.projects}
                  value={project}
                  onChange={setProject}
                />
                <Picker
                  label={t("remoteACP.agent")}
                  items={current.agents}
                  value={agent}
                  onChange={setAgent}
                  client
                />
              </div>
            ) : (
              <FormMessage tone="warning">{t("remoteACP.offline")}</FormMessage>
            )}
            <SegmentedControl
              label={t("remoteACP.mode")}
              value={mode}
              onValueChange={setMode}
              options={[
                { value: "run", label: t("remoteACP.run") },
                { value: "stdio", label: t("remoteACP.stdio") },
              ]}
            />
            {mode === "run" && (
              <Label className="leading-normal">
                <Checkbox
                  checked={review}
                  onCheckedChange={(v) => setReview(v === true)}
                />
                {t("remoteACP.review")}
              </Label>
            )}
            <p className="text-xs leading-relaxed text-muted-foreground">
              {t(
                mode === "stdio"
                  ? "remoteACP.editorReview"
                  : review
                    ? "remoteACP.reviewHint"
                    : "remoteACP.webReview",
              )}
            </p>
          </>
        )}
        <DialogFooter>
          <Button disabled={!valid || busy} type="submit">
            {t("remoteACP.issue")}
          </Button>
        </DialogFooter>
      </form>
    </>
  );
}

export function RemoteACPSetup({
  status,
  onUpdate,
}: {
  status: RelayStatus | null;
  onUpdate: (next: RelayStatus) => void;
}) {
  const t = useT();
  const [dialog, setDialog] = useState<SetupDialog | null>(null);
  const [remove, setRemove] = useState<RemoteWorker | RemoteGrant | null>(null);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const workers = status?.workers ?? [],
    grants = status?.grants ?? [];
  const available = workers.filter((w) => w.online);
  const open = (d: SetupDialog) => {
    setFailed(false);
    setDialog(d);
  };
  async function submit(action: AccessAction) {
    setBusy(true);
    setFailed(false);
    try {
      const { value } = await consoleRequest("/console/v1/acp", "POST", action);
      const { secret, ...next } = value as AccessResult;
      onUpdate(next);
      if (action.action === "revoke") setRemove(null);
      else {
        const access = [...(next.workers ?? []), ...(next.grants ?? [])].find(
          (a) => a.name === action.name,
        );
        if (!secret || !access) throw Error("invalid ACP credential receipt");
        open({ kind: "connect", access, secret });
      }
    } catch {
      setFailed(true);
      setRemove(null);
    } finally {
      setBusy(false);
    }
  }
  const rowActions = (access: RemoteWorker | RemoteGrant) => (
    <div className="flex shrink-0 items-center gap-1">
      <Button
        size="sm"
        variant="outline"
        onClick={() => open({ kind: "connect", access })}
      >
        {t("remoteACP.instructions")}
      </Button>
      <Button
        size="sm"
        variant="ghost"
        className="text-danger-foreground"
        onClick={() => setRemove(access)}
      >
        {t("remoteACP.revoke")}
      </Button>
    </div>
  );
  const error = failed && (
    <FormMessage tone="error">{t("remoteACP.failed")}</FormMessage>
  );
  return (
    <div className="flex h-full min-h-0 flex-col gap-2">
      {!dialog && error}
      <div className="min-h-0 flex-1">
        <SplitWorkspace>
          <Panel className="flex min-h-0 flex-col" data-slot="remote-workers">
            <PanelHeader
              icon={<Server />}
              actions={
                <Button
                  size="sm"
                  disabled={!status}
                  onClick={() => open({ kind: "worker" })}
                >
                  <Plus />
                  {t("remoteACP.addWorker")}
                </Button>
              }
            >
              <h2 className="text-sm font-semibold">
                {t("remoteACP.workers")}
              </h2>
            </PanelHeader>
            <PanelBody className="p-0">
              {workers.length ? (
                workers.map((w) => (
                  <div
                    className="grid grid-cols-1 gap-2 border-b p-4"
                    key={w.id}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <strong
                        className="min-w-0 truncate text-sm"
                        title={w.name}
                      >
                        {w.name}
                      </strong>
                      <StatusBadge tone={w.online ? "positive" : "neutral"}>
                        {t(w.online ? "remoteACP.online" : "remoteACP.offline")}
                      </StatusBadge>
                    </div>
                    <p className="text-xs leading-relaxed text-muted-foreground [overflow-wrap:anywhere]">
                      {w.online
                        ? w.projects.join(" · ")
                        : t("remoteACP.startHint")}
                    </p>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex min-w-0 flex-wrap gap-3">
                        {w.agents.map((id) => (
                          <span
                            key={id}
                            className="flex min-w-0 items-center gap-1 text-xs"
                          >
                            <ClientMark client={id} size={16} />
                            <span className="truncate">
                              {catalogClientName(id)}
                            </span>
                          </span>
                        ))}
                      </div>
                      {rowActions(w)}
                    </div>
                  </div>
                ))
              ) : (
                <EmptyState
                  className="h-full p-5"
                  title={t("remoteACP.noWorkers")}
                  description={t("remoteACP.workerBody")}
                />
              )}
            </PanelBody>
          </Panel>
          <Panel className="flex min-h-0 flex-col" data-slot="remote-grants">
            <PanelHeader
              icon={<Key />}
              actions={
                <Button
                  variant="outline"
                  size="sm"
                  disabled={!available.length}
                  onClick={() => open({ kind: "grant" })}
                >
                  <Plus />
                  {t("remoteACP.addGrant")}
                </Button>
              }
            >
              <h2 className="text-sm font-semibold">{t("remoteACP.grants")}</h2>
            </PanelHeader>
            <PanelBody className="p-0">
              {grants.length ? (
                grants.map((g) => (
                  <div
                    key={g.id}
                    className="grid grid-cols-1 gap-2 border-b p-4"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <strong
                        className="min-w-0 truncate text-sm"
                        title={g.name}
                      >
                        {g.name}
                      </strong>
                      <StatusBadge>
                        {t(
                          g.mode === "stdio"
                            ? "remoteACP.stdio"
                            : g.review
                              ? "remoteACP.reviewEnabled"
                              : "remoteACP.run",
                        )}
                      </StatusBadge>
                    </div>
                    <p className="text-xs text-muted-foreground [overflow-wrap:anywhere]">
                      {g.worker} / {g.project}
                    </p>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="flex min-w-0 items-center gap-2 text-sm">
                        <ClientMark client={g.agent} size={17} />
                        <span className="truncate">
                          {catalogClientName(g.agent)}
                        </span>
                      </span>
                      {rowActions(g)}
                    </div>
                  </div>
                ))
              ) : (
                <EmptyState
                  className="h-full p-5"
                  title={t("remoteACP.noGrants")}
                  description={t(
                    available.length
                      ? "remoteACP.grantBody"
                      : "remoteACP.first",
                  )}
                />
              )}
            </PanelBody>
          </Panel>
        </SplitWorkspace>
      </div>
      <Dialog
        open={!!dialog}
        onOpenChange={(v) => {
          if (!v && !busy) setDialog(null);
        }}
      >
        <DialogContent
          className="max-h-[90dvh] grid-cols-1 overflow-y-auto"
          onInteractOutside={(e) => {
            if (dialog?.kind === "connect" && dialog.secret) e.preventDefault();
          }}
        >
          {dialog &&
            (dialog.kind === "connect" ? (
              <ConnectionGuide access={dialog.access} secret={dialog.secret} />
            ) : (
              <AccessForm
                kind={dialog.kind}
                workers={available}
                busy={busy}
                submit={(a) => void submit(a)}
              />
            ))}
          {error}
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={!!remove}
        disabled={busy}
        destructive
        title={t("remoteACP.revokeTitle", { name: remove?.name ?? "" })}
        description={t("remoteACP.revokeBody")}
        confirmLabel={t("remoteACP.revoke")}
        onCancel={() => setRemove(null)}
        onConfirm={() => {
          if (remove) void submit({ action: "revoke", id: remove.id });
        }}
      />
    </div>
  );
}
