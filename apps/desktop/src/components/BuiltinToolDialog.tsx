import { useState } from "react";
import {
  builtinImageModels,
  builtinImagesServiceKinds,
  builtinSearchServiceKinds,
  isImageGenerationModel,
  runsImageGenerationTool,
  searchPresets,
  searchPreset,
  parseBuiltinTools,
  defaultBuiltinTools,
  profileSelection,
  type BuiltinToolProfile,
  type ToolBackend,
  type BuiltinToolKind,
} from "@/builtin-tools-model";
import type { RoutableService } from "@/service-model";
import { cn } from "@/lib/utils";
import { useT } from "@/i18n";
import { Field } from "./Field";
import { BuiltinToolScene } from "./BuiltinToolScene";
import { HelpPopover } from "./HelpPopover";
import { SegmentedControl } from "./SegmentedControl";
import { SearchProviderPicker } from "./SearchProviderPicker";
import {
  ArrowRight,
  Link,
  LockKeyhole,
  Key,
  Server,
  MessageSquare,
} from "./icons";
import { FormMessage } from "./FormMessage";
import { ModelSelect } from "./ModelSelect";
import { ServiceSelect } from "./ServiceSelect";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Checkbox } from "./ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogDescription,
  DialogTitle,
  DialogFooter,
} from "./ui/dialog";

function profileID() {
  // Works in the native webview and in HTTP web consoles.
  return (
    "tool_" +
    Array.from(crypto.getRandomValues(new Uint32Array(4)), (part) =>
      part.toString(16).padStart(8, "0"),
    ).join("")
  );
}

export function BuiltinToolDialog({
  kind,
  initial,
  profiles,
  activeID,
  services,
  disabled,
  configured,
  onSave,
  onClose,
}: {
  kind: BuiltinToolKind;
  initial?: BuiltinToolProfile;
  profiles: BuiltinToolProfile[];
  activeID?: string;
  services: readonly RoutableService[];
  disabled: boolean;
  configured?: boolean;
  onSave: (
    profile: BuiltinToolProfile,
    current: boolean,
    secret?: string,
  ) => Promise<void>;
  onClose: () => void;
}) {
  const t = useT();
  const search = kind === "web_search";
  const title = t(`builtinTools.${kind}`);
  const [customName, setName] = useState(initial?.name);
  const [current, setCurrent] = useState(!activeID || initial?.id === activeID);
  const defaultExternal: ToolBackend = {
    backend: "external",
    base_url: search ? searchPresets[0].value : "https://api.openai.com/v1",
  };
  const [draft, setDraft] = useState<ToolBackend>(initial ?? defaultExternal);
  const [drafts] = useState(() => new Map<string, ToolBackend>());
  const [secret, setSecret] = useState("");
  const [clearKey, setClearKey] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const { backend } = draft;
  const direct = backend === "service_images";
  const searchAPI = backend === "service_search";
  const external = backend === "external";
  const providers = services.filter(
    (service) =>
      service.enabled &&
      (direct
        ? builtinImagesServiceKinds.includes(service.kind)
        : searchAPI
          ? builtinSearchServiceKinds.includes(service.kind)
          : service.capabilities.some(
              (cap) => cap.protocol === "openai.responses" && !cap.convert_to,
            )),
  );
  const selected = providers.find((service) => service.id === draft.service_id);
  const models = selected?.models ?? [];
  const modelOptions = direct
    ? [
        ...((selected && builtinImageModels[selected.kind]) || []),
        ...models.filter(isImageGenerationModel),
      ]
    : search
      ? models
      : models.filter(runsImageGenerationTool);
  const preset = searchPreset(draft.base_url);
  const destination = external
    ? search
      ? (preset?.label ?? t("builtinTools.compatible"))
      : "OpenAI Images"
    : (selected?.name ??
      (backend === "upstream" ? "Responses" : t("builtinTools.providerMode")));
  // An explicit name always wins. Leave custom endpoints unnamed so the
  // compatibility label can never be mistaken for the service name.
  const suggestedName = external
    ? search
      ? preset?.label
      : "OpenAI Images"
    : selected?.name;
  let name = customName ?? suggestedName?.slice(0, 96) ?? "";
  if (customName === undefined && suggestedName) {
    for (let n = 2; profiles.some((p) => p.name === name); n++) {
      const suffix = ` ${n}`;
      name = suggestedName.slice(0, 96 - suffix.length).trimEnd() + suffix;
    }
  }
  const sameEndpoint =
    initial?.backend === "external" &&
    initial.base_url === draft.base_url?.trim();
  const keepKey = sameEndpoint && !clearKey && configured;
  const mustSelect = !activeID || initial?.id === activeID;
  const change = (patch: Partial<ToolBackend>) => {
    setError("");
    setDraft((prev) => ({ ...prev, ...patch }));
  };
  const setBackend = (next: ToolBackend["backend"]) => {
    if (next === backend) return;
    drafts.set(backend, draft);
    setDraft(
      drafts.get(next) ??
        (next === "external" ? defaultExternal : { backend: next }),
    );
    setError("");
  };
  const setURL = (base_url: string) => {
    if (base_url !== draft.base_url) {
      setSecret("");
      setClearKey(false);
    }
    change({ base_url });
  };
  const save = async () => {
    if (busy || disabled) return;
    const label = name.trim();
    if (!label) return setError(t("builtinTools.requiredName"));
    if (profiles.some((p) => p.id !== initial?.id && p.name === label))
      return setError(t("builtinTools.duplicateName"));
    if (!external && !selected)
      return setError(t("builtinTools.requiredProvider"));
    const model = draft.model?.trim();
    if ((!external || !search) && !model)
      return setError(t("builtinTools.requiredModel"));
    // A different destination gets a fresh ID so even in-flight calls for
    // the previous endpoint cannot pick up its replacement's credential.
    const replace = external && (!sameEndpoint || (clearKey && !secret.trim()));
    const profile: BuiltinToolProfile = {
      id: initial && !replace ? initial.id : profileID(),
      name: label,
      backend,
      ...(external
        ? { base_url: draft.base_url?.trim() }
        : { service_id: draft.service_id }),
      ...(!external || !search ? { model } : {}),
    };
    try {
      parseBuiltinTools({
        ...defaultBuiltinTools(),
        [kind]: profileSelection([profile], profile.id, true),
      });
    } catch {
      return setError(t("builtinTools.invalidService"));
    }
    if (external && !keepKey && !secret.trim() && !clearKey)
      return setError(t("builtinTools.requiredKey"));
    setBusy(true);
    try {
      await onSave(profile, current, external ? secret.trim() : undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("builtinTools.failed"));
      setBusy(false);
    }
  };
  const modelLabel =
    direct || external ? "builtinTools.imageModel" : "builtinTools.model";
  const unavailable = busy || disabled;
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent className="top-[calc(50%+var(--window-chrome-height,0px)/2)] flex max-h-[calc(100dvh-var(--window-chrome-height,0px)-2rem)] flex-col gap-0 overflow-hidden rounded-xl p-0 transition-none sm:max-w-xl">
        <DialogHeader className="relative min-h-[88px] shrink-0 justify-center overflow-hidden border-b bg-tide-wash/50 px-5 py-4 text-left pr-14 min-[370px]:pr-36 min-[510px]:pr-48">
          <BuiltinToolScene
            kind={kind}
            base={draft.base_url}
            provider={selected}
          />
          <DialogTitle className="text-lg">
            {t(initial ? "builtinTools.editTitle" : "builtinTools.addTitle", {
              tool: title,
            })}
          </DialogTitle>
          <DialogDescription className="flex min-w-0 items-center gap-2 text-xs text-text-secondary">
            <code className="text-accent-foreground">{kind}</code>
            <ArrowRight
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
            <span className="truncate font-medium">{destination}</span>
          </DialogDescription>
        </DialogHeader>
        <div className="gutter-scroller min-h-0 overflow-y-auto">
          <fieldset
            disabled={unavailable}
            className={cn(
              "grid min-w-0 gap-4 px-5 py-4",
              !external && "gap-5 py-5",
            )}
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1 text-xs font-medium text-text-secondary">
                {t("builtinTools.executionHelp")}
                <HelpPopover
                  label={t("builtinTools.backend", { tool: title })}
                  inDialog
                  size={external && search ? "wide" : "default"}
                >
                  {t(
                    external
                      ? search
                        ? "builtinTools.externalSearchHint"
                        : "builtinTools.externalImagesHint"
                      : direct
                        ? "builtinTools.serviceImagesHint"
                        : searchAPI
                          ? "builtinTools.serviceSearchHint"
                          : "builtinTools.upstreamHint",
                  )}
                </HelpPopover>
              </div>
              <SegmentedControl<ToolBackend["backend"]>
                label={t("builtinTools.backend", { tool: title })}
                value={backend}
                disabled={unavailable}
                onValueChange={setBackend}
                options={[
                  {
                    value: "external",
                    label: t("builtinTools.externalMode"),
                    icon: <Link />,
                  },
                  {
                    value: search ? "service_search" : "service_images",
                    label: t("builtinTools.providerMode"),
                    icon: <Server />,
                  },
                  {
                    value: "upstream",
                    label: "Responses",
                    icon: <MessageSquare />,
                  },
                ]}
              />
            </div>
            {external && search ? (
              <SearchProviderPicker
                base={draft.base_url}
                disabled={unavailable}
                onSelect={setURL}
              />
            ) : null}
            {!external ? (
              <Field label={t("builtinTools.provider")}>
                <ServiceSelect
                  ariaLabel={t("builtinTools.providerFor", { tool: title })}
                  label=""
                  allLabel={t("builtinTools.chooseProvider")}
                  className="w-full data-[size=sm]:h-8"
                  value={draft.service_id ?? ""}
                  disabled={unavailable || !providers.length}
                  onChange={(service_id) => change({ service_id, model: "" })}
                  services={providers}
                />
              </Field>
            ) : null}
            {!external && !providers.length ? (
              <p className="text-xs text-muted-foreground">
                {t(
                  direct
                    ? "builtinTools.noImageProviders"
                    : searchAPI
                      ? "builtinTools.noSearchProviders"
                      : "builtinTools.noProviders",
                )}
              </p>
            ) : null}
            <div
              className={cn(
                "grid min-w-0 items-end gap-3 min-[475px]:grid-cols-2",
                external &&
                  search &&
                  "min-[475px]:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]",
              )}
            >
              <Field label={t("builtinTools.name")}>
                <Input
                  aria-label={t("builtinTools.name")}
                  autoComplete="off"
                  maxLength={96}
                  value={name}
                  placeholder={t("builtinTools.name")}
                  onChange={(event) => {
                    setName(event.target.value);
                    setError("");
                  }}
                />
              </Field>
              {!external || !search ? (
                <Field
                  group
                  label={t(modelLabel)}
                  inDialog
                  tooltip={t(
                    direct || external
                      ? "builtinTools.serviceImageModelHint"
                      : searchAPI
                        ? "builtinTools.serviceSearchModelHint"
                        : search
                          ? "builtinTools.searchModelHint"
                          : "builtinTools.imageExecutorHint",
                  )}
                >
                  {external ? (
                    <Input
                      aria-label={t("builtinTools.imageModelFor", {
                        tool: title,
                      })}
                      maxLength={256}
                      value={draft.model ?? ""}
                      onChange={(event) =>
                        change({ model: event.target.value })
                      }
                      placeholder="gpt-image-1"
                    />
                  ) : (
                    <ModelSelect
                      aria-label={t(
                        direct
                          ? "builtinTools.imageModelFor"
                          : "builtinTools.modelFor",
                        { tool: title },
                      )}
                      options={modelOptions}
                      value={draft.model ?? ""}
                      onValueChange={(model) => change({ model })}
                    />
                  )}
                </Field>
              ) : null}
              {external ? (
                <Field
                  label={t("builtinTools.apiUrl")}
                  className={search ? undefined : "min-[475px]:col-span-2"}
                >
                  <Input
                    aria-label={t("builtinTools.urlFor", { tool: title })}
                    autoComplete="off"
                    spellCheck={false}
                    maxLength={2048}
                    value={draft.base_url ?? ""}
                    onChange={(event) => setURL(event.target.value)}
                    className="font-mono text-xs"
                    placeholder={
                      search
                        ? "https://search.example.com"
                        : "https://api.openai.com/v1"
                    }
                  />
                </Field>
              ) : null}
            </div>
            {external ? (
              <Field
                group
                label={
                  <span className="flex items-center gap-2">
                    {t(
                      keepKey
                        ? "builtinTools.keyConfigured"
                        : "builtinTools.apiKey",
                    )}
                    <span className="inline-flex items-center gap-1 text-micro font-normal text-muted-foreground">
                      <LockKeyhole className="size-3" aria-hidden="true" />
                      {t("builtinTools.encrypted")}
                    </span>
                  </span>
                }
                hint={
                  clearKey && !secret ? t("builtinTools.clearHint") : undefined
                }
              >
                <div className="flex items-center gap-2">
                  <div className="relative min-w-0 flex-1">
                    <Key
                      className="pointer-events-none absolute left-2.5 top-1/2 z-10 size-3.5 -translate-y-1/2 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <Input
                      className="pl-8"
                      type="password"
                      aria-label={t("builtinTools.keyFor", { tool: title })}
                      autoComplete="new-password"
                      placeholder={
                        keepKey ? "••••••••" : t("builtinTools.pasteKey")
                      }
                      value={secret}
                      onChange={(event) => {
                        setSecret(event.target.value);
                        setError("");
                      }}
                    />
                  </div>
                  {sameEndpoint && configured ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      type="button"
                      onClick={() => {
                        setClearKey(!clearKey);
                        setSecret("");
                      }}
                    >
                      {t(
                        clearKey
                          ? "builtinTools.undoClear"
                          : "builtinTools.clearKey",
                      )}
                    </Button>
                  ) : null}
                </div>
              </Field>
            ) : null}
          </fieldset>
        </div>
        {error ? (
          <div className="shrink-0 px-5 pb-3">
            <FormMessage tone="error">{error}</FormMessage>
          </div>
        ) : null}
        <DialogFooter className="shrink-0 flex-row flex-wrap items-center gap-2 border-t bg-muted/30 px-5 py-3">
          <label className="mr-auto flex items-center gap-2 text-xs">
            <Checkbox
              checked={current}
              disabled={mustSelect || disabled || busy}
              onCheckedChange={(checked) => setCurrent(checked === true)}
            />
            {t("builtinTools.makeCurrent")}
          </label>
          <Button
            variant="outline"
            type="button"
            disabled={busy}
            onClick={onClose}
          >
            {t("common.cancel")}
          </Button>
          <Button
            type="button"
            disabled={disabled || busy}
            onClick={() => void save()}
          >
            {t(busy ? "common.saving" : "builtinTools.saveService")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
