import { useEffect, useState } from "react";
import { useT } from "./i18n";
import { applyRelayEditor, getRelayLauncher } from "./bridge";
import { copyButtonLabel, useCopyFeedback } from "./copy-feedback";
import { notify } from "./notify";
import {
  editorNames,
  editorSnippet,
  launcherArgs,
  shellQuote,
  type RelayEditorChange,
  type RelayEditorID,
  type RelayEditorLine,
  type RelayEditorStatus,
  type RelayLauncher,
  type RelayRoute,
} from "./acp-relay-model";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { ClientMark } from "@/components/ClientMark";
import { CopyableValue } from "@/components/CopyableValue";
import { FileDiff, type FileDiffLine } from "@/components/FileDiff";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { LoadingState } from "@/components/LoadingState";
import { StatusBadge } from "@/components/StatusBadge";
import { Copy } from "@/components/icons";

/** Paths under the user's home, which holds the launcher, start with `~`. */
function tilde(path: string, launcher: string) {
  const home = launcher.split(/[\\/]\.astrlink[\\/]/)[0];
  return home && path.startsWith(home) ? `~${path.slice(home.length)}` : path;
}

function suffixOf(instance: string) {
  return instance === "default" ? " · AstrLink" : " · AstrLink Dev";
}

function entryLines(
  editor: RelayEditorID,
  launcher: RelayLauncher,
  line: RelayEditorLine,
): FileDiffLine[] {
  const args = launcherArgs(launcher, line.route ?? "")
    .map((arg) => JSON.stringify(arg))
    .join(", ");
  return [
    `  ${JSON.stringify(line.name)}: {`,
    ...(editor === "zed" ? [`    "type": "custom",`] : []),
    `    "command": ${JSON.stringify(launcher.path)},`,
    `    "args": [${args}]`,
    "  },",
  ].map((text) => ({ kind: "add", text }));
}

/** agent_servers as the write leaves it: other entries fold to one line. */
export function changeDiff(
  editor: RelayEditorID,
  change: RelayEditorChange,
): FileDiffLine[] {
  const folded = (line: RelayEditorLine) =>
    `  ${JSON.stringify(line.name)}: { … },`;
  const lines: FileDiffLine[] = [
    { kind: "context", text: `"agent_servers": {` },
  ];
  for (const line of change.lines) {
    if (line.kind === "context" || line.kind === "keep")
      lines.push({ kind: "context", text: folded(line) });
    else if (line.kind === "remove")
      lines.push({ kind: "remove", text: folded(line) });
    else {
      if (line.kind === "update")
        lines.push({ kind: "remove", text: folded(line) });
      lines.push(...entryLines(editor, change.launcher, line));
    }
  }
  lines.push({ kind: "context", text: "}" });
  return lines;
}

const lineTones = {
  keep: "positive",
  add: "pending",
  update: "pending",
  remove: "negative",
} as const;

export function ACPEditorDialog({
  editor,
  status,
  routes,
  onClose,
  onWritten,
}: {
  editor: RelayEditorID;
  status?: RelayEditorStatus;
  routes: RelayRoute[];
  onClose: () => void;
  onWritten: () => void;
}) {
  const t = useT();
  const name = editorNames[editor];
  const written = (route: RelayRoute) =>
    Boolean(status?.entries.some((entry) => entry.route === route.id));
  const listed = routes.filter((route) => route.enabled || written(route));
  const [checked, setChecked] = useState(() => listed.map((r) => r.id));
  const [change, setChange] = useState<RelayEditorChange | null>(null);
  const [error, setError] = useState("");
  const [writing, setWriting] = useState(false);
  const feedback = useCopyFeedback();
  const chosen = listed
    .filter((route) => checked.includes(route.id))
    .map((route) => route.id);
  const key = chosen.join("\n");

  useEffect(() => {
    let active = true;
    applyRelayEditor(editor, chosen, false)
      .then((next) => {
        if (!active) return;
        setChange(next);
        setError("");
      })
      .catch((cause) => {
        if (active) setError(String(cause));
      });
    return () => {
      active = false;
    };
  }, [editor, key]);

  async function write() {
    setWriting(true);
    setError("");
    try {
      await applyRelayEditor(editor, chosen, true);
      notify.success(t("acpRelay.editorDialog.written", { editor: name }));
      onWritten();
      onClose();
    } catch (cause) {
      setError(String(cause));
    } finally {
      setWriting(false);
    }
  }
  async function copyJSON() {
    try {
      const launcher = await getRelayLauncher();
      const picked = listed.filter((route) => chosen.includes(route.id));
      feedback.copy(
        "json",
        editorSnippet(editor, launcher, picked, suffixOf(launcher.instance)),
      );
    } catch (cause) {
      setError(String(cause));
    }
  }

  const lineOf = (route: string) =>
    change?.lines.find((line) => line.route === route);
  const backup = `${(status?.path ?? change?.path ?? "").split(/[\\/]/).pop()}.astrlink.bak`;
  const launcherPath = change?.launcher.path ?? "";
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !writing) onClose();
      }}
    >
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ClientMark client={editor} size={20} />
            {t("acpRelay.editorDialog.title", { editor: name })}
          </DialogTitle>
          <DialogDescription>
            {t("acpRelay.editorDialog.description", { editor: name })}
          </DialogDescription>
        </DialogHeader>
        {status && !status.detected && (
          <FormMessage>
            {t("acpRelay.editorDialog.notDetected", { editor: name })}
          </FormMessage>
        )}
        <fieldset className="grid min-w-0 gap-2" disabled={writing}>
          <legend className="mb-2 text-xs font-medium">
            {t("acpRelay.editorDialog.which")}
          </legend>
          <ul className="overflow-hidden rounded-md border">
            {listed.map((route) => {
              const line = lineOf(route.id);
              const id = `acp-editor-${route.id}`;
              const tone =
                line && line.kind !== "context" && lineTones[line.kind];
              return (
                <li
                  key={route.id}
                  className="flex min-w-0 items-center gap-3 border-b px-3 py-2 last:border-b-0"
                >
                  <Checkbox
                    id={id}
                    checked={checked.includes(route.id)}
                    onCheckedChange={(value) =>
                      setChecked((current) =>
                        value === true
                          ? [...current, route.id]
                          : current.filter((item) => item !== route.id),
                      )
                    }
                  />
                  <Label
                    htmlFor={id}
                    className="min-w-0 flex-1 text-sm leading-normal font-normal"
                  >
                    <ClientMark
                      client={route.clientId ?? route.name}
                      size={16}
                    />
                    <span className="shrink-0 font-medium">{route.name}</span>
                    <span className="truncate text-xs text-text-secondary">
                      {line && line.kind !== "remove"
                        ? t("acpRelay.editorDialog.shownAs", {
                            editor: name,
                            name: line.name,
                          })
                        : !route.enabled
                          ? t("acpRelay.agentState.paused")
                          : ""}
                    </span>
                  </Label>
                  {tone && line && (
                    <StatusBadge tone={tone}>
                      {t(`acpRelay.editorDialog.lines.${line.kind}`)}
                    </StatusBadge>
                  )}
                </li>
              );
            })}
          </ul>
        </fieldset>
        {change ? (
          <div className="grid min-w-0 gap-2">
            <FileDiff
              path={tilde(change.path, launcherPath)}
              badge={
                change.changed ? undefined : (
                  <StatusBadge tone="positive">
                    {t("acpRelay.editorDialog.upToDate")}
                  </StatusBadge>
                )
              }
              lines={changeDiff(editor, {
                ...change,
                launcher: {
                  ...change.launcher,
                  path: tilde(change.launcher.path, launcherPath),
                },
              })}
            />
            <p className="text-xs text-text-secondary">
              {t("acpRelay.editorDialog.note", { backup })}
            </p>
          </div>
        ) : (
          !error && (
            <LoadingState
              className="w-full py-6"
              label={t("common.checking")}
            />
          )
        )}
        {error && <FormMessage tone="error">{error}</FormMessage>}
        <DialogFooter className="sm:justify-between">
          <Button
            type="button"
            variant="ghost"
            disabled={!chosen.length || writing}
            onClick={() => void copyJSON()}
          >
            <Copy />
            {copyButtonLabel(
              feedback,
              "json",
              t("acpRelay.editorDialog.copyJSON"),
            )}
          </Button>
          <div className="flex flex-col-reverse gap-2 sm:flex-row">
            <Button
              type="button"
              variant="outline"
              disabled={writing}
              onClick={onClose}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="button"
              disabled={!change?.changed || writing || Boolean(error)}
              onClick={() => void write()}
            >
              {t("acpRelay.editorDialog.write", { editor: name })}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ACPStdioDialog({
  routes,
  onClose,
}: {
  routes: RelayRoute[];
  onClose: () => void;
}) {
  const t = useT();
  const [launcher, setLauncher] = useState<RelayLauncher | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    let active = true;
    getRelayLauncher()
      .then((next) => active && setLauncher(next))
      .catch((cause) => active && setError(String(cause)));
    return () => {
      active = false;
    };
  }, []);
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("acpRelay.other.title")}</DialogTitle>
          <DialogDescription>
            {t("acpRelay.other.description")}
          </DialogDescription>
        </DialogHeader>
        {error && <FormMessage tone="error">{error}</FormMessage>}
        {!launcher ? (
          !error && (
            <LoadingState
              className="w-full py-6"
              label={t("common.checking")}
            />
          )
        ) : !routes.length ? (
          <FormMessage>{t("acpRelay.other.noRoutes")}</FormMessage>
        ) : (
          <div className="grid min-w-0 gap-4">
            {routes.map((route) => (
              <CopyableValue
                key={route.id}
                variant="block"
                label={route.name}
                value={[launcher.path, ...launcherArgs(launcher, route.id)]
                  .map(shellQuote)
                  .join(" ")}
                placeholder=""
                copyLabel={t("acpRelay.other.copyCommand")}
              />
            ))}
            <HelpDisclosure title={t("acpRelay.other.json")}>
              <CopyableValue
                variant="block"
                label="agent_servers"
                value={editorSnippet(
                  null,
                  launcher,
                  routes,
                  suffixOf(launcher.instance),
                )}
                placeholder=""
                copyLabel={t("acpRelay.other.copyJSON")}
              />
            </HelpDisclosure>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
