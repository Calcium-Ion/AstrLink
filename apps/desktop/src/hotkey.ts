import type { DesktopPlatform } from "./window-chrome";

// Canonical NSGo order, matching internal/shell/accelerator.
const modifiers = ["mod", "ctrl", "alt", "shift", "meta"];
const keyName = /^(?:[a-z0-9]|f(?:[1-9]|1[0-2])|space)$/;

export function isHotkey(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const parts = value.split("+");
  if (!keyName.test(parts.pop() ?? "")) return false;
  if (!parts.some((part) => part !== "shift")) return false;
  if (
    parts.includes("mod") &&
    (parts.includes("ctrl") || parts.includes("meta"))
  )
    return false;
  let previous = -1;
  for (const part of parts) {
    const index = modifiers.indexOf(part);
    if (index <= previous) return false;
    previous = index;
  }
  return true;
}

export function recordHotkey(
  event: KeyboardEvent,
  platform: DesktopPlatform,
): string | null {
  if (event.code.startsWith("Numpad")) return null;
  let name =
    event.key === " " || event.code === "Space"
      ? "space"
      : event.key.toLowerCase();
  // Carbon uses ANSI positions. Option can also produce a dead key, and
  // Shift can turn the number row into punctuation on any platform.
  if (platform === "macos" || !keyName.test(name)) {
    const code = /^(?:Key([A-Z])|Digit([0-9]))$/.exec(event.code);
    if (code) name = (code[1] ?? code[2]).toLowerCase();
  }
  const shortcut = [
    event.ctrlKey && "ctrl",
    event.altKey && "alt",
    event.shiftKey && "shift",
    event.metaKey && "meta",
    name,
  ]
    .filter(Boolean)
    .join("+");
  return isHotkey(shortcut) ? shortcut : null;
}

export function formatHotkey(
  shortcut: string,
  platform: DesktopPlatform,
): string {
  const mac = platform === "macos";
  const labels: Record<string, string> = {
    mod: mac ? "Cmd" : "Ctrl",
    ctrl: "Ctrl",
    alt: mac ? "Option" : "Alt",
    shift: "Shift",
    meta: mac ? "Cmd" : platform === "windows" ? "Win" : "Super",
    space: "Space",
  };
  return shortcut
    .split("+")
    .map((part) => labels[part] ?? part.toUpperCase())
    .join("+");
}
