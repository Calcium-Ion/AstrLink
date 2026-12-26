import type { ComponentProps, ComponentType } from "react";

import { LodyMono, PaseoMono, T3CodeMono } from "@/components/brand-icons";
import { requestClient } from "../client-catalog";
import { clientBrandMark, clientIconSize } from "../client-setup-clients";
import { Bot } from "@/components/icons";
import { cn } from "@/lib/utils";
import { i18n, useT } from "../i18n";
import type { ClientHost, ClientType } from "../request-record-model";

const hosts = {
  lody: { name: "Lody", Mark: LodyMono },
  paseo: { name: "Paseo", Mark: PaseoMono },
  t3_code: { name: "T3 Code", Mark: T3CodeMono },
} satisfies Record<
  ClientHost,
  { name: string; Mark: ComponentType<{ size: number; className: string }> }
>;

/** Product name of a detected host orchestrator, or empty when none. */
export function clientHostName(clientHost?: ClientHost | null): string {
  return clientHost ? hosts[clientHost].name : "";
}

/** Monochrome brand mark of a host orchestrator. */
export function ClientHostMark({
  clientHost,
  className,
  size = 14,
}: {
  clientHost: ClientHost;
  className?: string;
  size?: number;
}) {
  const { Mark } = hosts[clientHost];
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex shrink-0 items-center justify-center text-foreground",
        className,
      )}
      style={{ width: size, height: size }}
    >
      <Mark className="size-full" size={size} />
    </span>
  );
}

/** Subtle neutral pill showing the host orchestrator in a detail header. */
export function ClientHostPill({
  clientHost,
  className,
}: {
  clientHost: ClientHost;
  className?: string;
}) {
  const t = useT();
  const host = clientHostName(clientHost);
  const title = t("records.clientHost", { host });
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1 rounded border border-border bg-muted px-1.5 py-0.5 text-micro leading-none font-medium text-text-secondary",
        className,
      )}
      data-client-host={clientHost}
      data-testid="client-host-pill"
      title={title}
    >
      <ClientHostMark clientHost={clientHost} size={12} />
      <span>{host}</span>
    </span>
  );
}

/** Product name of a detected client, or the unknown-client label. */
export function clientTypeName(clientType?: ClientType | null): string {
  return (
    (clientType && requestClient(clientType)?.name) ||
    i18n.t("records.unknownClient")
  );
}

/** Decorative marks for a group of clients whose names are shown beside them. */
export function ClientTypeIcons({
  clientTypes,
  className,
  size = 16,
}: {
  clientTypes: readonly ClientType[];
  className?: string;
  size?: number;
}) {
  return (
    <span className={cn("flex shrink-0 items-center gap-1", className)}>
      {clientTypes.map((clientType) => (
        <ClientTypeIcon
          clientType={clientType}
          decorative
          key={clientType}
          size={size}
        />
      ))}
    </span>
  );
}

/**
 * Clients with how many of something each one has, in the order given. Past
 * `limit`, the remaining clients fold into one "+N" that counts them.
 */
export function ClientTypeCounts({
  className,
  clients,
  label,
  limit = 4,
  size = 14,
  ...props
}: Omit<ComponentProps<"span">, "children"> & {
  clients: readonly { clientType: ClientType; count: number }[];
  /** Names every client and count, for assistive technology and on hover. */
  label: string;
  limit?: number;
  size?: number;
}) {
  const shown = clients.length > limit ? clients.slice(0, limit - 1) : clients;
  const hidden = clients.length - shown.length;
  return (
    <span
      {...props}
      aria-label={label}
      className={cn(
        "inline-flex shrink-0 items-center gap-2 tabular-nums",
        className,
      )}
      role="img"
      title={label}
    >
      {shown.map(({ clientType, count }) => (
        <span className="inline-flex items-center gap-0.5" key={clientType}>
          <ClientTypeIcon clientType={clientType} decorative size={size} />
          {count > 1 ? count : null}
        </span>
      ))}
      {hidden > 0 ? <span>+{hidden}</span> : null}
    </span>
  );
}

/** Named, non-interactive mark suitable for use inside a clickable record row. */
export function ClientTypeIcon({
  clientHost,
  clientType,
  className,
  decorative = false,
  size = 20,
}: {
  clientHost?: ClientHost | null;
  clientType?: ClientType | null;
  className?: string;
  /** Hide the mark from assistive technology when its name is shown beside it. */
  decorative?: boolean;
  size?: number;
}) {
  const t = useT();
  const client = clientType ? requestClient(clientType) : undefined;
  const clientName = client?.name ?? t("records.unknownClient");
  const hostName = clientHostName(clientHost);
  const label = hostName
    ? t("records.clientTypeWithHost", { client: clientName, host: hostName })
    : t("records.clientType", { client: clientName });
  const Mark = client && clientBrandMark(client.id);
  const agentSlotSize = clientHost ? Math.round(size * 0.9) : size;
  // Pi's filled mark and the monogram tile reach the viewBox edges and look
  // heavier than the outline marks. Inset them while keeping every slot equal.
  const markSize = client
    ? Mark
      ? clientIconSize(client.id, agentSlotSize)
      : agentSlotSize * 0.8
    : agentSlotSize;
  const agentMark = (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex shrink-0 items-center justify-center",
        client ? "text-foreground" : "text-muted-foreground",
      )}
      style={{ width: agentSlotSize, height: agentSlotSize }}
    >
      <span
        className="inline-flex"
        style={{ width: markSize, height: markSize }}
      >
        {Mark ? (
          <Mark className="size-full" size={markSize} />
        ) : client ? (
          <span className="flex size-full items-center justify-center rounded-sm bg-foreground text-micro leading-none font-semibold text-background">
            {client.name[0]}
          </span>
        ) : (
          <Bot className="size-full" size={markSize} />
        )}
      </span>
    </span>
  );

  if (clientHost) {
    const hostSize = Math.max(10, Math.round(size * 0.7));
    return (
      <span
        {...(decorative
          ? { "aria-hidden": true }
          : { "aria-label": label, role: "img", title: label })}
        className={cn(
          "inline-flex shrink-0 items-center gap-0.5 text-foreground",
          className,
        )}
        data-client-host={clientHost}
        style={{ height: size }}
      >
        <ClientHostMark clientHost={clientHost} size={hostSize} />
        <span
          aria-hidden="true"
          className="text-micro leading-none text-muted-foreground/70 select-none"
        >
          ›
        </span>
        {agentMark}
      </span>
    );
  }

  return (
    <span
      {...(decorative
        ? { "aria-hidden": true }
        : { "aria-label": label, role: "img", title: label })}
      className={cn(
        // Mono brand marks paint with currentColor and their brand colour is
        // black; muting them would gray out the logo. Only the fallback is muted.
        "inline-flex shrink-0 items-center justify-center",
        client ? "text-foreground" : "text-muted-foreground",
        className,
      )}
      style={{ width: size, height: size }}
    >
      {agentMark}
    </span>
  );
}
