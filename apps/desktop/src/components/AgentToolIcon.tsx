import { ClientMark } from "@/components/ClientMark";
import { skillClientId } from "../client-catalog";
import type { AgentToolId } from "../agent-install-model";
import { cn } from "@/lib/utils";

export type AgentToolIconId = AgentToolId;
export function AgentToolIcon({
  className,
  id,
  size = 20,
}: {
  className?: string;
  id: AgentToolIconId;
  size?: number;
}) {
  return (
    <span
      aria-hidden="true"
      className={cn(
        "inline-flex shrink-0 items-center justify-center",
        className,
      )}
      style={{ height: size, width: size }}
    >
      <ClientMark client={skillClientId(id)} size={size} />
    </span>
  );
}
