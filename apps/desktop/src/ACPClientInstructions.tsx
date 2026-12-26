import {
  editorSnippet,
  launcherArgs,
  launcherCommand,
  launcherSuffix,
  mcpPreset,
  paseoSnippet,
  type LauncherTarget,
  type RelayLauncher,
  type StdioPreset,
} from "./acp-relay-model";
import { copyButtonLabel, useCopyFeedback } from "./copy-feedback";
import { useT } from "./i18n";
import { CopyFieldList } from "@/components/CopyFieldList";
import { FormMessage } from "@/components/FormMessage";
import { HelpDisclosure } from "@/components/HelpDisclosure";
import { Copy } from "@/components/icons";
import { NumberedSteps } from "@/components/NumberedSteps";
import { SegmentedControl } from "@/components/SegmentedControl";
import { Button } from "@/components/ui/button";
import {
  CodeBlock,
  CodeBlockHeader,
  CodeBlockTitle,
  CodeBlockContent,
  CodeBlockActions,
  CodeBlockCopyButton,
} from "@/components/ui/code-block";

function ConfigBlock({ title, value }: { title: string; value: string }) {
  const t = useT();
  return (
    <CodeBlock size="sm">
      <CodeBlockHeader>
        <CodeBlockTitle>{title}</CodeBlockTitle>
        <CodeBlockActions>
          <CodeBlockCopyButton
            value={value}
            aria-label={t("acpRelay.guide.copyConfig")}
          />
        </CodeBlockActions>
      </CodeBlockHeader>
      <CodeBlockContent wrap>{value}</CodeBlockContent>
    </CodeBlock>
  );
}

export type PaseoAgent = "claude" | "codex";
interface SetupValues {
  launcher: RelayLauncher;
  target?: LauncherTarget;
  roleID: string;
  directory: string;
  provider: PaseoAgent;
  setProvider: (value: PaseoAgent) => void;
}

export function ACPClientInstructions({
  host,
  agent,
  ...values
}: SetupValues & {
  host: StdioPreset;
  agent: string;
}) {
  const t = useT();
  if (host === "paseo") {
    return <PaseoInstructions {...values} />;
  }
  const { launcher, target, roleID, directory } = values;
  const server = mcpPreset(launcher, host, roleID, directory);
  const name = {
    key: "name",
    label: t("acpRelay.other.name"),
    value: target ? agent : server.name,
    wrap: true,
  };
  const args = target ? launcherArgs(launcher, target) : server.args;
  const fields = [
    name,
    {
      key: "command",
      label: t("acpRelay.other.command"),
      value: launcher.path,
      wrap: true,
    },
    ...args.map((value, index) => ({
      key: "arg-" + index,
      label: t("acpRelay.other.arg", { index: index + 1 }),
      value,
      wrap: true,
    })),
  ];
  const single = target && host !== "t3_code";
  if (host === "t3_code" && !target) {
    return (
      <div className="grid min-w-0 gap-3">
        <NumberedSteps
          steps={[
            t("acpRelay.guide.t3Ask"),
            t("acpRelay.guide.t3Check"),
            t("acpRelay.guide.t3New"),
          ]}
        />
        <SetupRequest
          instructions={t("acpRelay.guide.t3Request")}
          config={server.json}
          path="~/.t3/userdata/settings.json"
        >
          <p>
            {t("acpRelay.guide.toolsPath.t3_code")}{" "}
            {t("acpRelay.guide.separate")}
          </p>
          <CopyFieldList fields={fields} />
        </SetupRequest>
      </div>
    );
  }
  return (
    <div className="grid min-w-0 gap-3">
      <NumberedSteps
        steps={[
          t(
            target
              ? "acpRelay.guide.chatPath." + host
              : "acpRelay.guide.toolsPath." + host,
          ),
          t(single ? "acpRelay.guide.single" : "acpRelay.guide.separate"),
          t(
            !target
              ? "acpRelay.guide.enable"
              : host === "lody"
                ? "acpRelay.guide.lodyTest"
                : "acpRelay.guide.save",
          ),
        ]}
      />
      <CopyFieldList
        fields={
          single
            ? [
                name,
                {
                  key: "launch",
                  label: t("acpRelay.other.launch"),
                  value: launcherCommand(launcher, target),
                  wrap: true,
                },
              ]
            : fields
        }
      />
      {host === "lody" && target && (
        <FormMessage>{t("acpRelay.other.lodySharing")}</FormMessage>
      )}
      {host === "generic" && target && (
        <>
          <HelpDisclosure title={t("acpRelay.guide.separateFields")}>
            <CopyFieldList fields={fields} />
          </HelpDisclosure>
          <HelpDisclosure title={t("acpRelay.other.json")}>
            <ConfigBlock
              title="agent_servers"
              value={editorSnippet(
                null,
                launcher,
                [target],
                launcherSuffix(launcher.instance),
              )}
            />
          </HelpDisclosure>
        </>
      )}
      {!target && (
        <HelpDisclosure title={t("acpRelay.mcp.json")}>
          <p>{t("acpRelay.guide.merge")}</p>
          <ConfigBlock title="mcpServers" value={server.json} />
        </HelpDisclosure>
      )}
    </div>
  );
}

function SetupRequest({
  path,
  config,
  instructions,
  children,
}: {
  path: string;
  config: string;
  instructions: string;
  children?: React.ReactNode;
}) {
  const t = useT();
  const feedback = useCopyFeedback();
  const request = instructions + "\n\n" + config;
  return (
    <>
      <Button
        variant="outline"
        className="w-fit"
        onClick={() => feedback.copy(path, request)}
      >
        <Copy />
        {copyButtonLabel(feedback, path, t("acpRelay.guide.copyRequest"))}
      </Button>
      <HelpDisclosure title={t("acpRelay.guide.manual")}>
        <p className="whitespace-pre-line select-text">{instructions}</p>
        <ConfigBlock title={path} value={config} />
        {children}
      </HelpDisclosure>
    </>
  );
}

function PaseoInstructions({
  launcher,
  target,
  roleID,
  directory,
  provider,
  setProvider,
}: SetupValues) {
  const t = useT();
  const server = mcpPreset(launcher, "paseo", roleID, directory);
  const path = target
    ? "~/.paseo/config.json"
    : provider === "claude"
      ? ".mcp.json"
      : ".codex/config.toml";
  const entry = target
    ? "agents.providers"
    : provider === "claude"
      ? "mcpServers"
      : "mcp_servers." + server.name;
  const config = target
    ? paseoSnippet(launcher, target)
    : provider === "claude"
      ? server.json
      : [
          "[" + entry + "]",
          "command = " + JSON.stringify(launcher.path),
          "args = " + JSON.stringify(server.args),
        ].join("\n");
  const instructions =
    t(
      target
        ? "acpRelay.guide.installProvider"
        : "acpRelay.guide.installServer",
      { path, entry },
    ) +
    "\n" +
    t("acpRelay.guide.preserve");
  return (
    <div className="grid min-w-0 gap-3">
      {!target && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span>{t("acpRelay.guide.paseoAgent")}</span>
          <SegmentedControl
            label={t("acpRelay.guide.paseoAgent")}
            value={provider}
            onValueChange={setProvider}
            options={[
              { value: "claude", label: "Claude Code" },
              { value: "codex", label: "Codex" },
            ]}
          />
        </div>
      )}
      <NumberedSteps
        steps={[
          t(
            target ? "acpRelay.guide.paseoHost" : "acpRelay.guide.paseoProject",
          ),
          t("acpRelay.guide.pasteRequest", { path }),
          t(target ? "acpRelay.guide.reload" : "acpRelay.guide.trust"),
        ]}
      />
      <SetupRequest instructions={instructions} path={path} config={config}>
        {!target && <p>{t("acpRelay.guide.otherProviders")}</p>}
      </SetupRequest>
    </div>
  );
}
