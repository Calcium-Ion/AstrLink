import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { Resvg } from "@resvg/resvg-js";
import { describe, expect, it } from "vitest";
import type {
  CrewPalette,
  Pen,
  TraceClip,
  TracePalette,
  TracePath,
} from "./live-crew-draw";
import {
  blueprintPose,
  carryPose,
  cheerPose,
  climbPose,
  coffeePose,
  crewTypePose,
  hammerPose,
  lensPose,
  lyingPose,
  notePose,
  penmarkPose,
  readPose,
  scopePose,
  scribblePose,
  standPose,
  thinkPose,
  typePose,
  walkPose,
  wrenchPose,
} from "./live-crew-poses";
import { drawGirl, hardHat, type GirlArt, type Pose } from "./live-crew-rig";
import { smallU, spriteOf } from "./live-crew-sprites";
import { gearOf } from "./toys/pet-gear";
import {
  danglePose,
  dozePose,
  gladPose,
  greetPose,
  stretchPose,
} from "./toys/pet-poses";
import type { ClientType } from "./request-record-model";

// Every pose the scenes and the pet draw, at every grid, facing both ways,
// standing and lying, hashed to catch changes to the cells and traced layers.

const palette = new Proxy({} as CrewPalette, {
  get: (_, key) => {
    const h = createHash("sha1").update(String(key)).digest("hex");
    return `#${h.slice(0, 6)}`;
  },
});

// Each layer is reused in many poses. Hash its geometry and paint just once.
const layerHashes = new WeakMap<readonly TracePath[], string>();
function layerHash(part: readonly TracePath[], paint: TracePalette) {
  let hash = layerHashes.get(part);
  if (!hash) {
    hash = createHash("sha1")
      .update(JSON.stringify(part.map((p) => [p, paint[p.ink]])))
      .digest("hex");
    layerHashes.set(part, hash);
  }
  return hash;
}

function capture(
  client: ClientType,
  scale: number,
  face: number,
  pose: Pose,
  lie: boolean,
) {
  const out: string[] = [];
  const pen = {
    palette,
    m: 1,
    stamp: (
      _k: string,
      _x: number,
      _y: number,
      box: readonly number[],
      paint: (p: Pen) => void,
    ) => {
      out.push(box.map((v) => v.toFixed(3)).join(","));
      paint({
        trace: (
          part: readonly TracePath[],
          inks: TracePalette,
          matrix: readonly number[],
          clip?: TraceClip,
        ) => {
          if (clip) out.push(JSON.stringify(clip));
          out.push(
            `${layerHash(part, inks)}:${matrix.map((v) => v.toFixed(6)).join(",")}`,
          );
        },
        rectsOf: (color: string, list: ReadonlyArray<readonly number[]>) =>
          out.push(`${color}:${list.map((r) => r.join(",")).join(";")}`),
      } as unknown as Pen);
    },
  } as unknown as Pen;
  const hands = drawGirl(pen, client, 0, 0, scale, face, pose, lie);
  // Engines differ in the last bit of trig results, so hands are compared
  // at a precision far finer than a cell.
  out.push(
    JSON.stringify(hands, (_, v) =>
      typeof v === "number" ? Number(v.toFixed(6)) : v,
    ),
  );
  return out.join("\n");
}

const T = Array.from({ length: 160 }, (_, i) => i * 0.07);
const SEEDS = [0, 13, 58];

function poses(): Array<[name: string, crew: Pose[], pet?: Pose[]]> {
  const p = palette;
  const each = (f: (t: number, s: number) => Pose) =>
    SEEDS.flatMap((s) => T.map((t) => f(t, s)));
  const hat = hardHat({
    color: p.yellow,
    light: p.yellowLight,
    shade: p.shade,
  });
  const wearing = (pose: Pose) => ({ ...pose, onHead: [hat], key: "hat" });
  const standing = each((t, s) => wearing(standPose(t, s)));
  return [
    ["stand", each((t, s) => standPose(t, s))],
    ["sit", each((t, s) => standPose(t, s, true))],
    ["walk", each((t, s) => walkPose(t * 3, t, s).pose)],
    [
      "type",
      each((t, s) => crewTypePose(t, s, false)),
      each((t, s) => typePose(t, s, p, false)),
    ],
    [
      "lap",
      each((t, s) => crewTypePose(t, s, true)),
      each((t, s) => typePose(t, s, p, true)),
    ],
    ["read", each((t, s) => readPose(t, s, p))],
    ["hammer", each((t, s) => hammerPose(t, s, p, false).pose)],
    ["hammerLow", each((t, s) => hammerPose(t, s, p, true).pose)],
    ["wrench", each((t, s) => wrenchPose(t, s, p).pose)],
    ["blueprint", each((t, s) => blueprintPose(t, s, p))],
    ["scope", each((t) => scopePose(t, p).pose)],
    ["note", each((t, s) => notePose(t, s, p))],
    ["lens", each((t, s) => lensPose(t, s, p))],
    ["think", each((t, s) => thinkPose(t, s, false))],
    ["thinkSit", each((t, s) => thinkPose(t, s, true))],
    ["scribble", each((t, s) => scribblePose(t, s, p).pose)],
    ["penmark", each((t, s) => penmarkPose(t, s, p))],
    ["coffee", each((t, s) => coffeePose(t, s, p).pose)],
    ["lying", each((t) => lyingPose(t, false))],
    ["dizzy", each((t) => lyingPose(t, true))],
    ["cheer", [cheerPose(true), cheerPose(false)]],
    ["climb", T.map((t) => climbPose(t * 3))],
    [
      "carry",
      T.flatMap((t) => [
        carryPose(t * 3, true).pose,
        carryPose(t * 3, false).pose,
      ]),
    ],
    [
      "hat",
      [
        ...standing,
        ...each((t, s) => wearing(standPose(t, s, true))),
        ...each((t, s) => wearing(hammerPose(t, s, p, false, true).pose)),
      ],
      standing,
    ],
    ["greet", T.map((t) => greetPose(t))],
    ["glad", [gladPose()]],
    ["stretch", [stretchPose()]],
    ["dangle", T.map((t) => danglePose(t))],
    ["doze", T.flatMap((t) => [dozePose(t, true), dozePose(t, false)])],
    [
      "perch",
      [0, 1, 3, 5, 7].flatMap((stage) =>
        T.map((t, i) => ({
          ...standPose(t, 0, true),
          perch: true,
          legs: (
            [
              [1, 0],
              [0, 0],
              [0, 1],
            ] as const
          )[i % 3],
          onHead: gearOf(stage),
          key: `gear${stage}`,
        })),
      ),
    ],
    [
      "gear",
      [1, 3, 5, 7].flatMap((stage) =>
        T.map((t) => ({
          ...greetPose(t),
          onHead: gearOf(stage),
          key: `gear${stage}`,
        })),
      ),
    ],
  ];
}

/** Poses that draw alike once: same fields and the same prop boxes. */
function unique(list: Pose[]): Pose[] {
  const seen = new Map<string, Pose>();
  for (const pose of list) seen.set(JSON.stringify(pose), pose);
  return [...seen.values()];
}

const CLIENTS: ClientType[] = [
  "claude_code",
  "codex",
  "deepseek_harness",
  "gemini_cli",
];
const CREW_SCALES = [1, 1.25, 1.5, 1.875, 2, 3];
// Gemini only has a small rig. Her desktop pet uses its own sprite kit.
const ALL_SCALES = [...CREW_SCALES, 4.5, 5, 5.25];
const FIXTURE = new URL("./live-crew-art.fixture.json", import.meta.url);

function hashes() {
  const out: Record<string, string> = {};
  for (const client of CLIENTS)
    for (const [name, crew, pet = crew] of poses())
      for (const scale of client === "gemini_cli" ? CREW_SCALES : ALL_SCALES) {
        const h = createHash("sha1");
        const list = CREW_SCALES.includes(scale) ? crew : pet;
        for (const pose of unique(list))
          for (const face of [1, -1])
            for (const lie of [false, true])
              h.update(capture(client, scale, face, pose, lie));
        out[`${client}|${name}|${scale}`] = h.digest("hex").slice(0, 16);
      }
  return out;
}

describe("baked girl art", () => {
  it.each(CLIENTS)(
    "keeps the %s portrait and tools inside the cache crop",
    (client) => {
      const hat = hardHat({
        color: palette.yellow,
        light: palette.yellowLight,
        shade: palette.shade,
      });
      const samples: [Pose, boolean?][] = [
        [standPose(0, 0, true)],
        [walkPose(1, 0, 0).pose],
        [crewTypePose(0, 0, true)],
        [{ ...hammerPose(0, 0, palette, false, true).pose, onHead: [hat] }],
        [lyingPose(0, false), true],
      ];
      for (const face of [1, -1])
        for (const [pose, lie] of samples) {
          const shapes: string[] = [];
          const pen: Pick<
            Pen,
            "palette" | "m" | "stamp" | "trace" | "rectsOf"
          > = {
            palette,
            m: 2,
            stamp: (_key, _x, _y, box, paint) => {
              const crop = paint(pen as Pen)!;
              const ink = new Resvg(
                `<svg xmlns="http://www.w3.org/2000/svg">${shapes.join("")}</svg>`,
                { font: { loadSystemFonts: false } },
              ).getBBox()!;
              expect(crop[0]).toBeLessThanOrEqual(ink.x + 0.001);
              expect(crop[1]).toBeLessThanOrEqual(ink.y + 0.001);
              expect(crop[2]).toBeGreaterThanOrEqual(ink.x + ink.width - 0.001);
              expect(crop[3]).toBeGreaterThanOrEqual(
                ink.y + ink.height - 0.001,
              );
              expect(crop[2] - crop[0]).toBeLessThan(box[2] - box[0]);
            },
            trace: (part, _inks, matrix) => {
              shapes.push(`<g transform="matrix(${matrix.join(" ")})">`);
              for (const { d } of part) shapes.push(`<path d="${d}"/>`);
              shapes.push("</g>");
            },
            rectsOf: (_color, rects) => {
              for (const [x, y, w, h] of rects)
                shapes.push(
                  `<rect x="${x}" y="${y}" width="${w}" height="${h}"/>`,
                );
            },
          };
          drawGirl(
            pen as Pen,
            client,
            0,
            0,
            spriteOf(client).u,
            face,
            pose,
            lie,
          );
        }
    },
  );

  it.each(CLIENTS)(
    "keeps both %s hands above the keys and alternates presses",
    (client) => {
      const pen = { m: 1, palette, stamp: () => {} } as unknown as Pen;
      for (const lap of [true, false]) {
        for (const face of [1, -1]) {
          const hands = [0, 1, 2].map((frame) =>
            drawGirl(
              pen,
              client,
              0,
              0,
              1,
              face,
              crewTypePose(frame / 12, 0, lap),
            ),
          );
          for (const { far, near } of hands) {
            expect(far[0] * face).toBeLessThan(0);
            expect(near[0] * face).toBeGreaterThan(0);
            expect(Math.max(far[1], near[1])).toBeLessThan(-6);
          }
          expect(hands[0].near[1]).toBeGreaterThan(hands[1].near[1]);
          expect(hands[1].near[1]).toEqual(hands[1].far[1]);
          expect(hands[2].far[1]).toBeGreaterThan(hands[1].far[1]);
        }
      }
    },
  );

  // An upright transform alone cannot catch a tilt in the source drawing.
  it.each(["claude", "codex", "deepseek", "gemini"])(
    "aligns the eyes, mouth and shoes in the %s drawing",
    (name) => {
      const file = new URL(`./live-crew-art/${name}.json`, import.meta.url);
      const { small: art } = JSON.parse(readFileSync(file, "utf8")) as GirlArt;
      const bounds = (key: string) => {
        const paths = art.parts[key]
          .map(({ d }) => `<path d="${d}"/>`)
          .join("");
        const box = new Resvg(
          `<svg xmlns="http://www.w3.org/2000/svg">${paths}</svg>`,
          {
            font: { loadSystemFonts: false },
          },
        ).getBBox()!;
        return {
          mid: box.x + box.width / 2,
          top: box.y,
          bottom: box.y + box.height,
        };
      };
      const left = bounds("farEye");
      const right = bounds("nearEye");
      expect(left.top).toBe(right.top);
      expect(left.bottom).toBe(right.bottom);
      const far = bounds("farLeg");
      const near = bounds("nearLeg");
      expect(far.bottom).toBe(art.bottom);
      expect(near.bottom).toBe(art.bottom);
      for (const x of [
        (left.mid + right.mid) / 2,
        bounds(art.idle.mouth).mid,
        (far.mid + near.mid) / 2,
      ]) {
        // Compare in the drawing's coordinates, independent of display size.
        expect(Math.abs(x - art.cx)).toBeLessThanOrEqual(3);
      }
    },
  );

  it.each(CLIENTS)(
    "keeps the %s portrait upright across sizes and poses",
    (client) => {
      const sprite = spriteOf(client);
      expect(sprite.girl).toBe(true);
      expect(sprite.h * sprite.u).toBe(51 * 1.25);
      expect(sprite.h * smallU(sprite.u)).toBe(34 * 1.25);
      const layers = (scale: number, m: number, face: number, pose: Pose) => {
        const seen: string[] = [];
        const pen = {
          palette,
          m,
          stamp: (
            _key: string,
            _x: number,
            _y: number,
            _box: unknown,
            paint: (p: Pen) => void,
          ) => paint(pen),
          trace: (
            part: readonly TracePath[],
            inks: TracePalette,
            matrix: readonly number[],
          ) => {
            const [xx, yx, xy, yy, x, y] = matrix;
            expect([yx, xy]).toEqual([0, 0]);
            expect(xx).toBe(face * yy);
            expect(yy).toBeGreaterThan(0);
            // Steps can move the exact same shoe drawing to a different row.
            seen.push(
              layerHash(part, inks),
              (x / xx).toFixed(4),
              (y / yy).toFixed(4),
            );
          },
          rectsOf: () => {},
        } as unknown as Pen;
        drawGirl(pen, client, 0, 0, scale, face, pose);
        return seen;
      };
      const stand = standPose(0, 0);
      const portrait = layers(sprite.u, 1, 1, stand);
      expect(portrait.length).toBeGreaterThan(0);
      expect(layers(sprite.u, 0.75, -1, stand)).toEqual(portrait);
      expect(layers(smallU(sprite.u), 1, 1, stand)).toEqual(portrait);
      expect(layers(sprite.u, 1, 1, { ...stand, lean: 1 })).toEqual(portrait);
      for (const pose of [
        walkPose(1, 0, 0).pose,
        thinkPose(2, 0, false),
        cheerPose(true),
        readPose(1, 0, palette),
      ]) {
        expect(layers(sprite.u, 2, -1, pose)).not.toEqual(portrait);
      }
    },
  );

  it("draws every pose on each supported grid", { timeout: 120_000 }, () => {
    const got = hashes();
    if (process.env.BAKE_FIXTURE) {
      writeFileSync(FIXTURE, JSON.stringify(got, null, 2) + "\n");
      return;
    }
    const want = JSON.parse(readFileSync(FIXTURE, "utf8")) as Record<
      string,
      string
    >;
    expect(got).toEqual(want);
  });
});
