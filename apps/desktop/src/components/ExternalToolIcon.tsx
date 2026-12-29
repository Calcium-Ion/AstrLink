// Official mark from https://app.keenable.ai/favicon.svg
import keenableLogo from "@/assets/keenable-logo.svg";
import { searchPreset, type BuiltinToolKind } from "@/builtin-tools-model";
import {
  DeepSeekColor,
  ExaColor,
  TavilyColor,
  OpenAIMono,
} from "./brand-icons";
import { ImageDown, SlidersHorizontal } from "./icons";

/** Keep the marks on the picker and saved service rows in sync. */
export function ExternalToolIcon({
  kind,
  base,
  size = 18,
}: {
  kind: BuiltinToolKind;
  base?: string;
  size?: number;
}) {
  if (kind === "image_generation")
    return base && new URL(base).hostname === "api.openai.com" ? (
      <OpenAIMono size={size} />
    ) : (
      <ImageDown size={size} />
    );
  switch (searchPreset(base)?.id) {
    case "deepseek":
      return <DeepSeekColor className="dark:brightness-150" size={size} />;
    case "exa":
      return <ExaColor className="dark:brightness-175" size={size} />;
    case "tavily":
      return <TavilyColor size={size} />;
    case "keenable":
      return (
        <img
          src={keenableLogo}
          alt=""
          aria-hidden="true"
          width={size}
          height={size}
        />
      );
    default:
      return (
        <SlidersHorizontal size={size - 3} className="text-text-secondary" />
      );
  }
}
