import { useId, type ReactNode } from "react";
import { CodexModelMenu } from "./CodexModelMenu";
import type { CodexModelReasoning } from "./native-host/bindings";

import { Field } from "@/components/Field";
import { FormMessage } from "@/components/FormMessage";
import { HelpPopover } from "@/components/HelpPopover";
import { ModelChecklist } from "@/components/ModelChecklist";
import { ModelSelect } from "@/components/ModelSelect";
import { ChevronDown, SquarePen } from "@/components/icons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  selectTriggerClassName,
} from "@/components/ui/select";
import { cn } from "@/lib/utils";

import {
  configModels,
  gatewayModelId,
  maxListModels,
  type ClientCatalogEntry,
} from "./client-config-model";
import {
  autoFillClaude,
  claudeWindowEdit,
  clientNeedsStreaming,
  modelService,
  piLimit,
  requiredEntry,
  type ModelCatalog,
  type ModelDraft,
} from "./client-delivery-model";
import {
  networkClientURL,
  type ConversionEngineCapability,
} from "./core-model";
import { i18n } from "./i18n";
import { protocolLabel } from "./service-presets";

/** What Pi assumes for a model whose entry names no limit. */
const piDefaults = { contextWindow: 128000, maxTokens: 16384 } as const;

/** The Select value standing for a blank effort; Radix reserves "". */
const defaultEffort = "default";

/** The address written into one config. Keep a missing IP visible until
 * the user chooses its replacement, including when LAN access is off. */
export function ClientAddressField({
  inferenceURL,
  addresses,
  ip,
  target,
  disabled,
  onChange,
}: {
  inferenceURL: string;
  addresses: ReadonlyMap<string, string>;
  ip: string;
  target?: string;
  disabled: boolean;
  onChange: (ip: string) => void;
}) {
  const t = i18n.t.bind(i18n);
  const port = Number(new URL(inferenceURL).port || 80);
  const targetID = useId();
  const id = target ? targetID : "client-setup-address";
  const label = [target, t("overview.apiAddress")].filter(Boolean).join(" · ");
  const missing = ip !== "" && !addresses.has(ip);
  const option = (
    value: string,
    url: string,
    hint: string,
    unavailable = false,
  ) => (
    <SelectItem key={value} value={value} disabled={unavailable}>
      <span className="min-w-0 truncate font-mono text-xs" title={url}>
        {url}
      </span>
      <span className="max-w-32 truncate text-xs text-muted-foreground">
        {hint}
      </span>
    </SelectItem>
  );
  return (
    <Field
      className="min-w-0 @[420px]/pane:flex-row @[420px]/pane:items-center @[420px]/pane:gap-3"
      label={label}
      htmlFor={id}
    >
      <Select
        disabled={disabled}
        value={ip || "local"}
        onValueChange={(value) => {
          if (value) onChange(value === "local" ? "" : value);
        }}
      >
        <SelectTrigger
          id={id}
          aria-label={label}
          aria-invalid={missing}
          className="w-full min-w-0 @[420px]/pane:flex-1 *:data-[slot=select-value]:min-w-0"
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {option("local", inferenceURL, t("clientSetup.placeLocal"))}
          {missing
            ? option(ip, ip, t("clientSetup.addressUnavailable"), true)
            : null}
          {Array.from(addresses, ([address, name]) =>
            option(address, networkClientURL(address, port), name),
          )}
        </SelectContent>
      </Select>
    </Field>
  );
}

/**
 * One client's model settings. Every edit is committed as it happens, so a
 * field removed by switching tabs loses nothing.
 */
export function ClientSettingsForm({
  entry,
  protocolOf,
  draft,
  list,
  candidates,
  catalog,
  catalogStatus,
  unavailableEntry,
  engine,
  reasoning,
  disabled,
  onEdit,
}: {
  entry: ClientCatalogEntry;
  /** The protocol each model is written with. */
  protocolOf: (model: string) => string;
  draft: ModelDraft;
  /** The switchable models of a list client. */
  list: readonly string[];
  candidates: readonly string[];
  catalog: ModelCatalog;
  catalogStatus: "loading" | "ready" | "error";
  unavailableEntry?: { model: string; protocol: string };
  engine: ConversionEngineCapability | null | undefined;
  /** Codex's reasoning efforts for the chosen model. */
  reasoning: ReadonlyMap<string, CodexModelReasoning | null> | undefined;
  disabled: boolean;
  onEdit: (patch: Partial<ModelDraft>) => void;
}) {
  const t = i18n.t.bind(i18n);
  const client = entry.id;
  const needsStreaming = clientNeedsStreaming(client);
  const label = entry.name;
  const entryOf = (model: string) =>
    model
      ? requiredEntry(
          catalog,
          gatewayModelId(client, model),
          protocolOf(model),
          engine,
          needsStreaming,
        )
      : undefined;
  const entryBadge = (model: string) =>
    entryOf(model) ? (
      <Badge
        variant="secondary"
        className="shrink-0 bg-warning-wash text-warning-foreground"
      >
        {t("clientSetup.entryRequired")}
      </Badge>
    ) : null;
  const optionAdornment = (model: string) => {
    const badge = entryBadge(model);
    return badge ? <span className="ml-auto">{badge}</span> : null;
  };
  const catalogHint =
    catalogStatus === "loading"
      ? t("clientSetup.modelsLoading")
      : catalogStatus === "error"
        ? t("clientSetup.modelsFailed")
        : t("clientSetup.modelsListed", {
            protocol: entry.protocols
              .map(protocolLabel)
              .join(t("agentDebug.partsSeparator")),
            count: candidates.length,
          });

  const efforts = reasoning?.get(draft.model.trim())?.levels ?? [];
  const modelField = (
    field:
      | "model"
      | "haikuModel"
      | "sonnetModel"
      | "opusModel"
      | "fableModel"
      | "subagentModel",
    fieldLabel: string,
    placeholder: string,
    className?: string,
  ) => (
    <Field
      className={className}
      htmlFor={`client-setup-${field}`}
      label={fieldLabel}
    >
      <ModelSelect
        aria-label={fieldLabel}
        disabled={disabled}
        id={`client-setup-${field}`}
        maxLength={256}
        onValueChange={(value) => {
          if (
            client === "codex" &&
            field === "model" &&
            draft.reasoningEffort &&
            !reasoning
              ?.get(value.trim())
              ?.levels.includes(draft.reasoningEffort)
          )
            onEdit({ model: value, reasoningEffort: "" });
          else if (client === "claude" && /\[1m\]$/i.test(value.trim()))
            onEdit({ [field]: value, claude1m: true });
          else onEdit({ [field]: value });
        }}
        optionAdornment={optionAdornment}
        options={candidates}
        placeholder={placeholder}
        value={draft[field]}
      />
    </Field>
  );

  // Each provider needing an entry is named once, for every model written.
  const written =
    client === "claude"
      ? configModels(client, {
          model: draft.model,
          haikuModel: draft.haikuModel,
          sonnetModel: draft.sonnetModel,
          opusModel: draft.opusModel,
          fableModel: draft.fableModel,
          subagentModel: draft.subagentModel,
        })
      : [
          ...new Set(
            [draft.model.trim(), ...(entry.list ? list : [])].filter(Boolean),
          ),
        ];
  const entries = new Map(
    written.flatMap((model) => {
      const protocol = protocolOf(model.trim());
      const needed = entryOf(model.trim());
      return needed
        ? [
            [
              `${needed.service.id}\n${protocol}`,
              { ...needed, protocol },
            ] as const,
          ]
        : [];
    }),
  );
  const entryNotes = [...entries].map(([key, needed]) => (
    <FormMessage key={key} tone="notice">
      {t("clientSetup.entryWillEnable", {
        service: needed.service.name,
        protocol: protocolLabel(needed.protocol),
        target: protocolLabel(needed.target),
      })}
    </FormMessage>
  ));

  const piProtocols = client === "pi" && entry.protocols.length > 1;
  const checklistModels =
    client === "pi"
      ? [
          ...new Set(
            [...candidates, ...list, draft.model.trim()].filter(Boolean),
          ),
        ]
      : candidates;
  const modelProtocolMenu = (model: string) => {
    const override = draft.modelProtocols.get(model);
    return (
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button
            aria-label={t("clientSetup.modelProtocol", { model })}
            className="ml-6 max-w-full shrink-0 @[420px]/checklist:ml-0 @[420px]/checklist:max-w-[48%]"
            disabled={disabled}
            size="xs"
            type="button"
            variant="outline"
          >
            <span className="truncate">
              {override
                ? protocolLabel(override)
                : t("clientSetup.inheritProtocol")}
            </span>
            <ChevronDown aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="z-120">
          <DropdownMenuRadioGroup
            value={override ?? "inherit"}
            onValueChange={(value) => {
              const modelProtocols = new Map(draft.modelProtocols);
              if (value === "inherit") modelProtocols.delete(model);
              else modelProtocols.set(model, value);
              onEdit({ modelProtocols });
            }}
          >
            <DropdownMenuRadioItem value="inherit">
              {t("clientSetup.inheritProtocol")} ·{" "}
              {protocolLabel(draft.defaultProtocol)}
            </DropdownMenuRadioItem>
            {entry.protocols.map((p) => (
              <DropdownMenuRadioItem key={p} value={p}>
                {protocolLabel(p)}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    );
  };
  const checklist = (
    <ModelChecklist
      disabled={disabled}
      items={checklistModels.map((model) => ({
        id: model,
        detail: modelService(
          catalog,
          model,
          protocolOf(model),
          engine,
          needsStreaming,
        )?.name,
        locked: model === draft.model.trim(),
        adornment: (
          <>
            {model === draft.model.trim() ? (
              <Badge variant="accent" className="shrink-0">
                {t("clientSetup.defaultTag")}
              </Badge>
            ) : null}
            {entryBadge(model)}
          </>
        ),
      }))}
      label={t("clientSetup.switchable", { client: label })}
      onSelectedChange={(models) => onEdit({ models })}
      renderSelectedControl={piProtocols ? modelProtocolMenu : undefined}
      selected={list}
    />
  );

  let body: ReactNode;
  if (client === "claude") {
    body = (
      <>
        <div className="grid gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <span className="flex-1 text-xs font-medium text-text-secondary">
              {t("clientSetup.models")}
            </span>
            <div className="flex items-center gap-1.5">
              <Switch
                id="client-setup-claude-1m"
                size="sm"
                disabled={disabled}
                checked={draft.claude1m}
                onCheckedChange={(checked) =>
                  onEdit(claudeWindowEdit(draft, checked))
                }
              />
              <Label htmlFor="client-setup-claude-1m" className="text-xs">
                {t("clientSetup.claude1m")}
              </Label>
              <HelpPopover inDialog label={t("clientSetup.claude1mHelp")}>
                {t("clientSetup.claude1mHint")}
              </HelpPopover>
            </div>
            <Button
              disabled={disabled || candidates.length === 0}
              onClick={() => onEdit(autoFillClaude(candidates))}
              size="xs"
              type="button"
              variant="ghost"
            >
              <SquarePen aria-hidden="true" />
              {t("clientSetup.autoFill")}
            </Button>
          </div>
          <div className="grid gap-3 @[480px]/pane:grid-cols-2">
            {modelField(
              "model",
              t("clientSetup.defaultModel"),
              t("clientSetup.blankSkipped"),
            )}
            {modelField(
              "haikuModel",
              t("clientSetup.haikuModel"),
              t("clientSetup.blankSkipped"),
            )}
            {modelField(
              "sonnetModel",
              t("clientSetup.sonnetModel"),
              t("clientSetup.blankSkipped"),
            )}
            {modelField(
              "opusModel",
              t("clientSetup.opusModel"),
              t("clientSetup.blankSkipped"),
            )}
            {modelField(
              "fableModel",
              t("clientSetup.fableModel"),
              t("clientSetup.blankSkipped"),
            )}
            {modelField(
              "subagentModel",
              t("clientSetup.subagentModel"),
              t("clientSetup.blankFollowsDefault"),
            )}
          </div>
          <p className="text-xs text-muted-foreground">{catalogHint}</p>
        </div>
      </>
    );
  } else if (client === "codex") {
    body = (
      <div className="grid gap-1.5">
        <div className="grid gap-3 @[480px]/pane:grid-cols-2">
          {modelField(
            "model",
            t("clientSetup.defaultModel"),
            t("clientSetup.modelPlaceholder"),
          )}
          <Field
            htmlFor="client-setup-reasoningEffort"
            label={t("clientSetup.reasoningEffort")}
          >
            <Select
              disabled={disabled}
              onValueChange={(value) => {
                // Radix reports a blank while its options settle.
                if (!value) return;
                onEdit({
                  reasoningEffort: value === defaultEffort ? "" : value,
                });
              }}
              value={draft.reasoningEffort || defaultEffort}
            >
              <SelectTrigger
                className="w-full"
                id="client-setup-reasoningEffort"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={defaultEffort}>
                  {t("clientSetup.effortDefault")}
                </SelectItem>
                {draft.reasoningEffort &&
                !efforts.includes(draft.reasoningEffort) ? (
                  <SelectItem value={draft.reasoningEffort} disabled>
                    {t("clientSetup.codexMenu.savedEffort", {
                      level: draft.reasoningEffort,
                    })}
                  </SelectItem>
                ) : null}
                {efforts.map((effort) => (
                  <SelectItem key={effort} value={effort}>
                    {effort}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        </div>
        <p className="text-xs text-muted-foreground">{catalogHint}</p>
        <CodexModelMenu
          model={draft.model.trim()}
          candidates={candidates}
          list={list}
          disabled={disabled}
          reasoning={reasoning}
          onChange={(models) => onEdit({ models })}
        />
      </div>
    );
  } else if (!entry.list) {
    body = (
      <div className="grid gap-1.5">
        {modelField(
          "model",
          t("clientSetup.defaultModel"),
          t("clientSetup.modelPlaceholder"),
          "max-w-[340px]",
        )}
        <p className="text-xs text-muted-foreground">{catalogHint}</p>
      </div>
    );
  } else if (client === "pi") {
    const limitsInvalid =
      piLimit(draft.contextWindow) === null ||
      piLimit(draft.maxTokens) === null;
    body = (
      <div className="grid gap-1.5">
        <div className="grid gap-3 @[480px]/pane:grid-cols-2">
          {modelField(
            "model",
            t("clientSetup.defaultModel"),
            t("clientSetup.modelPlaceholder"),
          )}
          {piProtocols && (
            <Field
              htmlFor="client-setup-pi-protocol"
              label={t("clientSetup.defaultProtocol")}
            >
              <Select
                value={draft.defaultProtocol}
                disabled={disabled}
                onValueChange={(value) =>
                  value && onEdit({ defaultProtocol: value })
                }
              >
                <SelectTrigger id="client-setup-pi-protocol" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {entry.protocols.map((p) => (
                    <SelectItem key={p} value={p}>
                      {protocolLabel(p)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
          )}
          <Field
            group
            className={piProtocols ? "@[480px]/pane:col-span-2" : undefined}
            hint={
              <span id="client-setup-pi-switch-hint">
                {t("clientSetup.switchHint.pi")}
              </span>
            }
            label={t("clientSetup.switchable", { client: label })}
          >
            <Popover>
              <PopoverTrigger asChild>
                <Button
                  aria-describedby="client-setup-pi-switch-hint"
                  aria-label={t("clientSetup.switchable", { client: label })}
                  className={cn(
                    selectTriggerClassName,
                    "h-8 w-full font-normal hover:bg-card hover:text-inherit",
                  )}
                  disabled={disabled}
                  type="button"
                  variant="outline"
                >
                  <span className="min-w-0 truncate">
                    {t("clientSetup.modelCount", {
                      count: new Set(
                        [...list, draft.model.trim()].filter(Boolean),
                      ).size,
                    })}
                  </span>
                  <ChevronDown
                    aria-hidden="true"
                    className="size-4 opacity-50"
                  />
                </Button>
              </PopoverTrigger>
              <PopoverContent
                align="start"
                className="z-110 w-[min(560px,calc(100vw-48px))] p-2"
              >
                {checklist}
              </PopoverContent>
            </Popover>
          </Field>
          {unavailableEntry && (
            <FormMessage className="@[480px]/pane:col-span-2" tone="error">
              {t("clientSetup.piProtocolUnavailable", {
                model: unavailableEntry.model,
                protocol: protocolLabel(unavailableEntry.protocol),
              })}
            </FormMessage>
          )}
          {written.length > maxListModels && (
            <FormMessage className="@[480px]/pane:col-span-2" tone="error">
              {t("clientSetup.modelListLimit", { count: maxListModels })}
            </FormMessage>
          )}
          {(["contextWindow", "maxTokens"] as const).map((key) => (
            <Field
              key={key}
              htmlFor={`client-setup-${key}`}
              label={t(`clientSetup.${key}`)}
            >
              <Input
                aria-invalid={piLimit(draft[key]) === null}
                autoComplete="off"
                disabled={disabled}
                id={`client-setup-${key}`}
                inputMode="numeric"
                maxLength={9}
                onChange={(event) => onEdit({ [key]: event.target.value })}
                placeholder={t("clientSetup.piDefault", {
                  tokens: piDefaults[key],
                })}
                value={draft[key]}
              />
            </Field>
          ))}
        </div>
        {limitsInvalid ? (
          <FormMessage tone="error">
            {t("clientSetup.limitInvalid")}
          </FormMessage>
        ) : (
          <p className="text-xs text-muted-foreground">
            {piProtocols && catalogStatus === "ready"
              ? t(
                  checklistModels.length
                    ? "clientSetup.piModelProtocolHint"
                    : "modelChecklist.empty",
                )
              : catalogHint}
          </p>
        )}
      </div>
    );
  } else {
    body = (
      <>
        {client === "claude_desktop" && (
          <FormMessage tone="notice">
            {t("clientSetup.claudeDesktopHint")}
          </FormMessage>
        )}
        {modelField(
          "model",
          t("clientSetup.defaultModel"),
          t("clientSetup.modelPlaceholder"),
          "max-w-[340px]",
        )}
        <div className="grid gap-1.5">
          <div className="flex items-center gap-2">
            <span className="flex-1 text-xs font-medium text-text-secondary">
              {t("clientSetup.switchable", { client: label })}
            </span>
            {i18n.exists(`clientSetup.switchHint.${client}`) ? (
              <span className="text-micro text-muted-foreground">
                {t(`clientSetup.switchHint.${client}`)}
              </span>
            ) : null}
          </div>
          {checklist}
          {client === "claude_desktop" && written.length > maxListModels && (
            <FormMessage tone="error">
              {t("clientSetup.modelListLimit", { count: maxListModels })}
            </FormMessage>
          )}
          {catalogStatus !== "ready" ? (
            <p className="text-xs text-muted-foreground">{catalogHint}</p>
          ) : null}
        </div>
      </>
    );
  }
  return (
    <>
      {body}
      {entryNotes}
    </>
  );
}
