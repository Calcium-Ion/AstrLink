import { useEffect, useState, type ReactNode } from "react";
import { getRelayLauncher } from "./bridge";
import { useT } from "./i18n";
import {
  editorSnippet,
  launcherArgs,
  launcherCommand,
  launcherSuffix,
  paseoSnippet,
  stdioClients,
  type LauncherTarget,
  type RelayLauncher,
  type RelayRole,
  type RelayRoute,
  type StdioPreset,
} from "./acp-relay-model";
import { ClientHostMark, clientHostName } from "@/components/ClientTypeIcon";
import { CopyableValue } from "@/components/CopyableValue";
import { CopyFieldList } from "@/components/CopyFieldList";
import { FilterSelect } from "@/components/FilterSelect";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { LoadingState } from "@/components/LoadingState";
import {
  CodeBlock,
  CodeBlockHeader,
  CodeBlockTitle,
  CodeBlockContent,
  CodeBlockActions,
  CodeBlockCopyButton,
} from "@/components/ui/code-block";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";

export function ACPStdioDialog({
  initialPreset,
  editorSettings,
  routes,
  roles = [],
  onClose,
}: {
  initialPreset: StdioPreset;
  editorSettings: ReactNode;
  routes: RelayRoute[];
  roles?: RelayRole[];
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
      <DialogContent className="top-[calc(50%+var(--window-chrome-height)/2)] flex max-h-[calc(100dvh-var(--window-chrome-height)-2rem)] flex-col overflow-hidden sm:max-w-xl">
        <DialogHeader className="shrink-0 gap-1.5 pr-6 text-left">
          <DialogTitle>{t("acpRelay.other.presets")}</DialogTitle>
          <DialogDescription>
            {t("acpRelay.other.description")}
          </DialogDescription>
        </DialogHeader>
        {error ? (
          <FormMessage tone="error">{error}</FormMessage>
        ) : !launcher ? (
          <LoadingState className="w-full py-6" label={t("common.checking")} />
        ) : !routes.length ? (
          <FormMessage>{t("acpRelay.other.noRoutes")}</FormMessage>
        ) : (
          <LauncherPresets
            initialPreset={initialPreset}
            editorSettings={editorSettings}
            routes={routes}
            roles={roles}
            launcher={launcher}
          />
        )}
        {initialPreset === "generic" && (error || !routes.length) && (
          <div className="min-h-0 overflow-y-auto">{editorSettings}</div>
        )}
      </DialogContent>
    </Dialog>
  );
}

function targetKey(target: LauncherTarget) {
  return target.role ? "role:" + target.id : target.id;
}

function LauncherPresets({
  initialPreset,
  editorSettings,
  launcher,
  routes,
  roles,
}: {
  initialPreset: StdioPreset;
  editorSettings: ReactNode;
  launcher: RelayLauncher;
  routes: RelayRoute[];
  roles: RelayRole[];
}) {
  const t = useT();
  const [preset, setPreset] = useState<string>(initialPreset);
  const [selected, setSelected] = useState(routes[0].id);
  const targets: { target: LauncherTarget; label: string }[] = routes.map(
    (route) => ({
      target: route,
      label:
        route.name && route.name !== route.id
          ? route.name + " · " + route.id
          : route.id,
    }),
  );
  for (const role of roles) {
    if (!role.enabled || !role.available || role.members?.length) continue;
    const executor = routes.find((route) => route.id === role.executor);
    if (!executor) continue;
    const name = t("acpRelay.other.roleName", { name: role.name });
    targets.push({
      target: { id: role.id, name, role: true },
      label: [name, role.id, executor.name || executor.id].join(" · "),
    });
  }
  const target = targets.find(
    (item) => targetKey(item.target) === selected,
  )?.target;
  const suffix = launcherSuffix(launcher.instance);
  return (
    <Tabs
      value={preset}
      onValueChange={setPreset}
      className="h-90 min-h-0 gap-3"
    >
      <TabsList
        aria-label={t("acpRelay.other.client")}
        className="w-full shrink-0 sm:[&>[data-slot=tabs-trigger]]:flex-1"
        scrollable
      >
        {stdioClients.map((host) => (
          <TabsTrigger value={host} key={host}>
            <ClientHostMark clientHost={host} />
            {clientHostName(host)}
          </TabsTrigger>
        ))}
        <TabsTrigger value="generic">{t("acpRelay.other.generic")}</TabsTrigger>
      </TabsList>
      {preset !== "generic" && (targets.length > 1 || !target) && (
        <FilterSelect
          ariaLabel={t("acpRelay.other.agent")}
          label={t("acpRelay.other.agent")}
          className="w-full shrink-0"
          value={target ? selected : ""}
          onChange={setSelected}
          options={targets.map((item) => ({
            value: targetKey(item.target),
            label: item.label,
          }))}
        />
      )}
      {stdioClients.map((host) => (
        <TabsContent
          key={host}
          value={host}
          className="min-h-0 overflow-y-auto overscroll-contain"
        >
          {target ? (
            <PresetFields
              key={selected}
              host={host}
              launcher={launcher}
              target={target}
            />
          ) : (
            <FormMessage>{t("acpRelay.other.unavailable")}</FormMessage>
          )}
        </TabsContent>
      ))}
      <TabsContent
        value="generic"
        className="min-h-0 overflow-y-auto overscroll-contain"
      >
        <div className="grid min-w-0 gap-4">
          {editorSettings}
          {routes.map((item) => (
            <CopyableValue
              key={item.id}
              variant="block"
              label={item.name}
              value={launcherCommand(launcher, item)}
              placeholder=""
              copyLabel={t("acpRelay.other.copyCommand")}
            />
          ))}
          <HelpDisclosure title={t("acpRelay.other.json")}>
            <CopyableValue
              variant="block"
              label="agent_servers"
              value={editorSnippet(null, launcher, routes, suffix)}
              placeholder=""
              copyLabel={t("acpRelay.other.copyJSON")}
            />
          </HelpDisclosure>
        </div>
      </TabsContent>
    </Tabs>
  );
}

function PresetFields({
  host,
  launcher,
  target,
}: {
  host: (typeof stdioClients)[number];
  launcher: RelayLauncher;
  target: LauncherTarget;
}) {
  const t = useT();
  const suffix = launcherSuffix(launcher.instance);
  const name = {
    key: "name",
    label: t("acpRelay.other.name"),
    value: (target.name || target.id) + suffix,
    wrap: true,
  };
  const lody = [
    name,
    {
      key: "launch",
      label: t("acpRelay.other.launch"),
      value: launcherCommand(launcher, target),
      wrap: true,
    },
  ];
  const t3 = [
    name,
    {
      key: "command",
      label: t("acpRelay.other.command"),
      value: launcher.path,
      wrap: true,
    },
    ...launcherArgs(launcher, target).map((arg, index) => ({
      key: `arg-${index}`,
      label: t("acpRelay.other.arg", { index: index + 1 }),
      value: arg,
      wrap: true,
    })),
  ];
  const json = paseoSnippet(launcher, target);
  return (
    <>
      <p className="mb-3 text-xs leading-relaxed text-text-secondary">
        {t(`acpRelay.other.${host}`)}
      </p>
      {target.role && (
        <p className="mb-3 text-xs leading-relaxed text-text-secondary">
          {t("acpRelay.other.roleHint")}
        </p>
      )}
      {host === "paseo" ? (
        <CodeBlock size="sm">
          <CodeBlockHeader>
            <CodeBlockTitle>~/.paseo/config.json</CodeBlockTitle>
            <CodeBlockActions>
              <CodeBlockCopyButton
                value={json}
                aria-label={t("acpRelay.other.copyJSON")}
              />
            </CodeBlockActions>
          </CodeBlockHeader>
          <CodeBlockContent wrap>{json}</CodeBlockContent>
        </CodeBlock>
      ) : (
        <CopyFieldList fields={host === "lody" ? lody : t3} />
      )}
      {host === "lody" && (
        <FormMessage className="mt-3 leading-relaxed">
          {t("acpRelay.other.lodySharing")}
        </FormMessage>
      )}
    </>
  );
}
