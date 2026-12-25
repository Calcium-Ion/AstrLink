// What the host sees on the screen for the desktop pets: the other apps'
// windows, the Dock, the floor and the menu bar, in the pet window's points.

/** Another app's window. */
export interface Win {
  id: number;
  kind: string;
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface Frames {
  /** Other apps' windows, front to back. */
  wins: Win[];
  dock: { x0: number; x1: number; y: number } | null;
  floor: number;
  /** The menu bar's height. */
  top: number;
  /** An app is full screen: the pets keep out of its way. */
  full: boolean;
}

/**
 * A pet window's move to another screen: add `dx`, `dy` to a point in its
 * old points to get the same spot in its new ones; `w`, `h` is its new size.
 */
export interface ScreenMove {
  dx: number;
  dy: number;
  w: number;
  h: number;
}

export interface IdleReading {
  idle: number;
  away: number;
}

/** The host's idle reading, or null if it is not one. */
export function readIdle(payload: unknown): IdleReading | null {
  if (typeof payload !== "object" || payload === null) return null;
  const { idle, away } = payload as { idle?: unknown; away?: unknown };
  return typeof idle === "number" &&
    Number.isFinite(idle) &&
    typeof away === "number" &&
    Number.isFinite(away)
    ? { idle, away }
    : null;
}

/** The host's screen move, or null if it is not one. */
export function readScreenMove(payload: unknown): ScreenMove | null {
  if (typeof payload !== "object" || payload === null) return null;
  const { dx, dy, w, h } = payload as Partial<
    Record<keyof ScreenMove, unknown>
  >;
  const nums = [dx, dy, w, h];
  return nums.every((n) => typeof n === "number" && Number.isFinite(n)) &&
    (w as number) > 0 &&
    (h as number) > 0
    ? { dx: dx as number, dy: dy as number, w: w as number, h: h as number }
    : null;
}
