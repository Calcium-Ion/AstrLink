import type { Pen, TraceClip, TracePath, TracePalette } from "./live-crew-draw";
import claudeArt from "./live-crew-art/claude.json";
import codexArt from "./live-crew-art/codex.json";
import deepseekArt from "./live-crew-art/deepseek.json";
import geminiArt from "./live-crew-art/gemini.json";
import hatArt from "./live-crew-art/hard-hat.json";
import type { ClientType } from "./request-record-model";

/**
 * The crew draw their own traced parts at every size, with articulated arms
 * and props on a pixel grid. The large rig keeps its original cell art.
 *
 * A girl's size is given as `scale`: logical px a unit, the critters' art
 * pixel size; she stands 34 units tall at any resolution.
 */

export type Shape = (x: number, y: number) => string | null | undefined;
/** A held thing: a shape and the box it fits in, in units. */
export interface Prop {
  s: Shape;
  box: Box;
  /** The small portraits have a fitted, traced version of this prop. */
  kind?: "hardHat";
}
type Box = readonly [number, number, number, number];
type P = { x: number; y: number };

/** The body's middle and the line under the shoes, in units. */
export const CX = 15.5;
export const FOOT = 34;
/** How far a sitting girl drops, in units: whole cells at either resolution. */
export const SIT = 4;
const SH_X = 3.9;
const SH_Y = 20.3;
const UPPER = 4.0;
const FORE = 3.8;

const ell = (
  x: number,
  y: number,
  cx: number,
  cy: number,
  rx: number,
  ry: number,
) => ((x - cx) / rx) ** 2 + ((y - cy) / ry) ** 2 <= 1;
const clamp = (v: number, lo: number, hi: number) =>
  Math.max(lo, Math.min(hi, v));

type Layer = Map<number, string>;

/** Cells of one resolution: columns from the middle, rows up from the feet. */
class Grid {
  readonly c0: number;
  readonly c1: number;
  readonly r0: number;
  readonly r1: number;
  readonly w: number;
  readonly h: number;

  constructor(readonly k: number) {
    this.c0 = this.col(-10);
    this.c1 = this.col(41) + 1;
    this.r0 = this.row(-8);
    this.r1 = this.row(41) + 1;
    this.w = this.c1 - this.c0;
    this.h = this.r1 - this.r0;
  }

  col(x: number) {
    return Math.floor((x - CX) * this.k + 0.5);
  }

  row(y: number) {
    return Math.floor((y - FOOT) * this.k);
  }

  idx(c: number, r: number) {
    return (r - this.r0) * this.w + (c - this.c0);
  }

  has(c: number, r: number) {
    return c >= this.c0 && c < this.c1 && r >= this.r0 && r < this.r1;
  }

  cOf(i: number) {
    return (i % this.w) + this.c0;
  }

  rOf(i: number) {
    return Math.floor(i / this.w) + this.r0;
  }

  /** Cells at least 4/9 covered take their most common color. */
  sample(shape: Shape, box?: Box): Layer {
    const out: Layer = new Map();
    const n = new Map<string, number>();
    const c0 = box ? Math.max(this.c0, this.col(box[0]) - 1) : this.c0;
    const c1 = box ? Math.min(this.c1, this.col(box[2]) + 2) : this.c1;
    const r0 = box ? Math.max(this.r0, this.row(box[1]) - 1) : this.r0;
    const r1 = box ? Math.min(this.r1, this.row(box[3]) + 2) : this.r1;
    for (let r = r0; r < r1; r += 1)
      for (let c = c0; c < c1; c += 1) {
        n.clear();
        let covered = 0;
        for (const fy of [0.2, 0.5, 0.8])
          for (const fx of [0.2, 0.5, 0.8]) {
            const v = shape(
              CX + (c - 0.5 + fx) / this.k,
              FOOT + (r + fy) / this.k,
            );
            if (!v) continue;
            covered += 1;
            n.set(v, (n.get(v) ?? 0) + 1);
          }
        if (covered < 4) continue;
        let best = "";
        let most = 0;
        for (const [v, count] of n)
          if (count > most) {
            best = v;
            most = count;
          }
        out.set(this.idx(c, r), best);
      }
    return out;
  }
}

const FINE = new Grid(1.5);
/** Logical px per fine cell of a standing crew portrait. */
export const PORTRAIT_PIXEL = 1.25;
export const PORTRAIT_UNIT = FINE.k * PORTRAIT_PIXEL;
const COARSE = new Grid(1);
/** The desktop pet's own, finer still, for her hair and face up close. */
const PET = new Grid(2.1);

/** From this size up a girl is the desktop pet and gets the big face. */
const BIG = 4;

const halves = (cell: number) =>
  Math.abs(cell * 2 - Math.round(cell * 2)) < 1e-6 && cell >= 0.5;

/** On narrow canvases use the smaller drawing before fine cells overlap. */
function gridFor(scale: number, m: number, big: boolean): Grid {
  // Keep the hands and tools on their original grid at the new portrait size.
  if (!big && scale === PORTRAIT_UNIT) return m >= 1 ? FINE : COARSE;
  if (big && halves(scale / PET.k)) return PET;
  if (!big && scale * m < FINE.k) return COARSE;
  return halves(scale / FINE.k) ? FINE : COARSE;
}

/** Distance to the bone a→b, how far along it, and which side (+ away from the light). */
function segDist(x: number, y: number, a: P, b: P): [number, number, number] {
  const vx = b.x - a.x;
  const vy = b.y - a.y;
  const len2 = vx * vx + vy * vy || 1e-6;
  const t = clamp(((x - a.x) * vx + (y - a.y) * vy) / len2, 0, 1);
  const px = a.x + vx * t;
  const py = a.y + vy * t;
  const len = Math.sqrt(len2);
  let nx = -vy / len;
  let ny = vx / len;
  if (nx * 0.5 + ny < 0) {
    nx = -nx;
    ny = -ny;
  }
  return [Math.hypot(x - px, y - py), t, (x - px) * nx + (y - py) * ny];
}

// ---------- the girls ----------

interface ArmStyle {
  sleeve: string;
  shade: string;
  cuff: string;
  /** A highlight on the puff, if any. */
  shine?: string;
  puff: number;
  upper: number;
  fore: number;
  hand: number;
  /** How much of the forearm the cuff covers, 0 → 1. */
  cuffFrom: number;
}

interface LegStyle {
  stocking: string;
  shoe: string;
  /** A strap across the shoe. */
  trim?: string;
}

export interface Hand {
  /** Where the hand is, in units (standing frame unless the pose sits). */
  x: number;
  y: number;
  /** In front of the face (a hand at the chin, a visor); else behind it. */
  front?: boolean;
  /** Behind the body, for hands clasped at the back. */
  back?: boolean;
  /** An open palm, a little bigger. */
  open?: boolean;
  /** Roughly where the elbow should go, when out-and-down is wrong. */
  elbow?: readonly [number, number];
}

/**
 * Rows of palette letters from cell (x, y) of a grid, columns from the
 * middle and rows up from the feet: `.` is clear and, in a change laid over
 * another layer, a space keeps what is under it.
 */
export interface ArtPatch {
  x: number;
  y: number;
  rows: string[];
}

interface Portrait {
  pal: Readonly<Record<string, string>>;
  arm: ArmStyle;
  idle: { near: Hand; far: Hand; mouth: Mouth };
  height: number;
  bottom: number;
  cx: number;
  /** Fit the shell to the hairline and reveal the pieces in front of the brim. */
  hardHat: { scaleX: number; y: number; halfWidth?: number; front: string };
  paint: TracePalette;
  parts: Readonly<Record<string, readonly TracePath[]>>;
}

/** One girl's parts sampled onto one grid. */
interface GirlLayers {
  torso: ArtPatch;
  /** Hair behind her at sway 0, and what a sway of -1 or 1 changes. */
  back: Record<"-1" | "0" | "1", ArtPatch>;
  /** Face, fringe and what she wears in her hair, the same way. */
  head: Record<"-1" | "0" | "1", ArtPatch>;
  /** Her tail at rest and what a wag changes. */
  tail?: Record<"0" | "1", ArtPatch>;
}

interface Girl {
  pal: Readonly<Record<string, string>>;
  arm: ArmStyle;
  /** How she stands with nothing to do: her own habit. */
  idle: { near: Hand; far: Hand };
  legs: LegStyle;
  rim: Readonly<Record<string, string>>;
  /** Darker shades, for the shadow under the chin. */
  shade: Readonly<Record<string, string>>;
  /** Her parts on each grid, by cells a unit. */
  grids: Readonly<Record<string, GirlLayers>>;
}

/** The crew portrait and the optional large cell rig. */
export interface GirlArt {
  small: Portrait;
  big?: Girl;
}

const ARTS: Partial<Record<ClientType, GirlArt>> = {
  claude_code: claudeArt as GirlArt,
  codex: codexArt as GirlArt,
  deepseek_harness: deepseekArt as GirlArt,
  gemini_cli: geminiArt as GirlArt,
};

/** Clients drawn as a musume rather than a critter. */
export const isGirl = (client: ClientType) => client in ARTS;

/** Lays `p` over `base` (a copy), or reads it alone. */
function paint(grid: Grid, p: ArtPatch, base?: Layer): Layer {
  const out: Layer = new Map(base);
  p.rows.forEach((line, i) => {
    for (let j = 0; j < line.length; j += 1) {
      const v = line[j];
      if (v === " ") continue;
      const at = grid.idx(p.x + j, p.y + i);
      if (v === ".") out.delete(at);
      else out.set(at, v);
    }
  });
  return out;
}

interface Built {
  girl: Girl;
  grid: Grid;
  layers: GirlLayers;
  back: Map<number, Layer>;
  head: Map<number, Layer>;
  tail: Map<number, Layer>;
  legs: Map<string, Layer>;
  torso: Layer;
}

const built = new Map<string, Built>();

function build(client: ClientType, grid: Grid): Built {
  const key = `${client}|${grid.k}`;
  let b = built.get(key);
  if (!b) {
    const girl = ARTS[client]!.big!;
    const layers = girl.grids[String(grid.k)];
    b = {
      girl,
      grid,
      layers,
      back: new Map(),
      head: new Map(),
      tail: new Map(),
      legs: new Map(),
      torso: paint(grid, layers.torso),
    };
    built.set(key, b);
  }
  return b;
}

function memo<K>(m: Map<K, Layer>, k: K, make: () => Layer): Layer {
  let v = m.get(k);
  if (!v) m.set(k, (v = make()));
  return v;
}

/** A part at rest, or with a sway's change laid over it. */
function swayed(
  grid: Grid,
  part: Readonly<Record<string, ArtPatch>>,
  k: number,
): Layer {
  const rest = paint(grid, part["0"]);
  const change = k ? part[String(k)] : undefined;
  return change ? paint(grid, change, rest) : rest;
}

const backOf = (b: Built, sway: number) =>
  memo(b.back, sway, () => swayed(b.grid, b.layers.back, sway));

const tailOf = (b: Built, wag: number) =>
  memo(b.tail, wag, () =>
    b.layers.tail ? swayed(b.grid, b.layers.tail, wag) : new Map(),
  );

const headOf = (b: Built, sway: number) =>
  memo(b.head, sway, () => swayed(b.grid, b.layers.head, sway));

/**
 * Legs under the skirt; sitting, shoes poking out in front of it, or, perched
 * on an edge, legs hanging below the seat, a lifted one swung up.
 */
function legsOf(
  b: Built,
  lift: readonly [number, number],
  sit: boolean,
  perch: boolean,
) {
  return memo(
    b.legs,
    `${lift.join(",")}|${sit ? 1 : 0}${perch ? 1 : 0}`,
    () => {
      const st = b.girl.legs;
      return b.grid.sample(
        (x, y) => {
          for (const n of [0, 1]) {
            const s = n ? 1 : -1;
            if (sit && perch) {
              const sy = 36.2 - lift[n] * 1.8;
              if (ell(x, y, CX + s * 1.9, sy, 1.6, 1.1) && y > sy - 0.8)
                return st.trim &&
                  y < sy - 0.2 &&
                  Math.abs(x - (CX + s * 1.9)) < 1.2
                  ? st.trim
                  : st.shoe;
              if (Math.abs(x - (CX + s * 1.8)) <= 1.2 && y >= 31 && y <= sy)
                return st.stocking;
              continue;
            }
            if (sit) {
              if (ell(x, y, CX + s * 2.5, 33.1, 1.7, 0.95))
                return st.trim && Math.abs(x - (CX + s * 2.3)) < 0.35
                  ? st.trim
                  : st.shoe;
              continue;
            }
            const sy = 33.0 - lift[n];
            if (ell(x, y, CX + s * 2.4, sy, 1.6, 1.0) && y > sy - 0.8)
              return st.trim &&
                y < sy - 0.2 &&
                Math.abs(x - (CX + s * 2.4)) < 1.2
                ? st.trim
                : st.shoe;
            if (Math.abs(x - (CX + s * 2.2)) <= 1.0 && y >= 28.6 && y <= sy)
              return st.stocking;
          }
          return null;
        },
        [10, 27, 21, 40],
      );
    },
  );
}

// ---------- faces ----------

export type Eyes = "open" | "closed" | "happy" | "dizzy" | "sleepy";
export type Mouth = "dot" | "smile" | "o" | "wide" | "cat" | "flat";
export interface Look {
  eyes: Eyes;
  /** Pupils: -1 toward the far side, 1 toward the near side. */
  lx: number;
  /** -1 up, 1 down. */
  ly: number;
  mouth: Mouth;
  blush: number;
  /** The far eye shut, looking through something with the near one. */
  wink?: boolean;
}

export const plainLook = (): Look => ({
  eyes: "open",
  lx: 0,
  ly: 0,
  mouth: "dot",
  blush: 0,
});

type Dot = readonly [number, number, string];

/** A face for one resolution. Eye rows are written for the far eye, its outer side first. */
interface FaceArt {
  /** The column of the far eye's lash flick; the eye follows to the right. */
  eyeL: number;
  eyes: Record<string, readonly string[]>;
  /** Per open eye: the catchlight's row and the pupil's row. Without one
   * the eye is drawn as written and its pupil keeps still. */
  shine: Record<string, readonly [number, number]>;
  /** The catchlight's cells from the eye's left column: [column, row offset]. */
  light: ReadonlyArray<readonly [number, number]>;
  /** A small low catchlight, [column, row], for open and lowered eyes. */
  glint?: readonly [number, number];
  /** The pupil's columns from the eye's left column, and its height in rows. */
  pupil: readonly number[];
  pupilH?: number;
  /** Cheek and blush columns, on the mouth's row and `cheekRows` above it. */
  cheeks: readonly number[];
  blush: readonly number[];
  cheekRows?: readonly number[];
  mouths: Record<Mouth, readonly Dot[]>;
  /** Where the eyes' top row and the mouth are, in units. */
  eyeY?: number;
  mouthY?: number;
}

const BIG_COARSE_FACE: FaceArt = {
  eyeL: -6,
  eyes: {
    open: ["EEEEE", ".dddd", ".dEEd", ".elle", "..ee."],
    up: ["EEEEE", ".dEEd", ".dddd", ".eeee", "..ee."],
    down: [".....", "EEEEE", ".dEEd", ".elle", "..ee."],
    sleepy: [".....", ".....", "EEEEE", ".dEEd", "..ee."],
    closed: [".....", ".....", "EE..E", "..EE.", "....."],
    happy: [".....", "..EE.", ".E..E", ".....", "....."],
    dizzy: [".....", ".E..E", "..EE.", ".E..E", "....."],
  },
  shine: { open: [1, 2], up: [1, 1], down: [2, 2], sleepy: [3, 3] },
  light: [[0, 0]],
  pupil: [1, 2],
  cheeks: [4],
  blush: [3, 5],
  mouths: {
    dot: [[0, 0, "M"]],
    flat: [[0, 0, "M"]],
    smile: [
      [-1, 0, "M"],
      [0, 1, "M"],
      [1, 0, "M"],
    ],
    cat: [
      [-1, 0, "M"],
      [0, 1, "M"],
      [1, 0, "M"],
    ],
    o: [
      [0, 0, "M"],
      [0, 1, "M"],
    ],
    wide: [
      [-1, 0, "M"],
      [0, 0, "M"],
      [1, 0, "M"],
      [-1, 1, "M"],
      [0, 1, "Q"],
      [1, 1, "M"],
    ],
  },
};

/**
 * The face for a big girl (the desktop pet), on the fine grid. Up close the
 * small face's square eyes and lowered lids read as a cold stare, so these
 * are taller and rounder with a big catchlight, look down by moving the
 * pupil instead of the lid, and sit over soft cheeks and a small mouth.
 */
const BIG_FACE: FaceArt = {
  eyeL: -9,
  eyeY: 12.6,
  mouthY: 18.6,
  eyes: {
    open: [
      "..EEEE.",
      "EEEEEEE",
      ".EddddE",
      ".dddddd",
      ".ddEEdd",
      ".edEEde",
      ".eellee",
      "..eeee.",
    ],
    up: [
      "..EEEE.",
      "EEEEEEE",
      ".EdEEdE",
      ".ddEEdd",
      ".dddddd",
      ".edddde",
      ".eellee",
      "..eeee.",
    ],
    down: [
      "..EEEE.",
      "EEEEEEE",
      ".EddddE",
      ".dddddd",
      ".dddddd",
      ".edEEde",
      ".eeEEee",
      "..eeee.",
    ],
    sleepy: [
      ".......",
      ".......",
      "..EEEE.",
      "EEEEEEE",
      ".EdEEdE",
      ".eellee",
      "..eeee.",
      ".......",
    ],
    closed: [
      ".......",
      ".......",
      ".......",
      ".......",
      "EE....E",
      ".EEEEE.",
      ".......",
      ".......",
    ],
    happy: [
      ".......",
      ".......",
      "...EE..",
      "..E..E.",
      ".E....E",
      ".......",
      ".......",
      ".......",
    ],
    dizzy: [
      ".......",
      ".E....E",
      "..E..E.",
      "...EE..",
      "..E..E.",
      ".E....E",
      ".......",
      ".......",
    ],
  },
  shine: { open: [2, 4], up: [2, 2], down: [3, 5], sleepy: [4, 4] },
  light: [
    [1, 0],
    [2, 0],
    [1, 1],
    [2, 1],
  ],
  glint: [4, 6],
  pupil: [2, 3],
  pupilH: 2,
  cheeks: [6, 7, 8],
  blush: [5, 9],
  cheekRows: [0, -1],
  mouths: {
    dot: [[0, 0, "M"]],
    flat: [[0, 0, "M"]],
    smile: [
      [-1, 0, "M"],
      [0, 1, "M"],
      [1, 0, "M"],
    ],
    cat: [
      [-1, 0, "M"],
      [0, 1, "M"],
      [1, 0, "M"],
    ],
    o: [
      [0, 0, "M"],
      [0, 1, "Q"],
    ],
    wide: [
      [-1, 0, "M"],
      [0, 0, "M"],
      [1, 0, "M"],
      [-1, 1, "Q"],
      [0, 1, "Q"],
      [1, 1, "Q"],
      [0, 2, "M"],
    ],
  },
};

/**
 * The desktop pet's face on her own finer grid: eyes with a lash that flicks
 * out at the corner, an iris going light toward the bottom, two catchlights.
 */
const PET_FACE: FaceArt = {
  eyeL: -12,
  eyeY: 12.0,
  mouthY: 18.9,
  eyes: {
    open: [
      "..EEEEEE.",
      ".EEEEEEEE",
      "EEEddddEE",
      ".dddddddd",
      ".dddddddd",
      ".dddEEddd",
      ".ddeEEedd",
      ".deeeeeed",
      ".eeellee.",
      "..eellee.",
      "...eeee..",
    ],
    up: [
      "..EEEEEE.",
      ".EEEEEEEE",
      "EEEddddEE",
      ".dddEEddd",
      ".dddEEddd",
      ".dddddddd",
      ".ddeeeedd",
      ".deeeeeed",
      ".eeellee.",
      "..eellee.",
      "...eeee..",
    ],
    down: [
      "..EEEEEE.",
      ".EEEEEEEE",
      "EEEddddEE",
      ".dddddddd",
      ".dddddddd",
      ".dddddddd",
      ".dddEEddd",
      ".deeEEeed",
      ".eeellee.",
      "..eellee.",
      "...eeee..",
    ],
    sleepy: [
      ".........",
      ".........",
      ".........",
      ".........",
      "..EEEEEE.",
      "EEEEEEEEE",
      ".dddEEddd",
      ".deeeeeed",
      "..eellee.",
      "...eeee..",
      ".........",
    ],
    closed: [
      ".........",
      ".........",
      ".........",
      ".........",
      ".........",
      ".........",
      "EE......E",
      ".EE....EE",
      "..EEEEEE.",
      ".........",
      ".........",
    ],
    happy: [
      ".........",
      ".........",
      ".........",
      ".........",
      "...EEEE..",
      "..EE..EE.",
      ".EE....EE",
      ".E......E",
      ".........",
      ".........",
      ".........",
    ],
    dizzy: [
      ".........",
      ".........",
      ".........",
      "..E....E.",
      "...E..E..",
      "....EE...",
      "....EE...",
      "...E..E..",
      "..E....E.",
      ".........",
      ".........",
    ],
  },
  shine: { open: [3, 5], up: [5, 3], down: [3, 6], sleepy: [6, 6] },
  light: [
    [1, 0],
    [2, 0],
    [1, 1],
    [2, 1],
  ],
  glint: [6, 7],
  pupil: [3, 4],
  pupilH: 2,
  cheeks: [9, 10, 11],
  blush: [8, 12],
  cheekRows: [-4, -3],
  mouths: {
    dot: [[0, 0, "M"]],
    flat: [
      [-1, 0, "M"],
      [0, 0, "M"],
      [1, 0, "M"],
    ],
    smile: [
      [-2, 0, "M"],
      [-1, 1, "M"],
      [0, 1, "M"],
      [1, 1, "M"],
      [2, 0, "M"],
    ],
    cat: [
      [-1, 0, "M"],
      [0, 1, "M"],
      [1, 0, "M"],
    ],
    o: [
      [0, 0, "M"],
      [-1, 1, "M"],
      [0, 1, "Q"],
      [1, 1, "M"],
      [0, 2, "M"],
    ],
    wide: [
      [-2, 0, "M"],
      [-1, 0, "M"],
      [0, 0, "M"],
      [1, 0, "M"],
      [2, 0, "M"],
      [-1, 1, "Q"],
      [0, 1, "Q"],
      [1, 1, "Q"],
      [-1, 2, "M"],
      [0, 2, "M"],
      [1, 2, "M"],
    ],
  },
};

function paintFace(m: Layer, b: Built, look: Look) {
  const { grid } = b;
  const art =
    grid === PET ? PET_FACE : grid === FINE ? BIG_FACE : BIG_COARSE_FACE;
  const put = (c: number, r: number, v: string) => m.set(grid.idx(c, r), v);
  const mouth = grid.row(art.mouthY ?? 18);
  const tall = art.pupilH ?? 1;
  const width = art.eyes.open[0].length;
  const g = Math.round(clamp(look.lx, -1, 1));
  for (const side of [-1, 1]) {
    const top = grid.row(art.eyeY ?? 13);
    const kind =
      side < 0 && look.wink
        ? "closed"
        : look.eyes === "open"
          ? look.ly < 0
            ? "up"
            : look.ly > 0
              ? "down"
              : "open"
          : look.eyes;
    const rows = art.eyes[kind];
    const col = (k: number) => (side < 0 ? art.eyeL + k : -art.eyeL - k);
    for (let r = 0; r < rows.length; r += 1)
      for (let k = 1; k < width; k += 1) put(col(k), top + r, "S");
    rows.forEach((row, r) => {
      for (let k = 0; k < width; k += 1)
        if (row[k] !== ".") put(col(k), top + r, row[k]);
    });
    const shine = art.shine[kind];
    if (!shine) continue;
    // The pupil slides with a glance; the catchlights stay up and to the
    // left on both eyes, as the light does.
    const left = col(side < 0 ? 1 : width - 1);
    const [hr, pr] = shine;
    if (g)
      for (let r = pr; r < pr + tall; r += 1) {
        for (const k of art.pupil) put(left + k, top + r, "d");
        for (const k of art.pupil) put(left + k + g, top + r, "E");
      }
    for (const [k, r] of art.light)
      if (kind !== "sleepy" || r === 0) put(left + k + g, top + hr + r, "W");
    if (art.glint && (kind === "open" || kind === "down"))
      put(left + art.glint[0] + g, top + art.glint[1], "W");
  }
  for (const side of [-1, 1])
    for (const dr of art.cheekRows ?? [0]) {
      for (const k of art.cheeks) put(side * k, mouth + dr, "s");
      if (look.blush > 0.5)
        for (const k of art.blush) put(side * k, mouth + dr, "s");
    }
  for (const [c, r, v] of art.mouths[look.mouth]) put(c, mouth + r, v);
}

// ---------- arms ----------

function solve(s: P, h: P, side: number, hint?: readonly [number, number]) {
  let dx = h.x - s.x;
  let dy = h.y - s.y;
  let d = Math.hypot(dx, dy) || 0.001;
  const max = UPPER + FORE - 0.05;
  const min = Math.abs(UPPER - FORE) + 0.6;
  if (d > max || d < min) {
    const k = clamp(d, min, max) / d;
    dx *= k;
    dy *= k;
    d = Math.hypot(dx, dy);
  }
  const hand = { x: s.x + dx, y: s.y + dy };
  const a = (UPPER ** 2 - FORE ** 2 + d * d) / (2 * d);
  const hh = Math.sqrt(Math.max(0, UPPER ** 2 - a * a));
  const ux = dx / d;
  const uy = dy / d;
  const bx = s.x + ux * a;
  const by = s.y + uy * a;
  const c1 = { x: bx - uy * hh, y: by + ux * hh };
  const c2 = { x: bx + uy * hh, y: by - ux * hh };
  // Elbows bend out from the body, and down, unless told otherwise.
  const score = hint
    ? (c: P) => -Math.hypot(c.x - hint[0], c.y - hint[1])
    : (c: P) => (c.x - s.x) * side + (c.y - s.y) * 0.7;
  return { e: score(c1) >= score(c2) ? c1 : c2, h: hand };
}

/** Shared shoulder and elbow positions keep both sizes aligned with tools. */
function poseArms(pose: Pose, idle: Girl["idle"], drop: number) {
  const arm = (side: number, target?: Hand) => {
    // Resting hands go on the edge of a perch, or in the lap on the ground.
    const hand =
      target ??
      (pose.sit
        ? pose.perch
          ? { x: CX + side * 6.4, y: 27.4 + SIT }
          : { x: CX + side * 1.6, y: 27.2 + SIT, front: true }
        : side > 0
          ? idle.near
          : idle.far);
    const s = { x: CX + side * SH_X, y: SH_Y + drop };
    return { s, hand, ...solve(s, hand, side, hand.elbow) };
  };
  return [arm(-1, pose.far), arm(1, pose.near)];
}

function armLayers(grid: Grid, st: ArmStyle, s: P, e: P, h: P, open: boolean) {
  const fx = h.x - e.x;
  const fy = h.y - e.y;
  const fl = Math.hypot(fx, fy) || 1;
  const wrist = { x: h.x - (fx / fl) * 0.75, y: h.y - (fy / fl) * 0.75 };
  const hr = st.hand * (open ? 1.2 : 1);
  const sleeve: Shape = (x, y) => {
    const [df, tf, sf] = segDist(x, y, e, wrist);
    if (df <= st.fore) {
      if (tf > st.cuffFrom) return st.cuff;
      return sf > st.fore * 0.3 ? st.shade : st.sleeve;
    }
    const [du, tu, su] = segDist(x, y, s, e);
    const r = st.puff + (st.upper - st.puff) * clamp(tu * 1.4, 0, 1);
    if (du <= r) {
      if (st.shine && tu < 0.4 && su < -r * 0.3) return st.shine;
      return su > r * 0.3 ? st.shade : st.sleeve;
    }
    return null;
  };
  const hand: Shape = (x, y) =>
    ell(x, y, h.x, h.y, hr, hr * 0.95)
      ? x - h.x + (y - h.y) > hr * 0.9
        ? "Z"
        : "S"
      : null;
  const box: Box = [
    Math.min(s.x, e.x, h.x) - 2.5,
    Math.min(s.y, e.y, h.y) - 2.5,
    Math.max(s.x, e.x, h.x) + 2.5,
    Math.max(s.y, e.y, h.y) + 2.5,
  ];
  return { sleeve: grid.sample(sleeve, box), palm: grid.sample(hand, box) };
}

// ---------- poses ----------

export interface Pose {
  sit?: boolean;
  /** Rows the head sinks: breathing, nodding off. */
  nod?: number;
  /** Columns the head leans toward the near side. */
  lean?: number;
  /** Hair swinging: -1 back, 0, 1 forward. */
  sway?: number;
  /** Units each leg is lifted: [far, near]. */
  legs?: readonly [number, number];
  tail?: number;
  look?: Look;
  /** Small crew portraits type facing forward, with the keys below both hands. */
  typing?: { lap: boolean; tap: -1 | 0 | 1 };
  near?: Hand;
  far?: Hand;
  /** Held things behind the hair and the hands: a book. */
  props?: readonly Prop[];
  /** Held things over the face, under the hands: a cup at the lips. */
  held?: readonly Prop[];
  /** Things in front of everything: a hammer, a lens, a laptop lid. */
  over?: readonly Prop[];
  /** Names the props, for the cache. */
  key?: string;
  /** Things worn on her head (a hard hat, a hair clip), moving with it. */
  onHead?: readonly Prop[];
  /** Sitting on an edge, her legs hanging over it below her foot line. */
  perch?: boolean;
}

/** A hard hat: a dome over the crown and a brim at the forehead. */
export function hardHat(c: {
  color: string;
  light: string;
  shade: string;
}): Prop {
  return {
    kind: "hardHat",
    s: (x, y) => {
      const d = x - CX;
      if (y >= 5.0 && y <= 6.4 && Math.abs(d) <= 10.2)
        return y > 5.8 ? c.shade : c.color;
      if (y < 5.0 && ell(x, y, CX, 5.2, 8.2, 6.0)) {
        if (Math.abs(d + 2.6) < 0.6 && y < 3.6) return c.light;
        return d > 5 ? c.shade : c.color;
      }
      return null;
    },
    box: [CX - 11, -2, CX + 11, 7],
  };
}

interface Composed {
  cells: Array<readonly [number, number, string]>;
  hands: { near: P; far: P };
  /** How far her cells reach from the middle, and her top and bottom rows. */
  reach: number;
  top: number;
  bottom: number;
}

// A limb or prop gets a line on the lower of two touching parts. On the
// larger art only similar colors need that line.
const Z = {
  back: 1,
  armBack: 2,
  legs: 3,
  torso: 4,
  legsFront: 5,
  prop: 6,
  hair: 7,
  arm: 8,
  face: 9,
  held: 10,
  armFront: 11,
  over: 12,
};
const LIMB = new Set([Z.armBack, Z.prop, Z.arm, Z.held, Z.armFront, Z.over]);

/** Channels of `#rrggbb` or `rgb(…)`, the forms the scene's palette comes in. */
function rgbOf(color: string): [number, number, number] {
  if (color[0] === "#") {
    const n = Number.parseInt(color.slice(1, 7), 16);
    return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
  }
  const [r = 0, g = 0, b = 0] = (color.match(/[\d.]+/g) ?? []).map(Number);
  return [r, g, b];
}

function compose(client: ClientType, grid: Grid, pose: Pose): Composed {
  const b = build(client, grid);
  const g = b.girl;
  const size = grid.w * grid.h;
  const v: Array<string | null> = Array.from({ length: size }, () => null);
  const z = new Float32Array(size);
  const put = (
    c: number,
    r: number,
    color: string,
    depth: number,
    keep?: (d: number) => boolean,
  ) => {
    if (!grid.has(c, r)) return;
    const i = grid.idx(c, r);
    if (keep && v[i] && keep(z[i])) return;
    v[i] = color;
    z[i] = depth;
  };
  const blit = (
    m: Layer,
    dc: number,
    dr: number,
    depth: number | ((i: number) => number),
    keep?: (d: number) => boolean,
  ) => {
    for (const [i, c] of m)
      put(
        grid.cOf(i) + dc,
        grid.rOf(i) + dr,
        c,
        typeof depth === "number" ? depth : depth(i),
        keep,
      );
  };
  const props = (list: readonly Prop[] | undefined, depth: number) => {
    for (const p of list ?? []) blit(grid.sample(p.s, p.box), 0, 0, depth);
  };
  const sit = Boolean(pose.sit);
  const drop = sit ? Math.round(SIT * grid.k) : 0;
  const nod = pose.nod ?? 0;
  const lean = pose.lean ?? 0;
  const sway = clamp(Math.round(pose.sway ?? 0), -1, 1);

  const perch = sit && Boolean(pose.perch);
  const arms = poseArms(pose, g.idle, drop / grid.k).map(
    ({ s, e, h, hand }, i) => ({
      hand,
      h,
      // The near arm lies a hair over the far one.
      over: i * 0.5,
      ...armLayers(grid, g.arm, s, e, h, Boolean(hand.open)),
    }),
  );

  // Sitting on the floor, long hair lies on it.
  const floor = sit && !perch ? grid.row(FOOT) : Infinity;
  for (const [i, c] of backOf(b, sway))
    if (grid.rOf(i) + drop + nod < floor)
      put(grid.cOf(i) + lean, grid.rOf(i) + drop + nod, c, Z.back);
  blit(tailOf(b, pose.tail ?? 0), 0, drop, Z.back);
  for (const a of arms)
    if (a.hand.back) {
      blit(a.sleeve, 0, 0, Z.armBack + a.over);
      blit(a.palm, 0, 0, Z.armBack + a.over);
    }
  const legs = legsOf(b, pose.legs ?? [0, 0], sit, perch);
  if (!sit || perch) blit(legs, 0, 0, Z.legs);
  blit(b.torso, 0, drop, Z.torso);
  if (sit && !perch) blit(legs, 0, 0, Z.legsFront);
  props(pose.props, Z.prop);
  // The head: face cells are face, the rest is hair.
  const raw = headOf(b, sway);
  const head = new Map(raw);
  paintFace(head, b, pose.look ?? plainLook());
  blit(head, lean, drop + nod, (i) => {
    const r = raw.get(i);
    return !r || r === "S" || r === "Z" ? Z.face : Z.hair;
  });
  // What she wears lies over the hair as a held thing does, so a line parts them.
  for (const p of pose.onHead ?? [])
    blit(grid.sample(p.s, p.box), lean, drop + nod, Z.held);
  // A shadow on the dress under the chin.
  for (let i = grid.w; i < size; i += 1) {
    const c = v[i];
    if (c && z[i] === Z.torso && z[i - grid.w] === Z.face)
      v[i] = g.shade[c] ?? c;
  }
  props(pose.held, Z.held);
  for (const a of arms) {
    if (a.hand.back) continue;
    const depth = (a.hand.front ? Z.armFront : Z.arm) + a.over;
    const keep = a.hand.front ? undefined : (d: number) => d >= Z.face;
    blit(a.sleeve, 0, 0, depth, keep);
    blit(a.palm, 0, 0, depth, keep);
  }
  props(pose.over, Z.over);

  // One letter names her own color; anything longer is a prop's CSS color.
  const hex = (c: string) => (c.length > 1 ? c : (g.pal[c] ?? "#000000"));
  const alike = (a: string, c: string) => {
    const [r1, g1, b1] = rgbOf(hex(a));
    const [r2, g2, b2] = rgbOf(hex(c));
    return Math.hypot(r1 - r2, g1 - g2, b1 - b2) < 110;
  };
  const line = new Set<number>();
  for (let i = 0; i < size; i += 1) {
    const a = v[i];
    if (!a) continue;
    const c = grid.cOf(i);
    const r = grid.rOf(i);
    for (const [oc, or] of [
      [1, 0],
      [0, 1],
    ]) {
      if (!grid.has(c + oc, r + or)) continue;
      const j = grid.idx(c + oc, r + or);
      const d = v[j];
      if (!d || z[i] === z[j]) continue;
      if (!LIMB.has(Math.floor(z[i])) && !LIMB.has(Math.floor(z[j]))) continue;
      if (!alike(a, d)) continue;
      line.add(z[i] < z[j] ? i : j);
    }
  }
  // Up close a line takes the darkened color of what it edges: soft, not ink.
  const soft = (c: string) => {
    const [r1, g1, b1] = rgbOf(hex(c));
    const [r2, g2, b2] = rgbOf(hex("K"));
    const m = (a: number, b: number) =>
      Math.round(a * 0.32 + b * 0.68)
        .toString(16)
        .padStart(2, "0");
    return `#${m(r1, r2)}${m(g1, g2)}${m(b1, b2)}`;
  };
  for (const i of line) v[i] = soft(v[i]!);
  // Hair touching the outside gets its dark shade, then an outline goes round.
  const solid = (c: number, r: number) =>
    grid.has(c, r) && v[grid.idx(c, r)] !== null;
  const open = (i: number) => {
    const c = grid.cOf(i);
    const r = grid.rOf(i);
    return (
      !solid(c + 1, r) ||
      !solid(c - 1, r) ||
      !solid(c, r + 1) ||
      !solid(c, r - 1)
    );
  };
  const rim: Array<[number, string]> = [];
  for (let i = 0; i < size; i += 1) {
    const c = v[i];
    if (!c || (z[i] !== Z.hair && z[i] !== Z.back)) continue;
    const to = g.rim[c];
    if (to && open(i)) rim.push([i, to]);
  }
  for (const [i, to] of rim) v[i] = to;
  const edge: number[] = [];
  for (let i = 0; i < size; i += 1) {
    if (v[i]) continue;
    const c = grid.cOf(i);
    const r = grid.rOf(i);
    if (
      solid(c + 1, r) ||
      solid(c - 1, r) ||
      solid(c, r + 1) ||
      solid(c, r - 1)
    )
      edge.push(i);
  }
  const ink = edge.map((i) => {
    // The darkest thing it edges.
    let best = "K";
    let lum = Infinity;
    const c = grid.cOf(i);
    const r = grid.rOf(i);
    for (const [oc, or] of [
      [0, 1],
      [0, -1],
      [1, 0],
      [-1, 0],
    ]) {
      const n = solid(c + oc, r + or) ? v[grid.idx(c + oc, r + or)]! : null;
      if (!n) continue;
      const [cr, cg, cb] = rgbOf(hex(n));
      const l = cr * 0.3 + cg * 0.59 + cb * 0.11;
      if (l < lum) {
        lum = l;
        best = n;
      }
    }
    return soft(best);
  });
  edge.forEach((i, n) => (v[i] = ink[n]));
  const cells: Array<readonly [number, number, string]> = [];
  let reach = 0;
  let top = 0;
  let bottom = grid.r0;
  for (let i = 0; i < size; i += 1) {
    const c = v[i];
    if (!c) continue;
    const col = grid.cOf(i);
    const row = grid.rOf(i);
    cells.push([col, row, hex(c)]);
    reach = Math.max(reach, Math.abs(col));
    top = Math.min(top, row);
    bottom = Math.max(bottom, row);
  }
  return {
    cells,
    hands: { far: arms[0].h, near: arms[1].h },
    reach,
    top,
    bottom,
  };
}

// Props take the scene's colors, so each palette keeps its own poses.
const caches = new WeakMap<object, Map<string, Composed>>();

function keyOf(pose: Pose): string {
  const l = pose.look ?? plainLook();
  const h = (x?: Hand) =>
    x
      ? `${x.x.toFixed(2)},${x.y.toFixed(2)}${x.front ? "f" : ""}${x.back ? "b" : ""}${x.open ? "o" : ""}${x.elbow ?? ""}`
      : "-";
  return [
    pose.sit ? 1 : 0,
    pose.nod ?? 0,
    pose.lean ?? 0,
    pose.sway ?? 0,
    pose.legs?.join(",") ?? "",
    pose.tail ?? 0,
    l.eyes,
    Math.round(l.lx),
    Math.round(l.ly),
    l.mouth,
    l.blush > 0.5 ? 1 : 0,
    l.wink ? 1 : 0,
    h(pose.near),
    h(pose.far),
    pose.key ?? "",
    pose.perch ? 1 : 0,
  ].join("|");
}

function composed(
  palette: object,
  client: ClientType,
  grid: Grid,
  pose: Pose,
): Composed {
  let cache = caches.get(palette);
  if (!cache) caches.set(palette, (cache = new Map()));
  const key = `${client}|${grid.k}|${keyOf(pose)}`;
  let c = cache.get(key);
  if (!c) {
    c = compose(client, grid, pose);
    cache.set(key, c);
    if (cache.size > 900)
      for (const k of cache.keys()) {
        cache.delete(k);
        if (cache.size < 700) break;
      }
  }
  return c;
}

/** Logical px of unit point (x, y) on a girl standing at (cx, fy). */
export function unitPx(
  cx: number,
  fy: number,
  scale: number,
  face: number,
  x: number,
  y: number,
): [number, number] {
  return [cx + (face > 0 ? 1 : -1) * (x - CX) * scale, fy + (y - FOOT) * scale];
}

/**
 * Draws a girl, feet at (cx, fy), `scale` px a unit, facing `face`; lying,
 * she is on her back along the floor with her head toward the side she
 * faces. Returns where her hands are, in logical px.
 */
export function drawGirl(
  pen: Pen,
  client: ClientType,
  cx: number,
  fy: number,
  scale: number,
  face: number,
  pose: Pose,
  lie = false,
): { near: [number, number]; far: [number, number] } {
  const art = ARTS[client]!;
  const big = scale >= BIG && !!art.big;
  const grid = gridFor(scale, pen.m, big);
  const f = face > 0 ? 1 : -1;
  const key = `girl|${client}|${scale}|${grid.k}|${f}|${lie ? 1 : 0}|${keyOf(pose)}`;
  if (!big)
    return drawMini(pen, art.small, grid, cx, fy, scale, f, pose, lie, key);
  const u = scale / grid.k;
  const c = composed(pen.palette, client, grid, pose);
  // Lying, rows run along the floor and columns stack up, squashed to half
  // pixels.
  const flat = Math.max(0.5, Math.round(u * 1.24) / 2);
  const mid = Math.round(grid.k * 17);
  const along = Math.max(Math.abs(c.top + mid), Math.abs(c.bottom + mid)) + 2;
  const box = lie
    ? ([-along * u, (-2 * c.reach - 3) * flat, along * u, flat] as const)
    : ([
        -(c.reach + 1) * u,
        (c.top - 1) * u,
        (c.reach + 1) * u,
        (c.bottom + 2) * u,
      ] as const);
  pen.stamp(key, cx, fy, box, (p) => {
    const by = new Map<string, number[][]>();
    for (const [col, row, color] of c.cells) {
      let list = by.get(color);
      if (!list) by.set(color, (list = []));
      if (lie)
        list.push([
          -f * (row + mid + 1) * u,
          (f * col - c.reach - 1) * flat,
          u,
          flat,
        ]);
      else list.push([(f * col - 0.5) * u, row * u, u, u]);
    }
    for (const [color, list] of by) p.rectsOf(color, list);
  });
  return {
    near: unitPx(cx, fy, scale, f, c.hands.near.x, c.hands.near.y),
    far: unitPx(cx, fy, scale, f, c.hands.far.x, c.hands.far.y),
  };
}

// Front view of the keyboard, in twentieths of a unit from the top row.
const KEY_Y = 27.3;
const KEY_X = 2.1;
const keyboard: TracePath[] = [
  { ink: "console", d: "M-109 -6H109V3H118V67H109V76H-109V67H-118V3H-109Z" },
  { ink: "steel", d: "M-108 4H108V53H-108Z" },
  {
    ink: "keys",
    d: "M-106 4h18v17h-18ZM-78 4h18v17h-18ZM-22 4h16v17h-16ZM6 4h16v17H6ZM60 4h18v17H60ZM88 4h18v17H88Z",
  },
  {
    ink: "keys",
    d: "M-106 32h18v13h-18ZM-78 32h18v13h-18ZM-50 32H50V45H-50ZM60 32h18v13H60ZM88 32h18v13H88Z",
  },
  { ink: "slate", d: "M-107 54H107V65H-107Z" },
];
const keyUp: TracePath[] = [{ ink: "paper", d: "M-10 3H10V20H-10Z" }];
const keyDown: TracePath[] = [{ ink: "screenOn", d: "M-12 13H12V30H-12Z" }];
const laptopLid: TracePath[] = [
  { ink: "console", d: "M-99 24H99V32H108V90H124V102H-124V90H-108V32H-99Z" },
  { ink: "paleLight", d: "M-97 35H97V85H-97Z" },
  { ink: "panel", d: "M-97 71H97V85H-97Z" },
  { ink: "paper", d: "M-20 45H-6V51H6V45H20V61H12V68H5V74H-5V68H-12V61H-20Z" },
  { ink: "slate", d: "M-114 90H114V96H-114Z" },
];

/** Small portraits are traced in a front view. Only breathing moves the head
 * relative to the body. Looking around moves the two eyes together. */
function drawMini(
  pen: Pen,
  art: Portrait,
  grid: Grid,
  cx: number,
  fy: number,
  scale: number,
  f: number,
  pose: Pose,
  lie: boolean,
  key: string,
) {
  const { parts, pal, idle } = art;
  const look = pose.look ?? plainLook();
  const drop = pose.sit ? SIT : 0;
  const nod = (pose.nod ?? 0) / FINE.k;
  const headY = drop + nod;
  const { typing } = pose;
  const atRest = !pose.sit && !pose.near && !pose.far;
  const perch = pose.sit && pose.perch;
  const arms = atRest || typing ? [] : poseArms(pose, idle, drop);
  const tapY = (side: number) =>
    typing?.tap === side ? 0 : typing?.tap ? -1.2 : -0.65;
  const inFront = (hand: Hand) => hand.front || hand.open;
  const box: Box = lie
    ? [-22 * scale, -24 * scale, 22 * scale, scale]
    : [-20 * scale, -37 * scale, 20 * scale, (perch ? 5 : 2) * scale];
  pen.stamp(key, cx, fy, box, (p) => {
    const trace = (
      part: readonly TracePath[],
      paint: TracePalette,
      k: number,
      dx: number,
      dy: number,
      clip?: TraceClip,
    ) => {
      p.trace(
        part,
        paint,
        lie
          ? [
              0,
              f * k * 0.62,
              -f * k,
              0,
              -f * (dy + (scale * FOOT) / 2),
              (f * dx - 14 * scale) * 0.62,
            ]
          : [f * k, 0, 0, k, f * dx, dy],
        clip,
      );
    };
    // Coordinates in the drawing are relative to her center and soles.
    const k = (FOOT / art.height) * scale;
    const headTop = headY * scale - art.bottom * k;
    // The source drawings fit between 0 and twice their center column.
    // Add the tail's swing, the seated drop and the rotated sleeping pose.
    const sway = (pose.sway ?? 0) / FINE.k;
    const half = art.cx * k;
    const tail = parts.tail ? f * sway * scale : 0;
    let left = -half + Math.min(0, tail);
    let right = half + Math.max(0, tail);
    let top = headTop;
    // Seated feet stay at the baseline, but the Codex tail hangs one unit lower.
    let bottom = (perch ? drop : pose.sit ? 1 : 0) * scale;
    if (lie) {
      const x0 = -f * (top + (scale * FOOT) / 2);
      const x1 = -f * (bottom + (scale * FOOT) / 2);
      top = (left - 14 * scale) * 0.62;
      bottom = (right - 14 * scale) * 0.62;
      left = Math.min(x0, x1);
      right = Math.max(x0, x1);
    }
    const put = (name: string, x = 0, y = drop, clip?: TraceClip) => {
      const part = parts[name];
      if (part)
        trace(
          part,
          art.paint,
          k,
          x * scale - half,
          y * scale - art.bottom * k,
          clip,
        );
    };
    // The scene's tools and the hands moving with them stay on the pose grid.
    const cells = (layer: Layer, x = 0, y = 0) => {
      const colors = new Map<string, number[][]>();
      const edge = new Set<number>();
      const u = scale / grid.k;
      const paintCell = (i: number, ink: string) => {
        const px = f * (grid.cOf(i) * u + x * scale) - u / 2;
        const py = grid.rOf(i) * u + y * scale;
        let list = colors.get(ink);
        if (!list) colors.set(ink, (list = []));
        const rect = lie
          ? [
              -f * (py + (scale * FOOT) / 2 + u),
              (px - 14 * scale) * 0.62,
              u,
              u * 0.62,
            ]
          : [px, py, u, u];
        // Include actual sampled sleeves, hands, tools and their outlines.
        left = Math.min(left, rect[0]);
        top = Math.min(top, rect[1]);
        right = Math.max(right, rect[0] + rect[2]);
        bottom = Math.max(bottom, rect[1] + rect[3]);
        list.push(rect);
      };
      for (const i of layer.keys())
        for (const j of [i - 1, i + 1, i - grid.w, i + grid.w])
          if (!layer.has(j)) edge.add(j);
      for (const j of edge) paintCell(j, pal.K);
      for (const [i, ink] of layer) paintCell(i, pal[ink] ?? ink);
      for (const [ink, rects] of colors) p.rectsOf(ink, rects);
    };
    const props = (list?: readonly Prop[], x = 0, y = 0) => {
      for (const item of list ?? []) cells(grid.sample(item.s, item.box), x, y);
    };
    const drawArm = (a: (typeof arms)[number]) => {
      const { sleeve, palm } = armLayers(
        grid,
        art.arm,
        a.s,
        a.e,
        a.h,
        !!a.hand.open,
      );
      for (const [i, v] of palm) sleeve.set(i, v);
      cells(sleeve);
    };

    put("tail", sway, drop - (pose.tail ?? 0) / FINE.k);
    for (const a of arms) if (a.hand.back) drawArm(a);
    if (!pose.sit || perch) {
      const [far, near] = pose.legs ?? [0, 0];
      put("farLeg", 0, drop - far);
      put("nearLeg", 0, drop - near);
    }
    put("back");
    put("body");
    if (!atRest) put("work");
    if (pose.sit && !perch) put("sit", 0, 0);
    if (typing) {
      const keys = (part: TracePath[], x = 0) =>
        trace(part, pen.palette, scale / 20, x * scale, (KEY_Y - FOOT) * scale);
      put("typeSleeves");
      keys(keyboard);
      keys(typing.tap === -1 ? keyDown : keyUp, -KEY_X);
      keys(typing.tap === 1 ? keyDown : keyUp, KEY_X);
      put("farTap", 0, drop + tapY(-1));
      put("nearTap", 0, drop + tapY(1));
      if (typing.lap) keys(laptopLid);
    }
    props(pose.props);
    for (const a of arms) if (!a.hand.back && !inFront(a.hand)) drawArm(a);

    const head = (name: string) => put(name, 0, headY);
    const hat =
      !lie && pose.onHead?.[0]?.kind === "hardHat" ? art.hardHat : undefined;
    // Tuck the curl above row 85 under the shell. Both masks travel with the head.
    put("head", 0, headY, hat ? { top: headTop + 85 * k } : undefined);
    for (const side of ["far", "near"]) {
      const eyes = side === "far" && look.wink ? "closed" : look.eyes;
      const shape =
        eyes === "open"
          ? "Eye"
          : eyes === "happy"
            ? "Happy"
            : eyes === "dizzy"
              ? "Dizzy"
              : "Closed";
      if (eyes === "open") {
        // Move the original eye drawings together, keeping the gaze level.
        put(
          side + shape,
          clamp(look.lx, -1, 1) * 0.15,
          headY + clamp(look.ly, -1, 1) * 0.16,
        );
      } else head(side + shape);
    }
    if (look.blush > 0.5) head("blush");
    const mouth = atRest && look.mouth === "dot" ? idle.mouth : look.mouth;
    head(mouth === "cat" ? "smile" : mouth);
    if (hat) {
      p.trace(
        hatArt.paths,
        { ...hatArt.paint, ink: pal.K },
        [f * k * hat.scaleX, 0, 0, k, 0, headTop + hat.y * k],
        hat.halfWidth ? { halfWidth: hat.halfWidth * k } : undefined,
      );
      put("head", 0, headY, hat.front);
    } else props(pose.onHead, 0, headY);
    props(pose.held);
    if (atRest) put("arms");
    for (const a of arms) if (!a.hand.back && inFront(a.hand)) drawArm(a);
    props(pose.over);
    return [left, top, right, bottom];
  });
  const point = ({ x, y }: P) => unitPx(cx, fy, scale, f, x, y);
  if (typing)
    return {
      far: point({ x: CX - KEY_X, y: KEY_Y - 0.65 + tapY(-1) }),
      near: point({ x: CX + KEY_X, y: KEY_Y - 0.65 + tapY(1) }),
    };
  return {
    far: point(arms[0]?.h ?? idle.far),
    near: point(arms[1]?.h ?? idle.near),
  };
}

// ---------- held things ----------

export const prop = (s: Shape, box: Box): Prop => ({ s, box });

/** A straight stick from a to b, `r` units thick. */
export function stick(a: P, b: P, r: number, color: string): Prop {
  return prop(
    (x, y) => (segDist(x, y, a, b)[0] <= r ? color : null),
    [
      Math.min(a.x, b.x) - r - 1,
      Math.min(a.y, b.y) - r - 1,
      Math.max(a.x, b.x) + r + 1,
      Math.max(a.y, b.y) + r + 1,
    ],
  );
}

/** A hammer gripped at `hand`, its head across the end of a handle pointing (dx, dy). */
export function hammer(
  hand: P,
  dx: number,
  dy: number,
  colors: { wood: string; steel: string; shade: string },
): Prop[] {
  const end = { x: hand.x + dx * 4.6, y: hand.y + dy * 4.6 };
  return [
    stick(
      { x: hand.x - dx * 0.8, y: hand.y - dy * 0.8 },
      end,
      0.4,
      colors.wood,
    ),
    prop(
      (x, y) => {
        const ax = x - end.x;
        const ay = y - end.y;
        const along = ax * -dy + ay * dx;
        const across = ax * dx + ay * dy;
        if (Math.abs(along) <= 2.0 && across >= -1.1 && across <= 0.9)
          return across > 0.1 ? colors.shade : colors.steel;
        return null;
      },
      [end.x - 3, end.y - 3, end.x + 3, end.y + 3],
    ),
  ];
}
