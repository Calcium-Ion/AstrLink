import { i18n, type useT } from "./i18n";
import type { RelayRoute } from "./acp-relay-model";
import { StatusDot, type StatusTone } from "@/components/StatusDot";
import { LoaderCircle } from "@/components/icons";

export type Translate = ReturnType<typeof useT>;

export interface StatusLineValue {
  tone: StatusTone;
  text: string;
  working?: boolean;
}

function withDetail(text: string, detail?: string) {
  return detail ? `${text} · ${detail}` : text;
}

/** A route an editor or skill can start right now. */
export function routeReady(route: RelayRoute) {
  return (
    route.enabled &&
    route.available &&
    (!route.probe || route.probe.state === "ok")
  );
}

export function routeLine(route: RelayRoute, t: Translate): StatusLineValue {
  const state = (key: string) => t(`acpRelay.agentState.${key}`);
  if (!route.enabled)
    return route.available
      ? { tone: "neutral", text: state("paused") }
      : { tone: "pending", text: state("missing") };
  switch (route.probe?.state) {
    case "preparing":
      return {
        tone: "pending",
        working: true,
        text: withDetail(state("preparing"), route.probe.detail),
      };
    case "checking":
      return { tone: "pending", working: true, text: state("checking") };
    case "failed":
    case "prepareFailed":
      return {
        tone: "negative",
        text: withDetail(state(route.probe.state), route.probe.detail),
      };
  }
  if (!route.available) return { tone: "negative", text: state("missing") };
  return {
    tone: "positive",
    text: state(route.probe?.state === "ok" ? "ok" : "shared"),
  };
}

export function listOf(items: string[]) {
  return new Intl.ListFormat(i18n.language, {
    style: "narrow",
    type: "conjunction",
  }).format(items);
}

export function StatusLine({ line }: { line: StatusLineValue }) {
  return (
    <span className="flex min-w-0 items-center gap-1.5 text-xs text-text-secondary">
      {line.working ? (
        <LoaderCircle
          aria-hidden="true"
          className="size-3 shrink-0 animate-spin"
        />
      ) : (
        <StatusDot tone={line.tone} />
      )}
      <span className="truncate" title={line.text}>
        {line.text}
      </span>
    </span>
  );
}
