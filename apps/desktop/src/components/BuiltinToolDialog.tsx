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
import { useT } from "@/i18n";
import { Field } from "./Field";
import { FilterSelect } from "./FilterSelect";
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
  const [name, setName] = useState(initial?.name ?? "");
  const [current, setCurrent] = useState(!activeID || initial?.id === activeID);
  const [draft, setDraft] = useState<ToolBackend>(
    initial ?? {
      backend: "external",
      base_url: search ? searchPresets[0].value : "https://api.openai.com/v1",
    },
  );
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
    setDraft(drafts.get(next) ?? { backend: next });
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
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent
        aria-describedby={undefined}
        className="max-h-[calc(100dvh-var(--window-chrome-height,0px)-2rem)] top-[calc(50%+var(--window-chrome-height,0px)/2)] gap-3"
      >
        <DialogHeader>
          <DialogTitle>
            {t(initial ? "builtinTools.editTitle" : "builtinTools.addTitle", {
              tool: title,
            })}
          </DialogTitle>
        </DialogHeader>
        <fieldset
          disabled={busy || disabled}
          className="grid min-w-0 items-end gap-3 sm:grid-cols-2"
        >
          <Field
            group
            label={t("builtinTools.executionHelp")}
            tooltip={t(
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
            inDialog
          >
            <FilterSelect
              ariaLabel={t("builtinTools.backend", { tool: title })}
              label=""
              className="w-full data-[size=sm]:h-8"
              value={backend}
              onChange={(next) => setBackend(next as ToolBackend["backend"])}
              options={[
                {
                  value: "external",
                  label: t(
                    search
                      ? "builtinTools.externalSearch"
                      : "builtinTools.imagesApi",
                  ),
                },
                {
                  value: search ? "service_search" : "service_images",
                  label: t(
                    search
                      ? "builtinTools.serviceSearch"
                      : "builtinTools.serviceImages",
                  ),
                },
                {
                  value: "upstream",
                  label: t("builtinTools.upstream", { tool: kind }),
                },
              ]}
            />
          </Field>
          {external ? (
            <Field
              label={t(
                search ? "builtinTools.provider" : "builtinTools.protocol",
              )}
            >
              {search ? (
                <FilterSelect
                  label=""
                  ariaLabel={t("builtinTools.providerFor", { tool: title })}
                  className="w-full data-[size=sm]:h-8"
                  value={preset?.value ?? "custom"}
                  onChange={(value) => setURL(value === "custom" ? "" : value)}
                  options={[
                    ...searchPresets,
                    { label: t("builtinTools.customSearch"), value: "custom" },
                  ]}
                />
              ) : (
                <Input readOnly value="OpenAI Images" />
              )}
            </Field>
          ) : (
            <Field label={t("builtinTools.provider")}>
              <ServiceSelect
                ariaLabel={t("builtinTools.providerFor", { tool: title })}
                label=""
                className="w-full data-[size=sm]:h-8"
                value={draft.service_id ?? ""}
                onChange={(service_id) => change({ service_id, model: "" })}
                services={providers}
              />
            </Field>
          )}
          {!external && !providers.length ? (
            <p className="text-xs text-muted-foreground sm:col-span-2">
              {t(
                direct
                  ? "builtinTools.noImageProviders"
                  : searchAPI
                    ? "builtinTools.noSearchProviders"
                    : "builtinTools.noProviders",
              )}
            </p>
          ) : null}
          <Field
            className={external && search ? "sm:col-span-2" : undefined}
            label={t("builtinTools.name")}
          >
            <Input
              aria-label={t("builtinTools.name")}
              autoComplete="off"
              maxLength={96}
              value={name}
              placeholder={
                external
                  ? search
                    ? preset?.label
                    : "OpenAI Images"
                  : selected?.name
              }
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
                  aria-label={t("builtinTools.imageModelFor", { tool: title })}
                  maxLength={256}
                  value={draft.model ?? ""}
                  onChange={(event) => change({ model: event.target.value })}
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
            <>
              <Field label={t("builtinTools.apiUrl")} className="sm:col-span-2">
                <Input
                  aria-label={t("builtinTools.urlFor", { tool: title })}
                  autoComplete="off"
                  spellCheck={false}
                  maxLength={2048}
                  value={draft.base_url ?? ""}
                  onChange={(event) => setURL(event.target.value)}
                  placeholder={
                    search
                      ? "https://api.tavily.com"
                      : "https://api.openai.com/v1"
                  }
                />
              </Field>
              <Field
                group
                label={t(
                  keepKey
                    ? "builtinTools.keyConfigured"
                    : "builtinTools.apiKey",
                )}
                className="sm:col-span-2"
                hint={
                  clearKey && !secret ? t("builtinTools.clearHint") : undefined
                }
              >
                <div className="flex items-center gap-2">
                  <Input
                    type="password"
                    aria-label={t("builtinTools.keyFor", { tool: title })}
                    autoComplete="new-password"
                    placeholder={keepKey ? "••••••••" : undefined}
                    value={secret}
                    onChange={(event) => {
                      setSecret(event.target.value);
                      setError("");
                    }}
                  />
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
                      {t(clearKey ? "common.cancel" : "builtinTools.clearKey")}
                    </Button>
                  ) : null}
                </div>
              </Field>
            </>
          ) : null}
          <label className="flex items-center gap-2 text-xs sm:col-span-2">
            <Checkbox
              checked={current}
              disabled={mustSelect || disabled || busy}
              onCheckedChange={(checked) => setCurrent(checked === true)}
            />
            {t("builtinTools.makeCurrent")}
          </label>
        </fieldset>
        {error ? <FormMessage tone="error">{error}</FormMessage> : null}
        <DialogFooter>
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
