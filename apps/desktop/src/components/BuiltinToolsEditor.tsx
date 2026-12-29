import { useEffect, useState } from "react";
import { builtinToolAction } from "../bridge";
import {
  defaultBuiltinTools,
  parseBuiltinTools,
  profileSelection,
  toolProfiles,
  searchPreset,
  type BuiltinToolProfile,
  type BuiltinToolKind,
  type BuiltinTools,
} from "@/builtin-tools-model";
import type { RoutableService } from "@/service-model";
import { useT } from "@/i18n";
import {
  DeepSeekColor,
  ExaColor,
  TavilyColor,
  OpenAIMono,
} from "./brand-icons";
import { BuiltinToolDialog } from "./BuiltinToolDialog";
import { ConfirmDialog } from "./ConfirmDialog";
import { EmptyState } from "./EmptyState";
import { HelpPopover } from "./HelpPopover";
import { IconButton } from "./IconButton";
import { Panel } from "./Panel";
import { SegmentedControl } from "./SegmentedControl";
import { ServiceKindIcon } from "./ServiceKindIcon";
import { StatusBadge } from "./StatusBadge";
import { Connect, ImageDown, Plus, Search, Shredder, SquarePen } from "./icons";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Switch } from "./ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "./ui/table";

function ExternalToolIcon({
  kind,
  base,
}: {
  kind: BuiltinToolKind;
  base?: string;
}) {
  if (kind === "image_generation")
    return base && new URL(base).hostname === "api.openai.com" ? (
      <OpenAIMono size={18} />
    ) : (
      <ImageDown className="size-4" />
    );
  switch (searchPreset(base)?.label) {
    case "DeepSeek":
      return <DeepSeekColor size={18} />;
    case "Exa":
    case "Exa (EU)":
      return <ExaColor size={18} />;
    case "Tavily":
      return <TavilyColor size={18} />;
    default:
      return <Search className="size-4" />;
  }
}
interface Props {
  value?: BuiltinTools;
  services: readonly RoutableService[];
  disabled: boolean;
  kind: BuiltinToolKind;
  onKindChange: (kind: BuiltinToolKind) => void;
  saving?: boolean;
  onChange: (
    value: BuiltinTools,
    key?: { profile_id: string; secret: string },
  ) => void | Promise<void>;
}

export function BuiltinToolsEditor(props: Props) {
  return <ToolServices key={props.kind} {...props} />;
}

function ToolServices({
  value,
  services,
  disabled,
  saving,
  kind,
  onKindChange,
  onChange,
}: Props) {
  const t = useT();
  const tools = value ?? defaultBuiltinTools();
  const tool = tools[kind];
  const profiles = toolProfiles(tool);
  const activeID = tool.profile_id ?? profiles[0]?.id;
  const search = kind === "web_search";
  const title = t(`builtinTools.${kind}`);
  const Icon = search ? Search : ImageDown;
  const [editing, setEditing] = useState<BuiltinToolProfile | "new">();
  const [deleting, setDeleting] = useState<BuiltinToolProfile>();
  const [testing, setTesting] = useState<BuiltinToolProfile>();
  const [running, setRunning] = useState<string>();
  const [result, setResult] = useState<{
    id: string;
    message: string;
    error: boolean;
  }>();
  const [keys, setKeys] = useState<Record<string, boolean | null>>({});
  const missingKey = (profile: BuiltinToolProfile) =>
    profile.backend === "external" && keys[profile.id] !== true;
  const currentProfile = profiles.find((profile) => profile.id === activeID);
  // Check each external key only when entering the list or changing its IDs.
  const externalIDs = profiles
    .filter((p) => p.backend === "external")
    .map((p) => p.id)
    .join(",");
  useEffect(() => {
    if (disabled || !externalIDs) return;
    let active = true;
    for (const profile_id of externalIDs.split(",")) {
      void builtinToolAction(kind, "status", { profile_id })
        .then((status) => {
          if (active)
            setKeys((prev) => ({
              ...prev,
              [profile_id]: status.configured === true,
            }));
        })
        .catch(() => {
          if (active) setKeys((prev) => ({ ...prev, [profile_id]: null }));
        });
    }
    return () => {
      active = false;
    };
  }, [kind, externalIDs, disabled]);

  const save = async (
    profile: BuiltinToolProfile,
    current: boolean,
    secret?: string,
  ) => {
    const profilesNext =
      editing === "new"
        ? [profile, ...profiles]
        : profiles.map((p) => (p.id === editing?.id ? profile : p));
    const selected = current || !activeID ? profile.id : activeID;
    const cleared =
      profile.backend === "external" &&
      editing !== "new" &&
      profile.id !== editing?.id &&
      !secret;
    const next = {
      ...tools,
      [kind]: profileSelection(
        profilesNext,
        selected,
        tool.enabled && !(cleared && current),
      ),
    };
    parseBuiltinTools(next);
    await onChange(
      next,
      secret ? { profile_id: profile.id, secret } : undefined,
    );
    if (secret) setKeys((prev) => ({ ...prev, [profile.id]: true }));
    setResult(undefined);
    setEditing(undefined);
  };
  const remove = () => {
    if (!deleting) return;
    const rest = profiles.filter((p) => p.id !== deleting.id);
    const current = activeID === deleting.id;
    // Removing a live endpoint must never silently send traffic to a different one.
    onChange({
      ...tools,
      [kind]: profileSelection(
        rest,
        current ? rest[0]?.id : activeID,
        tool.enabled && !current,
      ),
    });
    setDeleting(undefined);
  };
  const test = async (profile: BuiltinToolProfile) => {
    setTesting(undefined);
    setRunning(profile.id);
    setResult(undefined);
    try {
      const { id, name: _, ...backend } = profile;
      const res = await builtinToolAction(kind, "test", {
        ...backend,
        enabled: true,
        profile_id: id,
      });
      setResult({
        id,
        error: false,
        message: t("builtinTools.testPassed", { duration: res.duration_ms }),
      });
    } catch (err) {
      setResult({
        id: profile.id,
        error: true,
        message: err instanceof Error ? err.message : t("builtinTools.failed"),
      });
    } finally {
      setRunning(undefined);
    }
  };
  return (
    <section
      className="@container/tools flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-hidden"
      data-testid="builtin-tools-region"
      aria-label={t("builtinTools.title")}
    >
      <div className="flex min-w-0 shrink-0 flex-wrap items-center gap-2">
        <SegmentedControl
          label={t("builtinTools.title")}
          value={kind}
          onValueChange={onKindChange}
          options={[
            {
              value: "web_search",
              label: t("builtinTools.web_search"),
              icon: <Search />,
            },
            {
              value: "image_generation",
              label: t("builtinTools.image_generation"),
              icon: <ImageDown />,
            },
          ]}
        />
        <div className="flex items-center gap-1.5 @lg/tools:ml-2">
          <label className="flex items-center gap-2 text-xs">
            <Switch
              aria-label={t("builtinTools.enable", { tool: title })}
              checked={tool.enabled}
              disabled={
                disabled ||
                !currentProfile ||
                (!tool.enabled && missingKey(currentProfile))
              }
              onCheckedChange={(enabled) =>
                onChange({ ...tools, [kind]: { ...tool, enabled } })
              }
            />
            {t("builtinTools.takeOver")}{" "}
            <code className="hidden text-muted-foreground @lg/tools:inline">
              {kind}
            </code>
          </label>
          <HelpPopover
            label={t("builtinTools.toolHelp", { tool: kind })}
            size="wide"
          >
            <div className="grid gap-2">
              <p>{t("builtinTools.description")}</p>
              <p className="font-medium">{t("builtinTools.sourceTypes")}</p>
              <code className="break-all">
                {search
                  ? "web_search · web_search_preview · web_search_preview_2025_03_11 · web_search_2025_08_26"
                  : kind}
              </code>
              <p>
                {t(
                  search
                    ? "builtinTools.externalSearchHint"
                    : "builtinTools.externalImagesHint",
                )}
              </p>
              <p>{t("builtinTools.testHint")}</p>
            </div>
          </HelpPopover>
        </div>
        <Button
          type="button"
          size="sm"
          className="ml-auto"
          disabled={disabled || profiles.length >= 100}
          onClick={() => setEditing("new")}
        >
          <Plus />
          {t("builtinTools.addService")}
        </Button>
      </div>
      <Panel className="flex min-h-0 flex-1 flex-col">
        {profiles.length ? (
          <Table
            className="table-fixed text-xs"
            containerClassName="gutter-scroller min-h-0 flex-1 overflow-y-auto"
            aria-label={t(
              search
                ? "builtinTools.searchServices"
                : "builtinTools.imageServices",
            )}
          >
            <TableHeader className="sticky top-0 z-10 bg-card">
              <TableRow>
                <TableHead className="pl-3">
                  {t(
                    search
                      ? "builtinTools.searchServices"
                      : "builtinTools.imageServices",
                  )}{" "}
                  <Badge className="ml-1 tabular-nums" variant="secondary">
                    {profiles.length}
                  </Badge>
                </TableHead>
                <TableHead className="hidden w-[23%] @2xl/tools:table-cell">
                  {t("builtinTools.executionHelp")}
                </TableHead>
                <TableHead className="hidden w-[18%] @xl/tools:table-cell">
                  {t(
                    search
                      ? "builtinTools.credential"
                      : "builtinTools.modelColumn",
                  )}
                </TableHead>
                <TableHead className="w-44 pr-3 text-right @lg/tools:w-48">
                  {t("builtinTools.actions")}
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {profiles.map((profile) => {
                const provider = services.find(
                  (s) => s.id === profile.service_id,
                );
                const isExternal = profile.backend === "external";
                const method =
                  profile.backend === "upstream"
                    ? "Responses"
                    : isExternal
                      ? t(
                          search
                            ? "builtinTools.externalSearch"
                            : "builtinTools.imagesApi",
                        )
                      : t(
                          search
                            ? "builtinTools.serviceSearch"
                            : "builtinTools.serviceImages",
                        );
                const status = keys[profile.id];
                const keyText = !isExternal
                  ? t("builtinTools.providerKey")
                  : status === null
                    ? t("builtinTools.keyStatusFailed")
                    : status === undefined
                      ? "…"
                      : status
                        ? t("builtinTools.savedKey")
                        : t("builtinTools.missingKey");
                const detail = search ? keyText : profile.model;
                const source = isExternal
                  ? profile.base_url
                  : [
                      provider?.name ?? profile.service_id,
                      search ? profile.model : null,
                    ]
                      .filter(Boolean)
                      .join(" · ");
                const selected = profile.id === activeID;
                return (
                  <TableRow key={profile.id}>
                    <TableCell className="pl-3 py-3">
                      <div className="flex min-w-0 items-center gap-2.5">
                        <span className="hidden size-8 shrink-0 items-center justify-center rounded-md bg-muted text-text-secondary @sm/tools:flex">
                          {provider ? (
                            <ServiceKindIcon kind={provider.kind} size={18} />
                          ) : (
                            <ExternalToolIcon
                              kind={kind}
                              base={profile.base_url}
                            />
                          )}
                        </span>
                        <div className="grid min-w-0 gap-0.5">
                          <span
                            className="truncate text-sm font-medium"
                            title={profile.name}
                          >
                            {profile.name}
                          </span>
                          <span
                            className="truncate text-muted-foreground"
                            title={source}
                          >
                            {source}
                          </span>
                          <span className="truncate text-muted-foreground @2xl/tools:hidden">
                            {method}
                            <span className="@xl/tools:hidden">
                              {" "}
                              · {detail}
                            </span>
                          </span>
                          {!search && isExternal && status !== true ? (
                            <span className="text-warning-foreground">
                              {keyText}
                            </span>
                          ) : null}
                          {running === profile.id ? (
                            <span role="status">
                              {t("builtinTools.testing")}
                            </span>
                          ) : result?.id === profile.id ? (
                            <span
                              role="status"
                              className={
                                result.error
                                  ? "break-words whitespace-normal text-destructive"
                                  : "whitespace-normal text-success-foreground"
                              }
                            >
                              {result.message}
                            </span>
                          ) : null}
                        </div>
                      </div>
                    </TableCell>
                    <TableCell
                      className="hidden truncate @2xl/tools:table-cell"
                      title={method}
                    >
                      {method}
                    </TableCell>
                    <TableCell
                      className="hidden truncate @xl/tools:table-cell"
                      title={detail}
                    >
                      {detail}
                    </TableCell>
                    <TableCell className="pr-3">
                      <div className="flex items-center justify-end gap-0.5">
                        {selected ? (
                          <StatusBadge
                            className="mr-2"
                            tone={tool.enabled ? "positive" : "neutral"}
                          >
                            {t(
                              tool.enabled
                                ? "builtinTools.inUse"
                                : "builtinTools.selected",
                            )}
                          </StatusBadge>
                        ) : (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="mr-1"
                            disabled={
                              disabled || (tool.enabled && missingKey(profile))
                            }
                            onClick={() =>
                              onChange({
                                ...tools,
                                [kind]: { ...tool, profile_id: profile.id },
                              })
                            }
                          >
                            {t("builtinTools.select")}
                          </Button>
                        )}
                        <IconButton
                          label={t("builtinTools.testNamed", {
                            name: profile.name,
                          })}
                          disabled={
                            disabled || !!running || missingKey(profile)
                          }
                          onClick={() => setTesting(profile)}
                        >
                          <Connect />
                        </IconButton>
                        <IconButton
                          label={t("builtinTools.editNamed", {
                            name: profile.name,
                          })}
                          disabled={disabled}
                          onClick={() => setEditing(profile)}
                        >
                          <SquarePen />
                        </IconButton>
                        <IconButton
                          label={t("builtinTools.deleteNamed", {
                            name: profile.name,
                          })}
                          disabled={disabled}
                          onClick={() => setDeleting(profile)}
                        >
                          <Shredder />
                        </IconButton>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        ) : (
          <EmptyState
            className="flex-1"
            variant="page"
            illustration={<Icon className="size-6 text-muted-foreground" />}
            title={t("builtinTools.empty", { tool: title })}
            description={t(
              search ? "builtinTools.emptySearch" : "builtinTools.emptyImages",
            )}
          />
        )}
      </Panel>
      {editing ? (
        <BuiltinToolDialog
          kind={kind}
          services={services}
          disabled={disabled || !!saving}
          initial={editing === "new" ? undefined : editing}
          configured={editing === "new" ? false : keys[editing.id] === true}
          profiles={profiles}
          activeID={activeID}
          onSave={save}
          onClose={() => setEditing(undefined)}
        />
      ) : null}
      <ConfirmDialog
        open={!!deleting}
        destructive
        disabled={disabled}
        title={t("builtinTools.deleteTitle", { name: deleting?.name })}
        description={t(
          tool.enabled && activeID === deleting?.id
            ? "builtinTools.deleteActive"
            : "builtinTools.deleteHint",
        )}
        confirmLabel={t("builtinTools.deleteService")}
        onCancel={() => setDeleting(undefined)}
        onConfirm={remove}
      />
      <ConfirmDialog
        open={!!testing}
        disabled={disabled}
        title={t("builtinTools.testNamed", { name: testing?.name })}
        description={t("builtinTools.testHint")}
        confirmLabel={t("builtinTools.test")}
        onCancel={() => setTesting(undefined)}
        onConfirm={() => {
          if (testing) void test(testing);
        }}
      />
    </section>
  );
}
