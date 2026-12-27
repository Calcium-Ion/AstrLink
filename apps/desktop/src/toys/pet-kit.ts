// The big pet drawn from traced pixel art: one floating picture of her and,
// for each action, only the cells that action changes. Her faces, a slow bob
// and swaying feet are laid over it in code by whole pixels; nothing is
// rotated or moved by part of a pixel.
import type { Pen } from "../live-crew-draw";
import type { ClientType } from "../request-record-model";
import claude from "./pet-art/claude.json";
import codex from "./pet-art/codex.json";
import deepseek from "./pet-art/deepseek.json";
import gemini from "./pet-art/gemini.json";
import type { Gear } from "./pet-gear";
import { cfg } from "./toy-config";

export interface Point {
  x: number;
  y: number;
}

interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
}

/** Rows of palette letters at (x, y): a space keeps what is under it, `.` clears it. */
export interface Patch {
  /** Optional action pose below this frame's changed cells. */
  from?: string;
  x: number;
  y: number;
  rows: string[];
}

export interface Kit {
  w: number;
  h: number;
  palette: Record<string, string>;
  /** Her floating picture, `.` for clear. */
  base: string[];
  /** What each action changes on the base. */
  frames: Record<string, Patch>;
  /** Frames in turn, by clip; an empty frame name is the base. */
  clips: Record<string, Array<{ frame: string; ms: number }>>;
  /** Whole faces laid over the base's: a blink, a laugh, a pout. */
  faces: Partial<Record<Face, Patch>>;
  /** Actions with a face of their own. Only unobstructed eyes may blink. */
  ownFace: string[];
  /** The point on her foot line: between her soles. */
  anchor: Point;
  /** The top row of her, curl and all. */
  crown: number;
  /** One fitted headpiece per unlock, in this character's own palette. */
  gear: Record<Gear, Patch>;
  /** The curl on top of her head, which sways a column either way. */
  curl?: Rect | null;
  /** Her near and far leg, lifted a pixel in turn. */
  legs: Rect[];
  /** Her waving hand in the greet frame. */
  hand: Point | null;
}

/** Her faces, beyond the one drawn on her picture. */
export type Face =
  | "blink"
  | "happy"
  | "shy"
  | "sparkle"
  | "pout"
  | "wow"
  | "wince";

const KITS: Partial<Record<ClientType, Kit>> = {
  claude_code: claude as Kit,
  codex: codex as Kit,
  deepseek_harness: deepseek as Kit,
  gemini_cli: gemini as Kit,
};

export const kitOf = (client: ClientType): Kit | null => KITS[client] ?? null;

/** Points a grid pixel at each size: 2, 3 and 4 device pixels on Retina. */
const PX = { small: 1, normal: 1.5, large: 2 } as const;

/**
 * Points a grid pixel at the chosen size, on whole device pixels; between
 * two, the smaller, so she is never bigger than chosen.
 */
export function kitPx(): number {
  const dpr = typeof window === "undefined" ? 1 : window.devicePixelRatio || 1;
  return Math.max(1, Math.round(PX[cfg.prefs.pet.size] * dpr - 0.01)) / dpr;
}

const spans = new WeakMap<Kit, { lo: number; hi: number }>();

/** Her height from crown to soles and half her width, in points. */
export function kitSize(kit: Kit) {
  let s = spans.get(kit);
  if (!s) {
    s = { lo: kit.w, hi: 0 };
    for (const row of kit.base)
      for (let x = 0; x < row.length; x += 1)
        if (row[x] !== ".") {
          s.lo = Math.min(s.lo, x);
          s.hi = Math.max(s.hi, x + 1);
        }
    spans.set(kit, s);
  }
  const px = kitPx();
  return {
    tall: (kit.anchor.y - kit.crown) * px,
    half: Math.max(kit.anchor.x - s.lo, s.hi - kit.anchor.x) * px,
  };
}

/** Grid rows she floats up by: a slow rise and fall, two rows at most. */
export const bobOf = (t: number) => [0, 1, 2, 1][Math.floor(t / 0.6) % 4];

export interface KitPose {
  clip: string;
  /** The face laid over her picture, if it has one; null keeps it. */
  face: Face | null;
  /** Feet swaying: 0 holds them still, 1 is the drawn pace. */
  pace: number;
  /** Seconds on her clock. */
  t: number;
  /** Local playback time for the current action, separate from idle motion. */
  clipTime?: number;
  /** Continuous ear, hair and tail motion across changes of task. */
  idleTime?: number;
  /** Remaining fraction of a hop, from takeoff (1) to landing (0). */
  hop?: number;
  gear?: Gear | null;
}

/** One frame laid out: palette letters, `.` for clear. */
export interface Built {
  cells: readonly string[];
  /** Names everything that went into the frame. */
  key: string;
}

function frameAt(kit: Kit, clip: string, ms: number): string {
  const frames = kit.clips[clip] ?? kit.clips.idle;
  const total = frames.reduce((s, f) => s + f.ms, 0);
  // Hold the resting pose once the short gesture is complete.
  let left =
    clip === "greet" || clip === "stretch"
      ? Math.min(ms, total - 1)
      : ms % total;
  for (const f of frames) {
    if (left < f.ms) return f.frame;
    left -= f.ms;
  }
  return frames[0].frame;
}

function poseFrame(kit: Kit, pose: KitPose): string {
  const { clip, face, hop = 0 } = pose;
  if (clip === "idle") {
    if (!pose.pace) return "";
    if (face === "happy" && hop > 0 && kit.clips.hop?.length)
      return frameAt(kit, "hop", (1 - hop) * 1000);
    // Other reactions paint their own ears.
    if (face && face !== "blink" && face !== "happy") return "";
    return frameAt(
      kit,
      clip,
      (pose.idleTime ?? pose.clipTime ?? pose.t) * 1000,
    );
  }
  return frameAt(kit, clip, (pose.clipTime ?? pose.t) * 1000);
}

function overlay(kit: Kit, grid: string[], p: Patch) {
  p.rows.forEach((row, r) => {
    const y = p.y + r;
    if (y < 0 || y >= kit.h) return;
    for (let c = 0; c < row.length; c += 1) {
      const x = p.x + c;
      if (row[c] !== " " && x >= 0 && x < kit.w) grid[y * kit.w + x] = row[c];
    }
  });
}

/** Moves the upper part of `r` a column sideways; its root stays put. */
function sway(kit: Kit, grid: string[], r: Rect, dx: number) {
  const rows = Math.ceil(r.h * 0.6);
  for (let y = r.y; y < r.y + rows; y += 1) {
    const row = grid.slice(y * kit.w + r.x, y * kit.w + r.x + r.w);
    for (let x = 0; x < r.w; x += 1) grid[y * kit.w + r.x + x] = ".";
    row.forEach((c, x) => {
      const to = r.x + x + dx;
      if (c !== "." && to >= 0 && to < kit.w) grid[y * kit.w + to] = c;
    });
  }
}

/** Lifts what is inside `r` one row, leaving clear under it. */
function lift(kit: Kit, grid: string[], r: Rect) {
  for (let y = r.y; y < r.y + r.h; y += 1)
    for (let x = r.x; x < r.x + r.w; x += 1) {
      const at = y * kit.w + x;
      if (y > 0 && grid[at] !== ".") grid[at - kit.w] = grid[at];
      grid[at] = ".";
    }
}

/** Frames already laid out, by key: she shows only a handful of them. */
const laid = new WeakMap<Kit, Map<string, Built>>();

/** Lays her picture out for a pose. */
export function build(kit: Kit, pose: KitPose): Built {
  const ms = pose.t * 1000;
  const name = poseFrame(kit, pose);
  const detail =
    pose.idleTime !== undefined &&
    ["type", "read", "sketch", "think", "lens", "coffee"].includes(pose.clip)
      ? frameAt(kit, "idle", pose.idleTime * 1000)
      : "";
  const own = kit.ownFace.includes(pose.clip);
  const blink =
    pose.face === "blink" &&
    (["type", "read", "sketch", "think"].includes(pose.clip) ||
      name === "greet");
  const face = pose.face && (!own || blink) ? kit.faces[pose.face] : undefined;
  // Her feet take turns: near up, both down, far up, both down.
  const step = pose.pace > 0 ? Math.floor((ms * pose.pace) / 1000) % 4 : 1;
  const leg = step === 0 ? 0 : step === 2 ? 1 : -1;
  const gear = pose.gear;
  // Her curl sways while she floats, a beat behind her.
  const curl =
    kit.curl && pose.pace > 0 && gear !== "bow" && gear !== "crown"
      ? [0, 1, 0, -1][Math.floor(pose.t / 0.45) % 4]
      : 0;
  const key = [name, detail, face ? pose.face : "", leg, curl, gear].join();
  let cache = laid.get(kit);
  if (!cache) laid.set(kit, (cache = new Map()));
  const hit = cache.get(key);
  if (hit) return hit;

  const grid = kit.base.join("").split("");
  // The face goes on first, so a hand at her chin stays in front of it.
  if (face && !own) overlay(kit, grid, face);
  for (const layer of [detail, name]) {
    const frame = kit.frames[layer];
    if (!frame) continue;
    if (frame.from) overlay(kit, grid, kit.frames[frame.from]);
    // Glancing moves the irises, which are hidden by a blink or smile.
    if (frame.from !== "think" || !face) overlay(kit, grid, frame);
  }
  if (face && own) overlay(kit, grid, face);
  if (leg >= 0 && kit.legs[leg]) lift(kit, grid, kit.legs[leg]);
  if (curl && kit.curl) sway(kit, grid, kit.curl, curl);
  if (gear) overlay(kit, grid, kit.gear[gear]);
  const built: Built = { cells: grid, key };
  if (cache.size > 160) cache.clear();
  cache.set(key, built);
  return built;
}

/** Where a grid point lands on screen with her anchor at (x, foot). */
export function onScreen(
  kit: Kit,
  p: Point,
  x: number,
  foot: number,
  px = kitPx(),
): Point {
  return {
    x: x + (p.x - kit.anchor.x) * px,
    y: foot + (p.y - kit.anchor.y) * px,
  };
}

/**
 * Paints a built frame with her anchor at (x, foot). Runs of one color in a
 * row go down as one rect, on whole device pixels so every grid pixel keeps
 * the same size.
 */
export function paintKit(
  pen: Pen,
  kit: Kit,
  built: Built,
  x: number,
  foot: number,
  px = kitPx(),
) {
  const k = pen.dpr || 1;
  const ox = Math.round(x * k) / k;
  const oy = Math.round(foot * k) / k;
  const { cells } = built;
  const { anchor } = kit;
  for (let y = 0; y < kit.h; y += 1) {
    const sy = oy + (y - anchor.y) * px;
    let x0 = 0;
    while (x0 < kit.w) {
      const c = cells[y * kit.w + x0];
      let x1 = x0 + 1;
      while (x1 < kit.w && cells[y * kit.w + x1] === c) x1 += 1;
      if (c !== ".") {
        const color = kit.palette[c];
        if (color)
          pen.rect(ox + (x0 - anchor.x) * px, sy, (x1 - x0) * px, px, color);
      }
      x0 = x1;
    }
  }
}
