// Map the public snake_case commands to the typed desktop services.
import { nativeBridge } from "./runtime";
import { agentsCommands } from "./commands-agents";
import { clientsCommands } from "./commands-clients";
import { connectCommands } from "./commands-connect";
import { coreCommands } from "./commands-core";
import { pluginsCommands } from "./commands-plugins";
import { releaseCommands } from "./commands-release";
import { windowCommands } from "./commands-window";
import type { CommandTable } from "./types";

export const commandTable: CommandTable = {
  ...coreCommands,
  ...connectCommands,
  ...windowCommands,
  ...clientsCommands,
  ...agentsCommands,
  ...releaseCommands,
  ...pluginsCommands,
};

/** Reports whether the page runs in the desktop app. */
export function isDesktopHost(): boolean {
  return nativeBridge() !== undefined;
}

/**
 * Calls a host command. A failed call rejects with the error's message, a
 * string, so callers keep their error handling.
 */
export async function invoke<T>(
  command: string,
  args?: Record<string, unknown>,
): Promise<T> {
  const call = commandTable[command];
  if (!Object.hasOwn(commandTable, command))
    throw `unknown desktop command: ${command}`;
  try {
    return (await call(args ?? {})) as T;
  } catch (error) {
    throw error instanceof Error ? error.message : error;
  }
}
