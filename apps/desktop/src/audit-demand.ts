import { createContext, useContext, useLayoutEffect } from "react";

/** Adds or withdraws one view's need for the open call's captured bodies. */
export type AuditDemand = (delta: 1 | -1) => void;

/**
 * Provided by the records page, which decrypts the open call's captured
 * bodies only while a view on screen reads them: a body tab, a docked call
 * inspector, or the replacements of a redacted call. A view without the
 * provider, such as a detached inspector window, reads its own.
 */
export const AuditDemandContext = createContext<AuditDemand | null>(null);

/**
 * Asks for the open call's captured bodies while `active` holds. Registered
 * before paint, so the first frame already shows the read as under way.
 */
export function useAuditDemand(active: boolean): void {
  const demand = useContext(AuditDemandContext);
  useLayoutEffect(() => {
    if (!active || !demand) return;
    demand(1);
    return () => demand(-1);
  }, [active, demand]);
}
