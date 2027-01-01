import { ExternalLink } from "@/components/ExternalLink";
import { Field } from "@/components/Field";
import { SegmentedControl } from "@/components/SegmentedControl";
import { Input } from "@/components/ui/input";
import { selfHostRelayGuideUrl, validRelayUrl } from "./connect-model";
import { i18n, useT } from "./i18n";

export function SelfHostRelayGuide() {
  const t = useT();
  return (
    <ExternalLink
      href={selfHostRelayGuideUrl(i18n.language)}
      className="justify-self-start text-xs"
    >
      {t("connect.selfHostGuide")}
    </ExternalLink>
  );
}

// null selects the deployment default. An empty string is a custom
// endpoint awaiting input and must never silently select the default.
export function ConnectRelayChoice({
  value,
  savedUrl,
  disabled,
  onChange,
}: {
  value: string | null;
  savedUrl: string;
  disabled: boolean;
  onChange: (url: string | null) => void;
}) {
  const t = useT();
  return (
    <div className="flex min-w-0 flex-wrap items-center justify-center gap-2">
      <SegmentedControl
        label={t("connect.relayType")}
        value={value === null ? "official" : "custom"}
        disabled={disabled}
        options={[
          { value: "official", label: t("connect.official") },
          { value: "custom", label: t("connect.custom") },
        ]}
        onValueChange={(next) => onChange(next === "custom" ? savedUrl : null)}
      />
      {value !== null && (
        <div className="grid min-w-0 flex-1 basis-64 gap-1">
          <Field
            label={t("connect.relayUrl")}
            hint={
              value && !validRelayUrl(value.trim())
                ? t("connect.invalidRelay")
                : undefined
            }
          >
            <Input
              disabled={disabled}
              type="url"
              autoComplete="off"
              spellCheck={false}
              placeholder="wss://"
              value={value}
              onChange={(event) => onChange(event.target.value)}
            />
          </Field>
          <SelfHostRelayGuide />
        </div>
      )}
    </div>
  );
}
