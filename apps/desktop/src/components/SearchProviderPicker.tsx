import { useRef } from "react";
import {
  exaDefault,
  exaEurope,
  searchPreset,
  searchPresets,
} from "@/builtin-tools-model";
import { useT } from "@/i18n";
import { cn } from "@/lib/utils";
import { ChoiceCard } from "./ChoiceCard";
import { ExternalToolIcon } from "./ExternalToolIcon";
import { SegmentedControl } from "./SegmentedControl";
import { Check } from "./icons";
import { RadioGroup } from "./ui/radio-group";

export function SearchProviderPicker({
  base,
  disabled,
  onSelect,
}: {
  base?: string;
  disabled: boolean;
  onSelect: (base: string) => void;
}) {
  const t = useT();
  const preset = searchPreset(base);
  const selected = preset?.id ?? "custom";
  const options = [
    ...searchPresets,
    { id: "custom", label: t("builtinTools.custom"), value: "" },
  ];
  // Remember a custom path or region when browsing providers in this form.
  // Secrets stay with the dialog and are cleared on each endpoint change.
  const addresses = useRef(new Map<string, string>());
  const select = (id: string) => {
    const next = options.find((item) => item.id === id);
    if (!next || id === selected) return;
    addresses.current.set(selected, base ?? "");
    onSelect(addresses.current.get(id) ?? next.value);
  };
  const label = t("builtinTools.providerFor", {
    tool: t("builtinTools.web_search"),
  });
  return (
    <div className="grid min-w-0 gap-1.5">
      <div className="flex h-7 items-center justify-between gap-2 text-xs">
        <span className="font-medium text-text-secondary">
          {t("builtinTools.provider")}
        </span>
        {selected === "exa" ? (
          <div className="flex items-center gap-2">
            <span className="text-muted-foreground">
              {t("builtinTools.region")}
            </span>
            <SegmentedControl
              label={t("builtinTools.region")}
              value={preset?.value === exaEurope.value ? "eu" : "default"}
              disabled={disabled}
              onValueChange={(region) => {
                onSelect(region === "eu" ? exaEurope.value : exaDefault.value);
              }}
              options={[
                { value: "default", label: t("builtinTools.standard") },
                { value: "eu", label: t("builtinTools.europe") },
              ]}
            />
          </div>
        ) : selected === "custom" ? (
          <span className="text-muted-foreground">
            {t("builtinTools.compatible")}
          </span>
        ) : null}
      </div>
      <RadioGroup
        aria-label={label}
        value={selected}
        disabled={disabled}
        onValueChange={select}
        className="grid-cols-5 gap-2 max-[475px]:grid-cols-6"
      >
        {options.map(({ id, label, value }) => {
          const active = selected === id;
          return (
            <ChoiceCard
              key={id}
              value={id}
              label={label}
              selected={active}
              disabled={disabled}
              layout="tile"
              className={cn(
                "max-[475px]:col-span-2 max-[475px]:nth-last-[-n+2]:col-span-3 max-[475px]:h-17 group/provider h-20 gap-2 rounded-lg px-1 py-2 [&_strong]:text-xs [&_strong]:leading-4 motion-safe:transition-[border-color,background-color,box-shadow]",
                active
                  ? "border-tide bg-tide-wash/60 text-accent-foreground ring-1 ring-tide/20 hover:border-tide"
                  : "hover:bg-muted/60",
                id === "custom" && !active && "border-dashed border-input",
              )}
              icon={
                <>
                  <span className="flex size-7 items-center justify-center motion-safe:transition-transform motion-safe:group-hover/provider:-translate-y-0.5 motion-safe:group-hover/provider:scale-110">
                    <ExternalToolIcon
                      kind="web_search"
                      base={value}
                      size={27}
                    />
                  </span>
                  {active ? (
                    <span className="absolute right-1.5 top-1.5 grid size-3.5 place-items-center rounded-full bg-primary-fill text-primary-fill-foreground">
                      <Check size={10} strokeWidth={3} animateOnHover={false} />
                    </span>
                  ) : null}
                </>
              }
            />
          );
        })}
      </RadioGroup>
    </div>
  );
}
