import type { ConversionEngineCapability } from "./core-model";
import { useEffect, useRef, useState } from "react";

import {
  ArrowRight,
  Check,
  Connect as Cable,
  Copy,
  Key,
  RefreshCw,
  Server,
} from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { CopyableValue } from "@/components/CopyableValue";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { Panel, PanelBody } from "@/components/Panel";
import { SegmentedControl } from "@/components/SegmentedControl";
import { SetupSteps } from "@/components/SetupSteps";
import { InferencePortNotice } from "@/components/InferencePortNotice";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  copyAccessToken,
  copyClientConfigSnippet,
  previewClientConfigSnippet,
  type ClientConfigTarget,
} from "./bridge";
import { ClientSetupDialog } from "./ClientSetupDialog";
import {
  clientConfigClients,
  type BuiltinClient,
  type ClientConfigSnippetFile,
} from "./client-config-model";
import {
  builtinClientProtocols,
  defaultModel,
  modelCandidates,
  requiredEntry,
} from "./client-delivery-model";
import { clientLabel } from "./client-setup-clients";
import type { AppSnapshot } from "./core-model";
import type { AccessTokenCatalog } from "./AccessTokenManager";
import type { ServiceCatalog } from "./Overview";
import { PageHeader } from "./PageHeader";
import { useT } from "./i18n";
import { notify } from "./notify";
import { protocolLabel } from "./service-presets";
import { onboardingToken, type useOnboarding } from "./use-onboarding";
import type { UsageState } from "./usage-range";

export function GettingStarted({
  conversionEngine,
  onboarding,
  catalog,
  tokenCatalog,
  snapshot,
  usage,
  isReady,
  isRestarting,
  onAddService,
  onManageServices,
  onManageTokens,
  onOpenRecords,
  onRefresh,
  onRestart,
}: {
  conversionEngine?: ConversionEngineCapability | null;
  onboarding: ReturnType<typeof useOnboarding>;
  catalog: ServiceCatalog;
  tokenCatalog: AccessTokenCatalog;
  snapshot: AppSnapshot | null;
  usage: UsageState;
  isReady: boolean;
  isRestarting: boolean;
  onAddService: () => void;
  onManageServices: () => void;
  onManageTokens: () => void;
  onOpenRecords: () => void;
  onRefresh: () => void;
  onRestart: () => void;
}) {
  const t = useT();
  const [selectedStep, setSelectedStep] = useState(onboarding.step);
  const [protocol, setProtocol] = useState<"openai" | "anthropic">("openai");
  const [manualClient, setManualClient] = useState<BuiltinClient | "other">(
    "claude",
  );
  const [snippet, setSnippet] = useState<{
    key: string;
    files: ClientConfigSnippetFile[] | null;
  } | null>(null);
  // The block being copied, by its index.
  const [copyingSnippet, setCopyingSnippet] = useState<number | null>(null);
  const [tokenId, setTokenId] = useState("");
  const [copying, setCopying] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const mounted = useRef(true);
  const copyPending = useRef(false);
  const snippetCopyPending = useRef(false);
  // The user's pick stays; otherwise the token the guide always starts with.
  const token =
    tokenCatalog.items.find((item) => item.id === tokenId) ??
    onboardingToken(tokenCatalog.items);
  const inferenceURL =
    snapshot?.ready?.client_inference_url?.replace(/\/+$/, "") ?? "";
  const baseURL = inferenceURL
    ? `${inferenceURL}${protocol === "openai" ? "/v1" : ""}`
    : "";
  const canConnect =
    onboarding.catalogsReady &&
    onboarding.serviceReady &&
    onboarding.tokenReady &&
    Boolean(baseURL);
  const steps = [
    {
      title: t("onboarding.serviceTitle"),
      description: t("onboarding.serviceShort"),
      complete: onboarding.serviceReady,
    },
    {
      title: t("onboarding.tokenTitle"),
      description: t("onboarding.tokenShort"),
      complete: onboarding.tokenReady,
    },
    {
      title: t("onboarding.clientTitle"),
      description: t("onboarding.clientShort"),
      complete: onboarding.connected,
    },
  ];
  const completedCount = steps.filter((step) => step.complete).length;
  const modelsFor = (accepts: (protocol: string) => boolean) => [
    ...new Set(
      catalog.items
        .filter(
          (service) =>
            service.enabled &&
            (!service.subscription ||
              service.subscription.status === "connected") &&
            service.capabilities.some((capability) =>
              accepts(capability.protocol),
            ),
        )
        .flatMap((service) => service.models),
    ),
  ];
  const models = modelsFor((candidate) =>
    protocol === "openai"
      ? candidate.startsWith("openai.")
      : candidate === "anthropic.messages",
  );
  // The snippet shows the default model (see `defaultModel`) of those a
  // client reaches through an entry its provider already has, as the other
  // tools view does. Every client but Claude Code needs one to start.
  const snippetCatalog = { services: catalog.items, redirects: [] };
  const snippetModel =
    manualClient === "other"
      ? undefined
      : defaultModel(
          modelCandidates(
            snippetCatalog,
            [builtinClientProtocols[manualClient]],
            conversionEngine,
          ).filter(
            (model) =>
              !requiredEntry(
                snippetCatalog,
                model,
                builtinClientProtocols[manualClient],
                conversionEngine,
              ),
          ),
          catalog.items,
        );
  const shownModel = defaultModel(models, catalog.items);
  const snippetTarget: ClientConfigTarget | null =
    manualClient !== "other" &&
    token &&
    canConnect &&
    (manualClient === "claude" || snippetModel)
      ? {
          tokenId: token.id,
          client: manualClient,
          models: snippetModel ? { model: snippetModel } : {},
          inferenceUrl: inferenceURL,
        }
      : null;
  const snippetKey = snippetTarget ? JSON.stringify(snippetTarget) : "";
  const error = catalog.error ?? tokenCatalog.error ?? usage.error;

  useEffect(() => setSelectedStep(onboarding.step), [onboarding.step]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  useEffect(() => {
    if (!canConnect) setImportOpen(false);
  }, [canConnect]);
  // The guide closes once a client is set up; the dialog's results and
  // paste steps stay readable until the user closes it.
  const { hold } = onboarding;
  useEffect(() => {
    hold(importOpen);
    return () => hold(false);
  }, [hold, importOpen]);
  useEffect(() => {
    if (!snippetKey) return;
    let cancelled = false;
    const target = JSON.parse(snippetKey) as ClientConfigTarget;
    previewClientConfigSnippet(target).then(
      (files) => !cancelled && setSnippet({ key: snippetKey, files }),
      () => !cancelled && setSnippet({ key: snippetKey, files: null }),
    );
    return () => {
      cancelled = true;
    };
  }, [snippetKey]);
  const shownSnippet = snippet?.key === snippetKey ? snippet : null;

  const copyToken = async () => {
    if (!token || !canConnect || copyPending.current) return;
    copyPending.current = true;
    setCopying(true);
    try {
      // The host copies the token itself, so it never reaches the webview.
      const copied = await copyAccessToken(token.id);
      if (!mounted.current) return;
      if (copied) notify.success(t("onboarding.tokenCopied"));
      else notify.error(t("tokens.copyManual"));
    } catch (error) {
      if (mounted.current)
        notify.error(
          error instanceof Error ? error.message : t("tokens.copyFailed"),
        );
    } finally {
      copyPending.current = false;
      if (mounted.current) setCopying(false);
    }
  };

  const copySnippet = async (file: number) => {
    if (!snippetTarget || snippetCopyPending.current) return;
    snippetCopyPending.current = true;
    setCopyingSnippet(file);
    try {
      // The host fills in the real token and copies the file itself.
      const copied = await copyClientConfigSnippet({ ...snippetTarget, file });
      if (!mounted.current) return;
      if (copied) notify.success(t("onboarding.configCopied"));
      else notify.error(t("common.copyFailed"));
    } catch (error) {
      if (mounted.current)
        notify.error(
          error instanceof Error ? error.message : t("common.copyFailed"),
        );
    } finally {
      snippetCopyPending.current = false;
      if (mounted.current) setCopyingSnippet(null);
    }
  };

  return (
    <section
      className="flex min-h-0 flex-1 flex-col gap-3 overflow-hidden"
      data-slot="onboarding-workspace"
    >
      <PageHeader
        className="mb-0"
        title={t("onboarding.title")}
        actions={
          <Button variant="ghost" size="sm" onClick={onboarding.dismiss}>
            {t("onboarding.skip")}
          </Button>
        }
      />
      <InferencePortNotice snapshot={snapshot} />
      <Panel className="flex min-h-0 flex-1 flex-col">
        <PanelBody className="p-0" data-slot="onboarding-content">
          <div className="grid min-h-full @min-[720px]/workspace-surface:grid-cols-[240px_minmax(0,1fr)]">
            <div className="flex flex-col gap-3 border-b bg-muted/30 p-4 @min-[720px]/workspace-surface:gap-4 @min-[720px]/workspace-surface:border-r @min-[720px]/workspace-surface:border-b-0 @min-[720px]/workspace-surface:p-5">
              <div>
                <p className="text-lg font-semibold tracking-tight">
                  {t("onboarding.welcome")}
                </p>
                <p className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {t("onboarding.description")}
                </p>
              </div>
              <Badge variant="secondary" className="w-fit" role="status">
                {t("onboarding.progress", { count: completedCount })}
              </Badge>
              <SetupSteps
                label={t("onboarding.steps")}
                steps={steps}
                current={selectedStep}
                onSelect={setSelectedStep}
                completeLabel={t("onboarding.completed")}
              />
              <p className="mt-auto hidden text-xs leading-relaxed text-muted-foreground @min-[720px]/workspace-surface:block">
                {t("onboarding.resumeHint")}
              </p>
            </div>
            <div className="flex min-w-0 flex-col gap-4 p-4 @min-[720px]/workspace-surface:gap-5 @min-[720px]/workspace-surface:p-5 @min-[860px]/workspace-surface:p-8">
              {!isReady ? (
                <FormMessage tone="notice">
                  <p>{t("onboarding.gatewayUnavailable")}</p>
                  {snapshot?.last_error ? (
                    <p className="mt-2 break-words">{snapshot.last_error}</p>
                  ) : null}
                  <Button
                    className="mt-3"
                    variant="outline"
                    size="sm"
                    disabled={
                      isRestarting ||
                      snapshot?.phase === "stopping" ||
                      snapshot?.phase === "unavailable"
                    }
                    onClick={onRestart}
                  >
                    {t(
                      isRestarting
                        ? "overview.restarting"
                        : "overview.restartGateway",
                    )}
                  </Button>
                </FormMessage>
              ) : error ? (
                <FormMessage tone="error">
                  <p>{error}</p>
                  <Button
                    className="mt-2"
                    variant="outline"
                    size="sm"
                    onClick={onRefresh}
                  >
                    {t("common.retry")}
                  </Button>
                </FormMessage>
              ) : !onboarding.catalogsReady ? (
                <p role="status" className="text-sm text-muted-foreground">
                  {t("overview.welcomeLoading")}
                </p>
              ) : null}
              <div>
                <p className="mb-2 text-xs font-medium text-muted-foreground">
                  {t("onboarding.step", { count: selectedStep + 1 })}
                </p>
                <h2 className="text-xl font-semibold tracking-tight">
                  {steps[selectedStep].title}
                </h2>
                <p className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {t(
                    [
                      "onboarding.serviceBody",
                      token
                        ? "onboarding.tokenBody"
                        : "onboarding.tokenMissing",
                      "onboarding.clientBody",
                    ][selectedStep],
                    { name: token?.name },
                  )}
                </p>
              </div>
              {selectedStep === 0 ? (
                <>
                  <div className="flex flex-wrap gap-2">
                    <Button
                      disabled={!onboarding.catalogsReady}
                      onClick={
                        catalog.items.length ? onManageServices : onAddService
                      }
                    >
                      <Server aria-hidden="true" />
                      {t(
                        catalog.items.length
                          ? "onboarding.manageServices"
                          : "overview.addService",
                      )}
                    </Button>
                    {onboarding.serviceReady ? (
                      <Button
                        variant="outline"
                        onClick={() => setSelectedStep(1)}
                      >
                        {t("onboarding.next")}
                        <ArrowRight aria-hidden="true" />
                      </Button>
                    ) : null}
                  </div>
                  {catalog.items.length && !onboarding.serviceReady ? (
                    <FormMessage tone="notice">
                      {t("onboarding.serviceIncomplete")}
                    </FormMessage>
                  ) : null}
                  <div className="grid gap-3 text-sm leading-relaxed">
                    <p>{t("onboarding.serviceOptions")}</p>
                    <HelpDisclosure title={t("onboarding.serviceHelp")}>
                      <p>{t("onboarding.serviceHelpBody")}</p>
                    </HelpDisclosure>
                  </div>
                </>
              ) : selectedStep === 1 ? (
                <>
                  {!onboarding.serviceReady ? (
                    <FormMessage tone="notice">
                      {t("onboarding.finishService")}
                    </FormMessage>
                  ) : null}
                  <div className="flex flex-wrap gap-2">
                    <Button
                      disabled={
                        !onboarding.catalogsReady || !onboarding.serviceReady
                      }
                      onClick={onManageTokens}
                    >
                      <Key aria-hidden="true" />
                      {t(
                        onboarding.tokenReady
                          ? "onboarding.manageTokens"
                          : "onboarding.createToken",
                      )}
                    </Button>
                    {onboarding.tokenReady && onboarding.serviceReady ? (
                      <Button
                        variant="outline"
                        onClick={() => setSelectedStep(2)}
                      >
                        {t("onboarding.next")}
                        <ArrowRight aria-hidden="true" />
                      </Button>
                    ) : null}
                  </div>
                  <p className="text-sm leading-relaxed">
                    {t("onboarding.tokenHelp")}
                  </p>
                </>
              ) : !onboarding.catalogsReady ? null : !canConnect ? (
                <FormMessage tone="notice">
                  {t("onboarding.finishSetup")}
                </FormMessage>
              ) : (
                <>
                  <div className="grid gap-3">
                    <div
                      className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5"
                      data-slot="onboarding-token"
                    >
                      {tokenCatalog.items.length > 1 ? (
                        <>
                          <Label
                            className="text-xs font-medium text-text-secondary"
                            htmlFor="onboarding-token"
                          >
                            {t("onboarding.token")}
                          </Label>
                          <Select
                            value={token?.id}
                            // Radix reports a blank value while its options change.
                            onValueChange={(value) =>
                              value && setTokenId(value)
                            }
                          >
                            <SelectTrigger
                              className="w-55"
                              id="onboarding-token"
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent>
                              {tokenCatalog.items.map((item) => (
                                <SelectItem key={item.id} value={item.id}>
                                  <span className="truncate">{item.name}</span>
                                  <span className="font-mono text-muted-foreground">
                                    {item.hint}
                                  </span>
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </>
                      ) : token ? (
                        <>
                          <span className="text-xs font-medium text-text-secondary">
                            {t("onboarding.token")}
                          </span>
                          <span className="min-w-0 truncate text-sm">
                            {token.name}
                          </span>
                          <span className="font-mono text-xs text-muted-foreground">
                            {token.hint}
                          </span>
                        </>
                      ) : null}
                      <Button
                        variant={onboarding.finished ? "outline" : "default"}
                        onClick={() => setImportOpen(true)}
                      >
                        <Cable aria-hidden="true" />
                        {t("onboarding.importClient")}
                      </Button>
                    </div>
                    <HelpDisclosure
                      title={t("onboarding.manualSetup")}
                      open={!onboarding.finished}
                    >
                      <SegmentedControl
                        label={t("onboarding.manualClient")}
                        value={manualClient}
                        onValueChange={setManualClient}
                        options={[
                          ...clientConfigClients.map((client) => ({
                            value: client,
                            label: clientLabel(client),
                          })),
                          { value: "other", label: t("onboarding.otherTools") },
                        ]}
                      />
                      {manualClient === "other" ? (
                        <>
                          <SegmentedControl
                            label={t("onboarding.protocol")}
                            value={protocol}
                            onValueChange={setProtocol}
                            options={[
                              {
                                value: "openai",
                                label: t("onboarding.openai"),
                              },
                              {
                                value: "anthropic",
                                label: t("onboarding.anthropic"),
                              },
                            ]}
                          />
                          <CopyableValue
                            label="Base URL"
                            value={baseURL}
                            placeholder={t("overview.waitingReady")}
                            copyLabel={t("overview.copyApiAddress")}
                          />
                          <div className="flex flex-wrap items-center gap-2">
                            <span>
                              {t("onboarding.apiKey", { name: token?.name })}
                            </span>
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={copying}
                              onClick={() => void copyToken()}
                            >
                              <Copy aria-hidden="true" />
                              {t(
                                copying
                                  ? "common.copying"
                                  : "onboarding.copyToken",
                              )}
                            </Button>
                          </div>
                          <p>{t("onboarding.modelHelp")}</p>
                          {shownModel ? (
                            <CopyableValue
                              label={t("onboarding.model")}
                              value={shownModel}
                              placeholder=""
                              copyLabel={t("onboarding.copyModel")}
                            />
                          ) : (
                            <p>{t("onboarding.noModels")}</p>
                          )}
                        </>
                      ) : !snippetTarget ? (
                        <p>
                          {t("onboarding.snippetNeedsModel", {
                            client: clientLabel(manualClient),
                            protocol: protocolLabel(
                              builtinClientProtocols[manualClient],
                            ),
                          })}
                        </p>
                      ) : (
                        <>
                          <p>{t("onboarding.snippetHint")}</p>
                          {!shownSnippet ? (
                            <pre
                              aria-busy="true"
                              className="rounded-md border bg-muted/40 p-3 font-mono text-xs leading-relaxed"
                            >
                              {t("common.loading")}
                            </pre>
                          ) : !shownSnippet.files ? (
                            <FormMessage tone="error">
                              {t("onboarding.snippetFailed")}
                            </FormMessage>
                          ) : (
                            shownSnippet.files.map((file, index) => (
                              <div
                                key={file.path}
                                className="grid gap-1.5"
                                data-slot="config-snippet"
                              >
                                <div className="flex min-w-0 items-center gap-2">
                                  <code className="min-w-0 flex-1 truncate font-mono text-xs text-foreground">
                                    {file.path}
                                  </code>
                                  <Button
                                    aria-label={t("onboarding.copyFile", {
                                      file: file.path,
                                    })}
                                    disabled={copyingSnippet !== null}
                                    onClick={() => void copySnippet(index)}
                                    size="xs"
                                    variant="outline"
                                  >
                                    <Copy aria-hidden="true" />
                                    {t(
                                      copyingSnippet === index
                                        ? "common.copying"
                                        : "onboarding.copyConfig",
                                    )}
                                  </Button>
                                </div>
                                <pre className="max-h-64 overflow-auto rounded-md border bg-muted/40 p-3 font-mono text-xs leading-relaxed whitespace-pre">
                                  {file.contents}
                                </pre>
                              </div>
                            ))
                          )}
                        </>
                      )}
                    </HelpDisclosure>
                  </div>
                  <div className="mt-auto grid gap-3 border-t pt-4">
                    <p className="text-sm leading-relaxed" role="status">
                      {t(
                        onboarding.finished
                          ? "onboarding.success"
                          : usage.summary?.totals.failed_requests
                            ? "onboarding.failedRequest"
                            : "onboarding.sendRequest",
                      )}
                    </p>
                    <div className="flex flex-wrap gap-2">
                      {/* Reached only by reopening a guide already done. */}
                      {onboarding.finished ? (
                        <Button onClick={onboarding.complete}>
                          <Check aria-hidden="true" />
                          {t("onboarding.finish")}
                        </Button>
                      ) : (
                        <Button
                          variant="outline"
                          disabled={usage.status === "loading"}
                          onClick={onRefresh}
                        >
                          <RefreshCw aria-hidden="true" />
                          {t(
                            usage.status === "loading"
                              ? "common.refreshing"
                              : "onboarding.checkRequest",
                          )}
                        </Button>
                      )}
                      <Button variant="ghost" onClick={onOpenRecords}>
                        {t("onboarding.viewRecords")}
                        <ArrowRight aria-hidden="true" />
                      </Button>
                    </div>
                  </div>
                </>
              )}
            </div>
          </div>
        </PanelBody>
      </Panel>
      {importOpen && token && canConnect ? (
        <ClientSetupDialog
          conversionEngine={conversionEngine}
          token={token}
          tokens={tokenCatalog.items}
          inferenceURL={inferenceURL}
          onClose={() => setImportOpen(false)}
        />
      ) : null}
    </section>
  );
}
